package live_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/live"
)

func newPgStore(t *testing.T) (*live.PgStore, *pgxpool.Pool) {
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
	if _, err := pool.Exec(ctx, `TRUNCATE users CASCADE`); err != nil {
		t.Skipf("live tables are missing (apply sql/backend/*.sql): %v", err)
	}
	return live.NewPgStore(pool), pool
}

func pgUser(ctx context.Context, t *testing.T, pool *pgxpool.Pool, login string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (provider, provider_user_id, login, role, is_allowed)
		VALUES ('github', $1, $2, 'trader', true) RETURNING id`, login, login).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestStrategyOwnershipAndReads(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool, "pg-live-owner")
	other := pgUser(ctx, t, pool, "pg-live-other")
	strategyID := uuid.New()
	_, err := pool.Exec(ctx,
		`INSERT INTO strategy_runtime (id, user_id, name, status, instruments)
		VALUES ($1, $2, 'Breakout', 'running', '[{"symbol":"SBER","timeframe":null}]')`,
		strategyID, owner)
	if err != nil {
		t.Fatal(err)
	}

	strategies, err := store.ListStrategies(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(strategies) != 1 || strategies[0].Name != "Breakout" || strategies[0].Status != "running" {
		t.Fatalf("strategies %+v", strategies)
	}
	if got := strategies[0].Instruments; len(got) != 1 || got[0].Symbol != "SBER" || got[0].Timeframe != nil {
		t.Fatalf("instruments %+v", got)
	}
	if _, err := pool.Exec(ctx,
		`UPDATE strategy_runtime SET status = 'paused' WHERE id = $1`, strategyID); err != nil {
		t.Fatal(err)
	}

	if _, err := store.Strategy(ctx, other, strategyID); err == nil {
		t.Fatalf("foreign strategy resolved")
	}
	active, err := store.ActiveStrategies(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].Status != "paused" {
		t.Fatalf("active strategies %+v", active)
	}
	stopped := uuid.New()
	_, err = pool.Exec(ctx,
		`INSERT INTO strategy_runtime (id, user_id, name, status) VALUES ($1, $2, 'Idle', 'stopped')`, stopped, owner)
	if err != nil {
		t.Fatal(err)
	}
	active, err = store.ActiveStrategies(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 {
		t.Fatalf("active strategies %+v, want only the running one", active)
	}
}

func TestControlMutations(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool, "pg-live-mutations")
	strategyID := uuid.New()
	_, err := pool.Exec(ctx,
		`INSERT INTO strategy_runtime (id, user_id, name, status, error, requires_manual)
		VALUES ($1, $2, 'Restart', 'stopped', 'worker crashed', true)`, strategyID, owner)
	if err != nil {
		t.Fatal(err)
	}

	paused, err := store.PauseStrategy(ctx, owner, strategyID)
	if err != nil {
		t.Fatal(err)
	}
	if !paused.Paused || paused.Status != "paused" {
		t.Fatalf("pause outcome %+v", paused)
	}

	resumed, err := store.ResumeStrategy(ctx, owner, strategyID)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Paused || resumed.Status != "running" {
		t.Fatalf("resume outcome %+v", resumed)
	}

	restarted, err := store.RestartStrategy(ctx, owner, strategyID)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.Error != nil || restarted.RequiresManual || restarted.Paused || restarted.Status != "running" {
		t.Fatalf("restart outcome %+v", restarted)
	}
	if restarted.HeartbeatAt == nil || time.Since(*restarted.HeartbeatAt) > time.Minute {
		t.Fatalf("restart heartbeat %v", restarted.HeartbeatAt)
	}

	if _, err := store.PauseStrategy(ctx, owner, uuid.New()); err != live.ErrNotFound {
		t.Fatalf("unknown strategy %v, want ErrNotFound", err)
	}
}

func TestSetInstrumentsRoundtrip(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool, "pg-live-instruments")
	strategyID := uuid.New()
	_, err := pool.Exec(ctx,
		`INSERT INTO strategy_runtime (id, user_id, name) VALUES ($1, $2, 'Instruments')`, strategyID, owner)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := store.SetInstruments(ctx, owner, strategyID, []live.Instrument{
		{Symbol: "SBER"}, {Symbol: "GAZP", Timeframe: strPtr("1min")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.Instruments; len(got) != 2 || got[1].Timeframe == nil || *got[1].Timeframe != "1min" {
		t.Fatalf("instruments %+v", got)
	}
	_, err = store.SetInstruments(ctx, owner, uuid.New(), nil)
	if err != live.ErrNotFound {
		t.Fatalf("foreign set %v, want ErrNotFound", err)
	}
}

func TestPnlPointsWindow(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool, "pg-live-pnl")
	strategyID := uuid.New()
	_, err := pool.Exec(ctx,
		`INSERT INTO strategy_runtime (id, user_id, name) VALUES ($1, $2, 'Pnl')`, strategyID, owner)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 150; i++ {
		if _, err := pool.Exec(ctx,
			`INSERT INTO strategy_pnl_points (strategy_id, at, pnl_pct)
			VALUES ($1, $2, $3)`, strategyID, time.Unix(int64(1700000000+i*60), 0), float64(i)); err != nil {
			t.Fatal(err)
		}
	}
	points, err := store.PnlPoints(ctx, []uuid.UUID{strategyID}, 100)
	if err != nil {
		t.Fatal(err)
	}
	got := points[strategyID]
	if len(got) != 100 {
		t.Fatalf("points %d, want 100", len(got))
	}
	if got[0].PnlPct != 50 || got[len(got)-1].PnlPct != 149 {
		t.Fatalf("points window %+v..%+v, want 50..149 oldest first", got[0], got[len(got)-1])
	}
	empty, err := store.PnlPoints(ctx, nil, 100)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty ids %v %v", empty, err)
	}
}

func TestListPositionsOwnership(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool, "pg-live-positions")
	stranger := pgUser(ctx, t, pool, "pg-live-positions-stranger")
	strategyID := uuid.New()
	foreignID := uuid.New()
	_, err := pool.Exec(ctx,
		`INSERT INTO strategy_runtime (id, user_id, name) VALUES ($1, $2, 'Positions'), ($3, $4, 'Foreign')`,
		strategyID, owner, foreignID, stranger)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx,
		`INSERT INTO positions (status, symbol, strategy_id, strategy_name, side, qty, entry_price, opened_at)
		VALUES
		('open', 'SBER', $1, 'Breakout', 'long', 10, 100, now()),
		('open', 'GAZP', $2, 'Foreign', 'short', 5, 50, now())`,
		strategyID, foreignID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO positions (status, symbol, strategy_id, strategy_name, side, qty, entry_price, opened_at)
		VALUES ('open', 'LONELY', NULL, 'Orphan', 'long', 1, 1, now())`); err != nil {
		t.Fatal(err)
	}

	positions, err := store.ListPositions(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(positions) != 1 || positions[0].Symbol != "SBER" || positions[0].StrategyID == nil {
		t.Fatalf("positions %+v, want only the owned one", positions)
	}
}

