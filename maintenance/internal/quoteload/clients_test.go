package quoteload_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// clockAt is the instant the client tests answer "now" with.
var clockAt = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func TestBybitCandlesParsesTheKlineRows(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v5/market/kline" {
			t.Errorf("path %q", r.URL.Path)
		}
		query := r.URL.Query()
		if query.Get("symbol") != "BTCUSDT" || query.Get("interval") != "1" ||
			query.Get("limit") != "1000" || query.Get("category") != "linear" {
			t.Errorf("query %v", query)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0, "retMsg": "OK",
			"result": map[string]any{
				"symbol": "BTCUSDT",
				"list": [][]string{
					{"1797000060000", "10", "11", "9", "10.5", "1.5", "15"},
					{"1797000000000", "1", "2", "0.5", "1.5", "10", "100"},
					{"broken", "1", "2", "0.5", "1.5", "10", "100"},
				},
			},
		})
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client())
	candles, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute,
		From:       time.UnixMilli(1797000000000),
		To:         time.UnixMilli(1797000060000),
		Limit:      1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(candles) != 2 {
		t.Fatalf("candles %d, want the two well-formed rows", len(candles))
	}
	if candles[0].Open != 1 || candles[0].Close != 1.5 || candles[0].Volume != 10 {
		t.Errorf("first candle %+v", candles[0])
	}
	if !candles[1].Time.Equal(time.UnixMilli(1797000060000)) {
		t.Errorf("second candle time %s", candles[1].Time)
	}
}

func TestBybitRefusalIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 10001, "retMsg": "params error",
			"result": map[string]any{},
		})
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client())
	_, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "NOPE"},
		Timeframe:  quoteload.Minute,
		From:       clockAt.Add(-time.Hour),
		To:         clockAt,
	})
	if !errors.Is(err, quoteload.ErrRefused) || !strings.Contains(err.Error(), "params error") {
		t.Fatalf("error %v, want the refusal with its message", err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls %d, want the refusal answered once", calls.Load())
	}
}

func TestBybitInstrumentsWalksTheCursor(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		cursor := r.URL.Query().Get("cursor")
		page := map[string]any{
			"retCode": 0, "retMsg": "OK",
			"result": map[string]any{
				"list": []map[string]any{
					{"symbol": "BTCUSDT", "contractType": "LinearPerpetual", "status": "Trading", "quoteCoin": "USDT", "symbolType": ""},
					{"symbol": "OLDUSDT", "contractType": "LinearPerpetual", "status": "Closed", "quoteCoin": "USDT", "symbolType": ""},
					{"symbol": "SPOTUSDT", "contractType": "Spot", "status": "Trading", "quoteCoin": "USDT", "symbolType": ""},
					{"symbol": "BTCPERP", "contractType": "LinearPerpetual", "status": "Trading", "quoteCoin": "USDC", "symbolType": ""},
					{"symbol": "NVDAUSDT", "contractType": "LinearPerpetual", "status": "Trading", "quoteCoin": "USDT", "symbolType": "stock"},
					{"symbol": "NEWUSDT", "contractType": "LinearPerpetual", "status": "Trading", "quoteCoin": "USDT", "symbolType": "innovation"},
				},
			},
		}
		if cursor == "" {
			page["result"].(map[string]any)["nextPageCursor"] = "page-2"
		} else {
			page["result"].(map[string]any)["list"] = []map[string]any{
				{"symbol": "ETHUSDT", "contractType": "LinearPerpetual", "status": "Trading", "quoteCoin": "USDT", "symbolType": ""},
			}
		}
		_ = json.NewEncoder(w).Encode(page)
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client())
	instruments, err := client.Instruments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(instruments) != 3 || instruments[0].Symbol != "BTCUSDT" || instruments[1].Symbol != "NEWUSDT" || instruments[2].Symbol != "ETHUSDT" {
		t.Fatalf("instruments %v, want the USDT crypto perpetuals only", instruments)
	}
}

func TestBybitInstrumentsRejectsALoopingCursor(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0, "retMsg": "OK",
			"result": map[string]any{
				"list":           []map[string]any{{"symbol": "BTCUSDT", "contractType": "LinearPerpetual", "status": "Trading", "quoteCoin": "USDT", "symbolType": ""}},
				"nextPageCursor": "same",
			},
		})
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client())
	if _, err := client.Instruments(t.Context()); !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want the looping cursor refused", err)
	}
}

