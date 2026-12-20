package calendar

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// calendarDataSQL дополняет стартовые данные sql/backend/*.sql особыми днями,
// праздником и недельными сессиями с NULL-границей.
const calendarDataSQL = `
INSERT INTO special_sessions (exchange_code, session_date, start_time, end_time, is_closed) VALUES
    ('MOEX', DATE '2026-12-08', '10:00', '14:00', false),
    ('MOEX', DATE '2026-12-09', NULL, NULL, true);

INSERT INTO market_holidays (exchange_code, holiday_date, holiday_name) VALUES
    ('MOEX', DATE '2026-12-10', 'Праздник');

INSERT INTO trading_sessions (exchange_code, weekday, start_time, end_time) VALUES
    ('MOEX', 6, NULL, '14:00'),
    ('MOEX', 7, '10:00', NULL);
`

func TestLoadCalendar(t *testing.T) {
	databaseURL := testDatabaseURL(t)
	ctx := context.Background()
	schema := "streamer_test_" + randHex(t)

	admin, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		_ = admin.Close(context.Background())
	})
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	applyMigrations(t, ctx, admin, schema)
	if _, err := admin.Exec(ctx, calendarDataSQL); err != nil {
		t.Fatal(err)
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
	t.Cleanup(pool.Close)

	calendar, err := Load(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}

	moscow, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	at := func(day int, hour int) time.Time {
		return time.Date(2026, 12, day, hour, 0, 0, 0, moscow)
	}

	if !calendar.Open("MOEX", at(7, 10)) {
		t.Fatal("понедельник 10:00 внутри утренней сессии")
	}
	if !calendar.Open("MOEX", at(7, 23)) {
		t.Fatal("понедельник 23:00 внутри вечерней сессии")
	}
	if calendar.Open("MOEX", at(7, 8)) {
		t.Fatal("понедельник 08:00 до открытия")
	}
	if !calendar.Open("MOEX", at(8, 12)) {
		t.Fatal("сокращённый день 12:00 должен быть открыт")
	}
	if calendar.Open("MOEX", at(8, 16)) {
		t.Fatal("сокращённый день 16:00 должен быть закрыт")
	}
	if calendar.Open("MOEX", at(9, 12)) {
		t.Fatal("особый закрытый день")
	}
	if calendar.Open("MOEX", at(10, 12)) {
		t.Fatal("праздник должен быть закрыт")
	}
	if calendar.Open("MOEX", at(12, 12)) {
		t.Fatal("суббота с NULL-началом недельной сессии должна быть закрыта")
	}
	if calendar.Open("MOEX", at(13, 12)) {
		t.Fatal("воскресенье с NULL-концом недельной сессии должно быть закрыто")
	}

	sundayUTC := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	if !calendar.Open("BYBIT", sundayUTC) {
		t.Fatal("круглосуточная биржа должна быть открыта")
	}
}

// testDatabaseURL читает TEST_DATABASE_URL, затем BT_TEST_DATABASE_URL и
// пропускает тест, если не задан ни один.
func testDatabaseURL(t *testing.T) string {
	t.Helper()
	if url := os.Getenv("TEST_DATABASE_URL"); url != "" {
		return url
	}
	if url := os.Getenv("BT_TEST_DATABASE_URL"); url != "" {
		return url
	}
	t.Skip("TEST_DATABASE_URL не задан")
	return ""
}

// applyMigrations накатывает sql/backend/*.sql по возрастанию имени в схему
// schema, подменяя в тексте имя боевой схемы.
func applyMigrations(t *testing.T, ctx context.Context, conn *pgx.Conn, schema string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(repoRoot(t), "sql", "backend", "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("не найдены миграции sql/backend")
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ReplaceAll(string(raw), "backtestthis", schema)
		if _, err := conn.Exec(ctx, text); err != nil {
			t.Fatalf("миграция %s: %v", filepath.Base(file), err)
		}
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("не определён путь к тесту")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

func randHex(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 4)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(raw)
}
