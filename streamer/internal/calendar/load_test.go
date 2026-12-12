package calendar

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const testSchemaSQL = `
CREATE TABLE exchanges (
    code     text    PRIMARY KEY,
    timezone text    NOT NULL,
    is_24_7  boolean NOT NULL DEFAULT false
);
CREATE TABLE trading_sessions (
    exchange_code text     NOT NULL,
    weekday       smallint NOT NULL,
    session_name  text     NOT NULL,
    start_time    time     NOT NULL,
    end_time      time     NOT NULL,
    PRIMARY KEY (exchange_code, weekday, session_name)
);
CREATE TABLE special_sessions (
    exchange_code text     NOT NULL,
    session_date  date     NOT NULL,
    session_name  text     NOT NULL,
    start_time    time,
    end_time      time,
    is_closed     boolean  NOT NULL DEFAULT false,
    PRIMARY KEY (exchange_code, session_date, session_name)
);
CREATE TABLE market_holidays (
    exchange_code text NOT NULL,
    holiday_date  date NOT NULL,
    name          text NOT NULL,
    PRIMARY KEY (exchange_code, holiday_date)
);
`

const testDataSQL = `
INSERT INTO exchanges (code, timezone, is_24_7) VALUES
    ('MOEX', 'Europe/Moscow', false),
    ('CRYPTO', 'UTC', true);

INSERT INTO trading_sessions (exchange_code, weekday, session_name, start_time, end_time) VALUES
    ('MOEX', 1, 'main', '09:50', '23:50');

INSERT INTO special_sessions (exchange_code, session_date, session_name, start_time, end_time, is_closed) VALUES
    ('MOEX', '2026-12-08', 'short', '10:00', '14:00', false),
    ('MOEX', '2026-12-09', 'day-off', NULL, NULL, true);

INSERT INTO market_holidays (exchange_code, holiday_date, name) VALUES
    ('MOEX', '2026-12-10', 'Праздник');
`

func TestLoadCalendar(t *testing.T) {
	databaseURL := os.Getenv("BT_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("BT_TEST_DATABASE_URL не задан")
	}
	ctx := context.Background()
	schema := fmt.Sprintf("calendar_test_%d", time.Now().UnixNano())

	admin, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(context.Background()) }()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	}()
	for _, statement := range []string{"SET search_path TO " + schema, testSchemaSQL, testDataSQL} {
		if _, err := admin.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}

	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	calendar, err := Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	monday, err := time.Parse(time.RFC3339, "2026-12-07T10:00:00+03:00")
	if err != nil {
		t.Fatal(err)
	}
	if !calendar.Open("MOEX", monday) {
		t.Fatal("понедельник 10:00 должен быть открыт")
	}
	if calendar.Open("MOEX", monday.Add(-2*time.Hour)) {
		t.Fatal("понедельник 08:00 должен быть закрыт")
	}
	shortened, err := time.Parse(time.RFC3339, "2026-12-08T12:00:00+03:00")
	if err != nil {
		t.Fatal(err)
	}
	if !calendar.Open("MOEX", shortened) {
		t.Fatal("сокращённый день 12:00 должен быть открыт")
	}
	if calendar.Open("MOEX", shortened.Add(4*time.Hour)) {
		t.Fatal("сокращённый день 16:00 должен быть закрыт")
	}
	closed, err := time.Parse(time.RFC3339, "2026-12-09T12:00:00+03:00")
	if err != nil {
		t.Fatal(err)
	}
	if calendar.Open("MOEX", closed) {
		t.Fatal("особый закрытый день")
	}
	holiday, err := time.Parse(time.RFC3339, "2026-12-10T12:00:00+03:00")
	if err != nil {
		t.Fatal(err)
	}
	if calendar.Open("MOEX", holiday) {
		t.Fatal("праздник должен быть закрыт")
	}
	sunday := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	if !calendar.Open("CRYPTO", sunday) {
		t.Fatal("круглосуточная биржа должна быть открыта")
	}
}
