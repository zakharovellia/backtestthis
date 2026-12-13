package scheduler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/web"
)

// Handlers serve the scheduler endpoints.
type Handlers struct {
	Svc *Service
}

// paramsSchemaView renders a type's parameter declarations as the object
// the dashboard parses: {"fields":[{"key","type","required"}]}. The
// fields array stays an array even when a type declares none.
type paramsSchemaView struct {
	Fields []ParamField `json:"fields"`
}

// TypeView is the JSON shape of a registered job type. Maintenance marks the
// types the maintenance container executes.
type TypeView struct {
	Type               string           `json:"type"`
	Title              string           `json:"title"`
	Description        string           `json:"description"`
	ParamsSchema       paramsSchemaView `json:"params_schema"`
	DefaultParams      json.RawMessage  `json:"default_params"`
	MinIntervalSeconds int              `json:"min_interval_seconds"`
	TimeoutSeconds     int              `json:"timeout_seconds"`
	MaxAttempts        int              `json:"max_attempts"`
	Maintenance        bool             `json:"maintenance"`
}

// RunView is the JSON shape of a job run. Progress, checkpoint, and
// error_details are written by the executor; worker_id, heartbeat_at and
// lease_until show which executor owns a running run and until when.
type RunView struct {
	ID           uuid.UUID       `json:"id"`
	JobID        uuid.UUID       `json:"job_id"`
	Status       string          `json:"status"`
	Trigger      string          `json:"trigger"`
	Attempt      int             `json:"attempt"`
	ScheduledFor *web.Timestamp  `json:"scheduled_for"`
	StartedAt    *web.Timestamp  `json:"started_at"`
	FinishedAt   *web.Timestamp  `json:"finished_at"`
	Error        *string         `json:"error"`
	ErrorDetails json.RawMessage `json:"error_details"`
	Result       json.RawMessage `json:"result"`
	Progress     json.RawMessage `json:"progress"`
	Checkpoint   json.RawMessage `json:"checkpoint"`
	WorkerID     *string         `json:"worker_id"`
	HeartbeatAt  *web.Timestamp  `json:"heartbeat_at"`
	LeaseUntil   *web.Timestamp  `json:"lease_until"`
	CreatedAt    web.Timestamp   `json:"created_at"`
}

// JobView is the JSON shape of a scheduled job.
type JobView struct {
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
	RunAt           *web.Timestamp  `json:"run_at"`
	OverlapPolicy   string          `json:"overlap_policy"`
	MisfirePolicy   string          `json:"misfire_policy"`
	TimeoutSeconds  int             `json:"timeout_seconds"`
	MaxAttempts     int             `json:"max_attempts"`
	Params          json.RawMessage `json:"params"`
	NextRunAt       *web.Timestamp  `json:"next_run_at"`
	LastRunAt       *web.Timestamp  `json:"last_run_at"`
	CreatedAt       web.Timestamp   `json:"created_at"`
	UpdatedAt       web.Timestamp   `json:"updated_at"`
	LastRun         *RunView        `json:"last_run"`
}

type typesView struct {
	Types []TypeView `json:"types"`
}

type jobsView struct {
	Jobs       []JobView `json:"jobs"`
	SystemJobs []JobView `json:"system_jobs"`
}

type runsView struct {
	Runs  []RunView `json:"runs"`
	Total int       `json:"total"`
}

// runNowView is the JSON shape of POST /api/RunJobNow: the job, the run it
// started, and that run's status. The executor picks the run up when it
// receives the wake-up signal the same call publishes.
type runNowView struct {
	ID     uuid.UUID `json:"id"`
	RunID  uuid.UUID `json:"run_id"`
	Status string    `json:"status"`
}

type idRequest struct {
	ID uuid.UUID `json:"id"`
}

type setEnabledRequest struct {
	ID      uuid.UUID `json:"id"`
	Enabled bool      `json:"enabled"`
}

type updateJobRequest struct {
	ID          uuid.UUID `json:"id"`
	UpdatedAt   time.Time `json:"updated_at"`
	AllowSystem *bool     `json:"allow_system" presence:"optional"`

	UpdateInput
}

// RequireAccess passes only admin sessions and service tokens with the
// jobs scope.
func RequireAccess(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := auth.ActorFromContext(r.Context())
		if !ok {
			forbidden(w)
			return
		}
		switch actor.Kind {
		case auth.KindSession:
			if actor.User == nil || actor.User.Role != "admin" {
				forbidden(w)
				return
			}
		case auth.KindService:
			if !slices.Contains(actor.Scopes, ScopeJobs) {
				forbidden(w)
				return
			}
		default:
			forbidden(w)
			return
		}
		next(w, r)
	}
}

