package scheduler

import (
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
// the last run or now when nothing ran yet, once at run_at itself.
func ComputeNextRun(kind string, cronExpr, timezone *string, intervalSeconds *int, runAt, lastRun, now *time.Time) (*time.Time, error) {
	switch kind {
	case KindCron:
		schedule, err := cronParser.Parse("CRON_TZ=" + *timezone + " " + *cronExpr)
		if err != nil {
			return nil, fmt.Errorf("parse cron expression: %w", err)
		}
		next := schedule.Next(*now)
		return &next, nil
	case KindInterval:
		base := *now
		if lastRun != nil {
			base = *lastRun
		}
		next := base.Add(time.Duration(*intervalSeconds) * time.Second)
		return &next, nil
	case KindOnce:
		next := *runAt
		return &next, nil
	default:
		return nil, fmt.Errorf("unknown schedule kind %q", kind)
	}
}
