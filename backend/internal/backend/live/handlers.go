package live

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Handlers serve the live endpoints.
type Handlers struct {
	Svc *Service
}

// ErrQuotaExhausted says the user already streams the configured quota.
var ErrQuotaExhausted = errors.New("stream quota exhausted")

// StreamHandle is a prepared stream: the validated symbols and the
// claimed quota slot.
type StreamHandle struct {
	symbols []string
	session streamSession
}

// OpenStream runs every check the contract demands before the SSE mode:
// the symbol list against the active catalog, the Redis liveness, and
// the per-user stream quota. It also lays the first watch marks.
func (s *Service) OpenStream(ctx context.Context, actor auth.Actor, token, rawQuery string) (*StreamHandle, error) {
	querySymbols, err := parseQuerySymbols(rawQuery)
	if err != nil {
		return nil, err
	}
	symbols, err := s.resolveSymbols(ctx, actor, querySymbols)
	if err != nil {
		return nil, err
	}
	if err := s.redis.Ping(ctx); err != nil {
		return nil, fmt.Errorf("%w: redis: %v", ErrUnavailable, err)
	}
	now := s.now()
	slot := uuid.NewString()
	allowed, err := s.redis.ClaimQuotaSlot(ctx, actor.User.ID.String(), now, s.cfg.EntryTTL, slot, s.cfg.Quota)
	if err != nil {
		return nil, fmt.Errorf("%w: quota: %v", ErrUnavailable, err)
	}
	if !allowed {
		return nil, ErrQuotaExhausted
	}
	marks := make(map[string]int64, len(symbols))
	for _, symbol := range symbols {
		marks[symbol] = now.Unix()
	}
	if err := s.redis.Watch(ctx, marks); err != nil {
		logRedisFailure("streamer:watch subscribe", err)
	}
	return &StreamHandle{
		symbols: symbols,
		session: streamSession{
			user:   actor.User.ID.String(),
			slot:   slot,
			cookie: token,
		},
	}, nil
}

// Stream answers the SSE quote stream. The response headers are written
// only after every pre-stream check passed.
func (h *Handlers) Stream(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.Kind != auth.KindSession || actor.User == nil {
		forbidden(w)
		return
	}
	token, err := r.Cookie(auth.SessionCookieName)
	if err != nil || token.Value == "" {
		unauthorized(w)
		return
	}
	handle, err := h.Svc.OpenStream(r.Context(), actor, token.Value, r.URL.Query().Get("symbols"))
	if err != nil {
		h.streamFail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	h.Svc.runStream(r.Context(), w, handle.symbols, handle.session)
}

// streamFail maps one pre-stream failure onto the API status table.
func (h *Handlers) streamFail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrQuotaExhausted):
		w.Header().Set("Retry-After", "5")
		web.Error(w, http.StatusTooManyRequests, "Достигнут лимит одновременных потоков")
	case errors.Is(err, ErrUnavailable):
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	default:
		var validation *ValidationError
		if errors.As(err, &validation) {
			web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
			return
		}
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

// State answers the live showcase.
func (h *Handlers) State(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.Kind != auth.KindSession || actor.User == nil {
		forbidden(w)
		return
	}
	view, err := h.Svc.State(r.Context(), actor)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, view)
}

// parseJournalQuery validates the kind, date, and paging filters.
func parseJournalQuery(query map[string][]string) (JournalFilter, error) {
	get := func(name string) string {
		if values, ok := query[name]; ok && len(values) > 0 {
			return values[0]
		}
		return ""
	}
	filter := JournalFilter{Limit: defaultJournal, Offset: 0}
	if kind := get("kind"); kind != "" {
		if kind != "event" && kind != "order" && kind != "closed" {
			return JournalFilter{}, &ValidationError{"kind должен быть event, order или closed"}
		}
		filter.Kind = &kind
	}
	for name, target := range map[string]**time.Time{
		"date_from": &filter.From,
		"date_to":   &filter.To,
	} {
		raw := get(name)
		if raw == "" {
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", raw, time.UTC)
		if err != nil {
			return JournalFilter{}, &ValidationError{name + " должен быть датой YYYY-MM-DD"}
		}
		if name == "date_to" {
			day = day.AddDate(0, 0, 1)
		}
		*target = &day
	}
	if raw := get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > maxJournalLimit {
			return JournalFilter{}, &ValidationError{"limit должен быть от 1 до 500"}
		}
		filter.Limit = limit
	}
	if raw := get("offset"); raw != "" {
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 {
			return JournalFilter{}, &ValidationError{"offset не может быть отрицательным"}
		}
		filter.Offset = offset
	}
	return filter, nil
}

