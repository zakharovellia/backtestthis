// Package scheduler implements the job type registry, schedule math, the
// scheduler store, and the scheduler HTTP API.
package scheduler

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Schedule kinds, overlap and misfire policies, run statuses, run triggers,
// the service token scope that unlocks the API, and the timezone cron
// schedules default to.
const (
	KindCron     = "cron"
	KindInterval = "interval"
	KindOnce     = "once"

	PolicyForbid = "forbid"
	PolicyAllow  = "allow"

	MisfireSkip    = "skip"
	MisfireRunOnce = "run_once"

	RunPending   = "pending"
	RunRunning   = "running"
	RunSuccess   = "success"
	RunError     = "error"
	RunTimeout   = "timeout"
	RunCancelled = "cancelled"

	TriggerSchedule = "schedule"
	TriggerManual   = "manual"
	// TriggerContinue marks a run the executor queued itself because the
	// finished run left its checkpoint unfinished: the continuation resumes
	// the resumable job without an admin pressing Run again.
	TriggerContinue = "continue"

	ScopeJobs       = "jobs"
	DefaultTimezone = "Europe/Moscow"
)

// Job is a row of backtestthis.scheduled_jobs. LastRun is a read-model
// field: the store fills it only when listing jobs.
type Job struct {
	ID              uuid.UUID
	Name            string
	Description     string
	JobType         string
	Enabled         bool
	IsSystem        bool
	ScheduleKind    string
	CronExpr        *string
	Timezone        *string
	IntervalSeconds *int
	RunAt           *time.Time
	OverlapPolicy   string
	MisfirePolicy   string
	TimeoutSeconds  int
	MaxAttempts     int
	Params          json.RawMessage
	NextRunAt       *time.Time
	LastRunAt       *time.Time
	DeletedAt       *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
	LastRun         *Run
}

// Run is a row of backtestthis.job_runs. Progress, Checkpoint and
// ErrorDetails are written by the executor: progress carries the live
// counters, checkpoint the cursor that lets a resumed run skip work already
// done, error_details the structured failure beside the single-line error.
// WorkerID, HeartbeatAt and LeaseUntil describe which executor holds the
// run and until when, so a crashed executor's run is recovered by another.
type Run struct {
	ID           uuid.UUID
	JobID        uuid.UUID
	Status       string
	Trigger      string
	Attempt      int
	ScheduledFor *time.Time
	StartedAt    *time.Time
	FinishedAt   *time.Time
	Error        *string
	Result       json.RawMessage
	Progress     json.RawMessage
	Checkpoint   json.RawMessage
	ErrorDetails json.RawMessage
	WorkerID     *string
	HeartbeatAt  *time.Time
	LeaseUntil   *time.Time
	CreatedAt    time.Time
}

// RunsFilter narrows a ListRuns query.
type RunsFilter struct {
	JobID  *uuid.UUID
	Status *string
	Limit  int
	Offset int
}

// Optional carries one JSON field's three states: absent, null, or a value.
// Absence leaves the stored value untouched; null clears a nullable
// schedule field; elsewhere null means absent.
type Optional[T any] struct {
	value   T
	present bool
	null    bool
}

// UnmarshalJSON records presence and nullness before decoding the value.
func (o *Optional[T]) UnmarshalJSON(data []byte) error {
	o.present = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.null = true
		return nil
	}
	return json.Unmarshal(data, &o.value)
}

// Provided reports whether the field arrived in the payload.
func (o Optional[T]) Provided() bool { return o.present }

// IsNull reports whether the field arrived as null.
func (o Optional[T]) IsNull() bool { return o.null }

// Value returns the decoded field value.
func (o Optional[T]) Value() T { return o.value }

// setOptional applies one Optional field to a nullable destination: null
// clears, a value overwrites, absence leaves the destination untouched.
func setOptional[T any](o Optional[T], dst **T) {
	if !o.Provided() {
		return
	}
	if o.IsNull() {
		*dst = nil
		return
	}
	v := o.Value()
	*dst = &v
}

