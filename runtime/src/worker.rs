use crate::artifacts::ArtifactResolver;
use crate::engine::{execute_backtest_blocking, BacktestOutcome, BacktestRequest};
use chrono::{DateTime, Utc};
use redis::streams::{StreamReadOptions, StreamReadReply};
use redis::AsyncCommands;
use serde_json::{Map, Value};
use sqlx::{PgPool, Postgres, QueryBuilder, Row};
use std::collections::HashMap;
use std::sync::atomic::AtomicBool;
use std::sync::Arc;
use std::time::Duration;
use tokio::runtime::Handle;
use uuid::Uuid;

const STREAM_KEY: &str = "backtestthis:runtime:wake";
const STREAM_GROUP: &str = "runtime-workers";

/// How many times a run whose worker died may be requeued before the run is
/// failed instead. A poisoned run that crashes its worker every time must not
/// loop forever.
pub(crate) const MAX_RECOVERY_ATTEMPTS: i64 = 3;
/// One recovery sweep never locks more than this many stale rows.
const RECLAIM_LIMIT: i64 = 100;

#[derive(Clone, Debug)]
struct ClaimedRun {
    id: Uuid,
    version_hash: String,
    symbol_id: Uuid,
    timeframe: Option<String>,
    date_from: DateTime<Utc>,
    date_to: DateTime<Utc>,
    initial_capital: f64,
    position_size_pct: f64,
    risk_pct: Option<f64>,
    commission_pct: f64,
    slippage_pct: f64,
    params_snapshot: Value,
}

pub async fn run_worker(
    pool: PgPool,
    redis_url: String,
    handle: Handle,
    concurrency: usize,
) -> Result<(), String> {
    let concurrency = concurrency.max(1);
    let host = std::env::var("HOSTNAME").unwrap_or_else(|_| "worker".to_string());
    let worker_id = format!("{host}-{}", &Uuid::new_v4().to_string()[..8]);
    tracing::info!(worker_id = %worker_id, concurrency, "runtime-worker started");

    let redis_client =
        redis::Client::open(redis_url.as_str()).map_err(|e| format!("redis: {e}"))?;
    let mut admin_conn = redis_client
        .get_multiplexed_tokio_connection()
        .await
        .map_err(|e| format!("redis connect: {e}"))?;
    let _: redis::RedisResult<()> = redis::cmd("XGROUP")
        .arg("CREATE")
        .arg(STREAM_KEY)
        .arg(STREAM_GROUP)
        .arg("$")
        .arg("MKSTREAM")
        .query_async(&mut admin_conn)
        .await;

    let mut handles = Vec::new();
    for slot in 0..concurrency {
        let pool = pool.clone();
        let redis_url = redis_url.clone();
        let redis_client = redis_client.clone();
        let handle = handle.clone();
        let worker_id = format!("{worker_id}-s{slot}");
        let consumer = format!("{worker_id}-c{slot}");
        handles.push(tokio::spawn(async move {
            worker_loop(pool, redis_client, redis_url, handle, worker_id, consumer).await;
        }));
    }
    for h in handles {
        let _ = h.await;
    }
    Ok(())
}

async fn worker_loop(
    pool: PgPool,
    redis_client: redis::Client,
    redis_url: String,
    handle: Handle,
    worker_id: String,
    consumer: String,
) {
    let mut redis_conn = match redis_client.get_multiplexed_tokio_connection().await {
        Ok(c) => Some(c),
        Err(e) => {
            tracing::warn!("redis connect failed: {e}");
            None
        }
    };
    let mut last_reclaim = std::time::Instant::now() - Duration::from_secs(60);
    loop {
        if last_reclaim.elapsed() >= Duration::from_secs(30) {
            last_reclaim = std::time::Instant::now();
            let _ = reclaim_stale(&pool).await;
        }
        match claim_run(&pool, &worker_id).await {
            Ok(Some(run)) => {
                process_run(&pool, &redis_url, &redis_client, &handle, &worker_id, run).await;
            }
            Ok(None) => {
                wait_for_wake(&mut redis_conn, &consumer).await;
            }
            Err(e) => {
                tracing::error!("claim failed: {e}");
                tokio::time::sleep(Duration::from_millis(800)).await;
            }
        }
    }
}

