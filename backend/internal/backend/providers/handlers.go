package providers

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// bodyLimit is the providers module body limit, lower than the default.
const bodyLimit = 1 << 20

// Handlers serve the provider endpoints.
type Handlers struct {
	Svc *Service
}

// RequireTrader passes only admin and trader sessions: providers are
// cookie-session only, and researchers have no provider access.
func RequireTrader(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := auth.ActorFromContext(r.Context())
		if !ok || actor.Kind != auth.KindSession || actor.User == nil {
			forbidden(w)
			return
		}
		if actor.User.Role != "admin" && actor.User.Role != "trader" {
			forbidden(w)
			return
		}
		next(w, r)
	}
}

// FetchSettings answers the provider catalog and visible connections.
func (h *Handlers) FetchSettings(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	view, err := h.Svc.Settings(r.Context(), actor)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, view)
}

// SaveConnection creates or updates one connection.
func (h *Handlers) SaveConnection(w http.ResponseWriter, r *http.Request) {
	var in SaveInput
	if !web.ReadJSONLimit(w, r, &in, bodyLimit) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	connection, err := h.Svc.SaveConnection(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, ConnectionViewOf(connection, SecretViewStatesOf(connection)))
}

// DeleteConnection removes one connection.
func (h *Handlers) DeleteConnection(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if !web.ReadJSONLimit(w, r, &in, bodyLimit) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	if err := h.Svc.DeleteConnection(r.Context(), actor, in.ID); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// TestConnection probes exactly one target.
func (h *Handlers) TestConnection(w http.ResponseWriter, r *http.Request) {
	var in TestInput
	if !web.ReadJSONLimit(w, r, &in, bodyLimit) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	result, err := h.Svc.TestConnection(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, TestResultViewOf(result))
}

// FetchAccounts lists the visible trading accounts.
func (h *Handlers) FetchAccounts(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	accounts, err := h.Svc.Accounts(r.Context(), actor)
	if err != nil {
		h.fail(w, err)
		return
	}
	views := []AccountView{}
	for _, account := range accounts {
		views = append(views, AccountViewOf(account))
	}
	web.WriteJSON(w, http.StatusOK, accountsView{Accounts: views})
}

type accountsView struct {
	Accounts []AccountView `json:"accounts"`
}

// CreateAccount binds one account to a connection.
func (h *Handlers) CreateAccount(w http.ResponseWriter, r *http.Request) {
	var in CreateAccountInput
	if !web.ReadJSONLimit(w, r, &in, bodyLimit) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	account, err := h.Svc.CreateAccount(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, AccountViewOf(account))
}

// UpdateAccount applies the tri-state risk-limit update.
func (h *Handlers) UpdateAccount(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID uuid.UUID `json:"id"`
	}
	raw, ok := web.ReadJSONFields(w, r, &body, bodyLimit)
	if !ok {
		return
	}
	in := UpdateAccountInput{ID: body.ID}
	if field, present := raw["risk_pct"]; present {
		in.RiskPct = &field
	}
	if field, present := raw["max_daily_loss_pct"]; present {
		in.MaxDailyLossPct = &field
	}
	if field, present := raw["max_positions"]; present {
		in.MaxPositions = &field
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	account, err := h.Svc.UpdateAccount(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, AccountViewOf(account))
}

// DeleteAccount removes one account.
func (h *Handlers) DeleteAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID uuid.UUID `json:"id"`
	}
	if !web.ReadJSONLimit(w, r, &in, bodyLimit) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	if err := h.Svc.DeleteAccount(r.Context(), actor, in.ID); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// SyncInstruments syncs one provider's instrument catalog (admin only).
func (h *Handlers) SyncInstruments(w http.ResponseWriter, r *http.Request) {
	var in SyncInput
	if !web.ReadJSONLimit(w, r, &in, bodyLimit) {
		return
	}
	counters, err := h.Svc.SyncInstruments(r.Context(), in.Provider)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, counters)
}

// fail maps one service error onto the API status table.
func (h *Handlers) fail(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Объект не найден")
	case errors.Is(err, ErrForbidden):
		web.Error(w, http.StatusForbidden, "Доступ запрещён")
	case errors.Is(err, ErrConflict):
		web.Error(w, http.StatusConflict, "Конфликт состояния")
	case errors.As(err, &validation):
		web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
	case errors.Is(err, ErrRefused):
		web.Error(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, ErrUnreachable), errors.Is(err, ErrNotConfigured):
		web.Error(w, http.StatusServiceUnavailable, err.Error())
	default:
		slog.Error("providers request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

func forbidden(w http.ResponseWriter) {
	web.Error(w, http.StatusForbidden, "Доступ запрещён")
}