// valueIfSet returns the field value when it arrived as a non-null value.
func valueIfSet[T any](o Optional[T]) (T, bool) {
	if o.Provided() && !o.IsNull() {
		return o.Value(), true
	}
	var zero T
	return zero, false
}

// CreateInput is the body of POST /api/CreateJob. timeout_seconds and
// max_attempts are not fields: the registry pins them per job type.
type CreateInput struct {
	Name            string                    `json:"name"`
	Description     Optional[string]          `json:"description" presence:"optional"`
	JobType         string                    `json:"job_type"`
	ScheduleKind    string                    `json:"schedule_kind"`
	CronExpr        Optional[string]          `json:"cron_expr" presence:"optional"`
	Timezone        Optional[string]          `json:"timezone" presence:"optional"`
	IntervalSeconds Optional[int]             `json:"interval_seconds" presence:"optional"`
	RunAt           Optional[time.Time]       `json:"run_at" presence:"optional"`
	OverlapPolicy   Optional[string]          `json:"overlap_policy" presence:"optional"`
	MisfirePolicy   Optional[string]          `json:"misfire_policy" presence:"optional"`
	Params          Optional[json.RawMessage] `json:"params" presence:"optional"`
	Enabled         Optional[bool]            `json:"enabled" presence:"optional"`
}

// UpdateInput carries the partial-update fields of PUT /api/UpdateJob.
type UpdateInput struct {
	Name            Optional[string]          `json:"name" presence:"optional"`
	Description     Optional[string]          `json:"description" presence:"optional"`
	JobType         Optional[string]          `json:"job_type" presence:"optional"`
	ScheduleKind    Optional[string]          `json:"schedule_kind" presence:"optional"`
	CronExpr        Optional[string]          `json:"cron_expr" presence:"optional"`
	Timezone        Optional[string]          `json:"timezone" presence:"optional"`
	IntervalSeconds Optional[int]             `json:"interval_seconds" presence:"optional"`
	RunAt           Optional[time.Time]       `json:"run_at" presence:"optional"`
	OverlapPolicy   Optional[string]          `json:"overlap_policy" presence:"optional"`
	MisfirePolicy   Optional[string]          `json:"misfire_policy" presence:"optional"`
	Params          Optional[json.RawMessage] `json:"params" presence:"optional"`
	Enabled         Optional[bool]            `json:"enabled" presence:"optional"`
}

// job projects a create body onto a Job with defaults for absent fields.
// Only the schedule fields of the requested kind apply; the rest are
// ignored, matching the update semantics.
func (in CreateInput) job() Job {
	job := Job{
		Name:          strings.TrimSpace(in.Name),
		JobType:       in.JobType,
		ScheduleKind:  in.ScheduleKind,
		Enabled:       true,
		OverlapPolicy: PolicyForbid,
	}
	if v, ok := valueIfSet(in.Description); ok {
		job.Description = strings.TrimSpace(v)
	}
	switch in.ScheduleKind {
	case KindCron:
		setOptional(in.CronExpr, &job.CronExpr)
		setOptional(in.Timezone, &job.Timezone)
	case KindInterval:
		setOptional(in.IntervalSeconds, &job.IntervalSeconds)
	case KindOnce:
		setOptional(in.RunAt, &job.RunAt)
	}
	if v, ok := valueIfSet(in.OverlapPolicy); ok {
		job.OverlapPolicy = v
	}
	if t, ok := JobTypeByCode(in.JobType); ok {
		job.MisfirePolicy = t.DefaultMisfirePolicy
	}
	if v, ok := valueIfSet(in.MisfirePolicy); ok {
		job.MisfirePolicy = v
	}
	if v, ok := valueIfSet(in.Enabled); ok {
		job.Enabled = v
	}
	if v, ok := valueIfSet(in.Params); ok {
		job.Params = v
	}
	return job
}
