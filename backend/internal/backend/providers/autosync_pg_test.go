package providers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
)

// newCatalogPgPool connects to TEST_DATABASE_URL the way the provider
// tests do, but without truncating the endpoint seed: this test owns the
// two public endpoints it points at stubs.
func newCatalogPgPool(t *testing.T) *pgxpool.Pool {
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
	// Other suites truncate the exchanges table, so this test seeds the
	// rows its catalog sync needs rather than assuming the init seed.
	for _, statement := range []string{
		`TRUNCATE symbol_provider_mappings, symbols CASCADE`,
		`INSERT INTO exchanges (code, timezone, is_24_7) VALUES
		 ('BYBIT', 'UTC', true), ('HYPERLIQUID', 'UTC', true)
		 ON CONFLICT (code) DO NOTHING`,
		`INSERT INTO providers (code, name) VALUES ('bybit', 'Bybit'), ('hyperliquid', 'Hyperliquid')
		 ON CONFLICT (code) DO NOTHING`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Skipf("catalog tables are missing (apply sql/backend/*.sql): %v", err)
		}
	}
	return pool
}

// TestAutoSyncPopulatesCatalog proves the post-deploy path end to end over
// real PostgreSQL: the startup refresh reads both public listings and
// lands them in symbols and symbol_provider_mappings, the panel counters
// see them, and a second pass is a no-op.
func TestAutoSyncPopulatesCatalog(t *testing.T) {
	pool := newCatalogPgPool(t)
	ctx := context.Background()

	bybitStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v5/market/instruments-info" {
			t.Errorf("bybit path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"retCode":0,"retMsg":"OK","result":{"list":[
		 {"symbol":"BTCUSDT","contractType":"LinearPerpetual","status":"Trading"},
		 {"symbol":"ETHUSDT","contractType":"LinearPerpetual","status":"Trading"},
		 {"symbol":"BTCUSDT-25DEC26","contractType":"LinearFutures","status":"Trading"},
		 {"symbol":"OLDUSDT","contractType":"LinearPerpetual","status":"Settled"}
		],"nextPageCursor":""}}`))
	}))
	defer bybitStub.Close()
	hyperliquidStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"universe":[
		 {"name":"BTC","szDecimals":5},
		 {"name":"ETH","szDecimals":4},
		 {"name":"MATIC","szDecimals":1,"isDelisted":true}
		]}`))
	}))
	defer hyperliquidStub.Close()

	for _, endpoint := range []struct{ provider, url string }{
		{"bybit", bybitStub.URL},
		{"hyperliquid", hyperliquidStub.URL},
	} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO provider_endpoints (provider_code, channel, protocol, url)
			VALUES ($1, 'trading', 'rest', $2)
			ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE
			SET url = EXCLUDED.url, protocol = EXCLUDED.protocol`,
			endpoint.provider, endpoint.url); err != nil {
			t.Fatal(err)
		}
	}

	store := providers.NewPgStore(pool)
	svc := providers.NewService(store, pgVault(t), providers.NewProber(store), nil)

	first := svc.SyncPublicCatalogs(ctx)
	if len(first) != 2 {
		t.Fatalf("first pass synced %v, want both public providers", first)
	}
	if counters := first["bybit"]; counters.Total != 2 || counters.Created != 2 || counters.Deactivated != 0 {
		t.Fatalf("bybit first pass = %+v", counters)
	}
	if counters := first["hyperliquid"]; counters.Total != 2 || counters.Created != 2 || counters.Deactivated != 0 {
		t.Fatalf("hyperliquid first pass = %+v", counters)
	}

	counts, err := store.InstrumentCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts["bybit"] != 2 || counts["hyperliquid"] != 2 {
		t.Fatalf("panel counts = %v", counts)
	}

	var bybitSymbols, mappingSymbols int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM symbols WHERE exchange_code = 'BYBIT' AND is_active`).Scan(&bybitSymbols); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM symbol_provider_mappings m
		JOIN symbols s ON s.id = m.symbol_id
		WHERE m.provider_code = 'bybit' AND m.is_active
		  AND m.external_symbol = s.symbol AND s.exchange_code = 'BYBIT'`).Scan(&mappingSymbols); err != nil {
		t.Fatal(err)
	}
	if bybitSymbols != 2 || mappingSymbols != 2 {
		t.Fatalf("bybit symbols = %d, mappings = %d, want 2 and 2", bybitSymbols, mappingSymbols)
	}
	var delisted int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM symbols WHERE symbol IN ('OLDUSDT', 'BTCUSDT-25DEC26', 'MATIC')`).Scan(&delisted); err != nil {
		t.Fatal(err)
	}
	if delisted != 0 {
		t.Fatalf("%d non-tradable rows reached the catalog", delisted)
	}

	// A second pass changes nothing: no new rows, no updates, no
	// deactivations, and the counters stay put.
	second := svc.SyncPublicCatalogs(ctx)
	for code, counters := range second {
		if counters.Created != 0 || counters.Updated != 0 || counters.Deactivated != 0 || counters.Total != 2 {
			t.Fatalf("%s second pass = %+v", code, counters)
		}
	}
	if len(second) != 2 {
		t.Fatalf("second pass synced %v", second)
	}
	again, err := store.InstrumentCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if again["bybit"] != 2 || again["hyperliquid"] != 2 {
		t.Fatalf("panel counts after rerun = %v", again)
	}
}