// FetchJobTypes lists the job type registry.
func (h *Handlers) FetchJobTypes(w http.ResponseWriter, r *http.Request) {
	views := make([]TypeView, 0, len(h.Svc.JobTypes()))
	for _, t := range h.Svc.JobTypes() {
		views = append(views, TypeView{
			Type:               t.Code,
			Title:              t.Title,
			Description:        t.Description,
			ParamsSchema:       paramsSchemaView{Fields: append([]ParamField{}, t.ParamsSchema...)},
			DefaultParams:      t.DefaultParams,
			MinIntervalSeconds: t.MinIntervalSeconds,
			TimeoutSeconds:     t.TimeoutSeconds,
			MaxAttempts:        t.MaxAttempts,
			Maintenance:        t.Maintenance,
		})
	}
	web.WriteJSON(w, http.StatusOK, typesView{Types: views})
}

// FetchJobs lists user jobs and system jobs, each with its last run.
func (h *Handlers) FetchJobs(w http.ResponseWriter, r *http.Request) {
	jobs, err := h.Svc.Jobs(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	resp := jobsView{Jobs: []JobView{}, SystemJobs: []JobView{}}
	for _, job := range jobs {
		if job.IsSystem {
			resp.SystemJobs = append(resp.SystemJobs, jobViewFrom(job))
		} else {
			resp.Jobs = append(resp.Jobs, jobViewFrom(job))
		}
	}
	web.WriteJSON(w, http.StatusOK, resp)
}

// CreateJob creates a job.
func (h *Handlers) CreateJob(w http.ResponseWriter, r *http.Request) {
	var in CreateInput
	if !web.ReadJSON(w, r, &in) {
		return
	}
	job, err := h.Svc.CreateJob(r.Context(), in)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, jobViewFrom(job))
}

// UpdateJob partially updates a job.
func (h *Handlers) UpdateJob(w http.ResponseWriter, r *http.Request) {
	var req updateJobRequest
	if !web.ReadJSON(w, r, &req) {
		return
	}
	allowSystem := req.AllowSystem != nil && *req.AllowSystem
	job, err := h.Svc.UpdateJob(r.Context(), req.ID, req.UpdatedAt, allowSystem, req.UpdateInput)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, jobViewFrom(job))
}

// DeleteJob soft-deletes a job, always answering 204.
func (h *Handlers) DeleteJob(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if !web.ReadJSON(w, r, &req) {
		return
	}
	if err := h.Svc.DeleteJob(r.Context(), req.ID); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// RunJobNow starts a manual run.
func (h *Handlers) RunJobNow(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if !web.ReadJSON(w, r, &req) {
		return
	}
	run, err := h.Svc.RunNow(r.Context(), req.ID)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, runNowView{ID: req.ID, RunID: run.ID, Status: run.Status})
}

// SetJobEnabled pauses or resumes a job.
func (h *Handlers) SetJobEnabled(w http.ResponseWriter, r *http.Request) {
	var req setEnabledRequest
	if !web.ReadJSON(w, r, &req) {
		return
	}
	job, err := h.Svc.SetEnabled(r.Context(), req.ID, req.Enabled)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, jobViewFrom(job))
}

// CancelJobRun cancels a pending or running run.
func (h *Handlers) CancelJobRun(w http.ResponseWriter, r *http.Request) {
	var req idRequest
	if !web.ReadJSON(w, r, &req) {
		return
	}
	run, err := h.Svc.CancelRun(r.Context(), req.ID)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, runViewFrom(run))
}

// FetchRun answers one run's state, progress, checkpoint and error details.
// It reads the run by the ?id= query parameter, matching FetchJobRuns.
func (h *Handlers) FetchRun(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("id")
	id, err := uuid.Parse(raw)
	if err != nil {
		web.Error(w, http.StatusUnprocessableEntity, "Некорректный идентификатор прогона")
		return
	}
	run, err := h.Svc.Run(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	web.WriteJSON(w, http.StatusOK, runViewFrom(run))
}

// FetchJobRuns lists run history with a total count.
func (h *Handlers) FetchJobRuns(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filter := RunsFilter{Limit: 50}
	if raw := query.Get("job_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			web.Error(w, http.StatusUnprocessableEntity, "Некорректный идентификатор задания")
			return
		}
		filter.JobID = &id
	}
	if raw := query.Get("status"); raw != "" {
		if !validRunStatus(raw) {
			web.Error(w, http.StatusUnprocessableEntity, "Неизвестный статус прогона: "+raw)
			return
		}
		filter.Status = &raw
	}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 200 {
			web.Error(w, http.StatusUnprocessableEntity, "limit должен быть от 1 до 200")
			return
		}
		filter.Limit = limit
	}
	if raw := query.Get("offset"); raw != "" {
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 {
			web.Error(w, http.StatusUnprocessableEntity, "offset не может быть отрицательным")
			return
		}
		filter.Offset = offset
	}
	runs, total, err := h.Svc.Runs(r.Context(), filter)
	if err != nil {
		h.fail(w, err)
		return
	}
	views := make([]RunView, 0, len(runs))
	for _, run := range runs {
		views = append(views, runViewFrom(run))
	}
	web.WriteJSON(w, http.StatusOK, runsView{Runs: views, Total: total})
}

