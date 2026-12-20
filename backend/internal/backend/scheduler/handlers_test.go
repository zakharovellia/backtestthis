package scheduler_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/server"
)

const (
	adminCookieToken      = "admin-cookie-token-0123456789"
	traderCookieToken     = "trader-cookie-token-012345678"
	researcherCookieToken = "researcher-cookie-token-01234"
	jobsBearerToken       = "svc-jobs-token-0123456789abcd"
	otherBearerToken      = "svc-other-token-0123456789abcd"
)

type runView struct {
	ID           uuid.UUID       `json:"id"`
	JobID        uuid.UUID       `json:"job_id"`
	Status       string          `json:"status"`
	Trigger      string          `json:"trigger"`
	Attempt      int             `json:"attempt"`
	ScheduledFor *string         `json:"scheduled_for"`
	StartedAt    *string         `json:"started_at"`
	FinishedAt   *string         `json:"finished_at"`
	Error        *string         `json:"error"`
	Result       json.RawMessage `json:"result"`
	CreatedAt    string          `json:"created_at"`
}

type jobView struct {
	ID              uuid.UUID       `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	JobType         string          `json:"job_type"`
	Enabled         bool            `json:"enabled"`
	IsSystem        bool            `json:"is_system"`
	ScheduleKind    string          `json:"schedule_kind"`
	CronExpr        *string         `json:"cron_expr"`
	Timezone        *string         `json:"timezone"`
	IntervalSeconds *int            `json:"interval_seconds"`
	RunAt           *string         `json:"run_at"`
	OverlapPolicy   string          `json:"overlap_policy"`
	MisfirePolicy   string          `json:"misfire_policy"`
	TimeoutSeconds  int             `json:"timeout_seconds"`
	MaxAttempts     int             `json:"max_attempts"`
	Params          json.RawMessage `json:"params"`
	NextRunAt       *string         `json:"next_run_at"`
	CreatedAt       string          `json:"created_at"`
	UpdatedAt       string          `json:"updated_at"`
	LastRun         *runView        `json:"last_run"`
}

// newSchedulerServer builds the full route table over fakes, with admin,
// trader, and researcher session cookies plus two service tokens.
func newSchedulerServer(store *fakeStore) http.Handler {
	authStore := newFakeAuthStore()
	seedAuthUser(authStore, "boss", "admin", adminCookieToken)
	seedAuthUser(authStore, "worker", "trader", traderCookieToken)
	seedAuthUser(authStore, "watcher", "researcher", researcherCookieToken)
	authStore.tokens[auth.HashToken(jobsBearerToken)] = auth.ServiceToken{Label: "jobs", Scopes: []string{"jobs"}}
	authStore.tokens[auth.HashToken(otherBearerToken)] = auth.ServiceToken{Label: "other", Scopes: []string{"users:read"}}
	return server.New(server.Deps{
		Auth:      auth.NewService(authStore, nil, nil, auth.ServiceConfig{}),
		Scheduler: scheduler.NewService(store),
	})
}

func doRequest(t *testing.T, handler http.Handler, method, target string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for _, opt := range opts {
		if opt != nil {
			opt(req)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func doJSONRequest(t *testing.T, handler http.Handler, method, target, body string, opts ...func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, opt := range opts {
		if opt != nil {
			opt(req)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func withCookie(token string) func(*http.Request) {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token}) }
}

func withBearer(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func assertStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status %d, want %d (body: %s)", rec.Code, want, rec.Body.String())
	}
}

func assertDetail(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not the error shape: %v", rec.Body.String(), err)
	}
	if body.Detail != want {
		t.Errorf("detail %q, want %q", body.Detail, want)
	}
}

// assertDetailPrefix checks the error detail's fixed prefix, for details
// that append a parser message.
func assertDetailPrefix(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	var body struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not the error shape: %v", rec.Body.String(), err)
	}
	if !strings.HasPrefix(body.Detail, want) {
		t.Errorf("detail %q, want prefix %q", body.Detail, want)
	}
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, dst any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
		t.Fatalf("body %q does not decode: %v", rec.Body.String(), err)
	}
}

// seedJob stores a job directly, skipping the API.
func seedJob(store *fakeStore, job scheduler.Job) scheduler.Job {
	if job.ID == uuid.Nil {
		job.ID = uuid.New()
	}
	if job.CreatedAt.IsZero() {
		job.CreatedAt = store.now()
		job.UpdatedAt = job.CreatedAt
	}
	store.jobs = append(store.jobs, job)
	return job
}

func intervalJob(name string) scheduler.Job {
	seconds := 300
	return scheduler.Job{
		Name: name, JobType: scheduler.QuoteFinam, ScheduleKind: scheduler.KindInterval,
		Enabled: true, OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireRunOnce,
		TimeoutSeconds: scheduler.QuoteTimeoutSeconds, MaxAttempts: 3, IntervalSeconds: &seconds, Params: json.RawMessage(`{}`),
	}
}

type matrixRoute struct {
	name      string
	method    string
	target    string
	body      string
	adminWant int
}

func TestSchedulerRoleMatrix(t *testing.T) {
	routes := []matrixRoute{
		{"FetchJobTypes", http.MethodGet, "/api/FetchJobTypes", "", http.StatusOK},
		{"FetchJobs", http.MethodGet, "/api/FetchJobs", "", http.StatusOK},
		{"FetchJobRuns", http.MethodGet, "/api/FetchJobRuns", "", http.StatusOK},
		{"CreateJob", http.MethodPost, "/api/CreateJob",
			`{"name":"n","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`, http.StatusOK},
		{"UpdateJob", http.MethodPut, "/api/UpdateJob",
			`{"id":"%JOB%","updated_at":"%UPD%","name":"n2"}`, http.StatusOK},
		{"DeleteJob", http.MethodPost, "/api/DeleteJob", `{"id":"%JOB%"}`, http.StatusNoContent},
		{"RunJobNow", http.MethodPost, "/api/RunJobNow", `{"id":"%JOB%"}`, http.StatusOK},
	}
	actors := []struct {
		name string
		opt  func(*http.Request)
		want func(matrixRoute) int
	}{
		{"admin cookie", withCookie(adminCookieToken), func(r matrixRoute) int { return r.adminWant }},
		{"bearer with jobs scope", withBearer(jobsBearerToken), func(r matrixRoute) int { return r.adminWant }},
		{"trader cookie", withCookie(traderCookieToken), func(matrixRoute) int { return http.StatusForbidden }},
		{"researcher cookie", withCookie(researcherCookieToken), func(matrixRoute) int { return http.StatusForbidden }},
		{"bearer without jobs scope", withBearer(otherBearerToken), func(matrixRoute) int { return http.StatusForbidden }},
		{"anonymous", nil, func(matrixRoute) int { return http.StatusUnauthorized }},
	}
	for _, actor := range actors {
		t.Run(actor.name, func(t *testing.T) {
			for _, route := range routes {
				store := newFakeStore()
				job := seedJob(store, intervalJob("e2e"))
				handler := newSchedulerServer(store)
				body := strings.ReplaceAll(route.body, "%JOB%", job.ID.String())
				body = strings.ReplaceAll(body, "%UPD%", job.UpdatedAt.Format(time.RFC3339))
				var rec *httptest.ResponseRecorder
				if body == "" {
					rec = doRequest(t, handler, route.method, route.target, actor.opt)
				} else {
					rec = doJSONRequest(t, handler, route.method, route.target, body, actor.opt)
				}
				want := actor.want(route)
				if rec.Code != want {
					t.Errorf("%s %s %s: status %d, want %d (body: %s)", route.name, route.method, route.target, rec.Code, want, rec.Body.String())
				}
			}
		})
	}
}

