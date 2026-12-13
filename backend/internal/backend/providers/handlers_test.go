package providers_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
)

const (
	adminToken      = "admin-cookie-token-0123456789"
	traderToken     = "trader-cookie-token-012345678"
	trader2Token    = "trader2-cookie-token-01234567"
	researcherToken = "researcher-cookie-token-01234"
)

type secretStateView struct {
	FieldKey  string  `json:"field_key"`
	HasValue  bool    `json:"has_value"`
	UpdatedAt *string `json:"updated_at"`
}

type connectionView struct {
	ID        string            `json:"id"`
	Provider  string            `json:"provider"`
	Owner     *string           `json:"owner"`
	Label     string            `json:"label"`
	IsActive  bool              `json:"is_active"`
	Settings  map[string]string `json:"settings"`
	Secrets   []secretStateView `json:"secrets"`
	CreatedAt string            `json:"created_at"`
	UpdatedAt string            `json:"updated_at"`
}

type settingsView struct {
	Providers []struct {
		Code                 string `json:"code"`
		Name                 string `json:"name"`
		QuoteProbeSupported  bool   `json:"quote_probe_supported"`
		TradingAuthSupported bool   `json:"trading_auth_supported"`
		ServiceRequired      bool   `json:"service_connection_required"`
		QuoteLoad            bool   `json:"quote_load"`
		InstrumentsCount     int    `json:"instruments_count"`
		LastCheck            *struct {
			OK        bool    `json:"ok"`
			LatencyMS *int    `json:"latency_ms"`
			CheckedAt *string `json:"checked_at"`
			Summary   *string `json:"summary"`
			Error     *string `json:"error"`
		} `json:"last_check"`
		Fields []struct {
			Key      string `json:"key"`
			Required bool   `json:"required"`
			LabelKey string `json:"label_key"`
			Kind     string `json:"kind"`
		} `json:"fields"`
	} `json:"providers"`
	Connections []connectionView `json:"connections"`
}

type accountView struct {
	ID                string   `json:"id"`
	Provider          string   `json:"provider"`
	ConnectionID      string   `json:"connection_id"`
	Owner             *string  `json:"owner"`
	ExternalAccountID string   `json:"external_account_id"`
	Label             string   `json:"label"`
	Currency          string   `json:"currency"`
	IsActive          bool     `json:"is_active"`
	RiskPct           float64  `json:"risk_pct"`
	MaxDailyLossPct   *float64 `json:"max_daily_loss_pct"`
	MaxPositions      *int     `json:"max_positions"`
}

type accountsView struct {
	Accounts []accountView `json:"accounts"`
}

type testResultView struct {
	OK        bool    `json:"ok"`
	LatencyMS int     `json:"latency_ms"`
	CheckedAt string  `json:"checked_at"`
	Summary   string  `json:"summary"`
	Error     *string `json:"error"`
	Accounts  []struct {
		ExternalAccountID string `json:"external_account_id"`
		Label             string `json:"label"`
		Currency          string `json:"currency"`
	} `json:"accounts"`
}

// newProvidersServer builds the full route table over fakes, with admin,
// trader, trader2, and researcher session cookies.
func newProvidersServer(store *fakeStore, lastCheck *fakeLastCheck, prober *providers.Prober) http.Handler {
	authStore := newFakeAuthStore()
	seedAuthUser(authStore, "boss", "admin", adminToken)
	seedAuthUser(authStore, "worker", "trader", traderToken)
	seedAuthUser(authStore, "worker2", "trader", trader2Token)
	seedAuthUser(authStore, "watcher", "researcher", researcherToken)
	authStore.tokens[auth.HashToken("svc-provider-token-012345")] = auth.ServiceToken{Label: "svc", Scopes: []string{"providers"}}
	return server.New(server.Deps{
		Auth:      auth.NewService(authStore, nil, nil, auth.ServiceConfig{}),
		Providers: providers.NewService(store, testVault(), prober, lastCheck),
	})
}

