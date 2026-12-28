use std::collections::{BTreeMap, HashMap, HashSet};

use chrono::{DateTime, NaiveDate, NaiveTime, Utc};
use redis::AsyncCommands;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use sqlx::{PgPool, Row};
use uuid::Uuid;

use crate::calendar::{Bar, ExchangeCalendar, SpecialSession};

const STRATEGY_STATE_TTL_SECS: i64 = 30 * 24 * 3600;

#[derive(Clone, Debug)]
pub struct ActiveRuntime {
    pub id: Uuid,
    pub version_hash: String,
    pub params: Value,
    pub symbols: Vec<String>,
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

pub async fn load_calendar(pool: &PgPool, exchange: &str) -> Result<ExchangeCalendar, sqlx::Error> {
    if exchange.is_empty() {
        return Ok(ExchangeCalendar::default());
    }
    let ex_row =
        sqlx::query("SELECT timezone, is_24_7 FROM backtestthis.exchanges WHERE code = $1")
            .bind(exchange)
            .fetch_optional(pool)
            .await?;

    let Some(ex_row) = ex_row else {
        return Ok(ExchangeCalendar::default());
    };
    let tz: String = ex_row.try_get("timezone")?;
    let is_24_7: bool = ex_row.try_get("is_24_7")?;

    let mut weekly: HashMap<u32, Vec<(NaiveTime, NaiveTime)>> = HashMap::new();
    let sess_rows = sqlx::query(
        "SELECT day_of_week, start_time, end_time
         FROM backtestthis.trading_sessions
         WHERE exchange_code = $1 AND is_active = true
         ORDER BY day_of_week, start_time",
    )
    .bind(exchange)
    .fetch_all(pool)
    .await?;
    for r in sess_rows {
        let dow: i16 = r.try_get("day_of_week")?;
        let st: NaiveTime = r.try_get("start_time")?;
        let en: NaiveTime = r.try_get("end_time")?;
        let weekday = if dow == 0 { 7 } else { dow as u32 };
        weekly.entry(weekday).or_default().push((st, en));
    }

    let mut special: HashMap<NaiveDate, SpecialSession> = HashMap::new();
    let sp_rows = sqlx::query(
        "SELECT date, start_time, end_time, is_closed
         FROM backtestthis.special_sessions
         WHERE exchange_code = $1",
    )
    .bind(exchange)
    .fetch_all(pool)
    .await?;
    for r in sp_rows {
        let date: NaiveDate = r.try_get("date")?;
        let start: Option<NaiveTime> = r.try_get("start_time")?;
        let end: Option<NaiveTime> = r.try_get("end_time")?;
        let is_closed: bool = r.try_get("is_closed")?;
        special.insert(
            date,
            SpecialSession {
                start,
                end,
                is_closed,
            },
        );
    }

    let mut holidays: HashSet<NaiveDate> = HashSet::new();
    let hol_rows =
        sqlx::query("SELECT date FROM backtestthis.market_holidays WHERE exchange_code = $1")
            .bind(exchange)
            .fetch_all(pool)
            .await?;
    for r in hol_rows {
        let date: NaiveDate = r.try_get("date")?;
        holidays.insert(date);
    }

    Ok(ExchangeCalendar::new(
        &tz, is_24_7, weekly, special, holidays,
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
) -> Result<Option<String>, sqlx::Error> {
    let row = sqlx::query(
        "SELECT iv.source
         FROM backtestthis.indicators i
         JOIN backtestthis.indicator_versions iv ON iv.indicator_id = i.id
         WHERE i.code = $1 AND i.kind = 'user'
         ORDER BY iv.created_at DESC
         LIMIT 1",
    )
    .bind(code)
    .fetch_optional(pool)
    .await?;
    match row {
        Some(r) => Ok(Some(r.try_get("source")?)),
        None => Ok(None),
    }
}

/// Ошибка загрузки котировок: либо каталог (Postgres), либо Parquet-файлы.
#[derive(Debug, thiserror::Error)]
pub enum QuotesError {
    #[error("db: {0}")]
    Db(#[from] sqlx::Error),
    #[error("parquet: {0}")]
    Parquet(String),
}

/// Loads historical bars from the Parquet partitions and merges any newer closed 1min bars from Redis `live:bars:{symbol}:1min`.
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
