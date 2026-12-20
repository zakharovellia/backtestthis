package quoteload_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// fakeCredentials resolves a fixed endpoint and secret per provider.
type fakeCredentials struct {
	endpoints map[string]string
	secrets   map[string]string
	missing   map[string]bool
}

func (c fakeCredentials) Endpoint(_ context.Context, provider, channel string) (string, bool, error) {
	url, ok := c.endpoints[provider+"/"+channel]
	if ok && !c.missing[provider+"/"+channel] {
		return url, true, nil
	}
	return "", false, nil
}

func (c fakeCredentials) ServiceSecret(_ context.Context, provider, field string) (string, bool, error) {
	secret, ok := c.secrets[provider+"/"+field]
	if ok && !c.missing[provider+"/"+field] {
		return secret, true, nil
	}
	return "", false, nil
}

// fakeStore is the in-memory Store: it keeps the catalog and the quote rows so
// the loader's idempotency and resume logic run against real state.
type fakeStore struct {
	mu          sync.Mutex
	catalog     map[string]quoteload.Instrument
	bounds      map[string]quoteload.Bounds
	candles     map[string][]quoteload.Candle
	upserts     int
	boundsCalls int
	failUpsert  error
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		catalog: map[string]quoteload.Instrument{},
		bounds:  map[string]quoteload.Bounds{},
		candles: map[string][]quoteload.Candle{},
	}
}

func (s *fakeStore) Endpoint(context.Context, string, string) (string, bool, error) {
	return "", false, nil
}

func (s *fakeStore) ServiceSecret(context.Context, string, string) (string, bool, error) {
	return "", false, nil
}

func (s *fakeStore) Instrument(_ context.Context, provider, symbol string) (quoteload.Instrument, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	instrument, ok := s.catalog[provider+"/"+symbol]
	return instrument, ok, nil
}

func (s *fakeStore) EnsureInstruments(_ context.Context, provider string, instruments []quoteload.Instrument) ([]quoteload.Instrument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ensured := make([]quoteload.Instrument, 0, len(instruments))
	for _, instrument := range instruments {
		key := provider + "/" + instrument.Symbol
		stored, ok := s.catalog[key]
		if ok {
			instrument.ID = stored.ID
		} else {
			instrument.ID = uuid.New()
		}
		s.catalog[key] = instrument
		ensured = append(ensured, instrument)
	}
	return ensured, nil
}

func (s *fakeStore) Bounds(_ context.Context, symbolID uuid.UUID, tf quoteload.Timeframe) (quoteload.Bounds, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.boundsCalls++
	return s.bounds[symbolID.String()+"/"+string(tf)], nil
}

func (s *fakeStore) UpsertCandles(_ context.Context, symbolID uuid.UUID, tf quoteload.Timeframe,
	candles []quoteload.Candle) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failUpsert != nil {
		return 0, s.failUpsert
	}
	key := symbolID.String() + "/" + string(tf)
	// One row per datetime, exactly as the primary key behaves.
	byTime := map[int64]quoteload.Candle{}
	for _, candle := range s.candles[key] {
		byTime[candle.Time.Unix()] = candle
	}
	for _, candle := range candles {
		byTime[candle.Time.Unix()] = candle
	}
	merged := make([]quoteload.Candle, 0, len(byTime))
	for _, candle := range byTime {
		merged = append(merged, candle)
	}
	s.candles[key] = merged
	var bounds quoteload.Bounds
	for _, candle := range merged {
		if !bounds.Exists || candle.Time.Before(bounds.Oldest) {
			bounds.Oldest = candle.Time
		}
		if !bounds.Exists || candle.Time.After(bounds.Newest) {
			bounds.Newest = candle.Time
		}
		bounds.Exists = true
	}
	s.bounds[key] = bounds
	s.upserts++
	return len(candles), nil
}

// rows is how many distinct rows the store holds for one symbol and timeframe.
func (s *fakeStore) rows(symbolID uuid.UUID, tf quoteload.Timeframe) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.candles[symbolID.String()+"/"+string(tf)])
}

