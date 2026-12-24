package indicators_test

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"

	indicatorsv1 "github.com/zakharovellia/backtestthis/backend/gen/indicators/v1"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicatorclient"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicators"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
)

type fakeIndicatorRPC struct {
	builtins []*indicatorsv1.IndicatorMeta
	lastReq  *indicatorsv1.ComputeRequest
	resp     *indicatorsv1.ComputeResponse
	err      error
}

func (f *fakeIndicatorRPC) Health(_ context.Context, _ *indicatorsv1.HealthRequest, _ ...grpc.CallOption) (*indicatorsv1.HealthResponse, error) {
	return &indicatorsv1.HealthResponse{Status: "ok"}, f.err
}

func (f *fakeIndicatorRPC) ListBuiltin(_ context.Context, _ *indicatorsv1.ListBuiltinRequest, _ ...grpc.CallOption) (*indicatorsv1.ListBuiltinResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &indicatorsv1.ListBuiltinResponse{Indicators: f.builtins}, nil
}

func (f *fakeIndicatorRPC) Compute(_ context.Context, in *indicatorsv1.ComputeRequest, _ ...grpc.CallOption) (*indicatorsv1.ComputeResponse, error) {
	f.lastReq = in
	if f.err != nil {
		return nil, f.err
	}
	return f.resp, nil
}

func (f *fakeIndicatorRPC) ValidateCustom(_ context.Context, _ *indicatorsv1.ValidateCustomRequest, _ ...grpc.CallOption) (*indicatorsv1.ValidateCustomResponse, error) {
	return &indicatorsv1.ValidateCustomResponse{Ok: true}, f.err
}

type fakeCustomStore struct {
	items []indicators.CustomIndicatorView
	erred error
	asked auth.Actor
}

func (f *fakeCustomStore) ListVisible(_ context.Context, actor auth.Actor) ([]indicators.CustomIndicatorView, error) {
	f.asked = actor
	if f.erred != nil {
		return nil, f.erred
	}
	return f.items, nil
}

func (f *fakeCustomStore) FetchVersion(_ context.Context, _ auth.Actor, code, _ string) (indicators.CustomIndicatorView, error) {
	for _, item := range f.items {
		if item.Code == code {
			return item, nil
		}
	}
	return indicators.CustomIndicatorView{}, indicators.ErrNotFound
}

type fakeQuotes struct {
	series market.QuoteSeries
	err    error
}

func (f *fakeQuotes) Quotes(_ context.Context, _, _ string, _, _ time.Time, _ string) (market.QuoteSeries, error) {
	return f.series, f.err
}

func sampleBuiltins() []*indicatorsv1.IndicatorMeta {
	return []*indicatorsv1.IndicatorMeta{
		{
			Code:  "sma",
			Name:  "SMA",
			Scale: indicatorsv1.Scale_SCALE_PRICE,
			Outputs: []*indicatorsv1.OutputMeta{
				{Key: "value", Name: "SMA", Kind: "line"},
			},
			MinBars: 20,
		},
		{
			Code:  "vwap",
			Name:  "VWAP",
			Scale: indicatorsv1.Scale_SCALE_PRICE,
			Outputs: []*indicatorsv1.OutputMeta{
				{Key: "value", Name: "VWAP", Kind: "line"},
			},
			MinBars: 1,
		},
	}
}

func definitions(t *testing.T, h *indicators.Handlers, actor auth.Actor, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req = req.WithContext(auth.WithActor(req.Context(), actor))
	rec := httptest.NewRecorder()
	h.FetchDefinitions(rec, req)
	return rec
}

