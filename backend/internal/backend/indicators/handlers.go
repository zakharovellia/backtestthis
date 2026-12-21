// Package indicators proxies indicator definitions and series requests to
// the Rust runtime.
package indicators

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/runtimeclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Handlers serves indicator endpoints over the runtime client and custom store.
type Handlers struct {
	Runtime *runtimeclient.Client
	Scope   Scope
	Store   *Store
}

type seriesIndicator struct {
	InstanceID string         `json:"instance_id"`
	Code       string         `json:"code"`
	Params     map[string]any `json:"params" presence:"optional"`
}

type seriesRequest struct {
	Symbol     string            `json:"symbol"`
	Exchange   *string           `json:"exchange" presence:"optional"`
	Interval   string            `json:"interval"`
	DateFrom   string            `json:"date_from"`
	DateTo     string            `json:"date_to"`
	Indicators []seriesIndicator `json:"indicators"`
}

func upstreamError(w http.ResponseWriter, err error) {
	var up *runtimeclient.UpstreamError
	switch {
	case errors.As(err, &up):
		if up.Status >= 400 && up.Status < 500 {
			web.Error(w, http.StatusUnprocessableEntity, up.Detail)
			return
		}
		web.Error(w, http.StatusServiceUnavailable, up.Detail)
	case errors.Is(err, runtimeclient.ErrNotConfigured):
		web.Error(w, http.StatusServiceUnavailable, "Расчётный runtime не настроен")
	default:
		slog.Error("runtime indicators request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Расчётный runtime недоступен")
	}
}

func normalizeOutputs(raw any) []map[string]any {
	out := []map[string]any{}
	list, _ := raw.([]any)
	for _, item := range list {
		switch v := item.(type) {
		case string:
			out = append(out, map[string]any{"key": v, "name": v})
		case map[string]any:
			key, _ := v["key"].(string)
			name, _ := v["name"].(string)
			if key == "" {
				key, _ = v["id"].(string)
			}
			if key == "" {
				continue
			}
			if name == "" {
				name = key
			}
			out = append(out, map[string]any{"key": key, "name": name})
		}
	}
	return out
}

func normalizeParameters(raw any) []map[string]any {
	out := []map[string]any{}
	list, ok := raw.([]any)
	if !ok {
		return out
	}
	for _, item := range list {
		v, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := v["name"].(string)
		if name == "" {
			continue
		}
		param := map[string]any{
			"name": name,
			"type": func() string {
				if s, _ := v["type"].(string); s != "" {
					return s
				}
				return "float"
			}(),
			"default": v["default"],
		}
		if v["min"] != nil {
			param["min"] = v["min"]
		}
		if v["max"] != nil {
			param["max"] = v["max"]
		}
		if v["enum"] != nil {
			param["enum"] = v["enum"]
		}
		out = append(out, param)
	}
	return out
}

func normalizeDefinition(raw json.RawMessage, forceKind string) (map[string]any, bool) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, false
	}
	code, _ := m["code"].(string)
	if code == "" {
		return nil, false
	}
	kind, _ := m["kind"].(string)
	if kind == "" {
		kind = forceKind
	}
	if forceKind != "" {
		kind = forceKind
	}
	name, _ := m["name"].(string)
	if name == "" {
		name = code
	}
	description, _ := m["description"].(string)
	outputType, _ := m["output_type"].(string)
	if outputType == "" {
		outputType = "line"
	}
	scale, _ := m["scale"].(string)
	if scale == "" {
		scale = "separate"
	}
	outputs := normalizeOutputs(m["outputs"])
	if len(outputs) == 0 {
		outputs = []map[string]any{{"key": "value", "name": "value"}}
	}
	paramsRaw := m["parameters"]
	if paramsRaw == nil {
		paramsRaw = m["params_schema"]
	}
	params := normalizeParameters(paramsRaw)
	published := true
	if v, ok := m["is_published"].(bool); ok {
		published = v
	}
	minBars := 0
	switch v := m["min_bars"].(type) {
	case float64:
		minBars = int(v)
	case json.Number:
		n, _ := v.Int64()
		minBars = int(n)
	}
	return map[string]any{
		"code":         code,
		"kind":         kind,
		"name":         name,
		"description":  description,
		"output_type":  outputType,
		"scale":        scale,
		"outputs":      outputs,
		"parameters":   params,
		"min_bars":     minBars,
		"is_published": published,
		"version":      m["version"],
	}, true
}

