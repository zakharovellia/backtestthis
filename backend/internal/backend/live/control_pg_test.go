package live

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/account"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/auth"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/market"
	"github.com/zakharovellia/backtestthis/backend/internal/backend/providers"
)

// fixedClock pins the coordinator clock, so the expected closed bar is stable.
func fixedClock(at time.Time) func() time.Time {
	return func() time.Time { return at }
}

// seedSnapshot writes style-identical live:open JSON into the test Redis.
func seedSnapshot(t *testing.T, rdb *redis.Client, symbol string, bar market.Bar, updated time.Time, closed bool) {
	t.Helper()
	payload, err := json.Marshal(struct {
		Bar       market.Bar `json:"bar"`
		UpdatedAt time.Time  `json:"updated_at"`
		Closed    bool       `json:"closed"`
	}{Bar: bar, UpdatedAt: updated.UTC(), Closed: closed})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if err := rdb.Set(context.Background(), "live:open:"+symbol, payload, time.Minute).Err(); err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
}

func openBar(at time.Time, close float64) market.Bar {
	return market.Bar{
		Datetime: at.UTC(), Open: close - 0.5, High: close + 0.5, Low: close - 1, Close: close, Volume: 10,
	}
}

func readCursors(t *testing.T, pool *pgxpool.Pool, runtimeID uuid.UUID) map[string]liveTickCursor {
	t.Helper()
	var raw []byte
	if err := pool.QueryRow(context.Background(),
		`SELECT last_bar_at FROM strategy_runtime WHERE id=$1`, runtimeID).Scan(&raw); err != nil {
		t.Fatalf("read cursor: %v", err)
	}
	out := map[string]liveTickCursor{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("parse cursor %s: %v", raw, err)
	}
	return out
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
		instruments: `[{"symbol":"SBER"},{"symbol":"GAZP"}]`,
	})
	insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		status:      "paused",
		instruments: `[{"symbol":"LKOH"}]`,
	})
	insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		status:      "stopped",
		instruments: `[{"symbol":"GMKN"}]`,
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
		instruments: `[{"symbol":"SBER"}]`,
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

