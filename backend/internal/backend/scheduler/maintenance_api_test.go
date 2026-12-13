package scheduler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
)

// maintenanceJob is an enabled quote job the executor routes.
func maintenanceJob(store *fakeStore, code string) scheduler.Job {
	return seedJob(store, scheduler.Job{
		Name: code, JobType: code, Enabled: true, ScheduleKind: scheduler.KindInterval,
		IntervalSeconds: ptr(3600), OverlapPolicy: scheduler.PolicyForbid,
		MisfirePolicy: scheduler.MisfireRunOnce, TimeoutSeconds: scheduler.QuoteTimeoutSeconds,
		MaxAttempts: 3, Params: json.RawMessage(`{"symbols":[],"depth_mode":"days","depth_days":30}`),
	})
}

func ptr[T any](value T) *T { return &value }

// runViewFull mirrors the extended run view the dashboard and the run detail
// screen read.
type runViewFull struct {
	ID           uuid.UUID       `json:"id"`
	JobID        uuid.UUID       `json:"job_id"`
	Status       string          `json:"status"`
	Trigger      string          `json:"trigger"`
	Attempt      int             `json:"attempt"`
	Error        *string         `json:"error"`
	ErrorDetails json.RawMessage `json:"error_details"`
	Result       json.RawMessage `json:"result"`
	Progress     json.RawMessage `json:"progress"`
	Checkpoint   json.RawMessage `json:"checkpoint"`
	WorkerID     *string         `json:"worker_id"`
	HeartbeatAt  *string         `json:"heartbeat_at"`
	LeaseUntil   *string         `json:"lease_until"`
	CreatedAt    string          `json:"created_at"`
}

func TestJobTypeViewCarriesMaintenanceFlag(t *testing.T) {
	handler := newSchedulerServer(newFakeStore())
	rec := doRequest(t, handler, http.MethodGet, "/api/FetchJobTypes", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var body struct {
		Types []struct {
			Type               string          `json:"type"`
			Maintenance        bool            `json:"maintenance"`
			ParamsSchema       typeSchemaView  `json:"params_schema"`
			DefaultParams      json.RawMessage `json:"default_params"`
			MinIntervalSeconds int             `json:"min_interval_seconds"`
			TimeoutSeconds     int             `json:"timeout_seconds"`
		} `json:"types"`
	}
	decodeBody(t, rec, &body)
	byType := map[string]bool{}
	for _, typ := range body.Types {
		byType[typ.Type] = typ.Maintenance
	}
	for _, code := range []string{scheduler.QuoteFinam, scheduler.QuoteBybit, scheduler.QuoteHyperliquid} {
		if !byType[code] {
			t.Errorf("type %s is not marked maintenance", code)
		}
	}
	if byType["quotes.backfill"] {
		t.Error("quotes.backfill is marked maintenance")
	}
	for _, typ := range body.Types {
		if !typ.Maintenance {
			continue
		}
		if typ.MinIntervalSeconds != scheduler.QuoteMinIntervalSeconds || typ.TimeoutSeconds != scheduler.QuoteTimeoutSeconds {
			t.Errorf("type %s limits %d/%d", typ.Type, typ.MinIntervalSeconds, typ.TimeoutSeconds)
		}
		if len(typ.ParamsSchema.Fields) != 3 {
			t.Errorf("type %s declares %d params fields, want 3", typ.Type, len(typ.ParamsSchema.Fields))
		}
	}
}

func TestCreateMaintenanceJobNormalizesParams(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob", `{
		"name":"finam daily","job_type":"quotes.finam","schedule_kind":"cron","cron_expr":"0 20 0 * * *",
		"params":{"symbols":[" sber ","SBER","gazp"],"depth_mode":"max"}}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)

	var job jobView
	decodeBody(t, rec, &job)
	var params scheduler.QuoteParams
	if err := json.Unmarshal(job.Params, &params); err != nil {
		t.Fatalf("params %s: %v", job.Params, err)
	}
	if len(params.Symbols) != 2 || params.Symbols[0] != "SBER" || params.Symbols[1] != "GAZP" {
		t.Errorf("symbols %v, want trimmed, upper-cased, de-duplicated", params.Symbols)
	}
	if params.DepthMode != scheduler.DepthMax {
		t.Errorf("depth_mode %q", params.DepthMode)
	}
	if params.DepthDays != scheduler.DefaultQuoteDepthDays {
		t.Errorf("depth_days %d, want the default", params.DepthDays)
	}
}