// FetchDefinitions answers GET /api/FetchIndicatorDefinitions. The
// runtime catalog lists every custom indicator; the backend keeps only
// the public ones and the caller's own, so another user's private
// indicator never reaches the response.
func (h *Handlers) FetchDefinitions(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	includeUser := true
	if raw := strings.TrimSpace(r.URL.Query().Get("include_user")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			web.Error(w, http.StatusUnprocessableEntity, "include_user должен быть true или false")
			return
		}
		includeUser = parsed
	}
	raw, err := h.Runtime.Catalog(r.Context())
	if err != nil {
		upstreamError(w, err)
		return
	}
	var catalog struct {
		SystemIndicators []json.RawMessage `json:"system_indicators"`
		UserIndicators   []json.RawMessage `json:"user_indicators"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		upstreamError(w, err)
		return
	}
	definitions := make([]map[string]any, 0, len(catalog.SystemIndicators)+len(catalog.UserIndicators))
	for _, item := range catalog.SystemIndicators {
		if def, ok := normalizeDefinition(item, "system"); ok {
			definitions = append(definitions, def)
		}
	}
	if includeUser && len(catalog.UserIndicators) > 0 && h.Scope != nil {
		visible, err := h.visibleIndicators(r.Context(), actor)
		if err != nil {
			slog.Error("indicator visibility lookup failed", "error", err)
			web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
			return
		}
		isAdmin := actor.Kind == auth.KindSession && actor.User != nil && actor.User.Role == "admin"
		for _, item := range catalog.UserIndicators {
			def, ok := normalizeDefinition(item, "user")
			if !ok {
				continue
			}
			if code, _ := def["code"].(string); isAdmin || visible[code] {
				definitions = append(definitions, def)
			}
		}
	}
	web.WriteJSON(w, http.StatusOK, map[string]any{"indicators": definitions})
}

// visibleIndicators lists the custom indicator codes the actor may read:
// the public rows plus the caller's own for a session user, and only the
// public rows for a service actor. A nil scope hides every custom
// indicator, so a misconfigured server leaks nothing.
func (h *Handlers) visibleIndicators(ctx context.Context, actor auth.Actor) (map[string]bool, error) {
	if h.Scope == nil {
		return map[string]bool{}, nil
	}
	if actor.Kind != auth.KindSession || actor.User == nil {
		return h.Scope.VisibleIndicators(ctx, nil)
	}
	id := actor.User.ID
	return h.Scope.VisibleIndicators(ctx, &id)
}

// FetchSeries answers POST /api/FetchIndicatorSeries.
func (h *Handlers) FetchSeries(w http.ResponseWriter, r *http.Request) {
	var in seriesRequest
	if !web.ReadJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Symbol) == "" || strings.TrimSpace(in.Interval) == "" || len(in.Indicators) == 0 {
		web.Error(w, http.StatusUnprocessableEntity, "Нужны symbol, interval и хотя бы один индикатор")
		return
	}
	payload := map[string]any{
		"symbol":     in.Symbol,
		"interval":   in.Interval,
		"date_from":  in.DateFrom,
		"date_to":    in.DateTo,
		"indicators": in.Indicators,
	}
	if in.Exchange != nil && *in.Exchange != "" {
		payload["exchange"] = *in.Exchange
	}
	raw, err := h.Runtime.ComputeSeries(r.Context(), payload)
	if err != nil {
		upstreamError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func failIndicator(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Индикатор не найден")
	case errors.Is(err, ErrForbidden):
		web.Error(w, http.StatusForbidden, "Нет прав на изменение этого индикатора")
	default:
		slog.Error("custom indicator request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

// CreateIndicator handles POST /api/CreateIndicator (create or append a new version by code).
func (h *Handlers) CreateIndicator(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.Kind != auth.KindSession || actor.User == nil {
		web.Error(w, http.StatusForbidden, "Нужна сессия пользователя")
		return
	}
	var in UpsertInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	v, err := h.Store.UpsertForUser(r.Context(), *actor.User, in)
	if err != nil {
		failIndicator(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, v)
}

// FetchIndicatorVersion handles GET /api/FetchIndicatorVersion.
func (h *Handlers) FetchIndicatorVersion(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok {
		web.Error(w, http.StatusUnauthorized, "Требуется авторизация")
		return
	}
	code := r.URL.Query().Get("code")
	hash := r.URL.Query().Get("version_hash")
	if strings.TrimSpace(code) == "" && strings.TrimSpace(hash) == "" {
		web.Error(w, http.StatusUnprocessableEntity, "Укажите code или version_hash")
		return
	}
	v, err := h.Store.FetchVersion(r.Context(), actor, code, hash)
	if err != nil {
		failIndicator(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, v)
}

// DeleteIndicator handles POST /api/DeleteIndicator.
func (h *Handlers) DeleteIndicator(w http.ResponseWriter, r *http.Request) {
	actor, ok := auth.ActorFromContext(r.Context())
	if !ok || actor.Kind != auth.KindSession || actor.User == nil {
		web.Error(w, http.StatusForbidden, "Нужна сессия пользователя")
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if !web.ReadJSON(w, r, &in) {
		return
	}
	if err := h.Store.Delete(r.Context(), *actor.User, in.Code); err != nil {
		failIndicator(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
