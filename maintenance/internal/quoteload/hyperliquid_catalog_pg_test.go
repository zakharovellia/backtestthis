package quoteload_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	vaultpkg "github.com/zakharovellia/backtestthis/backend/internal/backend/vault"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// hyperliquidMetaMixedCase mirrors the live POST /info type=meta answer: the
// exchange spells some coins in mixed case (kPEPE) and others in the plain
// upper case, plus one delisted coin the sync must skip.
const hyperliquidMetaMixedCase = `{"universe":[
 {"name":"kPEPE","szDecimals":0},
 {"name":"BTC","szDecimals":5},
 {"name":"MATIC","szDecimals":1,"isDelisted":true}
]}`

// zeroVaultKey is a base64 32-byte key: the sync decrypts no secret for a
// public catalog, so the vault only has to exist.
const zeroVaultKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

// newHyperliquidPgStore is newPgStore plus the rows the Hyperliquid
// instrument sync and the quote loader both need: the provider and the two
// REST endpoints the stub answers.
func newHyperliquidPgStore(t *testing.T, endpoint string) (*quoteload.PgStore, *pgxpool.Pool) {
	t.Helper()
	store, pool := newPgStore(t)
	for _, statement := range []string{
		`INSERT INTO providers (code, name, quote_load) VALUES ('hyperliquid', 'Hyperliquid', true)
		 ON CONFLICT (code) DO UPDATE SET quote_load = true`,
		`INSERT INTO provider_endpoints (provider_code, channel, protocol, url)
		 VALUES ('hyperliquid', 'trading', 'rest', '` + endpoint + `')
		 ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE
		 SET url = EXCLUDED.url, protocol = EXCLUDED.protocol`,
		`INSERT INTO provider_endpoints (provider_code, channel, protocol, url)
		 VALUES ('hyperliquid', 'history', 'rest', '` + endpoint + `')
		 ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE
		 SET url = EXCLUDED.url, protocol = EXCLUDED.protocol`,
	} {
		if _, err := pool.Exec(t.Context(), statement); err != nil {
			t.Skipf("provider tables are missing (apply sql/backend/*.sql): %v", err)
		}
	}
	return store, pool
}

