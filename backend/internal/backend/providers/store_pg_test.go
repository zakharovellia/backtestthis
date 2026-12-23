package providers_test

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/vault"
)

// newPgStore connects to TEST_DATABASE_URL with the backend's search_path
// and empties the provider tables. Without the variable the tests skip;
// apply sql/backend/*.sql first so the backtestthis schema has the
// provider tables.
func newPgStore(t *testing.T) (*providers.PgStore, *pgxpool.Pool) {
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
	if _, err := pool.Exec(ctx, `TRUNCATE provider_accounts, provider_connections,
		symbol_provider_mappings, execution_settings, provider_endpoints, provider_exchanges CASCADE`); err != nil {
		t.Skipf("provider tables are missing (apply 004_providers.sql): %v", err)
	}
	return providers.NewPgStore(pool), pool
}

// pgVault builds the test vault.
func pgVault(t *testing.T) *vault.Vault {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	v, err := vault.NewFromBase64(base64.StdEncoding.EncodeToString(key))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// pgProvider inserts one provider row.
func pgProvider(ctx context.Context, t *testing.T, pool *pgxpool.Pool, code string) {
	t.Helper()
	_, err := pool.Exec(ctx,
		`INSERT INTO providers (code, name) VALUES ($1, $1) ON CONFLICT (code) DO NOTHING`, code)
	if err != nil {
		t.Fatalf("insert provider: %v", err)
	}
}

// pgUser inserts one user and returns its id.
func pgUser(ctx context.Context, t *testing.T, pool *pgxpool.Pool, login, role string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := pool.QueryRow(ctx,
		`INSERT INTO users (provider, provider_user_id, login, role, is_allowed)
		VALUES ('github', gen_random_uuid()::text, $1, $2, true) RETURNING id`, login, role).
		Scan(&id)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return id
}

func TestConnectionRoundTrip(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	pgProvider(ctx, t, pool, "finam")
	userID := pgUser(ctx, t, pool, "pg-conn-owner", "trader")
	v := pgVault(t)

	connection := providers.Connection{
		ProviderCode: "finam",
		UserID:       &userID,
		Label:        "Личный finam",
		Settings:     map[string]string{"profile": "prod"},
		IsActive:     true,
	}
	created, err := store.InsertConnection(ctx, connection, nil)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == uuid.Nil {
		t.Fatal("no id assigned")
	}
	nonce, ciphertext, keyVersion := v.Seal(created.ID, "token", "finam-secret")
	created, err = store.UpdateConnection(ctx, created, []providers.SealedSecret{{
		FieldKey: "token", KeyVersion: keyVersion, Nonce: nonce, Ciphertext: ciphertext, UpdatedAt: time.Now(),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}

	loaded, secrets, err := store.GetConnection(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Label != "Личный finam" || loaded.OwnerLogin != "pg-conn-owner" || loaded.IsService() {
		t.Fatalf("loaded = %+v", loaded)
	}
	if loaded.Settings["profile"] != "prod" {
		t.Fatalf("settings = %v", loaded.Settings)
	}
	if len(secrets) != 1 || secrets[0].FieldKey != "token" {
		t.Fatalf("secrets = %+v", secrets)
	}
	plaintext, err := v.Open(loaded.ID, secrets[0].FieldKey, secrets[0].KeyVersion, secrets[0].Nonce, secrets[0].Ciphertext)
	if err != nil || plaintext != "finam-secret" {
		t.Fatalf("plaintext = %q err = %v", plaintext, err)
	}

	// Visibility: the owner sees it, another user and a non-admin do not.
	own, err := store.ListConnections(ctx, providers.Viewer{UserID: userID})
	if err != nil || len(own) != 1 {
		t.Fatalf("own list = %v err = %v", own, err)
	}
	other := pgUser(ctx, t, pool, "pg-conn-other", "trader")
	foreign, err := store.ListConnections(ctx, providers.Viewer{UserID: other})
	if err != nil || len(foreign) != 0 {
		t.Fatalf("foreign list = %v err = %v", foreign, err)
	}
}

func TestServiceConnectionUnique(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	pgProvider(ctx, t, pool, "finam")

	first := providers.Connection{ProviderCode: "finam", Label: "Платформа", IsActive: true}
	if _, err := store.InsertConnection(ctx, first, nil); err != nil {
		t.Fatal(err)
	}
	second := providers.Connection{ProviderCode: "finam", Label: "Дубль", IsActive: true}
	if _, err := store.InsertConnection(ctx, second, nil); !errors.Is(err, providers.ErrConflict) {
		t.Fatalf("second service connection err = %v, want ErrConflict", err)
	}
}

func TestSecretMergeAndDelete(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	pgProvider(ctx, t, pool, "hyperliquid")
	v := pgVault(t)

	created, err := store.InsertConnection(ctx, providers.Connection{
		ProviderCode: "hyperliquid", Label: "HL", Settings: map[string]string{},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	nonce, ciphertext, keyVersion := v.Seal(created.ID, "agent_private_key", "hl-key")
	updated, err := store.UpdateConnection(ctx, loadedAs(created), []providers.SealedSecret{{
		FieldKey: "agent_private_key", KeyVersion: keyVersion, Nonce: nonce, Ciphertext: ciphertext, UpdatedAt: time.Now(),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, secrets, err := store.GetConnection(ctx, updated.ID)
	if err != nil || len(secrets) != 1 {
		t.Fatalf("secrets after set = %v err = %v", secrets, err)
	}

	updated, err = store.UpdateConnection(ctx, loadedAs(updated), nil, []string{"agent_private_key"})
	if err != nil {
		t.Fatal(err)
	}
	_, secrets, err = store.GetConnection(ctx, updated.ID)
	if err != nil || len(secrets) != 0 {
		t.Fatalf("secrets after clear = %v err = %v", secrets, err)
	}
}

func TestAccountLifecycle(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	pgProvider(ctx, t, pool, "finam")
	userID := pgUser(ctx, t, pool, "pg-acc-owner", "trader")

	created, err := store.InsertConnection(ctx, providers.Connection{
		ProviderCode: "finam", UserID: &userID, Label: "Личный", IsActive: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	first, err := store.InsertAccount(ctx, providers.Account{
		ConnectionID:      created.ID,
		ProviderCode:      "finam",
		ExternalAccountID: "A1",
		Label:             "Основной",
		Currency:          "RUB",
		IsActive:          true,
		RiskPct:           1.0,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Idempotency: the same external id returns the same row.
	existing, found, err := store.FindAccountByExternal(ctx, "finam", "A1")
	if err != nil || !found || existing.ID != first.ID {
		t.Fatalf("find = %+v found=%v err=%v", existing, found, err)
	}

	// Limits update with clears.
	loss := 5.5
	positions := 3
	if _, err := store.UpdateAccountLimits(ctx, first.ID, providers.LimitsUpdate{
		RiskPct:         2.5,
		MaxDailyLossPct: &loss,
		MaxPositions:    &positions,
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.GetAccount(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.RiskPct != 2.5 || loaded.MaxDailyLossPct == nil || *loaded.MaxDailyLossPct != 5.5 || loaded.MaxPositions == nil || *loaded.MaxPositions != 3 {
		t.Fatalf("limits = %+v", loaded)
	}
	if _, err := store.UpdateAccountLimits(ctx, first.ID, providers.LimitsUpdate{RiskPct: 2.5}); err != nil {
		t.Fatal(err)
	}
	loaded, err = store.GetAccount(ctx, first.ID)
	if err != nil || loaded.MaxDailyLossPct != nil || loaded.MaxPositions != nil {
		t.Fatalf("cleared limits = %+v err = %v", loaded, err)
	}

	// Visibility follows the connection owner.
	accounts, err := store.ListAccounts(ctx, providers.Viewer{UserID: userID})
	if err != nil || len(accounts) != 1 {
		t.Fatalf("own accounts = %v err = %v", accounts, err)
	}
	other := pgUser(ctx, t, pool, "pg-acc-other", "trader")
	foreign, err := store.ListAccounts(ctx, providers.Viewer{UserID: other})
	if err != nil || len(foreign) != 0 {
		t.Fatalf("foreign accounts = %v err = %v", foreign, err)
	}

	// Execution settings guard.
	if _, err := pool.Exec(ctx,
		`INSERT INTO execution_settings (account_id) VALUES ($1)`, first.ID); err != nil {
		t.Fatal(err)
	}
	guarded, err := store.AccountHasExecutionSettings(ctx, first.ID)
	if err != nil || !guarded {
		t.Fatalf("execution settings guard = %v err = %v", guarded, err)
	}
}

func TestSyncInstrumentsCounters(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	pgProvider(ctx, t, pool, "finam")

	// The catalog is shared with the other modules' fixtures; the sync
	// test needs it empty.
	if _, err := pool.Exec(ctx, `TRUNCATE symbols CASCADE`); err != nil {
		t.Fatal(err)
	}

	_, err := pool.Exec(ctx,
		`INSERT INTO exchanges (code, timezone) VALUES ('MOEX', 'Europe/Moscow')
		ON CONFLICT (code) DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}

	stock := "stock"
	first := []providers.FetchedInstrument{
		{Symbol: "SBER", Exchange: "MOEX", Type: &stock, Market: strPtr("MOEX")},
		{Symbol: "GAZP", Exchange: "MOEX", Type: &stock},
		{Symbol: "VTBR", Exchange: "MOEX", Type: &stock},
	}
	counters, err := store.SyncInstruments(ctx, "finam", first)
	if err != nil {
		t.Fatal(err)
	}
	if counters.Created != 3 || counters.Updated != 0 || counters.Deactivated != 0 || counters.Total != 3 {
		t.Fatalf("first sync = %+v", counters)
	}

	// Unchanged rows are neither created nor updated.
	counters, err = store.SyncInstruments(ctx, "finam", first)
	if err != nil {
		t.Fatal(err)
	}
	if counters.Created != 0 || counters.Updated != 0 || counters.Deactivated != 0 {
		t.Fatalf("no-op sync = %+v", counters)
	}

	// A shortened list soft-deactivates the disappeared symbol and its
	// mapping, and never deletes rows.
	counters, err = store.SyncInstruments(ctx, "finam", first[:2])
	if err != nil {
		t.Fatal(err)
	}
	if counters.Deactivated != 1 || counters.Created != 0 || counters.Updated != 0 {
		t.Fatalf("shortened sync = %+v", counters)
	}
	var symbolActive, mappingActive bool
	if err := pool.QueryRow(ctx,
		`SELECT s.is_active FROM symbols s WHERE s.exchange_code='MOEX' AND s.symbol='VTBR'`).Scan(&symbolActive); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`SELECT m.is_active FROM symbol_provider_mappings m
		JOIN symbols s ON s.id = m.symbol_id
		WHERE s.symbol = 'VTBR' AND m.provider_code = 'finam'`).Scan(&mappingActive); err != nil {
		t.Fatal(err)
	}
	if symbolActive || mappingActive {
		t.Fatalf("VTBR not soft-deactivated: symbol=%v mapping=%v", symbolActive, mappingActive)
	}

	// Reappearing instruments reactivate the rows.
	if _, err := store.SyncInstruments(ctx, "finam", first); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx,
		`SELECT s.is_active FROM symbols s WHERE s.exchange_code='MOEX' AND s.symbol='VTBR'`).Scan(&symbolActive); err != nil {
		t.Fatal(err)
	}
	if !symbolActive {
		t.Fatal("VTBR not reactivated")
	}

	// InstrumentCounts counts active mappings per provider.
	counts, err := store.InstrumentCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if counts["finam"] != 3 {
		t.Fatalf("counts = %v", counts)
	}

	// Spec fields are stored and nil incoming values preserve already stored specs.
	fut := "FUTURES"
	tick := 0.001
	point := 8.49048
	lot := 1.0
	counters, err = store.SyncInstruments(ctx, "finam", []providers.FetchedInstrument{
		{Symbol: "NGZ6", Exchange: "MOEX", Type: &fut, TickSize: &tick, PointValue: &point, LotSize: &lot},
	})
	if err != nil {
		t.Fatal(err)
	}
	if counters.Created != 1 {
		t.Fatalf("expected NGZ6 created, got %+v", counters)
	}
	// Re-sync with nil specs must not wipe stored tick_size / point_value / lot_size.
	counters, err = store.SyncInstruments(ctx, "finam", []providers.FetchedInstrument{
		{Symbol: "NGZ6", Exchange: "MOEX", Type: &fut},
	})
	if err != nil {
		t.Fatal(err)
	}
	if counters.Updated != 0 {
		t.Fatalf("nil specs should be no-op, got %+v", counters)
	}
	var gotTick, gotPoint, gotLot *float64
	if err := pool.QueryRow(ctx,
		`SELECT tick_size, point_value, lot_size FROM symbols WHERE exchange_code='MOEX' AND symbol='NGZ6'`,
	).Scan(&gotTick, &gotPoint, &gotLot); err != nil {
		t.Fatal(err)
	}
	if gotTick == nil || *gotTick != tick || gotPoint == nil || *gotPoint != point || gotLot == nil || *gotLot != lot {
		t.Fatalf("stored specs = (%v, %v, %v), want (%v, %v, %v)", gotTick, gotPoint, gotLot, tick, point, lot)
	}
}

func TestActiveEndpoint(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	pgProvider(ctx, t, pool, "bybit")

	if _, err := pool.Exec(ctx,
		`INSERT INTO provider_endpoints (provider_code, channel, url) VALUES ('bybit', 'quotes', 'wss://example.test')`); err != nil {
		t.Fatal(err)
	}
	url, ok, err := store.ActiveEndpoint(ctx, "bybit", "quotes")
	if err != nil || !ok || url != "wss://example.test" {
		t.Fatalf("endpoint = %q ok=%v err=%v", url, ok, err)
	}
	if _, ok, err := store.ActiveEndpoint(ctx, "bybit", "trading"); err != nil || ok {
		t.Fatalf("missing channel ok=%v err=%v", ok, err)
	}
}

func loadedAs(c providers.Connection) providers.Connection {
	return c
}

func strPtr(s string) *string { return &s }
