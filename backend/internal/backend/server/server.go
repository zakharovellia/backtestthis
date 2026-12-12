// Package server wires the HTTP route table with the auth middlewares.
package server

import (
	"net/http"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Deps carries every module service the route table dispatches to.
type Deps struct {
	Auth      *auth.Service
	Scheduler *scheduler.Service
}

// New builds the backend HTTP handler from the module services.
func New(deps Deps) http.Handler {
	h := &auth.Handlers{Svc: deps.Auth}
	s := &scheduler.Handlers{Svc: deps.Scheduler}
	return web.NewRouter(
		web.Route{Method: http.MethodGet, Pattern: "/health", Handler: h.Health},
		web.Route{Method: http.MethodGet, Pattern: "/api/AuthLogin", Handler: h.Login},
		web.Route{Method: http.MethodGet, Pattern: "/api/AuthCallback", Handler: h.Callback},
		web.Route{Method: http.MethodGet, Pattern: "/api/AuthMe", Handler: auth.Authenticate(deps.Auth, h.Me)},
		web.Route{Method: http.MethodPost, Pattern: "/api/AuthLogout", Handler: h.Logout},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchUsers", Handler: auth.RequireActor(deps.Auth, auth.RequireAdmin(h.FetchUsers))},
		web.Route{Method: http.MethodPut, Pattern: "/api/UpdateUserRole", Handler: auth.RequireActor(deps.Auth, auth.RequireAdmin(h.UpdateUserRole))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchJobTypes", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.FetchJobTypes))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchJobs", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.FetchJobs))},
		web.Route{Method: http.MethodPost, Pattern: "/api/CreateJob", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.CreateJob))},
		web.Route{Method: http.MethodPut, Pattern: "/api/UpdateJob", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.UpdateJob))},
		web.Route{Method: http.MethodPost, Pattern: "/api/DeleteJob", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.DeleteJob))},
		web.Route{Method: http.MethodPost, Pattern: "/api/RunJobNow", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.RunJobNow))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchJobRuns", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.FetchJobRuns))},
	)
}
