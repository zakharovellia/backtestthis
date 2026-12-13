package account

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Handlers serve the account endpoints.
type Handlers struct {
	Svc *Service
}

// accountsView wraps the list answer.
type accountsView struct {
	Accounts []Summary `json:"accounts"`
}

// Summaries answers the summaries of every visible account.
func (h *Handlers) Summaries(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	summaries, err := h.Svc.Summaries(r.Context(), actor)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, accountsView{Accounts: summaries})
}

// Summary answers one account's summary.
func (h *Handlers) Summary(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.User == nil {
		forbidden(w)
		return
	}
	raw := r.URL.Query().Get("account_id")
	if raw == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Не указан счёт")
		return
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, "Некорректный идентификатор счёта: "+raw)
		return
	}
	summary, err := h.Svc.Summary(r.Context(), actor, id)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, summary)
}

// fail maps one service error onto the API status table. The provider
// texts arriving here are already sanitized and cut to the detail
// limit by the providers layer.
func (h *Handlers) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, providers.ErrNotFound):
		web.Error(w, http.StatusNotFound, "Объект не найден")
	case errors.Is(err, providers.ErrForbidden):
		web.Error(w, http.StatusForbidden, "Доступ запрещён")
	case errors.Is(err, providers.ErrStateUnsupported):
		web.Error(w, http.StatusUnprocessableEntity, "Провайдер не поддерживает чтение состояния счёта")
	case errors.Is(err, providers.ErrRefused):
		web.Error(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, providers.ErrUnreachable), errors.Is(err, providers.ErrNotConfigured):
		web.Error(w, http.StatusServiceUnavailable, err.Error())
	default:
		slog.Error("account request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

func forbidden(w http.ResponseWriter) {
	web.Error(w, http.StatusForbidden, "Доступ запрещён")
}
