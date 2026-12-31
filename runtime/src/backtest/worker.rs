use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::time::Duration;

use chrono::{DateTime, Utc};
use redis::AsyncCommands;
use serde_json::json;
use sqlx::PgPool;
use tracing::{error, info, warn};
use uuid::Uuid;

use crate::backtest::engine::{run_backtest, BacktestConfig, TfSeries};
use crate::calendar::{timeframe_secs, Bar, ExchangeCalendar};
use crate::db::{self, RunJob};
use crate::indicator::{IndicatorEngine, IndicatorSpec};
use crate::strategy::{parse_strategy_meta, StrategyError};

const LEASE_SECS: i64 = 120;
const HEARTBEAT_SECS: u64 = 30;
const WAKE_STREAM: &str = "backtestthis:runtime:wake";

pub struct WorkerConfig {
    pub worker_id: String,
    pub run_timeout: Duration,
}

pub async fn run_loop(
    pool: PgPool,
    redis_client: Option<redis::Client>,
    ind_engine: IndicatorEngine,
    cfg: WorkerConfig,
    shutdown: Arc<AtomicBool>,
) {
    info!(worker_id = %cfg.worker_id, timeout_secs = cfg.run_timeout.as_secs(), "backtest-runtime worker started");

    while !shutdown.load(Ordering::Relaxed) {
        match db::claim_pending_run(&pool, &cfg.worker_id, LEASE_SECS).await {
            Ok(Some(job)) => {
                process_job(&pool, redis_client.as_ref(), &ind_engine, &cfg, job).await;
            }
            Ok(None) => {
                wait_for_wake(redis_client.as_ref(), &shutdown).await;
            }
            Err(err) => {
                error!(error = %err, "claim_pending_run failed");
                tokio::time::sleep(Duration::from_secs(2)).await;
            }
        }
    }
    info!(worker_id = %cfg.worker_id, "backtest-runtime worker stopped");
}

async fn wait_for_wake(redis_client: Option<&redis::Client>, shutdown: &Arc<AtomicBool>) {
    if shutdown.load(Ordering::Relaxed) {
        return;
    }
    if let Some(client) = redis_client {
        if let Ok(mut conn) = client.get_multiplexed_async_connection().await {
            let _: Result<redis::Value, _> = redis::cmd("XREAD")
                .arg("COUNT")
                .arg(1)
                .arg("BLOCK")
                .arg(3000)
                .arg("STREAMS")
                .arg(WAKE_STREAM)
                .arg("$")
                .query_async(&mut conn)
                .await;
            return;
        }
    }
    tokio::time::sleep(Duration::from_secs(2)).await;
}

async fn check_cancelled(redis_client: Option<&redis::Client>, run_id: Uuid) -> bool {
    let Some(client) = redis_client else {
        return false;
    };
    let Ok(mut conn) = client.get_multiplexed_async_connection().await else {
        return false;
    };
    let key = format!("backtestthis:bt:cancel:{run_id}");
    conn.exists(&key).await.unwrap_or(false)
}

async fn process_job(
    pool: &PgPool,
    redis_client: Option<&redis::Client>,
    ind_engine: &IndicatorEngine,
    cfg: &WorkerConfig,
    job: RunJob,
) {
    let run_id = job.id;
    info!(%run_id, version = %job.version_hash, "starting backtest run");

    let cancelled = Arc::new(AtomicBool::new(false));
    let hb_done = Arc::new(AtomicBool::new(false));

    // Background heartbeat + cancellation watcher.
    let hb_pool = pool.clone();
    let hb_redis = redis_client.cloned();
    let hb_worker = cfg.worker_id.clone();
    let hb_cancel = cancelled.clone();
    let hb_stop = hb_done.clone();
    let hb_task = tokio::spawn(async move {
        let mut tick = tokio::time::interval(Duration::from_secs(HEARTBEAT_SECS));
        tick.tick().await;
        while !hb_stop.load(Ordering::Relaxed) {
            tick.tick().await;
            if hb_stop.load(Ordering::Relaxed) {
                break;
            }
            if check_cancelled(hb_redis.as_ref(), run_id).await {
                hb_cancel.store(true, Ordering::Relaxed);
                break;
            }
            if let Err(err) = db::heartbeat(&hb_pool, run_id, &hb_worker, LEASE_SECS).await {
                warn!(%run_id, error = %err, "heartbeat failed");
            }
        }
    });

    let res = execute_job(pool, ind_engine, &job, cfg.run_timeout, cancelled.clone()).await;

    hb_done.store(true, Ordering::Relaxed);
    hb_task.abort();

    match res {
        Ok(outcome) => {
            if let Err(err) = db::save_outcome(pool, run_id, &outcome).await {
                error!(%run_id, error = %err, "save_outcome failed");
                let _ = db::mark_failed(pool, run_id, &format!("save_outcome: {err}")).await;
            } else {
                info!(
                    %run_id,
                    signals = outcome.signals.len(),
                    net_profit_pct = outcome.net_profit_pct,
                    "backtest run finished"
                );
            }
        }
        Err(JobError::Cancelled) => {
            info!(%run_id, "backtest run cancelled");
            let _ = db::mark_cancelled(pool, run_id).await;
        }
        Err(err) => {
            let msg = err.to_string();
            error!(%run_id, error = %msg, "backtest run failed");
            let _ = db::mark_failed(pool, run_id, &msg).await;
        }
    }
}

#[derive(Debug, thiserror::Error)]
enum JobError {
    #[error("cancelled")]
    Cancelled,
    #[error("{0}")]
    Failed(String),
}

