package quoteload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/finamcatalog"
)

// finamProvider is the provider code of the Finam REST client.
const finamProvider = "finam"

// Finam request pacing: the REST documentation states a limit of 200 requests
// per minute for every endpoint, so 300 ms between two calls keeps the whole
// backfill inside the budget.
const finamRequestInterval = 300 * time.Millisecond

// Finam history depth is documented per timeframe: one-minute bars reach back
// 7 days, daily bars 365 days. Anything older is simply absent, so the loader
// clamps the requested window instead of walking into an empty answer.
const (
	finamMinuteDepth = 7 * 24 * time.Hour
	finamDailyDepth  = 365 * 24 * time.Hour
)

// finam limits are the candle counts the loader slices its requests with. The
// API documents no per-request cap, so the page sizes follow the depth the
// timeframe can hold: a day of minutes and a year of daily bars, which is also
// how the streamer's own gap fill calls the endpoint.
const (
	finamMinuteLimit = 1440
	finamDailyLimit  = 366
)

// finamSessionTTL bounds the reuse of one session JWT. The API does not
// publish the token lifetime; a 401 re-opens the session, and the TTL only
// keeps a long run from re-opening one per call.
const finamSessionTTL = 10 * time.Minute

// finamMaxPages bounds the cursor walk of one listing: the live listing takes
// about fifty pages, so the cap only catches a cursor that never ends.
const finamMaxPages = 200

// finamAsset is one row of GET /v1/assets/all.
type finamAsset struct {
	Symbol     string  `json:"symbol"`
	Ticker     string  `json:"ticker"`
	MIC        string  `json:"mic"`
	Type       *string `json:"type"`
	IsArchived bool    `json:"is_archived"`
}

type finamAssets struct {
	Assets     []finamAsset `json:"assets"`
	NextCursor string       `json:"next_cursor"`
}

// finamSession is the answer of POST /v1/sessions.
type finamSession struct {
	Token string `json:"token"`
}

// finamAmount is the wrapper the API puts around every price: {"value":"12.3"}.
type finamAmount struct {
	Value string `json:"value"`
}

// finamBar is one row of GET /v1/instruments/{symbol}/bars. is_data_snapshot
// marks the bar of the minute still forming, so it is not stored.
type finamBar struct {
	Timestamp      string       `json:"timestamp"`
	Open           finamAmount  `json:"open"`
	High           finamAmount  `json:"high"`
	Low            finamAmount  `json:"low"`
	Close          finamAmount  `json:"close"`
	Volume         *finamAmount `json:"volume"`
	IsDataSnapshot bool         `json:"is_data_snapshot"`
}

type finamBars struct {
	Symbol string     `json:"symbol"`
	Bars   []finamBar `json:"bars"`
}

// finamError is the refusal body of a 4xx answer: {"code":16,"message":"…"}.
type finamError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Finam is the client of the Finam REST market data API. It opens a session
// JWT from the platform connection's token and re-opens it when the API
// reports the session expired.
type Finam struct {
	client *client
	creds  Credentials
	now    func() time.Time

	mu       sync.Mutex
	base     string
	secret   string
	jwt      string
	jwtUntil time.Time
}

// NewFinam builds the Finam client over its credentials and HTTP client.
func NewFinam(creds Credentials, httpClient *http.Client) *Finam {
	finamClient := newClient(finamProvider, finamRequestInterval, httpClient)
	// The Finam gateway drops a reused keep-alive connection after about fifteen
	// requests, and the listing walk spans dozens of pages; every request opens
	// its own connection instead of losing a page with unexpected EOF.
	finamClient.closeConn = true
	return &Finam{
		client: finamClient,
		creds:  creds,
		now:    time.Now,
	}
}

// Provider returns the provider code.
func (*Finam) Provider() string { return finamProvider }

// Resolve builds the catalog identity of a job symbol. Finam names an
// instrument as ticker@mic; a bare ticker means the Moscow exchange. Both
// markets the catalog accepts (MISX stocks and RTSX futures) resolve onto
// MOEX; a MIC the catalog does not map is refused.
func (*Finam) Resolve(symbol string) (Instrument, error) {
	ticker, mic := splitFinamSymbol(symbol)
	mic = firstNonEmpty(mic, finamcatalog.MICMoscow)
	if ticker == "" {
		return Instrument{}, fmt.Errorf("%w: пустой символ Finam", ErrRefused)
	}
	exchange, ok := finamcatalog.Exchange(mic)
	if !ok {
		return Instrument{}, fmt.Errorf(
			"%w: Finam-загрузчик ведёт только площадки %s и %s, символ %q называет %s",
			ErrRefused, finamcatalog.MICMoscow, finamcatalog.MICDerivatives, symbol, mic)
	}
	return Instrument{
		Exchange:       exchange,
		Symbol:         ticker,
		ExternalSymbol: ticker,
		ExternalMarket: mic,
	}, nil
}

