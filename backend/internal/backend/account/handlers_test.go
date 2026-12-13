package account_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
)

const (
	adminToken      = "admin-cookie-token-0123456789"
	traderToken     = "trader-cookie-token-012345678"
	trader2Token    = "trader2-cookie-token-01234567"
	researcherToken = "researcher-cookie-token-01234"
	bearerToken     = "svc-account-token-012345678"
)

var (
	errRedisDown = errors.New("redis down")
	errStoreDown = errors.New("store down")
)

// summaryJSON mirrors the wire shape of one account summary.
type summaryJSON struct {
	AccountID         string    `json:"account_id"`
	Provider          string    `json:"provider"`
	Label             string    `json:"label"`
	ExternalAccountID string    `json:"external_account_id"`
	Currency          string    `json:"currency"`
	Equity            *float64  `json:"equity"`
	DayPnl            *float64  `json:"day_pnl"`
	OpenPnl           *float64  `json:"open_pnl"`
	MarginPct         *float64  `json:"margin_pct"`
	EquityHistory     []history `json:"equity_history"`
}

type history struct {
	At     string   `json:"at"`
	Equity *float64 `json:"equity"`
}

type summariesJSON struct {
	Accounts []summaryJSON `json:"accounts"`
}

// fixture wires the account handlers over the real providers service
// and the fakes, and returns the pieces the tests adjust per case.
type fixture struct {
	handler    http.Handler
	provStore  *fakeProviderStore
	snapStore  *fakeSnapshotStore
	cache      *fakeCache
	traderID   uuid.UUID
	finam      providers.Account
	platform   providers.Account
	tinvest    providers.Account
	bybit      providers.Account
	finamHits  *int
	tinvestHit *int
}