func TestBybitRetriesA429WithRetryAfter(t *testing.T) {
	var calls atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"retCode":10006,"retMsg":"Too many visits"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0, "retMsg": "OK",
			"result": map[string]any{
				"list": [][]string{{strconv.FormatInt(clockAt.UnixMilli(), 10), "1", "2", "0.5", "1.5", "10", "100"}},
			},
		})
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client()).
		WithRetry(quoteload.RetryPolicy{Attempts: 6, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	candles, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute,
		From:       clockAt,
		To:         clockAt,
	})
	if err != nil {
		t.Fatalf("error %v, want the retry to succeed", err)
	}
	if len(candles) != 1 {
		t.Errorf("candles %d, want one after the retry", len(candles))
	}
	if calls.Load() != 2 {
		t.Errorf("calls %d, want the one retry", calls.Load())
	}
}

func TestBybitGivesUpAfterRepeatedServerErrors(t *testing.T) {
	var calls atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client()).
		WithRetry(quoteload.RetryPolicy{Attempts: 6, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	_, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute,
		From:       clockAt,
		To:         clockAt,
	})
	if !errors.Is(err, quoteload.ErrStatus) {
		t.Fatalf("error %v, want the exhausted retries", err)
	}
	if got := calls.Load(); got != 6 {
		t.Errorf("calls %d, want the six attempts of the retry budget", got)
	}
}

func TestHyperliquidCandlesParsesTheSnapshot(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/" && r.URL.Path != "" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		var payload struct {
			Type string `json:"type"`
			Req  struct {
				Coin      string `json:"coin"`
				Interval  string `json:"interval"`
				StartTime int64  `json:"startTime"`
				EndTime   int64  `json:"endTime"`
			} `json:"req"`
		}
		body := json.NewDecoder(r.Body)
		if err := body.Decode(&payload); err != nil {
			t.Errorf("body: %v", err)
		}
		if payload.Type != "candleSnapshot" || payload.Req.Coin != "BTC" || payload.Req.Interval != "1m" {
			t.Errorf("payload %+v", payload)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"t": clockAt.UnixMilli(), "o": "1", "h": "2", "l": "0.5", "c": "1.5", "v": "10"},
			{"t": clockAt.Add(-time.Minute).UnixMilli(), "o": "", "h": "2", "l": "0.5", "c": "1.5", "v": "10"},
		})
	})
	client := quoteload.NewHyperliquid(credsFor("hyperliquid", server.URL, ""), server.Client())
	candles, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTC"},
		Timeframe:  quoteload.Minute,
		From:       clockAt.Add(-time.Minute),
		To:         clockAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(candles) != 1 {
		t.Fatalf("candles %d, want the one row with prices", len(candles))
	}
	if candles[0].Open != 1 || candles[0].Volume != 10 {
		t.Errorf("candle %+v", candles[0])
	}
}

func TestHyperliquidUnknownCoinIsARefusal(t *testing.T) {
	var calls atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("null"))
	})
	client := quoteload.NewHyperliquid(credsFor("hyperliquid", server.URL, ""), server.Client()).
		WithRetry(quoteload.RetryPolicy{Attempts: 6, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	_, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "NOPE"},
		Timeframe:  quoteload.Minute,
		From:       clockAt,
		To:         clockAt,
	})
	if !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want the unknown instrument refused", err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls %d, want the refusal answered once", calls.Load())
	}
}

func TestHyperliquidInstrumentsSkipsDelistedCoins(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("body: %v", err)
		}
		if payload["type"] != "meta" {
			t.Errorf("payload %v", payload)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"universe": []map[string]any{
				{"name": "BTC"},
				{"name": "OLD", "isDelisted": true},
				{"name": "ETH"},
			},
		})
	})
	client := quoteload.NewHyperliquid(credsFor("hyperliquid", server.URL, ""), server.Client())
	instruments, err := client.Instruments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(instruments) != 2 || instruments[0].Symbol != "BTC" || instruments[1].Symbol != "ETH" {
		t.Fatalf("instruments %v, want the two live coins", instruments)
	}
}

func TestHyperliquidMetaErrorIsARefusal(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"err": "service unavailable"})
	})
	client := quoteload.NewHyperliquid(credsFor("hyperliquid", server.URL, ""), server.Client())
	if _, err := client.Instruments(t.Context()); !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want the meta refusal", err)
	}
}

