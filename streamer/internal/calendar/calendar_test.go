package calendar

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func testCalendar(t *testing.T) *Calendar {
	t.Helper()
	moscow, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	weekdays := map[int][]window{}
	for day := 1; day <= 5; day++ {
		weekdays[day] = []window{{start: 9*time.Hour + 50*time.Minute, end: 23*time.Hour + 50*time.Minute}}
	}
	return &Calendar{exchanges: map[string]exchange{
		"MOEX": {
			location: moscow,
			sessions: weekdays,
			special: map[string]specialDay{
				"2026-12-08": {windows: []window{{start: 10 * time.Hour, end: 14 * time.Hour}}},
				"2026-12-09": {closed: true},
			},
			holidays: map[string]bool{"2026-12-10": true},
		},
		"CRYPTO": {location: time.UTC, is247: true},
		"OVERNIGHT": {
			location: time.UTC,
			sessions: map[int][]window{1: {{start: 23 * time.Hour, end: 2 * time.Hour}}},
			holidays: map[string]bool{"2026-12-15": true},
		},
	}}
}

func TestOpenRegularSession(t *testing.T) {
	calendar := testCalendar(t)
	moscow, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	monday := func(hour, minute int) time.Time {
		return time.Date(2026, 12, 7, hour, minute, 0, 0, moscow)
	}
	if !calendar.Open("MOEX", monday(10, 0)) {
		t.Fatal("10:00 внутри сессии")
	}
	if calendar.Open("MOEX", monday(9, 0)) {
		t.Fatal("09:00 до открытия")
	}
	if !calendar.Open("MOEX", monday(23, 49)) {
		t.Fatal("23:49 внутри сессии")
	}
	if calendar.Open("MOEX", monday(23, 50)) {
		t.Fatal("23:50 закрытие")
	}
}
func TestOpenWeekend(t *testing.T) {
	calendar := testCalendar(t)
	saturday := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if calendar.Open("MOEX", saturday) {
		t.Fatal("суббота закрыта")
	}
}

func TestOpenHoliday(t *testing.T) {
	calendar := testCalendar(t)
	holiday := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if calendar.Open("MOEX", holiday) {
		t.Fatal("праздник закрыт")
	}
}

func TestOpenSpecialDay(t *testing.T) {
	calendar := testCalendar(t)
	shortened, err := time.Parse(time.RFC3339, "2026-12-08T12:00:00+03:00")
	if err != nil {
		t.Fatal(err)
	}
	if !calendar.Open("MOEX", shortened) {
		t.Fatal("сокращённый день открыт до 14:00")
	}
	if calendar.Open("MOEX", shortened.Add(4*time.Hour)) {
		t.Fatal("сокращённый день закрыт после 14:00")
	}
	closed, err := time.Parse(time.RFC3339, "2026-12-09T12:00:00+03:00")
	if err != nil {
		t.Fatal(err)
	}
	if calendar.Open("MOEX", closed) {
		t.Fatal("особый закрытый день")
	}
}

func TestOpen247(t *testing.T) {
	calendar := testCalendar(t)
	sunday := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	if !calendar.Open("CRYPTO", sunday) {
		t.Fatal("круглосуточная биржа открыта всегда")
	}
}

func TestOpenOvernight(t *testing.T) {
	calendar := testCalendar(t)
	monday := time.Date(2026, 12, 7, 23, 30, 0, 0, time.UTC)
	if !calendar.Open("OVERNIGHT", monday) {
		t.Fatal("23:30 внутри ночной сессии")
	}
	tuesday := time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC)
	if !calendar.Open("OVERNIGHT", tuesday) {
		t.Fatal("01:00 внутри ночной сессии понедельника")
	}
	if calendar.Open("OVERNIGHT", tuesday.Add(2*time.Hour)) {
		t.Fatal("03:00 ночная сессия закрыта")
	}
	if calendar.Open("OVERNIGHT", monday.Add(-time.Hour)) {
		t.Fatal("22:30 до открытия")
	}
	holidayAfterMonday := time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC)
	if calendar.Open("OVERNIGHT", holidayAfterMonday) {
		t.Fatal("праздник закрывает послеполуночный хвост вчерашней сессии")
	}
}

func TestUnknownExchangeClosed(t *testing.T) {
	calendar := testCalendar(t)
	if calendar.Open("UNKNOWN", time.Now()) {
		t.Fatal("неизвестная биржа закрыта")
	}
}

func pgTime(at time.Duration) pgtype.Time {
	return pgtype.Time{Microseconds: int64(at / time.Microsecond), Valid: true}
}

func TestSessionWindow(t *testing.T) {
	cases := []struct {
		name       string
		start, end pgtype.Time
		ok         bool
		want       window
	}{
		{"полные границы", pgTime(10 * time.Hour), pgTime(14 * time.Hour), true, window{start: 10 * time.Hour, end: 14 * time.Hour}},
		{"NULL start_time", pgtype.Time{}, pgTime(14 * time.Hour), false, window{}},
		{"NULL end_time", pgTime(10 * time.Hour), pgtype.Time{}, false, window{}},
		{"равные границы", pgTime(10 * time.Hour), pgTime(10 * time.Hour), false, window{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := sessionWindow(tc.start, tc.end)
			if ok != tc.ok {
				t.Fatalf("sessionWindow ok = %v, ожидалось %v", ok, tc.ok)
			}
			if got != tc.want {
				t.Fatalf("sessionWindow = %+v, ожидалось %+v", got, tc.want)
			}
		})
	}
}

func TestNullSessionKeepsWeekdayClosed(t *testing.T) {
	moscow, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	ex := exchange{
		location: moscow,
		sessions: map[int][]window{},
		special:  map[string]specialDay{},
		holidays: map[string]bool{},
	}
	for _, bounds := range []struct{ start, end pgtype.Time }{
		{pgtype.Time{}, pgTime(14 * time.Hour)},
		{pgTime(10 * time.Hour), pgtype.Time{}},
		{pgTime(10 * time.Hour), pgTime(10 * time.Hour)},
	} {
		if entry, ok := sessionWindow(bounds.start, bounds.end); ok {
			ex.sessions[1] = append(ex.sessions[1], entry)
		}
	}
	calendar := &Calendar{exchanges: map[string]exchange{"MOEX": ex}}
	monday := time.Date(2026, 12, 7, 12, 0, 0, 0, moscow)
	if calendar.Open("MOEX", monday) {
		t.Fatal("недельная сессия с NULL-границей не должна открывать день")
	}
}