// hyperliquidStub answers the meta universe and minute candles for whatever
// coin it is asked about, recording every coin of a candle request so a test
// can prove the exchange was queried in its own casing.
func hyperliquidStub(t *testing.T, coins *[]string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Type string `json:"type"`
			Req  struct {
				Coin string `json:"coin"`
			} `json:"req"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("body: %v", err)
			return
		}
		switch payload.Type {
		case "meta":
			_, _ = w.Write([]byte(hyperliquidMetaMixedCase))
		case "candleSnapshot":
			*coins = append(*coins, payload.Req.Coin)
			_, _ = w.Write([]byte(`[
			 {"t":1797000000000,"o":"1","h":"2","l":"0.5","c":"1.5","v":"10"},
			 {"t":1797000060000,"o":"1.5","h":"2.5","l":"1","c":"2","v":"20"}
			]`))
		default:
			t.Errorf("unexpected payload %+v", payload)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// catalogRow is one symbols row with its Hyperliquid mapping.
type catalogRow struct {
	Symbol   string
	External string
	Active   bool
}

// hyperliquidCatalog reads the Hyperliquid catalog sorted by symbol.
func hyperliquidCatalog(t *testing.T, pool *pgxpool.Pool) []catalogRow {
	t.Helper()
	rows, err := pool.Query(t.Context(),
		`SELECT s.symbol, m.external_symbol, s.is_active
		FROM symbols s
		JOIN symbol_provider_mappings m ON m.symbol_id = s.id
		WHERE s.exchange_code = 'HYPERLIQUID' AND m.provider_code = 'hyperliquid'
		ORDER BY s.symbol`)
	if err != nil {
		t.Fatalf("read catalog: %v", err)
	}
	defer rows.Close()
	found := []catalogRow{}
	for rows.Next() {
		var row catalogRow
		if err := rows.Scan(&row.Symbol, &row.External, &row.Active); err != nil {
			t.Fatalf("scan catalog: %v", err)
		}
		found = append(found, row)
	}
	return found
}

// syncHyperliquidCatalog runs the backend's Hyperliquid instrument sync the
// way the startup refresh does.
func syncHyperliquidCatalog(t *testing.T, pool *pgxpool.Pool) providers.SyncCounters {
	t.Helper()
	vault, err := vaultpkg.NewFromBase64(zeroVaultKey)
	if err != nil {
		t.Fatalf("vault: %v", err)
	}
	store := providers.NewPgStore(pool)
	counters, err := providers.NewService(store, vault, providers.NewProber(store), nil).
		SyncInstruments(t.Context(), "hyperliquid")
	if err != nil {
		t.Fatalf("sync instruments: %v", err)
	}
	return counters
}

// TestHyperliquidMixedCaseCoinKeepsOneCanonicalSymbol is the cross-module
// contract of a Hyperliquid symbol: the instrument sync and the quote loader
// agree on one upper-cased symbols.symbol, the exchange's own casing (kPEPE)
// lives in external_symbol, a sync after a load neither duplicates nor
// deactivates the row holding the loaded candles, and the exchange is always
// queried with the coin it spelled itself.
func TestHyperliquidMixedCaseCoinKeepsOneCanonicalSymbol(t *testing.T) {
	var coins []string
	server := hyperliquidStub(t, &coins)
	store, pool := newHyperliquidPgStore(t, server.URL)

	if counters := syncHyperliquidCatalog(t, pool); counters.Created != 2 {
		t.Fatalf("first sync = %+v, want the two live coins created", counters)
	}
	want := []catalogRow{{"BTC", "BTC", true}, {"KPEPE", "kPEPE", true}}
	if got := hyperliquidCatalog(t, pool); !sameCatalogRows(got, want) {
		t.Fatalf("catalog after the sync = %+v, want %+v", got, want)
	}

	// A quote load of the canonical symbol resolves the existing mapping
	// instead of creating a row of the exchange casing, and asks the exchange
	// for kPEPE.
	loader := quoteload.NewLoader(quoteload.NewHyperliquid(store, server.Client()), store).
		WithClock(fakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))).WithBudget(0)
	if _, err := loader.Load(t.Context(), "KPEPE",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}, nil, &fakeReporter{}); err != nil {
		t.Fatalf("load KPEPE: %v", err)
	}
	if len(coins) == 0 {
		t.Fatal("the load never queried candles")
	}
	for _, coin := range coins {
		if coin != "kPEPE" {
			t.Errorf("candles queried %q, want the exchange casing kPEPE", coin)
		}
	}
	var exchangeCased int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM symbols WHERE exchange_code = 'HYPERLIQUID' AND symbol <> upper(symbol)`).
		Scan(&exchangeCased); err != nil {
		t.Fatal(err)
	}
	if exchangeCased != 0 {
		t.Fatalf("%d symbols rows in the exchange casing, want the one canonical KPEPE row", exchangeCased)
	}
	if got := hyperliquidCatalog(t, pool); !sameCatalogRows(got, want) {
		t.Fatalf("catalog after the load = %+v, want %+v", got, want)
	}

	// The candles hang off the canonical row and survive the next catalog
	// sync: the exchange still lists the coin, so nothing is deactivated.
	var candles int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM quotes q
		JOIN symbols s ON s.id = q.symbol_id
		WHERE s.exchange_code = 'HYPERLIQUID' AND s.symbol = 'KPEPE' AND q."interval" = '1min'`).
		Scan(&candles); err != nil {
		t.Fatal(err)
	}
	if candles == 0 {
		t.Fatal("the load stored no candles on the canonical KPEPE row")
	}
	if again := syncHyperliquidCatalog(t, pool); again.Created != 0 || again.Updated != 0 || again.Deactivated != 0 {
		t.Fatalf("second sync = %+v, want a no-op", again)
	}
	var kept int
	if err := pool.QueryRow(t.Context(),
		`SELECT count(*) FROM quotes q
		JOIN symbols s ON s.id = q.symbol_id
		WHERE s.exchange_code = 'HYPERLIQUID' AND s.symbol = 'KPEPE'
			AND q."interval" = '1min' AND s.is_active`).
		Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != candles {
		t.Fatalf("%d candles left on an active row after the second sync, want %d", kept, candles)
	}
}

// sameCatalogRows compares two catalog snapshots.
func sameCatalogRows(got, want []catalogRow) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// TestHyperliquidCatalogSyncKeepsTheLoadedRow is the other order of the same
// contract: a quote load creates the catalog row before the instrument sync
// ever runs. The sync then has to recognise that row as the same instrument
// instead of writing a second one in the exchange casing and soft-deactivating
// the row the loaded candles hang off.
func TestHyperliquidCatalogSyncKeepsTheLoadedRow(t *testing.T) {
	var coins []string
	server := hyperliquidStub(t, &coins)
	store, pool := newHyperliquidPgStore(t, server.URL)
	ctx := t.Context()

	loader := quoteload.NewLoader(quoteload.NewHyperliquid(store, server.Client()), store).
		WithClock(fakeClock(time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))).WithBudget(0)
	if _, err := loader.Load(ctx, "KPEPE",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}, nil, &fakeReporter{}); err != nil {
		t.Fatalf("load KPEPE: %v", err)
	}
	var loaded int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM quotes q
		JOIN symbols s ON s.id = q.symbol_id
		WHERE s.exchange_code = 'HYPERLIQUID' AND s.symbol = 'KPEPE'`).Scan(&loaded); err != nil {
		t.Fatal(err)
	}
	if loaded == 0 {
		t.Fatal("the load stored no candles")
	}

	counters := syncHyperliquidCatalog(t, pool)
	if counters.Created != 1 || counters.Deactivated != 0 {
		t.Fatalf("sync after the load = %+v, want only the unseen BTC created", counters)
	}
	if got, want := hyperliquidCatalog(t, pool), []catalogRow{{"BTC", "BTC", true}, {"KPEPE", "kPEPE", true}}; !sameCatalogRows(got, want) {
		t.Fatalf("catalog after the sync = %+v, want %+v", got, want)
	}
	var kept int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM quotes q
		JOIN symbols s ON s.id = q.symbol_id
		WHERE s.exchange_code = 'HYPERLIQUID' AND s.symbol = 'KPEPE' AND s.is_active`).Scan(&kept); err != nil {
		t.Fatal(err)
	}
	if kept != loaded {
		t.Fatalf("%d candles on an active row, want the %d the load wrote", kept, loaded)
	}
}

// TestHyperliquidCatalogSyncRepairsTheLegacyExchangeCasedRow pins the
// upgrade path: a database synced before the canonical casing existed holds
// a kPEPE row from the instrument sync next to the KPEPE row the loader
// wrote, with the loader's mapping deactivated by the old sync. The next
// sync has to reactivate the canonical row and leave its candles on an active
// symbol, deactivating only the stray exchange-cased duplicate.
func TestHyperliquidCatalogSyncRepairsTheLegacyExchangeCasedRow(t *testing.T) {
	var coins []string
	server := hyperliquidStub(t, &coins)
	_, pool := newHyperliquidPgStore(t, server.URL)
	ctx := t.Context()

	// The old instrument sync: the exchange casing in symbols.symbol.
	var legacyID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO symbols (exchange_code, symbol, is_active) VALUES ('HYPERLIQUID', 'kPEPE', false)
		 RETURNING id`).Scan(&legacyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO symbol_provider_mappings (symbol_id, provider_code, external_symbol)
		 VALUES ($1, 'hyperliquid', 'kPEPE')`, legacyID); err != nil {
		t.Fatal(err)
	}
	// The loader's canonical row with its candles and a deactivated mapping.
	var canonicalID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO symbols (exchange_code, symbol, is_active) VALUES ('HYPERLIQUID', 'KPEPE', true)
		 RETURNING id`).Scan(&canonicalID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO symbol_provider_mappings (symbol_id, provider_code, external_symbol, is_active)
		 VALUES ($1, 'hyperliquid', 'kPEPE', false)`, canonicalID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO quotes (symbol_id, "interval", datetime, open, high, low, close, volume)
		 VALUES ($1, '1min', '2026-12-13T11:00:00Z', 1, 2, 0.5, 1.5, 10)`, canonicalID); err != nil {
		t.Fatal(err)
	}

	syncHyperliquidCatalog(t, pool)

	var active int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM quotes q
		 JOIN symbols s ON s.id = q.symbol_id
		 JOIN symbol_provider_mappings m ON m.symbol_id = s.id AND m.provider_code = 'hyperliquid'
		 WHERE s.symbol = 'KPEPE' AND s.is_active AND m.is_active`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active != 1 {
		t.Fatalf("%d candles on an active canonical mapping after the sync, want 1", active)
	}
	var canonicalRows int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM symbols WHERE exchange_code = 'HYPERLIQUID' AND symbol = 'KPEPE'`).Scan(&canonicalRows); err != nil {
		t.Fatal(err)
	}
	if canonicalRows != 1 {
		t.Fatalf("%d KPEPE rows, want the one the candles hang off", canonicalRows)
	}
	var legacyActive bool
	if err := pool.QueryRow(ctx,
		`SELECT is_active FROM symbols WHERE exchange_code = 'HYPERLIQUID' AND symbol = 'kPEPE'`).Scan(&legacyActive); err != nil {
		t.Fatal(err)
	}
	if legacyActive {
		t.Fatal("the stray exchange-cased row is still active")
	}
}
