package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Service errors separate the outcomes callers branch on from
// infrastructure failures, which always answer 503.
var (
	ErrNotFound      = errors.New("job not found")
	ErrStaleUpdate   = errors.New("stale update")
	ErrDuplicateName = errors.New("duplicate job name")
	ErrSystemJob     = errors.New("system job edit requires allow_system")
	ErrJobTypeChange = errors.New("job type change")
	ErrActiveRun     = errors.New("job already has an active run")
)

// ValidationError carries a Russian 422 detail.
type ValidationError struct{ Detail string }

// Error returns the detail message.
func (e *ValidationError) Error() string { return e.Detail }

// Service owns the scheduler business rules between HTTP and the store.
type Service struct {
	store Store
}

// NewService wires the service over its store.
func NewService(store Store) *Service {
	return &Service{store: store}
}

// JobTypes returns the registry sorted by code.
func (s *Service) JobTypes() []JobType {
	return JobTypes()
}

// Jobs lists non-deleted jobs, system first, then by lower(name), each with
// its last run when one exists.
func (s *Service) Jobs(ctx context.Context) ([]Job, error) {
	return s.store.ListJobs(ctx)
}

// CreateJob validates the body and inserts the job with next_run_at
// computed from the schedule.
func (s *Service) CreateJob(ctx context.Context, in CreateInput) (Job, error) {
	job := in.job()
	if err := job.validateAndCompute(time.Now().UTC(), true); err != nil {
		return Job{}, err
	}
	return s.store.InsertJob(ctx, job)
}