func TestFinamCandlesOpensASessionAndParsesBars(t *testing.T) {
	var sessions atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions":
			sessions.Add(1)
			var payload map[string]string
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("session body: %v", err)
			}
			if payload["secret"] != "api-token" {
				t.Errorf("session secret %q", payload["secret"])
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt-1"})
		case "/v1/instruments/SBER@MISX/bars":
			if got := r.Header.Get("Authorization"); got != "Bearer jwt-1" {
				t.Errorf("authorization %q", got)
			}
			query := r.URL.Query()
			if query.Get("timeframe") != "TIME_FRAME_M1" {
				t.Errorf("timeframe %q", query.Get("timeframe"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"symbol": "SBER@MISX",
				"bars": []map[string]any{
					{"timestamp": "2026-12-13T11:59:00Z",
						"open": map[string]string{"value": "100"}, "high": map[string]string{"value": "101"},
						"low": map[string]string{"value": "99"}, "close": map[string]string{"value": "100.5"},
						"volume": map[string]string{"value": "1000"}, "is_data_snapshot": false},
					{"timestamp": "2026-12-13T12:00:00Z",
						"open": map[string]string{"value": "1"}, "high": map[string]string{"value": "1"},
						"low": map[string]string{"value": "1"}, "close": map[string]string{"value": "1"},
						"volume": map[string]string{"value": "1"}, "is_data_snapshot": true},
				},
			})
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	})
	client := quoteload.NewFinam(credsFor("finam", server.URL, "api-token"), server.Client())
	candles, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "SBER", ExternalMarket: "MISX"},
		Timeframe:  quoteload.Minute,
		From:       clockAt.Add(-time.Minute),
		To:         clockAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(candles) != 1 {
		t.Fatalf("candles %d, want the one closed bar", len(candles))
	}
	if candles[0].Open != 100 || candles[0].Close != 100.5 || candles[0].Volume != 1000 {
		t.Errorf("candle %+v", candles[0])
	}
	if sessions.Load() != 1 {
		t.Errorf("sessions %d, want one per run", sessions.Load())
	}

	if _, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "SBER", ExternalMarket: "MISX"},
		Timeframe:  quoteload.Minute, From: clockAt.Add(-time.Minute), To: clockAt,
	}); err != nil {
		t.Fatal(err)
	}
	if sessions.Load() != 1 {
		t.Errorf("sessions %d, want the cached session reused", sessions.Load())
	}
}

func TestFinamReopensTheSessionOn401(t *testing.T) {
	var sessions, bars atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions":
			count := sessions.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt-" + strconv.Itoa(int(count))})
		case "/v1/instruments/SBER@MISX/bars":
			if bars.Add(1) == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":16,"message":"Token is invalid or malformed"}`))
				return
			}
			if got := r.Header.Get("Authorization"); got != "Bearer jwt-2" {
				t.Errorf("authorization %q, want the refreshed session", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"symbol": "SBER@MISX", "bars": []any{}})
		}
	})
	client := quoteload.NewFinam(credsFor("finam", server.URL, "api-token"), server.Client())
	if _, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "SBER", ExternalMarket: "MISX"},
		Timeframe:  quoteload.Minute, From: clockAt.Add(-time.Minute), To: clockAt,
	}); err != nil {
		t.Fatal(err)
	}
	if sessions.Load() != 2 || bars.Load() != 2 {
		t.Errorf("sessions %d bars %d, want one re-open and one repeat", sessions.Load(), bars.Load())
	}
}

