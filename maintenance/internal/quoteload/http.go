package quoteload

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// RetryPolicy is one exchange client's retry and timeout behaviour. A zero
// field takes its production default, so a caller overrides only what it needs
// to shorten.
type RetryPolicy struct {
	// Attempts is how many times one request is sent in total.
	Attempts int
	// BaseDelay is the first pause between two attempts; every later pause
	// doubles it up to MaxDelay.
	BaseDelay time.Duration
	// MaxDelay bounds the exponential backoff. In production a longer
	// Retry-After is honoured up to two minutes; a sub-second MaxDelay (a test)
	// clips it instead.
	MaxDelay time.Duration
	// InflightTimeout bounds one attempt: a hung connection must not hold the
	// whole run.
	InflightTimeout time.Duration
}

// withDefaults fills every zero field with the production value.
func (p RetryPolicy) withDefaults() RetryPolicy {
	if p.Attempts <= 0 {
		p.Attempts = 6
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = 500 * time.Millisecond
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = 30 * time.Second
	}
	if p.InflightTimeout <= 0 {
		p.InflightTimeout = 60 * time.Second
	}
	return p
}

// errAttemptTimeout marks one attempt the inflight timeout cut off. It must not
// be reported as the run context's DeadlineExceeded: the attempt is retried,
// while the run's own deadline is final.
var errAttemptTimeout = errors.New("превышено время ожидания ответа биржи")

// errTransient marks a network failure worth another attempt.
var errTransient = errors.New("временная ошибка соединения с биржей")

// transientError marks one attempt that failed on the network. Unwrap reports
// errTransient, never the underlying network error, so a caller retrying on
// errTransient cannot mistake an attempt timeout for the run's deadline.
type transientError struct {
	exchange string
	err      error
}

func (e *transientError) Error() string { return fmt.Sprintf("%s: %v", e.exchange, e.err) }

func (e *transientError) Unwrap() error { return errTransient }

// responseLimit caps one response body. A thousand-candle page of any of the
// three exchanges is well under a couple of megabytes; the margin covers a
// full instrument listing.
const responseLimit = 32 << 20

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

// client performs the paced, retried JSON calls of one exchange.
type client struct {
	http *http.Client
	name string
	pace pacer
	// retry is the client's retry and timeout policy, filled with production
	// defaults at construction and replaceable per instance.
	retry RetryPolicy
	// closeConn sends Connection: close on every request. The Finam gateway
	// drops a reused keep-alive connection after about fifteen requests, so a
	// cursor walk of dozens of pages loses a page with unexpected EOF.
	closeConn bool
	// refusal recognises a body the exchange sends with an error status to refuse
	// a request it understood — Hyperliquid answers an unknown coin with HTTP 500
	// and the literal body "null". Such an answer is final: retrying cannot help.
	refusal func(status int, body string) error
}

// newClient builds the client of one exchange with its request interval.
func newClient(name string, interval time.Duration, httpClient *http.Client) *client {
	defaults := RetryPolicy{}.withDefaults()
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 2 * defaults.InflightTimeout}
	}
	return &client{
		http:  httpClient,
		name:  name,
		pace:  pacer{interval: interval},
		retry: defaults,
	}
}

// call performs one request with pacing, retries, and a bounded body read.
// build returns a fresh request per attempt, because a request body can be
// read only once. On success call returns the body of a 2xx answer; every
// other outcome is an error wrapping ErrStatus, ErrRefused, or the context
// error.
func (c *client) call(ctx context.Context, build func(ctx context.Context) (*http.Request, error)) ([]byte, error) {
	for attempt := 1; ; attempt++ {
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
		var status *statusError
		retryable := errors.Is(err, errTransient) ||
			(errors.As(err, &status) && status.retryable())
		if !retryable || attempt >= c.retry.Attempts {
			return nil, err
		}
		var retryAfter time.Duration
		if status != nil {
			retryAfter = status.RetryAfter
		}
		slog.Warn("quoteload: exchange call failed, retrying",
			"exchange", c.name, "attempt", attempt,
			"retry_after", retryAfter.Round(time.Millisecond), "error", err)
		if err := c.sleepBefore(ctx, attempt, retryAfter); err != nil {
			return nil, err
		}
	}
}