// UpdateJob merges a partial body into the stored job, revalidates it, and
// writes it back under an optimistic lock on the client's updated_at.
func (s *Service) UpdateJob(ctx context.Context, id uuid.UUID, expectedUpdatedAt time.Time, allowSystem bool, in UpdateInput) (Job, error) {
	job, err := s.store.GetJob(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if job.IsSystem && !allowSystem {
		return Job{}, ErrSystemJob
	}
	if v, ok := valueIfSet(in.JobType); ok && v != job.JobType {
		return Job{}, ErrJobTypeChange
	}
	if v, ok := valueIfSet(in.ScheduleKind); ok && v != job.ScheduleKind {
		job.ScheduleKind = v
		job.CronExpr, job.Timezone, job.IntervalSeconds, job.RunAt = nil, nil, nil, nil
	}
	if v, ok := valueIfSet(in.Name); ok {
		job.Name = strings.TrimSpace(v)
	}
	if v, ok := valueIfSet(in.Description); ok {
		job.Description = strings.TrimSpace(v)
	}
	switch job.ScheduleKind {
	case KindCron:
		setOptional(in.CronExpr, &job.CronExpr)
		setOptional(in.Timezone, &job.Timezone)
	case KindInterval:
		setOptional(in.IntervalSeconds, &job.IntervalSeconds)
	case KindOnce:
		setOptional(in.RunAt, &job.RunAt)
	}
	setRunAt := in.RunAt.Provided() && !in.RunAt.IsNull()
	if v, ok := valueIfSet(in.OverlapPolicy); ok {
		job.OverlapPolicy = v
	}
	if v, ok := valueIfSet(in.MisfirePolicy); ok {
		job.MisfirePolicy = v
	}
	if v, ok := valueIfSet(in.Params); ok {
		job.Params = v
	}
	if v, ok := valueIfSet(in.Enabled); ok {
		job.Enabled = v
	}
	if err := job.validateAndCompute(time.Now().UTC(), setRunAt); err != nil {
		return Job{}, err
	}
	return s.store.UpdateJob(ctx, job, expectedUpdatedAt)
}

// DeleteJob soft-deletes a job and cancels its active runs. Missing and
// already deleted jobs delete as no-ops.
func (s *Service) DeleteJob(ctx context.Context, id uuid.UUID) error {
	return s.store.DeleteJob(ctx, id)
}

// RunNow inserts a pending manual run unless the job forbids overlap and an
// active run exists.
func (s *Service) RunNow(ctx context.Context, id uuid.UUID) (Run, error) {
	job, err := s.store.GetJob(ctx, id)
	if err != nil {
		return Run{}, err
	}
	now := time.Now().UTC()
	return s.store.InsertRun(ctx, Run{
		JobID:        id,
		Status:       RunPending,
		Trigger:      TriggerManual,
		Attempt:      1,
		ScheduledFor: &now,
	}, job.OverlapPolicy == PolicyForbid)
}

// Runs lists job runs with a total count over the filter.
func (s *Service) Runs(ctx context.Context, filter RunsFilter) ([]Run, int, error) {
	return s.store.ListRuns(ctx, filter)
}

// SeedSystemJobs inserts the pinned system job of every registered type
// once, leaving existing names untouched.
func (s *Service) SeedSystemJobs(ctx context.Context) error {
	now := time.Now().UTC()
	jobs := make([]Job, 0, len(JobTypes()))
	for _, t := range JobTypes() {
		job := Job{
			Name:          t.Code,
			JobType:       t.Code,
			Enabled:       true,
			IsSystem:      true,
			ScheduleKind:  t.systemSchedule.Kind,
			OverlapPolicy: PolicyForbid,
			MisfirePolicy: t.DefaultMisfirePolicy,
			Params:        t.DefaultParams,
		}
		switch t.systemSchedule.Kind {
		case KindCron:
			expr, tz := t.systemSchedule.CronExpr, t.systemSchedule.Timezone
			job.CronExpr, job.Timezone = &expr, &tz
		case KindInterval:
			seconds := t.systemSchedule.IntervalSeconds
			job.IntervalSeconds = &seconds
		}
		if err := job.validateAndCompute(now, true); err != nil {
			return fmt.Errorf("seed %s: %w", t.Code, err)
		}
		jobs = append(jobs, job)
	}
	return s.store.SeedSystemJobs(ctx, jobs)
}

// validateAndCompute checks the job against its registry type, fills the
// type-pinned limits, and computes next_run_at. The once schedule demands a
// future run_at only when setRunAt says a run_at is being set: the spec pins
// the future constraint to creation, so stored past run_at values keep
// expired once jobs editable.
func (j *Job) validateAndCompute(now time.Time, setRunAt bool) error {
	if n := utf8.RuneCountInString(j.Name); n < 1 || n > 120 {
		return &ValidationError{"Имя задания должно быть от 1 до 120 символов после обрезки пробелов"}
	}
	if n := utf8.RuneCountInString(j.Description); n > 200 {
		return &ValidationError{"Описание задания не может превышать 200 символов"}
	}
	t, ok := JobTypeByCode(j.JobType)
	if !ok {
		return &ValidationError{"Неизвестный тип задания: " + j.JobType}
	}
	switch j.ScheduleKind {
	case KindCron:
		expr := strings.TrimSpace(derefString(j.CronExpr))
		if expr == "" {
			return &ValidationError{"Не указано cron-выражение"}
		}
		if strings.HasPrefix(expr, "TZ=") || strings.HasPrefix(expr, "CRON_TZ=") {
			return &ValidationError{"Часовой пояс задаётся полем timezone, а не в cron-выражении"}
		}
		if _, err := cronParser.Parse(expr); err != nil {
			return &ValidationError{fmt.Sprintf("Некорректное cron-выражение: %v", err)}
		}
		j.CronExpr = &expr
		tz := strings.TrimSpace(derefString(j.Timezone))
		if tz == "" {
			tz = DefaultTimezone
		}
		if _, err := time.LoadLocation(tz); err != nil {
			return &ValidationError{"Неизвестный часовой пояс: " + tz}
		}
		j.Timezone = &tz
	case KindInterval:
		if j.IntervalSeconds == nil {
			return &ValidationError{"Не указан интервал запуска"}
		}
		if *j.IntervalSeconds < t.MinIntervalSeconds {
			return &ValidationError{fmt.Sprintf(
				"Интервал запуска меньше минимального для типа %s (%d с)", t.Code, t.MinIntervalSeconds)}
		}
	case KindOnce:
		if j.RunAt == nil {
			return &ValidationError{"Не указано время запуска run_at"}
		}
		if setRunAt && !j.RunAt.After(now) {
			return &ValidationError{"Время запуска run_at должно быть в будущем"}
		}
	default:
		return &ValidationError{"Неизвестный вид расписания: " + j.ScheduleKind}
	}
	j.TimeoutSeconds = t.TimeoutSeconds
	j.MaxAttempts = t.MaxAttempts
	if j.OverlapPolicy == "" {
		return &ValidationError{"Не указана политика пересечения запусков"}
	}
	if j.OverlapPolicy != PolicyForbid && j.OverlapPolicy != PolicyAllow {
		return &ValidationError{"Неизвестная политика пересечения запусков: " + j.OverlapPolicy}
	}
	if j.MisfirePolicy == "" {
		return &ValidationError{"Не указана политика пропуска запусков"}
	}
	if j.MisfirePolicy != MisfireSkip && j.MisfirePolicy != MisfireRunOnce {
		return &ValidationError{"Неизвестная политика пропуска запусков: " + j.MisfirePolicy}
	}
	if len(j.Params) == 0 {
		j.Params = t.DefaultParams
	}
	if err := t.ValidateParams(j.Params); err != nil {
		return &ValidationError{"Некорректные параметры задания: " + err.Error()}
	}
	next, err := ComputeNextRun(j.ScheduleKind, j.CronExpr, j.Timezone, j.IntervalSeconds, j.RunAt, j.LastRunAt, &now)
	if err != nil {
		return err
	}
	j.NextRunAt = next
	return nil
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
