package providers

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeEndpoints resolves endpoints from a static map.
type fakeEndpoints map[string]string

func (f fakeEndpoints) ActiveEndpoint(ctx context.Context, providerCode, channel string) (string, bool, error) {
	url, ok := f[providerCode+"/"+channel]
	return url, ok, nil
}

func newTestProber(endpoints fakeEndpoints) *Prober {
	return &Prober{Endpoints: endpoints, HTTP: &http.Client{Timeout: probeTimeout}}
}

// TestFinamProbeAgainstStub drives the finam probe over an httptest stub
// serving the session and accounts calls.
func TestFinamProbeAgainstStub(t *testing.T) {
	var gotAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("session content type: %q", r.Header.Get("Content-Type"))
		}
		body := readAll(t, r)
		if !strings.Contains(body, `"secret":"finam-token"`) {
			t.Errorf("session body: %s", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"jwt-1"}`))
	})
	mux.HandleFunc("GET /v1/accounts", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"accounts":[{"id":"A1","name":"Основной","currency":"RUB"},{"id":"A2","name":"","currency":"USD"}]}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	prober := newTestProber(fakeEndpoints{"finam/trading": server.URL})
	result, err := prober.Trading(context.Background(), mustSpec(t, "finam"), nil, map[string]string{"token": "finam-token"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Summary == "" {
		t.Fatalf("result = %+v", result)
	}
	if gotAuth != "Bearer jwt-1" {
		t.Fatalf("accounts Authorization = %q", gotAuth)
	}
	if len(result.Accounts) != 2 {
		t.Fatalf("accounts = %+v", result.Accounts)
	}
	if result.Accounts[0].ExternalAccountID != "A1" || result.Accounts[0].Label != "Основной" || result.Accounts[0].Currency != "RUB" {
		t.Errorf("account[0] = %+v", result.Accounts[0])
	}
	if result.Accounts[1].Label != "A2" {
		t.Errorf("empty name falls back to the id: %+v", result.Accounts[1])
	}
}

// TestHyperliquidProbeAgainstStub checks the clearinghouseState call and
// the discovered account shape.
func TestHyperliquidProbeAgainstStub(t *testing.T) {
	var gotBody string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /info", func(w http.ResponseWriter, r *http.Request) {
		gotBody = readAll(t, r)
		_, _ = w.Write([]byte(`{"marginSummary":{"accountValue":"100.0"},"assetPositions":[]}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	prober := newTestProber(fakeEndpoints{"hyperliquid/trading": server.URL})
	result, err := prober.Trading(context.Background(), mustSpec(t, "hyperliquid"),
		map[string]string{"account_address": "0xabc"}, map[string]string{"agent_private_key": "0xkey"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotBody, `"type":"clearinghouseState"`) || !strings.Contains(gotBody, `"user":"0xabc"`) {
		t.Fatalf("request body: %s", gotBody)
	}
	if len(result.Accounts) != 1 || result.Accounts[0].ExternalAccountID != "0xabc" || result.Accounts[0].Currency != "USDC" {
		t.Fatalf("accounts = %+v", result.Accounts)
	}
}

// TestTInvestProbeAgainstStub pins the bearer call shape of the t-invest
// probe and the default currency fill.
func TestTInvestProbeAgainstStub(t *testing.T) {
	var gotAuth string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/accounts", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"accounts":[{"id":"T1","name":"Инвест","currency":"RUB"},{"id":"T2","name":"Песочница"}]}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	prober := newTestProber(fakeEndpoints{"t-invest/trading": server.URL})
	result, err := prober.Trading(context.Background(), mustSpec(t, "t-invest"), nil, map[string]string{"token": "t-token", "profile": "sandbox"})
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer t-token" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if result.Accounts[1].Currency != "RUB" {
		t.Fatalf("missing currency did not fall back to the provider default: %+v", result.Accounts[1])
	}
}

// TestTradingProbeRefusal maps a provider rejection to ErrRefused and
// keeps the secret out of the error text.
func TestTradingProbeRefusal(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sessions", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `token "super-secret-token" rejected`, http.StatusUnauthorized)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	prober := newTestProber(fakeEndpoints{"finam/trading": server.URL})
	_, err := prober.Trading(context.Background(), mustSpec(t, "finam"), nil, map[string]string{"token": "super-secret-token"})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
	if strings.Contains(err.Error(), "super-secret-token") {
		t.Fatalf("secret leaked in detail: %s", err.Error())
	}
	if utf8Len(err.Error()) > detailLimit {
		t.Fatalf("detail over the limit: %s", err.Error())
	}
}

// TestTradingProbeUnreachable maps a dead endpoint to ErrUnreachable.
func TestTradingProbeUnreachable(t *testing.T) {
	server := httptest.NewServer(http.NewServeMux())
	url := server.URL
	server.Close()

	prober := newTestProber(fakeEndpoints{"finam/trading": url})
	_, err := prober.Trading(context.Background(), mustSpec(t, "finam"), nil, map[string]string{"token": "x"})
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
}

// TestTradingProbeWithoutEndpoint answers ErrNotConfigured when no
// active trading endpoint row exists.
func TestTradingProbeWithoutEndpoint(t *testing.T) {
	prober := newTestProber(fakeEndpoints{})
	_, err := prober.Trading(context.Background(), mustSpec(t, "finam"), nil, map[string]string{"token": "x"})
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}

// TestTradingUnsupportedProvider answers ErrRefused for providers the
// registry marks without trading auth.
func TestTradingUnsupportedProvider(t *testing.T) {
	prober := newTestProber(fakeEndpoints{})
	for _, code := range []string{"bybit", "tradingview"} {
		if _, err := prober.Trading(context.Background(), mustSpec(t, code), nil, nil); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: err = %v, want ErrRefused", code, err)
		}
	}
}

// TestQuoteSourceHTTP drives the quote-source probe against a plain HTTP
// endpoint and pins the empty account list.
func TestQuoteSourceHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("quote probe method: %s", r.Method)
		}
	}))
	defer server.Close()

	prober := newTestProber(fakeEndpoints{"bybit/quotes": server.URL})
	result, err := prober.QuoteSource(context.Background(), "bybit")
	if err != nil {
		t.Fatal(err)
	}
	if !result.OK || len(result.Accounts) != 0 {
		t.Fatalf("result = %+v", result)
	}
}

// TestQuoteSourceTCP covers a non-HTTP endpoint and the unreachable and
// unsupported paths.
func TestQuoteSourceTCP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	prober := newTestProber(fakeEndpoints{
		"finam/quotes":       "ws://" + listener.Addr().String(),
		"tradingview/quotes": "http://127.0.0.1:1",
	})
	if _, err := prober.QuoteSource(context.Background(), "finam"); err != nil {
		t.Fatalf("tcp probe failed: %v", err)
	}
	if _, err := prober.QuoteSource(context.Background(), "tradingview"); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("dead endpoint: err = %v", err)
	}
	if _, err := prober.QuoteSource(context.Background(), "bybit"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("no endpoint: err = %v", err)
	}
}

func mustSpec(t *testing.T, code string) Spec {
	t.Helper()
	spec, ok := SpecByCode(code)
	if !ok {
		t.Fatalf("provider %q not registered", code)
	}
	return spec
}

func readAll(t *testing.T, r *http.Request) string {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func utf8Len(s string) int {
	return len([]rune(s))
}
