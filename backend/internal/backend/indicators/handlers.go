// Package indicators serves indicator definitions and series over gRPC
// to indicator-runtime, combining market quotes and custom Luau indicators.
package indicators

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	indicatorsv1 "github.com/zakharovellia/backtestthis/backend/gen/indicators/v1"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicatorclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// QuotesLoader reads OHLCV candles for an instrument and interval.
type QuotesLoader interface {
	Quotes(ctx context.Context, symbol, exchange string, from, to time.Time, interval string) (market.QuoteSeries, error)
}

// CustomStore reads and manages custom Luau indicator definitions.
type CustomStore interface {
	ListVisible(ctx context.Context, actor auth.Actor) ([]CustomIndicatorView, error)
	FetchVersion(ctx context.Context, actor auth.Actor, code, versionHash string) (CustomIndicatorView, error)
}

// Handlers serves indicator endpoints over the gRPC indicatorclient,
// market quotes loader, and PostgreSQL custom indicator store.
type Handlers struct {
	Client *indicatorclient.Client
	Quotes QuotesLoader
	Store  *Store
	Custom CustomStore
}

func (h *Handlers) customStore() CustomStore {
	if h.Custom != nil {
		return h.Custom
	}
	if h.Store != nil {
		return h.Store
	}
	return nil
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

func grpcError(w http.ResponseWriter, err error) {
	if errors.Is(err, indicatorclient.ErrNotConfigured) {
		web.Error(w, http.StatusServiceUnavailable, "Сервис индикаторов не настроен")
		return
	}
	if st, ok := status.FromError(err); ok {
		switch st.Code() {
		case codes.InvalidArgument:
			web.Error(w, http.StatusUnprocessableEntity, st.Message())
			return
		}
		slog.Error("indicator-runtime gRPC error", "code", st.Code().String(), "message", st.Message())
		web.Error(w, http.StatusServiceUnavailable, "Сервис индикаторов недоступен")
		return
	}
	slog.Error("indicator-runtime request failed", "error", err)
	web.Error(w, http.StatusServiceUnavailable, "Сервис индикаторов недоступен")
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

func builtinOutputType(meta *indicatorsv1.IndicatorMeta) string {
	for _, o := range meta.GetOutputs() {
		if o.GetKind() == "histogram" {
			return "histogram"
		}
	}
	switch meta.GetCode() {
	case "bbands", "donchian":
		return "band"
	}
	if len(meta.GetOutputs()) > 1 {
		return "composite"
	}
	return "line"
}

func builtinScale(s indicatorsv1.Scale) string {
	if s == indicatorsv1.Scale_SCALE_PRICE {
		return "price"
	}
	return "separate"
}

func paramValueToAny(v *indicatorsv1.ParamValue) any {
	if v == nil || v.Kind == nil {
		return nil
	}
	switch k := v.Kind.(type) {
	case *indicatorsv1.ParamValue_FloatValue:
		return k.FloatValue
	case *indicatorsv1.ParamValue_IntValue:
		return k.IntValue
	case *indicatorsv1.ParamValue_BoolValue:
		return k.BoolValue
	case *indicatorsv1.ParamValue_StringValue:
		return k.StringValue
	default:
		return nil
	}
}

func anyToParamValue(v any) *indicatorsv1.ParamValue {
	switch x := v.(type) {
	case float64:
		if math.Trunc(x) == x && !math.IsInf(x, 0) && !math.IsNaN(x) &&
			x >= -9e15 && x <= 9e15 {
			return &indicatorsv1.ParamValue{Kind: &indicatorsv1.ParamValue_IntValue{IntValue: int64(x)}}
		}
		return &indicatorsv1.ParamValue{Kind: &indicatorsv1.ParamValue_FloatValue{FloatValue: x}}
	case int:
		return &indicatorsv1.ParamValue{Kind: &indicatorsv1.ParamValue_IntValue{IntValue: int64(x)}}
	case int64:
		return &indicatorsv1.ParamValue{Kind: &indicatorsv1.ParamValue_IntValue{IntValue: x}}
	case bool:
		return &indicatorsv1.ParamValue{Kind: &indicatorsv1.ParamValue_BoolValue{BoolValue: x}}
	case string:
		return &indicatorsv1.ParamValue{Kind: &indicatorsv1.ParamValue_StringValue{StringValue: x}}
	default:
		return nil
	}
}

func builtinDefinition(meta *indicatorsv1.IndicatorMeta) map[string]any {
	outputs := make([]map[string]any, 0, len(meta.GetOutputs()))
	for _, o := range meta.GetOutputs() {
		outputs = append(outputs, map[string]any{
			"key":  o.GetKey(),
			"name": o.GetName(),
		})
	}
	if len(outputs) == 0 {
		outputs = []map[string]any{{"key": "value", "name": "value"}}
	}
	params := make([]map[string]any, 0, len(meta.GetParams()))
	for _, p := range meta.GetParams() {
		ptype := "float"
		switch p.GetType() {
		case indicatorsv1.ParamType_PARAM_TYPE_INT:
			ptype = "int"
		case indicatorsv1.ParamType_PARAM_TYPE_FLOAT:
			ptype = "float"
		case indicatorsv1.ParamType_PARAM_TYPE_STRING:
			if p.GetName() == "source" {
				ptype = "source"
			} else if len(p.GetEnumValues()) > 0 {
				ptype = "enum"
			} else {
				ptype = "enum"
			}
		}
		item := map[string]any{
			"name":    p.GetName(),
			"type":    ptype,
			"default": paramValueToAny(p.GetDefaultValue()),
		}
		if p.Min != nil {
			item["min"] = *p.Min
		}
		if p.Max != nil {
			item["max"] = *p.Max
		}
		if len(p.GetEnumValues()) > 0 {
			item["enum"] = p.GetEnumValues()
		}
		params = append(params, item)
	}
	return map[string]any{
		"code":         meta.GetCode(),
		"kind":         "system",
		"name":         meta.GetName(),
		"description":  meta.GetDescription(),
		"output_type":  builtinOutputType(meta),
		"scale":        builtinScale(meta.GetScale()),
		"outputs":      outputs,
		"parameters":   params,
		"min_bars":     int(meta.GetMinBars()),
		"is_published": true,
		"version":      nil,
	}
}

func customDefinition(v CustomIndicatorView) map[string]any {
	outputs := v.Outputs
	if len(outputs) == 0 {
		outputs = []map[string]any{{"key": "value", "name": "value"}}
	}
	params := v.ParamsSchema
	if params == nil {
		params = []map[string]any{}
	}
	return map[string]any{
		"code":         v.Code,
		"kind":         "user",
		"name":         v.Name,
		"description":  v.Description,
		"output_type":  v.OutputType,
		"scale":        v.Scale,
		"outputs":      outputs,
		"parameters":   params,
		"min_bars":     v.MinBars,
		"is_published": v.IsPublic,
		"version":      v.VersionHash,
	}
}

// FetchDefinitions answers GET /api/FetchIndicatorDefinitions.
// Built-in indicators come from indicator-runtime over gRPC; visible custom
// Luau indicators come directly from PostgreSQL.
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
	builtins, err := h.Client.ListBuiltin(r.Context())
	if err != nil {
		grpcError(w, err)
		return
	}
	definitions := make([]map[string]any, 0, len(builtins))
	for _, meta := range builtins {
		definitions = append(definitions, builtinDefinition(meta))
	}
	if includeUser {
		if cs := h.customStore(); cs != nil {
			customs, err := cs.ListVisible(r.Context(), actor)
			if err != nil {
				slog.Error("custom indicators lookup failed", "error", err)
				web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
				return
			}
			for _, v := range customs {
				definitions = append(definitions, customDefinition(v))
			}
		}
	}
	web.WriteJSON(w, http.StatusOK, map[string]any{"indicators": definitions})
}

func parseDateBound(raw string, endOfDay bool) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), nil
		}
	}
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		if endOfDay {
			return t.Add(24*time.Hour - time.Second).UTC(), nil
		}
		return t.UTC(), nil
	}
	return time.Time{}, errors.New("неверный формат даты: " + raw)
}