// fail renders service errors: validation as 422, domain outcomes as their
// status codes, everything else as an unavailable service.
func (h *Handlers) fail(w http.ResponseWriter, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		web.Error(w, http.StatusUnprocessableEntity, validation.Detail)
	case errors.Is(err, ErrNotFound):
		web.Error(w, http.StatusNotFound, "Задание не найдено")
	case errors.Is(err, ErrStaleUpdate):
		web.Error(w, http.StatusConflict, "Задание изменено другим запросом, обновите данные и повторите")
	case errors.Is(err, ErrDuplicateName):
		web.Error(w, http.StatusConflict, "Задание с таким именем уже существует")
	case errors.Is(err, ErrSystemJob):
		web.Error(w, http.StatusConflict, "Правка системного задания требует allow_system")
	case errors.Is(err, ErrJobTypeChange):
		web.Error(w, http.StatusConflict, "Нельзя менять тип задания")
	case errors.Is(err, ErrActiveRun):
		web.Error(w, http.StatusConflict, "У задания уже есть незавершённый запуск")
	case errors.Is(err, ErrRunNotFound):
		web.Error(w, http.StatusNotFound, "Прогон не найден")
	case errors.Is(err, ErrRunFinished):
		web.Error(w, http.StatusConflict, "Прогон уже завершён")
	default:
		slog.Error("scheduler request failed", "error", err)
		web.Error(w, http.StatusServiceUnavailable, "Сервис недоступен")
	}
}

func jobViewFrom(job Job) JobView {
	view := JobView{
		ID:              job.ID,
		Name:            job.Name,
		Description:     job.Description,
		JobType:         job.JobType,
		Enabled:         job.Enabled,
		IsSystem:        job.IsSystem,
		ScheduleKind:    job.ScheduleKind,
		CronExpr:        job.CronExpr,
		Timezone:        job.Timezone,
		IntervalSeconds: job.IntervalSeconds,
		RunAt:           timestampPtr(job.RunAt),
		OverlapPolicy:   job.OverlapPolicy,
		MisfirePolicy:   job.MisfirePolicy,
		TimeoutSeconds:  job.TimeoutSeconds,
		MaxAttempts:     job.MaxAttempts,
		Params:          job.Params,
		NextRunAt:       timestampPtr(job.NextRunAt),
		LastRunAt:       timestampPtr(job.LastRunAt),
		CreatedAt:       web.Timestamp(job.CreatedAt),
		UpdatedAt:       web.Timestamp(job.UpdatedAt),
	}
	if job.LastRun != nil {
		run := runViewFrom(*job.LastRun)
		view.LastRun = &run
	}
	return view
}

// rawOrEmpty renders a jsonb column that may be empty as the {} the
// dashboard parses.
func rawOrEmpty(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("{}")
	}
	return raw
}

func runViewFrom(run Run) RunView {
	return RunView{
		ID:           run.ID,
		JobID:        run.JobID,
		Status:       run.Status,
		Trigger:      run.Trigger,
		Attempt:      run.Attempt,
		ScheduledFor: timestampPtr(run.ScheduledFor),
		StartedAt:    timestampPtr(run.StartedAt),
		FinishedAt:   timestampPtr(run.FinishedAt),
		Error:        run.Error,
		ErrorDetails: rawOrEmpty(run.ErrorDetails),
		Result:       rawOrEmpty(run.Result),
		Progress:     rawOrEmpty(run.Progress),
		Checkpoint:   rawOrEmpty(run.Checkpoint),
		WorkerID:     run.WorkerID,
		HeartbeatAt:  timestampPtr(run.HeartbeatAt),
		LeaseUntil:   timestampPtr(run.LeaseUntil),
		CreatedAt:    web.Timestamp(run.CreatedAt),
	}
}

func timestampPtr(t *time.Time) *web.Timestamp {
	if t == nil {
		return nil
	}
	ts := web.Timestamp(*t)
	return &ts
}

func validRunStatus(status string) bool {
	switch status {
	case RunPending, RunRunning, RunSuccess, RunError, RunTimeout, RunCancelled:
		return true
	}
	return false
}

func forbidden(w http.ResponseWriter) {
	web.Error(w, http.StatusForbidden, "Доступ запрещён")
}