func codes(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var body struct {
		Indicators []struct {
			Code string `json:"code"`
			Kind string `json:"kind"`
		} `json:"indicators"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("definitions body %q: %v", rec.Body.String(), err)
	}
	out := make([]string, 0, len(body.Indicators))
	for _, def := range body.Indicators {
		out = append(out, def.Kind+":"+def.Code)
	}
	sort.Strings(out)
	return out
}

func TestFetchDefinitionsMergesGrpcBuiltinsAndCustomStore(t *testing.T) {
	rpc := &fakeIndicatorRPC{builtins: sampleBuiltins()}
	caller := auth.User{ID: uuid.New(), Login: "trader", Role: "trader"}
	custom := &fakeCustomStore{
		items: []indicators.CustomIndicatorView{
			{Code: "shared_band", Name: "Shared band", Scale: "price", OutputType: "band", IsPublic: true},
			{Code: "mine_only", Name: "Mine only", Scale: "separate", OutputType: "line", IsPublic: false},
		},
	}
	h := &indicators.Handlers{
		Client: indicatorclient.FromRPC(rpc),
		Custom: custom,
	}

	rec := definitions(t, h, auth.Actor{Kind: auth.KindSession, User: &caller}, "/api/FetchIndicatorDefinitions")
	if rec.Code != http.StatusOK {
		t.Fatalf("definitions %d: %s", rec.Code, rec.Body.String())
	}
	got := codes(t, rec)
	want := []string{"system:sma", "system:vwap", "user:mine_only", "user:shared_band"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("definitions %v, want %v", got, want)
	}

	t.Run("include_user=false hides every custom indicator", func(t *testing.T) {
		rec := definitions(t, h, auth.Actor{Kind: auth.KindSession, User: &caller}, "/api/FetchIndicatorDefinitions?include_user=false")
		if rec.Code != http.StatusOK {
			t.Fatalf("definitions %d: %s", rec.Code, rec.Body.String())
		}
		if got := codes(t, rec); strings.Join(got, ",") != "system:sma,system:vwap" {
			t.Fatalf("definitions %v, want only system built-ins", got)
		}
	})

	t.Run("a failing custom lookup answers 503", func(t *testing.T) {
		broken := &indicators.Handlers{
			Client: indicatorclient.FromRPC(rpc),
			Custom: &fakeCustomStore{erred: context.Canceled},
		}
		rec := definitions(t, broken, auth.Actor{Kind: auth.KindSession, User: &caller}, "/api/FetchIndicatorDefinitions")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("definitions %d, want 503: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestFetchSeriesSendsColumnarBarsAndMapsPoints(t *testing.T) {
	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC)
	rpc := &fakeIndicatorRPC{
		builtins: sampleBuiltins(),
		resp: &indicatorsv1.ComputeResponse{
			Results: []*indicatorsv1.IndicatorResult{
				{
					Id:   "vwap-1",
					Code: "vwap",
					Outputs: []*indicatorsv1.Series{
						{Key: "value", Values: []float64{math.NaN(), 105.5}},
					},
				},
			},
		},
	}
	h := &indicators.Handlers{
		Client: indicatorclient.FromRPC(rpc),
		Quotes: &fakeQuotes{
			series: market.QuoteSeries{
				Symbol:   "SBER",
				Exchange: "MOEX",
				Interval: "1h",
				Bars: []market.Bar{
					{Datetime: t0, Open: 100, High: 102, Low: 99, Close: 101, Volume: 1000},
					{Datetime: t1, Open: 105, High: 106, Low: 104, Close: 105.5, Volume: 2000},
				},
			},
		},
	}

	payload := `{"symbol":"SBER","exchange":"MOEX","interval":"1h","date_from":"2026-03-01","date_to":"2026-03-02","indicators":[{"instance_id":"vwap-1","code":"vwap","params":{}}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/FetchIndicatorSeries", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.FetchSeries(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("series %d: %s", rec.Code, rec.Body.String())
	}
	if rpc.lastReq == nil || len(rpc.lastReq.GetBars().GetSessionStarts()) != 2 {
		t.Fatalf("expected 2 session_starts across 2 days, got %v", rpc.lastReq.GetBars().GetSessionStarts())
	}

	var body struct {
		Symbol     string `json:"symbol"`
		Indicators []struct {
			InstanceID string `json:"instance_id"`
			Scale      string `json:"scale"`
			Points     []struct {
				Datetime string             `json:"datetime"`
				Values   map[string]float64 `json:"values"`
			} `json:"points"`
		} `json:"indicators"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal series: %v", err)
	}
	if len(body.Indicators) != 1 || len(body.Indicators[0].Points) != 1 {
		t.Fatalf("unexpected series body: %s", rec.Body.String())
	}
	if body.Indicators[0].Scale != "price" || body.Indicators[0].Points[0].Values["value"] != 105.5 {
		t.Fatalf("unexpected point: %+v", body.Indicators[0])
	}
}
