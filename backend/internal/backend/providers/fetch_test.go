package providers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// bybitListing is a two-page answer shaped like the live linear listing:
// a perpetual, a dated future, a non-trading row, and a settlement row.
const bybitListingPage1 = `{"retCode":0,"retMsg":"OK","result":{"category":"linear","list":[
 {"symbol":"BTCUSDT","contractType":"LinearPerpetual","status":"Trading","quoteCoin":"USDT"},
 {"symbol":"ETHUSDT","contractType":"LinearPerpetual","status":"Trading","quoteCoin":"USDT"},
 {"symbol":"BTCUSDT-25DEC26","contractType":"LinearFutures","status":"Trading","quoteCoin":"USDT"},
 {"symbol":"OLDUSDT","contractType":"LinearPerpetual","status":"Settled","quoteCoin":"USDT"}
],"nextPageCursor":"page-2"}}`

const bybitListingPage2 = `{"retCode":0,"retMsg":"OK","result":{"category":"linear","list":[
 {"symbol":"SOLUSDT","contractType":"LinearPerpetual","status":"Trading","quoteCoin":"USDT"},
 {"symbol":"PREUSDT","contractType":"LinearPerpetual","status":"PreLaunch","quoteCoin":"USDT"},
 {"symbol":"","contractType":"LinearPerpetual","status":"Trading","quoteCoin":"USDT"}
],"nextPageCursor":""}}`

// bybitSymbols extracts the symbols of a fetch result for readable
// failures.
func bybitSymbols(instruments []FetchedInstrument) []string {
	symbols := make([]string, 0, len(instruments))
	for _, instrument := range instruments {
		symbols = append(symbols, instrument.Symbol)
	}
	return symbols
}

// TestBybitInstrumentsPagination walks two pages, checks the query the
// client sends, and proves the non-tradable rows are skipped.
func TestBybitInstrumentsPagination(t *testing.T) {
	var cursors []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v5/market/instruments-info" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Query().Get("category") != "linear" {
			t.Errorf("category = %q", r.URL.Query().Get("category"))
		}
		if r.URL.Query().Get("limit") != "1000" {
			t.Errorf("limit = %q", r.URL.Query().Get("limit"))
		}
		cursor := r.URL.Query().Get("cursor")
		cursors = append(cursors, cursor)
		switch cursor {
		case "":
			_, _ = w.Write([]byte(bybitListingPage1))
		case "page-2":
			_, _ = w.Write([]byte(bybitListingPage2))
		default:
			t.Errorf("unexpected cursor %q", cursor)
		}
	}))
	defer server.Close()

	spec := mustSpec(t, "bybit")
	instruments, err := fetchBybitInstruments(context.Background(), server.Client(), server.URL, spec)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"}
	if got := bybitSymbols(instruments); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("symbols = %v, want %v", got, want)
	}
	for _, instrument := range instruments {
		if instrument.Exchange != "BYBIT" {
			t.Errorf("%s exchange = %q", instrument.Symbol, instrument.Exchange)
		}
	}
	if len(cursors) != 2 || cursors[0] != "" || cursors[1] != "page-2" {
		t.Fatalf("cursors = %v", cursors)
	}
}

// TestBybitInstrumentsEmptyList keeps an empty page a success, so the
// sync deactivates a catalog the exchange emptied instead of failing.
func TestBybitInstrumentsEmptyList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"list":[],"nextPageCursor":""}}`))
	}))
	defer server.Close()

	instruments, err := fetchBybitInstruments(context.Background(), server.Client(), server.URL, mustSpec(t, "bybit"))
	if err != nil {
		t.Fatal(err)
	}
	if len(instruments) != 0 {
		t.Fatalf("instruments = %v", bybitSymbols(instruments))
	}
}

// TestBybitInstrumentsFailures pins every refusal to ErrRefused with the
// exchange text kept, and keeps transport/staleness errors distinct.
func TestBybitInstrumentsFailures(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    error
	}{
		{
			name: "non-zero retCode",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"retCode":10001,"retMsg":"params error: Symbol invalid","result":{}}`))
			},
			want: ErrRefused,
		},
		{
			name: "malformed json",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"retCode":0,"result":`))
			},
			want: ErrRefused,
		},
		{
			name: "http status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`upstream down`))
			},
			want: ErrRefused,
		},
		{
			name: "repeated cursor",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"retCode":0,"result":{"list":[],"nextPageCursor":"same"}}`))
			},
			want: ErrRefused,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(tc.handler)
			defer server.Close()
			_, err := fetchBybitInstruments(context.Background(), server.Client(), server.URL, mustSpec(t, "bybit"))
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestBybitInstrumentsUnreachable keeps a dead host an ErrUnreachable, so
// the handler answers 503 rather than blaming the provider's answer.
func TestBybitInstrumentsUnreachable(t *testing.T) {
	server := httptest.NewServer(http.NewServeMux())
	url := server.URL
	server.Close()

	_, err := fetchBybitInstruments(context.Background(), http.DefaultClient, url, mustSpec(t, "bybit"))
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
}

// hyperliquidMetaLive mirrors the live POST /info type=meta answer: live
// coins plus a delisted one, which the sync must skip.
const hyperliquidMetaLive = `{"universe":[
 {"name":"BTC","szDecimals":5,"maxLeverage":40,"marginTableId":56},
 {"name":"ETH","szDecimals":4,"maxLeverage":25,"marginTableId":56},
 {"name":"MATIC","szDecimals":1,"maxLeverage":20,"marginTableId":20,"isDelisted":true},
 {"name":"","szDecimals":0,"maxLeverage":1}
],"marginTables":[],"collateralToken":0}`

// TestHyperliquidInstrumentsSkipsDelisted proves the meta parse keeps live
// coins and drops the settlement-only ones.
func TestHyperliquidInstrumentsSkipsDelisted(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /info", func(w http.ResponseWriter, r *http.Request) {
		if body := readAll(t, r); !strings.Contains(body, `"type":"meta"`) {
			t.Errorf("body = %q", body)
		}
		_, _ = w.Write([]byte(hyperliquidMetaLive))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	instruments, err := fetchHyperliquidInstruments(context.Background(), server.Client(), server.URL, mustSpec(t, "hyperliquid"))
	if err != nil {
		t.Fatal(err)
	}
	if got := bybitSymbols(instruments); strings.Join(got, ",") != "BTC,ETH" {
		t.Fatalf("symbols = %v, want BTC,ETH", got)
	}
	if instruments[0].Exchange != "HYPERLIQUID" {
		t.Fatalf("exchange = %q", instruments[0].Exchange)
	}
}

// TestHyperliquidInstrumentsRefusal pins the refusal path: the live API
// reports a bad request as {"err": "…"} inside a 200 answer, which would
// otherwise read as an empty universe and deactivate the whole catalog.
func TestHyperliquidInstrumentsRefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"err":"Failed to deserialize the JSON body into the target type"}`))
	}))
	defer server.Close()

	_, err := fetchHyperliquidInstruments(context.Background(), server.Client(), server.URL, mustSpec(t, "hyperliquid"))
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("err = %v, want ErrRefused", err)
	}
}
