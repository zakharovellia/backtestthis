package market

import "time"

// SessionWindow is one trading window as local times of day. An end at or
// before the start crosses midnight into the next calendar date.
type SessionWindow struct {
	Start time.Duration
	End   time.Duration
}

// SpecialDay is the merged view of one date's special_sessions rows: the
// closed flags merge by OR and every row with both times set donates a
// window.
type SpecialDay struct {
	Closed  bool
	Windows []SessionWindow
}

// Holiday is one market_holidays row.
type Holiday struct {
	Name *string
}

// ExchangeCalendar is one exchange's schedule: its timezone, the weekly
// grid keyed by ISO weekday, and the date-keyed overrides. A nil Location
// marks an exchange unknown to the catalog, which is always closed.
type ExchangeCalendar struct {
	Code     string
	Location *time.Location
	Is24x7   bool
	Grid     map[int][]SessionWindow
	Specials map[string]SpecialDay
	Holidays map[string]Holiday
}

// Hours computes the trading hours of one calendar date, evaluated in the
// exchange timezone. A round-the-clock exchange always opens on the UTC
// day; otherwise the date's own windows count, plus the windows of the
// previous date that cross midnight and end on this date. A holiday beats
// a special day, a special day beats the weekly grid, and a closed day
// donates no windows of its own.
func (c ExchangeCalendar) Hours(date string) TradingHours {
	hours := TradingHours{
		Exchange:         c.Code,
		ExchangeTimezone: locationName(c.Location),
	}
	if c.Is24x7 {
		start := dayStart(date, time.UTC)
		end := start.Add(24*time.Hour - time.Second)
		hours.TradingStartUTC = &start
		hours.TradingEndUTC = &end
		hours.SessionsCount = 1
		hours.IsTradingDay = true
		return hours
	}
	if c.Location == nil {
		return hours
	}

	day := dayStart(date, c.Location)
	windows, closed := c.dayWindows(day)
	var attributed []windowSpan
	if !closed {
		for _, w := range windows {
			if w.End > w.Start {
				attributed = append(attributed, windowSpan{
					start: atDuration(day, w.Start),
					end:   atDuration(day, w.End),
				})
			}
		}
	}
	previous := day.AddDate(0, 0, -1)
	previousWindows, previousClosed := c.dayWindows(previous)
	if !previousClosed {
		for _, w := range previousWindows {
			if w.End <= w.Start {
				attributed = append(attributed, windowSpan{
					start: atDuration(previous, w.Start),
					end:   atDuration(day, w.End),
				})
			}
		}
	}

	if len(attributed) > 0 {
		start, end := attributed[0].start, attributed[0].end
		for _, w := range attributed[1:] {
			if w.start.Before(start) {
				start = w.start
			}
			if w.end.After(end) {
				end = w.end
			}
		}
		hours.TradingStartUTC = ptr(start.UTC())
		hours.TradingEndUTC = ptr(end.UTC())
		hours.SessionsCount = len(attributed)
		hours.IsTradingDay = true
	}
	if holiday, ok := c.Holidays[date]; ok {
		hours.IsHoliday = true
		hours.HolidayName = holiday.Name
	}
	return hours
}

// windowSpan is one window in absolute time.
type windowSpan struct {
	start time.Time
	end   time.Time
}

// dayWindows picks the schedule of one local date: a holiday closes it, a
// special day overrides the weekly grid, otherwise the grid of the date's
// ISO weekday applies.
func (c ExchangeCalendar) dayWindows(day time.Time) ([]SessionWindow, bool) {
	key := day.Format(dateLayout)
	if _, holiday := c.Holidays[key]; holiday {
		return nil, true
	}
	if special, ok := c.Specials[key]; ok {
		return special.Windows, special.Closed
	}
	return c.Grid[isoWeekday(day)], false
}

// locationName names a possibly nil location.
func locationName(loc *time.Location) string {
	if loc == nil {
		return ""
	}
	return loc.String()
}

// dayStart parses YYYY-MM-DD as midnight in loc.
func dayStart(date string, loc *time.Location) time.Time {
	day, _ := time.ParseInLocation(dateLayout, date, loc)
	return day
}

// atDuration is the instant of a local times-of-day on day.
func atDuration(day time.Time, d time.Duration) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location()).Add(d)
}

// isoWeekday numbers weekdays ISO style: Monday 1, Sunday 7.
func isoWeekday(day time.Time) int {
	return (int(day.Weekday())+6)%7 + 1
}

const dateLayout = "2006-01-02"

func ptr[T any](v T) *T { return &v }