// newFixture builds the full route table over fakes with the real
// providers.Service deciding visibility. The trader owns a finam and a
// bybit account, the admin sees the platform hyperliquid account, and
// trader2 owns the t-invest account. The provider endpoints point at
// fresh per-test stubs the caller registers.
func newFixture(t *testing.T, cacheTTL, snapshotInterval time.Duration) *fixture {
	t.Helper()
	v := testVault()
	provStore := newFakeProviderStore(v)
	snapStore := newFakeSnapshotStore()
	cache := newFakeCache(cacheTTL)

	finamHits, tinvestHits := 0, 0
	providerStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/sessions":
			_, _ = w.Write([]byte(`{"token":"jwt"}`))
		case strings.HasSuffix(r.URL.Path, "/summary"):
			finamHits++
			_, _ = w.Write([]byte(`{"equity":"1250000.50","day_pnl":"-1500.25","open_pnl":"3200.75","margin_pct":"12.5"}`))
		case r.URL.Path == "/v1/portfolio":
			tinvestHits++
			_, _ = w.Write([]byte(`{"equity":240000.5,"day_pnl":-1200.25,"open_pnl":8100.75,"margin_pct":18.4}`))
		case r.URL.Path == "/info":
			_, _ = w.Write([]byte(`{"marginSummary":{"accountValue":"1000.0","totalMarginUsed":"250.0"},
				"assetPositions":[{"position":{"unrealizedPnl":"12.5"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(providerStub.Close)
	provStore.endpoints["finam/trading"] = providerStub.URL
	provStore.endpoints["t-invest/trading"] = providerStub.URL
	provStore.endpoints["hyperliquid/trading"] = providerStub.URL

	authStore := newFakeAuthStore()
	seedAuthUser(authStore, "boss", "admin", adminToken)
	trader := seedAuthUser(authStore, "worker", "trader", traderToken)
	trader2 := seedAuthUser(authStore, "worker2", "trader", trader2Token)
	seedAuthUser(authStore, "watcher", "researcher", researcherToken)
	authStore.tokens[auth.HashToken(bearerToken)] = auth.ServiceToken{Label: "svc", Scopes: []string{"account"}}

	finamConnection := provStore.insertConnection("finam", &trader.ID, "finam-secret-token")
	bybitConnection := provStore.insertConnection("bybit", &trader.ID, "")
	platformConnection := provStore.insertConnection("hyperliquid", nil, "")
	tinvestConnection := provStore.insertConnection("t-invest", &trader2.ID, "")

	finam := provStore.insertAccount(finamConnection.ID, "finam", "FIN-1", "Основной", "RUB")
	bybit := provStore.insertAccount(bybitConnection.ID, "bybit", "BB-1", "Bybit", "USDT")
	platform := provStore.insertAccount(platformConnection.ID, "hyperliquid", "0xabc", "Platform", "USDC")
	tinvest := provStore.insertAccount(tinvestConnection.ID, "t-invest", "TI-1", "Инвест", "RUB")

	providerSvc := providers.NewService(provStore, v, nil, nil)
	accountSvc := account.NewService(providerSvc, snapStore, cache, cacheTTL, snapshotInterval)
	handler := server.New(server.Deps{
		Auth:      auth.NewService(authStore, nil, nil, auth.ServiceConfig{}),
		Account:   accountSvc,
		Providers: providerSvc,
	})
	return &fixture{
		handler: handler, provStore: provStore, snapStore: snapStore, cache: cache,
		traderID: trader.ID, finam: finam, platform: platform, tinvest: tinvest, bybit: bybit,
		finamHits: &finamHits, tinvestHit: &tinvestHits,
	}
}

func doRequest(t *testing.T, handler http.Handler, method, target string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for _, opt := range opts {
		opt(req)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func withCookie(token string) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token}) }
}

func withBearer(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func assertStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status %d, want %d (body: %s)", rec.Code, want, rec.Body.String())
	}
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var view T
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("body %q does not decode: %v", rec.Body.String(), err)
	}
	return view
}

func TestAccountRoleMatrix(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)

	anonymous := []struct{ name, path string }{
		{"summaries", "/api/FetchAccountSummaries"},
		{"summary", "/api/FetchAccountSummary?account_id=" + f.finam.ID.String()},
	}
	for _, route := range anonymous {
		req := doRequest(t, f.handler, http.MethodGet, route.path)
		assertStatus(t, req, http.StatusUnauthorized)
	}

	routes := []string{"/api/FetchAccountSummaries", "/api/FetchAccountSummary?account_id=" + f.finam.ID.String()}
	for _, route := range routes {
		rec := doRequest(t, f.handler, http.MethodGet, route, withCookie(researcherToken))
		assertStatus(t, rec, http.StatusForbidden)
		rec = doRequest(t, f.handler, http.MethodGet, route, withBearer(bearerToken))
		assertStatus(t, rec, http.StatusForbidden)
	}

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(adminToken))
	assertStatus(t, rec, http.StatusOK)
	rec = doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	rec = doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id="+f.finam.ID.String(), withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
}

func TestAccountVisibility(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	traderList := decodeBody[summariesJSON](t, rec)
	if len(traderList.Accounts) != 2 {
		t.Fatalf("trader accounts = %d, want finam and bybit", len(traderList.Accounts))
	}
	ids := map[string]bool{}
	for _, a := range traderList.Accounts {
		ids[a.AccountID] = true
	}
	if !ids[f.finam.ID.String()] || !ids[f.bybit.ID.String()] {
		t.Fatalf("trader list misses own accounts: %+v", traderList.Accounts)
	}
	if ids[f.platform.ID.String()] {
		t.Fatal("platform account leaked into the trader list")
	}

	rec = doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(adminToken))
	assertStatus(t, rec, http.StatusOK)
	adminList := decodeBody[summariesJSON](t, rec)
	if len(adminList.Accounts) != 1 || adminList.Accounts[0].AccountID != f.platform.ID.String() {
		t.Fatalf("admin list = %+v, want the platform account only", adminList.Accounts)
	}

	rec = doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id="+f.finam.ID.String(), withCookie(trader2Token))
	assertStatus(t, rec, http.StatusNotFound)
}

func TestAccountSummariesMetrics(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	list := decodeBody[summariesJSON](t, rec)
	for _, a := range list.Accounts {
		if a.AccountID != f.finam.ID.String() {
			continue
		}
		if a.Provider != "finam" || a.Label != "Основной" || a.Currency != "RUB" || a.ExternalAccountID != "FIN-1" {
			t.Fatalf("finam identity = %+v", a)
		}
		if a.Equity == nil || *a.Equity != 1250000.5 || a.DayPnl == nil || *a.DayPnl != -1500.25 {
			t.Fatalf("finam metrics = %+v", a)
		}
		if a.OpenPnl == nil || *a.OpenPnl != 3200.75 || a.MarginPct == nil || *a.MarginPct != 12.5 {
			t.Fatalf("finam metrics = %+v", a)
		}
	}
	if *f.finamHits != 1 {
		t.Fatalf("finam stub hits = %d, want 1", *f.finamHits)
	}
	// The bybit account degrades to zero metrics in the list.
	for _, a := range list.Accounts {
		if a.AccountID == f.bybit.ID.String() && (a.Equity != nil || a.DayPnl != nil || a.OpenPnl != nil || a.MarginPct != nil) {
			t.Fatalf("bybit metrics must be null: %+v", a)
		}
	}
}

func TestAccountSummaryDTOShape(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	var raw struct {
		Accounts []map[string]json.RawMessage `json:"accounts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{
		"account_id": true, "provider": true, "label": true, "external_account_id": true,
		"currency": true, "equity": true, "day_pnl": true, "open_pnl": true,
		"margin_pct": true, "equity_history": true,
	}
	for _, a := range raw.Accounts {
		for key := range a {
			if !allowed[key] {
				t.Fatalf("unexpected key %q", key)
			}
		}
	}
	var bybit map[string]json.RawMessage
	for _, a := range raw.Accounts {
		if string(a["account_id"]) == `"`+f.bybit.ID.String()+`"` {
			bybit = a
		}
	}
	if bybit == nil {
		t.Fatal("bybit summary missing")
	}
	if string(bybit["equity"]) != "null" || string(bybit["margin_pct"]) != "null" {
		t.Fatalf("bybit nulls: %s %s", bybit["equity"], bybit["margin_pct"])
	}
	if string(bybit["equity_history"]) != "[]" {
		t.Fatalf("equity_history = %s, want []", bybit["equity_history"])
	}
}

func TestAccountSummaryQueryValidation(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary", withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	if !strings.Contains(rec.Body.String(), "Не указан счёт") {
		t.Fatalf("body: %s", rec.Body.String())
	}
	rec = doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id=not-a-uuid", withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	if !strings.Contains(rec.Body.String(), "Некорректный идентификатор счёта: not-a-uuid") {
		t.Fatalf("body: %s", rec.Body.String())
	}
}

