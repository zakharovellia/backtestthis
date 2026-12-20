package quoteload_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// The live smoke tests hit the exchanges' public endpoints. They are opt-in: a
// normal test run must not depend on the network, so the tests skip unless
// QUOTE_SMOKE=1. Run them with
//
//	QUOTE_SMOKE=1 go test -count=1 -run TestLive -v ./internal/quoteload/
//
// mustResolve maps a job symbol onto its catalog identity.
func mustResolve[T interface {
	Resolve(context.Context, string) (quoteload.Instrument, error)
}](t *testing.T, ctx context.Context, client T, symbol string) quoteload.Instrument {
	t.Helper()
	instrument, err := client.Resolve(ctx, symbol)
	if err != nil {
		t.Fatalf("resolve %s: %v", symbol, err)
	}
	return instrument
}

func smokeEnabled(t *testing.T) {
	t.Helper()
	if os.Getenv("QUOTE_SMOKE") != "1" {
		t.Skip("QUOTE_SMOKE is not set")
	}
}

// liveCredentials resolves the production endpoints of the public exchanges.
func liveCredentials(t *testing.T) fakeCredentials {
	t.Helper()
	return fakeCredentials{
		endpoints: map[string]string{
			"bybit/history":       "https://api.bybit.com",
			"bybit/trading":       "https://api.bybit.com",
			"hyperliquid/history": "https://api.hyperliquid.xyz/info",
			"hyperliquid/trading": "https://api.hyperliquid.xyz",
			"finam/history":       "https://api.finam.ru",
			"finam/trading":       "https://api.finam.ru",
		},
		secrets: map[string]string{"finam/token": os.Getenv("FINAM_TOKEN")},
		missing: map[string]bool{},
	}
}

