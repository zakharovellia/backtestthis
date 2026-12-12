package provider

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/gorilla/websocket"

	"github.com/zakharovellia/trading_helper/streamer/internal/providers"
)

// Stream — поток одного инструмента: подписка, чтение кадров, keep-alive и
// переподключение с нарастающей паузой.
type Stream struct {
	adapter Adapter
	sub     providers.Subscription
	handler Handler
	dialer  Dialer
	log     *slog.Logger
}

// NewStream собирает поток инструмента.
func NewStream(adapter Adapter, sub providers.Subscription, handler Handler, dialer Dialer, log *slog.Logger) *Stream {
	return &Stream{adapter: adapter, sub: sub, handler: handler, dialer: dialer, log: log}
}

// Run держит поток до отмены контекста.
func (s *Stream) Run(ctx context.Context) {
	backoff := time.Second
	for {
		started := time.Now()
		err := s.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		s.log.Warn("поток котировок прерван", "error", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (s *Stream) runOnce(ctx context.Context) error {
	headers, err := s.adapter.Connect(ctx, s.sub)
	if err != nil {
		return err
	}
	conn, _, err := s.dialer.DialContext(ctx, s.sub.Route.Endpoint, headers)
	if err != nil {
		return fmt.Errorf("соединение: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if frame := s.adapter.SubscribeFrame(s.sub); len(frame) > 0 {
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := conn.WriteMessage(websocket.TextMessage, frame); err != nil {
			return fmt.Errorf("подписка: %w", err)
		}
	}

	done := make(chan struct{})
	defer close(done)
	go s.keepAlive(ctx, conn, done)

	for {
		_, frame, err := conn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("чтение: %w", err)
		}
		for _, tick := range s.adapter.Read(frame) {
			s.handler(tick)
		}
	}
}

// keepAlive шлёт прикладной ping, пока соединение живо.
func (s *Stream) keepAlive(ctx context.Context, conn *websocket.Conn, done <-chan struct{}) {
	ping := s.adapter.PingFrame()
	if len(ping) == 0 {
		return
	}
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteMessage(websocket.TextMessage, ping); err != nil {
				return
			}
		}
	}
}