func doRequest(t *testing.T, handler http.Handler, method, target string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for _, opt := range opts {
		if opt != nil {
			opt(req)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func doJSONRequest(t *testing.T, handler http.Handler, method, target, body string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, opt := range opts {
		if opt != nil {
			opt(req)
		}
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

func assertNoSecret(t *testing.T, rec *httptest.ResponseRecorder, secret string) {
	t.Helper()
	if secret != "" && strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("response leaks the secret %q: %s", secret, rec.Body.String())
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

func TestFetchProviderSettings(t *testing.T) {
	store := newFakeStore()
	store.counts["finam"] = 7
	handler := newProvidersServer(store, newFakeLastCheck(), providers.NewProber(store))

	rec := doRequest(t, handler, http.MethodGet, "/api/FetchProviderSettings", withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	view := decodeBody[settingsView](t, rec)
	if len(view.Providers) != 5 {
		t.Fatalf("providers = %d, want 5", len(view.Providers))
	}
	codes := map[string]bool{}
	for _, p := range view.Providers {
		codes[p.Code] = true
	}
	for _, code := range []string{"finam", "t-invest", "hyperliquid", "bybit", "tradingview"} {
		if !codes[code] {
			t.Errorf("provider %q missing", code)
		}
	}
	if len(view.Connections) != 0 {
		t.Fatalf("fresh trader sees %d connections", len(view.Connections))
	}
	for _, p := range view.Providers {
		if p.Code == "finam" && p.InstrumentsCount != 7 {
			t.Errorf("finam instruments_count = %d, want 7", p.InstrumentsCount)
		}
		if p.Code == "tradingview" && p.QuoteLoad {
			t.Errorf("tradingview quote_load = true")
		}
		for _, field := range p.Fields {
			if field.Kind != "secret" && field.Kind != "text" && field.Kind != "select" {
				t.Errorf("%s field %s kind %q is not dashboard-parseable", p.Code, field.Key, field.Kind)
			}
		}
	}

	// Roles: researcher 403, anonymous 401, service token 403.
	rec = doRequest(t, handler, http.MethodGet, "/api/FetchProviderSettings", withCookie(researcherToken))
	assertStatus(t, rec, http.StatusForbidden)
	rec = doRequest(t, handler, http.MethodGet, "/api/FetchProviderSettings")
	assertStatus(t, rec, http.StatusUnauthorized)
	rec = doRequest(t, handler, http.MethodGet, "/api/FetchProviderSettings", withBearer("svc-provider-token-012345"))
	assertStatus(t, rec, http.StatusForbidden)
	rec = doRequest(t, handler, http.MethodGet, "/api/FetchProviderSettings", withBearer("unknown-token-0123456789"))
	assertStatus(t, rec, http.StatusUnauthorized)
}

// trader sees only own connections, an admin also sees platform ones.
func TestFetchProviderSettingsVisibility(t *testing.T) {
	store := newFakeStore()
	handler := newProvidersServer(store, newFakeLastCheck(), providers.NewProber(store))

	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"Trader finam","is_service":false,"settings":{},"secrets":{"token":"trader-token"}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"hyperliquid","label":"Platform HL","is_service":true,"settings":{"account_address":"0xabc"},"secrets":{"agent_private_key":"hl-key"}}`,
		withCookie(adminToken))
	assertStatus(t, rec, http.StatusOK)

	trader := decodeBody[settingsView](t, doRequest(t, handler, http.MethodGet, "/api/FetchProviderSettings", withCookie(traderToken)))
	if len(trader.Connections) != 1 || trader.Connections[0].Provider != "finam" {
		t.Fatalf("trader connections = %+v", trader.Connections)
	}
	if trader.Connections[0].Owner == nil || *trader.Connections[0].Owner != "worker" {
		t.Fatalf("owner = %v", trader.Connections[0].Owner)
	}
	admin := decodeBody[settingsView](t, doRequest(t, handler, http.MethodGet, "/api/FetchProviderSettings", withCookie(adminToken)))
	if len(admin.Connections) != 1 {
		t.Fatalf("admin connections = %+v", admin.Connections)
	}
	var service *connectionView
	for i := range admin.Connections {
		if admin.Connections[i].Owner == nil {
			service = &admin.Connections[i]
		}
	}
	if service == nil || service.Provider != "hyperliquid" {
		t.Fatalf("admin does not see the platform connection: %+v", admin.Connections)
	}
}

// non-leak.
func TestSaveProviderConnection(t *testing.T) {
	store := newFakeStore()
	handler := newProvidersServer(store, newFakeLastCheck(), providers.NewProber(store))
	const secret = "finam-secret-value"

	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"  Мой Finam  ","is_service":false,"settings":{},"secrets":{"token":"`+secret+`"}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	saved := decodeBody[connectionView](t, rec)
	if saved.Label != "Мой Finam" {
		t.Fatalf("label not trimmed: %q", saved.Label)
	}
	if saved.IsActive != true || saved.Provider != "finam" {
		t.Fatalf("saved = %+v", saved)
	}
	if len(saved.Secrets) != 1 || saved.Secrets[0].FieldKey != "token" || !saved.Secrets[0].HasValue {
		t.Fatalf("secret states = %+v", saved.Secrets)
	}
	assertNoSecret(t, rec, secret)

	// Unknown provider, bad label, unknown keys, and bad select values.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"unknown provider", `{"provider":"binance","label":"x","is_service":false,"settings":{},"secrets":{}}`},
		{"empty label", `{"provider":"finam","label":"   ","is_service":false,"settings":{},"secrets":{}}`},
		{"unknown setting", `{"provider":"finam","label":"x","is_service":false,"settings":{"foo":"bar"},"secrets":{}}`},
		{"unknown secret", `{"provider":"finam","label":"x","is_service":false,"settings":{},"secrets":{"foo":"bar"}}`},
		{"secret in settings", `{"provider":"finam","label":"x","is_service":false,"settings":{"token":"x"},"secrets":{}}`},
		{"required secret missing", `{"provider":"finam","label":"x","is_service":false,"settings":{},"secrets":{}}`},
		{"required select missing", `{"provider":"t-invest","label":"x","is_service":false,"settings":{},"secrets":{"token":"t"}}`},
		{"bad select value", `{"provider":"t-invest","label":"x","is_service":false,"settings":{"profile":"staging"},"secrets":{"token":"t"}}`},
		{"non-string setting", `{"provider":"t-invest","label":"x","is_service":false,"settings":{"profile":3},"secrets":{"token":"t"}}`},
	} {
		rec := doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection", tc.body, withCookie(traderToken))
		assertStatus(t, rec, http.StatusUnprocessableEntity)
	}

	// Service connection: admin ok, trader forbidden, duplicate 409.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"Platform","is_service":true,"settings":{},"secrets":{"token":"svc-token"}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusForbidden)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"Platform","is_service":true,"settings":{},"secrets":{"token":"svc-token"}}`,
		withCookie(adminToken))
	assertStatus(t, rec, http.StatusOK)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"Platform 2","is_service":true,"settings":{},"secrets":{"token":"svc-token-2"}}`,
		withCookie(adminToken))
	assertStatus(t, rec, http.StatusConflict)
}

// semantics through the API.
func TestSaveProviderConnectionMerge(t *testing.T) {
	store := newFakeStore()
	handler := newProvidersServer(store, newFakeLastCheck(), providers.NewProber(store))
	const original = "original-token-value"
	const replaced = "replaced-token-value"

	create := `{"provider":"finam","label":"Finam","is_service":false,"settings":{"nothing":"x"},"secrets":{"token":"` + original + `"}}`
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection", create, withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity) // unknown setting key rejected

	create = `{"provider":"finam","label":"Finam","is_service":false,"settings":{},"secrets":{"token":"` + original + `"}}`
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection", create, withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	saved := decodeBody[connectionView](t, rec)
	id := saved.ID

	// A missing secret key keeps the stored value; a missing settings key
	// keeps stored settings.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+id+`","provider":"finam","label":"Finam","is_service":false,"settings":{},"secrets":{}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	kept := decodeBody[connectionView](t, rec)
	if len(kept.Secrets) != 1 || !kept.Secrets[0].HasValue {
		t.Fatalf("missing key did not keep the secret: %+v", kept.Secrets)
	}
	assertNoSecret(t, rec, original)

	// An empty string clears the field.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+id+`","provider":"finam","label":"Finam","is_service":false,"settings":{},"secrets":{"token":""}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	cleared := decodeBody[connectionView](t, rec)
	if len(cleared.Secrets) != 1 || cleared.Secrets[0].HasValue {
		t.Fatalf("empty string did not clear the secret: %+v", cleared.Secrets)
	}
	if cleared.Secrets[0].UpdatedAt != nil {
		t.Fatalf("cleared secret carries an update time: %+v", cleared.Secrets[0])
	}

	// An edit without keys stays valid after the clear.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+id+`","provider":"finam","label":"Finam","is_service":false,"settings":{},"secrets":{}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)

	// Any other value stores it encrypted.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+id+`","provider":"finam","label":"Finam","is_service":false,"settings":{},"secrets":{"token":"`+replaced+`"}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	assertNoSecret(t, rec, replaced)
	assertNoSecret(t, rec, original)

	// Settings follow the same merge rules.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+id+`","provider":"t-invest","label":"x","is_service":false,"settings":{},"secrets":{}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+id+`","provider":"finam","label":"Finam","is_service":false,"settings":{"bogus":"1"},"secrets":{}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
}

// ownership rules of edits.
func TestSaveProviderConnectionEditRules(t *testing.T) {
	store := newFakeStore()
	handler := newProvidersServer(store, newFakeLastCheck(), providers.NewProber(store))

	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"Finam","is_service":false,"settings":{},"secrets":{"token":"t1"}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	id := decodeBody[connectionView](t, rec).ID

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+id+`","provider":"bybit","label":"Finam","is_service":false,"settings":{},"secrets":{}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+id+`","provider":"finam","label":"Finam","is_service":true,"settings":{},"secrets":{}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)

	// A foreign connection is indistinguishable from a missing one.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+id+`","provider":"finam","label":"Steal","is_service":false,"settings":{},"secrets":{"token":"x"}}`,
		withCookie(trader2Token))
	assertStatus(t, rec, http.StatusNotFound)

	// A non-admin cannot edit the platform connection.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"bybit","label":"Platform","is_service":true,"settings":{},"secrets":{}}`,
		withCookie(adminToken))
	assertStatus(t, rec, http.StatusOK)
	serviceID := decodeBody[connectionView](t, rec).ID
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"`+serviceID+`","provider":"bybit","label":"Hacked","is_service":true,"settings":{},"secrets":{}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusNotFound)

	// Unknown id answers 404.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"id":"8fb5ea7c-51a6-4a2b-9c17-58b3f9d1a111","provider":"finam","label":"x","is_service":false,"settings":{},"secrets":{"token":"t"}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusNotFound)
}

func TestDeleteProviderConnection(t *testing.T) {
	store := newFakeStore()
	handler := newProvidersServer(store, newFakeLastCheck(), providers.NewProber(store))

	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"Finam","is_service":false,"settings":{},"secrets":{"token":"t"}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	id := decodeBody[connectionView](t, rec).ID

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteProviderConnection", `{"id":"`+id+`"}`, withCookie(trader2Token))
	assertStatus(t, rec, http.StatusNotFound)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteProviderConnection", `{"id":"8fb5ea7c-51a6-4a2b-9c17-58b3f9d1a111"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusNotFound)

	// An account bound to the connection blocks the delete.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateProviderAccount",
		`{"connection_id":"`+id+`","external_account_id":"A1","label":"Основной","currency":"RUB"}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	account := decodeBody[accountView](t, rec)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteProviderConnection", `{"id":"`+id+`"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusConflict)

	// Unbinding the account frees the connection again.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteProviderAccount", `{"id":"`+account.ID+`"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusNoContent)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteProviderConnection", `{"id":"`+id+`"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusNoContent)
}

func TestProviderBodyLimit(t *testing.T) {
	store := newFakeStore()
	handler := newProvidersServer(store, newFakeLastCheck(), providers.NewProber(store))
	big := `{"provider":"finam","label":"` + strings.Repeat("a", 1<<20) + `","is_service":false,"settings":{},"secrets":{}}`
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection", big, withCookie(traderToken))
	assertStatus(t, rec, http.StatusRequestEntityTooLarge)
}

func TestTestProviderConnection(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sessions" {
			if strings.Contains(readBody(r), "good-token") {
				_, _ = w.Write([]byte(`{"token":"jwt"}`))
				return
			}
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/sessions/details" {
			_, _ = w.Write([]byte(`{"account_ids":["A1"]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer stub.Close()

	store := newFakeStore()
	store.endpoints["finam/trading"] = stub.URL
	lastCheck := newFakeLastCheck()
	handler := newProvidersServer(store, lastCheck, providers.NewProber(store))

	// Zero and several targets.
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection", `{}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"id":"8fb5ea7c-51a6-4a2b-9c17-58b3f9d1a111","provider":"finam","settings":{},"secrets":{}}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)

	// Draft target against the stub.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"provider":"finam","settings":{},"secrets":{"token":"good-token"}}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	result := decodeBody[testResultView](t, rec)
	if !result.OK || result.LatencyMS < 0 || result.CheckedAt == "" || len(result.Accounts) != 1 {
		t.Fatalf("result = %+v", result)
	}
	if result.Accounts[0].ExternalAccountID != "A1" || result.Accounts[0].Currency != "RUB" {
		t.Fatalf("accounts = %+v", result.Accounts)
	}

	// Refusal: the stub rejects the bad token.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"provider":"finam","settings":{},"secrets":{"token":"bad-token"}}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertNoSecret(t, rec, "bad-token")

	// Saved target.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"Finam","is_service":false,"settings":{},"secrets":{"token":"good-token"}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	id := decodeBody[connectionView](t, rec).ID
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection", `{"id":"`+id+`"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	if ok := decodeBody[testResultView](t, rec); !ok.OK {
		t.Fatal("saved probe failed")
	}
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection", `{"id":"`+id+`"}`, withCookie(trader2Token))
	assertStatus(t, rec, http.StatusNotFound)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"id":"8fb5ea7c-51a6-4a2b-9c17-58b3f9d1a111"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusNotFound)

	// Trading-auth-unsupported providers answer 422 for trading targets.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"provider":"bybit","settings":{},"secrets":{}}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)

	// Quote-source probe: admin only, writes last_check, empty accounts.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"provider_code":"finam"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusForbidden)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"provider_code":"unknown"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"provider_code":"tradingview"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"provider_code":"finam"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusServiceUnavailable) // the quotes endpoint is not configured
	if _, ok := lastCheck.records["finam"]; !ok {
		t.Fatal("failed probe did not record last_check")
	}

	quoteStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer quoteStub.Close()
	store.endpoints["bybit/quotes"] = quoteStub.URL
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"provider_code":"bybit"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusOK)
	result = decodeBody[testResultView](t, rec)
	if !result.OK || len(result.Accounts) != 0 {
		t.Fatalf("quote probe = %+v", result)
	}
	if _, ok := lastCheck.records["bybit"]; !ok {
		t.Fatal("quote probe did not record last_check")
	}

	// Unreachable trading endpoint: 503 with a cut, secret-free detail.
	dead := httptest.NewServer(http.NewServeMux())
	deadURL := dead.URL
	dead.Close()
	store.endpoints["finam/trading"] = deadURL
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/TestProviderConnection",
		`{"provider":"finam","settings":{},"secrets":{"token":"good-token"}}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusServiceUnavailable)
	if body := rec.Body.String(); len(body) > 400 || strings.Contains(body, "good-token") {
		t.Fatalf("unreachable detail = %s", body)
	}
}

func TestProviderAccounts(t *testing.T) {
	store := newFakeStore()
	handler := newProvidersServer(store, newFakeLastCheck(), providers.NewProber(store))

	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"Finam","is_service":false,"settings":{},"secrets":{"token":"t"}}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	id := decodeBody[connectionView](t, rec).ID

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SaveProviderConnection",
		`{"provider":"finam","label":"Чужой","is_service":false,"settings":{},"secrets":{"token":"t"}}`,
		withCookie(trader2Token))
	assertStatus(t, rec, http.StatusOK)
	foreignID := decodeBody[connectionView](t, rec).ID

	// Binding to a foreign connection answers 409.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateProviderAccount",
		`{"connection_id":"`+foreignID+`","external_account_id":"X1","label":"x","currency":"RUB"}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusConflict)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateProviderAccount",
		`{"connection_id":"8fb5ea7c-51a6-4a2b-9c17-58b3f9d1a111","external_account_id":"X1","label":"x","currency":"RUB"}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusNotFound)

	// Create with defaults.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateProviderAccount",
		`{"connection_id":"`+id+`","external_account_id":"A1","label":"Основной","currency":"RUB"}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	account := decodeBody[accountView](t, rec)
	if account.RiskPct != 1.0 || account.MaxDailyLossPct != nil || account.MaxPositions != nil {
		t.Fatalf("defaults = %+v", account)
	}
	if account.Owner == nil || *account.Owner != "worker" {
		t.Fatalf("owner = %v", account.Owner)
	}

	// Idempotent repeat returns the same row.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateProviderAccount",
		`{"connection_id":"`+id+`","external_account_id":"A1","label":"Основной","currency":"RUB"}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	if again := decodeBody[accountView](t, rec); again.ID != account.ID {
		t.Fatalf("repeat created a new row: %s vs %s", again.ID, account.ID)
	}

	// Visibility: the other trader sees nothing.
	rec = doRequest(t, handler, http.MethodGet, "/api/FetchProviderAccounts", withCookie(trader2Token))
	assertStatus(t, rec, http.StatusOK)
	if len(decodeBody[accountsView](t, rec).Accounts) != 0 {
		t.Fatal("foreign accounts leaked")
	}

	// Tri-state update.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/UpdateProviderAccount",
		`{"id":"`+account.ID+`","risk_pct":2.5,"max_daily_loss_pct":10,"max_positions":3}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	updated := decodeBody[accountView](t, rec)
	if updated.RiskPct != 2.5 || updated.MaxDailyLossPct == nil || *updated.MaxDailyLossPct != 10 || updated.MaxPositions == nil || *updated.MaxPositions != 3 {
		t.Fatalf("update = %+v", updated)
	}
	// Absent fields stay.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/UpdateProviderAccount",
		`{"id":"`+account.ID+`","risk_pct":3}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	updated = decodeBody[accountView](t, rec)
	if updated.RiskPct != 3 || updated.MaxDailyLossPct == nil || updated.MaxPositions == nil || *updated.MaxPositions != 3 {
		t.Fatalf("absent fields changed: %+v", updated)
	}
	// Null clears the nullable limits.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/UpdateProviderAccount",
		`{"id":"`+account.ID+`","max_daily_loss_pct":null,"max_positions":null}`,
		withCookie(traderToken))
	assertStatus(t, rec, http.StatusOK)
	updated = decodeBody[accountView](t, rec)
	if updated.MaxDailyLossPct != nil || updated.MaxPositions != nil {
		t.Fatalf("null did not clear: %+v", updated)
	}

	// Bad values answer 422.
	for _, body := range []string{
		`{"id":"` + account.ID + `","risk_pct":null}`,
		`{"id":"` + account.ID + `","risk_pct":0}`,
		`{"id":"` + account.ID + `","risk_pct":100.5}`,
		`{"id":"` + account.ID + `","max_daily_loss_pct":0}`,
		`{"id":"` + account.ID + `","max_positions":0}`,
		`{"id":"` + account.ID + `","max_positions":2.5}`,
	} {
		rec := doJSONRequest(t, handler, http.MethodPost, "/api/UpdateProviderAccount", body, withCookie(traderToken))
		assertStatus(t, rec, http.StatusUnprocessableEntity)
	}

	// Foreign and unknown accounts answer 404.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/UpdateProviderAccount",
		`{"id":"`+account.ID+`","risk_pct":5}`, withCookie(trader2Token))
	assertStatus(t, rec, http.StatusNotFound)

	// Delete: an execution settings row blocks it.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteProviderAccount", `{"id":"`+account.ID+`"}`, withCookie(trader2Token))
	assertStatus(t, rec, http.StatusNotFound)
	store.executionSettings[parseUUID(t, account.ID)] = true
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteProviderAccount", `{"id":"`+account.ID+`"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusConflict)
	delete(store.executionSettings, parseUUID(t, account.ID))
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteProviderAccount", `{"id":"`+account.ID+`"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusNoContent)
}

