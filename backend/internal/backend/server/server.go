// Package server wires the HTTP route table with the auth middlewares.
package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/backtests"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicatorclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicators"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/live"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/notes"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/runtimeclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/strategies"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/templates"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
	"github.com/zakharovellia/backtestthis/backend/internal/buildinfo"
)

// Deps carries every module service the route table dispatches to.
type Deps struct {
	Auth             *auth.Service
	Scheduler        *scheduler.Service
	Market           *market.Service
	Templates        *templates.Service
	Notes            *notes.Service
	Providers        *providers.Service
	Account          *account.Service
	Live             *live.Service
	Indicators       *indicators.Handlers
	Strategies       *strategies.Handlers
	Backtests        *backtests.Handlers
	LiveControl      *live.ControlHandlers
	Runtime          *runtimeclient.Client
	IndicatorRuntime *indicatorclient.Client
}

func healthHandler(runtime *runtimeclient.Client, ind *indicatorclient.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		info := buildinfo.Snapshot()
		payload := map[string]any{
			"status":     "healthy",
			"version":    info.Version,
			"started_at": info.StartedAt,
		}
		if info.Commit != "" {
			payload["commit"] = info.Commit
		}
		if info.BuiltAt != "" {
			payload["built_at"] = info.BuiltAt
		}
		if runtime != nil {
			probeCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if raw, err := runtime.Health(probeCtx); err == nil {
				var rt map[string]any
				if json.Unmarshal(raw, &rt) == nil {
					payload["runtime"] = rt
				}
			} else {
				payload["runtime"] = map[string]any{
					"status": "unavailable",
				}
			}
		}
		if ind != nil {
			probeCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if h, err := ind.Health(probeCtx); err == nil {
				payload["indicator_runtime"] = map[string]any{
					"status":   h.GetStatus(),
					"version":  h.GetVersion(),
					"commit":   h.GetCommit(),
					"built_at": h.GetBuiltAt(),
				}
			} else {
				payload["indicator_runtime"] = map[string]any{
					"status": "unavailable",
				}
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		web.WriteJSON(w, http.StatusOK, payload)
	}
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
	routes := []web.Route{
		{Method: http.MethodGet, Pattern: "/health", Handler: healthHandler(deps.Runtime, deps.IndicatorRuntime)},
		{Method: http.MethodGet, Pattern: "/api/AuthLogin", Handler: h.Login},
		{Method: http.MethodGet, Pattern: "/api/AuthCallback", Handler: h.Callback},
		{Method: http.MethodGet, Pattern: "/api/AuthMe", Handler: auth.Authenticate(deps.Auth, h.Me)},
		{Method: http.MethodPost, Pattern: "/api/AuthLogout", Handler: h.Logout},
		{Method: http.MethodGet, Pattern: "/api/FetchUsers", Handler: auth.RequireActor(deps.Auth, auth.RequireAdmin(h.FetchUsers))},
		{Method: http.MethodPut, Pattern: "/api/UpdateUserRole", Handler: auth.RequireActor(deps.Auth, auth.RequireAdmin(h.UpdateUserRole))},
		{Method: http.MethodGet, Pattern: "/api/FetchJobTypes", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.FetchJobTypes))},
		{Method: http.MethodGet, Pattern: "/api/FetchJobs", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.FetchJobs))},
		{Method: http.MethodPost, Pattern: "/api/CreateJob", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.CreateJob))},
		{Method: http.MethodPut, Pattern: "/api/UpdateJob", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.UpdateJob))},
		{Method: http.MethodPost, Pattern: "/api/DeleteJob", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.DeleteJob))},
		{Method: http.MethodPost, Pattern: "/api/RunJobNow", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.RunJobNow))},
		{Method: http.MethodPost, Pattern: "/api/SetJobEnabled", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.SetJobEnabled))},
		{Method: http.MethodPost, Pattern: "/api/CancelJobRun", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.CancelJobRun))},
		{Method: http.MethodGet, Pattern: "/api/FetchJobRuns", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.FetchJobRuns))},
		{Method: http.MethodGet, Pattern: "/api/FetchRun", Handler: auth.RequireActor(deps.Auth, scheduler.RequireAccess(s.FetchRun))},
		{Method: http.MethodGet, Pattern: "/api/GetSymbols", Handler: auth.RequireActor(deps.Auth, m.Symbols)},
		{Method: http.MethodGet, Pattern: "/api/GetTradingHours", Handler: auth.RequireActor(deps.Auth, m.TradingHours)},
		{Method: http.MethodGet, Pattern: "/api/GetTradingHoursBatch", Handler: auth.RequireActor(deps.Auth, m.TradingHoursBatch)},
		{Method: http.MethodGet, Pattern: "/api/FetchQuotes", Handler: auth.RequireActor(deps.Auth, m.Quotes)},
		{Method: http.MethodGet, Pattern: "/api/GetLastQuote", Handler: auth.RequireActor(deps.Auth, m.LastQuote)},
		{Method: http.MethodGet, Pattern: "/api/FetchInstrumentTemplates", Handler: auth.RequireActor(deps.Auth, t.FetchTemplates)},
		{Method: http.MethodPost, Pattern: "/api/CreateInstrumentTemplate", Handler: auth.RequireActor(deps.Auth, auth.RequireSession(t.CreateTemplate))},
		{Method: http.MethodPut, Pattern: "/api/UpdateInstrumentTemplate", Handler: auth.RequireActor(deps.Auth, t.UpdateTemplate)},
		{Method: http.MethodPost, Pattern: "/api/DeleteInstrumentTemplate", Handler: auth.RequireActor(deps.Auth, t.DeleteTemplate)},
		{Method: http.MethodGet, Pattern: "/api/FetchSessionNotes", Handler: auth.RequireActor(deps.Auth, n.FetchNotes)},
		{Method: http.MethodPost, Pattern: "/api/CreateSessionNote", Handler: auth.RequireActor(deps.Auth, auth.RequireSession(n.CreateNote))},
		{Method: http.MethodPut, Pattern: "/api/UpdateSessionNote", Handler: auth.RequireActor(deps.Auth, n.UpdateNote)},
		{Method: http.MethodPost, Pattern: "/api/DeleteSessionNote", Handler: auth.RequireActor(deps.Auth, n.DeleteNote)},
		{Method: http.MethodGet, Pattern: "/api/FetchProviderSettings", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.FetchSettings))},
		{Method: http.MethodPost, Pattern: "/api/SaveProviderConnection", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.SaveConnection))},
		{Method: http.MethodPost, Pattern: "/api/DeleteProviderConnection", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.DeleteConnection))},
		{Method: http.MethodPost, Pattern: "/api/TestProviderConnection", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.TestConnection))},
		{Method: http.MethodGet, Pattern: "/api/FetchProviderAccounts", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.FetchAccounts))},
		{Method: http.MethodPost, Pattern: "/api/CreateProviderAccount", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.CreateAccount))},
		{Method: http.MethodPost, Pattern: "/api/UpdateProviderAccount", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.UpdateAccount))},
		{Method: http.MethodPost, Pattern: "/api/DeleteProviderAccount", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(p.DeleteAccount))},
		{Method: http.MethodPost, Pattern: "/api/SyncProviderInstruments", Handler: auth.RequireActor(deps.Auth, auth.RequireAdmin(p.SyncInstruments))},
		{Method: http.MethodGet, Pattern: "/api/FetchAccountSummaries", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(a.Summaries))},
		{Method: http.MethodGet, Pattern: "/api/FetchAccountSummary", Handler: auth.RequireActor(deps.Auth, providers.RequireTrader(a.Summary))},
		{Method: http.MethodGet, Pattern: "/api/LiveStream", Handler: auth.RequireActor(deps.Auth, live.RequireUser(l.Stream))},
		{Method: http.MethodGet, Pattern: "/api/FetchLiveState", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.State))},
		{Method: http.MethodGet, Pattern: "/api/FetchLiveJournal", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.Journal))},
		{Method: http.MethodPost, Pattern: "/api/PauseLiveStrategy", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.Pause))},
		{Method: http.MethodPost, Pattern: "/api/ResumeLiveStrategy", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.Resume))},
		{Method: http.MethodPost, Pattern: "/api/RestartLiveStrategy", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.Restart))},
		{Method: http.MethodPost, Pattern: "/api/SetLiveStrategyInstruments", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(l.SetInstruments))},
	}
	if deps.Indicators != nil {
		routes = append(routes,
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchIndicatorDefinitions", Handler: auth.RequireActor(deps.Auth, deps.Indicators.FetchDefinitions)},
			web.Route{Method: http.MethodPost, Pattern: "/api/FetchIndicatorSeries", Handler: auth.RequireActor(deps.Auth, deps.Indicators.FetchSeries)},
			web.Route{Method: http.MethodPost, Pattern: "/api/CreateIndicator", Handler: auth.RequireActor(deps.Auth, deps.Indicators.CreateIndicator)},
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchIndicatorVersion", Handler: auth.RequireActor(deps.Auth, deps.Indicators.FetchIndicatorVersion)},
			web.Route{Method: http.MethodPost, Pattern: "/api/DeleteIndicator", Handler: auth.RequireActor(deps.Auth, deps.Indicators.DeleteIndicator)},
		)
	}
	if deps.Strategies != nil {
		sh := deps.Strategies
		routes = append(routes,
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchStrategies", Handler: auth.RequireActor(deps.Auth, sh.FetchStrategies)},
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchStrategyVersions", Handler: auth.RequireActor(deps.Auth, sh.FetchVersions)},
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchStrategyVersion", Handler: auth.RequireActor(deps.Auth, sh.FetchVersion)},
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchStrategyIndicators", Handler: auth.RequireActor(deps.Auth, sh.FetchIndicators)},
			web.Route{Method: http.MethodPost, Pattern: "/api/CreateStrategy", Handler: auth.RequireActor(deps.Auth, sh.Create)},
			web.Route{Method: http.MethodPost, Pattern: "/api/CreateStrategyVersion", Handler: auth.RequireActor(deps.Auth, sh.CreateVersion)},
			web.Route{Method: http.MethodPost, Pattern: "/api/ActivateStrategyVersion", Handler: auth.RequireActor(deps.Auth, sh.ActivateVersion)},
			web.Route{Method: http.MethodPut, Pattern: "/api/UpdateStrategy", Handler: auth.RequireActor(deps.Auth, sh.Update)},
			web.Route{Method: http.MethodPost, Pattern: "/api/DeleteStrategy", Handler: auth.RequireActor(deps.Auth, sh.Delete)},
			web.Route{Method: http.MethodPost, Pattern: "/api/GenerateStrategy", Handler: auth.RequireActor(deps.Auth, sh.Generate)},
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchStrategyGeneration", Handler: auth.RequireActor(deps.Auth, sh.FetchGeneration)},
			web.Route{Method: http.MethodPost, Pattern: "/api/CancelStrategyGeneration", Handler: auth.RequireActor(deps.Auth, sh.CancelGeneration)},
			web.Route{Method: http.MethodPost, Pattern: "/api/DeleteStrategyGeneration", Handler: auth.RequireActor(deps.Auth, sh.DeleteGeneration)},
		)
	}
	if deps.Backtests != nil {
		bh := deps.Backtests
		routes = append(routes,
			web.Route{Method: http.MethodPost, Pattern: "/api/StartBacktest", Handler: auth.RequireActor(deps.Auth, bh.Start)},
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchBacktestRuns", Handler: auth.RequireActor(deps.Auth, bh.FetchRuns)},
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchBacktestRun", Handler: auth.RequireActor(deps.Auth, bh.FetchRun)},
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchBacktestResult", Handler: auth.RequireActor(deps.Auth, bh.FetchResult)},
			web.Route{Method: http.MethodGet, Pattern: "/api/FetchBacktestEvents", Handler: auth.RequireActor(deps.Auth, bh.FetchEvents)},
			web.Route{Method: http.MethodPost, Pattern: "/api/CancelBacktest", Handler: auth.RequireActor(deps.Auth, bh.Cancel)},
			web.Route{Method: http.MethodPost, Pattern: "/api/DeleteBacktestRun", Handler: auth.RequireActor(deps.Auth, bh.Delete)},
		)
	}
	if deps.LiveControl != nil {
		ch := deps.LiveControl
		routes = append(routes,
			web.Route{Method: http.MethodPost, Pattern: "/api/StartLiveStrategy", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(ch.StartLive))},
			web.Route{Method: http.MethodPost, Pattern: "/api/StopLiveStrategy", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(ch.StopLive))},
			web.Route{Method: http.MethodPost, Pattern: "/api/UpdateLiveStrategyMode", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(ch.UpdateMode))},
			web.Route{Method: http.MethodPost, Pattern: "/api/TelegramLink", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(ch.TelegramLink))},
			web.Route{Method: http.MethodPost, Pattern: "/api/ConfirmLiveSignal", Handler: auth.RequireActor(deps.Auth, live.RequireTrader(ch.ConfirmSignal))},
			web.Route{Method: http.MethodPost, Pattern: "/api/TelegramWebhook", Handler: ch.TelegramWebhook},
		)
	}
	return web.NewRouter(routes...)
}