// Journal answers one page of the execution journal.
func (h *Handlers) Journal(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.Kind != auth.KindSession || actor.User == nil {
		forbidden(w)
		return
	}
	filter, err := parseJournalQuery(r.URL.Query())
	if err != nil {
		fail(w, err)
		return
	}
	view, err := h.Svc.Journal(r.Context(), actor, filter)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, view)
}

// strategyAction runs one control mutation and answers the updated
// strategy card.
func (h *Handlers) strategyAction(w http.ResponseWriter, r *http.Request, action func(context.Context, auth.Actor, uuid.UUID) (Strategy, error)) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.Kind != auth.KindSession || actor.User == nil {
		forbidden(w)
		return
	}
	var input strategyIDInput
	if !web.ReadJSON(w, r, &input) {
		return
	}
	strategy, err := action(r.Context(), actor, input.StrategyID)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, h.Svc.card(r.Context(), strategy))
}

// strategyIDInput is the body of the control endpoints.
type strategyIDInput struct {
	StrategyID uuid.UUID `json:"strategy_id"`
}

// Pause answers POST /api/PauseLiveStrategy.
func (h *Handlers) Pause(w http.ResponseWriter, r *http.Request) {
	h.strategyAction(w, r, h.Svc.Pause)
}

// Resume answers POST /api/ResumeLiveStrategy.
func (h *Handlers) Resume(w http.ResponseWriter, r *http.Request) {
	h.strategyAction(w, r, h.Svc.Resume)
}

// Restart answers POST /api/RestartLiveStrategy.
func (h *Handlers) Restart(w http.ResponseWriter, r *http.Request) {
	h.strategyAction(w, r, h.Svc.Restart)
}

// setInstrumentsInput is the body of SetLiveStrategyInstruments.
type setInstrumentsInput struct {
	StrategyID  uuid.UUID         `json:"strategy_id"`
	Instruments []InstrumentInput `json:"instruments"`
}

// SetInstruments answers POST /api/SetLiveStrategyInstruments.
func (h *Handlers) SetInstruments(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.Kind != auth.KindSession || actor.User == nil {
		forbidden(w)
		return
	}
	var input setInstrumentsInput
	if !web.ReadJSON(w, r, &input) {
		return
	}
	strategy, err := h.Svc.SetInstruments(r.Context(), actor, input.StrategyID, input.Instruments)
	if err != nil {
		fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, h.Svc.card(r.Context(), strategy))
}

// unauthorized renders the anonymous answer of the stream route.
func unauthorized(w http.ResponseWriter) {
	w.Header().Add("Set-Cookie", auth.ClearSessionCookieHeader())
	w.Header().Set("WWW-Authenticate", "Bearer")
	web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
}

// fail maps one service error onto the API status table.
func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Объект не найден")
	default:
		var validation *ValidationError
		if errors.As(err, &validation) {
			web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
			return
		}
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

func forbidden(w http.ResponseWriter) {
	web.Error(w, http.StatusForbidden, "Доступ запрещён")
}

// RequireUser passes session actors of any role; service tokens and
// anonymous callers answer 403 through the actor middleware first.
func RequireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := auth.ActorFromContext(r.Context())
		if !ok || actor.Kind != auth.KindSession || actor.User == nil {
			forbidden(w)
			return
		}
		next(w, r)
	}
}

// RequireTrader passes session actors with the trader or admin role.
func RequireTrader(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := auth.ActorFromContext(r.Context())
		if !ok || actor.Kind != auth.KindSession || actor.User == nil ||
			(actor.User.Role != "trader" && actor.User.Role != "admin") {
			forbidden(w)
			return
		}
		next(w, r)
	}
}
