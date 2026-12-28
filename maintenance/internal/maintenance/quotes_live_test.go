package maintenance_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zakharovellia/backtestthis/backend/internal/backend/scheduler"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/maintenance"
	"github.com/zakharovellia/backtestthis/backend/maintenance/internal/quoteload"
)

// TestLiveExecutorLoadsCandlesEndToEnd drives the whole production path: a due
// job row, the executor's lease and progress, the real quote handler, the real
// exchange client, and the real PostgreSQL upsert. The exchange itself is a
// local stub, so the test proves the wiring and the storage without depending
// on the network.
func TestLiveExecutorLoadsCandlesEndToEnd(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	if _, err := env.pool.Exec(ctx, `TRUNCATE quotes, symbol_provider_mappings, symbols CASCADE`); err != nil {
		t.Skipf("quote tables are missing: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO exchanges (code, timezone, is_24_7) VALUES ('BYBIT', 'UTC', true)
		ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}

	// The exchange stub answers a window of one-minute klines and the listing.
	listed := time.Now().UTC().Truncate(time.Minute).Add(-24 * time.Hour)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/v5/market/instruments-info"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"retCode": 0, "retMsg": "OK",
				"result": map[string]any{
					"list": []map[string]any{
						{"symbol": "BTCUSDT", "contractType": "LinearPerpetual", "status": "Trading", "quoteCoin": "USDT", "symbolType": ""},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v5/market/kline"):
			query := r.URL.Query()
			start, _ := strconv.ParseInt(query.Get("start"), 10, 64)
			end, _ := strconv.ParseInt(query.Get("end"), 10, 64)
			rows := [][]string{}
			// Newest first, one row per minute, but never past the listing.
			for at := end; at >= start; at -= int64(60 * time.Second / time.Millisecond) {
				if time.UnixMilli(at).Before(listed) {
					break
				}
				rows = append(rows, []string{
					strconv.FormatInt(at, 10), "100", "101", "99", "100.5", "10", "1000",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"retCode": 0, "retMsg": "OK",
				"result": map[string]any{"symbol": "BTCUSDT", "list": rows},
			})
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)

	// Point the provider endpoints at the stub, the way a deployment's row would.
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO provider_endpoints (provider_code, channel, protocol, url) VALUES
			('bybit', 'history', 'rest', $1), ('bybit', 'trading', 'rest', $1)
		ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE SET url = EXCLUDED.url`,
		server.URL); err != nil {
		t.Fatal(err)
	}

	store := quoteload.NewPgStore(env.pool)
	loader := quoteload.NewLoader(quoteload.NewBybit(store, server.Client()), store)
	registry := newRegistry(t, scheduler.QuoteBybit, loader)

	// One due job of one instrument, so the run finishes inside the test.
	jobStore := scheduler.NewPgStore(env.pool)
	seconds := 3600
	due := time.Now().UTC().Add(-time.Minute)
	job, err := jobStore.InsertJob(ctx, scheduler.Job{
		Name: "e2e bybit", JobType: scheduler.QuoteBybit, Enabled: true,
		ScheduleKind: scheduler.KindInterval, IntervalSeconds: &seconds,
		OverlapPolicy: scheduler.PolicyForbid, MisfirePolicy: scheduler.MisfireSkip,
		TimeoutSeconds: scheduler.QuoteTimeoutSeconds, MaxAttempts: 3,
		Params:    json.RawMessage(`{"symbols":["BTCUSDT"],"depth_mode":"days","depth_days":1}`),
		NextRunAt: &due,
	})
	if err != nil {
		t.Fatal(err)
	}
	env.startExecutorWith(t, "e2e-worker", 100*time.Millisecond, registry)

	waitForLive(t, "the due job to run", func() bool {
		runs, _, err := jobStore.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
		return err == nil && len(runs) == 1 && runs[0].FinishedAt != nil
	})
	runs, _, err := jobStore.ListRuns(ctx, scheduler.RunsFilter{JobID: &job.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if runs[0].Status != scheduler.RunSuccess {
		t.Fatalf("run status %q (error: %v)", runs[0].Status, runs[0].Error)
	}
	var result map[string]any
	if err := json.Unmarshal(runs[0].Result, &result); err != nil {
		t.Fatalf("result %s: %v", runs[0].Result, err)
	}
	candles, _ := result["candles_loaded"].(float64)
	if candles <= 0 {
		t.Fatalf("result %v, want candles stored", result)
	}

	// The candles are really in the quotes table, under the catalog row the
	// loader created.
	var rows, minuteRows int
	if err := env.pool.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE q."interval" = '1min')
		FROM quotes q JOIN symbols s ON s.id = q.symbol_id
		WHERE s.exchange_code = 'BYBIT' AND s.symbol = 'BTCUSDT'`).Scan(&rows, &minuteRows); err != nil {
		t.Fatal(err)
	}
	t.Logf("stored %d rows (%d minute) for the load of %v candles", rows, minuteRows, candles)
	if rows == 0 || minuteRows == 0 {
		t.Errorf("stored %d rows, want the loaded history", rows)
	}
	if float64(minuteRows) < candles-10 {
		t.Errorf("stored %d minute rows but the run reported %v candles", minuteRows, candles)
	}

	// The progress the dashboard reads carries the same counters.
	var progress map[string]any
	if err := json.Unmarshal(runs[0].Progress, &progress); err != nil {
		t.Fatalf("progress %s: %v", runs[0].Progress, err)
	}
	if processed, _ := progress["processed_instruments"].(float64); processed != 1 {
		t.Errorf("progress %v, want the one instrument processed", progress)
	}
}

// newRegistry builds the maintenance registry around one real exchange loader.
func newRegistry(t *testing.T, code string, loader maintenance.QuoteLoader) *maintenance.Registry {
	t.Helper()
	return maintenance.NewRegistry(maintenance.NewQuoteHandler(code, loader))
}

// TestLiveExecutorUpsertsIdempotentlyAcrossRuns proves the rerun of a finished
// job stores no duplicate: the primary key of the quotes table absorbs the
// re-read pages.
func TestLiveExecutorUpsertsIdempotentlyAcrossRuns(t *testing.T) {
	env := newLiveEnv(t)
	ctx := t.Context()
	if _, err := env.pool.Exec(ctx, `TRUNCATE quotes, symbol_provider_mappings, symbols CASCADE`); err != nil {
		t.Skipf("quote tables are missing: %v", err)
	}
	if _, err := env.pool.Exec(ctx,
		`INSERT INTO exchanges (code, timezone, is_24_7) VALUES ('BYBIT', 'UTC', true)
		ON CONFLICT (code) DO NOTHING`); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	window := time.Now().UTC().Truncate(time.Minute).Add(-2 * time.Hour)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		query := r.URL.Query()
		start, _ := strconv.ParseInt(query.Get("start"), 10, 64)
		end, _ := strconv.ParseInt(query.Get("end"), 10, 64)
		rows := [][]string{}
		for at := end; at >= start; at -= 60_000 {
			if time.UnixMilli(at).Before(window) {
				break
			}
			rows = append(rows, []string{strconv.FormatInt(at, 10), "1", "2", "0.5", "1.5", "10", "100"})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"retCode": 0, "retMsg": "OK",
			"result": map[string]any{"symbol": "BTCUSDT", "list": rows},
		})
	}))
	t.Cleanup(server.Close)
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO provider_endpoints (provider_code, channel, protocol, url) VALUES
			('bybit', 'history', 'rest', $1), ('bybit', 'trading', 'rest', $1)
		ON CONFLICT (provider_code, channel) WHERE is_active DO UPDATE SET url = EXCLUDED.url`,
		server.URL); err != nil {
		t.Fatal(err)
	}

	store := quoteload.NewPgStore(env.pool)
	loader := quoteload.NewLoader(quoteload.NewBybit(store, server.Client()), store)
	if _, err := loader.Load(ctx, "BTCUSDT",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}, nil, &countingReporter{}); err != nil {
		t.Fatal(err)
	}
	first := countQuotes(t, env.pool)
	if first == 0 {
		t.Fatal("the first load stored nothing")
	}
	if _, err := loader.Load(ctx, "BTCUSDT",
		scheduler.QuoteParams{DepthMode: scheduler.DepthDays, DepthDays: 1}, nil, &countingReporter{}); err != nil {
		t.Fatal(err)
	}
	if second := countQuotes(t, env.pool); second != first {
		t.Errorf("rows %d after the rerun, want the %d already stored", second, first)
	}
}

// countQuotes counts every stored candle row.
func countQuotes(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM quotes`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

// countingReporter accepts every page the loader publishes.
type countingReporter struct{ pages int }

func (r *countingReporter) Report(int, string, *quoteload.Cursor) bool { r.pages++; return true }
func (r *countingReporter) Cancelled() bool                            { return false }