async fn wait_for_wake(conn: &mut Option<redis::aio::MultiplexedConnection>, consumer: &str) {
    let Some(c) = conn.as_mut() else {
        tokio::time::sleep(Duration::from_millis(500)).await;
        return;
    };
    let opts = StreamReadOptions::default()
        .group(STREAM_GROUP, consumer)
        .count(1)
        .block(1500);
    let reply: Option<StreamReadReply> = c
        .xread_options(&[STREAM_KEY], &[">"], &opts)
        .await
        .ok()
        .flatten();
    if let Some(reply) = reply {
        for stream in reply.keys {
            for id in stream.ids {
                let _: redis::RedisResult<i64> = redis::cmd("XACK")
                    .arg(STREAM_KEY)
                    .arg(STREAM_GROUP)
                    .arg(&id.id)
                    .query_async(c)
                    .await;
            }
        }
    } else {
        let _ = c.ping::<String>().await;
    }
}

/// What to do with a run whose worker stopped renewing its lease.
#[derive(Clone, Debug, PartialEq)]
pub(crate) enum Recovery {
    /// Requeue the run for another worker.
    Requeue,
    /// Give up: the run keeps dying its workers, so fail it with this message.
    Exhausted { message: String },
}

/// The recovery counter lives in `backtest_runs.resolved_deps`, the runtime's
/// own jsonb bookkeeping column: no client reads it and a finished run
/// overwrites it. Keeping it there means the cap needs no schema change.
const RECOVERY_KEY: &str = "recovery_attempts";

/// `attempts` counts how often this run already lost its lease and was
/// requeued; the run fails once that reaches `max_attempts`.
pub(crate) fn recovery_after_lost_lease(attempts: i64, max_attempts: i64) -> Recovery {
    if attempts >= max_attempts {
        Recovery::Exhausted {
            message: format!(
                "прогон прерван: аренда потеряна {attempts} раз(а), лимит восстановлений {max_attempts}"
            ),
        }
    } else {
        Recovery::Requeue
    }
}

async fn reclaim_stale(pool: &PgPool) -> Result<(), sqlx::Error> {
    let mut tx = pool.begin().await?;
    let rows = sqlx::query(
        r#"SELECT id,
                  CASE WHEN jsonb_typeof(resolved_deps->$1) = 'number'
                       THEN (resolved_deps->>$1)::bigint ELSE 0 END AS attempts
           FROM backtestthis.backtest_runs
           WHERE status = 'running'
             AND (lease_until < now()
                  OR (lease_until IS NULL
                      AND coalesce(heartbeat_at, started_at, created_at) < now() - interval '120 seconds'))
           ORDER BY coalesce(lease_until, heartbeat_at, started_at, created_at) ASC
           LIMIT $2
           FOR UPDATE SKIP LOCKED"#,
    )
    .bind(RECOVERY_KEY)
    .bind(RECLAIM_LIMIT)
    .fetch_all(&mut *tx)
    .await?;
    for row in rows {
        let id: Uuid = row.get("id");
        let attempts: i64 = row.get("attempts");
        match recovery_after_lost_lease(attempts, MAX_RECOVERY_ATTEMPTS) {
            Recovery::Requeue => {
                sqlx::query(
                    r#"UPDATE backtestthis.backtest_runs
                       SET status = 'pending', worker_id = NULL, lease_until = NULL,
                           heartbeat_at = NULL, stage = 'queued',
                           resolved_deps = jsonb_set(coalesce(resolved_deps, '{}'::jsonb),
                                                    $2::text[], to_jsonb($3::bigint), true)
                       WHERE id = $1"#,
                )
                .bind(id)
                .bind(format!("{{{RECOVERY_KEY}}}"))
                .bind(attempts + 1)
                .execute(&mut *tx)
                .await?;
            }
            Recovery::Exhausted { message } => {
                sqlx::query(
                    r#"UPDATE backtestthis.backtest_runs
                       SET status = 'error', error = $2, finished_at = now(), stage = 'error',
                           worker_id = NULL, lease_until = NULL
                       WHERE id = $1"#,
                )
                .bind(id)
                .bind(message)
                .execute(&mut *tx)
                .await?;
            }
        }
    }
    tx.commit().await
}

fn object_field(snapshot: &Value, key: &str) -> Map<String, Value> {
    snapshot
        .get(key)
        .and_then(|v| v.as_object())
        .cloned()
        .unwrap_or_default()
}

/// Strategy params of a run, as written by the backend into `params_snapshot`.
pub(crate) fn strategy_params(snapshot: &Value) -> Map<String, Value> {
    object_field(snapshot, "strategy")
}

pub(crate) fn snapshot_warmup_bars(snapshot: &Value) -> Option<usize> {
    snapshot
        .get("warmup_bars")
        .and_then(|v| v.as_u64())
        .map(|n| n as usize)
}

