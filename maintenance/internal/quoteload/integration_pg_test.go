package quoteload_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// pgSource is a source backed by the real PostgreSQL store's catalog: the
// exchange side is a fake, the storage side is the production implementation.
func pgSource(store quoteload.Store, spec map[quoteload.Timeframe]quoteload.IntervalSpec,
	listed time.Time, pages *int) *fakeSource {
	source := &fakeSource{
		provider:  "bybit",
		intervals: spec,
		resolve: func(symbol string) (quoteload.Instrument, error) {
			return quoteload.Instrument{
				Exchange: "BYBIT", Symbol: symbol, ExternalSymbol: symbol,
			}, nil
		},
		catalog: []quoteload.Instrument{{Exchange: "BYBIT", Symbol: "BTCUSDT", ExternalSymbol: "BTCUSDT"}},
	}
	source.candles = func(_ context.Context, req quoteload.CandlesRequest) ([]quoteload.Candle, error) {
		*pages++
		return candlesIn(req, listed), nil
	}
	return source
}

func TestPgLoaderEndToEndIsIdempotentAndResumes(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	clock := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	pages := 0
	source := pgSource(store, map[quoteload.Timeframe]quoteload.IntervalSpec{
		quoteload.Minute: {Name: "1", Limit: 1000},
		quoteload.Daily:  {Name: "D", Limit: 1000},
	}, clock.Add(-30*24*time.Hour), &pages)
	loader := quoteload.NewLoader(source, store).WithClock(fakeClock(clock)).WithBudget(0)
	params := scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 3}

	if _, err := loader.Load(ctx, "BTCUSDT", params, nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	var symbolID string
	if err := pool.QueryRow(ctx,
		`SELECT id FROM symbols WHERE exchange_code = 'BYBIT' AND symbol = 'BTCUSDT'`).Scan(&symbolID); err != nil {
		t.Fatalf("the loader did not write the catalog row: %v", err)
	}
	rows := countRows(t, pool, symbolID, "1min")
	if want := int((3 * 24 * time.Hour).Minutes()); rows != want {
		t.Fatalf("stored %d minute rows, want the %d of the lookback", rows, want)
	}
	daily := countRows(t, pool, symbolID, "1D")
	if daily != 3 {
		t.Errorf("stored %d daily rows, want the 3 days of the lookback", daily)
	}

	// The same load again stores nothing new: the primary key absorbs every row
	// the exchange answers with.
	before := countRows(t, pool, symbolID, "1min")
	if _, err := loader.Load(ctx, "BTCUSDT", params, nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	if after := countRows(t, pool, symbolID, "1min"); after != before {
		t.Errorf("rows %d after a second load, want the %d already stored", after, before)
	}
}

func TestPgLoaderResumesFromACrashedRunCheckpoint(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	clock := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	pages := 0
	source := pgSource(store, map[quoteload.Timeframe]quoteload.IntervalSpec{
		quoteload.Minute: {Name: "1", Limit: 1000},
		quoteload.Daily:  {Name: "D", Limit: 1000},
	}, clock.Add(-30*24*time.Hour), &pages)
	loader := quoteload.NewLoader(source, store).WithClock(fakeClock(clock)).WithBudget(0)
	params := scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 3}

	// The first attempt is killed after two stored pages, exactly as a container
	// restart would: the run row keeps the cursor the loader published.
	crashing := &fakeReporter{stopAfter: 2}
	cursor, err := loader.Load(ctx, "BTCUSDT", params, nil, crashing)
	if !errors.Is(err, quoteload.ErrCancelled) {
		t.Fatalf("error %v, want the interrupted load", err)
	}
	if cursor == nil {
		t.Fatal("the interrupted load returned no cursor")
	}
	var symbolID string
	if err := pool.QueryRow(ctx,
		`SELECT id FROM symbols WHERE exchange_code = 'BYBIT' AND symbol = 'BTCUSDT'`).Scan(&symbolID); err != nil {
		t.Fatal(err)
	}
	afterCrash := countRows(t, pool, symbolID, "1min")
	if afterCrash != 2000 {
		t.Fatalf("stored %d rows before the crash, want the two pages", afterCrash)
	}

	// The resumed run continues from the checkpoint and fills the rest without a
	// gap or a duplicate.
	source.requests = nil
	if _, err := loader.Load(ctx, "BTCUSDT", params, quoteload.EncodeCursor(cursor),
		&fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	rows := countRows(t, pool, symbolID, "1min")
	if want := int((3 * 24 * time.Hour).Minutes()); rows != want {
		t.Errorf("stored %d rows after the resume, want the contiguous %d", rows, want)
	}
}

// countRows counts the stored candles of one instrument and interval.
func countRows(t *testing.T, pool *pgxpool.Pool, symbolID, interval string) int {
	t.Helper()
	var rows int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM quotes WHERE symbol_id = $1::uuid AND "interval" = $2`,
		symbolID, interval).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}
