package provider

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/zakharovellia/backtestthis/streamer/internal/model"
	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func streamSub(symbol, endpoint string) providers.Subscription {
	return providers.Subscription{
		Symbol:         symbol,
		Provider:       "test",
		ExternalSymbol: symbol,
		Route:          providers.QuoteRoute{Endpoint: endpoint},
	}
}

func wsURL(server *httptest.Server) string {
	return "ws" + strings.TrimPrefix(server.URL, "http")
}

func TestStreamSubscribesDeliversTicksAndCallsOnOpen(t *testing.T) {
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

	sub := streamSub("BTCUSDT", wsURL(server))
	ticks := make(chan model.Tick, 4)
	var opened sync.Once
	openedCh := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := NewStream(StreamConfig{
		Adapter: NewBybit(nil),
		Sub:     sub,
		Handler: func(_ context.Context, tick model.Tick) { ticks <- tick },
		OnOpen:  func() { opened.Do(func() { close(openedCh) }) },
		Log:     quietLogger(),
	})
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
	case <-openedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("OnOpen не вызван")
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

func TestStreamCancelExitsWhilePeerHoldsSilentSocket(t *testing.T) {
	upgrader := websocket.Upgrader{}
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		<-release
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var opened sync.Once
	openedCh := make(chan struct{})
	exited := make(chan struct{})
	stream := NewStream(StreamConfig{
		Adapter:  NewBybit(nil),
		Sub:      streamSub("BTCUSDT", wsURL(server)),
		Handler:  func(context.Context, model.Tick) {},
		OnOpen:   func() { opened.Do(func() { close(openedCh) }) },
		ReadWait: time.Hour,
		Log:      quietLogger(),
	})
	go func() {
		stream.Run(ctx)
		close(exited)
	}()

	select {
	case <-openedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("подписка не открыта")
	}
	started := time.Now()
	cancel()
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("Run не завершился по отмене контекста")
	}
	if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
		t.Fatalf("выход по отмене занял %s", elapsed)
	}
}

func TestStreamReconnectsWhenReadWaitExpires(t *testing.T) {
	upgrader := websocket.Upgrader{}
	release := make(chan struct{})
	var connects int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		if atomic.AddInt32(&connects, 1) > 1 {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(
				`{"topic":"kline.1.BTCUSDT","data":[{"start":1764763260000,"open":"1","high":"1","low":"1","close":"1","volume":"1","confirm":true}]}`))
		}
		<-release
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	ticks := make(chan model.Tick, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream := NewStream(StreamConfig{
		Adapter:   NewBybit(nil),
		Sub:       streamSub("BTCUSDT", wsURL(server)),
		Handler:   func(_ context.Context, tick model.Tick) { ticks <- tick },
		ReadWait:  80 * time.Millisecond,
		PingEvery: time.Hour,
		Log:       quietLogger(),
	})
	go stream.Run(ctx)

	select {
	case tick := <-ticks:
		if !tick.Closed {
			t.Fatalf("тик: %+v", tick)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("переподключение по readWait не случилось")
	}
	if got := atomic.LoadInt32(&connects); got < 2 {
		t.Fatalf("соединений: %d", got)
	}
}

func TestStreamReconnectsOnRefusal(t *testing.T) {
	upgrader := websocket.Upgrader{}
	tests := []struct {
		name    string
		adapter func() Adapter
		symbol  string
		refuse  string
		tick    string
	}{
		{
			name:    "bybit",
			adapter: func() Adapter { return NewBybit(nil) },
			symbol:  "BTCUSDT",
			refuse:  `{"success":false,"ret_msg":"Invalid topic"}`,
			tick:    `{"topic":"kline.1.BTCUSDT","data":[{"start":1764763260000,"open":"1","high":"1","low":"1","close":"1","volume":"1","confirm":true}]}`,
		},
		{
			name:    "hyperliquid",
			adapter: func() Adapter { return NewHyperliquid(nil) },
			symbol:  "BTC",
			refuse:  `{"channel":"error","data":"Invalid subscription"}`,
			tick:    `{"channel":"candle","data":{"t":1764763260000,"T":1764763320000,"o":"1","h":"1","l":"1","c":"1","v":"1"}}`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var connects int32
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
				if atomic.AddInt32(&connects, 1) == 1 {
					_ = conn.WriteMessage(websocket.TextMessage, []byte(test.refuse))
				} else {
					_ = conn.WriteMessage(websocket.TextMessage, []byte(test.tick))
				}
				<-release
			}))
			defer func() {
				close(release)
				server.Close()
			}()

			ticks := make(chan model.Tick, 4)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stream := NewStream(StreamConfig{
				Adapter:   test.adapter(),
				Sub:       streamSub(test.symbol, wsURL(server)),
				Handler:   func(_ context.Context, tick model.Tick) { ticks <- tick },
				ReadWait:  time.Hour,
				PingEvery: time.Hour,
				Log:       quietLogger(),
			})
			go stream.Run(ctx)

			select {
			case <-ticks:
			case <-time.After(6 * time.Second):
				t.Fatal("переподключение по отказу подписки не случилось")
			}
			if got := atomic.LoadInt32(&connects); got < 2 {
				t.Fatalf("соединений: %d", got)
			}
		})
	}
}

func TestStreamPingFailureClosesConn(t *testing.T) {
	stream := NewStream(StreamConfig{PingEvery: 5 * time.Millisecond, Log: quietLogger()})
	closed := make(chan struct{})
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		stream.ping(
			context.Background(),
			done,
			func() error { return errors.New("broken pipe") },
			func() { close(closed) },
		)
	}()

	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("отказ ping не закрыл соединение")
	}
	close(done)
	wg.Wait()
}

func TestStreamControlPingKeepsQuietHyperliquidAlive(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var connects int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		atomic.AddInt32(&connects, 1)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := make(chan struct{})
	stream := NewStream(StreamConfig{
		Adapter:   NewHyperliquid(nil),
		Sub:       streamSub("BTC", wsURL(server)),
		Handler:   func(context.Context, model.Tick) {},
		ReadWait:  60 * time.Millisecond,
		PingEvery: 18 * time.Millisecond,
		Log:       quietLogger(),
	})
	go func() {
		stream.Run(ctx)
		close(exited)
	}()

	time.Sleep(180 * time.Millisecond)
	cancel()
	<-exited
	if got := atomic.LoadInt32(&connects); got != 1 {
		t.Fatalf("тихий поток Hyperliquid переподключался %d раз, ожидалось 1 соединение", got)
	}
}

func TestStreamServerPingExtendsReadWait(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var connects int32
	stopServer := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		atomic.AddInt32(&connects, 1)
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopServer:
				return
			case <-ticker.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second)); err != nil {
					return
				}
			}
		}
	}))
	defer func() {
		close(stopServer)
		server.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := make(chan struct{})
	stream := NewStream(StreamConfig{
		Adapter:   NewHyperliquid(nil),
		Sub:       streamSub("BTC", wsURL(server)),
		Handler:   func(context.Context, model.Tick) {},
		ReadWait:  65 * time.Millisecond,
		PingEvery: time.Hour,
		Log:       quietLogger(),
	})
	go func() {
		stream.Run(ctx)
		close(exited)
	}()

	time.Sleep(170 * time.Millisecond)
	cancel()
	<-exited
	if got := atomic.LoadInt32(&connects); got != 1 {
		t.Fatalf("серверный Ping не продлил ReadWait, соединений: %d", got)
	}
}