func TestAccountCache(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	first := *f.finamHits
	rec = doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	if *f.finamHits != first {
		t.Fatalf("second read hit the provider: %d -> %d", first, *f.finamHits)
	}
	if f.snapStore.snapshotCount(f.finam.ID) != 1 {
		t.Fatalf("cache hit inserted snapshots: %d", f.snapStore.snapshotCount(f.finam.ID))
	}
}

func TestAccountCacheTTLExpiry(t *testing.T) {
	f := newFixture(t, 40*time.Millisecond, time.Hour)

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	first := *f.finamHits
	time.Sleep(60 * time.Millisecond)
	rec = doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	if *f.finamHits != first+1 {
		t.Fatalf("expired entry was not refreshed: %d -> %d", first, *f.finamHits)
	}
}

func TestAccountCacheFailureFallsThrough(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)
	f.cache.getErr = errRedisDown

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	list := decodeBody[summariesJSON](t, rec)
	if *f.finamHits != 1 {
		t.Fatalf("provider not consulted on a cache failure: %d", *f.finamHits)
	}
	for _, a := range list.Accounts {
		if a.AccountID == f.finam.ID.String() && (a.Equity == nil || *a.Equity != 1250000.5) {
			t.Fatalf("finam metrics degraded: %+v", a)
		}
	}
}

func TestAccountSnapshots(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)

	// First read: no snapshot exists, the fresh metrics are stored.
	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	if f.snapStore.snapshotCount(f.finam.ID) != 1 {
		t.Fatalf("snapshots = %d, want 1", f.snapStore.snapshotCount(f.finam.ID))
	}

	// A stale snapshot inside the interval is not replaced.
	stale := time.Now().UTC().Add(-10 * time.Minute)
	f.snapStore.lastAt[f.finam.ID] = stale
	f.snapStore.lastExists[f.finam.ID] = true
	second := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id="+f.finam.ID.String(), withCookie(traderToken))
	assertStatus(t, second, http.StatusOK)
	if f.snapStore.snapshotCount(f.finam.ID) != 1 {
		t.Fatalf("fresh read inside the interval stored a snapshot")
	}

	// A snapshot older than the interval is replaced with the fresh metrics.
	f.snapStore.lastAt[f.finam.ID] = time.Now().UTC().Add(-2 * time.Hour)
	f.cache.entries = map[uuid.UUID]cacheEntry{}
	rec = doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id="+f.finam.ID.String(), withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	if f.snapStore.snapshotCount(f.finam.ID) != 2 {
		t.Fatalf("stale read did not store a snapshot: %d", f.snapStore.snapshotCount(f.finam.ID))
	}
}

