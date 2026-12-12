// Package server wires the HTTP route table with the auth middlewares.
package server

import (
	"net/http"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// New builds the backend HTTP handler from the auth service.
func New(svc *auth.Service) http.Handler {
	h := &auth.Handlers{Svc: svc}
	return web.NewRouter(
		web.Route{Method: http.MethodGet, Pattern: "/health", Handler: h.Health},
		web.Route{Method: http.MethodGet, Pattern: "/api/AuthLogin", Handler: h.Login},
		web.Route{Method: http.MethodGet, Pattern: "/api/AuthCallback", Handler: h.Callback},
		web.Route{Method: http.MethodGet, Pattern: "/api/AuthMe", Handler: auth.Authenticate(svc, h.Me)},
		web.Route{Method: http.MethodPost, Pattern: "/api/AuthLogout", Handler: h.Logout},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchUsers", Handler: auth.RequireActor(svc, auth.RequireAdmin(h.FetchUsers))},
		web.Route{Method: http.MethodPut, Pattern: "/api/UpdateUserRole", Handler: auth.RequireActor(svc, auth.RequireAdmin(h.UpdateUserRole))},
	)
}