// TestTickAcceptsHigherTimeframeBucketFromRuntime proves a legacy strategy
// evaluated on a coarser base bar is not mistaken for a stale M1 replay: the
// runtime echoes the tick it processed even though the bar datetime is the
// bucket start.
func TestTickAcceptsHigherTimeframeBucketFromRuntime(t *testing.T) {
	pool := controlPool(t)
	rdb := controlRedis(t)
	owner := quoteUser(t, pool, "higher-bucket-owner", "trader")
	hash := "higher-bucket-hash"
	insertVersion(t, pool, &owner.ID, hash)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"SBER"}]`,
	})
	tick := now.Add(-time.Minute)
	seedSnapshot(t, rdb, "SBER", openBar(tick, 100), now.Add(-10*time.Second), false)
	runtimeClient, _ := newFakeRuntime(t, func(map[string]any) (int, string) {
		return 200, `{"ok":true,"bar":{"datetime":"` + tick.Truncate(time.Hour).Format(time.RFC3339) +
			`","close":100},"tick_datetime":"` + tick.Format(time.RFC3339) +
			`","actions":[{"action":"enter","side":"long","stop_loss":95}]}`
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Hot: market.NewHot(rdb), Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	var signals int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM live_signals WHERE strategy_runtime_id=$1`, runtimeID).Scan(&signals); err != nil {
		t.Fatalf("count signals: %v", err)
	}
	if signals != 1 {
		t.Fatalf("higher-timeframe runtime answer produced %d signals, want 1", signals)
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
	rdb := controlRedis(t)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	// The last processed bar is 10:28; the live tick of this round is 10:29.
	lastBar := jsonRawInt64(t, now.Add(-2*time.Minute).Unix())
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"SBER"}]`,
		lastBar:     lastBar,
	})
	seedSnapshot(t, rdb, "SBER", openBar(now.Add(-time.Minute), 100), now.Add(-10*time.Second), false)
	// The runtime is stuck on the 10:28 bar: its replay never saw the tick.
	runtimeClient, fake := newFakeRuntime(t, func(map[string]any) (int, string) {
		return 200, barAnswer(now.Add(-2*time.Minute).Format(time.RFC3339), 100,
			`{"action":"enter","side":"long","stop_loss":95}`)
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Hot: market.NewHot(rdb), Runtime: runtimeClient, Tick: time.Second})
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
	rdb := controlRedis(t)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"SBER"}]`,
	})
	bar := now.Add(-time.Minute)
	updated := now.Add(-10 * time.Second)
	seedSnapshot(t, rdb, "SBER", openBar(bar, 100), updated, false)
	runtimeClient, fake := newFakeRuntime(t, func(map[string]any) (int, string) {
		return 200, barAnswer(bar.Format(time.RFC3339), 100, `{"action":"enter","side":"long","stop_loss":95}`)
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Hot: market.NewHot(rdb), Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if seen := fake.seen(); len(seen) != 1 {
		t.Fatalf("runtime calls %d, want 1", len(seen))
	}
	cursors := readCursors(t, pool, runtimeID)
	got, ok := cursors["SBER"]
	if !ok || got.BarTime != bar.Unix() || got.UpdatedAt != updated.Unix() {
		t.Fatalf("cursor %+v, want bar %d updated %d", got, bar.Unix(), updated.Unix())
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
	rdb := controlRedis(t)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		name:        "Broken",
		versionHash: brokenHash,
		instruments: `[{"symbol":"BROKEN"}]`,
	})
	healthyID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		name:        "Healthy",
		versionHash: healthyHash,
		instruments: `[{"symbol":"SBER"}]`,
	})
	bar := now.Add(-time.Minute)
	updated := now.Add(-10 * time.Second)
	seedSnapshot(t, rdb, "BROKEN", openBar(bar, 100), updated, false)
	seedSnapshot(t, rdb, "SBER", openBar(bar, 100), updated, false)
	runtimeClient, _ := newFakeRuntime(t, func(body map[string]any) (int, string) {
		if body["symbol"] == "BROKEN" {
			return 500, `{"detail":"strategy blew up"}`
		}
		return 200, barAnswer(bar.Format(time.RFC3339), 100)
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Hot: market.NewHot(rdb), Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	err := svc.Tick(context.Background())
	if err == nil {
		t.Fatal("a failing runtime must be reported, got a clean tick")
	}
	cursors := readCursors(t, pool, healthyID)
	if cursors["SBER"].BarTime != bar.Unix() {
		t.Fatalf("healthy cursor %+v, want bar %d despite the other runtime failing",
			cursors["SBER"], bar.Unix())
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
	rdb := controlRedis(t)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"AAA"},{"symbol":"BBB"}]`,
	})
	bar := now.Add(-time.Minute)
	updated := now.Add(-10 * time.Second)
	seedSnapshot(t, rdb, "AAA", openBar(bar, 100), updated, false)
	seedSnapshot(t, rdb, "BBB", openBar(bar, 100), updated, false)
	runtimeClient, _ := newFakeRuntime(t, func(body map[string]any) (int, string) {
		if body["symbol"] == "BBB" {
			return 500, `{"detail":"indicator exploded"}`
		}
		return 200, barAnswer(bar.Format(time.RFC3339), 100)
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Hot: market.NewHot(rdb), Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	tickErr := svc.Tick(context.Background())
	cursors := readCursors(t, pool, runtimeID)
	if cursors["AAA"].BarTime != bar.Unix() {
		t.Fatalf("cursor of the succeeded instrument %+v, want %d",
			cursors["AAA"], bar.Unix())
	}
	if tickErr == nil {
		t.Fatal("the failing instrument must be reported")
	}
	if _, ok := cursors["BBB"]; ok {
		t.Fatalf("the failing instrument must not advance its cursor: %v", cursors)
	}
}

// TestTickReactsToFormingTickUpdates proves the coordinator evaluates the
// forming snapshot on every changed tick, not only on a closed minute.
func TestTickReactsToFormingTickUpdates(t *testing.T) {
	pool := controlPool(t)
	rdb := controlRedis(t)
	owner := quoteUser(t, pool, "tick-forming", "trader")
	hash := "tick-forming-hash"
	insertVersion(t, pool, &owner.ID, hash)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"SBER"}]`,
	})
	bar := now.Add(-30 * time.Second).Truncate(time.Minute)
	seedSnapshot(t, rdb, "SBER", openBar(bar, 100), now.Add(-20*time.Second), false)
	runtimeClient, fake := newFakeRuntime(t, func(map[string]any) (int, string) {
		return 200, barAnswer(bar.Format(time.RFC3339), 100)
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Hot: market.NewHot(rdb), Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("first tick: %v", err)
	}

	seedSnapshot(t, rdb, "SBER", openBar(bar, 101), now.Add(-5*time.Second), false)
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("second tick: %v", err)
	}
	seen := fake.seen()
	if len(seen) != 2 {
		t.Fatalf("runtime calls %d, want 2 for two ticks of the same forming minute", len(seen))
	}
	if _, ok := seen[0]["timeframe"]; ok {
		t.Fatalf("live request must not carry a timeframe: %v", seen[0])
	}
	tick, ok := seen[1]["tick"].(map[string]any)
	if !ok || tick["close"] != float64(101) {
		t.Fatalf("second tick payload %v", seen[1]["tick"])
	}
	cursors := readCursors(t, pool, runtimeID)
	if cursors["SBER"].UpdatedAt != now.Add(-5*time.Second).Unix() {
		t.Fatalf("cursor %+v, want the newest tick time", cursors["SBER"])
	}
}

// TestTickSkipsUnchangedSnapshot proves an unchanged live snapshot is not
// re-evaluated on every coordinator poll.
func TestTickSkipsUnchangedSnapshot(t *testing.T) {
	pool := controlPool(t)
	rdb := controlRedis(t)
	owner := quoteUser(t, pool, "tick-unchanged", "trader")
	hash := "tick-unchanged-hash"
	insertVersion(t, pool, &owner.ID, hash)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	bar := now.Add(-time.Minute)
	insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"SBER"}]`,
	})
	seedSnapshot(t, rdb, "SBER", openBar(bar, 100), now.Add(-10*time.Second), false)
	runtimeClient, fake := newFakeRuntime(t, func(map[string]any) (int, string) {
		return 200, barAnswer(bar.Format(time.RFC3339), 100)
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Hot: market.NewHot(rdb), Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("first tick: %v", err)
	}
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if seen := fake.seen(); len(seen) != 1 {
		t.Fatalf("runtime calls %d, want 1 for an unchanged snapshot", len(seen))
	}
}

