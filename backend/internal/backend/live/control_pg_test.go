package live

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
)

// fixedClock pins the coordinator clock, so the expected closed bar is stable.
func fixedClock(at time.Time) func() time.Time {
	return func() time.Time { return at }
}

// TestKeepWatchRenewsRunningStrategies proves fix 1: the coordinator renews
// streamer:watch for the symbols of active strategies, so the streamer keeps
// the feed open with no browser chart attached.
func TestKeepWatchRenewsRunningStrategies(t *testing.T) {
	pool := controlPool(t)
	rdb := controlRedis(t)
	owner := quoteUser(t, pool, "watch-owner", "trader")
	now := time.Date(2026, 12, 3, 10, 17, 30, 0, time.UTC)
	insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		status:      "running",
		instruments: `[{"symbol":"SBER","timeframe":"1min"},{"symbol":"GAZP","timeframe":"1min"}]`,
	})
	insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		status:      "paused",
		instruments: `[{"symbol":"LKOH","timeframe":"1min"}]`,
	})
	insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		status:      "stopped",
		instruments: `[{"symbol":"GMKN","timeframe":"1min"}]`,
	})

	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Tick: time.Second})
	svc.now = fixedClock(now)
	svc.keepWatch(context.Background())

	marks, err := rdb.HGetAll(context.Background(), watchKey).Result()
	if err != nil {
		t.Fatalf("read watch marks: %v", err)
	}
	for _, symbol := range []string{"SBER", "GAZP", "LKOH"} {
		mark, ok := marks[symbol]
		if !ok {
			t.Fatalf("%s has no watch mark: %v", symbol, marks)
		}
		if mark != jsonInt(now.Unix()) {
			t.Fatalf("%s mark %q, want %d", symbol, mark, now.Unix())
		}
	}
	if _, ok := marks["GMKN"]; ok {
		t.Fatalf("a stopped strategy must not keep a watch mark: %v", marks)
	}
}

// TestTickRenewsWatch proves the keepalive rides the coordinator tick, which
// is what rescues the feed when no browser stream renews the marks.
func TestTickRenewsWatch(t *testing.T) {
	pool := controlPool(t)
	rdb := controlRedis(t)
	owner := quoteUser(t, pool, "tick-watch", "trader")
	insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		status:      "running",
		instruments: `[{"symbol":"SBER","timeframe":"1min"}]`,
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Tick: time.Second})
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	marks, err := rdb.HGetAll(context.Background(), watchKey).Result()
	if err != nil {
		t.Fatalf("read watch marks: %v", err)
	}
	if _, ok := marks["SBER"]; !ok {
		t.Fatalf("tick did not renew the watch mark: %v", marks)
	}
}

// TestTickSkipsStaleBar proves fix 2: when the runtime answers with an
// already-processed bar (the exchange is closed), the coordinator neither
// re-fires the actions under a fabricated bar time nor moves the cursor.
func TestTickSkipsStaleBar(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "stale-owner", "trader")
	hash := "stale-version-hash"
	insertVersion(t, pool, &owner.ID, hash)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	// The last processed bar is 10:28; the closed bar of this tick is 10:29.
	lastBar := jsonRawInt64(t, now.Add(-2*time.Minute).Unix())
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"SBER","timeframe":"1min"}]`,
		lastBar:     lastBar,
	})
	// The runtime is stuck on the 10:28 bar: its venue has no 10:29 print.
	runtimeClient, fake := newFakeRuntime(t, func(map[string]any) (int, string) {
		return 200, barAnswer(now.Add(-2*time.Minute).Format(time.RFC3339), 100,
			`{"action":"enter","side":"long","stop_loss":95}`)
	})
	svc := NewControl(ControlConfig{Pool: pool, Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if seen := fake.seen(); len(seen) != 1 {
		t.Fatalf("runtime calls %d, want 1", len(seen))
	}
	var signals int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM live_signals WHERE strategy_runtime_id=$1`, runtimeID).Scan(&signals); err != nil {
		t.Fatalf("count signals: %v", err)
	}
	if signals != 0 {
		t.Fatalf("a stale bar produced %d signals, want 0", signals)
	}
	var stored map[string]float64
	if err := pool.QueryRow(context.Background(),
		`SELECT last_bar_at FROM strategy_runtime WHERE id=$1`, runtimeID).Scan(&stored); err != nil {
		t.Fatalf("read cursor: %v", err)
	}
	if stored["SBER"] != float64(now.Add(-2*time.Minute).Unix()) {
		t.Fatalf("cursor %v, want the stale bar %d kept",
			stored["SBER"], now.Add(-2*time.Minute).Unix())
	}
}