// stored lists the candles the store holds for one symbol and timeframe.
func (s *fakeStore) stored(symbolID uuid.UUID, tf quoteload.Timeframe) []quoteload.Candle {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]quoteload.Candle(nil), s.candles[symbolID.String()+"/"+string(tf)]...)
}

// symbolID resolves the symbol the test asked the store for.
func (s *fakeStore) symbolID(provider, symbol string) uuid.UUID {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.catalog[provider+"/"+symbol].ID
}

// fakeSource is an exchange client driven by functions: the loader tests use it
// to control exactly what every window answers.
type fakeSource struct {
	provider  string
	intervals map[quoteload.Timeframe]quoteload.IntervalSpec
	resolve   func(symbol string) (quoteload.Instrument, error)
	catalog   []quoteload.Instrument
	candles   func(ctx context.Context, req quoteload.CandlesRequest) ([]quoteload.Candle, error)
	requests  []quoteload.CandlesRequest
	mu        sync.Mutex
}

func (s *fakeSource) Provider() string { return s.provider }

func (s *fakeSource) Resolve(_ context.Context, symbol string) (quoteload.Instrument, error) {
	return s.resolve(symbol)
}

func (s *fakeSource) Instruments(context.Context) ([]quoteload.Instrument, error) {
	return s.catalog, nil
}

func (s *fakeSource) Interval(tf quoteload.Timeframe) quoteload.IntervalSpec { return s.intervals[tf] }

func (s *fakeSource) Candles(ctx context.Context, req quoteload.CandlesRequest) ([]quoteload.Candle, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
	return s.candles(ctx, req)
}

// windows lists the requested windows in call order.
func (s *fakeSource) windows() []quoteload.CandlesRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]quoteload.CandlesRequest(nil), s.requests...)
}

// fakeReporter records every page the loader publishes and can stop the walk.
type fakeReporter struct {
	mu        sync.Mutex
	pages     int
	candles   int
	cursors   []*quoteload.Cursor
	symbols   []string
	cancelled bool
	stopAfter int
}

func (r *fakeReporter) Report(candles int, symbol string, cursor *quoteload.Cursor) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pages++
	r.candles += candles
	r.symbols = append(r.symbols, symbol)
	r.cursors = append(r.cursors, cursor)
	if r.stopAfter > 0 && r.pages >= r.stopAfter {
		r.cancelled = true
	}
	return !r.cancelled
}

func (r *fakeReporter) Cancelled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cancelled
}

// fakeClock is the fixed clock the loader derives its depth windows from.
func fakeClock(at time.Time) func() time.Time { return func() time.Time { return at } }

// candlesIn builds the newest `limit` closed candles of the window that the
// exchange still holds, one per timeframe step. It mirrors the exchanges: a
// window wider than the limit answers its newest candles, and a window older
// than the listing answers nothing.
func candlesIn(req quoteload.CandlesRequest, listed time.Time) []quoteload.Candle {
	step := req.Timeframe.Step()
	if req.To.Before(listed) {
		return nil
	}
	from := req.From
	if from.Before(listed) {
		from = listed.Truncate(step)
		if from.Before(listed) {
			from = from.Add(step)
		}
	}
	if from.After(req.To) {
		return nil
	}
	count := int(req.To.Sub(from)/step) + 1
	if req.Limit > 0 && count > req.Limit {
		from = req.To.Add(-time.Duration(req.Limit-1) * step)
		count = req.Limit
	}
	candles := make([]quoteload.Candle, 0, count)
	for at := from; !at.After(req.To); at = at.Add(step) {
		candles = append(candles, quoteload.Candle{
			Time: at, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10,
		})
	}
	return candles
}

// newTestServer starts an httptest server around one handler.
func newTestServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

// credsFor builds credentials that point a provider at the test server.
func credsFor(provider, url, secret string) fakeCredentials {
	creds := fakeCredentials{
		endpoints: map[string]string{}, secrets: map[string]string{}, missing: map[string]bool{},
	}
	creds.endpoints[provider+"/history"] = url
	creds.endpoints[provider+"/trading"] = url
	if secret != "" {
		creds.secrets[provider+"/token"] = secret
	}
	return creds
}

// mustJSON encodes a value for a stub answer.
func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

var errTest = errors.New("test failure")