func TestSchedulerRoutesNeedJSONContentType(t *testing.T) {
	handler := newSchedulerServer(newFakeStore())
	req := httptest.NewRequest(http.MethodPost, "/api/CreateJob", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+jobsBearerToken)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assertStatus(t, rec, http.StatusUnsupportedMediaType)
}

// typeFieldView mirrors one dashboard param field: the parser reads the
// keys key, type, and required.
type typeFieldView struct {
	Key      string `json:"key"`
	Kind     string `json:"type"`
	Required bool   `json:"required"`
}

// typeView mirrors the dashboard's FetchJobTypes parser with its own JSON
// tags, so a renamed key decodes empty and fails the test.
type typeView struct {
	Type               string          `json:"type"`
	Title              string          `json:"title"`
	Description        string          `json:"description"`
	ParamsSchema       typeSchemaView  `json:"params_schema"`
	DefaultParams      json.RawMessage `json:"default_params"`
	MinIntervalSeconds int             `json:"min_interval_seconds"`
	TimeoutSeconds     int             `json:"timeout_seconds"`
	MaxAttempts        int             `json:"max_attempts"`
}

type typeSchemaView struct {
	Fields []typeFieldView `json:"fields"`
}

func TestFetchJobTypes(t *testing.T) {
	handler := newSchedulerServer(newFakeStore())
	rec := doRequest(t, handler, http.MethodGet, "/api/FetchJobTypes", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)

	var body struct {
		Types []typeView `json:"types"`
	}
	decodeBody(t, rec, &body)
	if len(body.Types) != 3 {
		t.Fatalf("types %d, want 3", len(body.Types))
	}
	byType := map[string]typeView{}
	for _, typ := range body.Types {
		byType[typ.Type] = typ
		if typ.Type == "" {
			t.Errorf("type %q decodes without a type key", typ.Title)
		}
		if typ.ParamsSchema.Fields == nil {
			t.Errorf("type %s renders no fields array", typ.Type)
		}
		if len(typ.ParamsSchema.Fields) != 3 {
			t.Errorf("type %s declares %d fields, want 3", typ.Type, len(typ.ParamsSchema.Fields))
		}
		if !scheduler.IsMaintenanceJobType(typ.Type) {
			t.Errorf("type %s is not routed to maintenance", typ.Type)
		}
	}
	want := []string{scheduler.QuoteBybit, scheduler.QuoteFinam, scheduler.QuoteHyperliquid}
	if len(body.Types) != len(want) {
		t.Fatalf("types %d, want %d", len(body.Types), len(want))
	}
	for i, code := range want {
		if body.Types[i].Type != code {
			t.Errorf("types[%d] = %q, want %q", i, body.Types[i].Type, code)
		}
	}
	finam := byType[scheduler.QuoteFinam]
	if finam.MinIntervalSeconds != scheduler.QuoteMinIntervalSeconds ||
		finam.TimeoutSeconds != scheduler.QuoteTimeoutSeconds || finam.MaxAttempts != 3 {
		t.Errorf("finam %+v", finam)
	}
	if string(finam.DefaultParams) != `{"symbols":[],"depth_mode":"days","depth_days":30}` {
		t.Errorf("finam params %s, want quote defaults", finam.DefaultParams)
	}
}