func TestCreateMaintenanceJobRejectsBadParams(t *testing.T) {
	handler := newSchedulerServer(newFakeStore())
	for name, body := range map[string]string{
		"unknown field": `{"name":"x","job_type":"quotes.bybit","schedule_kind":"interval","interval_seconds":60,
			"params":{"depth_mode":"days","symbols":[],"unexpected":1}}`,
		"bad depth mode": `{"name":"x","job_type":"quotes.bybit","schedule_kind":"interval","interval_seconds":60,
			"params":{"depth_mode":"forever"}}`,
		"params array": `{"name":"x","job_type":"quotes.bybit","schedule_kind":"interval","interval_seconds":60,
			"params":[]}`,
		"interval too short": `{"name":"x","job_type":"quotes.hyperliquid","schedule_kind":"interval","interval_seconds":10}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob", body, withCookie(adminCookieToken))
			assertStatus(t, rec, http.StatusUnprocessableEntity)
		})
	}
}

func TestSetJobEnabledRoundTrip(t *testing.T) {
	store := newFakeStore()
	job := maintenanceJob(store, scheduler.QuoteFinam)
	handler := newSchedulerServer(store)

	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SetJobEnabled",
		`{"id":"`+job.ID.String()+`","enabled":false}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var paused jobView
	decodeBody(t, rec, &paused)
	if paused.Enabled {
		t.Error("job still enabled after pausing")
	}

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SetJobEnabled",
		`{"id":"`+job.ID.String()+`","enabled":true}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var resumed jobView
	decodeBody(t, rec, &resumed)
	if !resumed.Enabled {
		t.Error("job still disabled after resuming")
	}
	if resumed.NextRunAt == nil {
		t.Error("a resumed job has no next_run_at: it would never fire again")
	}

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SetJobEnabled",
		`{"id":"`+uuid.NewString()+`","enabled":true}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusNotFound)
}

