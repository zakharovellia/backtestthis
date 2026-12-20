// Package calendar отвечает на вопрос, открыта ли биржа в момент времени:
// круглосуточные площадки слушаются непрерывно, сессионные — по недельной
// сетке с учётом особых дней и праздников.
package calendar

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Calendar — расписания бирж, загруженные из PostgreSQL.
type Calendar struct {
	exchanges map[string]exchange
}

type exchange struct {
	location *time.Location
	is247    bool
	sessions map[int][]window
	special  map[string]specialDay
	holidays map[string]bool
}

type window struct {
	start time.Duration
	end   time.Duration
}

type specialDay struct {
	closed  bool
	windows []window
}

// Load читает справочники календаря: биржи, недельные сессии, особые дни и
// праздники.
func Load(ctx context.Context, pool *pgxpool.Pool) (*Calendar, error) {
	calendar := &Calendar{exchanges: map[string]exchange{}}
	if err := calendar.loadExchanges(ctx, pool); err != nil {
		return nil, err
	}
	if err := calendar.loadSessions(ctx, pool); err != nil {
		return nil, err
	}
	if err := calendar.loadSpecial(ctx, pool); err != nil {
		return nil, err
	}
	if err := calendar.loadHolidays(ctx, pool); err != nil {
		return nil, err
	}
	return calendar, nil
}

// Open — открыта ли биржа в момент at. Неизвестная биржа считается закрытой.
func (c *Calendar) Open(exchangeCode string, at time.Time) bool {
	ex, ok := c.exchanges[exchangeCode]
	if !ok {
		return false
	}
	if ex.is247 {
		return true
	}
	local := at.In(ex.location)
	since := sinceMidnight(local)

	today, todayClosed := ex.dayWindows(local)
	if !todayClosed && openToday(today, since) {
		return true
	}
	// Сессия могла начаться вчера и длиться после полуночи.
	previous := local.AddDate(0, 0, -1)
	previousWindows, previousClosed := ex.dayWindows(previous)
	if previousClosed {
		return false
	}
	return openOvernight(previousWindows, since)
}

// dayWindows — окна даты: особый день перекрывает недельную сетку, праздник
// закрывает день.
func (ex exchange) dayWindows(date time.Time) ([]window, bool) {
	key := date.Format("2006-01-02")
	if ex.holidays[key] {
		return nil, true
	}
	if special, ok := ex.special[key]; ok {
		return special.windows, special.closed
	}
	return ex.sessions[isoWeekday(date)], false
}

// openToday — окна текущего дня: обычные в его пределах, переходящие через
// полночь дают часть до полуночи.
func openToday(windows []window, since time.Duration) bool {
	for _, w := range windows {
		if w.end > w.start {
			if since >= w.start && since < w.end {
				return true
			}
			continue
		}
		if since >= w.start {
			return true
		}
	}
	return false
}

// openOvernight — часть переходящего через полночь окна вчерашнего дня.
func openOvernight(previous []window, since time.Duration) bool {
	for _, w := range previous {
		if w.end <= w.start && since < w.end {
			return true
		}
	}
	return false
}

func sinceMidnight(local time.Time) time.Duration {
	return time.Duration(local.Hour())*time.Hour +
		time.Duration(local.Minute())*time.Minute +
		time.Duration(local.Second())*time.Second +
		time.Duration(local.Nanosecond())
}

// isoWeekday — день недели ISO: понедельник 1, воскресенье 7.
func isoWeekday(date time.Time) int {
	return (int(date.Weekday())+6)%7 + 1
}

func duration(value pgtype.Time) time.Duration {
	return time.Duration(value.Microseconds) * time.Microsecond
}

// sessionWindow переводит nullable-времена сессии в окно. NULL-граница означает
// отсутствие сессии: без неё окно вышло бы нулевым и открыло бы весь день.
func sessionWindow(start, end pgtype.Time) (window, bool) {
	if !start.Valid || !end.Valid {
		return window{}, false
	}
	return window{start: duration(start), end: duration(end)}, true
}

func (c *Calendar) loadExchanges(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, `SELECT code, timezone, is_24_7 FROM exchanges`)
	if err != nil {
		return fmt.Errorf("calendar: биржи: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var code, timezone string
		var is247 bool
		if err := rows.Scan(&code, &timezone, &is247); err != nil {
			return fmt.Errorf("calendar: биржи: %w", err)
		}
		location, err := time.LoadLocation(timezone)
		if err != nil {
			return fmt.Errorf("calendar: таймзона %s: %w", code, err)
		}
		c.exchanges[code] = exchange{
			location: location,
			is247:    is247,
			sessions: map[int][]window{},
			special:  map[string]specialDay{},
			holidays: map[string]bool{},
		}
	}
	return rows.Err()
}

func (c *Calendar) loadSessions(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, `SELECT exchange_code, weekday, start_time, end_time FROM trading_sessions`)
	if err != nil {
		return fmt.Errorf("calendar: сессии: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var weekday int
		var start, end pgtype.Time
		if err := rows.Scan(&code, &weekday, &start, &end); err != nil {
			return fmt.Errorf("calendar: сессии: %w", err)
		}
		ex, ok := c.exchanges[code]
		if !ok {
			continue
		}
		entry, ok := sessionWindow(start, end)
		if !ok {
			continue
		}
		ex.sessions[weekday] = append(ex.sessions[weekday], entry)
	}
	return rows.Err()
}

func (c *Calendar) loadSpecial(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, `SELECT exchange_code, session_date, start_time, end_time, is_closed FROM special_sessions`)
	if err != nil {
		return fmt.Errorf("calendar: особые дни: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var date time.Time
		var start, end pgtype.Time
		var closed bool
		if err := rows.Scan(&code, &date, &start, &end, &closed); err != nil {
			return fmt.Errorf("calendar: особые дни: %w", err)
		}
		ex, ok := c.exchanges[code]
		if !ok {
			continue
		}
		key := date.Format("2006-01-02")
		day := ex.special[key]
		day.closed = day.closed || closed
		if !closed {
			if entry, ok := sessionWindow(start, end); ok {
				day.windows = append(day.windows, entry)
			}
		}
		ex.special[key] = day
	}
	return rows.Err()
}

func (c *Calendar) loadHolidays(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, `SELECT exchange_code, holiday_date FROM market_holidays`)
	if err != nil {
		return fmt.Errorf("calendar: праздники: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var date time.Time
		if err := rows.Scan(&code, &date); err != nil {
			return fmt.Errorf("calendar: праздники: %w", err)
		}
		ex, ok := c.exchanges[code]
		if !ok {
			continue
		}
		ex.holidays[date.Format("2006-01-02")] = true
	}
	return rows.Err()
}