func barsToProto(bars []market.Bar) *indicatorsv1.Bars {
	n := len(bars)
	out := &indicatorsv1.Bars{
		TsMs:   make([]int64, n),
		Open:   make([]float64, n),
		High:   make([]float64, n),
		Low:    make([]float64, n),
		Close:  make([]float64, n),
		Volume: make([]float64, n),
	}
	var prevDay string
	for i, b := range bars {
		ts := b.Datetime.UTC()
		out.TsMs[i] = ts.UnixMilli()
		out.Open[i] = b.Open
		out.High[i] = b.High
		out.Low[i] = b.Low
		out.Close[i] = b.Close
		out.Volume[i] = b.Volume
		day := ts.Format("2006-01-02")
		if i == 0 || day != prevDay {
			out.SessionStarts = append(out.SessionStarts, uint32(i))
			prevDay = day
		}
	}
	return out
}

// FetchSeries answers POST /api/FetchIndicatorSeries.
// Loads candles from market.Service, sends columnar Bars + indicator specs to
// indicator-runtime over gRPC, and returns series JSON for the chart.
func (h *Handlers) FetchSeries(w http.ResponseWriter, r *http.Request) {
	actor, _ := auth.ActorFromContext(r.Context())
	var in seriesRequest
	if !web.ReadJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Symbol) == "" || strings.TrimSpace(in.Interval) == "" || len(in.Indicators) == 0 {
		web.Error(w, http.StatusUnprocessableEntity, "Нужны symbol, interval и хотя бы один индикатор")
		return
	}
	if h.Quotes == nil {
		web.Error(w, http.StatusServiceUnavailable, "Сервис котировок не настроен")
		return
	}
	from, err := parseDateBound(in.DateFrom, false)
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	to, err := parseDateBound(in.DateTo, true)
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	exchange := ""
	if in.Exchange != nil {
		exchange = strings.TrimSpace(*in.Exchange)
	}
	qs, err := h.Quotes.Quotes(r.Context(), strings.TrimSpace(in.Symbol), exchange, from, to, strings.TrimSpace(in.Interval))
	if err != nil {
		if errors.Is(err, market.ErrUnknownInterval) {
			web.Error(w, http.StatusUnprocessableEntity, "Неизвестный интервал: "+in.Interval)
			return
		}
		slog.Error("load quotes for indicators failed", "symbol", in.Symbol, "error", err)
		web.Error(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	type reqMeta struct {
		kind       string
		outputType string
		scale      string
		params     map[string]any
	}
	metaByID := make(map[string]reqMeta, len(in.Indicators))
	pbReqs := make([]*indicatorsv1.IndicatorRequest, 0, len(in.Indicators))
	cs := h.customStore()

	for _, item := range in.Indicators {
		code := strings.TrimSpace(strings.ToLower(item.Code))
		pbParams := make(map[string]*indicatorsv1.ParamValue, len(item.Params))
		for k, v := range item.Params {
			if pv := anyToParamValue(v); pv != nil {
				pbParams[k] = pv
			}
		}
		pbReq := &indicatorsv1.IndicatorRequest{
			Id:     item.InstanceID,
			Params: pbParams,
		}
		if !isSystemCode(code) && cs != nil {
			if custom, err := cs.FetchVersion(r.Context(), actor, code, ""); err == nil {
				pbReq.Source = &indicatorsv1.IndicatorRequest_Custom{
					Custom: &indicatorsv1.CustomIndicator{
						Code:       custom.Code,
						LuauSource: custom.Source,
					},
				}
				metaByID[item.InstanceID] = reqMeta{
					kind:       "user",
					outputType: custom.OutputType,
					scale:      custom.Scale,
					params:     item.Params,
				}
				pbReqs = append(pbReqs, pbReq)
				continue
			}
		}
		pbReq.Source = &indicatorsv1.IndicatorRequest_BuiltinCode{BuiltinCode: code}
		metaByID[item.InstanceID] = reqMeta{
			kind:       "system",
			outputType: "line",
			scale:      "separate",
			params:     item.Params,
		}
		pbReqs = append(pbReqs, pbReq)
	}

	resp, err := h.Client.Compute(r.Context(), &indicatorsv1.ComputeRequest{
		Bars:       barsToProto(qs.Bars),
		Indicators: pbReqs,
	})
	if err != nil {
		grpcError(w, err)
		return
	}

	// Enrich system output_type/scale from builtin catalog metadata when available.
	builtinByCode := map[string]*indicatorsv1.IndicatorMeta{}
	if builtins, err := h.Client.ListBuiltin(r.Context()); err == nil {
		for _, m := range builtins {
			builtinByCode[m.GetCode()] = m
		}
	}

	barTimes := make([]string, len(qs.Bars))
	for i, b := range qs.Bars {
		barTimes[i] = b.Datetime.UTC().Format(time.RFC3339)
	}

	warnings := []string{}
	results := make([]map[string]any, 0, len(resp.GetResults()))
	for _, res := range resp.GetResults() {
		if res.GetError() != "" {
			warnings = append(warnings, res.GetId()+": "+res.GetError())
			continue
		}
		rm := metaByID[res.GetId()]
		if rm.kind == "system" {
			if bm := builtinByCode[res.GetCode()]; bm != nil {
				rm.outputType = builtinOutputType(bm)
				rm.scale = builtinScale(bm.GetScale())
			}
		}
		outputs := res.GetOutputs()
		outputKeys := make([]string, 0, len(outputs))
		for _, s := range outputs {
			outputKeys = append(outputKeys, s.GetKey())
		}
		points := make([]map[string]any, 0, len(barTimes))
		for i, dt := range barTimes {
			vals := make(map[string]any, len(outputs))
			hasFinite := false
			for _, s := range outputs {
				vs := s.GetValues()
				if i < len(vs) && !math.IsNaN(vs[i]) && !math.IsInf(vs[i], 0) {
					vals[s.GetKey()] = vs[i]
					hasFinite = true
				} else {
					vals[s.GetKey()] = nil
				}
			}
			if hasFinite {
				points = append(points, map[string]any{
					"datetime": dt,
					"values":   vals,
				})
			}
		}
		paramsOut := rm.params
		if paramsOut == nil {
			paramsOut = map[string]any{}
		}
		drawingsOut := make([]map[string]any, 0, len(res.GetDrawings()))
		for _, d := range res.GetDrawings() {
			if math.IsNaN(d.GetP1()) || math.IsInf(d.GetP1(), 0) || math.IsNaN(d.GetP2()) || math.IsInf(d.GetP2(), 0) {
				continue
			}
			drawingsOut = append(drawingsOut, map[string]any{
				"id":    d.GetId(),
				"kind":  d.GetKind(),
				"t1_ms": d.GetT1Ms(),
				"p1":    d.GetP1(),
				"t2_ms": d.GetT2Ms(),
				"p2":    d.GetP2(),
				"color": d.GetColor(),
				"label": d.GetLabel(),
				"style": d.GetStyle(),
			})
		}
		results = append(results, map[string]any{
			"instance_id": res.GetId(),
			"code":        res.GetCode(),
			"kind":        rm.kind,
			"output_type": rm.outputType,
			"scale":       rm.scale,
			"outputs":     outputKeys,
			"params":      paramsOut,
			"points":      points,
			"drawings":    drawingsOut,
		})
	}

	var exPtr *string
	if qs.Exchange != "" {
		ex := qs.Exchange
		exPtr = &ex
	}
	web.WriteJSON(w, http.StatusOK, map[string]any{
		"symbol":      qs.Symbol,
		"exchange":    exPtr,
		"interval":    qs.Interval,
		"indicators":  results,
		"warnings":    warnings,
		"cached":      false,
		"computed_at": time.Now().UTC().Format(time.RFC3339),
	})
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