pub(crate) fn snapshot_context_bars(snapshot: &Value) -> HashMap<String, usize> {
    let mut out = HashMap::new();
    for (k, v) in object_field(snapshot, "context_bars") {
        if let Some(n) = v.as_u64() {
            if n > 0 {
                out.insert(k, n as usize);
            }
        }
    }
    out
}

/// Dashboard indicator overrides.
/// - When an indicator code appears only once in the version manifest, its alias
///   is rewritten to its code so legacy strategies without `opts.alias` keep working.
/// - When multiple instances share the same code (e.g. `fast_sma` and `slow_sma`),
///   overrides stay keyed by `alias` so each instance receives its own parameters
///   without overwriting siblings.
pub(crate) fn indicator_params(
    snapshot: &Value,
    aliases: &HashMap<String, String>,
) -> Map<String, Value> {
    let raw = object_field(snapshot, "indicators");
    let mut code_counts: HashMap<&str, usize> = HashMap::new();
    for code in aliases.values() {
        *code_counts.entry(code.as_str()).or_insert(0) += 1;
    }
    let mut out = Map::new();
    for (key, value) in raw {
        let target = match aliases.get(&key) {
            Some(code) if code_counts.get(code.as_str()).copied().unwrap_or(0) == 1 => code.clone(),
            _ => key,
        };
        out.insert(target, value);
    }
    out
}

/// alias -> indicator code map from `strategy_versions.indicators_manifest`.
pub(crate) fn alias_map(manifest: &Value) -> HashMap<String, String> {
    let mut out = HashMap::new();
    for item in manifest.as_array().into_iter().flatten() {
        let alias = item.get("alias").and_then(|v| v.as_str());
        let code = item
            .get("indicator")
            .and_then(|v| v.as_str())
            .or_else(|| item.get("code").and_then(|v| v.as_str()));
        if let (Some(alias), Some(code)) = (alias, code) {
            if !alias.is_empty() && !code.is_empty() {
                out.insert(alias.to_string(), code.to_string());
            }
        }
    }
    out
}

async fn claim_run(pool: &PgPool, worker_id: &str) -> Result<Option<ClaimedRun>, sqlx::Error> {
    let row = sqlx::query(
        r#"WITH picked AS (
               SELECT id FROM backtestthis.backtest_runs
               WHERE status = 'pending'
               ORDER BY created_at ASC
               FOR UPDATE SKIP LOCKED
               LIMIT 1
           )
           UPDATE backtestthis.backtest_runs r
           SET status = 'running', worker_id = $1, started_at = now(),
               heartbeat_at = now(), lease_until = now() + interval '120 seconds',
               stage = 'running'
           FROM picked
           WHERE r.id = picked.id
           RETURNING r.id, r.version_hash, r.symbol_id, r.timeframe, r.date_from, r.date_to,
                     r.initial_capital, r.position_size_pct, r.risk_pct, r.commission_pct,
                     r.slippage_pct, r.params_snapshot"#,
    )
    .bind(worker_id)
    .fetch_optional(pool)
    .await?;
    Ok(row.map(|r| ClaimedRun {
        id: r.get("id"),
        version_hash: r.get("version_hash"),
        symbol_id: r.get("symbol_id"),
        timeframe: r.get("timeframe"),
        date_from: r.get("date_from"),
        date_to: r.get("date_to"),
        initial_capital: r.get("initial_capital"),
        position_size_pct: r.get("position_size_pct"),
        risk_pct: r.get("risk_pct"),
        commission_pct: r.get("commission_pct"),
        slippage_pct: r.get("slippage_pct"),
        params_snapshot: r.get("params_snapshot"),
    }))
}

