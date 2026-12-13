package providers_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
)

// detailLimitRunes mirrors the providers package detailLimit for this
// external test package.
const detailLimitRunes = 200

// readAllBody drains one request body.
func readAllBody(t *testing.T, r *http.Request) string {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// stateService builds a providers service over a store whose finam
// connection carries a sealed token secret.
func stateService(t *testing.T, store *fakeStore) *providers.Service {
	t.Helper()
	return providers.NewService(store, testVault(), nil, newFakeLastCheck())
}

// seedStateConnection inserts one connection with an optional sealed
// token secret and returns its id.
func seedStateConnection(t *testing.T, store *fakeStore, code, token string) uuid.UUID {
	t.Helper()
	ownerID := uuid.New()
	connection := providers.Connection{
		ID:           uuid.New(),
		ProviderCode: code,
		UserID:       &ownerID,
		Label:        code,
		IsActive:     true,
	}
	var sealed []providers.SealedSecret
	if token != "" {
		nonce, ciphertext, version := testVault().Seal(connection.ID, "token", token)
		sealed = append(sealed, providers.SealedSecret{
			FieldKey: "token", KeyVersion: version, Nonce: nonce, Ciphertext: ciphertext,
			UpdatedAt: time.Now().UTC(),
		})
	}
	if _, err := store.InsertConnection(context.Background(), connection, sealed); err != nil {
		t.Fatal(err)
	}
	return connection.ID
}

// seedStateAccount inserts one account bound to the connection.
func seedStateAccount(t *testing.T, store *fakeStore, connectionID uuid.UUID, code, externalAccountID string) providers.Account {
	t.Helper()
	account, err := store.InsertAccount(context.Background(), providers.Account{
		ID: uuid.New(), ConnectionID: connectionID, ProviderCode: code,
		ExternalAccountID: externalAccountID, Label: externalAccountID, Currency: "RUB", IsActive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func TestAccountStateHyperliquid(t *testing.T) {
	mux := http.NewServeMux()
	var gotBody string
	mux.HandleFunc("POST /info", func(w http.ResponseWriter, r *http.Request) {
		gotBody = readAllBody(t, r)
		_, _ = w.Write([]byte(`{"marginSummary":{"accountValue":"1000.0","totalMarginUsed":"250.0"},
			"assetPositions":[{"position":{"unrealizedPnl":"12.5"}}]}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	store := newFakeStore()
	store.endpoints["hyperliquid/trading"] = server.URL
	connectionID := seedStateConnection(t, store, "hyperliquid", "")
	account := seedStateAccount(t, store, connectionID, "hyperliquid", "0xabc")

	state, err := stateService(t, store).AccountState(context.Background(), account)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotBody, `"user":"0xabc"`) {
		t.Fatalf("request body: %s", gotBody)
	}
	if state.Equity == nil || *state.Equity != 1000 {
		t.Fatalf("equity = %v", state.Equity)
	}
	if state.OpenPnl == nil || *state.OpenPnl != 12.5 {
		t.Fatalf("open pnl = %v", state.OpenPnl)
	}
	if state.MarginPct == nil || *state.MarginPct != 25.0 {
		t.Fatalf("margin pct = %v", state.MarginPct)
	}
	if state.DayPnl != nil {
		t.Fatalf("day pnl = %v, want nil", state.DayPnl)
	}
}

func TestAccountStateHyperliquidNumbers(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /info", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"marginSummary":{"accountValue":1000,"totalMarginUsed":250},"assetPositions":[]}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	store := newFakeStore()
	store.endpoints["hyperliquid/trading"] = server.URL
	connectionID := seedStateConnection(t, store, "hyperliquid", "")
	account := seedStateAccount(t, store, connectionID, "hyperliquid", "0xabc")

	state, err := stateService(t, store).AccountState(context.Background(), account)
	if err != nil {
		t.Fatal(err)
	}
	if state.Equity == nil || *state.Equity != 1000 || state.MarginPct == nil || *state.MarginPct != 25 {
		t.Fatalf("state = %+v", state)
	}
	if state.OpenPnl == nil || *state.OpenPnl != 0 {
		t.Fatalf("empty positions must sum to zero: %v", state.OpenPnl)
	}
}

func TestAccountStateHyperliquidRefusals(t *testing.T) {
	cases := map[string]string{
		"err field":        `{"err":"unknown type"}`,
		"missing margin":   `{}`,
		"unusable margins": `{"marginSummary":"broken","assetPositions":[]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			store := newFakeStore()
			store.endpoints["hyperliquid/trading"] = server.URL
			connectionID := seedStateConnection(t, store, "hyperliquid", "")
			account := seedStateAccount(t, store, connectionID, "hyperliquid", "0xabc")

			if _, err := stateService(t, store).AccountState(context.Background(), account); !errors.Is(err, providers.ErrRefused) {
				t.Fatalf("err = %v, want ErrRefused", err)
			}
		})
	}
}

func TestAccountStateHyperliquidZeroMarginUsed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"marginSummary":{"accountValue":"0","totalMarginUsed":10}}`))
	}))
	defer server.Close()

	store := newFakeStore()
	store.endpoints["hyperliquid/trading"] = server.URL
	connectionID := seedStateConnection(t, store, "hyperliquid", "")
	account := seedStateAccount(t, store, connectionID, "hyperliquid", "0xabc")

	state, err := stateService(t, store).AccountState(context.Background(), account)
	if err != nil {
		t.Fatal(err)
	}
	if state.Equity == nil || *state.Equity != 0 {
		t.Fatalf("equity = %v", state.Equity)
	}
	if state.MarginPct != nil {
		t.Fatalf("margin pct = %v, want nil for a zero account value", state.MarginPct)
	}
}

func TestAccountStateFinam(t *testing.T) {
	var gotAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"token":"jwt-7"}`))
	})
	mux.HandleFunc("GET /v1/accounts/FIN-1/summary", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"equity":"1250000.50","day_pnl":"-1500.25","open_pnl":null,"margin_pct":"12.5"}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	store := newFakeStore()
	store.endpoints["finam/trading"] = server.URL
	connectionID := seedStateConnection(t, store, "finam", "finam-token")
	account := seedStateAccount(t, store, connectionID, "finam", "FIN-1")

	state, err := stateService(t, store).AccountState(context.Background(), account)
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer jwt-7" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if state.Equity == nil || *state.Equity != 1250000.5 || state.DayPnl == nil || *state.DayPnl != -1500.25 {
		t.Fatalf("state = %+v", state)
	}
	if state.OpenPnl != nil || state.MarginPct == nil || *state.MarginPct != 12.5 {
		t.Fatalf("state = %+v", state)
	}
}

