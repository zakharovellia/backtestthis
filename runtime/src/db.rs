use std::collections::{BTreeMap, HashMap, HashSet};

use chrono::{DateTime, NaiveDate, NaiveTime, Utc};
use redis::AsyncCommands;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use sqlx::{PgPool, Row};
use uuid::Uuid;

use crate::calendar::{Bar, ExchangeCalendar, SpecialSession};

const STRATEGY_STATE_TTL_SECS: i64 = 30 * 24 * 3600;

/// Ошибка загрузки котировок: либо каталог (Postgres), либо Parquet-файлы.
#[derive(Debug, thiserror::Error)]
pub enum QuotesError {
    #[error("db: {0}")]
    Db(#[from] sqlx::Error),
    #[error("parquet: {0}")]
    Parquet(String),
}

#[derive(Clone, Debug)]
pub struct InstrumentSpec {
    pub symbol_id: Uuid,
    pub symbol: String,
    pub exchange: String,
    pub tick_size: Option<f64>,
    pub point_value: Option<f64>,
    pub lot_size: Option<f64>,
}

impl InstrumentSpec {
    pub fn price_unit_value(&self) -> f64 {
        match (self.tick_size, self.point_value) {
            (Some(t), Some(p)) if t > 0.0 && p > 0.0 => p / t,
            _ => 1.0,
        }
    }