async fn process_run(
    pool: &PgPool,
    redis_url: &str,
    redis_client: &redis::Client,
    handle: &Handle,
    worker_id: &str,
    run: ClaimedRun,
) {
    tracing::info!(run_id = %run.id, version = %run.version_hash, "claimed backtest run");
    let sym_row =
        sqlx::query("SELECT symbol, exchange_code FROM backtestthis.symbols WHERE id = $1")
            .bind(run.symbol_id)
            .fetch_optional(pool)
            .await;
    let (symbol, exchange) = match sym_row {
        Ok(Some(r)) => (
            r.get::<String, _>("symbol"),
            r.get::<String, _>("exchange_code"),
        ),
        _ => {
            mark_error(pool, run.id, "символ не найден").await;
            return;
        }
    };
    let hb_pool = pool.clone();
    let hb_worker = worker_id.to_string();
    let hb_run = run.id;
    let hb_handle = handle.clone();
    let (hb_stop_tx, mut hb_stop_rx) = tokio::sync::oneshot::channel::<()>();
    let heartbeat = handle.spawn(async move {
        loop {
            tokio::select! {
                _ = tokio::time::sleep(Duration::from_secs(30)) => {
                    let res = sqlx::query(
                        "UPDATE backtestthis.backtest_runs SET heartbeat_at = now(), lease_until = now() + interval '120 seconds' WHERE id = $1 AND worker_id = $2 AND status = 'running'"
                    ).bind(hb_run).bind(&hb_worker).execute(&hb_pool).await;
                    if let Err(e) = res { tracing::warn!("heartbeat failed: {e}"); }
                }
                _ = &mut hb_stop_rx => break,
            }
        }
        let _ = &hb_handle;
    });

    let manifest = match sqlx::query(
        "SELECT indicators_manifest FROM backtestthis.strategy_versions WHERE version_hash = $1",
    )
    .bind(&run.version_hash)
    .fetch_optional(pool)
    .await
    {
        Ok(Some(row)) => row.get::<Value, _>("indicators_manifest"),
        Ok(None) => Value::Null,
        Err(e) => {
            tracing::warn!(run_id = %run.id, "indicators_manifest load failed: {e}");
            Value::Null
        }
    };
    let req = BacktestRequest {
        version_hash: run.version_hash.clone(),
        symbol: symbol.clone(),
        exchange: Some(exchange.clone()),
        timeframe: run.timeframe.clone(),
        date_from: run.date_from,
        date_to: run.date_to,
        initial_capital: run.initial_capital,
        position_size_pct: run.position_size_pct,
        risk_pct: run.risk_pct,
        commission_pct: run.commission_pct,
        slippage_pct: run.slippage_pct,
        warmup_bars: snapshot_warmup_bars(&run.params_snapshot),
        context_bars: snapshot_context_bars(&run.params_snapshot),
        params: strategy_params(&run.params_snapshot),
        indicator_params: indicator_params(&run.params_snapshot, &alias_map(&manifest)),
        instrument: crate::model::InstrumentSpec::default(),
    };
    let pool_b = pool.clone();
    let redis = redis_url.to_string();
    let handle_b = handle.clone();
    let run_id = run.id;
    let executor = tokio::task::spawn_blocking(move || -> Result<BacktestOutcome, String> {
        let source =
            handle_b.block_on(crate::db::load_strategy_source(&pool_b, &req.version_hash))?;
        let resolver =
            ArtifactResolver::new(Some(pool_b.clone()), Some(handle_b.clone()), HashMap::new());
        execute_backtest_blocking(
            &handle_b,
            &pool_b,
            &redis,
            Some(run_id),
            resolver,
            &req,
            &source,
            Arc::new(AtomicBool::new(false)),
        )
    })
    .await;
    let _ = hb_stop_tx.send(());
    let _ = heartbeat.await;
    let _ = redis_client;

    match executor {
        Ok(Ok(outcome)) => {
            if let Err(e) = save_outcome(pool, run.id, &outcome).await {
                tracing::error!(run_id = %run.id, "save outcome failed: {e}");
                mark_error(pool, run.id, &format!("save outcome: {e}")).await;
            } else {
                tracing::info!(run_id = %run.id, trades = outcome.trade_count, "backtest done");
            }
        }
        Ok(Err(e)) if e == "cancelled" => {
            let _ = sqlx::query(
                "UPDATE backtestthis.backtest_runs SET status = 'cancelled', finished_at = now(), stage = 'cancelled', lease_until = NULL WHERE id = $1",
            )
            .bind(run.id)
            .execute(pool)
            .await;
        }
        Ok(Err(e)) => {
            tracing::warn!(run_id = %run.id, "backtest error: {e}");
            mark_error(pool, run.id, &e).await;
        }
        Err(join) => {
            mark_error(pool, run.id, &format!("worker join: {join}")).await;
        }
    }
}

async fn mark_error(pool: &PgPool, run_id: Uuid, error: &str) {
    let _ = sqlx::query(
        "UPDATE backtestthis.backtest_runs SET status = 'error', error = $2, finished_at = now(), stage = 'error', lease_until = NULL WHERE id = $1",
    )
    .bind(run_id)
    .bind(error)
    .execute(pool)
    .await;
}

