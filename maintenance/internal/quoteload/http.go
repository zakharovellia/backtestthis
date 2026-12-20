package quoteload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxAttempts bounds the retries of one request. A 429 or a 5xx is worth
// retrying this many times before the instrument is reported failed.
const maxAttempts = 6

// The retry pause: the first pause doubles with every attempt up to maxBackoff.
// The jitter spreads concurrent retries so they do not resume in lockstep
// against the exchange. The values are variables because the tests shorten them;
// production uses the constants.
const (
	baseBackoff = 500 * time.Millisecond
	maxBackoff  = 30 * time.Second
)

var (
	retryBase = baseBackoff
	retryMax  = maxBackoff
)

// responseLimit caps one response body. A thousand-candle page of any of the
// three exchanges is well under a couple of megabytes; the margin covers a
// full instrument listing.
const responseLimit = 32 << 20

// inflightTimeout bounds one attempt: a hung connection must not hold the
// whole run.
const inflightTimeout = 60 * time.Second

// statusError is one non-2xx answer. body is kept so a caller can recognise a
// documented refusal the exchange sends with a 500 status.
type statusError struct {
	Status     int
	Body       string
	RetryAfter time.Duration
}

func (e *statusError) Error() string {
	text := fmt.Sprintf("статус %d", e.Status)
	if e.Body != "" {
		text += ": " + e.Body
	}
	return text
}

func (e *statusError) Unwrap() error { return ErrStatus }

// retryable reports whether the status is worth another attempt: the exchange
// asked for a pause, or failed on its side.
func (e *statusError) retryable() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500
}

// pacer spaces the requests of one exchange. Every exchange publishes a per-IP
// request budget, so the pause between two calls is at least the interval the
// budget implies. A zero interval disables pacing.
type pacer struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

// wait blocks until the next request may start or the context ends.
func (p *pacer) wait(ctx context.Context) error {
	if p.interval <= 0 {
		return nil
	}
	return sleepUntil(ctx, p.reserve(1))
}

// charge books the budget a response turned out to cost beyond the request
// itself, so the next call waits for the page it followed.
func (p *pacer) charge(units int, perUnit time.Duration) {
	if units <= 0 || perUnit <= 0 || p.interval <= 0 {
		return
	}
	p.reserve(int(time.Duration(units) * perUnit / p.interval))
}