func TestAccountSnapshotFailureIsSilent(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)
	f.snapStore.insertErr = errStoreDown

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummaries", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	list := decodeBody[summariesJSON](t, rec)
	for _, a := range list.Accounts {
		if a.AccountID == f.finam.ID.String() && (a.Equity == nil || *a.Equity != 1250000.5) {
			t.Fatalf("snapshot failure degraded the read: %+v", a)
		}
	}
}

func TestAccountHistory(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)
	finam := f.finam.ID
	now := time.Now().UTC()
	f.snapStore.seedSnapshot(finam, 100, now.Add(-2*time.Hour))
	f.snapStore.seedSnapshot(finam, 200, now.Add(-1*time.Hour))

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id="+finam.String(), withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	summary := decodeBody[summaryJSON](t, rec)
	if len(summary.EquityHistory) != 3 {
		t.Fatalf("history points = %d, want 3 (two seeded plus the fresh one)", len(summary.EquityHistory))
	}
	for i := 1; i < len(summary.EquityHistory); i++ {
		if summary.EquityHistory[i-1].At >= summary.EquityHistory[i].At {
			t.Fatalf("history not ascending: %+v", summary.EquityHistory)
		}
	}
	if *summary.EquityHistory[len(summary.EquityHistory)-1].Equity != 1250000.5 {
		t.Fatalf("fresh point missing from the history: %+v", summary.EquityHistory)
	}
	if len(f.snapStore.historyCap) == 0 || f.snapStore.historyCap[0] != 100 {
		t.Fatalf("history limit arg = %v", f.snapStore.historyCap)
	}
	since := f.snapStore.histSince[0]
	if want := now.Add(-24 * time.Hour); since.Before(want.Add(-5*time.Second)) || since.After(want.Add(5*time.Second)) {
		t.Fatalf("history since arg = %v, want ~%v", since, want)
	}
}

func TestAccountHistoryFailureIsSilent(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)
	f.snapStore.historyErr = errStoreDown

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id="+f.finam.ID.String(), withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	summary := decodeBody[summaryJSON](t, rec)
	if summary.EquityHistory == nil || len(summary.EquityHistory) != 0 {
		t.Fatalf("history = %+v, want []", summary.EquityHistory)
	}
}

func TestAccountSummaryUnsupported(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id="+f.bybit.ID.String(), withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	if !strings.Contains(rec.Body.String(), "Провайдер не поддерживает чтение состояния счёта") {
		t.Fatalf("body: %s", rec.Body.String())
	}
	if f.snapStore.snapshotCount(f.bybit.ID) != 0 {
		t.Fatal("unsupported provider stored a snapshot")
	}
	if _, hit := f.cache.entries[f.bybit.ID]; hit {
		t.Fatal("unsupported provider wrote the cache")
	}
}

func TestAccountSummaryUnreachable(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)
	dead := httptest.NewServer(http.NewServeMux())
	url := dead.URL
	dead.Close()
	f.provStore.endpoints["finam/trading"] = url

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id="+f.finam.ID.String(), withCookie(traderToken))
	assertStatus(t, rec, http.StatusServiceUnavailable)
	if len(rec.Body.String()) > 400 {
		t.Fatalf("detail too long: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "finam-secret-token") {
		t.Fatalf("detail leaks the token: %s", rec.Body.String())
	}
}

func TestAccountSummaryRefused(t *testing.T) {
	f := newFixture(t, time.Minute, time.Hour)
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, strings.Repeat("отказ", 100), http.StatusUnauthorized)
	}))
	defer refusing.Close()
	f.provStore.endpoints["finam/trading"] = refusing.URL

	rec := doRequest(t, f.handler, http.MethodGet, "/api/FetchAccountSummary?account_id="+f.finam.ID.String(), withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	if strings.Contains(rec.Body.String(), "finam-secret-token") {
		t.Fatalf("detail leaks the token: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "провайдер ответил") {
		t.Fatalf("body: %s", rec.Body.String())
	}
}
