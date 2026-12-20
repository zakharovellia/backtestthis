package market

import (
	"sort"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/timeframe"
)

// Interval steps of the intervals the DB does not store: they aggregate
// from stored 1min bars on the UTC grid.
var derivedSteps = map[string]time.Duration{
	"3min":  3 * time.Minute,
	"5min":  5 * time.Minute,
	"15min": 15 * time.Minute,
	"30min": 30 * time.Minute,
	"1h":    time.Hour,
	"2h":    2 * time.Hour,
	"4h":    4 * time.Hour,
}

// Intervals lists every interval FetchQuotes accepts, in API order.
var Intervals = []string{
	string(timeframe.Minute), "3min", "5min", "15min", "30min", "1h", "2h", "4h", string(timeframe.Daily),
}

// KnownInterval reports whether the API accepts the interval.
func KnownInterval(interval string) bool {
	switch interval {
	case string(timeframe.Minute), string(timeframe.Daily):
		return true
	}
	_, ok := derivedSteps[interval]
	return ok
}

// IntervalStep is the bucket width of a derived interval.
func IntervalStep(interval string) (time.Duration, bool) {
	step, ok := derivedSteps[interval]
	return step, ok
}

// Aggregate folds 1min bars into step-wide buckets on the UTC grid:
// bucket = ts - ts mod step in epoch seconds. The bucket opens with the
// first bar's open, takes the extreme high and low, closes with the last
// bar's close, and sums the volume. The result is ascending and holds one
// bar per bucket.
func Aggregate(bars []Bar, step time.Duration) []Bar {
	if len(bars) == 0 || step <= 0 {
		return []Bar{}
	}
	ordered := make([]Bar, len(bars))
	copy(ordered, bars)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Datetime.Before(ordered[j].Datetime) })

	type fold struct {
		bar Bar
	}
	buckets := map[time.Time]*fold{}
	for _, bar := range ordered {
		bucket := bucketOf(bar.Datetime, step)
		f, ok := buckets[bucket]
		if !ok {
			copied := bar
			copied.Datetime = bucket
			buckets[bucket] = &fold{bar: copied}
			continue
		}
		if bar.High > f.bar.High {
			f.bar.High = bar.High
		}
		if bar.Low < f.bar.Low {
			f.bar.Low = bar.Low
		}
		f.bar.Close = bar.Close
		f.bar.Volume += bar.Volume
	}
	out := make([]Bar, 0, len(buckets))
	for _, f := range buckets {
		out = append(out, f.bar)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Datetime.Before(out[j].Datetime) })
	return out
}

// bucketOf floors a timestamp onto the UTC grid of step.
func bucketOf(ts time.Time, step time.Duration) time.Time {
	unix := ts.Unix()
	seconds := int64(step / time.Second)
	return time.Unix(unix-unix%seconds, 0).UTC()
}
