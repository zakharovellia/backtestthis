package market_test

import (
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
)

// msk stands in for Europe/Moscow: UTC+3 all year, so expectations are
// stable without loading the tz database.
var msk = time.FixedZone("MSK", 3*3600)

func window(start, end string) market.SessionWindow {
	parse := func(value string) time.Duration {
		t, err := time.Parse("15:04", value)
		if err != nil {
			panic(err)
		}
		return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute
	}
	return market.SessionWindow{Start: parse(start), End: parse(end)}
}

func name(value string) *string { return &value }

// gridCalendar builds the MOEX shape the e2e seeds: weekdays 10:00-18:40
// local, a Saturday special, and a New Year holiday.
func gridCalendar() market.ExchangeCalendar {
	return market.ExchangeCalendar{
		Code:     "MOEX",
		Location: msk,
		Grid: map[int][]market.SessionWindow{
			1: {window("10:00", "18:40")},
			2: {window("10:00", "18:40")},
			3: {window("10:00", "18:40")},
			4: {window("10:00", "18:40")},
			5: {window("10:00", "18:40")},
		},
		Specials: map[string]market.SpecialDay{
			"2026-12-05": {Windows: []market.SessionWindow{window("10:00", "14:00")}},
		},
		Holidays: map[string]market.Holiday{
			"2026-12-31": {Name: name("Новый год")},
		},
	}
}

func assertHours(t *testing.T, got market.TradingHours, want market.TradingHours) {
	t.Helper()
	if (got.TradingStartUTC == nil) != (want.TradingStartUTC == nil) {
		t.Fatalf("start nil mismatch: got %v, want %v", got.TradingStartUTC, want.TradingStartUTC)
	}
	if got.TradingStartUTC != nil && !got.TradingStartUTC.Equal(*want.TradingStartUTC) {
		t.Errorf("start %s, want %s", got.TradingStartUTC.Format(time.RFC3339), want.TradingStartUTC.Format(time.RFC3339))
	}
	if got.TradingEndUTC != nil && !got.TradingEndUTC.Equal(*want.TradingEndUTC) {
		t.Errorf("end %s, want %s", got.TradingEndUTC.Format(time.RFC3339), want.TradingEndUTC.Format(time.RFC3339))
	}
	if got.SessionsCount != want.SessionsCount {
		t.Errorf("sessions_count %d, want %d", got.SessionsCount, want.SessionsCount)
	}
	if got.IsTradingDay != want.IsTradingDay {
		t.Errorf("is_trading_day %v, want %v", got.IsTradingDay, want.IsTradingDay)
	}
	if got.IsHoliday != want.IsHoliday {
		t.Errorf("is_holiday %v, want %v", got.IsHoliday, want.IsHoliday)
	}
	if (got.HolidayName == nil) != (want.HolidayName == nil) ||
		(got.HolidayName != nil && *got.HolidayName != *want.HolidayName) {
		t.Errorf("holiday_name %v, want %v", got.HolidayName, want.HolidayName)
	}
}

func utc(t *testing.T, value string) *time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return &parsed
}

func TestCalendarWeeklyGrid(t *testing.T) {
	// Friday 2026-12-04: 10:00-18:40 local is 07:00-15:40 UTC.
	assertHours(t, gridCalendar().Hours("2026-12-04"), market.TradingHours{
		TradingStartUTC:  utc(t, "2026-12-04T07:00:00Z"),
		TradingEndUTC:    utc(t, "2026-12-04T15:40:00Z"),
		Exchange:         "MOEX",
		ExchangeTimezone: "MSK",
		SessionsCount:    1,
		IsTradingDay:     true,
	})
}

func TestCalendarWeekendClosed(t *testing.T) {
	// Saturday 2026-12-12 has neither grid nor special session.
	assertHours(t, gridCalendar().Hours("2026-12-12"), market.TradingHours{
		Exchange:         "MOEX",
		ExchangeTimezone: "MSK",
	})
}

func TestCalendarSpecialOverridesGrid(t *testing.T) {
	// Saturday 2026-12-05 trades the special 10:00-14:00 local window.
	assertHours(t, gridCalendar().Hours("2026-12-05"), market.TradingHours{
		TradingStartUTC:  utc(t, "2026-12-05T07:00:00Z"),
		TradingEndUTC:    utc(t, "2026-12-05T11:00:00Z"),
		Exchange:         "MOEX",
		ExchangeTimezone: "MSK",
		SessionsCount:    1,
		IsTradingDay:     true,
	})
}

func TestCalendarHolidayBeatsSpecial(t *testing.T) {
	cal := gridCalendar()
	cal.Specials["2026-12-31"] = market.SpecialDay{Windows: []market.SessionWindow{window("10:00", "14:00")}}
	assertHours(t, cal.Hours("2026-12-31"), market.TradingHours{
		Exchange:         "MOEX",
		ExchangeTimezone: "MSK",
		IsHoliday:        true,
		HolidayName:      name("Новый год"),
	})
}

