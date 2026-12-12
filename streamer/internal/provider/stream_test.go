package provider

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/zakharovellia/trading_helper/streamer/internal/model"
	"github.com/zakharovellia/trading_helper/streamer/internal/providers"
)

func TestStreamSubscribesAndDeliversTicks(t *testing.T) {
	upgrader := websocket.Upgrader{}
	subscribeFrames := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, frame, err := conn.ReadMessage()
		if err != nil {
			return
		}
		subscribeFrames <- string(frame)
		_ = conn.WriteMessage(websocket.TextMessage, []byte(
			`{"topic":"kline.1.BTCUSDT","data":[{"start":1764763200000,"open":"1","high":"2","low":"0.5","close":"1.5","volume":"3","confirm":false}]}`))
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	sub := providers.Subscription{
		Symbol:         "BTCUSDT",
		Provider:       "bybit",
		ExternalSymbol: "BTCUSDT",
		Route:          providers.QuoteRoute{Endpoint: "ws" + strings.TrimPrefix(server.URL, "http")},
	}
	ticks := make(chan model.Tick, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := NewStream(
		NewBybit(nil),
		sub,
		func(tick model.Tick) { ticks <- tick },
		DefaultDialer(),
		slog.New(slog.NewTextHandler(io.Discard, nil)),
	)
	go stream.Run(ctx)

	select {
	case frame := <-subscribeFrames:
		if !strings.Contains(frame, `"kline.1.BTCUSDT"`) {
			t.Fatalf("кадр подписки: %s", frame)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("подписка не отправлена")
	}
	select {
	case tick := <-ticks:
		if tick.Bar.Close != 1.5 || tick.Bar.Volume != 3 || tick.Closed {
			t.Fatalf("тик: %+v", tick)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("тик не доставлен")
	}
}
