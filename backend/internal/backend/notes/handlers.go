package notes

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Handlers serve the session note endpoints.
type Handlers struct {
	Svc *Service
}

// NoteView is the JSON shape of a session note.
type NoteView struct {
	ID        uuid.UUID     `json:"id"`
	NoteDate  string        `json:"note_date"`
	Symbol    *string       `json:"symbol"`
	Author    string        `json:"author"`
	NoteText  string        `json:"note_text"`
	Tags      []string      `json:"tags"`
	Rating    *int          `json:"rating"`
	DayType   *string       `json:"day_type"`
	CreatedAt web.Timestamp `json:"created_at"`
	UpdatedAt web.Timestamp `json:"updated_at"`
}

type notesView struct {
	Notes []NoteView `json:"notes"`
}

type idRequest struct {
	ID uuid.UUID `json:"id"`
}

// FetchNotes lists the notes matching the query filters.
func (h *Handlers) FetchNotes(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filter := Filter{}
	var err error
	if filter.DateFrom, filter.DateTo, err = dateRange(query); err != nil {
		h.fail(w, err)
		return
	}
	if raw := query.Get("symbol"); raw != "" {
		filter.Symbol = &raw
	}
	if raw := query.Get("author"); raw != "" {
		filter.Author = &raw
	}
	if raw := query.Get("tag"); raw != "" {
		filter.Tag = &raw
	}
	notes, err := h.Svc.List(r.Context(), filter)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, notesView{Notes: viewsOf(notes)})
}

// CreateNote creates a note authored by the session user.
func (h *Handlers) CreateNote(w http.ResponseWriter, r *http.Request) {
	var in CreateInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		unauthorized(w)
		return
	}
	n, err := h.Svc.Create(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, viewOf(n))
}

// UpdateNote partially updates a note.
func (h *Handlers) UpdateNote(w http.ResponseWriter, r *http.Request) {
	var in UpdateInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		unauthorized(w)
		return
	}
	n, err := h.Svc.Update(r.Context(), actor, in)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, viewOf(n))
}

// DeleteNote removes a note, always answering 204 for ids the caller may
// not touch or that never existed.
func (h *Handlers) DeleteNote(w http.ResponseWriter, r *http.Request) {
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

// dateRange reads the optional date_from and date_to query values.
func dateRange(query url.Values) (*string, *string, error) {
	dateFrom, dateTo := query.Get("date_from"), query.Get("date_to")
	if dateFrom != "" && !validDate(dateFrom) {
		return nil, nil, badDate(dateFrom)
	}
	if dateTo != "" && !validDate(dateTo) {
		return nil, nil, badDate(dateTo)
	}
	var from, to *string
	if dateFrom != "" {
		from = &dateFrom
	}
	if dateTo != "" {
		to = &dateTo
	}
	return from, to, nil
}

func validDate(raw string) bool {
	_, err := time.ParseInLocation(dateLayout, raw, time.UTC)
	return err == nil
}

func badDate(raw string) error {
	return &ValidationError{"Некорректный формат даты: " + raw}
}

// fail maps service outcomes onto the API error contract.
func (h *Handlers) fail(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
	case errors.Is(err, ErrForbidden):
		forbidden(w)
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Заметка не найдена")
	default:
		slog.Error("notes request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

func viewsOf(notes []Note) []NoteView {
	views := make([]NoteView, 0, len(notes))
	for _, n := range notes {
		views = append(views, viewOf(n))
	}
	return views
}

func viewOf(n Note) NoteView {
	return NoteView{
		ID: n.ID, NoteDate: n.NoteDate, Symbol: n.Symbol, Author: n.Author,
		NoteText: n.NoteText, Tags: n.Tags, Rating: n.Rating, DayType: n.DayType,
		CreatedAt: web.Timestamp(n.CreatedAt), UpdatedAt: web.Timestamp(n.UpdatedAt),
	}
}

func forbidden(w http.ResponseWriter) {
	web.Error(w, http.StatusForbidden, "Доступ запрещён")
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
}