func TestLiveBybitInstrumentAndCandles(t *testing.T) {
	smokeEnabled(t)
	client := quoteload.NewBybit(liveCredentials(t), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	instruments, err := client.Instruments(ctx)
	if err != nil {
		t.Fatalf("instruments: %v", err)
	}
	t.Logf("bybit instruments: %d", len(instruments))
	if len(instruments) < 100 {
		t.Errorf("instruments %d, want the whole linear perpetual list", len(instruments))
	}
	// A small recent window of one instrument proves request and parsing.
	to := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	candles, err := client.Candles(ctx, quoteload.CandlesRequest{
		Instrument: mustResolve(t, ctx, client, "BTCUSDT"),
		Timeframe:  quoteload.Minute,
		From:       to.Add(-30 * time.Minute),
		To:         to,
		Limit:      1000,
	})
	if err != nil {
		t.Fatalf("candles: %v", err)
	}
	t.Logf("bybit BTCUSDT %s..%s: %d candles", to.Add(-30*time.Minute), to, len(candles))
	if len(candles) == 0 {
		t.Fatal("no candles parsed from the live API")
	}
	for i, candle := range candles {
		if candle.Time.IsZero() || candle.Close <= 0 {
			t.Errorf("candle %d is empty: %+v", i, candle)
		}
		if i > 0 && candle.Time.Before(candles[i-1].Time) {
			t.Errorf("candle %d is out of order", i)
		}
	}
	// The daily timeframe round trip too.
	daily, err := client.Candles(ctx, quoteload.CandlesRequest{
		Instrument: mustResolve(t, ctx, client, "BTCUSDT"),
		Timeframe:  quoteload.Daily,
		From:       to.Add(-5 * 24 * time.Hour),
		To:         to,
		Limit:      1000,
	})
	if err != nil {
		t.Fatalf("daily candles: %v", err)
	}
	t.Logf("bybit BTCUSDT daily: %d candles, newest %s", len(daily), daily[len(daily)-1].Time)
	if len(daily) == 0 {
		t.Error("no daily candles parsed")
	}
}

func TestLiveHyperliquidInstrumentAndCandles(t *testing.T) {
	smokeEnabled(t)
	client := quoteload.NewHyperliquid(liveCredentials(t), nil)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	instruments, err := client.Instruments(ctx)
	if err != nil {
		t.Fatalf("instruments: %v", err)
	}
	t.Logf("hyperliquid instruments: %d", len(instruments))
	if len(instruments) < 50 {
		t.Errorf("instruments %d, want the live perpetual universe", len(instruments))
	}
	to := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	candles, err := client.Candles(ctx, quoteload.CandlesRequest{
		Instrument: mustResolve(t, ctx, client, "BTC"),
		Timeframe:  quoteload.Minute,
		From:       to.Add(-30 * time.Minute),
		To:         to,
		Limit:      5000,
	})
	if err != nil {
		t.Fatalf("candles: %v", err)
	}
	t.Logf("hyperliquid BTC %s..%s: %d candles", to.Add(-30*time.Minute), to, len(candles))
	if len(candles) == 0 {
		t.Fatal("no candles parsed from the live API")
	}
	if candles[0].Close <= 0 || candles[len(candles)-1].Volume < 0 {
		t.Errorf("candles parsed with empty fields: %+v", candles[0])
	}
	// The unknown coin path: the API answers HTTP 500 with the body "null".
	if _, err := client.Candles(ctx, quoteload.CandlesRequest{
		Instrument: quoteload.Instrument{ExternalSymbol: "NOTACOIN"},
		Timeframe:  quoteload.Minute,
		From:       to.Add(-time.Minute),
		To:         to,
	}); !errors.Is(err, quoteload.ErrRefused) {
		t.Errorf("unknown coin error %v, want a refusal", err)
	}
}

func TestLiveFinamAssets(t *testing.T) {
	smokeEnabled(t)
	token := strings.TrimSpace(os.Getenv("FINAM_TOKEN"))
	if token == "" {
		t.Skip("FINAM_TOKEN is not set: the Finam REST API needs an API token, " +
			"the same secret the platform connection stores")
	}
	creds := liveCredentials(t)
	creds.secrets["finam/token"] = token
	client := quoteload.NewFinam(creds, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	instruments, err := client.Instruments(ctx)
	if err != nil {
		t.Fatalf("instruments: %v", err)
	}
	t.Logf("finam instruments: %d", len(instruments))
	if len(instruments) == 0 {
		t.Fatal("no instruments parsed from the live API")
	}
	symbol := instruments[0].Symbol
	to := time.Now().UTC().Truncate(time.Minute).Add(-time.Minute)
	candles, err := client.Candles(ctx, quoteload.CandlesRequest{
		Instrument: instruments[0],
		Timeframe:  quoteload.Minute,
		From:       to.Add(-30 * time.Minute),
		To:         to,
		Limit:      1440,
	})
	if err != nil {
		t.Fatalf("candles: %v", err)
	}
	t.Logf("finam %s: %d candles of the last 30 minutes", symbol, len(candles))
	if len(candles) == 0 {
		t.Logf("no candles: the Moscow exchange may be closed")
	}
}

// TestLiveLoaderAgainstPostgres runs the whole loader over a live exchange and a
// live PostgreSQL, which is the production path end to end.
func TestLiveLoaderAgainstPostgres(t *testing.T) {
	smokeEnabled(t)
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	poolConfig, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	poolConfig.ConnConfig.RuntimeParams["search_path"] = "backtestthis"
	pool, err := pgxpool.NewWithConfig(t.Context(), poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(t.Context(), `TRUNCATE quotes, symbol_provider_mappings, symbols CASCADE`); err != nil {
		t.Skipf("quote tables are missing: %v", err)
	}
	store := quoteload.NewPgStore(pool)
	client := quoteload.NewHyperliquid(liveCredentials(t), nil)
	loader := quoteload.NewLoader(client, store)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	params := oneDay()
	cursor, err := loader.Load(ctx, "BTC", params, nil, &fakeReporter{})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cursor != nil {
		t.Fatalf("cursor %+v, want the one-day load finished", cursor)
	}
	var rows int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM quotes q JOIN symbols s ON s.id = q.symbol_id
		WHERE s.symbol = 'BTC' AND q."interval" = '1min'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	t.Logf("stored %d minute rows of the last day for BTC", rows)
	if rows == 0 {
		t.Error("the live load stored no candles")
	}
	// A second pass adds nothing: the load is idempotent against a live feed.
	if _, err := loader.Load(ctx, "BTC", params, nil, &fakeReporter{}); err != nil {
		t.Fatal(err)
	}
	var after int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM quotes q JOIN symbols s ON s.id = q.symbol_id
		WHERE s.symbol = 'BTC' AND q."interval" = '1min'`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != rows {
		t.Errorf("stored %d rows after the second pass, want the %d already held", after, rows)
	}
}

// oneDay is the params of a one-day quote load.
func oneDay() scheduler.QuoteParams {
	return scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}
}
