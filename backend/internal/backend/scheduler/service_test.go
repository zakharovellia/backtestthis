package scheduler_test

import (
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
)

func TestSetEnabledSchedulesIntervalFromNow(t *testing.T) {
	store := newFakeStore()
	job := seedJob(store, intervalJob("paused"))
	old := time.Now().UTC().Add(-24 * time.Hour)
	job.Enabled = false
	job.LastRunAt = &old
	store.jobs[len(store.jobs)-1] = job

	updated, err := scheduler.NewService(store).SetEnabled(t.Context(), job.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if updated.NextRunAt == nil || !updated.NextRunAt.After(time.Now().UTC()) {
		t.Errorf("next_run_at %v, want now + interval, not the paused job's old last_run_at", updated.NextRunAt)
	}
}

func TestRunNowWakesDisabledMaintenanceJob(t *testing.T) {
	store := newFakeStore()
	job := seedJob(store, intervalJob("paused-manual"))
	job.Enabled = false
	store.jobs[len(store.jobs)-1] = job
	notifier := &recordingNotifier{}

	run, err := scheduler.NewService(store).WithNotifier(notifier).RunNow(t.Context(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != scheduler.RunPending {
		t.Errorf("run status %q, want pending", run.Status)
	}
	if notifier.count() != 1 {
		t.Errorf("wake-ups %d for a disabled job's manual run, want 1", notifier.count())
	}
}
