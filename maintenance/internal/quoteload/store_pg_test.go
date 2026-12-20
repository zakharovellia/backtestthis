package quoteload_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	vaultpkg "github.com/zakharovellia/backtestthis/backend/internal/backend/vault"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// newPgStore connects to TEST_DATABASE_URL with the backend's search_path and
// empties the catalog and quote tables for the quote loader. Without the
// variable the tests skip, so the unit suite still runs anywhere.
func newPgStore(t *testing.T) (*quoteload.PgStore, *pgxpool.Pool) {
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
		`TRUNCATE quotes, symbol_provider_mappings, symbols, provider_connection_secrets,
			provider_connections CASCADE`); err != nil {
		t.Skipf("quote tables are missing: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO exchanges (code, timezone, is_24_7)
		VALUES ('BYBIT', 'UTC', true), ('HYPERLIQUID', 'UTC', true), ('MOEX', 'Europe/Moscow', false)
		ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatalf("seed exchanges: %v", err)
	}
	return quoteload.NewPgStore(pool), pool
}

func TestPgStoreUpsertIsIdempotentAndRefreshesPrices(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := t.Context()
	ensured, err := store.EnsureInstruments(ctx, "bybit", []quoteload.Instrument{{
		Exchange: "BYBIT", Symbol: "BTCUSDT", ExternalSymbol: "BTCUSDT",
	}})
	if err != nil || len(ensured) != 1 {
		t.Fatalf("ensure: %v %d", err, len(ensured))
	}
	symbolID := ensured[0].ID
	at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	first := []quoteload.Candle{
		{Time: at, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10},
		{Time: at.Add(time.Minute), Open: 1.5, High: 3, Low: 1, Close: 2.5, Volume: 20},
	}
	stored, err := store.UpsertCandles(ctx, symbolID, quoteload.Minute, first)
	if err != nil || stored != 2 {
		t.Fatalf("first upsert: %v %d", err, stored)
	}
	// The same rows again, with a corrected price on the first: the primary key
	// is (symbol_id, interval, datetime), so the statement refreshes rather than
	// duplicates.
	corrected := []quoteload.Candle{
		{Time: at, Open: 9, High: 9, Low: 9, Close: 9, Volume: 9},
		first[1],
	}
	if _, err := store.UpsertCandles(ctx, symbolID, quoteload.Minute, corrected); err != nil {
		t.Fatal(err)
	}
	bounds, err := store.Bounds(ctx, symbolID, quoteload.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !bounds.Exists || !bounds.Oldest.Equal(at) || !bounds.Newest.Equal(at.Add(time.Minute)) {
		t.Fatalf("bounds %+v, want the two stored minutes", bounds)
	}
	rows, err := storeInstrumentRows(t, symbolID, quoteload.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Errorf("rows %d, want the two distinct minutes", rows)
	}
	var closePrice float64
	pool := poolOf(t, store)
	if err := pool.QueryRow(ctx, `SELECT close::float8 FROM quotes
		WHERE symbol_id = $1 AND "interval" = '1min' AND datetime = $2`, symbolID, at).Scan(&closePrice); err != nil {
		t.Fatal(err)
	}
	if closePrice != 9 {
		t.Errorf("close %v, want the corrected price", closePrice)
	}
}

func TestPgStoreUpsertCollapsesDuplicateInstants(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := t.Context()
	ensured, err := store.EnsureInstruments(ctx, "bybit", []quoteload.Instrument{{
		Exchange: "BYBIT", Symbol: "BTCUSDT", ExternalSymbol: "BTCUSDT",
	}})
	if err != nil || len(ensured) != 1 {
		t.Fatalf("ensure: %v %d", err, len(ensured))
	}
	symbolID := ensured[0].ID
	at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	// An exchange can repeat a boundary bar, and two sub-minute answers
	// truncate to the same minute: the same key twice in one statement is
	// SQLSTATE 21000 unless the store collapses it first.
	duplicated := []quoteload.Candle{
		{Time: at, Open: 1, High: 2, Low: 0.5, Close: 1.5, Volume: 10},
		{Time: at.Add(time.Minute), Open: 1.5, High: 3, Low: 1, Close: 2.5, Volume: 20},
		{Time: at, Open: 9, High: 9, Low: 9, Close: 9, Volume: 9},
	}
	stored, err := store.UpsertCandles(ctx, symbolID, quoteload.Minute, duplicated)
	if err != nil {
		t.Fatalf("upsert with duplicate instants: %v", err)
	}
	if stored != 2 {
		t.Errorf("stored %d rows, want the two distinct minutes", stored)
	}
	rows, err := storeInstrumentRows(t, symbolID, quoteload.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Errorf("rows %d, want the two distinct minutes", rows)
	}
	var open, closePrice float64
	pool := poolOf(t, store)
	if err := pool.QueryRow(ctx, `SELECT open::float8, close::float8 FROM quotes
		WHERE symbol_id = $1 AND "interval" = '1min' AND datetime = $2`,
		symbolID, at).Scan(&open, &closePrice); err != nil {
		t.Fatal(err)
	}
	if open != 9 || closePrice != 9 {
		t.Errorf("open %v close %v, want the last candle's values", open, closePrice)
	}
}

func TestPgStoreInstrumentResolvesTheProviderMapping(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := t.Context()
	if _, err := store.EnsureInstruments(ctx, "finam", []quoteload.Instrument{
		{Exchange: "MOEX", Symbol: "SBER", ExternalSymbol: "SBER", ExternalMarket: "MISX"},
	}); err != nil {
		t.Fatal(err)
	}
	instrument, ok, err := store.Instrument(ctx, "finam", "SBER")
	if err != nil || !ok {
		t.Fatalf("instrument: %v %v", ok, err)
	}
	if instrument.ExternalMarket != "MISX" || instrument.Exchange != "MOEX" {
		t.Errorf("instrument %+v, want the provider mapping", instrument)
	}
	// A second provider maps the same catalog row: the mapping is per provider.
	if _, ok, err := store.Instrument(ctx, "bybit", "SBER"); err != nil || ok {
		t.Errorf("bybit resolved a Finam symbol: %v %v", ok, err)
	}
}

func TestPgStoreEnsureIsIdempotent(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := t.Context()
	instruments := []quoteload.Instrument{
		{Exchange: "HYPERLIQUID", Symbol: "BTC", ExternalSymbol: "BTC"},
		{Exchange: "HYPERLIQUID", Symbol: "ETH", ExternalSymbol: "ETH"},
	}
	first, err := store.EnsureInstruments(ctx, "hyperliquid", instruments)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.EnsureInstruments(ctx, "hyperliquid", instruments)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 2 || len(second) != 2 {
		t.Fatalf("ensured %d then %d", len(first), len(second))
	}
	for i := range first {
		if first[i].ID != second[i].ID {
			t.Errorf("%s got a new id on the second call", first[i].Symbol)
		}
	}
	// One mapping per (symbol, provider, external symbol).
	rows, err := storeInstrumentRows(t, first[0].ID, quoteload.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Errorf("rows %d, want no candles yet", rows)
	}
}

func TestPgStoreEndpointAndSecret(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, `INSERT INTO provider_endpoints (provider_code, channel, protocol, url)
		VALUES ('bybit', 'history', 'rest', 'https://api.bybit.com')
		ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE SET url = EXCLUDED.url`); err != nil {
		t.Fatal(err)
	}
	url, ok, err := store.Endpoint(ctx, "bybit", "history")
	if err != nil || !ok || url != "https://api.bybit.com" {
		t.Fatalf("endpoint %q %v %v", url, ok, err)
	}
	if _, ok, err := store.Endpoint(ctx, "no-such-provider", "history"); err != nil || ok {
		t.Errorf("an unset endpoint resolved: %v %v", ok, err)
	}
	secret, ok, err := store.ServiceSecret(ctx, "finam", "token")
	if err != nil || ok || secret != "" {
		t.Fatalf("secret %q %v %v, want a missing connection", secret, ok, err)
	}
}