// reserve books slots in the future and returns when the first one starts.
func (p *pacer) reserve(slots int) time.Time {
	if slots < 1 {
		slots = 1
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.next.Before(now) {
		p.next = now
	}
	slot := p.next
	p.next = slot.Add(time.Duration(slots) * p.interval)
	return slot
}

// sleepUntil waits for the instant or the context.
func sleepUntil(ctx context.Context, at time.Time) error {
	if delay := time.Until(at); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

// retry pauses before the given attempt: the Retry-After the exchange sent,
// or a jittered exponential backoff otherwise.
func retry(ctx context.Context, attempt int, retryAfter time.Duration) error {
	delay := retryAfter
	if delay <= 0 {
		delay = retryBase
		for i := 1; i < attempt; i++ {
			delay *= 2
			if delay >= retryMax {
				delay = retryMax
				break
			}
		}
		// Half the delay plus up to the other half: every retry differs.
		delay = delay/2 + time.Duration(rand.Int64N(int64(delay/2)+1))
	}
	if delay > retryMax {
		delay = retryMax
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// client performs the paced, retried JSON calls of one exchange.
type client struct {
	http *http.Client
	name string
	pace pacer
	// closeConn sends Connection: close on every request. The Finam gateway
	// drops a reused keep-alive connection after about fifteen requests, so a
	// cursor walk of dozens of pages loses a page with unexpected EOF.
	closeConn bool
	// refusal recognises a body the exchange sends with an error status to refuse
	// a request it understood — Hyperliquid answers an unknown coin with HTTP 500
	// and the literal body "null". Such an answer is final: retrying cannot help.
	refusal func(body string) bool
}

// newClient builds the client of one exchange with its request interval.
func newClient(name string, interval time.Duration, httpClient *http.Client) *client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 2 * inflightTimeout}
	}
	return &client{http: httpClient, name: name, pace: pacer{interval: interval}}
}

// call performs one request with pacing, retries, and a bounded body read.
// build returns a fresh request per attempt, because a request body can be
// read only once. On success call returns the body of a 2xx answer; every
// other outcome is an error wrapping ErrStatus, ErrRefused, or the context
// error.
func (c *client) call(ctx context.Context, build func(ctx context.Context) (*http.Request, error)) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err := c.pace.wait(ctx); err != nil {
			return nil, err
		}
		body, err := c.once(ctx, build)
		if err == nil {
			return body, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
		var status *statusError
		if !errors.As(err, &status) || !status.retryable() || c.isRefusal(status) || attempt == maxAttempts {
			return nil, err
		}
		slog.Warn("quoteload: exchange call failed, retrying",
			"exchange", c.name, "attempt", attempt,
			"retry_after", status.RetryAfter.Round(time.Millisecond), "error", err)
		if err := retry(ctx, attempt, status.RetryAfter); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("%s: %w после %d попыток", c.name, lastErr, maxAttempts)
}

// isRefusal reports whether the answer is a documented refusal of the request
// rather than a transient failure.
func (c *client) isRefusal(status *statusError) bool {
	return c.refusal != nil && c.refusal(status.Body)
}

// once is one attempt: send the request and read the answer.
func (c *client) once(ctx context.Context, build func(ctx context.Context) (*http.Request, error)) ([]byte, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, inflightTimeout)
	defer cancel()

	request, err := build(attemptCtx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.name, err)
	}
	request.Close = c.closeConn
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.name, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, responseLimit))
	if err != nil {
		return nil, fmt.Errorf("%s: чтение ответа: %w", c.name, err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, &statusError{
			Status:     response.StatusCode,
			Body:       clip(strings.TrimSpace(string(raw)), 300),
			RetryAfter: parseRetryAfter(response.Header.Get("Retry-After")),
		}
	}
	return raw, nil
}

// parseRetryAfter reads the Retry-After header in both documented forms:
// delay seconds or an HTTP date.
func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil {
		if seconds <= 0 {
			return 0
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		if delay := time.Until(when); delay > 0 {
			return delay
		}
	}
	return 0
}

// clip cuts a detail string to limit bytes so one hostile body cannot bloat the
// run row.
func clip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}

// jsonGet issues a GET and decodes the answer into dst.
func (c *client) jsonGet(ctx context.Context, rawURL string, headers map[string]string, dst any) error {
	body, err := c.call(ctx, func(ctx context.Context) (*http.Request, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Accept", "application/json")
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		return request, nil
	})
	if err != nil {
		return err
	}
	return decodeJSON(body, dst)
}

// jsonPost issues a POST with a JSON body and decodes the answer into dst.
func (c *client) jsonPost(ctx context.Context, rawURL string, payload any, headers map[string]string, dst any) error {
	body, err := c.call(ctx, func(ctx context.Context) (*http.Request, error) {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, strings.NewReader(string(encoded)))
		if err != nil {
			return nil, err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json")
		for key, value := range headers {
			request.Header.Set(key, value)
		}
		return request, nil
	})
	if err != nil {
		return err
	}
	return decodeJSON(body, dst)
}

// decodeJSON reads one provider answer, naming the provider in the error so a
// malformed response is traceable to its exchange.
func decodeJSON(body []byte, dst any) error {
	if len(body) == 0 {
		return fmt.Errorf("%w: пустой ответ", ErrRefused)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("%w: неожиданный ответ: %v", ErrRefused, err)
	}
	return nil
}

// joinURL appends a path to a base URL, keeping single slashes.
func joinURL(base, path string) string {
	return strings.TrimSuffix(base, "/") + path
}

// queryOf renders a query string from ordered pairs.
func queryOf(pairs ...string) string {
	values := url.Values{}
	for i := 0; i+1 < len(pairs); i += 2 {
		values.Set(pairs[i], pairs[i+1])
	}
	return "?" + values.Encode()
}
