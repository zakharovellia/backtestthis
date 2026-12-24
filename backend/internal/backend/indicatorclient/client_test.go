package indicatorclient_test

import (
	"context"
	"math"
	"os"
	"testing"

	indicatorsv1 "github.com/zakharovellia/backtestthis/backend/gen/indicators/v1"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/indicatorclient"
)

func TestLiveGRPCRoundtrip(t *testing.T) {
	addr := os.Getenv("TEST_INDICATOR_GRPC_ADDR")
	if addr == "" {
		t.Skip("set TEST_INDICATOR_GRPC_ADDR to run live Go->Rust gRPC check")
	}
	client, err := indicatorclient.New(addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer client.Close()

	ctx := context.Background()
	h, err := client.Health(ctx)
	if err != nil || h.GetStatus() != "ok" {
		t.Fatalf("health: %v %+v", err, h)
	}
	builtins, err := client.ListBuiltin(ctx)
	if err != nil || len(builtins) < 20 {
		t.Fatalf("list_builtin: err=%v count=%d", err, len(builtins))
	}

	n := 40
	bars := &indicatorsv1.Bars{
		TsMs:          make([]int64, n),
		Open:          make([]float64, n),
		High:          make([]float64, n),
		Low:           make([]float64, n),
		Close:         make([]float64, n),
		Volume:        make([]float64, n),
		SessionStarts: []uint32{0, 20},
	}
	for i := 0; i < n; i++ {
		p := 100.0 + float64(i)*0.5
		bars.TsMs[i] = 1_700_000_000_000 + int64(i)*60_000
		bars.Open[i] = p
		bars.High[i] = p + 1.0
		bars.Low[i] = p - 1.0
		bars.Close[i] = p + 0.25
		bars.Volume[i] = 1000
	}

	resp, err := client.Compute(ctx, &indicatorsv1.ComputeRequest{
		Bars: bars,
		Indicators: []*indicatorsv1.IndicatorRequest{
			{
				Id:     "vwap",
				Source: &indicatorsv1.IndicatorRequest_BuiltinCode{BuiltinCode: "vwap"},
			},
			{
				Id: "sma10",
				Params: map[string]*indicatorsv1.ParamValue{
					"period": {Kind: &indicatorsv1.ParamValue_IntValue{IntValue: 10}},
				},
				Source: &indicatorsv1.IndicatorRequest_BuiltinCode{BuiltinCode: "sma"},
			},
			{
				Id: "custom_body",
				Source: &indicatorsv1.IndicatorRequest_Custom{
					Custom: &indicatorsv1.CustomIndicator{
						Code:       "body",
						LuauSource: "function on_bar(_, bar) return bar.close - bar.open end",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("compute: %v", err)
	}
	if len(resp.GetResults()) != 3 {
		t.Fatalf("expected 3 results, got %d", len(resp.GetResults()))
	}
	for _, r := range resp.GetResults() {
		if r.GetError() != "" {
			t.Fatalf("indicator %s failed: %s", r.GetId(), r.GetError())
		}
		vals := r.GetOutputs()[0].GetValues()
		if len(vals) != n || math.IsNaN(vals[n-1]) {
			t.Fatalf("indicator %s bad output len=%d last=%v", r.GetId(), len(vals), vals[n-1])
		}
	}
}
