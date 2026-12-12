package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zakharovellia/trading_helper/streamer/internal/providers"
)

func TestHyperliquidRead(t *testing.T) {
	now := time.Now()
	openStart := now.Add(-2 * time.Minute).UnixMilli()
	openEnd := now.Add(-time.Minute).UnixMilli()
	frame := fmt.Sprintf(
		`{"channel":"candle","data":{"t":%d,"T":%d,"s":"BTC","o":"50000","h":"50200","l":"49900","c":"50100","v":"12.5"}}`,
		openStart, openEnd)

	ticks := NewHyperliquid(nil).Read([]byte(frame))
	if len(ticks) != 1 {
		t.Fatalf("тиков: %d", len(ticks))
	}
	bar := ticks[0].Bar
	if bar.Open != 50000 || bar.High != 50200 || bar.Low != 49900 || bar.Close != 50100 || bar.Volume != 12.5 {
		t.Fatalf("свеча: %+v", bar)
	}
	if !bar.Datetime.Time().Equal(time.UnixMilli(openStart).UTC()) {
		t.Fatalf("начало: %s", bar.Datetime.Time())
	}
	if !ticks[0].Closed {
		t.Fatal("свеча с концом в прошлом должна быть закрыта")
	}

	formingStart := now.UnixMilli()
	formingEnd := now.Add(time.Minute).UnixMilli()
	forming := fmt.Sprintf(`{"channel":"candle","data":{"t":%d,"T":%d,"s":"BTC","o":"1","h":"1","l":"1","c":"1","v":"1"}}`,
		formingStart, formingEnd)
	ticks = NewHyperliquid(nil).Read([]byte(forming))
	if len(ticks) != 1 || ticks[0].Closed {
		t.Fatalf("формирующаяся свеча: %+v", ticks)
	}
	if ticks := NewHyperliquid(nil).Read([]byte(`{"channel":"pong"}`)); ticks != nil {
		t.Fatalf("служебный кадр: %+v", ticks)
	}
}

func TestHyperliquidSubscribeFrame(t *testing.T) {
	frame := string(NewHyperliquid(nil).SubscribeFrame(providers.Subscription{ExternalSymbol: "BTC"}))
	if frame != `{"method":"subscribe","subscription":{"coin":"BTC","interval":"1m","type":"candle"}}` {
		t.Fatalf("кадр: %s", frame)
	}
}

func TestBybitRead(t *testing.T) {
	frame := `{"topic":"kline.1.BTCUSDT","data":[{"start":1764763200000,"open":"50000","high":"50200","low":"49900","close":"50100","volume":"12.5","confirm":true}]}`
	ticks := NewBybit(nil).Read([]byte(frame))
	if len(ticks) != 1 {
		t.Fatalf("тиков: %d", len(ticks))
	}
	bar := ticks[0].Bar
	if !bar.Datetime.Time().Equal(time.Date(2025, 12, 3, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("начало: %s", bar.Datetime.Time())
	}
	if bar.Close != 50100 || bar.Volume != 12.5 || !ticks[0].Closed {
		t.Fatalf("свеча: %+v", ticks[0])
	}
	if ticks := NewBybit(nil).Read([]byte(`{"op":"pong"}`)); ticks != nil {
		t.Fatalf("служебный кадр: %+v", ticks)
	}
}

func TestBybitSubscribeFrame(t *testing.T) {
	frame := string(NewBybit(nil).SubscribeFrame(providers.Subscription{ExternalSymbol: "BTCUSDT"}))
	if frame != `{"args":["kline.1.BTCUSDT"],"op":"subscribe"}` {
		t.Fatalf("кадр: %s", frame)
	}
	if string(NewBybit(nil).PingFrame()) != `{"op":"ping"}` {
		t.Fatalf("ping: %s", NewBybit(nil).PingFrame())
	}
}

func TestFinamRead(t *testing.T) {
	frame := `{"bars":[{"timestamp":"2026-12-03T10:17:00Z","open":"1","high":"2","low":"0.5","close":"1.5","volume":"10","is_closed":true,"timeframe":"TIME_FRAME_M1"}]}`
	ticks := NewFinam(nil).Read([]byte(frame))
	if len(ticks) != 1 {
		t.Fatalf("тиков: %d", len(ticks))
	}
	bar := ticks[0].Bar
	if !bar.Datetime.Time().Equal(time.Date(2026, 12, 3, 10, 17, 0, 0, time.UTC)) {
		t.Fatalf("начало: %s", bar.Datetime.Time())
	}
	if bar.Open != 1 || bar.High != 2 || bar.Low != 0.5 || bar.Close != 1.5 || bar.Volume != 10 || !ticks[0].Closed {
		t.Fatalf("свеча: %+v", ticks[0])
	}
	if ticks := NewFinam(nil).Read([]byte(`{"bars":[]}`)); len(ticks) != 0 {
		t.Fatalf("пустой кадр: %+v", ticks)
	}
}

func TestFinamConnectOpensSession(t *testing.T) {
	var received string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/sessions" || r.Method != http.MethodPost {
			t.Errorf("запрос: %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		received = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"token":"jwt-1"}`)
	}))
	defer server.Close()

	adapter := NewFinam(server.Client())
	sub := providers.Subscription{
		ExternalSymbol: "SBER",
		ExternalMarket: "MISX",
		Route: providers.QuoteRoute{
			HistoryURL: server.URL,
			Connection: &providers.Connection{Secrets: map[string]string{"token": "tok-123"}},
		},
	}
	if _, err := adapter.Connect(context.Background(), sub); err != nil {
		t.Fatal(err)
	}
	if received != `{"secret":"tok-123"}` {
		t.Fatalf("тело сессии: %s", received)
	}
	frame := string(adapter.SubscribeFrame(sub))
	if !strings.Contains(frame, `"symbol":"SBER@MISX"`) || !strings.Contains(frame, `"token":"jwt-1"`) {
		t.Fatalf("кадр: %s", frame)
	}
}

func TestFinamConnectRejectsMissingCredentials(t *testing.T) {
	sub := providers.Subscription{Route: providers.QuoteRoute{HistoryURL: "http://example.invalid"}}
	if _, err := NewFinam(nil).Connect(context.Background(), sub); err == nil {
		t.Fatal("ожидалась ошибка про подключение")
	}
	sub.Route.Connection = &providers.Connection{Secrets: map[string]string{}}
	if _, err := NewFinam(nil).Connect(context.Background(), sub); err == nil {
		t.Fatal("ожидалась ошибка про токен")
	}
}
