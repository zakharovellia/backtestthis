package live_test

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/live"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
)

const (
	traderToken     = "live-trader-cookie-token-01234567"
	trader2Token    = "live-trader2-cookie-token-012345"
	adminToken      = "live-admin-cookie-token-012345678"
	researcherToken = "live-researcher-cookie-token-0123"
	bearerToken     = "live-service-token-0123456789"
)

// fixture wires the full route table over fakes with the real auth
// middleware and the real symbol resolver.
type fixture struct {
	handler  http.Handler
	svc      *live.Service
	traderID uuid.UUID
	store    *fakeStore
	hot      *fakeHot
	catalog  *fakeCatalog
	redis    *fakeRedis
	sessions *fakeSessions
	accounts *fakeAccounts
	strategy live.Strategy
}

func testConfig() live.ServiceConfig {
	return live.ServiceConfig{
		Quota:    2,
		MaxHz:    1000,
		Refresh:  40 * time.Millisecond,
		EntryTTL: 90 * time.Second,
	}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	store := newFakeStore()
	hot := newFakeHot()
	catalog := newFakeCatalog()
	rdb := newFakeRedis()
	sessions := &fakeSessions{users: map[string]auth.User{}}
	accounts := &fakeAccounts{}

	svc := live.NewService(store, hot, catalog, rdb, sessions, accounts, testConfig()).
		WithTiming(live.StreamTiming{Poll: 5 * time.Millisecond, Heartbeat: 40 * time.Millisecond})

	authStore := newFakeAuthStore()
	traderID := seedUser(authStore, sessions, "live-trader", "trader", traderToken)
	seedUser(authStore, sessions, "live-trader2", "trader", trader2Token)
	seedUser(authStore, sessions, "live-admin", "admin", adminToken)
	seedUser(authStore, sessions, "live-researcher", "researcher", researcherToken)
	authStore.tokens[auth.HashToken(bearerToken)] = auth.ServiceToken{Scopes: []string{"live"}}

	strategy := live.Strategy{
		ID:          uuid.New(),
		UserID:      traderID,
		Name:        "Breakout",
		Status:      "running",
		Instruments: []live.Instrument{{Symbol: "SBER"}},
	}
	store.strategies = []live.Strategy{strategy}
	catalog.symbols["SBER"] = []market.Symbol{{Exchange: "MOEX", Symbol: "SBER", IsActive: true}}
	catalog.symbols["GAZP"] = []market.Symbol{{Exchange: "MOEX", Symbol: "GAZP", IsActive: true}}
	catalog.symbols["OLD"] = []market.Symbol{{Exchange: "MOEX", Symbol: "OLD", IsActive: false}}
	catalog.symbols["DUP"] = []market.Symbol{
		{Exchange: "MOEX", Symbol: "DUP", IsActive: true},
		{Exchange: "SPB", Symbol: "DUP", IsActive: true},
	}

	handler := server.New(server.Deps{
		Auth: auth.NewService(authStore, nil, nil, auth.ServiceConfig{}),
		Live: svc,
	})
	return &fixture{
		handler: handler, svc: svc, traderID: traderID, store: store, hot: hot,
		catalog: catalog, redis: rdb, sessions: sessions, accounts: accounts, strategy: strategy,
	}
}

func seedUser(store *fakeAuthStore, sessions *fakeSessions, login, role, token string) uuid.UUID {
	id := uuid.New()
	user := auth.User{ID: id, Login: login, Role: role, IsAllowed: true}
	store.users = append(store.users, user)
	store.sessions[auth.HashToken(token)] = auth.Session{UserID: id, ExpiresAt: time.Now().Add(time.Hour)}
	sessions.users[token] = user
	return id
}

type requestOption func(*http.Request)

func withCookie(token string) requestOption {
	return func(r *http.Request) { r.Header.Set("Cookie", "bt_session="+token) }
}

func withBearer(token string) requestOption {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func (f *fixture) request(t *testing.T, method, target string, body []byte, opts ...requestOption) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, opt := range opts {
		opt(req)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

// sseBar mirrors the bar payload shape the dashboard parser accepts.
type sseBar struct {
	Symbol    string       `json:"symbol"`
	Interval  string       `json:"interval"`
	Bar       sseBarCandle `json:"bar"`
	UpdatedAt string       `json:"updated_at"`
	Closed    bool         `json:"closed"`
}

// sseBarCandle is one candle of a bar payload.
type sseBarCandle struct {
	Datetime string  `json:"datetime"`
	Open     float64 `json:"open"`
	High     float64 `json:"high"`
	Low      float64 `json:"low"`
	Close    float64 `json:"close"`
	Volume   float64 `json:"volume"`
}

// strictUnmarshal parses bar JSON with the dashboard parser's
// strictness: candles must carry finite numbers, every named field the
// parser reads must be present and well typed.
func strictUnmarshal(t *testing.T, data string, dst *sseBar) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		t.Fatalf("bar %q rejected: %v", data, err)
	}
	if !decZero(t, dec) {
		t.Fatalf("bar %q has trailing tokens", data)
	}
	for _, value := range []float64{dst.Bar.Open, dst.Bar.High, dst.Bar.Low, dst.Bar.Close, dst.Bar.Volume} {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			t.Fatalf("bar %q has a non-finite candle field", data)
		}
	}
	if dst.Bar.Datetime == "" || dst.Symbol == "" || dst.Interval == "" || dst.UpdatedAt == "" {
		t.Fatalf("bar %q misses identity fields", data)
	}
}

func decZero(t *testing.T, dec *json.Decoder) bool {
	t.Helper()
	var extra any
	return dec.Decode(&extra) != nil
}

// expectBar asserts one bar frame is byte-exact against the expected
// payload and parses with the dashboard's strictness.
func expectBar(t *testing.T, f frame, want string) string {
	t.Helper()
	var bar sseBar
	strictUnmarshal(t, f.data, &bar)
	if f.data != want {
		t.Fatalf("bar frame\n got: %s\nwant: %s", f.data, want)
	}
	return f.data
}

func strategyBody(id uuid.UUID) []byte {
	return []byte(`{"strategy_id":"` + id.String() + `"}`)
}
