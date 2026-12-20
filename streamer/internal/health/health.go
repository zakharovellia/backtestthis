// Package health отдаёт пробу живости сервиса: GET /health на порту 8090
// отвечает 200 ok, а при включённом контроле главного цикла и протухшем пульсе
// — 503 stale.
package health

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// Server — HTTP-проба живости.
type Server struct {
	server   *http.Server
	listener net.Listener
	now      func() time.Time
	maxStale atomic.Int64
	lastBeat atomic.Int64
}

// New слушает адрес и собирает обработчик пробы.
func New(addr string) (*Server, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("health: %w", err)
	}
	probe := &Server{listener: listener, now: time.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", probe.handle)
	probe.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return probe, nil
}

// WatchLoop включает проверку свежести главного цикла с порогом maxStale и
// ставит начальную отметку пульса.
func (s *Server) WatchLoop(maxStale time.Duration) {
	if maxStale <= 0 {
		return
	}
	s.Beat()
	s.maxStale.Store(int64(maxStale))
}

// Beat обновляет отметку живости главного цикла.
func (s *Server) Beat() {
	s.lastBeat.Store(s.now().UnixNano())
}

func (s *Server) handle(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if maxStale := time.Duration(s.maxStale.Load()); maxStale > 0 {
		last := time.Unix(0, s.lastBeat.Load())
		if s.now().Sub(last) > maxStale {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("stale"))
			return
		}
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// Run обслуживает пробу до отмены контекста.
func (s *Server) Run(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() {
		if err := s.server.Serve(s.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.server.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}
