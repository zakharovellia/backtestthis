package provider

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/zakharovellia/backtestthis/streamer/internal/providers"
)

const (
	defaultReadWait  = 60 * time.Second
	defaultPingEvery = 15 * time.Second
	writeWait        = 10 * time.Second
	maxBackoff       = 30 * time.Second
)

// StreamConfig — параметры потока инструмента. Нулевые ReadWait, PingEvery,
// Dialer и Log заменяются штатными значениями.
type StreamConfig struct {
	Adapter   Adapter
	Sub       providers.Subscription
	Handler   Handler
	OnOpen    func()
	Dialer    Dialer
	ReadWait  time.Duration
	PingEvery time.Duration
	Log       *slog.Logger
}

// Stream — поток одного инструмента: подписка, чтение кадров, keep-alive и
// переподключение с нарастающей паузой.
type Stream struct {
	cfg StreamConfig
}

// NewStream собирает поток инструмента.
func NewStream(cfg StreamConfig) *Stream {
	if cfg.ReadWait <= 0 {
		cfg.ReadWait = defaultReadWait
	}
	if cfg.PingEvery <= 0 {
		cfg.PingEvery = defaultPingEvery
	}
	if cfg.Dialer == nil {
		cfg.Dialer = DefaultDialer()
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Stream{cfg: cfg}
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
		if time.Since(started) >= time.Minute {
			backoff = time.Second
		}
		s.cfg.Log.Warn("поток котировок прерван", "error", err, "backoff", backoff)
		timer := time.NewTimer(jittered(backoff))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = nextBackoff(backoff)
	}
}

// nextBackoff удваивает паузу до предела.
func nextBackoff(backoff time.Duration) time.Duration {
	return min(backoff*2, maxBackoff)
}

// jittered разводит паузы в [0.5*backoff, 1.5*backoff), не выходя за предел.
func jittered(backoff time.Duration) time.Duration {
	pause := time.Duration(float64(backoff) * (0.5 + rand.Float64()))
	if pause > maxBackoff {
		return maxBackoff
	}
	return pause
}

func (s *Stream) runOnce(ctx context.Context) error {
	session, err := s.cfg.Adapter.Open(ctx, s.cfg.Sub)
	if err != nil {
		return err
	}
	conn, _, err := s.cfg.Dialer.DialContext(ctx, s.cfg.Sub.Route.Endpoint, session.Headers)
	if err != nil {
		return fmt.Errorf("соединение: %w", err)
	}

	var (
		wmu       sync.Mutex
		closeOnce sync.Once
	)
	// Все записи в сокет и Close проходят через wmu, поэтому ping никогда не
	// гонится за закрытием или за кадром подписки.
	closeConn := func() {
		wmu.Lock()
		defer wmu.Unlock()
		closeOnce.Do(func() { _ = conn.Close() })
	}
	write := func(frame []byte) error {
		if len(frame) == 0 {
			return nil
		}
		wmu.Lock()
		defer wmu.Unlock()
		if err := conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
			return err
		}
		return conn.WriteMessage(websocket.TextMessage, frame)
	}

	// Отмена контекста рвёт сокет сразу, иначе ReadMessage висел бы до readWait.
	stopWatch := context.AfterFunc(ctx, closeConn)
	defer stopWatch()
	defer closeConn()

	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(s.cfg.ReadWait))
	})
	if err := conn.SetReadDeadline(time.Now().Add(s.cfg.ReadWait)); err != nil {
		return fmt.Errorf("чтение: %w", err)
	}
	if err := write(session.Subscribe); err != nil {
		return fmt.Errorf("подписка: %w", err)
	}
	if s.cfg.OnOpen != nil {
		s.cfg.OnOpen()
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	if ping := s.cfg.Adapter.Ping(); len(ping) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.ping(ctx, done, ping, write, closeConn)
		}()
	}

	var readErr error
	for {
		_, frame, err := conn.ReadMessage()
		if err != nil {
			readErr = err
			break
		}
		if err := conn.SetReadDeadline(time.Now().Add(s.cfg.ReadWait)); err != nil {
			readErr = err
			break
		}
		ticks, err := session.Codec.Read(frame, time.Now())
		if err != nil {
			readErr = err
			break
		}
		for _, tick := range ticks {
			if ctx.Err() != nil {
				break
			}
			s.cfg.Handler(ctx, tick)
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(done)
	wg.Wait()
	closeConn()

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if readErr != nil {
		return fmt.Errorf("чтение: %w", readErr)
	}
	return nil
}

// ping шлёт прикладной keep-alive до конца соединения. Отказ записи рвёт
// сокет сразу: полуоткрытое соединение иначе ждало бы readWait.
func (s *Stream) ping(ctx context.Context, done <-chan struct{}, frame []byte, write func([]byte) error, closeConn func()) {
	ticker := time.NewTicker(s.cfg.PingEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			if err := write(frame); err != nil {
				s.cfg.Log.Debug("ping не отправлен", "error", err)
				closeConn()
				return
			}
		}
	}
}
