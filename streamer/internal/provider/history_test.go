package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

func TestHyperliquidHistory(t *testing.T) {
	from := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 3, 10, 3, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("метод: %s", r.Method)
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
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("тело: %v", err)
		}
		if payload.Type != "candleSnapshot" || payload.Req.Coin != "BTC" || payload.Req.Interval != "1m" {
			t.Errorf("запрос: %+v", payload)
		}
		// Ответ в обратном порядке плюс свеча вне диапазона.
		candles := []map[string]any{
			{"t": from.Add(2 * time.Minute).UnixMilli(), "T": from.Add(3 * time.Minute).UnixMilli(), "o": "3", "h": "3", "l": "3", "c": "3", "v": "3"},
			{"t": from.UnixMilli(), "T": from.Add(time.Minute).UnixMilli(), "o": "2", "h": "2", "l": "2", "c": "2", "v": "2"},
			{"t": from.Add(-time.Minute).UnixMilli(), "T": from.UnixMilli(), "o": "1", "h": "1", "l": "1", "c": "1", "v": "1"},
		}
		_ = json.NewEncoder(w).Encode(candles)
	}))
	defer server.Close()

	sub := providers.Subscription{
		ExternalSymbol: "BTC",
		Route:          providers.QuoteRoute{HistoryURL: server.URL},
	}
	bars, err := NewHyperliquid(server.Client()).History(context.Background(), sub, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 {
		t.Fatalf("свечей: %d, %+v", len(bars), bars)
	}
	if !bars[0].Datetime.Time().Equal(from) || bars[0].Close != 2 {
		t.Fatalf("первая свеча: %+v", bars[0])
	}
	if !bars[1].Datetime.Time().Equal(from.Add(2*time.Minute)) || bars[1].Close != 3 {
		t.Fatalf("вторая свеча: %+v", bars[1])
	}
}

func TestBybitHistory(t *testing.T) {
	from := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 3, 10, 3, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v5/market/kline" {
			t.Errorf("путь: %s", r.URL.Path)
		}
		query := r.URL.Query()
		if query.Get("category") != "linear" || query.Get("symbol") != "BTCUSDT" || query.Get("interval") != "1" {
			t.Errorf("query: %s", r.URL.RawQuery)
		}
		// Bybit отдаёт свечи от новых к старым плюс свечу вне диапазона.
		rows := [][]string{
			{fmt.Sprint(from.Add(2 * time.Minute).UnixMilli()), "3", "3", "3", "3", "3", "0"},
			{fmt.Sprint(from.UnixMilli()), "2", "2", "2", "2", "2", "0"},
			{fmt.Sprint(from.Add(-time.Minute).UnixMilli()), "1", "1", "1", "1", "1", "0"},
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0,
			"retMsg":  "OK",
			"result":  map[string]any{"list": rows},
		})
	}))
	defer server.Close()

	sub := providers.Subscription{
		ExternalSymbol: "BTCUSDT",
		Route:          providers.QuoteRoute{HistoryURL: server.URL},
	}
	bars, err := NewBybit(server.Client()).History(context.Background(), sub, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 {
		t.Fatalf("свечей: %d, %+v", len(bars), bars)
	}
	if !bars[0].Datetime.Time().Equal(from) || bars[0].Close != 2 {
		t.Fatalf("первая свеча: %+v", bars[0])
	}
	if !bars[1].Datetime.Time().Equal(from.Add(2*time.Minute)) || bars[1].Close != 3 {
		t.Fatalf("вторая свеча: %+v", bars[1])
	}
}

func TestBybitHistoryDropsBadRows(t *testing.T) {
	from := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	to := from.Add(3 * time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rows := [][]string{
			{fmt.Sprint(from.UnixMilli()), "1", "1", "1", "1", "1", "0"},
			{fmt.Sprint(from.Add(time.Minute).UnixMilli()), "NaN", "1", "1", "1", "1", "0"},
			{fmt.Sprint(from.Add(2 * time.Minute).UnixMilli()), "-1", "1", "1", "1", "1", "0"},
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0,
			"retMsg":  "OK",
			"result":  map[string]any{"list": rows},
		})
	}))
	defer server.Close()

	sub := providers.Subscription{
		ExternalSymbol: "BTCUSDT",
		Route:          providers.QuoteRoute{HistoryURL: server.URL},
	}
	bars, err := NewBybit(server.Client()).History(context.Background(), sub, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 1 || bars[0].Close != 1 {
		t.Fatalf("свечи: %+v", bars)
	}
}

func TestBybitHistoryPaginates(t *testing.T) {
	to := time.Date(2026, 12, 3, 11, 0, 0, 0, time.UTC)
	from := to.Add(-2000 * time.Minute)
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		query := r.URL.Query()
		switch requests {
		case 1:
			if query.Get("end") != fmt.Sprint(to.UnixMilli()) {
				t.Errorf("end первой страницы: %s", query.Get("end"))
			}
		case 2:
			if query.Get("end") != fmt.Sprint(to.Add(-1000*time.Minute).UnixMilli()) {
				t.Errorf("end второй страницы: %s", query.Get("end"))
			}
		default:
			t.Errorf("лишний запрос: %s", r.URL.RawQuery)
		}
		rows := make([][]string, 0, 1000)
		for i := (requests - 1) * 1000; i < requests*1000; i++ {
			start := to.Add(-time.Duration(i+1) * time.Minute)
			rows = append(rows, []string{fmt.Sprint(start.UnixMilli()), "1", "1", "1", "1", "1", "0"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0,
			"retMsg":  "OK",
			"result":  map[string]any{"list": rows},
		})
	}))
	defer server.Close()

	sub := providers.Subscription{
		ExternalSymbol: "BTCUSDT",
		Route:          providers.QuoteRoute{HistoryURL: server.URL},
	}
	bars, err := NewBybit(server.Client()).History(context.Background(), sub, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 2 {
		t.Fatalf("запросов: %d", requests)
	}
	if len(bars) != 2000 {
		t.Fatalf("свечей: %d", len(bars))
	}
	if !bars[0].Datetime.Time().Equal(from) || !bars[len(bars)-1].Datetime.Time().Equal(to.Add(-time.Minute)) {
		t.Fatalf("границы: %s .. %s", bars[0].Datetime.Time(), bars[len(bars)-1].Datetime.Time())
	}
}