func TestJournalFiltersAndPaging(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool, "pg-live-journal")
	strategyID := uuid.New()
	_, err := pool.Exec(ctx,
		`INSERT INTO strategy_runtime (id, user_id, name) VALUES ($1, $2, 'Journal')`, strategyID, owner)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		kind := "event"
		if i%3 == 1 {
			kind = "order"
		} else if i%3 == 2 {
			kind = "closed"
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO execution_journal (kind, strategy_id, symbol, message, created_at)
			VALUES ($1, $2, $3, $4, $5)`, kind, &strategyID, "SBER", "entry", base.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}

	entries, total, err := store.Journal(ctx, live.JournalFilter{Limit: 100, Offset: 0})
	if err != nil {
		t.Fatal(err)
	}
	if total != 6 || len(entries) != 6 {
		t.Fatalf("journal %d entries, total %d", len(entries), total)
	}
	if entries[0].ID < entries[len(entries)-1].ID {
		t.Fatalf("journal order is not newest first: %v", entries)
	}

	kind := "order"
	entries, total, err = store.Journal(ctx, live.JournalFilter{Kind: &kind, Limit: 100, Offset: 0})
	if err != nil || total != 2 || len(entries) != 2 {
		t.Fatalf("kind filter entries %d total %d err %v", len(entries), total, err)
	}

	from := base.Add(time.Hour)
	to := base.Add(3 * time.Hour)
	entries, total, err = store.Journal(ctx, live.JournalFilter{From: &from, To: &to, Limit: 100, Offset: 0})
	if err != nil || total != 2 {
		t.Fatalf("date filter entries %d total %d err %v", len(entries), total, err)
	}

	entries, total, err = store.Journal(ctx, live.JournalFilter{Limit: 2, Offset: 5})
	if err != nil || total != 6 || len(entries) != 1 {
		t.Fatalf("last page entries %d total %d err %v", len(entries), total, err)
	}
	entries, total, err = store.Journal(ctx, live.JournalFilter{Limit: 2, Offset: 10})
	if err != nil || total != 6 || len(entries) != 0 {
		t.Fatalf("beyond the end entries %d total %d err %v", len(entries), total, err)
	}

	badKind := "bogus"
	_, total, err = store.Journal(ctx, live.JournalFilter{Kind: &badKind, Limit: 100, Offset: 0})
	if err != nil || total != 0 {
		t.Fatalf("unknown kind must filter to nothing: %d %v", total, err)
	}
}

func TestJournalScopedToOwner(t *testing.T) {
	ctx := context.Background()
	store, pool := newPgStore(t)
	owner := pgUser(ctx, t, pool, "pg-journal-scope-owner")
	other := pgUser(ctx, t, pool, "pg-journal-scope-other")
	ownerStrategy := uuid.New()
	otherStrategy := uuid.New()
	for _, row := range []struct {
		id   uuid.UUID
		user uuid.UUID
	}{{ownerStrategy, owner}, {otherStrategy, other}} {
		if _, err := pool.Exec(ctx,
			`INSERT INTO strategy_runtime (id, user_id, name) VALUES ($1, $2, 'Scoped')`, row.id, row.user); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO execution_journal (kind, strategy_id, symbol, message) VALUES
			('event', $1, 'SBER', 'owned entry'),
			('event', $2, 'SBER', 'foreign entry'),
			('event', NULL, 'SBER', 'unattributed entry')`, ownerStrategy, otherStrategy); err != nil {
		t.Fatal(err)
	}

	entries, total, err := store.Journal(ctx, live.JournalFilter{UserID: &owner, Limit: 100, Offset: 0})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(entries) != 1 || entries[0].Message != "owned entry" {
		t.Fatalf("owner journal %+v, total %d; want only the owned entry", entries, total)
	}
	if entries, total, err = store.Journal(ctx, live.JournalFilter{UserID: &other, Limit: 100, Offset: 0}); err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(entries) != 1 || entries[0].Message != "foreign entry" {
		t.Fatalf("other journal %+v, total %d; want only the other entry", entries, total)
	}
	if _, total, err = store.Journal(ctx, live.JournalFilter{Limit: 100, Offset: 0}); err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("unscoped journal total %d, want the whole table", total)
	}
}