func TestFetchJobsEmptyArrays(t *testing.T) {
	handler := newSchedulerServer(newFakeStore())
	rec := doRequest(t, handler, http.MethodGet, "/api/FetchJobs", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"jobs":[],"system_jobs":[]}` {
		t.Errorf("body %q, want empty arrays", got)
	}
}

func TestFetchJobsSortedSystemFirstLowerName(t *testing.T) {
	store := newFakeStore()
	next := store.now().Add(time.Minute)
	finam := intervalJob("quotes.finam")
	finam.IsSystem = true
	finam.NextRunAt = &next
	backfill := intervalJob("quotes.bybit")
	backfill.IsSystem = true
	backfill.NextRunAt = &next
	seedJob(store, finam)
	seedJob(store, backfill)
	seedJob(store, intervalJob("zeta"))
	seedJob(store, intervalJob("Alpha"))
	seedJob(store, intervalJob("beta"))
	handler := newSchedulerServer(store)

	rec := doRequest(t, handler, http.MethodGet, "/api/FetchJobs", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var body struct {
		Jobs       []jobView `json:"jobs"`
		SystemJobs []jobView `json:"system_jobs"`
	}
	decodeBody(t, rec, &body)

	wantJobs := []string{"Alpha", "beta", "zeta"}
	if len(body.Jobs) != len(wantJobs) {
		t.Fatalf("jobs %d, want %d", len(body.Jobs), len(wantJobs))
	}
	for i, want := range wantJobs {
		if body.Jobs[i].Name != want {
			t.Errorf("jobs[%d] %q, want %q", i, body.Jobs[i].Name, want)
		}
		if body.Jobs[i].IsSystem {
			t.Errorf("jobs[%d] marked system", i)
		}
	}
	wantSystem := []string{"quotes.bybit", "quotes.finam"}
	if len(body.SystemJobs) != len(wantSystem) {
		t.Fatalf("system jobs %d, want %d", len(body.SystemJobs), len(wantSystem))
	}
	for i, want := range wantSystem {
		if body.SystemJobs[i].Name != want {
			t.Errorf("system_jobs[%d] %q, want %q", i, body.SystemJobs[i].Name, want)
		}
		if body.SystemJobs[i].NextRunAt == nil {
			t.Errorf("system_jobs[%d] has no next_run_at", i)
		}
	}
}

func TestFetchJobsCarriesLastRun(t *testing.T) {
	store := newFakeStore()
	job := seedJob(store, intervalJob("with-run"))
	seedJob(store, intervalJob("without-run"))
	if _, err := store.InsertRun(t.Context(), scheduler.Run{
		JobID: job.ID, Status: scheduler.RunPending, Trigger: scheduler.TriggerManual, Attempt: 1,
	}, false); err != nil {
		t.Fatal(err)
	}
	handler := newSchedulerServer(store)
	rec := doRequest(t, handler, http.MethodGet, "/api/FetchJobs", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var body struct {
		Jobs []jobView `json:"jobs"`
	}
	decodeBody(t, rec, &body)
	byName := map[string]jobView{}
	for _, j := range body.Jobs {
		byName[j.Name] = j
	}
	if byName["with-run"].LastRun == nil || byName["with-run"].LastRun.Status != scheduler.RunPending {
		t.Errorf("with-run last_run %+v", byName["with-run"].LastRun)
	}
	if byName["without-run"].LastRun != nil {
		t.Error("without-run has a last_run")
	}
}

func TestCreateJobInterval(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"  e2e interval  ","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":120}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)

	var job jobView
	decodeBody(t, rec, &job)
	if job.Name != "e2e interval" {
		t.Errorf("name %q, want trimmed", job.Name)
	}
	if job.Enabled != true || job.IsSystem {
		t.Errorf("flags enabled=%v is_system=%v", job.Enabled, job.IsSystem)
	}
	if job.IntervalSeconds == nil || *job.IntervalSeconds != 120 {
		t.Errorf("interval_seconds %+v", job.IntervalSeconds)
	}
	if job.TimeoutSeconds != scheduler.QuoteTimeoutSeconds || job.MaxAttempts != 3 {
		t.Errorf("limits %d/%d, want %d/3", job.TimeoutSeconds, job.MaxAttempts, scheduler.QuoteTimeoutSeconds)
	}
	if job.OverlapPolicy != scheduler.PolicyForbid || job.MisfirePolicy != scheduler.MisfireRunOnce {
		t.Errorf("policies %s/%s", job.OverlapPolicy, job.MisfirePolicy)
	}
	if string(job.Params) != `{"symbols":[],"depth_mode":"days","depth_days":30}` {
		t.Errorf("params %s, want quote defaults", job.Params)
	}
	if job.NextRunAt == nil {
		t.Fatal("next_run_at missing")
	}
	next, err := time.Parse(time.RFC3339, *job.NextRunAt)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Until(next)
	if until < 100*time.Second || until > 140*time.Second {
		t.Errorf("next_run_at in %s, want about 120s", until)
	}
	if job.CronExpr != nil || job.Timezone != nil || job.RunAt != nil {
		t.Errorf("stray schedule fields %+v %+v %+v", job.CronExpr, job.Timezone, job.RunAt)
	}
}

func TestCreateJobCronDefaultsTimezone(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"nightly","job_type":"quotes.bybit","schedule_kind":"cron","cron_expr":"0 0 3 * * *"}`,
		withBearer(jobsBearerToken))
	assertStatus(t, rec, http.StatusOK)

	var job jobView
	decodeBody(t, rec, &job)
	if job.Timezone == nil || *job.Timezone != "Europe/Moscow" {
		t.Errorf("timezone %+v, want Europe/Moscow", job.Timezone)
	}
	if job.MisfirePolicy != scheduler.MisfireRunOnce {
		t.Errorf("misfire %q, want registry default run_once", job.MisfirePolicy)
	}
	if job.TimeoutSeconds != 3600 {
		t.Errorf("timeout %d, want 3600", job.TimeoutSeconds)
	}
	if job.NextRunAt == nil {
		t.Error("next_run_at missing")
	}
}