// poolOf opens a second pool for the assertions that read a column the Store
// interface does not expose.
func poolOf(t *testing.T, _ *quoteload.PgStore) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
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
	return pool
}

// storeInstrumentRows counts the stored candles of one instrument and timeframe.
func storeInstrumentRows(t *testing.T, symbolID uuid.UUID, tf quoteload.Timeframe) (int, error) {
	t.Helper()
	pool := poolOf(t, nil)
	var rows int
	err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM quotes WHERE symbol_id = $1 AND "interval" = $2`,
		symbolID, string(tf)).Scan(&rows)
	return rows, err
}

func TestPgStoreServiceSecretOpensTheSealedToken(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := t.Context()
	const key = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	vault, err := vaultpkg.NewFromBase64(key)
	if err != nil {
		t.Fatal(err)
	}
	connectionID := uuid.New()
	if _, err := pool.Exec(ctx,
		`INSERT INTO provider_connections (id, provider_code, user_id, label) VALUES ($1, 'finam', NULL, 'Platform')`,
		connectionID); err != nil {
		t.Skipf("provider connection tables are missing: %v", err)
	}
	nonce, ciphertext, version := vault.Seal(connectionID, "token", "api-token-value")
	if _, err := pool.Exec(ctx,
		`INSERT INTO provider_connection_secrets (connection_id, field_key, key_version, nonce, ciphertext)
		VALUES ($1, 'token', $2, $3, $4)`,
		connectionID, version, nonce, ciphertext); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ServiceSecret(ctx, "finam", "token"); !errors.Is(err, quoteload.ErrNotConfigured) {
		t.Errorf("error %v, want the missing vault reported as configuration", err)
	}
	secret, ok, err := store.WithSecrets(vault).ServiceSecret(ctx, "finam", "token")
	if err != nil || !ok {
		t.Fatalf("secret: %v %v", ok, err)
	}
	if secret != "api-token-value" {
		t.Errorf("secret %q, want the decrypted token", secret)
	}
}

func TestPgStoreInstrumentMatchesFinamTickerWithMIC(t *testing.T) {
	store, _ := newPgStore(t)
	ctx := t.Context()
	if _, err := store.EnsureInstruments(ctx, "finam", []quoteload.Instrument{
		{Exchange: "MOEX", Symbol: "SBER", ExternalSymbol: "SBER", ExternalMarket: "MISX"},
		{Exchange: "MOEX", Symbol: "SBERF", ExternalSymbol: "SBERF", ExternalMarket: "RTSX"},
	}); err != nil {
		t.Fatal(err)
	}
	for query, wantMarket := range map[string]string{
		"SBER@MISX":  "MISX",
		"SBERF@RTSX": "RTSX",
	} {
		got, ok, err := store.Instrument(ctx, "finam", query)
		if err != nil || !ok {
			t.Fatalf("Instrument(%q): ok=%v err=%v", query, ok, err)
		}
		if got.ExternalMarket != wantMarket {
			t.Errorf("Instrument(%q) market %q, want %q", query, got.ExternalMarket, wantMarket)
		}
	}
}