func TestFinamHistory(t *testing.T) {
	from := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 3, 10, 3, 0, 0, time.UTC)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			_, _ = fmt.Fprint(w, `{"token":"jwt-1"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/instruments/SBER@MISX/bars":
			if r.Header.Get("Authorization") != "Bearer jwt-1" {
				t.Errorf("авторизация: %s", r.Header.Get("Authorization"))
			}
			query := r.URL.Query()
			if query.Get("timeframe") != "TIME_FRAME_M1" ||
				query.Get("interval.start_time") != "2026-12-03T10:00:00Z" ||
				query.Get("interval.end_time") != "2026-12-03T10:03:00Z" {
				t.Errorf("query: %s", r.URL.RawQuery)
			}
			_, _ = fmt.Fprint(w, `{"bars":[
				{"timestamp":"2026-12-03T10:02:00Z","open":{"value":"3"},"high":"3","low":"3","close":"3","volume":"3"},
				{"timestamp":"2026-12-03T10:00:00Z","open":{"value":"2"},"high":"2","low":"2","close":"2","volume":"2"},
				{"timestamp":"2026-12-03T10:01:00Z","open":{"value":"9"},"high":"9","low":"9","close":"9","volume":"9","is_data_snapshot":true},
				{"timestamp":"2026-12-03T09:59:00Z","open":{"value":"1"},"high":"1","low":"1","close":"1","volume":"1"}]}`)
		default:
			t.Errorf("запрос: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	sub := finamSub(server.URL, "tok-123")
	bars, err := NewFinam(server.Client()).History(context.Background(), sub, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 2 {
		t.Fatalf("свечей: %d, %+v", len(bars), bars)
	}
	if !bars[0].Datetime.Time().Equal(from) || bars[0].Close != 2 {
		t.Fatalf("первая свеча: %+v", bars[0])
	}
	if !bars[1].Datetime.Time().Equal(from.Add(2*time.Minute)) || bars[1].Close != 3 {
		t.Fatalf("вторая свеча: %+v", bars[1])
	}
}

func TestFinamHistoryRefreshesExpiredSession(t *testing.T) {
	from := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Minute)
	var posts, gets int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			_, _ = fmt.Fprintf(w, `{"token":"jwt-%d"}`, atomic.AddInt32(&posts, 1))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/bars"):
			atomic.AddInt32(&gets, 1)
			if r.Header.Get("Authorization") == "Bearer jwt-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Header.Get("Authorization") != "Bearer jwt-2" {
				t.Errorf("авторизация: %s", r.Header.Get("Authorization"))
			}
			_, _ = fmt.Fprint(w, `{"bars":[{"timestamp":"2026-12-03T10:00:00Z","open":"1","high":"1","low":"1","close":"1","volume":"1"}]}`)
		default:
			t.Errorf("запрос: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	bars, err := NewFinam(server.Client()).History(context.Background(), finamSub(server.URL, "tok"), from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 1 {
		t.Fatalf("свечи: %+v", bars)
	}
	if got := atomic.LoadInt32(&posts); got != 2 {
		t.Fatalf("сессий открыто: %d", got)
	}
	if got := atomic.LoadInt32(&gets); got != 2 {
		t.Fatalf("запросов истории: %d", got)
	}
}

func TestFinamHistoryScrubsSecretAndJWT(t *testing.T) {
	const secret = "conn-secret-xyz"
	const jwt = "jwt-secret-abc"
	from := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sessions":
			_, _ = fmt.Fprintf(w, `{"token":"%s"}`, jwt)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/bars"):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, "leak jwt=%s secret=%s", r.Header.Get("Authorization"), secret)
		default:
			t.Errorf("запрос: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer server.Close()

	_, err := NewFinam(server.Client()).History(context.Background(), finamSub(server.URL, secret), from, to)
	if err == nil {
		t.Fatal("ожидалась ошибка истории")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), jwt) {
		t.Fatalf("секрет утёк: %v", err)
	}
}

func TestBybitHistoryUsesSpotMarketAndDedupesTimestamps(t *testing.T) {
	from := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	to := from.Add(2 * time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("category"); got != "spot" {
			t.Errorf("category: %s, ожидалось spot", got)
		}
		rows := [][]string{
			{fmt.Sprint(from.UnixMilli()), "1", "2", "1", "1.5", "10", "0"},
			{fmt.Sprint(from.UnixMilli()), "1", "3", "1", "2.5", "20", "0"},
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0, "retMsg": "OK",
			"result": map[string]any{"list": rows},
		})
	}))
	defer server.Close()

	bars, err := NewBybit(server.Client()).History(context.Background(), providers.Subscription{
		ExternalSymbol: "BTCUSDT",
		ExternalMarket: "SPOT",
		Route:          providers.QuoteRoute{HistoryURL: server.URL},
	}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 1 {
		t.Fatalf("дубликат минуты не схлопнут: %+v", bars)
	}
}