func TestCreateJobOnceStoresRunAt(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	runAt := time.Now().UTC().Add(time.Hour).Truncate(time.Second).Format(time.RFC3339)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		fmt.Sprintf(`{"name":"one-shot","job_type":"quotes.hyperliquid","schedule_kind":"once","run_at":%q}`, runAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)

	var job jobView
	decodeBody(t, rec, &job)
	if job.RunAt == nil || *job.RunAt != runAt {
		t.Errorf("run_at %v, want %s", job.RunAt, runAt)
	}
	if job.NextRunAt == nil || *job.NextRunAt != runAt {
		t.Errorf("next_run_at %v, want %s", job.NextRunAt, runAt)
	}
}

func TestCreateJobValidationTable(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		status int
		detail string
	}{
		{"blank name", `{"name":"   ","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`, 422, "Имя задания должно быть от 1 до 120 символов после обрезки пробелов"},
		{"long name", `{"name":"` + strings.Repeat("ж", 121) + `","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`, 422, "Имя задания должно быть от 1 до 120 символов после обрезки пробелов"},
		{"missing job_type", `{"name":"x","schedule_kind":"interval","interval_seconds":60}`, 422, ""},
		{"unknown job_type", `{"name":"x","job_type":"quotes.nope","schedule_kind":"interval","interval_seconds":60}`, 422, "Неизвестный тип задания: quotes.nope"},
		{"unknown schedule_kind", `{"name":"x","job_type":"quotes.finam","schedule_kind":"weekly","interval_seconds":60}`, 422, "Неизвестный вид расписания: weekly"},
		{"cron without expr", `{"name":"x","job_type":"quotes.bybit","schedule_kind":"cron"}`, 422, "Не указано cron-выражение"},
		{"cron five fields", `{"name":"x","job_type":"quotes.bybit","schedule_kind":"cron","cron_expr":"0 0 3 * *"}`, 422, "Некорректное cron-выражение: "},
		{"cron bad fields", `{"name":"x","job_type":"quotes.bybit","schedule_kind":"cron","cron_expr":"nope"}`, 422, "Некорректное cron-выражение: "},
		{"cron tz in expr", `{"name":"x","job_type":"quotes.bybit","schedule_kind":"cron","cron_expr":"CRON_TZ=UTC 0 0 3 * * *"}`, 422, "Часовой пояс задаётся полем timezone, а не в cron-выражении"},
		{"cron bad tz", `{"name":"x","job_type":"quotes.bybit","schedule_kind":"cron","cron_expr":"0 0 3 * * *","timezone":"Mars/Olympus"}`, 422, "Неизвестный часовой пояс: Mars/Olympus"},
		{"interval missing", `{"name":"x","job_type":"quotes.finam","schedule_kind":"interval"}`, 422, "Не указан интервал запуска"},
		{"interval below min", `{"name":"x","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":10}`, 422, "Интервал запуска меньше минимального для типа quotes.finam (60 с)"},
		{"once without run_at", `{"name":"x","job_type":"quotes.hyperliquid","schedule_kind":"once"}`, 422, "Не указано время запуска run_at"},
		{"once in the past", `{"name":"x","job_type":"quotes.hyperliquid","schedule_kind":"once","run_at":"2020-01-01T00:00:00Z"}`, 422, "Время запуска run_at должно быть в будущем"},
		{"bad overlap", `{"name":"x","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60,"overlap_policy":"queue"}`, 422, "Неизвестная политика пересечения запусков: queue"},
		{"bad misfire", `{"name":"x","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60,"misfire_policy":"drop"}`, 422, "Неизвестная политика пропуска запусков: drop"},
		{"params unknown field", `{"name":"x","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60,"params":{"symbol":"BTCUSDT"}}`, 422, "Некорректные параметры задания: "},
		{"params array", `{"name":"x","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60,"params":[]}`, 422, "Некорректные параметры задания: params должен быть JSON-объектом"},
	}
	store := newFakeStore()
	handler := newSchedulerServer(store)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob", tc.body, withCookie(adminCookieToken))
			assertStatus(t, rec, tc.status)
			if tc.detail == "" {
				return
			}
			if strings.HasSuffix(tc.detail, ": ") {
				assertDetailPrefix(t, rec, tc.detail)
			} else {
				assertDetail(t, rec, tc.detail)
			}
		})
	}
}

