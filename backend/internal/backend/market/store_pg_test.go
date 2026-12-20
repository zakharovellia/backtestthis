package market

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// newPgStore connects to TEST_DATABASE_URL with the backend's search_path
// and empties the market tables. Without the variable the tests skip;
// apply sql/backend/001_auth.sql and 002_market.sql first so the
// backtestthis schema has the market tables.
func newPgStore(t *testing.T) (*PgStore, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	poolConfig, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Skipf("cannot parse TEST_DATABASE_URL: %v", err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = "backtestthis"
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Skipf("cannot connect to TEST_DATABASE_URL: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx,
		`TRUNCATE exchanges, trading_sessions, special_sessions, market_holidays, symbols, quotes CASCADE`); err != nil {
		t.Skipf("market tables are missing (apply 002_market.sql): %v", err)
	}
	return NewPgStore(pool), pool
}

func seedExchange(t *testing.T, pool *pgxpool.Pool, code, timezone string, is24x7 bool) {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO exchanges (code, timezone, is_24_7) VALUES ($1, $2, $3)`, code, timezone, is24x7); err != nil {
		t.Fatal(err)
	}
}

func seedSymbol(t *testing.T, pool *pgxpool.Pool, exchange, name string, active bool) Symbol {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(t.Context(),
		`INSERT INTO symbols (exchange_code, symbol, type, country, is_active)
		VALUES ($1, $2, 'stock', 'RU', $3) RETURNING id`, exchange, name, active).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return Symbol{ID: id, Exchange: exchange, Symbol: name, IsActive: active}
}

func seedQuote(t *testing.T, pool *pgxpool.Pool, symbolID uuid.UUID, interval string, at time.Time, open, high, low, close, volume float64) {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO quotes (symbol_id, "interval", datetime, open, high, low, close, volume)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		symbolID, interval, at, open, high, low, close, volume); err != nil {
		t.Fatal(err)
	}
}

func seedNullQuote(t *testing.T, pool *pgxpool.Pool, symbolID uuid.UUID, at time.Time) {
	t.Helper()
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO quotes (symbol_id, "interval", datetime, open, high) VALUES ($1, '1min', $2, 1, 2)`,
		symbolID, at); err != nil {
		t.Fatal(err)
	}
}

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestPgListSymbolsFiltersAndSorts(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	seedExchange(t, pool, "MOEX", "Europe/Moscow", false)
	seedSymbol(t, pool, "MOEX", "SBER", true)
	seedSymbol(t, pool, "MOEX", "OLD", false)

	active, err := store.ListSymbols(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].Symbol != "SBER" {
		t.Errorf("active list %+v", active)
	}
	all, err := store.ListSymbols(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Symbol != "OLD" || all[1].Symbol != "SBER" {
		t.Errorf("inactive row not included or misordered: %+v", all)
	}
}

func TestPgSymbolsByNameCollectsExchanges(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	seedExchange(t, pool, "MOEX", "Europe/Moscow", false)
	seedExchange(t, pool, "SPB", "Europe/Moscow", false)
	seedSymbol(t, pool, "SPB", "SBER", true)
	seedSymbol(t, pool, "MOEX", "SBER", true)

	rows, err := store.SymbolsByName(ctx, "SBER")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Exchange != "MOEX" || rows[1].Exchange != "SPB" {
		t.Errorf("rows not exchange-ordered: %+v", rows)
	}
	if _, err := store.SymbolsByName(ctx, "NOPE"); err != nil {
		t.Errorf("unknown symbol gave err %v", err)
	}
}

func TestPgExchangeCalendar(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	seedExchange(t, pool, "MOEX", "Europe/Moscow", false)
	if _, err := pool.Exec(ctx,
		`INSERT INTO trading_sessions (exchange_code, weekday, start_time, end_time) VALUES
		('MOEX', 5, '10:00', '18:40'),
		('MOEX', 1, '10:00', '18:40'),
		('MOEX', 1, '19:00', NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO special_sessions (exchange_code, session_date, start_time, end_time, is_closed)
		VALUES ('MOEX', '2026-12-05', '10:00', '14:00', false)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO market_holidays (exchange_code, holiday_date, holiday_name)
		VALUES ('MOEX', '2026-12-31', 'Новый год')`); err != nil {
		t.Fatal(err)
	}

	calendar, ok, err := store.ExchangeCalendar(ctx, "MOEX")
	if err != nil || !ok {
		t.Fatalf("calendar ok=%v err=%v", ok, err)
	}
	if calendar.Location == nil || calendar.Code != "MOEX" || calendar.Is24x7 {
		t.Errorf("exchange row %+v", calendar)
	}
	// The NULL end_time row is skipped, the two timed windows survive.
	if len(calendar.Grid[5]) != 1 || len(calendar.Grid[1]) != 1 {
		t.Errorf("grid %v", calendar.Grid)
	}
	if calendar.Grid[5][0].Start != 10*time.Hour || calendar.Grid[5][0].End != 18*time.Hour+40*time.Minute {
		t.Errorf("Friday window %v", calendar.Grid[5][0])
	}
	if len(calendar.Specials["2026-12-05"].Windows) != 1 || calendar.Specials["2026-12-05"].Closed {
		t.Errorf("special day %v", calendar.Specials["2026-12-05"])
	}
	if calendar.Holidays["2026-12-31"].Name == nil || *calendar.Holidays["2026-12-31"].Name != "Новый год" {
		t.Errorf("holiday %v", calendar.Holidays["2026-12-31"])
	}

	if _, ok, err := store.ExchangeCalendar(ctx, "NOPE"); ok || err != nil {
		t.Errorf("unknown exchange ok=%v err=%v", ok, err)
	}
}

func TestPgExchangeCalendar24x7(t *testing.T) {
	store, pool := newPgStore(t)
	seedExchange(t, pool, "CRYPTO", "UTC", true)
	calendar, ok, err := store.ExchangeCalendar(t.Context(), "CRYPTO")
	if err != nil || !ok || !calendar.Is24x7 {
		t.Fatalf("calendar ok=%v err=%v is24x7=%v", ok, err, calendar.Is24x7)
	}
}

func TestPgOneMinuteFiltersNullsAndBounds(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	seedExchange(t, pool, "MOEX", "Europe/Moscow", false)
	symbol := seedSymbol(t, pool, "MOEX", "SBER", true)
	base := mustTime(t, "2026-12-04T07:00:00Z")
	for i := range 5 {
		seedQuote(t, pool, symbol.ID, "1min", base.Add(time.Duration(i)*time.Minute),
			float64(i), float64(i)+1, float64(i)-1, float64(i), 10)
	}
	seedNullQuote(t, pool, symbol.ID, mustTime(t, "2026-12-04T07:05:00Z"))
	// Outside the bounds on both ends.
	seedQuote(t, pool, symbol.ID, "1min", mustTime(t, "2026-12-04T06:59:00Z"), 1, 2, 0, 1, 1)
	seedQuote(t, pool, symbol.ID, "1min", mustTime(t, "2026-12-04T07:10:00Z"), 1, 2, 0, 1, 1)

	bars, err := store.OneMinute(ctx, symbol.ID,
		mustTime(t, "2026-12-04T07:00:00Z"), mustTime(t, "2026-12-04T07:09:59Z"))
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 5 {
		t.Fatalf("%d bars, want 5 (bounds and NULL filter): %+v", len(bars), bars)
	}
	for i, bar := range bars {
		if bar.Open != float64(i) || bar.Volume != 10 {
			t.Errorf("bar %d = %+v", i, bar)
		}
	}
}

func TestPgOneMinuteReadsInChunks(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	seedExchange(t, pool, "MOEX", "Europe/Moscow", false)
	symbol := seedSymbol(t, pool, "MOEX", "SBER", true)
	for i := range 10 {
		seedQuote(t, pool, symbol.ID, "1min", mustTime(t, "2026-12-04T07:00:00Z").Add(time.Duration(i)*time.Minute),
			float64(i), float64(i), float64(i), float64(i), 1)
	}
	store.chunk = 3
	bars, err := store.OneMinute(ctx, symbol.ID,
		mustTime(t, "2026-12-04T07:00:00Z"), mustTime(t, "2026-12-04T07:09:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if len(bars) != 10 {
		t.Fatalf("%d bars over chunked pages, want 10", len(bars))
	}
	for i, bar := range bars {
		if bar.Open != float64(i) {
			t.Errorf("chunked page broke the order at %d: %+v", i, bar)
		}
	}
}

func TestPgDailyAndLastBar(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	seedExchange(t, pool, "MOEX", "Europe/Moscow", false)
	symbol := seedSymbol(t, pool, "MOEX", "SBER", true)
	seedQuote(t, pool, symbol.ID, "1D", mustTime(t, "2026-12-03T00:00:00Z"), 1, 2, 0.5, 1.5, 100)
	seedQuote(t, pool, symbol.ID, "1D", mustTime(t, "2026-12-04T00:00:00Z"), 1.5, 3, 1, 2.5, 120)
	seedQuote(t, pool, symbol.ID, "1min", mustTime(t, "2026-12-04T07:09:00Z"), 9, 9, 9, 9, 1)

	daily, err := store.Daily(ctx, symbol.ID,
		mustTime(t, "2026-12-01T00:00:00Z"), mustTime(t, "2026-12-31T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	if len(daily) != 2 || daily[0].Volume != 100 || daily[1].Volume != 120 {
		t.Errorf("daily %+v", daily)
	}
	last, ok, err := store.LastBar(ctx, symbol.ID, "1min")
	if err != nil || !ok {
		t.Fatalf("last bar ok=%v err=%v", ok, err)
	}
	if !last.Datetime.Equal(mustTime(t, "2026-12-04T07:09:00Z")) {
		t.Errorf("last bar %+v", last)
	}
	if _, ok, err := store.LastBar(ctx, symbol.ID, "3min"); ok || err != nil {
		t.Errorf("unknown stored interval ok=%v err=%v", ok, err)
	}
	empty := seedSymbol(t, pool, "MOEX", "GAZP", true)
	if _, ok, err := store.LastBar(ctx, empty.ID, "1min"); ok || err != nil {
		t.Errorf("symbol without quotes ok=%v err=%v", ok, err)
	}
}

func TestPgResolver(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	seedExchange(t, pool, "MOEX", "Europe/Moscow", false)
	seedExchange(t, pool, "SPB", "Europe/Moscow", false)
	seedExchange(t, pool, "CRYPTO", "UTC", true)
	moex := seedSymbol(t, pool, "MOEX", "SBER", true)
	seedSymbol(t, pool, "SPB", "SBER", true)
	crypto := seedSymbol(t, pool, "CRYPTO", "BTCUSDT", true)
	seedSymbol(t, pool, "MOEX", "OLD", false)

	resolver := SymbolResolver{Store: store}
	row, err := resolver.Resolve(ctx, "SBER", "MOEX")
	if err != nil || row.ID != moex.ID {
		t.Errorf("exchange-pinned resolve %+v err=%v", row, err)
	}
	row, err = resolver.Resolve(ctx, "BTCUSDT", "")
	if err != nil || row.ID != crypto.ID {
		t.Errorf("unique resolve %+v err=%v", row, err)
	}
	_, err = resolver.Resolve(ctx, "SBER", "")
	ambiguous, ok := err.(ErrAmbiguous)
	if !ok {
		t.Fatalf("ambiguous resolve gave %v", err)
	}
	if len(ambiguous.Exchanges) != 2 || ambiguous.Exchanges[0] != "MOEX" || ambiguous.Exchanges[1] != "SPB" {
		t.Errorf("ambiguity list %v", ambiguous.Exchanges)
	}
	if _, err := resolver.Resolve(ctx, "NOPE", ""); err != ErrNotFound {
		t.Errorf("unknown symbol gave %v", err)
	}
	if _, err := resolver.Resolve(ctx, "OLD", "SPB"); err != ErrNotFound {
		t.Errorf("wrong exchange gave %v", err)
	}
	if _, err := resolver.Resolve(ctx, "OLD", ""); err != nil {
		t.Errorf("inactive symbol must still resolve, got %v", err)
	}
}

// TestPgTurnover7d pins the aggregate the instrument picker sorts on: the sum
// over the newest seven daily candles, priced by the day's close. An
// instrument with no stored daily candle stays out of the map, and the eighth
// day back is outside the window.
func TestPgTurnover7d(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	seedExchange(t, pool, "MOEX", "Europe/Moscow", false)
	sber := seedSymbol(t, pool, "MOEX", "SBER", true)
	gazp := seedSymbol(t, pool, "MOEX", "GAZP", true)

	day := mustTime(t, "2026-12-01T00:00:00Z")
	// Eight daily candles: the oldest falls outside the seven-day window.
	for index := range 8 {
		seedQuote(t, pool, sber.ID, "1D", day.AddDate(0, 0, index), 1, 1, 1, 10, 2)
	}
	// The ninth day back must not count: 8 candles * 10 * 2 = 160, not 180.
	seedQuote(t, pool, sber.ID, "1D", day.AddDate(0, 0, -1), 1, 1, 1, 10, 2)
	// A minute candle is not a day and must not count.
	seedQuote(t, pool, sber.ID, "1min", day.AddDate(0, 0, 9), 1, 1, 1, 10, 100)
	// GAZP has only a daily candle with a NULL volume: it stays out entirely.
	seedNullQuote(t, pool, gazp.ID, day)

	turnover, err := store.Turnover7d(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if value := turnover["MOEX:SBER"]; value != 140 {
		t.Errorf("SBER turnover %v, want 140 (7 daily candles of 10*2)", value)
	}
	if _, ok := turnover["MOEX:GAZP"]; ok {
		t.Errorf("GAZP has no priced volume and must stay out: %v", turnover)
	}
}