// TestTickIgnoresStaleSnapshotOnStartup proves an old closed snapshot left in
// Redis is recorded but never turned into a trading decision.
func TestTickIgnoresStaleSnapshotOnStartup(t *testing.T) {
	pool := controlPool(t)
	rdb := controlRedis(t)
	owner := quoteUser(t, pool, "tick-stale-startup", "trader")
	hash := "tick-stale-startup-hash"
	insertVersion(t, pool, &owner.ID, hash)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		versionHash: hash,
		instruments: `[{"symbol":"SBER"}]`,
	})
	oldBar := now.Add(-2 * time.Hour).Truncate(time.Minute)
	seedSnapshot(t, rdb, "SBER", openBar(oldBar, 100), now.Add(-2*time.Hour), true)
	runtimeClient, fake := newFakeRuntime(t, func(map[string]any) (int, string) {
		return 200, barAnswer(oldBar.Format(time.RFC3339), 100,
			`{"action":"enter","side":"long","stop_loss":95}`)
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Hot: market.NewHot(rdb), Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if seen := fake.seen(); len(seen) != 0 {
		t.Fatalf("a stale startup snapshot called the runtime: %v", seen)
	}
	if cursors := readCursors(t, pool, runtimeID); cursors["SBER"].BarTime != oldBar.Unix() {
		t.Fatalf("stale cursor not recorded: %+v", cursors)
	}
}

// TestExecuteSignalModifyRoutesToPosition proves fix 3: modify_sl_tp updates
// the open position and never books an entry order. The new stop is distinct
// from the seeded one, so a no-op UPDATE cannot pass, and the level the signal
// does not carry survives the write.
func TestExecuteSignalModifyRoutesToPosition(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "modify-owner", "trader")
	accountID := insertAccount(t, pool, owner.ID, "modify-account", nil, nil)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:    &owner.ID,
		accountID: &accountID,
	})
	positionID := insertPosition(t, pool, runtimeID, "SBER", "long", 10, 100, floatPtr(95), floatPtr(120))
	svc := NewControl(ControlConfig{Pool: pool, Tick: time.Second})
	ctx := context.Background()

	// Only the stop moves: the take profit stays the seeded one.
	entry := 100.0
	stop := 105.0
	sig := &signalRecord{
		ID:        insertSignalRow(t, pool, runtimeID, owner.ID, "SBER", "modify_sl_tp", entry),
		RuntimeID: runtimeID, Symbol: "SBER", Side: "long", Action: "modify_sl_tp",
		OrderType: "market", ReferencePrice: entry, StopLoss: &stop,
	}
	if got := svc.executeSignal(ctx, sig); got == "" {
		t.Fatal("no outcome text")
	}
	stopLoss, takeProfit := readStopLevels(t, pool, positionID)
	if stopLoss == nil || *stopLoss != stop {
		t.Fatalf("stop_loss %v, want %v", stopLoss, stop)
	}
	if takeProfit == nil || *takeProfit != 120 {
		t.Fatalf("take_profit %v, want the seeded 120 preserved", takeProfit)
	}

	// Only the take profit moves: the stop the previous signal wrote stays.
	target := 130.0
	sig2 := &signalRecord{
		ID:        insertSignalRow(t, pool, runtimeID, owner.ID, "SBER", "modify_sl_tp", entry),
		RuntimeID: runtimeID, Symbol: "SBER", Side: "long", Action: "modify_sl_tp",
		OrderType: "market", ReferencePrice: entry, TakeProfit: &target,
	}
	svc.executeSignal(ctx, sig2)
	stopLoss, takeProfit = readStopLevels(t, pool, positionID)
	if stopLoss == nil || *stopLoss != stop {
		t.Fatalf("stop_loss %v, want %v preserved", stopLoss, stop)
	}
	if takeProfit == nil || *takeProfit != target {
		t.Fatalf("take_profit %v, want %v", takeProfit, target)
	}

	var orders int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM live_orders WHERE strategy_runtime_id=$1`, runtimeID).Scan(&orders); err != nil {
		t.Fatalf("count orders: %v", err)
	}
	if orders != 0 {
		t.Fatalf("a stop move booked %d orders, want 0", orders)
	}
	var positions int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM positions WHERE strategy_id=$1`, runtimeID).Scan(&positions); err != nil {
		t.Fatalf("count positions: %v", err)
	}
	if positions != 1 {
		t.Fatalf("positions %d, want the single modified one", positions)
	}
	for _, id := range []uuid.UUID{sig.ID, sig2.ID} {
		var status string
		if err := pool.QueryRow(ctx,
			`SELECT status FROM live_signals WHERE id=$1`, id).Scan(&status); err != nil {
			t.Fatalf("read signal: %v", err)
		}
		if status != "executed" {
			t.Fatalf("signal status %q, want executed", status)
		}
	}
}

