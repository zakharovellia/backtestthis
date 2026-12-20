package live

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/runtimeclient"
)

// controlPool opens the throwaway PostgreSQL of the pg-backed tests and
// empties it; the live tables cascade from users.
func controlPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Skipf("cannot parse TEST_DATABASE_URL: %v", err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = "backtestthis"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Skipf("cannot connect to TEST_DATABASE_URL: %v", err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `TRUNCATE users CASCADE`); err != nil {
		t.Skipf("live tables are missing (apply sql/backend/*.sql): %v", err)
	}
	return pool
}

// controlRedis starts an in-process Redis for the watch marks and the quota.
func controlRedis(t *testing.T) *redis.Client {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { client.Close() })
	return client
}

// quoteUser inserts one session user of the live tests.
func quoteUser(t *testing.T, pool *pgxpool.Pool, login, role string) auth.User {
	t.Helper()
	var user auth.User
	err := pool.QueryRow(context.Background(), `
		INSERT INTO users (provider, provider_user_id, login, role, is_allowed)
		VALUES ('github', $1, $2, $3, true) RETURNING id, login, role, is_allowed`,
		login, login, role).Scan(&user.ID, &user.Login, &user.Role, &user.IsAllowed)
	if err != nil {
		t.Fatalf("insert user %s: %v", login, err)
	}
	return user
}

// runtimeSpec is one strategy_runtime row of a control test.
type runtimeSpec struct {
	userID      *uuid.UUID
	name        string
	status      string
	instruments string
	versionHash string
	accountID   *uuid.UUID
	timeframe   string
	lastBar     string
	mode        string
}

func insertRuntime(t *testing.T, pool *pgxpool.Pool, spec runtimeSpec) uuid.UUID {
	t.Helper()
	if spec.name == "" {
		spec.name = "Live"
	}
	if spec.status == "" {
		spec.status = "running"
	}
	if spec.instruments == "" {
		spec.instruments = "[]"
	}
	if spec.timeframe == "" {
		spec.timeframe = "1min"
	}
	if spec.lastBar == "" {
		spec.lastBar = "{}"
	}
	if spec.mode == "" {
		spec.mode = "autopilot"
	}
	var version *string
	if spec.versionHash != "" {
		version = &spec.versionHash
	}
	var id uuid.UUID
	err := pool.QueryRow(context.Background(), `
		INSERT INTO strategy_runtime
			(user_id, name, status, instruments, version_hash, account_id, timeframe, last_bar_at, execution_mode)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING id`,
		spec.userID, spec.name, spec.status, spec.instruments, version, spec.accountID,
		spec.timeframe, spec.lastBar, spec.mode).Scan(&id)
	if err != nil {
		t.Fatalf("insert runtime: %v", err)
	}
	return id
}

// insertVersion seeds the strategy and version rows a runtime hash points at.
func insertVersion(t *testing.T, pool *pgxpool.Pool, owner *uuid.UUID, hash string) {
	t.Helper()
	ctx := context.Background()
	var strategyID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO strategies (name, owner_user_id) VALUES ('Live strategy', $1) RETURNING id`,
		owner).Scan(&strategyID); err != nil {
		t.Fatalf("insert strategy: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO strategy_versions (version_hash, strategy_id, source) VALUES ($1, $2, 'return {}')`,
		hash, strategyID); err != nil {
		t.Fatalf("insert version: %v", err)
	}
}

// insertAccount seeds an active provider account owned by the user with the
// risk limits the gate reads.
func insertAccount(t *testing.T, pool *pgxpool.Pool, owner uuid.UUID, external string, maxDailyLoss *float64, maxPositions *int) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var connectionID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO provider_connections (provider_code, user_id, label)
		VALUES ('hyperliquid', $1, 'Test') RETURNING id`, owner).Scan(&connectionID); err != nil {
		t.Fatalf("insert connection: %v", err)
	}
	var accountID uuid.UUID
	if err := pool.QueryRow(ctx, `
		INSERT INTO provider_accounts
			(connection_id, provider_code, external_account_id, label, currency, risk_pct, max_daily_loss_pct, max_positions)
		VALUES ($1, 'hyperliquid', $2, 'Test', 'USDC', 1, $3, $4) RETURNING id`,
		connectionID, external, maxDailyLoss, maxPositions).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	return accountID
}

// insertPosition opens one position of the runtime.
func insertPosition(t *testing.T, pool *pgxpool.Pool, runtimeID uuid.UUID, symbol, side string, qty, entry float64, stopLoss, takeProfit *float64) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := pool.QueryRow(context.Background(), `
		INSERT INTO positions (status, symbol, strategy_id, strategy_name, side, qty, entry_price, stop_loss, take_profit, opened_at)
		VALUES ('open', $1, $2, 'Live', $3, $4, $5, $6, $7, now()) RETURNING id`,
		symbol, runtimeID, side, qty, entry, stopLoss, takeProfit).Scan(&id)
	if err != nil {
		t.Fatalf("insert position: %v", err)
	}
	return id
}

// insertSignalRow stores one live signal awaiting execution.
func insertSignalRow(t *testing.T, pool *pgxpool.Pool, runtimeID, userID uuid.UUID, symbol, action string, price float64) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := pool.QueryRow(context.Background(), `
		INSERT INTO live_signals
			(signal_key, strategy_runtime_id, user_id, symbol, bar_time, action, side, order_type,
			 reference_price, status)
		VALUES ($1, $2, $3, $4, now(), $5, 'long', 'market', $6, 'confirmed')
		RETURNING id`, uuid.NewString(), runtimeID, userID, symbol, action, price).Scan(&id)
	if err != nil {
		t.Fatalf("insert signal: %v", err)
	}
	return id
}

// fakeRuntime answers /internal/v1/live/on_bar from a scripted handler and
// records every request.
type fakeRuntime struct {
	mu       sync.Mutex
	requests []map[string]any
	handle   func(body map[string]any) (int, string)
}

func newFakeRuntime(t *testing.T, handle func(body map[string]any) (int, string)) (*runtimeclient.Client, *fakeRuntime) {
	t.Helper()
	fake := &fakeRuntime{handle: handle}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		fake.mu.Lock()
		fake.requests = append(fake.requests, body)
		fake.mu.Unlock()
		status, payload := fake.handle(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(server.Close)
	return runtimeclient.New(server.URL), fake
}

func (f *fakeRuntime) seen() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]map[string]any, len(f.requests))
	copy(out, f.requests)
	return out
}

// barAnswer renders the runtime's live answer for one bar.
func barAnswer(datetime string, close float64, actions ...string) string {
	joined := ""
	for i, action := range actions {
		if i > 0 {
			joined += ","
		}
		joined += action
	}
	return `{"ok":true,"bar":{"datetime":"` + datetime + `","close":` +
		strconv.FormatFloat(close, 'g', -1, 64) + `},"actions":[` + joined + `]}`
}

// fakeControlAccounts answers the Risk Gate metrics without a provider call.
type fakeControlAccounts struct {
	mu      sync.Mutex
	summary account.Summary
	err     error
	asked   int
	actor   auth.Actor
}

func (f *fakeControlAccounts) Summary(_ context.Context, actor auth.Actor, _ uuid.UUID) (account.Summary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	f.actor = actor
	return f.summary, f.err
}

func (f *fakeControlAccounts) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked
}

// lastActor is the actor of the newest Summary call.
func (f *fakeControlAccounts) lastActor() auth.Actor {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.actor
}

func floatPtr(v float64) *float64 { return &v }
func intPtr(v int) *int           { return &v }
