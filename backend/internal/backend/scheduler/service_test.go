package scheduler_test

import (
	"context"
	"testing"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

func TestSeedSystemJobsIdempotent(t *testing.T) {
	store := newFakeStore()
	svc := scheduler.NewService(store)
	ctx := context.Background()

	if err := svc.SeedSystemJobs(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.SeedSystemJobs(ctx); err != nil {
		t.Fatal(err)
	}

	jobs, err := svc.Jobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 8 {
		t.Fatalf("seeded jobs %d, want 8", len(jobs))
	}
	byName := map[string]scheduler.Job{}
	for _, j := range jobs {
		byName[j.Name] = j
	}
	if len(byName) != 8 {
		t.Fatalf("names not unique: %v", byName)
	}

	crypto := byName["quotes.freshness.crypto"]
	if !crypto.IsSystem || !crypto.Enabled {
		t.Errorf("crypto system flags %+v", crypto)
	}
	if crypto.ScheduleKind != scheduler.KindInterval || crypto.IntervalSeconds == nil || *crypto.IntervalSeconds != 300 {
		t.Errorf("crypto schedule %+v", crypto)
	}
	if crypto.OverlapPolicy != scheduler.PolicyForbid || crypto.MisfirePolicy != scheduler.MisfireSkip {
		t.Errorf("crypto policies %+v", crypto)
	}
	if crypto.TimeoutSeconds != 300 || crypto.MaxAttempts != 3 {
		t.Errorf("crypto limits %+v", crypto)
	}
	if crypto.NextRunAt == nil {
		t.Error("crypto next_run_at missing")
	}

	backfill := byName["quotes.backfill"]
	if backfill.ScheduleKind != scheduler.KindCron || backfill.CronExpr == nil || *backfill.CronExpr != "0 0 3 * * *" {
		t.Errorf("backfill schedule %+v", backfill)
	}
	if backfill.Timezone == nil || *backfill.Timezone != "Europe/Moscow" {
		t.Errorf("backfill timezone %+v", backfill.Timezone)
	}
	if backfill.MisfirePolicy != scheduler.MisfireRunOnce || backfill.TimeoutSeconds != 3600 {
		t.Errorf("backfill policies %+v", backfill)
	}

	reconcile := byName["quotes.reconcile"]
	if reconcile.CronExpr == nil || *reconcile.CronExpr != "0 30 3 * * *" {
		t.Errorf("reconcile schedule %+v", reconcile)
	}
	for _, code := range []string{"quotes.freshness.moex", "quotes.freshness.moex-night"} {
		if _, ok := byName[code]; !ok {
			t.Errorf("system job %s missing", code)
		}
	}
	for _, code := range []string{scheduler.QuoteFinam, scheduler.QuoteBybit, scheduler.QuoteHyperliquid} {
		job, ok := byName[code]
		if !ok {
			t.Errorf("system quote job %s missing", code)
			continue
		}
		if !job.IsSystem || !job.Enabled {
			t.Errorf("quote job %s flags %+v", code, job)
		}
		if !scheduler.IsMaintenanceJobType(code) {
			t.Errorf("quote job %s is not routed to maintenance", code)
		}
		if job.TimeoutSeconds != scheduler.QuoteTimeoutSeconds || job.NextRunAt == nil {
			t.Errorf("quote job %s limits %+v", code, job)
		}
		if string(job.Params) == "" || string(job.Params) == "{}" {
			t.Errorf("quote job %s params %s, want the quote defaults", code, job.Params)
		}
	}
	if finam, ok := byName[scheduler.QuoteFinam]; ok {
		if finam.ScheduleKind != scheduler.KindCron || finam.CronExpr == nil || *finam.CronExpr != "0 20 0 * * *" {
			t.Errorf("finam schedule %+v", finam)
		}
		if finam.Timezone == nil || *finam.Timezone != scheduler.DefaultTimezone {
			t.Errorf("finam timezone %+v", finam.Timezone)
		}
	}
}