    pub fn round_qty(&self, raw: f64) -> f64 {
        if !raw.is_finite() || raw <= 0.0 {
            return 0.0;
        }
        match self.lot_size {
            Some(step) if step > 0.0 => (raw / step).floor() * step,
            _ => raw,
        }
    }
}

// ============================================================================
// Shared catalog, calendar, strategy, and indicator loaders
// ============================================================================

pub async fn load_instrument(
    pool: &PgPool,
    symbol_id: Uuid,
) -> Result<InstrumentSpec, sqlx::Error> {
    let row = sqlx::query(
        "SELECT id, symbol, COALESCE(exchange_code, '') AS exchange_code,
                tick_size::double precision   AS tick_size,
                point_value::double precision AS point_value,
                lot_size::double precision    AS lot_size
         FROM backtestthis.symbols WHERE id = $1",
    )
    .bind(symbol_id)
    .fetch_one(pool)
    .await?;
    Ok(InstrumentSpec {
        symbol_id: row.try_get("id")?,
        symbol: row.try_get("symbol")?,
        exchange: row.try_get("exchange_code")?,
        tick_size: row.try_get("tick_size")?,
        point_value: row.try_get("point_value")?,
        lot_size: row.try_get("lot_size")?,
    })
}

pub async fn load_instrument_by_symbol(
    pool: &PgPool,
    symbol: &str,
) -> Result<Option<InstrumentSpec>, sqlx::Error> {
    let row = sqlx::query(
        "SELECT id, symbol, COALESCE(exchange_code, '') AS exchange_code,
                tick_size::double precision   AS tick_size,
                point_value::double precision AS point_value,
                lot_size::double precision    AS lot_size
         FROM backtestthis.symbols
         WHERE symbol = $1
         ORDER BY is_active DESC, updated_at DESC NULLS LAST
         LIMIT 1",
    )
    .bind(symbol)
    .fetch_optional(pool)
    .await?;

    let Some(r) = row else {
        return Ok(None);
    };
    Ok(Some(InstrumentSpec {
        symbol_id: r.try_get("id")?,
        symbol: r.try_get("symbol")?,
        exchange: r.try_get("exchange_code")?,
        tick_size: r.try_get("tick_size")?,
        point_value: r.try_get("point_value")?,
        lot_size: r.try_get("lot_size")?,
    }))
}

pub async fn load_calendar(
    pool: &PgPool,
    exchange_code: &str,
) -> Result<ExchangeCalendar, sqlx::Error> {
    if exchange_code.is_empty() {
        return Ok(ExchangeCalendar::default());
    }
    let ex_row =
        sqlx::query("SELECT timezone, is_24_7 FROM backtestthis.exchanges WHERE code = $1")
            .bind(exchange_code)
            .fetch_optional(pool)
            .await?;

    let Some(ex_row) = ex_row else {
        return Ok(ExchangeCalendar::default());
    };
    let tz_name: String = ex_row.try_get("timezone")?;
    let is_24_7: bool = ex_row.try_get("is_24_7")?;

    let mut weekly: HashMap<u32, Vec<(NaiveTime, NaiveTime)>> = HashMap::new();
    let sess_rows = sqlx::query(
        "SELECT weekday, start_time, end_time
         FROM backtestthis.trading_sessions WHERE exchange_code = $1",
    )
    .bind(exchange_code)
    .fetch_all(pool)
    .await?;
    for r in sess_rows {
        let wd: i16 = r.try_get("weekday")?;
        let st: Option<NaiveTime> = r.try_get("start_time")?;
        let en: Option<NaiveTime> = r.try_get("end_time")?;
        if let (Some(s), Some(e)) = (st, en) {
            weekly.entry(wd as u32).or_default().push((s, e));
        }
    }

    let mut special: HashMap<NaiveDate, SpecialSession> = HashMap::new();
    let spec_rows = sqlx::query(
        "SELECT session_date, start_time, end_time, is_closed
         FROM backtestthis.special_sessions WHERE exchange_code = $1",
    )
    .bind(exchange_code)
    .fetch_all(pool)
    .await?;
    for r in spec_rows {
        let d: NaiveDate = r.try_get("session_date")?;
        special.insert(
            d,
            SpecialSession {
                start: r.try_get("start_time")?,
                end: r.try_get("end_time")?,
                is_closed: r.try_get("is_closed")?,
            },
        );
    }

    let mut holidays: HashSet<NaiveDate> = HashSet::new();
    let hol_rows = sqlx::query(
        "SELECT holiday_date FROM backtestthis.market_holidays WHERE exchange_code = $1",
    )
    .bind(exchange_code)
    .fetch_all(pool)
    .await?;
    for r in hol_rows {
        let d: NaiveDate = r.try_get("holiday_date")?;
        holidays.insert(d);
    }

    Ok(ExchangeCalendar::new(
        &tz_name, is_24_7, weekly, special, holidays,
    ))
}

pub async fn load_strategy_source(
    pool: &PgPool,
    version_hash: &str,
) -> Result<String, sqlx::Error> {
    let row =
        sqlx::query("SELECT source FROM backtestthis.strategy_versions WHERE version_hash = $1")
            .bind(version_hash)
            .fetch_one(pool)
            .await?;
    row.try_get("source")
}

pub async fn load_custom_indicator_source(
    pool: &PgPool,
    code: &str,
) -> Result<Option<(String, String)>, sqlx::Error> {
    let row = sqlx::query(
        "SELECT iv.version_hash, iv.source
         FROM backtestthis.indicators i
         JOIN backtestthis.indicator_versions iv ON iv.version_hash = i.active_version_hash
         WHERE i.code = $1",
    )
    .bind(code)
    .fetch_optional(pool)
    .await?;
    match row {
        Some(r) => Ok(Some((r.try_get("version_hash")?, r.try_get("source")?))),
        None => Ok(None),
    }
}

pub async fn load_quotes(
    pool: &PgPool,
    symbol_id: Uuid,
    interval: &str,
    from: DateTime<Utc>,
    to: DateTime<Utc>,
) -> Result<Vec<Bar>, QuotesError> {
    let row = sqlx::query("SELECT exchange_code, symbol FROM backtestthis.symbols WHERE id = $1")
        .bind(symbol_id)
        .fetch_one(pool)
        .await?;
    let exchange: String = row.try_get("exchange_code")?;
    let symbol: String = row.try_get("symbol")?;
    let interval_owned = interval.to_string();
    let from_ms = from.timestamp_millis();
    let to_ms = to.timestamp_millis();
    let raw = tokio::task::spawn_blocking(move || {
        crate::quotes_parquet::read_bars(&exchange, &interval_owned, &symbol, from_ms, to_ms)
    })
    .await
    .map_err(|err| QuotesError::Parquet(format!("spawn_blocking: {err}")))?
    .map_err(QuotesError::Parquet)?;
    Ok(raw
        .into_iter()
        .map(|(ts, open, high, low, close, volume)| Bar::new(ts, open, high, low, close, volume))
        .collect())
}

// ============================================================================
// Backtest worker queue and persistence
// ============================================================================

#[derive(Clone, Debug)]
pub struct RunJob {
    pub id: Uuid,
    pub version_hash: String,
    pub symbol_id: Uuid,
    pub timeframe: Option<String>,
    pub date_from: DateTime<Utc>,
    pub date_to: DateTime<Utc>,
    pub initial_capital: f64,
    pub position_size_pct: f64,
    pub risk_pct: Option<f64>,
    pub commission_pct: f64,
    pub slippage_pct: f64,
    pub params_snapshot: Value,
}

#[derive(Clone, Debug, Serialize)]
pub struct SignalRow {
    pub ordinal: i32,
    pub time: DateTime<Utc>,
    pub side: String,
    pub action: String,
    pub qty: f64,
    pub price: f64,
    pub position_side: String,
    pub position_qty: f64,
    pub avg_price: f64,
    pub stop_loss: Option<f64>,
    pub take_profit: Option<f64>,
    pub commission: f64,
    pub realized_pnl: f64,
    pub realized_pnl_pct: f64,
    pub reason: String,
}

#[derive(Clone, Debug, Serialize)]
pub struct EventRow {
    pub ordinal: i32,
    pub time: DateTime<Utc>,
    pub kind: String,
    pub is_marker: bool,
    pub side: String,
    pub trade_ordinal: Option<i32>,
    pub price: Option<f64>,
    pub stop_loss: Option<f64>,
    pub take_profit: Option<f64>,
    pub qty: Option<f64>,
    pub message: String,
    pub payload: Value,
}

#[derive(Clone, Debug)]
pub struct BacktestOutcome {
    pub kpis: Value,
    pub equity: Value,
    pub monthly_returns: Value,
    pub pnl_histogram: Value,
    pub markers: Value,
    pub markers_truncated: bool,
    pub drawings: Value,
    pub drawings_truncated: bool,
    pub signals: Vec<SignalRow>,
    pub events: Vec<EventRow>,
    pub net_profit_pct: f64,
    pub max_drawdown_pct: f64,
    pub trade_count: i32,
    pub resolved_deps: Value,
}

/// Requeues runs whose worker lease expired, then atomically claims one pending run.
pub async fn claim_pending_run(
    pool: &PgPool,
    worker_id: &str,
    lease_secs: i64,
) -> Result<Option<RunJob>, sqlx::Error> {
    let mut tx = pool.begin().await?;

    sqlx::query(
        "UPDATE backtestthis.backtest_runs
         SET status = 'pending', worker_id = NULL, lease_until = NULL, stage = 'requeued'
         WHERE status = 'running' AND lease_until IS NOT NULL AND lease_until < now()",
    )
    .execute(&mut *tx)
    .await?;

    let row = sqlx::query(
        "UPDATE backtestthis.backtest_runs r
         SET status = 'running',
             worker_id = $1,
             started_at = COALESCE(started_at, now()),
             heartbeat_at = now(),
             lease_until = now() + ($2::bigint * interval '1 second'),
             stage = 'loading'
         WHERE r.id = (
             SELECT id FROM backtestthis.backtest_runs
             WHERE status = 'pending'
             ORDER BY created_at ASC
             FOR UPDATE SKIP LOCKED
             LIMIT 1
         )
         RETURNING id, version_hash, symbol_id, timeframe, date_from, date_to,
                   initial_capital, position_size_pct, risk_pct, commission_pct,
                   slippage_pct, params_snapshot",
    )
    .bind(worker_id)
    .bind(lease_secs)
    .fetch_optional(&mut *tx)
    .await?;

    tx.commit().await?;

    let Some(row) = row else {
        return Ok(None);
    };
    Ok(Some(RunJob {
        id: row.try_get("id")?,
        version_hash: row.try_get("version_hash")?,
        symbol_id: row.try_get("symbol_id")?,
        timeframe: row.try_get("timeframe")?,
        date_from: row.try_get("date_from")?,
        date_to: row.try_get("date_to")?,
        initial_capital: row.try_get("initial_capital")?,
        position_size_pct: row.try_get("position_size_pct")?,
        risk_pct: row.try_get("risk_pct")?,
        commission_pct: row.try_get("commission_pct")?,
        slippage_pct: row.try_get("slippage_pct")?,
        params_snapshot: row.try_get("params_snapshot")?,
    }))
}

pub async fn heartbeat(
    pool: &PgPool,
    run_id: Uuid,
    worker_id: &str,
    lease_secs: i64,
) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE backtestthis.backtest_runs
         SET heartbeat_at = now(),
             lease_until = now() + ($3::bigint * interval '1 second')
         WHERE id = $1 AND worker_id = $2 AND status = 'running'",
    )
    .bind(run_id)
    .bind(worker_id)
    .bind(lease_secs)
    .execute(pool)
    .await?;
    Ok(())
}