func TestAccountStateTInvest(t *testing.T) {
	mux := http.NewServeMux()
	var gotBody string
	mux.HandleFunc("POST /v1/portfolio", func(w http.ResponseWriter, r *http.Request) {
		gotBody = readAllBody(t, r)
		_, _ = w.Write([]byte(`{"equity":240000.5,"day_pnl":"-1200.25","open_pnl":8100.75,"margin_pct":"18.4"}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	store := newFakeStore()
	store.endpoints["t-invest/trading"] = server.URL
	connectionID := seedStateConnection(t, store, "t-invest", "t-token")
	account := seedStateAccount(t, store, connectionID, "t-invest", "TI-1")

	state, err := stateService(t, store).AccountState(context.Background(), account)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotBody, `"account_id":"TI-1"`) {
		t.Fatalf("request body: %s", gotBody)
	}
	if state.Equity == nil || *state.Equity != 240000.5 || state.DayPnl == nil || *state.DayPnl != -1200.25 {
		t.Fatalf("state = %+v", state)
	}
	if state.OpenPnl == nil || *state.OpenPnl != 8100.75 || state.MarginPct == nil || *state.MarginPct != 18.4 {
		t.Fatalf("state = %+v", state)
	}
}

func TestAccountStateFinamBadShape(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sessions" {
			_, _ = w.Write([]byte(`{"token":"jwt"}`))
			return
		}
		_, _ = w.Write([]byte(`{"equity":true}`))
	}))
	defer server.Close()

	store := newFakeStore()
	store.endpoints["finam/trading"] = server.URL
	connectionID := seedStateConnection(t, store, "finam", "t")
	account := seedStateAccount(t, store, connectionID, "finam", "FIN-1")

	if _, err := stateService(t, store).AccountState(context.Background(), account); !errors.Is(err, providers.ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
}

func TestAccountStateUnreachable(t *testing.T) {
	server := httptest.NewServer(http.NewServeMux())
	url := server.URL
	server.Close()

	store := newFakeStore()
	store.endpoints["finam/trading"] = url
	connectionID := seedStateConnection(t, store, "finam", "t")
	account := seedStateAccount(t, store, connectionID, "finam", "FIN-1")

	if _, err := stateService(t, store).AccountState(context.Background(), account); !errors.Is(err, providers.ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
}

func TestAccountStateWithoutEndpoint(t *testing.T) {
	store := newFakeStore()
	connectionID := seedStateConnection(t, store, "finam", "t")
	account := seedStateAccount(t, store, connectionID, "finam", "FIN-1")

	if _, err := stateService(t, store).AccountState(context.Background(), account); !errors.Is(err, providers.ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}

func TestAccountStateUnsupportedProviders(t *testing.T) {
	store := newFakeStore()
	for _, code := range []string{"bybit", "tradingview", "unknown-provider"} {
		connectionID := seedStateConnection(t, store, "finam", "t")
		account := seedStateAccount(t, store, connectionID, code, "X-"+code)
		if _, err := stateService(t, store).AccountState(context.Background(), account); !errors.Is(err, providers.ErrStateUnsupported) {
			t.Errorf("%s: err = %v, want ErrStateUnsupported", code, err)
		}
	}
}

func TestAccountStateSecretStaysHidden(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `token "super-secret-token" rejected`, http.StatusUnauthorized)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	store := newFakeStore()
	store.endpoints["finam/trading"] = server.URL
	connectionID := seedStateConnection(t, store, "finam", "super-secret-token")
	account := seedStateAccount(t, store, connectionID, "finam", "FIN-1")

	_, err := stateService(t, store).AccountState(context.Background(), account)
	if !errors.Is(err, providers.ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
	if strings.Contains(err.Error(), "super-secret-token") {
		t.Fatalf("secret leaked in detail: %s", err.Error())
	}
}

func TestAccountStateDetailCut(t *testing.T) {
	long := strings.Repeat("п", 400)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, long, http.StatusUnauthorized)
	}))
	defer server.Close()

	store := newFakeStore()
	store.endpoints["finam/trading"] = server.URL
	connectionID := seedStateConnection(t, store, "finam", "t")
	account := seedStateAccount(t, store, connectionID, "finam", "FIN-1")

	_, err := stateService(t, store).AccountState(context.Background(), account)
	if err == nil {
		t.Fatal("expected a refusal")
	}
	if len([]rune(err.Error())) > detailLimitRunes {
		t.Fatalf("detail over the limit: %d runes", len([]rune(err.Error())))
	}
}
