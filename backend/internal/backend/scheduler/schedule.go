package scheduler

import (
	"errors"
	"fmt"
	"time"

	// Embedded IANA zone database: runtime containers ship no zoneinfo, and
	// cron schedules resolve through time.LoadLocation.
	_ "time/tzdata"

	"github.com/robfig/cron/v3"
)

// cronParser reads 6-field cron expressions with seconds. Descriptors like
// @daily are out of contract: schedules are 6 fields plus a timezone field.
var cronParser = cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// ComputeNextRun derives next_run_at from a validated schedule: cron fires
// on its grid in the job timezone, interval at base + interval with base at
// the last run or now when nothing ran yet, once at run_at itself. A missing
// field of the chosen kind is an error, never a nil dereference: callers
// build these from partially filled requests.
func ComputeNextRun(kind string, cronExpr, timezone *string, intervalSeconds *int, runAt, lastRun, now *time.Time) (*time.Time, error) {
	if now == nil {
		return nil, errors.New("now is required")
	}
	switch kind {
	case KindCron:
		if cronExpr == nil {
			return nil, errors.New("cron expression is required")
		}
		if timezone == nil {
			return nil, errors.New("timezone is required")
		}
		schedule, err := cronParser.Parse("CRON_TZ=" + *timezone + " " + *cronExpr)
		if err != nil {
			return nil, fmt.Errorf("parse cron expression: %w", err)
		}
		next := schedule.Next(*now)
		return &next, nil
	case KindInterval:
		if intervalSeconds == nil {
			return nil, errors.New("interval seconds are required")
		}
		base := *now
		if lastRun != nil {
			base = *lastRun
		}
		next := base.Add(time.Duration(*intervalSeconds) * time.Second)
		return &next, nil
	case KindOnce:
		if runAt == nil {
			return nil, errors.New("run_at is required")
		}
		next := *runAt
		return &next, nil
	default:
		return nil, fmt.Errorf("unknown schedule kind %q", kind)
	}
}

// nextScheduleAfter computes the next_run_at of a job whose slot is being
// handled and reports whether that slot fires at all, plus whether the job
// stays enabled. A once job has no next slot and is disabled.
//
// Firing is capped at one run per sweep: whatever the policy, the next slot
// lands strictly after now, so a long gap cannot produce a burst of runs.
// The policy decides whether a gap of more than one slot still fires the one
// catch-up run: run_once does, skip drops it.
func nextScheduleAfter(job *Job, now time.Time) (next *time.Time, fire, enabled bool, err error) {
	if job.ScheduleKind == KindOnce {
		return nil, true, false, nil
	}
	from := now
	next, err = ComputeNextRun(job.ScheduleKind, job.CronExpr, job.Timezone, job.IntervalSeconds, job.RunAt, nil, &from)
	if err != nil {
		return nil, false, true, fmt.Errorf("reschedule %s: %w", job.Name, err)
	}
	fire = true
	if job.MisfirePolicy == MisfireSkip && job.NextRunAt != nil {
		// The slot right after the missed one: when it is already in the past,
		// more than one slot was missed and skip drops the whole window.
		afterMissed, err := ComputeNextRun(job.ScheduleKind, job.CronExpr, job.Timezone,
			job.IntervalSeconds, job.RunAt, job.NextRunAt, &from)
		if err == nil && afterMissed != nil && !afterMissed.After(now) {
			fire = false
		}
	}
	return next, fire, true, nil
}
