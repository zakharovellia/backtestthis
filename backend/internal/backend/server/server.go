// Package server wires the HTTP route table with the auth middlewares.
package server

import (
	"net/http"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/live"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/notes"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/templates"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Deps carries every module service the route table dispatches to.
type Deps struct {
	Auth      *auth.Service
	Scheduler *scheduler.Service
	Market    *market.Service
	Templates *templates.Service
	Notes     *notes.Service
	Providers *providers.Service
	Account   *account.Service
	Live      *live.Service
}

// New builds the backend HTTP handler from the module services.
func New(deps Deps) http.Handler {
	h := &auth.Handlers{Svc: deps.Auth}
	s := &scheduler.Handlers{Svc: deps.Scheduler}
	m := &market.Handlers{Svc: deps.Market}
	t := &templates.Handlers{Svc: deps.Templates}
	n := &notes.Handlers{Svc: deps.Notes}
	p := &providers.Handlers{Svc: deps.Providers}
	a := &account.Handlers{Svc: deps.Account}
	l := &live.Handlers{Svc: deps.Live}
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
		web.Route{Method: http.MethodPost, Pattern: "/api/SetJobEnabled", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.SetJobEnabled))},
		web.Route{Method: http.MethodPost, Pattern: "/api/CancelJobRun", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.CancelJobRun))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchJobRuns", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.FetchJobRuns))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchRun", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.FetchRun))},
		web.Route{Method: http.MethodGet, Pattern: "/api/GetSymbols", Handler: auth.RequireActor(deps.Auth, m.Symbols)},
		web.Route{Method: http.MethodGet, Pattern: "/api/GetTradingHours", Handler: auth.RequireActor(deps.Auth, m.TradingHours)},
		web.Route{Method: http.MethodGet, Pattern: "/api/GetTradingHoursBatch", Handler: auth.RequireActor(deps.Auth, m.TradingHoursBatch)},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchQuotes", Handler: auth.RequireActor(deps.Auth, m.Quotes)},
		web.Route{Method: http.MethodGet, Pattern: "/api/GetLastQuote", Handler: auth.RequireActor(deps.Auth, m.LastQuote)},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchInstrumentTemplates", Handler: auth.RequireActor(deps.Auth, t.FetchTemplates)},
		web.Route{Method: http.MethodPost, Pattern: "/api/CreateInstrumentTemplate", Handler: auth.RequireActor(deps.Auth, auth.RequireSession(t.CreateTemplate))},
		web.Route{Method: http.MethodPut, Pattern: "/api/UpdateInstrumentTemplate", Handler: auth.RequireActor(deps.Auth, t.UpdateTemplate)},
		web.Route{Method: http.MethodPost, Pattern: "/api/DeleteInstrumentTemplate", Handler: auth.RequireActor(deps.Auth, t.DeleteTemplate)},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchSessionNotes", Handler: auth.RequireActor(deps.Auth, n.FetchNotes)},
		web.Route{Method: http.MethodPost, Pattern: "/api/CreateSessionNote", Handler: auth.RequireActor(deps.Auth, auth.RequireSession(n.CreateNote))},
		web.Route{Method: http.MethodPut, Pattern: "/api/UpdateSessionNote", Handler: auth.RequireActor(deps.Auth, n.UpdateNote)},
		web.Route{Method: http.MethodPost, Pattern: "/api/DeleteSessionNote", Handler: auth.RequireActor(deps.Auth, n.DeleteNote)},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchProviderSettings", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.FetchSettings))},
		web.Route{Method: http.MethodPost, Pattern: "/api/SaveProviderConnection", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.SaveConnection))},
		web.Route{Method: http.MethodPost, Pattern: "/api/DeleteProviderConnection", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.DeleteConnection))},
		web.Route{Method: http.MethodPost, Pattern: "/api/TestProviderConnection", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.TestConnection))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchProviderAccounts", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.FetchAccounts))},
		web.Route{Method: http.MethodPost, Pattern: "/api/CreateProviderAccount", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.CreateAccount))},
		web.Route{Method: http.MethodPost, Pattern: "/api/UpdateProviderAccount", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.UpdateAccount))},
		web.Route{Method: http.MethodPost, Pattern: "/api/DeleteProviderAccount", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.DeleteAccount))},
		web.Route{Method: http.MethodPost, Pattern: "/api/SyncProviderInstruments", Handler: auth.RequireActor(deps.Auth, auth.RequireAdmin(p.SyncInstruments))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchAccountSummaries", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(a.Summaries))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchAccountSummary", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(a.Summary))},
		web.Route{Method: http.MethodGet, Pattern: "/api/LiveStream", Handler: auth.RequireActor(deps.Auth, live.RequireUser(l.Stream))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchLiveState", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.State))},
		web.Route{Method: http.MethodGet, Pattern: "/api/FetchLiveJournal", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.Journal))},
		web.Route{Method: http.MethodPost, Pattern: "/api/PauseLiveStrategy", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.Pause))},
		web.Route{Method: http.MethodPost, Pattern: "/api/ResumeLiveStrategy", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.Resume))},
		web.Route{Method: http.MethodPost, Pattern: "/api/RestartLiveStrategy", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.Restart))},
		web.Route{Method: http.MethodPost, Pattern: "/api/SetLiveStrategyInstruments", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.SetInstruments))},
	)
}
