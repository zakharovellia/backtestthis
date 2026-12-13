package scheduler_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

func TestJobTypesCatalog(t *testing.T) {
	types := scheduler.JobTypes()
	if len(types) != 8 {
		t.Fatalf("types %d, want 8", len(types))
	}
	wantOrder := []string{
		"quotes.backfill",
		"quotes.bybit",
		"quotes.finam",
		"quotes.freshness.crypto",
		"quotes.freshness.moex",
		"quotes.freshness.moex-night",
		"quotes.hyperliquid",
		"quotes.reconcile",
	}
	for i, want := range wantOrder {
		if types[i].Code != want {
			t.Errorf("position %d: %q, want %q", i, types[i].Code, want)
		}
	}
	crypto, ok := scheduler.JobTypeByCode("quotes.freshness.crypto")
	if !ok {
		t.Fatal("quotes.freshness.crypto missing")
	}
	if crypto.MinIntervalSeconds != 60 || crypto.TimeoutSeconds != 300 || crypto.MaxAttempts != 3 {
		t.Errorf("crypto limits %+v", crypto)
	}
	if crypto.DefaultMisfirePolicy != scheduler.MisfireSkip {
		t.Errorf("crypto misfire %q, want skip", crypto.DefaultMisfirePolicy)
	}
	if crypto.Title == "" || crypto.Description == "" {
		t.Error("crypto title or description empty")
	}
	if len(crypto.ParamsSchema) != 0 {
		t.Errorf("crypto params fields %v, want none", crypto.ParamsSchema)
	}
	if string(crypto.DefaultParams) != "{}" {
		t.Errorf("default_params %s, want {}", crypto.DefaultParams)
	}
	backfill, ok := scheduler.JobTypeByCode("quotes.backfill")
	if !ok {
		t.Fatal("quotes.backfill missing")
	}
	if backfill.TimeoutSeconds != 3600 || backfill.DefaultMisfirePolicy != scheduler.MisfireRunOnce {
		t.Errorf("backfill limits %+v", backfill)
	}
	reconcile, _ := scheduler.JobTypeByCode("quotes.reconcile")
	if reconcile.TimeoutSeconds != 1800 || reconcile.DefaultMisfirePolicy != scheduler.MisfireRunOnce {
		t.Errorf("reconcile limits %+v", reconcile)
	}
	if _, ok := scheduler.JobTypeByCode("quotes.nope"); ok {
		t.Error("unknown code resolved")
	}
}

func TestValidateParamsRejects(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		valid bool
	}{
		{"empty object", `{}`, true},
		{"unknown field", `{"symbol":"BTCUSDT"}`, false},
		{"array", `[]`, false},
		{"string", `"x"`, false},
		{"number", `5`, false},
		{"null", `null`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			crypto, _ := scheduler.JobTypeByCode("quotes.freshness.crypto")
			err := crypto.ValidateParams(json.RawMessage(tc.raw))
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