// TestTickAdvancesCursorToRuntimeBar proves fix 2 the other way: a fresh bar
// moves the cursor to the bar the runtime actually returned.
func TestTickAdvancesCursorToRuntimeBar(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "fresh-owner", "trader")
	hash := "fresh-version-hash"
	insertVersion(t, pool, &owner.ID, hash)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"SBER","timeframe":"1min"}]`,
	})
	bar := now.Add(-time.Minute)
	runtimeClient, fake := newFakeRuntime(t, func(map[string]any) (int, string) {
		return 200, barAnswer(bar.Format(time.RFC3339), 100, `{"action":"enter","side":"long","stop_loss":95}`)
	})
	svc := NewControl(ControlConfig{Pool: pool, Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if seen := fake.seen(); len(seen) != 1 {
		t.Fatalf("runtime calls %d, want 1", len(seen))
	}
	var stored map[string]float64
	if err := pool.QueryRow(context.Background(),
		`SELECT last_bar_at FROM strategy_runtime WHERE id=$1`, runtimeID).Scan(&stored); err != nil {
		t.Fatalf("read cursor: %v", err)
	}
	if stored["SBER"] != float64(bar.Unix()) {
		t.Fatalf("cursor %v, want %d", stored["SBER"], bar.Unix())
	}
}

// TestTickContinuesAfterOneRuntimeFails proves fix 5: a failing runtime does
// not abort the others, and the cursors that did advance are persisted.
func TestTickContinuesAfterOneRuntimeFails(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "partial-owner", "trader")
	brokenHash, healthyHash := "broken-version-hash", "healthy-version-hash"
	insertVersion(t, pool, &owner.ID, brokenHash)
	insertVersion(t, pool, &owner.ID, healthyHash)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		name:        "Broken",
		versionHash: brokenHash,
		instruments: `[{"symbol":"BROKEN","timeframe":"1min"}]`,
	})
	healthyID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		name:        "Healthy",
		versionHash: healthyHash,
		instruments: `[{"symbol":"SBER","timeframe":"1min"}]`,
	})
	bar := now.Add(-time.Minute)
	runtimeClient, _ := newFakeRuntime(t, func(body map[string]any) (int, string) {
		if body["symbol"] == "BROKEN" {
			return 500, `{"detail":"strategy blew up"}`
		}
		return 200, barAnswer(bar.Format(time.RFC3339), 100)
	})
	svc := NewControl(ControlConfig{Pool: pool, Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	err := svc.Tick(context.Background())
	if err == nil {
		t.Fatal("a failing runtime must be reported, got a clean tick")
	}
	var stored map[string]float64
	if err := pool.QueryRow(context.Background(),
		`SELECT last_bar_at FROM strategy_runtime WHERE id=$1`, healthyID).Scan(&stored); err != nil {
		t.Fatalf("read cursor: %v", err)
	}
	if stored["SBER"] != float64(bar.Unix()) {
		t.Fatalf("healthy cursor %v, want %d despite the other runtime failing",
			stored["SBER"], bar.Unix())
	}
}

// TestTickKeepsCursorsOfEarlierInstruments proves fix 5 inside one runtime:
// a later instrument failing to evaluate must not lose the cursor the earlier
// instrument already advanced.
func TestTickKeepsCursorsOfEarlierInstruments(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "partial-instrument", "trader")
	hash := "partial-instrument-hash"
	insertVersion(t, pool, &owner.ID, hash)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"AAA","timeframe":"1min"},{"symbol":"BBB","timeframe":"1min"}]`,
	})
	bar := now.Add(-time.Minute)
	runtimeClient, _ := newFakeRuntime(t, func(body map[string]any) (int, string) {
		if body["symbol"] == "BBB" {
			return 500, `{"detail":"indicator exploded"}`
		}
		return 200, barAnswer(bar.Format(time.RFC3339), 100)
	})
	svc := NewControl(ControlConfig{Pool: pool, Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	tickErr := svc.Tick(context.Background())
	var stored map[string]float64
	if err := pool.QueryRow(context.Background(),
		`SELECT last_bar_at FROM strategy_runtime WHERE id=$1`, runtimeID).Scan(&stored); err != nil {
		t.Fatalf("read cursor: %v", err)
	}
	if stored["AAA"] != float64(bar.Unix()) {
		t.Fatalf("cursor of the succeeded instrument %v, want %d",
			stored["AAA"], bar.Unix())
	}
	if tickErr == nil {
		t.Fatal("the failing instrument must be reported")
	}
	if _, ok := stored["BBB"]; ok {
		t.Fatalf("the failing instrument must not advance its cursor: %v", stored)
	}
}

// TestExecuteSignalModifyRoutesToPosition proves fix 3: move_sl_be and
// modify_sl_tp update the open position and never book an entry order.
func TestExecuteSignalModifyRoutesToPosition(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "modify-owner", "trader")
	accountID := insertAccount(t, pool, owner.ID, "modify-account", nil, nil)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:    &owner.ID,
		accountID: &accountID,
	})
	positionID := insertPosition(t, pool, runtimeID, "SBER", "long", 10, 100, floatPtr(95))

	entry := 100.0
	stop := 95.0
	sig := &signalRecord{
		ID:        insertSignalRow(t, pool, runtimeID, owner.ID, "SBER", "modify_sl_tp", entry),
		RuntimeID: runtimeID, Symbol: "SBER", Side: "long", Action: "modify_sl_tp",
		OrderType: "market", ReferencePrice: entry, StopLoss: &stop,
	}
	svc := NewControl(ControlConfig{Pool: pool, Tick: time.Second})
	if got := svc.executeSignal(context.Background(), sig); got == "" {
		t.Fatal("no outcome text")
	}

	var stopLoss *float64
	if err := pool.QueryRow(context.Background(),
		`SELECT stop_loss::float8 FROM positions WHERE id=$1`, positionID).Scan(&stopLoss); err != nil {
		t.Fatalf("read position: %v", err)
	}
	if stopLoss == nil || *stopLoss != stop {
		t.Fatalf("stop_loss %v, want %v", stopLoss, stop)
	}
	var orders int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM live_orders WHERE strategy_runtime_id=$1`, runtimeID).Scan(&orders); err != nil {
		t.Fatalf("count orders: %v", err)
	}
	if orders != 0 {
		t.Fatalf("a stop move booked %d orders, want 0", orders)
	}
	var positions int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM positions WHERE strategy_id=$1`, runtimeID).Scan(&positions); err != nil {
		t.Fatalf("count positions: %v", err)
	}
	if positions != 1 {
		t.Fatalf("positions %d, want the single modified one", positions)
	}
	var status string
	if err := pool.QueryRow(context.Background(),
		`SELECT status FROM live_signals WHERE id=$1`, sig.ID).Scan(&status); err != nil {
		t.Fatalf("read signal: %v", err)
	}
	if status != "executed" {
		t.Fatalf("signal status %q, want executed", status)
	}
}