// TestTickMoveSLBeRoutesToModify proves fix 3 for the breakeven action: a
// strategy signal move_sl_be arrives with no stop level, reaches the runtime
// as a stop-level change, and moves the open position's stop to its entry
// price instead of opening a second entry.
func TestTickMoveSLBeRoutesToModify(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "breakeven-owner", "trader")
	accountID := insertAccount(t, pool, owner.ID, "breakeven-account", nil, nil)
	hash := "breakeven-version-hash"
	insertVersion(t, pool, &owner.ID, hash)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:      &owner.ID,
		accountID:   &accountID,
		versionHash: hash,
		instruments: `[{"symbol":"SBER"}]`,
		mode:        "autopilot",
	})
	positionID := insertPosition(t, pool, runtimeID, "SBER", "long", 10, 100, floatPtr(95), floatPtr(120))
	rdb := controlRedis(t)
	now := time.Date(2026, 12, 3, 10, 30, 0, 0, time.UTC)
	bar := now.Add(-time.Minute)
	seedSnapshot(t, rdb, "SBER", openBar(bar, 110), now.Add(-10*time.Second), false)
	runtimeClient, _ := newFakeRuntime(t, func(map[string]any) (int, string) {
		return 200, barAnswer(bar.Format(time.RFC3339), 110, `{"action":"move_sl_be"}`)
	})
	svc := NewControl(ControlConfig{Pool: pool, Redis: rdb, Hot: market.NewHot(rdb), Runtime: runtimeClient, Tick: time.Second})
	svc.now = fixedClock(now)
	if err := svc.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}

	stopLoss, takeProfit := readStopLevels(t, pool, positionID)
	if stopLoss == nil || *stopLoss != 100 {
		t.Fatalf("stop_loss %v, want the entry price 100 as breakeven", stopLoss)
	}
	if takeProfit == nil || *takeProfit != 120 {
		t.Fatalf("take_profit %v, want the seeded 120 preserved", takeProfit)
	}
	var orders int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM live_orders WHERE strategy_runtime_id=$1`, runtimeID).Scan(&orders); err != nil {
		t.Fatalf("count orders: %v", err)
	}
	if orders != 0 {
		t.Fatalf("a breakeven move booked %d orders, want 0", orders)
	}
	var positions int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM positions WHERE strategy_id=$1`, runtimeID).Scan(&positions); err != nil {
		t.Fatalf("count positions: %v", err)
	}
	if positions != 1 {
		t.Fatalf("positions %d, want the single modified one", positions)
	}
}