func TestFinamInstrumentsKeepsStocksAndFuturesAcrossPages(t *testing.T) {
	var cursors []string
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions":
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt"})
		case "/v1/assets/all":
			if !r.Close {
				t.Errorf("connection kept alive, want Connection: close on a listing page")
			}
			if r.URL.Query().Get("only_active") != "true" {
				t.Errorf("only_active = %q, want true", r.URL.Query().Get("only_active"))
			}
			cursor := r.URL.Query().Get("cursor")
			cursors = append(cursors, cursor)
			switch cursor {
			case "":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"assets": []map[string]any{
						{"ticker": "SBER", "mic": "MISX", "type": "EQUITIES"},
						{"ticker": "OFZ26207", "mic": "MISX", "type": "BONDS"},
						{"ticker": "OLD", "mic": "MISX", "type": "EQUITIES", "is_archived": true},
						{"ticker": "SBERF", "mic": "RTSX", "type": "FUTURES"},
						{"ticker": "IMOEX", "mic": "RTSX", "type": "INDICES"},
						{"ticker": "GAZP", "mic": "RUSX", "type": "EQUITIES"},
						{"ticker": "AAPL", "mic": "XNAS", "type": "EQUITIES"},
					},
					"next_cursor": "page-2",
				})
			case "page-2":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"assets": []map[string]any{
						{"ticker": "RIH7", "mic": "RTSX", "type": "FUTURES"},
					},
					"next_cursor": "0",
				})
			default:
				t.Errorf("unexpected cursor %q", cursor)
			}
		}
	})
	client := quoteload.NewFinam(credsFor("finam", server.URL, "api-token"), server.Client())
	instruments, err := client.Instruments(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(cursors) != 2 || cursors[0] != "" || cursors[1] != "page-2" {
		t.Fatalf("cursors %v, want an empty first cursor and page-2", cursors)
	}
	if len(instruments) != 3 {
		t.Fatalf("instruments %v, want SBER, SBERF and RIH7", instruments)
	}
	want := []struct {
		symbol, market, kind string
	}{
		{"SBER", "MISX", "EQUITIES"},
		{"SBERF", "RTSX", "FUTURES"},
		{"RIH7", "RTSX", "FUTURES"},
	}
	for i, row := range want {
		instrument := instruments[i]
		if instrument.Symbol != row.symbol || instrument.Exchange != "MOEX" ||
			instrument.ExternalMarket != row.market {
			t.Errorf("instrument %+v, want %s on MOEX via %s", instrument, row.symbol, row.market)
		}
		if instrument.Kind == nil || *instrument.Kind != row.kind {
			t.Errorf("%s kind %v, want %s", row.symbol, instrument.Kind, row.kind)
		}
	}
}

func TestFinamInstrumentsRejectsALoopingCursor(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions":
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt"})
		case "/v1/assets/all":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"assets":      []map[string]any{},
				"next_cursor": "page-2",
			})
		}
	})
	client := quoteload.NewFinam(credsFor("finam", server.URL, "api-token"), server.Client())
	if _, err := client.Instruments(t.Context()); !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want a looping cursor refused", err)
	}
}