pub async fn save_outcome(
    pool: &PgPool,
    run_id: Uuid,
    outcome: &BacktestOutcome,
) -> Result<(), sqlx::Error> {
    let mut tx = pool.begin().await?;

    sqlx::query(
        "INSERT INTO backtestthis.backtest_reports
            (run_id, kpis, equity, monthly_returns, pnl_histogram, markers,
             markers_truncated, drawings, drawings_truncated)
         VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
         ON CONFLICT (run_id) DO UPDATE SET
            kpis = EXCLUDED.kpis,
            equity = EXCLUDED.equity,
            monthly_returns = EXCLUDED.monthly_returns,
            pnl_histogram = EXCLUDED.pnl_histogram,
            markers = EXCLUDED.markers,
            markers_truncated = EXCLUDED.markers_truncated,
            drawings = EXCLUDED.drawings,
            drawings_truncated = EXCLUDED.drawings_truncated",
    )
    .bind(run_id)
    .bind(&outcome.kpis)
    .bind(&outcome.equity)
    .bind(&outcome.monthly_returns)
    .bind(&outcome.pnl_histogram)
    .bind(&outcome.markers)
    .bind(outcome.markers_truncated)
    .bind(&outcome.drawings)
    .bind(outcome.drawings_truncated)
    .execute(&mut *tx)
    .await?;

    sqlx::query("DELETE FROM backtestthis.backtest_signals WHERE run_id = $1")
        .bind(run_id)
        .execute(&mut *tx)
        .await?;

    for s in &outcome.signals {
        sqlx::query(
            "INSERT INTO backtestthis.backtest_signals
                (run_id, ordinal, \"time\", side, action, qty, price,
                 position_side, position_qty, avg_price, stop_loss, take_profit,
                 commission, realized_pnl, realized_pnl_pct, reason)
             VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)",
        )
        .bind(run_id)
        .bind(s.ordinal)
        .bind(s.time)
        .bind(&s.side)
        .bind(&s.action)
        .bind(s.qty)
        .bind(s.price)
        .bind(&s.position_side)
        .bind(s.position_qty)
        .bind(s.avg_price)
        .bind(s.stop_loss)
        .bind(s.take_profit)
        .bind(s.commission)
        .bind(s.realized_pnl)
        .bind(s.realized_pnl_pct)
        .bind(&s.reason)
        .execute(&mut *tx)
        .await?;
    }

    sqlx::query("DELETE FROM backtestthis.backtest_events WHERE run_id = $1")
        .bind(run_id)
        .execute(&mut *tx)
        .await?;

    for e in &outcome.events {
        sqlx::query(
            "INSERT INTO backtestthis.backtest_events
                (run_id, ordinal, \"time\", kind, is_marker, side, trade_ordinal,
                 price, stop_loss, take_profit, qty, message, payload)
             VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)",
        )
        .bind(run_id)
        .bind(e.ordinal)
        .bind(e.time)
        .bind(&e.kind)
        .bind(e.is_marker)
        .bind(&e.side)
        .bind(e.trade_ordinal)
        .bind(e.price)
        .bind(e.stop_loss)
        .bind(e.take_profit)
        .bind(e.qty)
        .bind(&e.message)
        .bind(&e.payload)
        .execute(&mut *tx)
        .await?;
    }

    sqlx::query(
        "UPDATE backtestthis.backtest_runs
         SET status = 'done',
             stage = 'done',
             net_profit_pct = $2,
             max_drawdown_pct = $3,
             sharpe = NULL,
             trade_count = $4,
             resolved_deps = $5,
             error = NULL,
             lease_until = NULL,
             finished_at = now()
         WHERE id = $1",
    )
    .bind(run_id)
    .bind(outcome.net_profit_pct)
    .bind(outcome.max_drawdown_pct)
    .bind(outcome.trade_count)
    .bind(&outcome.resolved_deps)
    .execute(&mut *tx)
    .await?;

    tx.commit().await?;
    Ok(())
}