// TestExecuteSignalMoveSLBeWithoutLevel proves the same for a bare runtime
// signal: action move_sl_be with no stop level still modifies the position,
// using its entry price as the breakeven stop.
func TestExecuteSignalMoveSLBeWithoutLevel(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "breakeven-direct", "trader")
	accountID := insertAccount(t, pool, owner.ID, "breakeven-direct-account", nil, nil)
	runtimeID := insertRuntime(t, pool, runtimeSpec{
		userID:    &owner.ID,
		accountID: &accountID,
	})
	positionID := insertPosition(t, pool, runtimeID, "SBER", "long", 10, 100, floatPtr(95), floatPtr(120))
	sig := &signalRecord{
		ID:        insertSignalRow(t, pool, runtimeID, owner.ID, "SBER", "modify_sl_tp", 110),
		RuntimeID: runtimeID, Symbol: "SBER", Side: "long", Action: "move_sl_be",
		OrderType: "market", ReferencePrice: 110,
	}
	svc := NewControl(ControlConfig{Pool: pool, Tick: time.Second})
	if got := svc.executeSignal(context.Background(), sig); got == "" {
		t.Fatal("no outcome text")
	}
	stopLoss, takeProfit := readStopLevels(t, pool, positionID)
	if stopLoss == nil || *stopLoss != 100 {
		t.Fatalf("stop_loss %v, want the entry price 100 as breakeven", stopLoss)
	}
	if takeProfit == nil || *takeProfit != 120 {
		t.Fatalf("take_profit %v, want the seeded 120 preserved", takeProfit)
	}
	var orders int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM live_orders WHERE strategy_runtime_id=$1`, runtimeID).Scan(&orders); err != nil {
		t.Fatalf("count orders: %v", err)
	}
	if orders != 0 {
		t.Fatalf("a breakeven signal booked %d orders, want 0", orders)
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

// readStopLevels reads the stop levels of one position row.
func readStopLevels(t *testing.T, pool *pgxpool.Pool, positionID uuid.UUID) (*float64, *float64) {
	t.Helper()
	var stopLoss, takeProfit *float64
	if err := pool.QueryRow(context.Background(),
		`SELECT stop_loss::float8, take_profit::float8 FROM positions WHERE id=$1`, positionID).
		Scan(&stopLoss, &takeProfit); err != nil {
		t.Fatalf("read position: %v", err)
	}
	return stopLoss, takeProfit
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

// TestRiskMetricsActorCarriesSessionFields proves fix 1: the Risk Gate actor
// carries the runtime owner's real users row, so the account service sees an
// allowed session user with the owner's role rather than a hand-built partial
// one that fails its guard.
func TestRiskMetricsActorCarriesSessionFields(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "metrics-actor", "trader")
	accountID := insertAccount(t, pool, owner.ID, "metrics-actor-account", nil, nil)
	accounts := &fakeControlAccounts{summary: account.Summary{
		Equity: floatPtr(1234), DayPnl: floatPtr(-56),
	}}
	svc := NewControl(ControlConfig{Pool: pool, Accounts: accounts, Tick: time.Second})
	equity, dayPnl := svc.riskMetrics(context.Background(), owner.ID, accountID)
	if equity == nil || *equity != 1234 || dayPnl == nil || *dayPnl != -56 {
		t.Fatalf("metrics %v %v, want the account service summary", equity, dayPnl)
	}
	actor := accounts.lastActor()
	if actor.Kind != auth.KindSession {
		t.Fatalf("actor kind %d, want a session actor", actor.Kind)
	}
	if actor.User == nil {
		t.Fatal("the actor carries no user, so the account service cannot authorize it")
	}
	if actor.User.ID != owner.ID {
		t.Fatalf("actor user %s, want the runtime owner %s", actor.User.ID, owner.ID)
	}
	if actor.User.Role != "trader" {
		t.Fatalf("actor role %q, want the owner's trader role", actor.User.Role)
	}
	if !actor.User.IsAllowed {
		t.Fatal("actor user is not allowed, want the allowed flag from the users row")
	}
}

// TestRiskGateWithRealAccountService proves fix 1 end to end: riskMetrics
// authorizes the runtime owner against a real account.Service and its real
// providers guard, so the gate reads the provider metrics instead of falling
// back to a snapshot. A trader who is not the owner gets nothing from the
// service, which is the same guard refusing the actor.
func TestRiskGateWithRealAccountService(t *testing.T) {
	pool := controlPool(t)
	owner := quoteUser(t, pool, "gate-real-actor", "trader")
	stranger := quoteUser(t, pool, "gate-real-stranger", "trader")
	accountID := insertAccount(t, pool, owner.ID, "gate-real-account", nil, nil)
	ctx := context.Background()
	// The provider stub answers the hyperliquid clearinghouse state. That
	// reader reports equity and open PnL and has no day-PnL source.
	providerStub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"marginSummary":{"accountValue":"10000","totalMarginUsed":"0"},
			"assetPositions":[{"position":{"unrealizedPnl":"-800"}}]}`))
	}))
	t.Cleanup(providerStub.Close)
	if _, err := pool.Exec(ctx, `
		INSERT INTO provider_endpoints (provider_code, channel, protocol, url)
		VALUES ('hyperliquid', 'trading', 'rest', $1)
		ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE
		SET url = EXCLUDED.url, protocol = EXCLUDED.protocol`, providerStub.URL); err != nil {
		t.Fatalf("insert endpoint: %v", err)
	}
	providerSvc := providers.NewService(providers.NewPgStore(pool), nil, nil, nil)
	accounts := account.NewService(providerSvc, account.NewPgStore(pool), nil, 0, time.Minute)
	svc := NewControl(ControlConfig{Pool: pool, Accounts: accounts, Tick: time.Second})

	equity, _ := svc.riskMetrics(ctx, owner.ID, accountID)
	if equity == nil || *equity != 10000 {
		t.Fatalf("equity %v, want the provider value 10000", equity)
	}

	// The stored snapshot is the fallback, so it is what a refused actor
	// reads: the owner above never touched it.
	if _, err := pool.Exec(ctx, `
		INSERT INTO account_snapshots (account_id, equity, day_pnl) VALUES ($1, 1, -1)`,
		accountID); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	equity, dayPnl := svc.riskMetrics(ctx, stranger.ID, accountID)
	if equity == nil || *equity != 1 || dayPnl == nil || *dayPnl != -1 {
		t.Fatalf("metrics %v %v, want the snapshot behind a refused actor", equity, dayPnl)
	}
}