func TestCreateJobNameLimitAndDuplicates(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	longOK := `{"name":"` + strings.Repeat("ж", 120) + `","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob", longOK, withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"MY JOB","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"my job","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusConflict)
	assertDetail(t, rec, "Задание с таким именем уже существует")
}

func TestCreateJobIgnoresTimeoutAndAttempts(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"pinned","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60,"timeout_seconds":1,"max_attempts":99}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)
	if job.TimeoutSeconds != scheduler.QuoteTimeoutSeconds || job.MaxAttempts != 3 {
		t.Errorf("limits %d/%d, want registry %d/3", job.TimeoutSeconds, job.MaxAttempts, scheduler.QuoteTimeoutSeconds)
	}
}

func TestCreateJobDescription(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"described","description":"  Проверка свежести  ","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)
	if job.Description != "Проверка свежести" {
		t.Errorf("description %q, want trimmed", job.Description)
	}

	// Empty stays empty: the field is optional and may be blank.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"blank","description":"","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	decodeBody(t, rec, &job)
	if job.Description != "" {
		t.Errorf("description %q, want empty", job.Description)
	}

	// More than 200 runes after trimming is a 422.
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"long","description":"`+strings.Repeat("ж", 201)+`","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec, "Описание задания не может превышать 200 символов")
}

func TestUpdateJobDescriptionPartial(t *testing.T) {
	store := newFakeStore()
	store.setClock(time.Now().UTC())
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"desc-partial","description":"before","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)
	if job.Description != "before" {
		t.Fatalf("description %q, want before", job.Description)
	}

	// Absence leaves the stored description; null counts as absence.
	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"description":null}`, job.ID, job.UpdatedAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var updated jobView
	decodeBody(t, rec, &updated)
	if updated.Description != "before" {
		t.Errorf("description after null %q, want unchanged", updated.Description)
	}

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"description":"after "}`, updated.ID, updated.UpdatedAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	decodeBody(t, rec, &updated)
	if updated.Description != "after" {
		t.Errorf("description %q, want after", updated.Description)
	}
}

func TestUpdateJobStaleTimestampConflicts(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"lock","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)

	stale, err := time.Parse(time.RFC3339, job.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	stale = stale.Add(-time.Second)
	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"name":"renamed"}`, job.ID, stale.Format(time.RFC3339)),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusConflict)
	assertDetail(t, rec, "Задание изменено другим запросом, обновите данные и повторите")
}