// TestExecuteSignalModifyWithoutPositionRejects proves the modify path stays
// fail-closed: no open position means no order and a rejected signal.
func TestExecuteSignalModifyWithoutPositionRejects(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "modify-empty", "trader")
	accountID := insertAccount(t, pool, owner.ID, "modify-empty-account", nil, nil)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:    &owner.ID,
		accountID: &accountID,
	})
	stop := 95.0
	sig := &signalRecord{
		ID:        insertSignalRow(t, pool, runtimeID, owner.ID, "SBER", "modify_sl_tp", 100),
		RuntimeID: runtimeID, Symbol: "SBER", Side: "long", Action: "modify_sl_tp",
		OrderType: "market", ReferencePrice: 100, StopLoss: &stop,
	}
	svc := NewControl(ControlConfig{Pool: pool, Tick: time.Second})
	svc.executeSignal(context.Background(), sig)

	var orders int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM live_orders WHERE strategy_runtime_id=$1`, runtimeID).Scan(&orders); err != nil {
		t.Fatalf("count orders: %v", err)
	}
	if orders != 0 {
		t.Fatalf("a rejected modify booked %d orders, want 0", orders)
	}
	var status string
	if err := pool.QueryRow(context.Background(),
		`SELECT status FROM live_signals WHERE id=$1`, sig.ID).Scan(&status); err != nil {
		t.Fatalf("read signal: %v", err)
	}
	if status != "rejected" {
		t.Fatalf("signal status %q, want rejected", status)
	}
}

// TestRiskGateWithoutSnapshot proves fix 3: the daily-loss gate reads fresh
// metrics from the account service even though nobody ever wrote an
// account_snapshots row, so the limit actually trips.
func TestRiskGateWithoutSnapshot(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "gate-owner", "trader")
	limit := 5.0
	accountID := insertAccount(t, pool, owner.ID, "gate-account", &limit, nil)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:    &owner.ID,
		accountID: &accountID,
	})
	var snapshots int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM account_snapshots WHERE account_id=$1`, accountID).Scan(&snapshots); err != nil {
		t.Fatalf("count snapshots: %v", err)
	}
	if snapshots != 0 {
		t.Fatalf("the fixture must start without a snapshot, got %d", snapshots)
	}
	accounts := &fakeControlAccounts{summary: account.Summary{
		Equity: floatPtr(10000), DayPnl: floatPtr(-800),
	}}
	svc := NewControl(ControlConfig{Pool: pool, Accounts: accounts, Tick: time.Second})
	svc.now = fixedClock(time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC))
	stop := 95.0
	sig := &signalRecord{
		ID:        insertSignalRow(t, pool, runtimeID, owner.ID, "SBER", "enter", 100),
		RuntimeID: runtimeID, Symbol: "SBER", Side: "long", Action: "enter",
		OrderType: "market", ReferencePrice: 100, StopLoss: &stop,
	}
	outcome := svc.executeSignal(context.Background(), sig)
	if accounts.calls() == 0 {
		t.Fatal("the gate never asked the account service for metrics")
	}
	var status, detail string
	if err := pool.QueryRow(context.Background(),
		`SELECT status, COALESCE(error, '') FROM live_signals WHERE id=$1`, sig.ID).Scan(&status, &detail); err != nil {
		t.Fatalf("read signal: %v", err)
	}
	if status != "rejected" {
		t.Fatalf("signal %q (%s), want rejected by the daily-loss gate", status, outcome)
	}
	if detail == "" || status != "rejected" {
		t.Fatalf("rejection reason %q", detail)
	}

	// The reverse: fresh metrics inside the limit let the signal through to
	// the order path (where it fails closed on the missing broker adapter,
	// which is a different gate).
	within := &fakeControlAccounts{summary: account.Summary{
		Equity: floatPtr(10000), DayPnl: floatPtr(-100),
	}}
	svc = NewControl(ControlConfig{Pool: pool, Accounts: within, Tick: time.Second})
	sig2 := &signalRecord{
		ID:        insertSignalRow(t, pool, runtimeID, owner.ID, "SBER", "enter", 100),
		RuntimeID: runtimeID, Symbol: "SBER", Side: "long", Action: "enter",
		OrderType: "market", ReferencePrice: 100, StopLoss: &stop,
	}
	svc.executeSignal(context.Background(), sig2)
	var orders int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM live_orders WHERE strategy_runtime_id=$1`, runtimeID).Scan(&orders); err != nil {
		t.Fatalf("count orders: %v", err)
	}
	if orders == 0 {
		t.Fatal("metrics within the daily limit must reach the order path")
	}
}

// TestRiskGateFallsBackToSnapshot proves the snapshot stays the fallback when
// no account reader is wired.
func TestRiskGateFallsBackToSnapshot(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "gate-fallback", "trader")
	limit := 5.0
	accountID := insertAccount(t, pool, owner.ID, "gate-fallback-account", &limit, nil)
	if _, err := pool.Exec(context.Background(), `
		INSERT INTO account_snapshots (account_id, equity, day_pnl) VALUES ($1, 10000, -800)`,
		accountID); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	svc := NewControl(ControlConfig{Pool: pool, Tick: time.Second})
	equity, dayPnl := svc.riskMetrics(context.Background(), owner.ID, accountID)
	if equity == nil || *equity != 10000 || dayPnl == nil || *dayPnl != -800 {
		t.Fatalf("metrics %v %v, want the stored snapshot", equity, dayPnl)
	}
}

// TestOwnershipRejectsUnownedRuntime proves fix 4: a strategy_runtime row with
// no owner is nobody's strategy, so StopLive and UpdateMode answer not-found
// instead of letting any trader through.
func TestOwnershipRejectsUnownedRuntime(t *testing.T) {
	pool := controlPool(t)
	trader := quoteUser(t, pool, "unowned-trader", "trader")
	admin := quoteUser(t, pool, "unowned-admin", "admin")
	unownedID := insertRuntime(t, pool, runtimeSpec{userID: nil, status: "running"})
	ownedID := insertRuntime(t, pool, runtimeSpec{userID: &trader.ID})
	foreignID := insertRuntime(t, pool, runtimeSpec{userID: &admin.ID})

	svc := NewControl(ControlConfig{Pool: pool, Tick: time.Second})
	traderActor := auth.Actor{Kind: auth.KindSession, User: &trader}
	adminActor := auth.Actor{Kind: auth.KindSession, User: &admin}

	if _, err := svc.StopLive(context.Background(), traderActor, unownedID); err != ErrNotFound {
		t.Fatalf("StopLive on an unowned runtime: %v, want ErrNotFound", err)
	}
	if _, err := svc.UpdateMode(context.Background(), traderActor, unownedID, "autopilot"); err != ErrNotFound {
		t.Fatalf("UpdateMode on an unowned runtime: %v, want ErrNotFound", err)
	}
	var status, mode string
	if err := pool.QueryRow(context.Background(),
		`SELECT status, execution_mode FROM strategy_runtime WHERE id=$1`, unownedID).Scan(&status, &mode); err != nil {
		t.Fatalf("read unowned runtime: %v", err)
	}
	if status != "running" || mode != "autopilot" {
		t.Fatalf("an unowned runtime was mutated: status %q mode %q", status, mode)
	}

	if _, err := svc.StopLive(context.Background(), traderActor, foreignID); err != ErrNotFound {
		t.Fatalf("StopLive on a foreign runtime: %v, want ErrNotFound", err)
	}
	if _, err := svc.StopLive(context.Background(), traderActor, ownedID); err != nil {
		t.Fatalf("StopLive on the own runtime: %v", err)
	}
	if _, err := svc.UpdateMode(context.Background(), traderActor, ownedID, "notify_only"); err != nil {
		t.Fatalf("UpdateMode on the own runtime: %v", err)
	}
	if _, err := svc.StopLive(context.Background(), adminActor, ownedID); err != nil {
		t.Fatalf("an admin must still control any runtime: %v", err)
	}
}

// TestStartLiveRejectsInactiveInstrument proves fix 4: a delisted catalog row
// no longer starts a live strategy.
func TestStartLiveRejectsInactiveInstrument(t *testing.T) {
	pool := controlPool(t)
	trader := quoteUser(t, pool, "start-trader", "trader")
	hash := "start-version-hash"
	insertVersion(t, pool, &trader.ID, hash)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `
		INSERT INTO symbols (exchange_code, symbol, is_active) VALUES ('MOEX', 'SBER', true), ('MOEX', 'OLD', false)
		ON CONFLICT (exchange_code, symbol) DO UPDATE SET is_active = EXCLUDED.is_active`); err != nil {
		t.Fatalf("insert symbols: %v", err)
	}
	svc := NewControl(ControlConfig{Pool: pool, Catalog: market.NewPgStore(pool), Tick: time.Second})
	actor := auth.Actor{Kind: auth.KindSession, User: &trader}

	_, err := svc.StartLive(ctx, actor, StartLiveInput{
		VersionHash: hash,
		Instruments: []LiveInstrumentInput{{Symbol: "OLD"}},
	})
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("inactive instrument: %v, want a validation error", err)
	}
	card, err := svc.StartLive(ctx, actor, StartLiveInput{
		VersionHash: hash,
		Instruments: []LiveInstrumentInput{{Symbol: "SBER"}},
	})
	if err != nil {
		t.Fatalf("active instrument: %v", err)
	}
	if len(card.Instruments) != 1 || card.Instruments[0].Symbol != "SBER" {
		t.Fatalf("instruments %+v", card.Instruments)
	}
}

// jsonRawInt64 renders a cursor map with one symbol at the given time.
func jsonRawInt64(t *testing.T, unix int64) string {
	t.Helper()
	payload, err := json.Marshal(map[string]int64{"SBER": unix})
	if err != nil {
		t.Fatalf("marshal cursor: %v", err)
	}
	return string(payload)
}

func jsonInt(v int64) string {
	return strconv.FormatInt(v, 10)
}