func TestFinamApiErrorCarriesTheMessage(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sessions" {
			_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt"})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":3,"message":"Символ должен быть в виде ticker@mic"}`))
	})
	client := quoteload.NewFinam(credsFor("finam", server.URL, "api-token"), server.Client())
	_, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "SBER"},
		Timeframe:  quoteload.Minute, From: clockAt.Add(-time.Minute), To: clockAt,
	})
	if !errors.Is(err, quoteload.ErrRefused) || !strings.Contains(err.Error(), "ticker@mic") {
		t.Fatalf("error %v, want the API message kept", err)
	}
}

func TestFinamResolveAcceptsKeptMics(t *testing.T) {
	client := quoteload.NewFinam(nil, nil)
	instrument, err := client.Resolve(t.Context(), "sber@misx")
	if err != nil || instrument.Symbol != "SBER" || instrument.Exchange != "MOEX" {
		t.Fatalf("resolve %+v %v", instrument, err)
	}
	instrument, err = client.Resolve(t.Context(), "SBER")
	if err != nil || instrument.ExternalMarket != "MISX" {
		t.Fatalf("bare ticker resolve %+v %v", instrument, err)
	}
	instrument, err = client.Resolve(t.Context(), "sberf@rtsx")
	if err != nil || instrument.Symbol != "SBERF" || instrument.Exchange != "MOEX" ||
		instrument.ExternalMarket != "RTSX" {
		t.Fatalf("futures resolve %+v %v", instrument, err)
	}
	if _, err := client.Resolve(t.Context(), "AAPL@XNAS"); !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want a foreign MIC refused", err)
	}
	if _, err := client.Resolve(t.Context(), "  "); !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want an empty symbol refused", err)
	}
}

func TestMissingEndpointIsAConfigurationError(t *testing.T) {
	client := quoteload.NewBybit(fakeCredentials{endpoints: map[string]string{}, secrets: map[string]string{}, missing: map[string]bool{}}, nil)
	_, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute, From: clockAt, To: clockAt,
	})
	if !errors.Is(err, quoteload.ErrNotConfigured) {
		t.Fatalf("error %v, want the missing endpoint named", err)
	}
}

func TestFinamWithoutASecretIsAConfigurationError(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("the client called the exchange without a credential")
	})
	client := quoteload.NewFinam(credsFor("finam", server.URL, ""), server.Client())
	_, err := client.Instruments(t.Context())
	if !errors.Is(err, quoteload.ErrNotConfigured) {
		t.Fatalf("error %v, want the missing secret named", err)
	}
}

func TestRetryAfterAcceptsBothHeaderForms(t *testing.T) {
	for name, value := range map[string]string{
		"seconds": "1",
		"date":    time.Now().UTC().Add(2 * time.Second).Format(http.TimeFormat),
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("Retry-After", value)
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"retCode": 0, "retMsg": "OK",
					"result": map[string]any{"list": [][]string{}},
				})
			})
			client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client()).
				WithRetry(quoteload.RetryPolicy{
					Attempts: 2, BaseDelay: time.Millisecond, MaxDelay: 200 * time.Millisecond,
				})
			start := time.Now()
			if _, err := client.Candles(t.Context(), quoteload.CandlesRequest{
				Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
				Timeframe:  quoteload.Minute, From: clockAt, To: clockAt,
			}); err != nil {
				t.Fatalf("error %v", err)
			}
			if elapsed := time.Since(start); elapsed < 150*time.Millisecond {
				t.Errorf("retry paused %s, want the %q Retry-After honoured over the backoff", elapsed, value)
			}
			if calls.Load() != 2 {
				t.Errorf("calls %d, want one retry", calls.Load())
			}
		})
	}
}

func TestFortyTwoStatusIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("access too frequent"))
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client())
	_, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute, From: clockAt, To: clockAt,
	})
	if !errors.Is(err, quoteload.ErrStatus) {
		t.Fatalf("error %v, want the refusal status", err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls %d, want no retry of a 4xx", calls.Load())
	}
}

func TestMalformedAnswerIsARefusal(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not json</html>"))
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client())
	if _, err := client.Instruments(t.Context()); !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want the malformed answer refused", err)
	}
}

func TestEmptyAnswerIsARefusal(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client())
	if _, err := client.Instruments(t.Context()); !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want the empty answer refused", err)
	}
}

func TestInflightTimeoutRetriesTheAttempt(t *testing.T) {
	var calls atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			time.Sleep(60 * time.Millisecond)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0, "retMsg": "OK",
			"result": map[string]any{
				"list": [][]string{{strconv.FormatInt(clockAt.UnixMilli(), 10), "1", "2", "0.5", "1.5", "10", "100"}},
			},
		})
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client()).
		WithRetry(quoteload.RetryPolicy{
			Attempts:        2,
			BaseDelay:       time.Millisecond,
			MaxDelay:        2 * time.Millisecond,
			InflightTimeout: 20 * time.Millisecond,
		})
	candles, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute,
		From:       clockAt,
		To:         clockAt,
	})
	if err != nil {
		t.Fatalf("error %v, want the hung attempt retried", err)
	}
	if len(candles) != 1 {
		t.Errorf("candles %d, want the answer of the second attempt", len(candles))
	}
	if calls.Load() != 2 {
		t.Errorf("calls %d, want the attempt timeout retried once", calls.Load())
	}
}

func TestHungAttemptsDoNotClaimTheRunDeadline(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond)
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client()).
		WithRetry(quoteload.RetryPolicy{
			Attempts:        2,
			BaseDelay:       time.Millisecond,
			MaxDelay:        2 * time.Millisecond,
			InflightTimeout: 20 * time.Millisecond,
		})
	ctx := t.Context()
	_, err := client.Candles(ctx, quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute,
		From:       clockAt,
		To:         clockAt,
	})
	if err == nil {
		t.Fatal("want the exhausted attempts to fail")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v must not be the run deadline: the attempts hang, the run is alive", err)
	}
	if ctx.Err() != nil {
		t.Fatalf("run context %v, want it untouched by the attempt timeouts", ctx.Err())
	}
	if !strings.Contains(err.Error(), "время ожидания") {
		t.Errorf("error %v, want the exchange timeout named", err)
	}
}

func TestTransientDropIsRetried(t *testing.T) {
	var calls atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0, "retMsg": "OK",
			"result": map[string]any{
				"list": [][]string{{strconv.FormatInt(clockAt.UnixMilli(), 10), "1", "2", "0.5", "1.5", "10", "100"}},
			},
		})
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client()).
		WithRetry(quoteload.RetryPolicy{Attempts: 2, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	candles, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute,
		From:       clockAt,
		To:         clockAt,
	})
	if err != nil {
		t.Fatalf("error %v, want the dropped connection retried", err)
	}
	if len(candles) != 1 {
		t.Errorf("candles %d, want the answer of the second attempt", len(candles))
	}
	if calls.Load() != 2 {
		t.Errorf("calls %d, want the drop retried once", calls.Load())
	}
}

func TestStatusErrorClipKeepsUTF8(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(strings.Repeat("о", 400)))
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client()).
		WithRetry(quoteload.RetryPolicy{Attempts: 1})
	_, err := client.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute, From: clockAt, To: clockAt,
	})
	if !errors.Is(err, quoteload.ErrStatus) {
		t.Fatalf("error %v, want the status error", err)
	}
	if !utf8.ValidString(err.Error()) {
		t.Fatalf("error %q is not valid UTF-8: the clip split a rune", err.Error())
	}
}

func TestFinamScrubsTheSecretAndTheJWT(t *testing.T) {
	const secret = "api-token"
	cases := map[string]struct {
		status int
		body   string
		want   error
	}{
		"refusal": {
			status: http.StatusBadRequest,
			body:   `{"code":3,"message":"rejected %s with %s"}`,
			want:   quoteload.ErrRefused,
		},
		"status": {
			status: http.StatusServiceUnavailable,
			body:   "boom %s %s",
			want:   quoteload.ErrStatus,
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/sessions" {
					_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt-1"})
					return
				}
				w.WriteHeader(test.status)
				_, _ = fmt.Fprintf(w, test.body, secret, r.Header.Get("Authorization"))
			})
			client := quoteload.NewFinam(credsFor("finam", server.URL, secret), server.Client()).
				WithRetry(quoteload.RetryPolicy{Attempts: 2, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
			_, err := client.Candles(t.Context(), quoteload.CandlesRequest{
				Instrument: quoteload.Instrument{ExternalSymbol: "SBER", ExternalMarket: "MISX"},
				Timeframe:  quoteload.Minute, From: clockAt.Add(-time.Minute), To: clockAt,
			})
			if !errors.Is(err, test.want) {
				t.Fatalf("error %v, want %v", err, test.want)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error %q leaks the connection secret", err.Error())
			}
			if strings.Contains(err.Error(), "jwt-1") {
				t.Errorf("error %q leaks the session JWT", err.Error())
			}
		})
	}
}

func TestHyperliquidResolveFindsTheCoinCaseInsensitively(t *testing.T) {
	var metas atomic.Int32
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("body: %v", err)
		}
		if payload["type"] != "meta" {
			t.Errorf("payload %v, want the meta request", payload)
		}
		metas.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"universe": []map[string]any{
				{"name": "kPEPE"},
				{"name": "KAS"},
				{"name": "BTC"},
			},
		})
	})
	client := quoteload.NewHyperliquid(credsFor("hyperliquid", server.URL, ""), server.Client())

	pepe, err := client.Resolve(t.Context(), "KPEPE")
	if err != nil {
		t.Fatalf("resolve KPEPE: %v", err)
	}
	if pepe.ExternalSymbol != "kPEPE" || pepe.Symbol != "KPEPE" {
		t.Errorf("resolved %+v, want the exchange's kPEPE casing", pepe)
	}
	if pepe.Kind == nil || *pepe.Kind != "perpetual" {
		t.Errorf("kind %v, want the perpetual kind", pepe.Kind)
	}

	kas, err := client.Resolve(t.Context(), "kas")
	if err != nil {
		t.Fatalf("resolve kas: %v", err)
	}
	if kas.ExternalSymbol != "KAS" || kas.Symbol != "KAS" {
		t.Errorf("resolved %+v, want KAS", kas)
	}

	if _, err := client.Resolve(t.Context(), "NOPE"); !errors.Is(err, quoteload.ErrRefused) {
		t.Fatalf("error %v, want the unknown coin refused", err)
	}
	if metas.Load() != 2 {
		t.Errorf("meta calls %d, want the first fetch and the miss refresh", metas.Load())
	}
}

func TestFinamPicksUpUpdatedSecretWithoutRestart(t *testing.T) {
	var currentSecret atomic.Value
	currentSecret.Store("typo-token")
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/sessions":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body["secret"] {
			case "good-token":
				_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt-good"})
			case "rotated-token":
				_ = json.NewEncoder(w).Encode(map[string]string{"token": "jwt-rotated"})
			default:
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"code":16,"message":"bad secret"}`))
			}
		case "/v1/instruments/SBER@MISX/bars":
			if r.Header.Get("Authorization") != "Bearer jwt-good" &&
				r.Header.Get("Authorization") != "Bearer jwt-rotated" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if currentSecret.Load().(string) == "rotated-token" &&
				r.Header.Get("Authorization") == "Bearer jwt-good" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"symbol": "SBER@MISX", "bars": []any{}})
		}
	})
	creds := dynamicCredentials{url: server.URL, secret: func() string { return currentSecret.Load().(string) }}
	client := quoteload.NewFinam(creds, server.Client()).
		WithRetry(quoteload.RetryPolicy{Attempts: 2, BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond})
	req := quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "SBER", ExternalMarket: "MISX"},
		Timeframe:  quoteload.Minute, From: clockAt.Add(-time.Minute), To: clockAt,
	}

	if _, err := client.Candles(t.Context(), req); !errors.Is(err, quoteload.ErrNotConfigured) {
		t.Fatalf("error %v, want bad token reported as ErrNotConfigured", err)
	}

	currentSecret.Store("good-token")
	if _, err := client.Candles(t.Context(), req); err != nil {
		t.Fatalf("after fixing token in store: %v", err)
	}

	currentSecret.Store("rotated-token")
	if _, err := client.Candles(t.Context(), req); err != nil {
		t.Fatalf("after rotating token mid-process: %v", err)
	}
}