// splitFinamSymbol splits ticker@mic, ignoring the case and an empty part.
func splitFinamSymbol(symbol string) (ticker, mic string) {
	ticker, mic, _ = strings.Cut(strings.ToUpper(strings.TrimSpace(symbol)), "@")
	return strings.TrimSpace(ticker), strings.TrimSpace(mic)
}

// joinFinamSymbol renders the ticker@mic name the API expects.
func joinFinamSymbol(instrument Instrument) string {
	if instrument.ExternalMarket == "" {
		return instrument.ExternalSymbol
	}
	return instrument.ExternalSymbol + "@" + instrument.ExternalMarket
}

// Instruments lists the tradable assets of the API in one cursor walk and
// keeps only the classes the platform trades: Moscow stocks and futures (see
// finamcatalog).
func (f *Finam) Instruments(ctx context.Context) ([]Instrument, error) {
	instruments := []Instrument{}
	seen := map[string]bool{}
	cursor := ""
	for page := 1; ; page++ {
		query := url.Values{}
		query.Set("only_active", "true")
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		var listing finamAssets
		err := f.get(ctx, "/v1/assets/all", query, &listing)
		if isExpiredSession(err) {
			// An expired session in the middle of the walk is dropped and the
			// same page is asked once more.
			f.forgetSession()
			err = f.get(ctx, "/v1/assets/all", query, &listing)
		}
		if err != nil {
			return nil, err
		}
		for _, asset := range listing.Assets {
			if asset.IsArchived || asset.Ticker == "" {
				continue
			}
			exchange, ok := finamcatalog.Keep(asset.MIC, asset.Type)
			if !ok {
				continue
			}
			ticker := strings.ToUpper(asset.Ticker)
			instruments = append(instruments, Instrument{
				Exchange:       exchange,
				Symbol:         ticker,
				ExternalSymbol: ticker,
				ExternalMarket: asset.MIC,
				Kind:           asset.Type,
			})
		}
		next := strings.TrimSpace(listing.NextCursor)
		if next == "" || next == "0" {
			break
		}
		if seen[next] || page >= finamMaxPages {
			return nil, fmt.Errorf("%w: Finam не закончил список инструментов за %d страниц", ErrRefused, page)
		}
		seen[next] = true
		cursor = next
	}
	if len(instruments) == 0 {
		return nil, fmt.Errorf("%w: Finam вернул пустой список инструментов", ErrRefused)
	}
	return instruments, nil
}

// Interval describes how the API serves one stored timeframe.
func (*Finam) Interval(tf Timeframe) IntervalSpec {
	if tf == Daily {
		return IntervalSpec{Name: "TIME_FRAME_D", Limit: finamDailyLimit, Depth: finamDailyDepth}
	}
	return IntervalSpec{Name: "TIME_FRAME_M1", Limit: finamMinuteLimit, Depth: finamMinuteDepth}
}

// Candles reads the closed bars of the inclusive window.
func (f *Finam) Candles(ctx context.Context, req CandlesRequest) ([]Candle, error) {
	query := url.Values{}
	query.Set("timeframe", f.Interval(req.Timeframe).Name)
	query.Set("interval.start_time", req.From.UTC().Format(time.RFC3339))
	query.Set("interval.end_time", req.To.Add(req.Timeframe.Step()).UTC().Format(time.RFC3339))
	path := "/v1/instruments/" + url.PathEscape(joinFinamSymbol(req.Instrument)) + "/bars?" + query.Encode()

	var response finamBars
	err := f.get(ctx, path, nil, &response)
	if isExpiredSession(err) {
		// An expired session is not a refusal of the instrument: drop the cached
		// JWT, open a new one, and repeat the same page once.
		f.forgetSession()
		err = f.get(ctx, path, nil, &response)
	}
	if err != nil {
		return nil, err
	}
	candles := make([]Candle, 0, len(response.Bars))
	for _, bar := range response.Bars {
		if bar.IsDataSnapshot {
			continue
		}
		candle, ok := finamCandle(bar)
		if !ok {
			continue
		}
		candles = append(candles, candle)
	}
	return candles, nil
}