func TestUpdateJobHappyPathAndPartialSemantics(t *testing.T) {
	store := newFakeStore()
	store.setClock(time.Now().UTC())
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"partial","job_type":"quotes.hyperliquid","schedule_kind":"interval","interval_seconds":120,"timezone":"UTC","cron_expr":"0 0 3 * * *"}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)
	if job.Timezone != nil || job.CronExpr != nil {
		t.Errorf("wrong-kind create fields stored: tz %v cron %v", job.Timezone, job.CronExpr)
	}

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"name":"partial-2"}`, job.ID, job.UpdatedAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var updated jobView
	decodeBody(t, rec, &updated)
	if updated.Name != "partial-2" {
		t.Errorf("name %q", updated.Name)
	}
	if updated.IntervalSeconds == nil || *updated.IntervalSeconds != 120 {
		t.Errorf("interval_seconds %+v, want unchanged 120", updated.IntervalSeconds)
	}
	if string(updated.Params) != `{"symbols":[],"depth_mode":"days","depth_days":30}` {
		t.Errorf("params %s, want quote defaults", updated.Params)
	}
	before, err := time.Parse(time.RFC3339, job.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	after, err := time.Parse(time.RFC3339, updated.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if !after.After(before) {
		t.Errorf("updated_at %s did not advance past %s", updated.UpdatedAt, job.UpdatedAt)
	}

	// Null clears the current kind's interval, then revalidation like create
	// rejects the job without one.
	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"interval_seconds":null}`, updated.ID, updated.UpdatedAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec, "Не указан интервал запуска")

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"enabled":false}`, updated.ID, updated.UpdatedAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	decodeBody(t, rec, &updated)
	if updated.Enabled {
		t.Error("enabled still true")
	}
}

func TestUpdateJobNullClearsCronTimezone(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"zoned","job_type":"quotes.bybit","schedule_kind":"cron","cron_expr":"0 0 3 * * *","timezone":"UTC"}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)
	if job.Timezone == nil || *job.Timezone != "UTC" {
		t.Fatalf("timezone %+v, want UTC", job.Timezone)
	}

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"timezone":null,"enabled":false}`, job.ID, job.UpdatedAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var updated jobView
	decodeBody(t, rec, &updated)
	if updated.Timezone == nil || *updated.Timezone != "Europe/Moscow" {
		t.Errorf("timezone %+v, want default after null", updated.Timezone)
	}
	if updated.Enabled {
		t.Error("enabled still true")
	}
}

func TestUpdateJobExpiredOnceStaysEditable(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	past := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	future := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	job := seedJob(store, scheduler.Job{
		Name: "expired", JobType: "quotes.hyperliquid", ScheduleKind: scheduler.KindOnce,
		Enabled: true, OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: 300, MaxAttempts: 3, RunAt: &past, Params: json.RawMessage(`{}`),
	})

	rec := doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"name":"expired-2"}`, job.ID, job.UpdatedAt.Format(time.RFC3339)),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"run_at":%q}`, job.ID, job.UpdatedAt.Format(time.RFC3339), past.Format(time.RFC3339)),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec, "Время запуска run_at должно быть в будущем")

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"run_at":%q}`, job.ID, job.UpdatedAt.Format(time.RFC3339), future.Format(time.RFC3339)),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var updated jobView
	decodeBody(t, rec, &updated)
	if updated.RunAt == nil || *updated.RunAt != future.Format(time.RFC3339) {
		t.Errorf("run_at %v, want %s", updated.RunAt, future.Format(time.RFC3339))
	}
	if updated.NextRunAt == nil || *updated.NextRunAt != future.Format(time.RFC3339) {
		t.Errorf("next_run_at %v, want %s", updated.NextRunAt, future.Format(time.RFC3339))
	}
}

func TestUpdateJobUnknownID(t *testing.T) {
	handler := newSchedulerServer(newFakeStore())
	rec := doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":"2026-01-01T00:00:00Z","name":"x"}`, uuid.New()),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusNotFound)
	assertDetail(t, rec, "Задание не найдено")
}

