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

	"github.com/zakharovellia/backtestthis/backend/internal/backend/runtimeclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Handlers serves indicator endpoints over the runtime client.
type Handlers struct {
	Runtime *runtimeclient.Client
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

// FetchDefinitions answers GET /api/FetchIndicatorDefinitions.
func (h *Handlers) FetchDefinitions(w http.ResponseWriter, r *http.Request) {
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
	if includeUser {
		for _, item := range catalog.UserIndicators {
			if def, ok := normalizeDefinition(item, "user"); ok {
				definitions = append(definitions, def)
			}
		}
	}
	web.WriteJSON(w, http.StatusOK, map[string]any{"indicators": definitions})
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

var _ = context.Background