// finamCandle converts one bar, dropping the rows with a malformed timestamp
// or a missing price: the loader never invents a candle.
func finamCandle(bar finamBar) (Candle, bool) {
	stamp, err := time.Parse(time.RFC3339, bar.Timestamp)
	if err != nil {
		return Candle{}, false
	}
	open, ok := parseFloat(bar.Open.Value)
	if !ok {
		return Candle{}, false
	}
	high, ok := parseFloat(bar.High.Value)
	if !ok {
		return Candle{}, false
	}
	low, ok := parseFloat(bar.Low.Value)
	if !ok {
		return Candle{}, false
	}
	closePrice, ok := parseFloat(bar.Close.Value)
	if !ok {
		return Candle{}, false
	}
	volume := 0.0
	if bar.Volume != nil {
		volume, _ = parseFloat(bar.Volume.Value)
	}
	return Candle{
		Time:   stamp.UTC(),
		Open:   open,
		High:   high,
		Low:    low,
		Close:  closePrice,
		Volume: volume,
	}, true
}

// isExpiredSession reports whether the error is the API's 401 answer, which both
// a stale session and a wrong token produce; the caller re-opens the session once
// and only a second 401 is final.
func isExpiredSession(err error) bool {
	return err != nil && errors.Is(err, errFinamUnauthorized)
}

// errFinamUnauthorized marks the API's 401 answer. It wraps ErrRefused, so a
// second 401 is reported like every other refusal.
var errFinamUnauthorized = fmt.Errorf("%w: сессия Finam истекла", ErrRefused)

// get performs one authorized request and decodes the answer. A 4xx or 5xx
// answer with a Finam error body becomes ErrRefused with the API message, so an
// expired session is reported as such and not retried blindly.
func (f *Finam) get(ctx context.Context, path string, query url.Values, dst any) error {
	base, secret, err := f.credentials(ctx)
	if err != nil {
		return err
	}
	jwt, err := f.session(ctx, base, secret)
	if err != nil {
		return err
	}
	address := joinURL(base, path)
	if query != nil {
		address += "?" + query.Encode()
	}
	err = f.client.jsonGet(ctx, address, map[string]string{"Authorization": "Bearer " + jwt}, dst)
	if err == nil {
		return nil
	}
	var status *statusError
	if !errors.As(err, &status) {
		return err
	}
	// The API answers 401 for an expired session and 400/404 for a symbol or
	// interval it does not serve. Both bodies carry a machine-readable code.
	if status.Status == http.StatusUnauthorized {
		return fmt.Errorf("%w: %v", errFinamUnauthorized, err)
	}
	var body finamError
	if json.Unmarshal([]byte(status.Body), &body) == nil && strings.TrimSpace(body.Message) != "" {
		return fmt.Errorf("%w: Finam ответил %d: %s", ErrRefused, status.Status, strings.TrimSpace(body.Message))
	}
	return err
}

// credentials resolves and caches the endpoint URL and the API token.
func (f *Finam) credentials(ctx context.Context) (base, secret string, err error) {
	f.mu.Lock()
	base, secret = f.base, f.secret
	f.mu.Unlock()
	if base != "" && secret != "" {
		return base, secret, nil
	}
	base, err = endpointOf(ctx, f.creds, finamProvider, "history")
	if err != nil {
		return "", "", err
	}
	secret, ok, err := f.creds.ServiceSecret(ctx, finamProvider, "token")
	if err != nil {
		return "", "", err
	}
	if !ok || secret == "" {
		return "", "", fmt.Errorf("%w: у провайдера %s нет служебного подключения с секретом token",
			ErrNotConfigured, finamProvider)
	}
	f.mu.Lock()
	f.base, f.secret = base, secret
	f.mu.Unlock()
	return base, secret, nil
}

// session returns a cached JWT or opens a new one.
func (f *Finam) session(ctx context.Context, base, secret string) (string, error) {
	f.mu.Lock()
	jwt, until := f.jwt, f.jwtUntil
	f.mu.Unlock()
	if jwt != "" && f.now().Before(until) {
		return jwt, nil
	}
	var opened finamSession
	payload := map[string]string{"secret": secret}
	if err := f.client.jsonPost(ctx, joinURL(base, "/v1/sessions"), payload, nil, &opened); err != nil {
		return "", fmt.Errorf("%w: сессия Finam: %v", ErrNotConfigured, sanitize(err, secret))
	}
	if opened.Token == "" {
		return "", fmt.Errorf("%w: Finam не выдал токен сессии", ErrNotConfigured)
	}
	f.mu.Lock()
	f.jwt, f.jwtUntil = opened.Token, f.now().Add(finamSessionTTL)
	f.mu.Unlock()
	return opened.Token, nil
}

// forgetSession drops the cached JWT after the API reports it expired.
func (f *Finam) forgetSession() {
	f.mu.Lock()
	f.jwt, f.jwtUntil = "", time.Time{}
	f.mu.Unlock()
}

// firstNonEmpty returns the first non-empty value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// ptr returns a pointer to the value.
func ptr[T any](value T) *T { return &value }