type dynamicCredentials struct {
	url    string
	secret func() string
}

func (d dynamicCredentials) Endpoint(_ context.Context, _, _ string) (string, bool, error) {
	return d.url, true, nil
}

func (d dynamicCredentials) ServiceSecret(_ context.Context, _, _ string) (string, bool, error) {
	return d.secret(), true, nil
}

func TestCandleParsersDropEpochTimestampsAndInvertedBars(t *testing.T) {
	bybitSrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0, "retMsg": "OK",
			"result": map[string]any{
				"symbol": "BTCUSDT",
				"list": [][]string{
					{"0", "10", "11", "9", "10.5", "1", "10"},
					{"-60000", "10", "11", "9", "10.5", "1", "10"},
					{"1797000000000", "10", "8", "9", "10.5", "1", "10"},
					{"1797000060000", "10", "11", "9", "10.5", "1", "10"},
				},
			},
		})
	})
	bybit := quoteload.NewBybit(credsFor("bybit", bybitSrv.URL, ""), bybitSrv.Client())
	candles, err := bybit.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTCUSDT"},
		Timeframe:  quoteload.Minute, From: clockAt.Add(-time.Hour), To: clockAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(candles) != 1 || !candles[0].Time.Equal(time.UnixMilli(1797000060000).UTC()) {
		t.Fatalf("bybit candles %+v, want only the valid bar kept", candles)
	}

	hlSrv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"t": 0, "o": "10", "h": "11", "l": "9", "c": "10.5", "v": "1"},
			{"t": 1797000000000, "o": "12", "h": "11", "l": "9", "c": "10.5", "v": "1"},
			{"t": 1797000060000, "o": "10", "h": "11", "l": "9", "c": "10.5", "v": "1"},
		})
	})
	hl := quoteload.NewHyperliquid(credsFor("hyperliquid", hlSrv.URL, ""), hlSrv.Client())
	candles, err = hl.Candles(t.Context(), quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "BTC"},
		Timeframe:  quoteload.Minute, From: clockAt.Add(-time.Hour), To: clockAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(candles) != 1 || !candles[0].Time.Equal(time.UnixMilli(1797000060000).UTC()) {
		t.Fatalf("hyperliquid candles %+v, want only the valid bar kept", candles)
	}
}

func TestOversizedResponseIsRefusedExplicitly(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		chunk := strings.Repeat("a", 64<<10)
		for written := 0; written <= 32<<20; written += len(chunk) {
			if _, err := w.Write([]byte(chunk)); err != nil {
				return
			}
		}
	})
	client := quoteload.NewBybit(credsFor("bybit", server.URL, ""), server.Client())
	_, err := client.Instruments(t.Context())
	if !errors.Is(err, quoteload.ErrRefused) || !strings.Contains(err.Error(), "превышает лимит") {
		t.Fatalf("error %v, want explicit oversized-response refusal", err)
	}
}