func readBody(r *http.Request) string {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return ""
	}
	return string(raw)
}

func parseUUID(t *testing.T, id string) uuid.UUID {
	t.Helper()
	parsed, err := uuid.Parse(id)
	if err != nil {
		t.Fatalf("bad uuid %q: %v", id, err)
	}
	return parsed
}

// TestSyncProviderInstrumentsHandler pins the admin sync endpoint over the
// same public payloads the live exchanges answer, so the deploy path
// (/api/SyncProviderInstruments) and the automatic background sync share
// one fetch.
func TestSyncProviderInstrumentsHandler(t *testing.T) {
	bybitStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v5/market/instruments-info" {
			t.Errorf("bybit path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"list":[
		 {"symbol":"BTCUSDT","contractType":"LinearPerpetual","status":"Trading"},
		 {"symbol":"BTCUSDT-25DEC26","contractType":"LinearFutures","status":"Trading"},
		 {"symbol":"OLDUSDT","contractType":"LinearPerpetual","status":"Settled"}
		],"nextPageCursor":""}}`))
	}))
	defer bybitStub.Close()

	store := newFakeStore()
	store.endpoints["bybit/trading"] = bybitStub.URL
	store.syncCounters = providers.SyncCounters{Total: 1, Created: 1}
	handler := newProvidersServer(store, newFakeLastCheck(), providers.NewProber(store))

	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SyncProviderInstruments",
		`{"provider":"bybit"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusOK)
	if counters := decodeBody[providers.SyncCounters](t, rec); counters.Total != 1 || counters.Created != 1 {
		t.Fatalf("counters = %+v", counters)
	}
	synced := store.synced["bybit"]
	if len(synced) != 1 || synced[0].Symbol != "BTCUSDT" || synced[0].Exchange != "BYBIT" {
		t.Fatalf("synced = %+v", synced)
	}

	// Admin-only, and a provider without an endpoint answers 503.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SyncProviderInstruments",
		`{"provider":"bybit"}`, withCookie(traderToken))
	assertStatus(t, rec, http.StatusForbidden)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SyncProviderInstruments",
		`{"provider":"hyperliquid"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusServiceUnavailable)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SyncProviderInstruments",
		`{"provider":"tradingview"}`, withCookie(adminToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
}