func TestUpdateJobTypeChangeConflicts(t *testing.T) {
	store := newFakeStore()
	job := seedJob(store, intervalJob("typed"))
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"job_type":"quotes.bybit"}`, job.ID, job.UpdatedAt.Format(time.RFC3339)),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusConflict)
	assertDetail(t, rec, "Нельзя менять тип задания")
}

func TestUpdateJobSystemGate(t *testing.T) {
	store := newFakeStore()
	system := intervalJob("quotes.finam")
	system.IsSystem = true
	system = seedJob(store, system)
	handler := newSchedulerServer(store)

	rec := doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"name":"renamed"}`, system.ID, system.UpdatedAt.Format(time.RFC3339)),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusConflict)
	assertDetail(t, rec, "Правка системного задания требует allow_system")

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"name":"renamed","allow_system":true}`, system.ID, system.UpdatedAt.Format(time.RFC3339)),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)
	if job.Name != "renamed" {
		t.Errorf("name %q, want renamed", job.Name)
	}
}

func TestUpdateJobKindChangeClearsOldFields(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"switcher","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":120}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"schedule_kind":"cron","cron_expr":"*/30 * * * * *"}`, job.ID, job.UpdatedAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var updated jobView
	decodeBody(t, rec, &updated)
	if updated.ScheduleKind != scheduler.KindCron {
		t.Errorf("kind %q", updated.ScheduleKind)
	}
	if updated.IntervalSeconds != nil {
		t.Errorf("interval_seconds %+v, want cleared", updated.IntervalSeconds)
	}
	if updated.CronExpr == nil || *updated.CronExpr != "*/30 * * * * *" {
		t.Errorf("cron_expr %+v", updated.CronExpr)
	}
	if updated.Timezone == nil || *updated.Timezone != "Europe/Moscow" {
		t.Errorf("timezone %+v, want default for the new kind", updated.Timezone)
	}
	if updated.NextRunAt == nil {
		t.Error("next_run_at not recomputed")
	}
}

func TestUpdateJobRevalidatesLikeCreate(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	seedJob(store, intervalJob("dupe"))
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"strict","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"interval_seconds":10}`, job.ID, job.UpdatedAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusUnprocessableEntity)
	assertDetail(t, rec, "Интервал запуска меньше минимального для типа quotes.finam (60 с)")

	rec = doJSONRequest(t, handler, http.MethodPut, "/api/UpdateJob",
		fmt.Sprintf(`{"id":%q,"updated_at":%q,"name":"dupe"}`, job.ID, job.UpdatedAt),
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusConflict)
	assertDetail(t, rec, "Задание с таким именем уже существует")
}

func TestDeleteJobCancelsRunsAndStaysIdempotent(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"doomed","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var job jobView
	decodeBody(t, rec, &job)

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow", fmt.Sprintf(`{"id":%q}`, job.ID), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteJob", fmt.Sprintf(`{"id":%q}`, job.ID), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusNoContent)

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchJobs", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if strings.Contains(rec.Body.String(), `"doomed"`) {
		t.Errorf("deleted job still listed: %s", rec.Body.String())
	}

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchJobRuns?job_id="+job.ID.String(), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var runs struct {
		Runs []runView `json:"runs"`
	}
	decodeBody(t, rec, &runs)
	if len(runs.Runs) != 1 {
		t.Fatalf("runs %d, want 1", len(runs.Runs))
	}
	if runs.Runs[0].Status != scheduler.RunCancelled {
		t.Errorf("run status %q, want cancelled", runs.Runs[0].Status)
	}
	if runs.Runs[0].FinishedAt == nil {
		t.Error("cancelled run has no finished_at")
	}
	if string(runs.Runs[0].Result) != "{}" {
		t.Errorf("run result %s, want empty object", runs.Runs[0].Result)
	}

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteJob", fmt.Sprintf(`{"id":%q}`, job.ID), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusNoContent)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/DeleteJob", fmt.Sprintf(`{"id":%q}`, uuid.New()), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusNoContent)
}

func TestRunJobNow(t *testing.T) {
	store := newFakeStore()
	handler := newSchedulerServer(store)
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"forbid","job_type":"quotes.finam","schedule_kind":"interval","interval_seconds":60}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var forbid jobView
	decodeBody(t, rec, &forbid)

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/CreateJob",
		`{"name":"allow","job_type":"quotes.hyperliquid","schedule_kind":"interval","interval_seconds":60,"overlap_policy":"allow"}`,
		withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var allow jobView
	decodeBody(t, rec, &allow)

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow", fmt.Sprintf(`{"id":%q}`, uuid.New()), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusNotFound)
	assertDetail(t, rec, "Задание не найдено")

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow", fmt.Sprintf(`{"id":%q}`, forbid.ID), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var body struct {
		ID     uuid.UUID `json:"id"`
		RunID  uuid.UUID `json:"run_id"`
		Status string    `json:"status"`
	}
	decodeBody(t, rec, &body)
	if body.ID != forbid.ID || body.RunID == uuid.Nil || body.Status != scheduler.RunPending {
		t.Errorf("run now {id %s run_id %s status %q}", body.ID, body.RunID, body.Status)
	}

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow", fmt.Sprintf(`{"id":%q}`, forbid.ID), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusConflict)
	assertDetail(t, rec, "У задания уже есть незавершённый запуск")

	rec = doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow", fmt.Sprintf(`{"id":%q}`, allow.ID), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	rec = doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow", fmt.Sprintf(`{"id":%q}`, allow.ID), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
}