async fn save_outcome(
    pool: &PgPool,
    run_id: Uuid,
    outcome: &BacktestOutcome,
) -> Result<(), sqlx::Error> {
    let mut tx = pool.begin().await?;
    sqlx::query(
        r#"INSERT INTO backtestthis.backtest_reports
               (run_id, kpis, equity, monthly_returns, pnl_histogram, markers, markers_truncated,
                wave_segments, wave_segments_truncated, drawings, drawings_truncated)
           VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
           ON CONFLICT (run_id) DO UPDATE SET
               kpis = EXCLUDED.kpis, equity = EXCLUDED.equity,
               monthly_returns = EXCLUDED.monthly_returns,
               pnl_histogram = EXCLUDED.pnl_histogram,
               markers = EXCLUDED.markers,
               markers_truncated = EXCLUDED.markers_truncated,
               wave_segments = EXCLUDED.wave_segments,
               wave_segments_truncated = EXCLUDED.wave_segments_truncated,
               drawings = EXCLUDED.drawings,
               drawings_truncated = EXCLUDED.drawings_truncated"#,
    )
    .bind(run_id)
    .bind(&outcome.kpis)
    .bind(&outcome.equity)
    .bind(&outcome.monthly_returns)
    .bind(&outcome.pnl_histogram)
    .bind(&outcome.markers)
    .bind(outcome.markers_truncated)
    .bind(&outcome.wave_segments)
    .bind(outcome.wave_segments_truncated)
    .bind(&outcome.drawings)
    .bind(outcome.drawings_truncated)
    .execute(&mut *tx)
    .await?;

    sqlx::query("DELETE FROM backtestthis.backtest_signals WHERE run_id = $1")
        .bind(run_id)
        .execute(&mut *tx)
        .await?;
    sqlx::query("DELETE FROM backtestthis.backtest_events WHERE run_id = $1")
        .bind(run_id)
        .execute(&mut *tx)
        .await?;

    for chunk in outcome.signals.chunks(200) {
        let mut qb: QueryBuilder<Postgres> = QueryBuilder::new(
            "INSERT INTO backtestthis.backtest_signals (run_id, ordinal, \"time\", side, action, qty, price, position_side, position_qty, avg_price, stop_loss, take_profit, commission, realized_pnl, realized_pnl_pct, reason) ",
        );
        qb.push_values(chunk, |mut b, s| {
            b.push_bind(run_id)
                .push_bind(s.ordinal)
                .push_bind(s.time)
                .push_bind(&s.side)
                .push_bind(&s.action)
                .push_bind(s.qty)
                .push_bind(s.price)
                .push_bind(&s.position_side)
                .push_bind(s.position_qty)
                .push_bind(s.avg_price)
                .push_bind(s.stop_loss)
                .push_bind(s.take_profit)
                .push_bind(s.commission)
                .push_bind(s.realized_pnl)
                .push_bind(s.realized_pnl_pct)
                .push_bind(&s.reason);
        });
        qb.build().execute(&mut *tx).await?;
    }

    for chunk in outcome.events.chunks(200) {
        let mut qb: QueryBuilder<Postgres> = QueryBuilder::new(
            "INSERT INTO backtestthis.backtest_events (run_id, ordinal, \"time\", kind, is_marker, side, trade_ordinal, price, stop_loss, take_profit, qty, message, payload) ",
        );
        qb.push_values(chunk, |mut b, e| {
            b.push_bind(run_id)
                .push_bind(e.ordinal)
                .push_bind(e.time)
                .push_bind(&e.kind)
                .push_bind(e.is_marker)
                .push_bind(&e.side)
                .push_bind(e.trade_ordinal)
                .push_bind(e.price)
                .push_bind(e.stop_loss)
                .push_bind(e.take_profit)
                .push_bind(e.qty)
                .push_bind(&e.message)
                .push_bind(&e.payload);
        });
        qb.build().execute(&mut *tx).await?;
    }

    sqlx::query(
        r#"UPDATE backtestthis.backtest_runs
           SET status = 'done', net_profit_pct = $2, max_drawdown_pct = $3, sharpe = $4,
               trade_count = $5, resolved_deps = $6, stage = 'done', error = NULL,
               progress_completed = GREATEST(progress_total, 0), finished_at = now(), lease_until = NULL
           WHERE id = $1"#,
    )
    .bind(run_id)
    .bind(outcome.net_profit_pct)
    .bind(outcome.max_drawdown_pct)
    .bind(outcome.sharpe)
    .bind(outcome.trade_count as i32)
    .bind(&outcome.resolved_deps)
    .execute(&mut *tx)
    .await?;
    tx.commit().await
}