pub async fn mark_failed(pool: &PgPool, run_id: Uuid, message: &str) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE backtestthis.backtest_runs
         SET status = 'error', stage = 'error', error = $2, lease_until = NULL, finished_at = now()
         WHERE id = $1 AND status = 'running'",
    )
    .bind(run_id)
    .bind(message)
    .execute(pool)
    .await?;
    Ok(())
}

pub async fn mark_cancelled(pool: &PgPool, run_id: Uuid) -> Result<(), sqlx::Error> {
    sqlx::query(
        "UPDATE backtestthis.backtest_runs
         SET status = 'cancelled', stage = 'cancelled', lease_until = NULL, finished_at = now()
         WHERE id = $1 AND status IN ('pending', 'running')",
    )
    .bind(run_id)
    .execute(pool)
    .await?;
    Ok(())
}

// ============================================================================
// Live strategy runtime queries and state persistence
// ============================================================================

#[derive(Clone, Debug)]
pub struct ActiveRuntime {
    pub id: Uuid,
    pub version_hash: String,
    pub params: Value,
    pub symbols: Vec<String>,
}

#[derive(Clone, Debug)]
pub struct OpenPosition {
    pub side: String,
    pub qty: f64,
    pub avg_price: f64,
    pub stop_loss: Option<f64>,
    pub take_profit: Option<f64>,
}

