// Package timeframe names the intervals the quote store persists and the
// step each one covers.
package timeframe

import "time"

// Timeframe is an interval the quote store keeps as its own bars rather than
// aggregating from another.
type Timeframe string

const (
	// Minute is the minute bar interval, shared by every exchange.
	Minute Timeframe = "1min"
	// Daily is the daily bar interval each exchange stamps in its own day.
	Daily Timeframe = "1D"
)

// Stored lists every persisted timeframe, finest first.
var Stored = []Timeframe{Minute, Daily}

// Step is the wall-clock width one bar of the timeframe covers.
func (t Timeframe) Step() time.Duration {
	if t == Daily {
		return 24 * time.Hour
	}
	return time.Minute
}
