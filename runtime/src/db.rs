use crate::model::{
    aggregate_bars, annotate_bars, bucket_ts, is_daily_timeframe, timeframe_step_secs, Bar,
};
use chrono::{DateTime, Duration, Utc};
use redis::AsyncCommands;
use sqlx::{PgPool, Row};

pub async fn load_strategy_source(pool: &PgPool, version_hash: &str) -> Result<String, String> {
    let row =
        sqlx::query("SELECT source FROM backtestthis.strategy_versions WHERE version_hash = $1")
            .bind(version_hash)
            .fetch_optional(pool)
            .await
            .map_err(|e| format!("load strategy source: {e}"))?;
    let Some(row) = row else {
        return Err(format!("версия стратегии {version_hash} не найдена"));
    };
    Ok(row.get::<String, _>("source"))
}

pub async fn resolve_symbol(
    pool: &PgPool,
    symbol: &str,
    exchange: Option<&str>,
) -> Result<(uuid::Uuid, String), String> {
    let row = if let Some(ex) = exchange.filter(|e| !e.is_empty()) {
        sqlx::query(
            r#"SELECT id, exchange_code FROM backtestthis.symbols
               WHERE symbol = $1 AND upper(exchange_code) = upper($2)
               ORDER BY is_active DESC LIMIT 1"#,
        )
        .bind(symbol)
        .bind(ex)
        .fetch_optional(pool)
        .await
    } else {
        sqlx::query(
            r#"SELECT id, exchange_code FROM backtestthis.symbols
               WHERE symbol = $1 ORDER BY is_active DESC, exchange_code LIMIT 1"#,
        )
        .bind(symbol)
        .fetch_optional(pool)
        .await
    }
    .map_err(|e| format!("resolve symbol: {e}"))?;
    let Some(row) = row else {
        return Err(format!("символ {symbol} не найден"));
    };
    Ok((
        row.get::<uuid::Uuid, _>("id"),
        row.get::<String, _>("exchange_code"),
    ))
}

pub async fn load_quotes(
    pool: &PgPool,
    symbol_id: uuid::Uuid,
    timeframe: &str,
    from: DateTime<Utc>,
    to: DateTime<Utc>,
) -> Result<Vec<Bar>, String> {
    let step = timeframe_step_secs(timeframe)?;
    let is_daily = is_daily_timeframe(timeframe);
    let interval = if is_daily { "1D" } else { "1min" };
    let rows = sqlx::query(
        r#"SELECT datetime, open::float8 AS open, high::float8 AS high, low::float8 AS low,
                  close::float8 AS close, volume::float8 AS volume
           FROM backtestthis.quotes
           WHERE symbol_id = $1 AND "interval" = $2
             AND datetime >= $3 AND datetime <= $4
             AND open IS NOT NULL AND high IS NOT NULL AND low IS NOT NULL
             AND close IS NOT NULL AND volume IS NOT NULL
           ORDER BY datetime ASC"#,
    )
    .bind(symbol_id)
    .bind(interval)
    .bind(from)
    .bind(to)
    .fetch_all(pool)
    .await
    .map_err(|e| format!("read quotes: {e}"))?;
    let mut bars = Vec::with_capacity(rows.len());
    for row in rows {
        bars.push(Bar {
            datetime: row.get::<DateTime<Utc>, _>("datetime"),
            open: row.get::<f64, _>("open"),
            high: row.get::<f64, _>("high"),
            low: row.get::<f64, _>("low"),
            close: row.get::<f64, _>("close"),
            volume: row.get::<f64, _>("volume"),
            index: 0,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: String::new(),
        });
    }
    let mut aggregated = if is_daily || step == 60 {
        bars
    } else {
        aggregate_bars(&bars, step)
    };
    annotate_bars(&mut aggregated, step);
    Ok(aggregated)
}

pub async fn append_live_redis_bars(
    redis_url: &str,
    symbol: &str,
    bars: &mut Vec<Bar>,
    timeframe: &str,
) -> Result<(), String> {
    let step = timeframe_step_secs(timeframe)?;
    if step != 60 {
        return Ok(());
    }
    let client = redis::Client::open(redis_url).map_err(|e| format!("redis open: {e}"))?;
    let mut conn = client
        .get_multiplexed_tokio_connection()
        .await
        .map_err(|e| format!("redis connect: {e}"))?;
    let key = format!("live:bars:{symbol}:1min");
    let members: Vec<String> = conn
        .zrange(&key, 0isize, -1)
        .await
        .map_err(|e| format!("zrange {key}: {e}"))?;
    let last_ts = bars.last().map(|b| b.ts()).unwrap_or(0);
    for member in members {
        if let Ok(mut v) = serde_json::from_str::<serde_json::Value>(&member) {
            let Some(ts_str) = v.get("datetime").and_then(|x| x.as_str()) else {
                continue;
            };
            let Ok(dt) = DateTime::parse_from_rfc3339(ts_str).map(|d| d.with_timezone(&Utc)) else {
                continue;
            };
            if dt.timestamp() <= last_ts {
                continue;
            }
            let g = |k: &str| v.get(k).and_then(|x| x.as_f64()).unwrap_or(0.0);
            bars.push(Bar {
                datetime: dt,
                open: g("open"),
                high: g("high"),
                low: g("low"),
                close: g("close"),
                volume: g("volume"),
                index: 0,
                is_session_start: false,
                is_session_end: false,
                seconds_to_session_end: 0,
                trading_date: String::new(),
            });
            let _ = &mut v;
        }
    }
    bars.sort_by_key(|b| b.datetime);
    bars.dedup_by_key(|b| bucket_ts(b.ts(), step));
    annotate_bars(bars, step);
    Ok(())
}

pub fn warmup_from(date_from: DateTime<Utc>, warmup_bars: usize, step_secs: i64) -> DateTime<Utc> {
    date_from - Duration::seconds((warmup_bars as i64).saturating_mul(step_secs).max(0))
}

pub async fn load_quotes_for_window(
    pool: &PgPool,
    symbol: &str,
    exchange: Option<&str>,
    timeframe: &str,
    date_from: DateTime<Utc>,
    date_to: DateTime<Utc>,
    warmup_bars: usize,
) -> Result<Vec<Bar>, String> {
    let (symbol_id, _ex) = resolve_symbol(pool, symbol, exchange).await?;
    let step = timeframe_step_secs(timeframe)?;
    let from = warmup_from(date_from, warmup_bars + 2, step);
    let to = date_to + Duration::seconds(step);
    load_quotes(pool, symbol_id, timeframe, from, to).await
}