func TestCalendarClosedSpecialMergesByOR(t *testing.T) {
	// A closed special day stays closed even when a row donates windows.
	cal := gridCalendar()
	cal.Specials["2026-12-05"] = market.SpecialDay{
		Closed:  true,
		Windows: []market.SessionWindow{window("10:00", "14:00")},
	}
	assertHours(t, cal.Hours("2026-12-05"), market.TradingHours{
		Exchange:         "MOEX",
		ExchangeTimezone: "MSK",
	})
}

func TestCalendarSpecialWithoutTimes(t *testing.T) {
	// NULL start and end donate no window; the day is not closed either.
	cal := gridCalendar()
	cal.Specials["2026-12-05"] = market.SpecialDay{}
	assertHours(t, cal.Hours("2026-12-05"), market.TradingHours{
		Exchange:         "MOEX",
		ExchangeTimezone: "MSK",
	})
}

func TestCalendarUnknownExchangeClosed(t *testing.T) {
	assertHours(t, market.ExchangeCalendar{}.Hours("2026-12-04"), market.TradingHours{})
}

func TestCalendar24x7(t *testing.T) {
	cal := market.ExchangeCalendar{
		Code:     "CRYPTO",
		Location: time.UTC,
		Is24x7:   true,
		Holidays: map[string]market.Holiday{"2026-12-04": {Name: name("ignored")}},
	}
	assertHours(t, cal.Hours("2026-12-04"), market.TradingHours{
		TradingStartUTC:  utc(t, "2026-12-04T00:00:00Z"),
		TradingEndUTC:    utc(t, "2026-12-04T23:59:59Z"),
		Exchange:         "CRYPTO",
		ExchangeTimezone: "UTC",
		SessionsCount:    1,
		IsTradingDay:     true,
	})
}

func TestCalendarMidnightCrossing(t *testing.T) {
	cal := market.ExchangeCalendar{
		Code:     "SPB",
		Location: msk,
		Grid: map[int][]market.SessionWindow{
			1: {window("22:00", "02:00")},
		},
	}
	// The window counts for the date it ends on: Tuesday 2026-12-08 keeps
	// Monday's window with its exact UTC start.
	assertHours(t, cal.Hours("2026-12-08"), market.TradingHours{
		TradingStartUTC:  utc(t, "2026-12-07T19:00:00Z"),
		TradingEndUTC:    utc(t, "2026-12-07T23:00:00Z"),
		Exchange:         "SPB",
		ExchangeTimezone: "MSK",
		SessionsCount:    1,
		IsTradingDay:     true,
	})
	// Monday itself only starts the window, so it reports no session.
	assertHours(t, cal.Hours("2026-12-07"), market.TradingHours{
		Exchange:         "SPB",
		ExchangeTimezone: "MSK",
	})
	// Sunday has nothing.
	assertHours(t, cal.Hours("2026-12-06"), market.TradingHours{
		Exchange:         "SPB",
		ExchangeTimezone: "MSK",
	})
}

func TestCalendarMixedWindows(t *testing.T) {
	// Monday carries a normal window and a crossing one; only the normal
	// window counts for Monday, the crossing one for Tuesday.
	cal := market.ExchangeCalendar{
		Code:     "SPB",
		Location: msk,
		Grid: map[int][]market.SessionWindow{
			1: {window("10:00", "12:00"), window("22:00", "02:00")},
		},
	}
	assertHours(t, cal.Hours("2026-12-07"), market.TradingHours{
		TradingStartUTC:  utc(t, "2026-12-07T07:00:00Z"),
		TradingEndUTC:    utc(t, "2026-12-07T09:00:00Z"),
		Exchange:         "SPB",
		ExchangeTimezone: "MSK",
		SessionsCount:    1,
		IsTradingDay:     true,
	})
	assertHours(t, cal.Hours("2026-12-08"), market.TradingHours{
		TradingStartUTC:  utc(t, "2026-12-07T19:00:00Z"),
		TradingEndUTC:    utc(t, "2026-12-07T23:00:00Z"),
		Exchange:         "SPB",
		ExchangeTimezone: "MSK",
		SessionsCount:    1,
		IsTradingDay:     true,
	})
}

func TestCalendarHolidayKeepsCrossingTail(t *testing.T) {
	// The streamer keeps serving a window that spills into a holiday, so
	// the tail still counts for the holiday date.
	cal := market.ExchangeCalendar{
		Code:     "SPB",
		Location: msk,
		Specials: map[string]market.SpecialDay{
			"2026-12-07": {Windows: []market.SessionWindow{window("22:00", "02:00")}},
		},
		Holidays: map[string]market.Holiday{
			"2026-12-08": {Name: name("День народного единства")},
		},
	}
	hours := cal.Hours("2026-12-08")
	if !hours.IsHoliday || hours.HolidayName == nil || *hours.HolidayName != "День народного единства" {
		t.Fatalf("holiday flags %+v", hours)
	}
	if hours.SessionsCount != 1 || hours.TradingStartUTC == nil || !hours.TradingStartUTC.Equal(*utc(t, "2026-12-07T19:00:00Z")) {
		t.Errorf("crossing tail lost on a holiday: %+v", hours)
	}
}