// once is one attempt: send the request and read the answer within the inflight
// timeout. A documented refusal returns before the status error, so it is never
// retried.
func (c *client) once(ctx context.Context, build func(ctx context.Context) (*http.Request, error)) ([]byte, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, c.retry.InflightTimeout)
	defer cancel()

	request, err := build(attemptCtx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.name, err)
	}
	request.Close = c.closeConn
	response, err := c.http.Do(request)
	if err != nil {
		return nil, c.attemptError(ctx, attemptCtx, err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, responseLimit))
	if err != nil {
		return nil, c.attemptError(ctx, attemptCtx, err)
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		status := &statusError{
			Status:     response.StatusCode,
			Body:       clip(strings.TrimSpace(string(raw)), 300),
			RetryAfter: parseRetryAfter(response.Header.Get("Retry-After")),
		}
		if c.refusal != nil {
			if refused := c.refusal(status.Status, status.Body); refused != nil {
				return nil, refused
			}
		}
		return nil, status
	}
	return raw, nil
}

// attemptError classifies a failed attempt against the run context and the
// attempt timeout, in that order. The run's cancellation and deadline are
// final; an attempt timeout and a network failure are transient.
func (c *client) attemptError(ctx, attemptCtx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if attemptCtx.Err() != nil {
		return &transientError{exchange: c.name, err: errAttemptTimeout}
	}
	if isTransientNetError(err) {
		return &transientError{exchange: c.name, err: err}
	}
	return fmt.Errorf("%s: %w", c.name, err)
}

// isTransientNetError reports whether a failed attempt is worth retrying. A
// certificate problem is not: retrying cannot fix the trust store and only
// hides the misconfiguration.
func isTransientNetError(err error) bool {
	var verification *tls.CertificateVerificationError
	var authority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	if errors.As(err, &verification) || errors.As(err, &authority) ||
		errors.As(err, &invalid) || errors.As(err, &hostname) {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.EPIPE)
}

// sleepBefore pauses before the next attempt: the Retry-After the exchange
// sent, or a jittered exponential backoff otherwise. A sub-second MaxDelay (a
// test) clips a Retry-After too, while production honours it up to two minutes.
func (c *client) sleepBefore(ctx context.Context, attempt int, retryAfter time.Duration) error {
	delay := retryAfter
	if delay > 0 {
		limit := c.retry.MaxDelay
		if limit >= time.Second {
			limit = max(limit, 2*time.Minute)
		}
		if delay > limit {
			delay = limit
		}
	} else {
		delay = c.retry.BaseDelay
		for i := 1; i < attempt; i++ {
			delay *= 2
			if delay >= c.retry.MaxDelay {
				delay = c.retry.MaxDelay
				break
			}
		}
		// Half the delay plus up to the other half: every retry differs.
		delay = delay/2 + time.Duration(rand.Int64N(int64(delay/2)+1))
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
// run row. The cut backs off to a rune boundary, so a multi-byte error stays
// valid UTF-8.
func clip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…"
}

// page is one answer of a cursor walk: the items and the cursor of the next
// page, empty once the list ended.
type page[T any] struct {
	Items []T
	Next  string
}

// walkPages follows a cursor list until the exchange reports no next page. It
// refuses a cursor that repeats and a walk longer than maxPages, so a broken
// answer cannot loop forever.
func walkPages[T any](ctx context.Context, exchange string, maxPages int,
	fetch func(ctx context.Context, cursor string) (page[T], error)) ([]T, error) {
	items := []T{}
	seen := map[string]bool{}
	cursor := ""
	for number := 1; ; number++ {
		result, err := fetch(ctx, cursor)
		if err != nil {
			return nil, err
		}
		items = append(items, result.Items...)
		cursor = result.Next
		if cursor == "" {
			return items, nil
		}
		if seen[cursor] || number >= maxPages {
			return nil, fmt.Errorf("%w: %s не закончил список инструментов за %d страниц",
				ErrRefused, exchange, number)
		}
		seen[cursor] = true
	}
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