func TestRunJobNowDeletedJobIs404(t *testing.T) {
	store := newFakeStore()
	job := seedJob(store, intervalJob("gone"))
	handler := newSchedulerServer(store)
	if err := scheduler.NewService(store).DeleteJob(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	rec := doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow", fmt.Sprintf(`{"id":%q}`, job.ID), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusNotFound)
}

func TestFetchJobRunsPaginationFiltersAndSorting(t *testing.T) {
	store := newFakeStore()
	job := seedJob(store, intervalJob("history"))
	job.OverlapPolicy = scheduler.PolicyAllow
	store.jobs[len(store.jobs)-1] = job

	other := seedJob(store, intervalJob("other"))
	handler := newSchedulerServer(store)
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	store.setClock(base)
	for i := 0; i < 3; i++ {
		rec := doJSONRequest(t, handler, http.MethodPost, "/api/RunJobNow", fmt.Sprintf(`{"id":%q}`, job.ID), withCookie(adminCookieToken))
		assertStatus(t, rec, http.StatusOK)
	}

	rec := doRequest(t, handler, http.MethodGet, "/api/FetchJobRuns", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	var page struct {
		Runs  []runView `json:"runs"`
		Total int       `json:"total"`
	}
	decodeBody(t, rec, &page)
	if page.Total != 3 || len(page.Runs) != 3 {
		t.Fatalf("total %d runs %d, want 3/3", page.Total, len(page.Runs))
	}
	for i := 1; i < len(page.Runs); i++ {
		if page.Runs[i-1].CreatedAt <= page.Runs[i].CreatedAt {
			t.Errorf("runs not sorted desc: %s then %s", page.Runs[i-1].CreatedAt, page.Runs[i].CreatedAt)
		}
	}

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchJobRuns?limit=2", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	decodeBody(t, rec, &page)
	if page.Total != 3 || len(page.Runs) != 2 || page.Runs[0].ID == page.Runs[1].ID {
		t.Errorf("limit=2 page total %d len %d", page.Total, len(page.Runs))
	}
	firstPage := []uuid.UUID{page.Runs[0].ID, page.Runs[1].ID}

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchJobRuns?limit=2&offset=2", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	decodeBody(t, rec, &page)
	if page.Total != 3 || len(page.Runs) != 1 {
		t.Errorf("offset=2 page total %d len %d", page.Total, len(page.Runs))
	}
	for _, id := range firstPage {
		if page.Runs[0].ID == id {
			t.Error("pages overlap")
		}
	}

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchJobRuns?job_id="+other.ID.String(), withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"runs":[],"total":0}` {
		t.Errorf("other job body %q", got)
	}

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchJobRuns?status=cancelled", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	decodeBody(t, rec, &page)
	if page.Total != 0 || len(page.Runs) != 0 {
		t.Errorf("cancelled filter total %d runs %d", page.Total, len(page.Runs))
	}

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchJobRuns?status=pending", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	decodeBody(t, rec, &page)
	if page.Total != 3 {
		t.Errorf("pending filter total %d, want 3", page.Total)
	}

	rec = doRequest(t, handler, http.MethodGet, "/api/FetchJobRuns?job_id="+job.ID.String()+"&offset=10", withCookie(adminCookieToken))
	assertStatus(t, rec, http.StatusOK)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"runs":[],"total":3}` {
		t.Errorf("offset past the end body %q, want runs [] with total 3", got)
	}

	for _, bad := range []string{
		"/api/FetchJobRuns?job_id=nope",
		"/api/FetchJobRuns?status=flying",
		"/api/FetchJobRuns?limit=0",
		"/api/FetchJobRuns?limit=201",
		"/api/FetchJobRuns?offset=-1",
		"/api/FetchJobRuns?limit=abc",
	} {
		rec := doRequest(t, handler, http.MethodGet, bad, withCookie(adminCookieToken))
		assertStatus(t, rec, http.StatusUnprocessableEntity)
	}
}