func TestSetJobEnabledRequiresTheFlag(t *testing.T) {
	store := newFakeStore()
	job := maintenanceJob(store, scheduler.QuoteBybit)
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SetJobEnabled",
		`{"id":"`+job.ID.String()+`"}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
}

func TestRunJobNowThenCancelRun(t *testing.T) {
	store := newFakeStore()
	job := maintenanceJob(store, scheduler.QuoteBybit)
	handler := newSchedulerServer(store)

	rec := doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow",
		`{"id":"`+job.ID.String()+`"}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var started struct {
		ID     uuid.UUID `json:"id"`
		RunID  uuid.UUID `json:"run_id"`
		Status string    `json:"status"`
	}
	decodeBody(t, rec, &started)
	if started.RunID == uuid.Nil || started.Status != scheduler.RunPending {
		t.Fatalf("run now %+v", started)
	}

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CancelJobRun",
		`{"id":"`+started.RunID.String()+`"}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var cancelled runViewFull
	decodeBody(t, rec, &cancelled)
	if cancelled.ID != started.RunID || cancelled.Status != scheduler.RunCancelled {
		t.Errorf("cancelled run %+v", cancelled)
	}

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CancelJobRun",
		`{"id":"`+started.RunID.String()+`"}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusConflict)
	assertDetail(t, rec, "Прогон уже завершён")

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CancelJobRun",
		`{"id":"`+uuid.NewString()+`"}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusNotFound)
	assertDetail(t, rec, "Прогон не найден")
}

func TestFetchRunShowsProgressAndErrors(t *testing.T) {
	store := newFakeStore()
	job := maintenanceJob(store, scheduler.QuoteHyperliquid)
	run := seedJobRun(store, scheduler.Run{
		JobID:        job.ID,
		Status:       scheduler.RunError,
		Trigger:      scheduler.TriggerSchedule,
		Attempt:      2,
		Error:        ptr("BTCUSDT: rate limit"),
		Result:       json.RawMessage(`{"candles_loaded":5}`),
		Progress:     json.RawMessage(`{"total_instruments":3,"processed_instruments":1,"candles_loaded":5,"current_symbol":"BTCUSDT"}`),
		ErrorDetails: json.RawMessage(`{"code":"handler_failed","job_type":"quotes.hyperliquid"}`),
		Checkpoint:   json.RawMessage(`{"processed":1,"candles":5}`),
	})
	handler := newSchedulerServer(store)

	rec := doRequest(t, handler, http.MethodGet, "/api/FetchRun?id="+run.ID.String(), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var view runViewFull
	decodeBody(t, rec, &view)
	if view.Status != scheduler.RunError || view.Error == nil || *view.Error != "BTCUSDT: rate limit" {
		t.Errorf("run %+v", view)
	}
	if view.Attempt != 2 {
		t.Errorf("attempt %d", view.Attempt)
	}
	var progress map[string]any
	if err := json.Unmarshal(view.Progress, &progress); err != nil {
		t.Fatalf("progress %s: %v", view.Progress, err)
	}
	if progress["current_symbol"] != "BTCUSDT" {
		t.Errorf("progress %v", progress)
	}
	var details map[string]any
	if err := json.Unmarshal(view.ErrorDetails, &details); err != nil {
		t.Fatalf("error_details %s: %v", view.ErrorDetails, err)
	}
	if details["code"] != "handler_failed" {
		t.Errorf("error_details %v", details)
	}
	var checkpoint map[string]any
	if err := json.Unmarshal(view.Checkpoint, &checkpoint); err != nil {
		t.Fatalf("checkpoint %s: %v", view.Checkpoint, err)
	}
	if checkpoint["processed"] != float64(1) {
		t.Errorf("checkpoint %v", checkpoint)
	}
}

func TestFetchRunValidatesAndAnswers404(t *testing.T) {
	handler := newSchedulerServer(newFakeStore())
	rec := doRequest(t, handler, http.MethodGet, "/api/FetchRun?id=not-a-uuid", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchRun", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchRun?id="+uuid.NewString(), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusNotFound)
	assertDetail(t, rec, "Прогон не найден")
}

func TestFetchJobsIncludesRunProgress(t *testing.T) {
	store := newFakeStore()
	job := maintenanceJob(store, scheduler.QuoteFinam)
	seedJobRun(store, scheduler.Run{
		JobID: job.ID, Status: scheduler.RunRunning, Trigger: scheduler.TriggerSchedule, Attempt: 1,
		Progress: json.RawMessage(`{"total_instruments":4,"processed_instruments":2}`),
	})
	handler := newSchedulerServer(store)
	rec := doRequest(t, handler, http.MethodGet, "/api/FetchJobs", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var body struct {
		Jobs []struct {
			Name    string       `json:"name"`
			LastRun *runViewFull `json:"last_run"`
		} `json:"jobs"`
	}
	decodeBody(t, rec, &body)
	for _, listed := range body.Jobs {
		if listed.Name != scheduler.QuoteFinam {
			continue
		}
		if listed.LastRun == nil || listed.LastRun.Status != scheduler.RunRunning {
			t.Fatalf("last_run %+v", listed.LastRun)
		}
		var progress map[string]any
		if err := json.Unmarshal(listed.LastRun.Progress, &progress); err != nil {
			t.Fatalf("progress %s: %v", listed.LastRun.Progress, err)
		}
		if progress["processed_instruments"] != float64(2) {
			t.Errorf("progress %v", progress)
		}
		return
	}
	t.Fatal("the finam job is missing from the listing")
}

func TestNewMaintenanceRoutesRejectNonAdmins(t *testing.T) {
	store := newFakeStore()
	job := maintenanceJob(store, scheduler.QuoteFinam)
	run := seedJobRun(store, scheduler.Run{JobID: job.ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	handler := newSchedulerServer(store)

	routes := []struct {
		name   string
		method string
		target string
		body   string
	}{
		{"SetJobEnabled", http.MethodPost, "/api/SetJobEnabled", `{"id":"` + job.ID.String() + `","enabled":false}`},
		{"CancelJobRun", http.MethodPost, "/api/CancelJobRun", `{"id":"` + run.ID.String() + `"}`},
		{"FetchRun", http.MethodGet, "/api/FetchRun?id=" + run.ID.String(), ""},
	}
	actors := []struct {
		name string
		opt  func(*http.Request)
		want int
	}{
		{"admin", withCookie(adminCookieToken), 0},
		{"trader", withCookie(traderCookieToken), http.StatusForbidden},
		{"researcher", withCookie(researcherCookieToken), http.StatusForbidden},
		{"bearer without jobs scope", withBearer(otherBearerToken), http.StatusForbidden},
		{"anonymous", nil, http.StatusUnauthorized},
	}
	for _, actor := range actors {
		t.Run(actor.name, func(t *testing.T) {
			for _, route := range routes {
				var rec = doRequest(t, handler, route.method, route.target, actor.opt)
				if route.body != "" {
					rec = doJSONRequest(t, handler, route.method, route.target, route.body, actor.opt)
				}
				want := actor.want
				if want == 0 {
					if rec.Code != http.StatusOK {
						t.Errorf("%s %s: status %d, want 200 (body: %s)", route.name, actor.name, rec.Code, rec.Body.String())
					}
					continue
				}
				if rec.Code != want {
					t.Errorf("%s %s: status %d, want %d", route.name, actor.name, rec.Code, want)
				}
			}
		})
	}
}

func TestNewMaintenanceRoutesAcceptJobsBearer(t *testing.T) {
	store := newFakeStore()
	job := maintenanceJob(store, scheduler.QuoteBybit)
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/SetJobEnabled",
		`{"id":"`+job.ID.String()+`","enabled":false}`, withBearer(jobsBearerToken))
	assertStatus(t, rec, http.StatusOK)
}

// seedJobRun stores a run directly, skipping the API.
func seedJobRun(store *fakeStore, run scheduler.Run) scheduler.Run {
	if run.ID == uuid.Nil {
		run.ID = uuid.New()
	}
	run.CreatedAt = store.now()
	store.runs = append(store.runs, run)
	return run
}

// recordingNotifier counts the wake-up signals the service publishes, so a
// test can assert an admin action woke the executor.
type recordingNotifier struct {
	mu      sync.Mutex
	reasons []string
	err     error
}

func (n *recordingNotifier) Wake(_ context.Context, reason string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.err != nil {
		return n.err
	}
	n.reasons = append(n.reasons, reason)
	return nil
}

func (n *recordingNotifier) count() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.reasons)
}

// newNotifyingSchedulerServer is newSchedulerServer with a recording
// notifier behind the scheduler service.
func newNotifyingSchedulerServer(store *fakeStore, notifier scheduler.Notifier) http.Handler {
	authStore := newFakeAuthStore()
	seedAuthUser(authStore, "boss", "admin", adminCookieToken)
	return server.New(server.Deps{
		Auth:      auth.NewService(authStore, nil, nil, auth.ServiceConfig{}),
		Scheduler: scheduler.NewService(store).WithNotifier(notifier),
	})
}

func TestAdminActionsWakeTheExecutor(t *testing.T) {
	notifier := &recordingNotifier{}
	store := newFakeStore()
	job := maintenanceJob(store, scheduler.QuoteFinam)
	handler := newNotifyingSchedulerServer(store, notifier)

	// A manual trigger must publish: the run is pending and nothing else would
	// start it before the fallback poll.
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow",
		`{"id":"`+job.ID.String()+`"}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if notifier.count() != 1 {
		t.Fatalf("wake-ups %d after a manual trigger, want 1", notifier.count())
	}

	// Enabling a job must publish.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SetJobEnabled",
		`{"id":"`+job.ID.String()+`","enabled":true}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if notifier.count() != 2 {
		t.Errorf("wake-ups %d after enabling, want 2", notifier.count())
	}

	// Disabling must not: there is nothing to pick up.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/SetJobEnabled",
		`{"id":"`+job.ID.String()+`","enabled":false}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if notifier.count() != 2 {
		t.Errorf("wake-ups %d after disabling, want no new signal", notifier.count())
	}

	// Cancelling must, so a running executor notices at once.
	run := seedJobRun(store, scheduler.Run{JobID: job.ID, Status: scheduler.RunPending,
		Trigger: scheduler.TriggerManual, Attempt: 1})
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CancelJobRun",
		`{"id":"`+run.ID.String()+`"}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if notifier.count() != 3 {
		t.Errorf("wake-ups %d after cancelling, want 3", notifier.count())
	}

	// Creating a maintenance job must publish; creating a type the executor
	// does not run must not.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"bybit hourly","job_type":"quotes.bybit","schedule_kind":"interval","interval_seconds":3600}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if notifier.count() != 4 {
		t.Errorf("wake-ups %d after creating a quote job, want 4", notifier.count())
	}
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"backfill nightly","job_type":"quotes.backfill","schedule_kind":"cron","cron_expr":"0 0 3 * * *"}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if notifier.count() != 4 {
		t.Errorf("wake-ups %d after creating a backend job, want no new signal", notifier.count())
	}
}

func TestFailingNotifierDoesNotFailTheRequest(t *testing.T) {
	notifier := &recordingNotifier{err: errors.New("redis down")}
	store := newFakeStore()
	job := maintenanceJob(store, scheduler.QuoteBybit)
	handler := newNotifyingSchedulerServer(store, notifier)

	// The schedule and the run row are committed before the signal is
	// published, so a dead Redis must not turn a successful trigger into an
	// error: the executor's fallback poll picks the run up.
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow",
		`{"id":"`+job.ID.String()+`"}`, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
}
