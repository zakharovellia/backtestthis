// Package httpsrv wraps http.Server with the shutdown call in one place.
package httpsrv

import (
	"context"
	"net/http"
	"time"
)

// Server serves one address and shuts down gracefully.
type Server struct {
	srv *http.Server
}

// New prepares a server for addr serving handler.
func New(addr string, handler http.Handler) *Server {
	return &Server{
		srv: &http.Server{
			Addr:              addr,
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
		},
	}
}

// ListenAndServe blocks serving requests.
func (s *Server) ListenAndServe() error {
	return s.srv.ListenAndServe()
}

// Shutdown drains connections until ctx expires.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}