// TestOwnershipRejectsUnownedRuntime proves fix 4 both ways: a strategy_runtime
// row with no owner is out of reach for a trader, so StopLive and UpdateMode
// answer not-found, while an admin still manages (and stops) it.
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
		t.Fatalf("a trader mutated an unowned runtime: status %q mode %q", status, mode)
	}

	// An admin is not limited by the missing owner: a legacy unowned runtime
	// must still be stoppable and reconfigurable.
	if _, err := svc.UpdateMode(context.Background(), adminActor, unownedID, "notify_only"); err != nil {
		t.Fatalf("UpdateMode on an unowned runtime by an admin: %v", err)
	}
	if _, err := svc.StopLive(context.Background(), adminActor, unownedID); err != nil {
		t.Fatalf("StopLive on an unowned runtime by an admin: %v", err)
	}
	if err := pool.QueryRow(context.Background(),
		`SELECT status, execution_mode FROM strategy_runtime WHERE id=$1`, unownedID).Scan(&status, &mode); err != nil {
		t.Fatalf("read unowned runtime: %v", err)
	}
	if status != "stopped" || mode != "notify_only" {
		t.Fatalf("an admin could not manage an unowned runtime: status %q mode %q", status, mode)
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

// TestStartLiveWithoutCatalogAnswers proves fix 4 the other way: with no
// catalog the resolver is nil, and StartLive answers a validation error for a
// symbol it cannot look up instead of dereferencing the missing store.
func TestStartLiveWithoutCatalogAnswers(t *testing.T) {
	pool := controlPool(t)
	trader := quoteUser(t, pool, "no-catalog-trader", "trader")
	hash := "no-catalog-version-hash"
	insertVersion(t, pool, &trader.ID, hash)
	svc := NewControl(ControlConfig{Pool: pool, Tick: time.Second})
	_, err := svc.StartLive(context.Background(), auth.Actor{Kind: auth.KindSession, User: &trader},
		StartLiveInput{VersionHash: hash, Instruments: []LiveInstrumentInput{{Symbol: "SBER"}}})
	var validation *ValidationError
	if !errors.As(err, &validation) {
		t.Fatalf("StartLive without a catalog: %v, want a validation error", err)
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
