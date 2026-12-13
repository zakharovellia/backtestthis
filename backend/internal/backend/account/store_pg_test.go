package account_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
)

// newPgStore connects to TEST_DATABASE_URL with the backend's
// search_path and empties the provider tables. Without the variable the
// tests skip; apply sql/backend/*.sql first so the backtestthis schema
// has the provider tables.
func newPgStore(t *testing.T) (*account.PgStore, *pgxpool.Pool) {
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
	if _, err := pool.Exec(ctx, `TRUNCATE account_snapshots, provider_accounts,
		provider_connections, provider_connection_secrets, symbol_provider_mappings,
		execution_settings, provider_endpoints, provider_exchanges CASCADE`); err != nil {
		t.Skipf("provider tables are missing (apply sql/backend/*.sql): %v", err)
	}
	return account.NewPgStore(pool), pool
}

// pgAccount inserts one user, a personal finam connection, and an
// account, returning the account id.
func pgAccount(ctx context.Context, t *testing.T, pool *pgxpool.Pool, login string) uuid.UUID {
	t.Helper()
	var userID uuid.UUID
	err := pool.QueryRow(ctx,
		`INSERT INTO users (provider, provider_user_id, login, role, is_allowed)
		VALUES ('github', gen_random_uuid()::text, $1, 'trader', true) RETURNING id`, login).
		Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	var connectionID uuid.UUID
	err = pool.QueryRow(ctx,
		`INSERT INTO provider_connections (provider_code, user_id, label)
		VALUES ('finam', $1, 'test') RETURNING id`, userID).
		Scan(&connectionID)
	if err != nil {
		t.Fatalf("insert connection: %v", err)
	}
	var accountID uuid.UUID
	err = pool.QueryRow(ctx,
		`INSERT INTO provider_accounts (connection_id, provider_code, external_account_id, label, currency)
		VALUES ($1, 'finam', $2, 'test', 'RUB') RETURNING id`, connectionID, login).
		Scan(&accountID)
	if err != nil {
		t.Fatalf("insert account: %v", err)
	}
	return accountID
}

func TestPgSnapshotRoundTrip(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	accountID := pgAccount(ctx, t, pool, "pg-roundtrip")

	if _, exists, err := store.LatestSnapshotAt(ctx, accountID); exists || err != nil {
		t.Fatalf("empty account: exists=%v err=%v", exists, err)
	}
	equity, dayPnl, openPnl, marginPct := 1250000.5, -1500.25, 3200.75, 12.5
	if err := store.InsertSnapshot(ctx, accountID, account.Metrics{
		Equity: &equity, DayPnl: &dayPnl, OpenPnl: &openPnl, MarginPct: &marginPct,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.InsertSnapshot(ctx, accountID, account.Metrics{}); err != nil {
		t.Fatal(err)
	}
	createdAt, exists, err := store.LatestSnapshotAt(ctx, accountID)
	if err != nil || !exists {
		t.Fatalf("latest snapshot: exists=%v err=%v", exists, err)
	}
	if time.Since(createdAt) > time.Minute {
		t.Fatalf("created_at %v is not fresh", createdAt)
	}
	snapshots, err := store.History(ctx, accountID, time.Now().UTC().Add(-24*time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 2 {
		t.Fatalf("history = %d rows", len(snapshots))
	}
	fullRow := snapshots[0]
	if fullRow.Equity == nil || *fullRow.Equity != 1250000.5 {
		t.Fatalf("full metrics did not round trip: %+v", fullRow)
	}
	nilRow := snapshots[1]
	if nilRow.Equity != nil || nilRow.DayPnl != nil || nilRow.OpenPnl != nil || nilRow.MarginPct != nil {
		t.Fatalf("nil metrics did not round trip: %+v", nilRow)
	}
}

func TestPgHistoryFiltering(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	accountID := pgAccount(ctx, t, pool, "pg-filtering")

	now := time.Now().UTC()
	values := map[time.Duration]float64{
		-30 * time.Hour: 1,
		-2 * time.Hour:  2,
		-1 * time.Hour:  3,
	}
	for age, equity := range values {
		if _, err := pool.Exec(ctx,
			`INSERT INTO account_snapshots (account_id, equity, created_at)
			VALUES ($1, $2, $3)`, accountID, equity, now.Add(age)); err != nil {
			t.Fatal(err)
		}
	}
	window, err := store.History(ctx, accountID, now.Add(-24*time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(window) != 2 || *window[0].Equity != 2 || *window[1].Equity != 3 {
		t.Fatalf("window = %+v", window)
	}
	for i := 1; i < len(window); i++ {
		if window[i-1].CreatedAt.After(window[i].CreatedAt) {
			t.Fatalf("history not ascending: %+v", window)
		}
	}
	limited, err := store.History(ctx, accountID, now.Add(-24*time.Hour), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 || *limited[0].Equity != 3 {
		t.Fatalf("limit = %+v", limited)
	}
	other := pgAccount(ctx, t, pool, "pg-filtering-other")
	isolated, err := store.History(ctx, other, now.Add(-24*time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(isolated) != 0 {
		t.Fatalf("other account saw %d rows", len(isolated))
	}
}

func TestPgSnapshotIsolation(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	first := pgAccount(ctx, t, pool, "pg-isolated")
	second := pgAccount(ctx, t, pool, "pg-isolated-other")
	if first == second {
		t.Fatal("two accounts share one id")
	}
	snapshots, err := store.History(ctx, second, time.Now().UTC().Add(-24*time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 0 {
		t.Fatalf("other account saw %d rows", len(snapshots))
	}
}

func TestPgSnapshotCascadeOnAccountDelete(t *testing.T) {
	store, pool := newPgStore(t)
	ctx := context.Background()
	accountID := pgAccount(ctx, t, pool, "pg-cascade")

	equity := 5.0
	if err := store.InsertSnapshot(ctx, accountID, account.Metrics{Equity: &equity}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`DELETE FROM provider_accounts WHERE id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
	snapshots, err := store.History(ctx, accountID, time.Now().UTC().Add(-24*time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 0 {
		t.Fatalf("cascade left %d snapshots", len(snapshots))
	}
}