#[derive(Deserialize)]
struct InstrumentItem {
    symbol: String,
}

#[derive(Serialize, Deserialize)]
struct StoredState {
    version_hash: String,
    state_data: Value,
    #[serde(default)]
    last_bar_ts: Option<DateTime<Utc>>,
}

#[derive(Deserialize)]
struct RedisBarJson {
    datetime: DateTime<Utc>,
    open: f64,
    high: f64,
    low: f64,
    close: f64,
    #[serde(default)]
    volume: f64,
}

pub fn state_redis_key(runtime_id: Uuid, symbol: &str) -> String {
    format!("backtestthis:strategy_state:{runtime_id}:{symbol}")
}

pub async fn load_active_runtimes(pool: &PgPool) -> Result<Vec<ActiveRuntime>, sqlx::Error> {
    let rows = sqlx::query(
        "SELECT id, version_hash, params, instruments
         FROM backtestthis.strategy_runtime
         WHERE status = 'running' AND paused = false AND version_hash IS NOT NULL
         ORDER BY created_at, id",
    )
    .fetch_all(pool)
    .await?;

    let mut out = Vec::with_capacity(rows.len());
    for r in rows {
        let id: Uuid = r.try_get("id")?;
        let version_hash: String = r.try_get("version_hash")?;
        let params: Value = r.try_get("params")?;
        let instruments_raw: Value = r.try_get("instruments")?;
        let items: Vec<InstrumentItem> =
            serde_json::from_value(instruments_raw).unwrap_or_default();
        let symbols: Vec<String> = items
            .into_iter()
            .map(|i| i.symbol.trim().to_string())
            .filter(|s| !s.is_empty())
            .collect();
        if !symbols.is_empty() {
            out.push(ActiveRuntime {
                id,
                version_hash,
                params,
                symbols,
            });
        }
    }
    Ok(out)
}

/// Loads historical bars from Parquet partitions and merges any newer closed 1min bars from Redis `live:bars:{symbol}:1min`.
pub async fn load_merged_quotes(
    pool: &PgPool,
    redis_client: &redis::Client,
    symbol_id: Uuid,
    symbol: &str,
    interval: &str,
    from: DateTime<Utc>,
    to: DateTime<Utc>,
) -> Result<Vec<Bar>, QuotesError> {
    let row = sqlx::query("SELECT exchange_code FROM backtestthis.symbols WHERE id = $1")
        .bind(symbol_id)
        .fetch_one(pool)
        .await?;
    let exchange: String = row.try_get("exchange_code")?;
    let interval_owned = interval.to_string();
    let symbol_owned = symbol.to_string();
    let from_ms = from.timestamp_millis();
    let to_ms = to.timestamp_millis();
    let raw = tokio::task::spawn_blocking(move || {
        crate::quotes_parquet::read_bars(&exchange, &interval_owned, &symbol_owned, from_ms, to_ms)
    })
    .await
    .map_err(|err| QuotesError::Parquet(format!("spawn_blocking: {err}")))?
    .map_err(QuotesError::Parquet)?;

    let mut by_ts: BTreeMap<i64, Bar> = BTreeMap::new();
    for (ts, open, high, low, close, volume) in raw {
        by_ts.insert(ts, Bar::new(ts, open, high, low, close, volume));
    }

    if interval == "1min" {
        if let Ok(mut conn) = redis_client.get_multiplexed_async_connection().await {
            let key = format!("live:bars:{symbol}:1min");
            let from_sec = from.timestamp();
            let to_sec = to.timestamp();
            let members: Result<Vec<String>, _> = conn.zrangebyscore(&key, from_sec, to_sec).await;
            if let Ok(list) = members {
                for raw in list {
                    if let Ok(b) = serde_json::from_str::<RedisBarJson>(&raw) {
                        let ts = b.datetime.timestamp_millis();
                        by_ts.insert(ts, Bar::new(ts, b.open, b.high, b.low, b.close, b.volume));
                    }
                }
            }
        }
    }

    Ok(by_ts.into_values().collect())
}