async fn load_tf_bars(
    pool: &PgPool,
    symbol_id: Uuid,
    cal: &ExchangeCalendar,
    tf: &str,
    from: DateTime<Utc>,
    to: DateTime<Utc>,
) -> Result<Vec<Bar>, JobError> {
    let step =
        timeframe_secs(tf).ok_or_else(|| JobError::Failed(format!("invalid timeframe {tf}")))?;
    if tf == "1D" {
        let mut daily = db::load_quotes(pool, symbol_id, "1D", from, to)
            .await
            .map_err(|e| JobError::Failed(format!("load 1D quotes: {e}")))?;
        if !daily.is_empty() {
            cal.annotate_bars(&mut daily);
            return Ok(daily);
        }
    }
    let mut mins = db::load_quotes(pool, symbol_id, "1min", from, to)
        .await
        .map_err(|e| JobError::Failed(format!("load 1min quotes: {e}")))?;
    cal.annotate_bars(&mut mins);
    if step <= 60 {
        Ok(mins)
    } else {
        Ok(cal.aggregate_bars(&mins, step))
    }
}

async fn execute_job(
    pool: &PgPool,
    ind_engine: &IndicatorEngine,
    job: &RunJob,
    run_timeout: Duration,
    cancelled: Arc<AtomicBool>,
) -> Result<db::BacktestOutcome, JobError> {
    let instrument = db::load_instrument(pool, job.symbol_id)
        .await
        .map_err(|e| JobError::Failed(format!("load instrument: {e}")))?;
    let calendar = db::load_calendar(pool, &instrument.exchange)
        .await
        .map_err(|e| JobError::Failed(format!("load calendar: {e}")))?;
    let source = db::load_strategy_source(pool, &job.version_hash)
        .await
        .map_err(|e| JobError::Failed(format!("load strategy: {e}")))?;

    let mut meta = parse_strategy_meta(&source, job.timeframe.as_deref(), &job.params_snapshot)
        .map_err(|e| JobError::Failed(format!("parse strategy meta: {e}")))?;
    info!(
        run_id = %job.id,
        strategy = %meta.name,
        symbol = %instrument.symbol,
        timeframe = %meta.timeframe,
        "executing backtest"
    );

    // Resolve any custom Luau indicators from PostgreSQL.
    let mut resolved_deps: HashMap<String, String> = HashMap::new();
    for ind in &mut meta.indicators {
        if let Some((ver_hash, ind_src)) =
            db::load_custom_indicator_source(pool, &ind.code)
                .await
                .map_err(|e| JobError::Failed(format!("load indicator {}: {e}", ind.code)))?
        {
            ind.custom_source = Some(ind_src);
            resolved_deps.insert(ind.code.clone(), ver_hash);
        }
    }

    let base_step = timeframe_secs(&meta.timeframe)
        .ok_or_else(|| JobError::Failed(format!("unsupported timeframe {}", meta.timeframe)))?;
    let base_from = job.date_from - calendar.warmup_lookback(meta.warmup_bars.max(100), base_step);
    let base_bars = load_tf_bars(
        pool,
        job.symbol_id,
        &calendar,
        &meta.timeframe,
        base_from,
        job.date_to,
    )
    .await?;
    if base_bars.is_empty() {
        return Err(JobError::Failed("no quotes in requested date range".into()));
    }

    // Group indicators by timeframe and compute each TF in one batch gRPC call.
    let mut by_tf: HashMap<String, Vec<IndicatorSpec>> = HashMap::new();
    for ind in &meta.indicators {
        by_tf
            .entry(ind.timeframe.clone())
            .or_default()
            .push(ind.clone());
    }

    let base_specs = by_tf.remove(&meta.timeframe).unwrap_or_default();
    let base_inds = ind_engine
        .compute(&base_bars, &base_specs)
        .await
        .map_err(|e| JobError::Failed(e.to_string()))?;

    let base_tf = TfSeries {
        timeframe: meta.timeframe.clone(),
        step_secs: base_step,
        bars: base_bars,
        indicators: base_inds,
    };

    let mut htfs = Vec::with_capacity(meta.timeframes.len());
    for tf in &meta.timeframes {
        let step = timeframe_secs(tf).unwrap_or(3600);
        let h_from = job.date_from - calendar.warmup_lookback(meta.warmup_bars.max(100), step);
        let h_bars = load_tf_bars(pool, job.symbol_id, &calendar, tf, h_from, job.date_to).await?;
        let specs = by_tf.remove(tf).unwrap_or_default();
        let h_inds = ind_engine
            .compute(&h_bars, &specs)
            .await
            .map_err(|e| JobError::Failed(e.to_string()))?;
        htfs.push(TfSeries {
            timeframe: tf.clone(),
            step_secs: step,
            bars: h_bars,
            indicators: h_inds,
        });
    }

    let cfg = BacktestConfig {
        date_from_ms: job.date_from.timestamp_millis(),
        date_to_ms: job.date_to.timestamp_millis(),
        initial_capital: job.initial_capital,
        position_size_pct: job.position_size_pct,
        risk_pct: job.risk_pct,
        commission_pct: job.commission_pct,
        slippage_pct: job.slippage_pct,
        instrument,
        timeout: run_timeout,
        resolved_deps: json!(resolved_deps),
    };

    let res = tokio::task::spawn_blocking(move || {
        run_backtest(&source, &meta, base_tf, htfs, cfg, cancelled)
    })
    .await
    .map_err(|e| JobError::Failed(format!("backtest task panic: {e}")))?;

    match res {
        Ok(outcome) => Ok(outcome),
        Err(StrategyError::Cancelled) => Err(JobError::Cancelled),
        Err(err) => Err(JobError::Failed(err.to_string())),
    }
}
