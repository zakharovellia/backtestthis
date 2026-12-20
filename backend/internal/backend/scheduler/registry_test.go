package scheduler_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

func TestJobTypesCatalog(t *testing.T) {
	types := scheduler.JobTypes()
	if len(types) != 3 {
		t.Fatalf("types %d, want 3", len(types))
	}
	wantOrder := []string{
		scheduler.QuoteBybit,
		scheduler.QuoteFinam,
		scheduler.QuoteHyperliquid,
	}
	for i, want := range wantOrder {
		if types[i].Code != want {
			t.Errorf("position %d: %q, want %q", i, types[i].Code, want)
		}
		if !types[i].Maintenance {
			t.Errorf("type %s is not marked maintenance", types[i].Code)
		}
		if types[i].Title == "" || types[i].Description == "" {
			t.Errorf("type %s title or description empty", types[i].Code)
		}
		if len(types[i].ParamsSchema) != 3 {
			t.Errorf("type %s params fields %v, want 3", types[i].Code, types[i].ParamsSchema)
		}
		if types[i].MinIntervalSeconds != scheduler.QuoteMinIntervalSeconds ||
			types[i].TimeoutSeconds != scheduler.QuoteTimeoutSeconds || types[i].MaxAttempts != 3 {
			t.Errorf("type %s limits %+v", types[i].Code, types[i])
		}
		if types[i].DefaultMisfirePolicy != scheduler.MisfireRunOnce {
			t.Errorf("type %s misfire %q, want run_once", types[i].Code, types[i].DefaultMisfirePolicy)
		}
		if string(types[i].DefaultParams) != `{"symbols":[],"depth_mode":"days","depth_days":30}` {
			t.Errorf("type %s default_params %s", types[i].Code, types[i].DefaultParams)
		}
	}
	for _, removed := range []string{
		"quotes.freshness.crypto", "quotes.freshness.moex", "quotes.freshness.moex-night",
		"quotes.backfill", "quotes.reconcile",
	} {
		if _, ok := scheduler.JobTypeByCode(removed); ok {
			t.Errorf("removed type %s still registered", removed)
		}
	}
	if _, ok := scheduler.JobTypeByCode("quotes.nope"); ok {
		t.Error("unknown code resolved")
	}
}

func TestValidateParamsRejects(t *testing.T) {
	finam, ok := scheduler.JobTypeByCode(scheduler.QuoteFinam)
	if !ok {
		t.Fatal("quotes.finam missing")
	}
	cases := []struct {
		name  string
		raw   string
		valid bool
	}{
		{"empty object", `{}`, true},
		{"valid fields", `{"symbols":["SBER"],"depth_mode":"max","depth_days":7}`, true},
		{"unknown field", `{"symbol":"BTCUSDT"}`, false},
		{"array", `[]`, false},
		{"string", `"x"`, false},
		{"number", `5`, false},
		{"null", `null`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := finam.ValidateParams(json.RawMessage(tc.raw))
			if tc.valid != (err == nil) {
				t.Errorf("params %s err %v, valid=%v", tc.raw, err, tc.valid)
			}
		})
	}
}

func TestComputeNextRunCron(t *testing.T) {
	expr := "0 0 3 * * *"
	tz := "Europe/Moscow"
	now := time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC)
	next, err := scheduler.ComputeNextRun(scheduler.KindCron, &expr, &tz, nil, nil, nil, &now)
	if err != nil {
		t.Fatal(err)
	}
	// 03:00:00 Moscow time is 00:00:00 UTC on the same day.
	want := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Errorf("next %s, want %s", next, want)
	}
}

func TestComputeNextRunInterval(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	interval := 300
	next, err := scheduler.ComputeNextRun(scheduler.KindInterval, nil, nil, &interval, nil, nil, &now)
	if err != nil {
		t.Fatal(err)
	}
	if want := now.Add(300 * time.Second); !next.Equal(want) {
		t.Errorf("next %s, want %s", next, want)
	}
	last := now.Add(-30 * time.Second)
	next, err = scheduler.ComputeNextRun(scheduler.KindInterval, nil, nil, &interval, nil, &last, &now)
	if err != nil {
		t.Fatal(err)
	}
	if want := last.Add(300 * time.Second); !next.Equal(want) {
		t.Errorf("next after last run %s, want %s", next, want)
	}
}

func TestComputeNextRunOnce(t *testing.T) {
	runAt := time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	next, err := scheduler.ComputeNextRun(scheduler.KindOnce, nil, nil, nil, &runAt, nil, &now)
	if err != nil {
		t.Fatal(err)
	}
	if !next.Equal(runAt) {
		t.Errorf("next %s, want %s", next, runAt)
	}
}

func TestComputeNextRunErrors(t *testing.T) {
	expr := "0 0 3 * *"
	tz := "Europe/Moscow"
	now := time.Now()
	if _, err := scheduler.ComputeNextRun(scheduler.KindCron, &expr, &tz, nil, nil, nil, &now); err == nil {
		t.Error("5-field expression accepted")
	}
	badTZ := "Mars/Olympus"
	good := "0 0 3 * * *"
	if _, err := scheduler.ComputeNextRun(scheduler.KindCron, &good, &badTZ, nil, nil, nil, &now); err == nil {
		t.Error("unknown zone accepted")
	}
	if _, err := scheduler.ComputeNextRun("yearly", nil, nil, nil, nil, nil, &now); err == nil {
		t.Error("unknown kind accepted")
	}
}

func TestComputeNextRunNilArguments(t *testing.T) {
	now := time.Now()
	expr := "0 0 3 * * *"
	tz := "Europe/Moscow"
	runAt := now.Add(time.Hour)
	cases := []struct {
		name string
		call func() (*time.Time, error)
	}{
		{"nil now", func() (*time.Time, error) {
			return scheduler.ComputeNextRun(scheduler.KindOnce, nil, nil, nil, &runAt, nil, nil)
		}},
		{"nil cron expression", func() (*time.Time, error) {
			return scheduler.ComputeNextRun(scheduler.KindCron, nil, &tz, nil, nil, nil, &now)
		}},
		{"nil timezone", func() (*time.Time, error) {
			return scheduler.ComputeNextRun(scheduler.KindCron, &expr, nil, nil, nil, nil, &now)
		}},
		{"nil interval", func() (*time.Time, error) {
			return scheduler.ComputeNextRun(scheduler.KindInterval, nil, nil, nil, nil, nil, &now)
		}},
		{"nil run_at", func() (*time.Time, error) {
			return scheduler.ComputeNextRun(scheduler.KindOnce, nil, nil, nil, nil, nil, &now)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.call(); err == nil {
				t.Error("nil argument accepted; want an error instead of a panic")
			}
		})
	}
}

func TestDecodeQuoteParamsRejectsHugeDepth(t *testing.T) {
	if _, err := scheduler.DecodeQuoteParams(json.RawMessage(`{"depth_days":36501}`)); err == nil {
		t.Error("depth_days above the cap accepted")
	}
	params, err := scheduler.DecodeQuoteParams(json.RawMessage(`{"depth_days":36500}`))
	if err != nil {
		t.Fatal(err)
	}
	if params.DepthDays != 36500 {
		t.Errorf("depth_days %d, want the cap itself accepted", params.DepthDays)
	}
}