pub async fn load_open_position(
    pool: &PgPool,
    runtime_id: Uuid,
    symbol: &str,
) -> Option<OpenPosition> {
    let row = sqlx::query(
        "SELECT side,
                qty::double precision         AS qty,
                entry_price::double precision AS entry_price,
                stop_loss::double precision   AS stop_loss,
                take_profit::double precision AS take_profit
         FROM backtestthis.positions
         WHERE strategy_id = $1 AND symbol = $2 AND status = 'open'
         ORDER BY opened_at DESC
         LIMIT 1",
    )
    .bind(runtime_id)
    .bind(symbol)
    .fetch_optional(pool)
    .await
    .ok()??;

    Some(OpenPosition {
        side: row.try_get("side").ok()?,
        qty: row.try_get("qty").ok()?,
        avg_price: row.try_get("entry_price").ok()?,
        stop_loss: row.try_get("stop_loss").ok().flatten(),
        take_profit: row.try_get("take_profit").ok().flatten(),
    })
}

pub async fn load_saved_state(
    pool: &PgPool,
    redis_client: &redis::Client,
    runtime_id: Uuid,
    symbol: &str,
    version_hash: &str,
) -> Option<Value> {
    if let Ok(mut conn) = redis_client.get_multiplexed_async_connection().await {
        let key = state_redis_key(runtime_id, symbol);
        if let Ok(Some(raw)) = conn.get::<_, Option<String>>(&key).await {
            if let Ok(entry) = serde_json::from_str::<StoredState>(&raw) {
                if entry.version_hash == version_hash && !entry.state_data.is_null() {
                    return Some(entry.state_data);
                }
            }
        }
    }

    let row = sqlx::query(
        "SELECT version_hash, state_data
         FROM backtestthis.strategy_state
         WHERE strategy_runtime_id = $1 AND symbol = $2",
    )
    .bind(runtime_id)
    .bind(symbol)
    .fetch_optional(pool)
    .await
    .ok()??;

    let db_hash: String = row.try_get("version_hash").ok()?;
    let data: Value = row.try_get("state_data").ok()?;
    if db_hash == version_hash && !data.is_null() {
        Some(data)
    } else {
        None
    }
}

pub async fn save_state(
    pool: &PgPool,
    redis_client: &redis::Client,
    runtime_id: Uuid,
    symbol: &str,
    version_hash: &str,
    state_data: &Value,
    last_bar_ts: DateTime<Utc>,
) {
    if let Ok(mut conn) = redis_client.get_multiplexed_async_connection().await {
        let entry = StoredState {
            version_hash: version_hash.to_string(),
            state_data: state_data.clone(),
            last_bar_ts: Some(last_bar_ts),
        };
        if let Ok(raw) = serde_json::to_string(&entry) {
            let key = state_redis_key(runtime_id, symbol);
            let _: Result<(), _> = conn.set_ex(&key, raw, STRATEGY_STATE_TTL_SECS as u64).await;
        }
    }

    let _ = sqlx::query(
        "INSERT INTO backtestthis.strategy_state
            (strategy_runtime_id, symbol, version_hash, state_data, last_bar_ts, updated_at)
         VALUES ($1, $2, $3, $4, $5, now())
         ON CONFLICT (strategy_runtime_id, symbol) DO UPDATE
         SET version_hash = EXCLUDED.version_hash,
             state_data   = EXCLUDED.state_data,
             last_bar_ts  = EXCLUDED.last_bar_ts,
             updated_at   = now()",
    )
    .bind(runtime_id)
    .bind(symbol)
    .bind(version_hash)
    .bind(state_data)
    .bind(last_bar_ts)
    .execute(pool)
    .await;
}

pub async fn touch_heartbeat(pool: &PgPool, runtime_id: Uuid) {
    let _ = sqlx::query(
        "UPDATE backtestthis.strategy_runtime SET heartbeat_at = now(), updated_at = now() WHERE id = $1",
    )
    .bind(runtime_id)
    .execute(pool)
    .await;
}
