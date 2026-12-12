package templates

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Handlers serve the instrument template endpoints.
type Handlers struct {
	Svc *Service
}

// instrumentView is the JSON shape of one template instrument.
type instrumentView struct {
	Symbol   string `json:"symbol"`
	Exchange string `json:"exchange"`
}

// TemplateView is the JSON shape of an instrument template.
type TemplateView struct {
	ID          uuid.UUID        `json:"id"`
	Name        string           `json:"name"`
	Instruments []instrumentView `json:"instruments"`
	IsSystem    bool             `json:"is_system"`
	CreatedAt   web.Timestamp    `json:"created_at"`
	UpdatedAt   web.Timestamp    `json:"updated_at"`
}

type templatesView struct {
	Templates []TemplateView `json:"templates"`
}

type idRequest struct {
	ID uuid.UUID `json:"id"`
}

// FetchTemplates lists the templates the caller sees.
func (h *Handlers) FetchTemplates(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		unauthorized(w)
		return
	}
	templates, err := h.Svc.List(r.Context(), actor)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, templatesView{Templates: viewsOf(templates)})
}

// CreateTemplate creates a template.
func (h *Handlers) CreateTemplate(w http.ResponseWriter, r *http.Request) {
	var in CreateInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		unauthorized(w)
		return
	}
	t, err := h.Svc.Create(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, viewOf(t))
}

// UpdateTemplate partially updates a template.
func (h *Handlers) UpdateTemplate(w http.ResponseWriter, r *http.Request) {
	var in UpdateInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		unauthorized(w)
		return
	}
	t, err := h.Svc.Update(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, viewOf(t))
}

// DeleteTemplate removes a template, always answering 204 for ids the
// caller may not see or that never existed.
func (h *Handlers) DeleteTemplate(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if !web.ReadJSON(w, r, &req) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		unauthorized(w)
		return
	}
	if err := h.Svc.Delete(r.Context(), actor, req.ID); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// fail maps service outcomes onto the API error contract.
func (h *Handlers) fail(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
	case errors.Is(err, ErrForbidden):
		forbidden(w)
	case errors.Is(err, ErrSystem):
		web.Error(w, http.StatusConflict, "Системный шаблон доступен только для чтения")
	case errors.Is(err, ErrDuplicateName):
		web.Error(w, http.StatusConflict, "Шаблон с таким именем уже существует")
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Шаблон не найден")
	default:
		slog.Error("templates request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

func viewsOf(templates []Template) []TemplateView {
	views := make([]TemplateView, 0, len(templates))
	for _, t := range templates {
		views = append(views, viewOf(t))
	}
	return views
}

func viewOf(t Template) TemplateView {
	instruments := make([]instrumentView, 0, len(t.Instruments))
	for _, i := range t.Instruments {
		instruments = append(instruments, instrumentView{Symbol: i.Symbol, Exchange: i.Exchange})
	}
	return TemplateView{
		ID:          t.ID,
		Name:        t.Name,
		Instruments: instruments,
		IsSystem:    t.IsSystem,
		CreatedAt:   web.Timestamp(t.CreatedAt),
		UpdatedAt:   web.Timestamp(t.UpdatedAt),
	}
}

func forbidden(w http.ResponseWriter) {
	web.Error(w, http.StatusForbidden, "Доступ запрещён")
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
}
