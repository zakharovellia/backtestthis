use crate::calendar::{parse_timezone, ExchangeCalendar};
use crate::model::{
    aggregate_bars_with_calendar, annotate_bars, bucket_ts, is_daily_timeframe,
    timeframe_step_secs, Bar, InstrumentSpec,
};
use chrono::{DateTime, Duration, NaiveDate, NaiveTime, Utc};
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

pub async fn resolve_symbol_spec(
    pool: &PgPool,
    symbol: &str,
    exchange: Option<&str>,
) -> Result<(uuid::Uuid, InstrumentSpec), String> {
    let row = if let Some(ex) = exchange.filter(|e| !e.is_empty()) {
        sqlx::query(
            r#"SELECT id, exchange_code, symbol, type, tick_size, point_value, lot_size
               FROM backtestthis.symbols
               WHERE symbol = $1 AND upper(exchange_code) = upper($2)
               ORDER BY is_active DESC LIMIT 1"#,
        )
        .bind(symbol)
        .bind(ex)
        .fetch_optional(pool)
        .await
    } else {
        sqlx::query(
            r#"SELECT id, exchange_code, symbol, type, tick_size, point_value, lot_size
               FROM backtestthis.symbols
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
    let id = row.get::<uuid::Uuid, _>("id");
    let spec = InstrumentSpec {
        symbol: row.get::<String, _>("symbol"),
        exchange: row.get::<String, _>("exchange_code"),
        asset_type: row.get::<Option<String>, _>("type"),
        tick_size: row.get::<Option<f64>, _>("tick_size"),
        point_value: row.get::<Option<f64>, _>("point_value"),
        lot_size: row.get::<Option<f64>, _>("lot_size"),
    };
    Ok((id, spec))
}

pub async fn resolve_symbol(
    pool: &PgPool,
    symbol: &str,
    exchange: Option<&str>,
) -> Result<(uuid::Uuid, String), String> {
    let (id, spec) = resolve_symbol_spec(pool, symbol, exchange).await?;
    Ok((id, spec.exchange))
}

pub async fn load_exchange_calendar(
    pool: &PgPool,
    exchange_code: &str,
) -> Result<Option<ExchangeCalendar>, String> {
    if exchange_code.trim().is_empty() {
        return Ok(None);
    }
    let row = sqlx::query(
        r#"SELECT code, timezone, is_24_7
           FROM backtestthis.exchanges
           WHERE upper(code) = upper($1)
           LIMIT 1"#,
    )
    .bind(exchange_code)
    .fetch_optional(pool)
    .await
    .map_err(|e| format!("load exchange {exchange_code}: {e}"))?;
    let Some(row) = row else {
        return Ok(None);
    };
    let code: String = row.get("code");
    let tz_name: String = row.get("timezone");
    let is_24_7: bool = row.get("is_24_7");
    let tz = parse_timezone(&tz_name)?;
    let mut cal = ExchangeCalendar::new(code.clone(), tz, is_24_7);
    if is_24_7 {
        return Ok(Some(cal));
    }

    let sessions = sqlx::query(
        r#"SELECT weekday, start_time, end_time
           FROM backtestthis.trading_sessions
           WHERE exchange_code = $1
             AND start_time IS NOT NULL AND end_time IS NOT NULL
           ORDER BY weekday, start_time"#,
    )
    .bind(&code)
    .fetch_all(pool)
    .await
    .map_err(|e| format!("load trading_sessions {code}: {e}"))?;
    for r in sessions {
        let weekday: i16 = r.get("weekday");
        let start: NaiveTime = r.get("start_time");
        let end: NaiveTime = r.get("end_time");
        if (1..=7).contains(&weekday) {
            cal.add_session(weekday as u32, start, end);
        }
    }

    let specials = sqlx::query(
        r#"SELECT session_date, start_time, end_time, is_closed
           FROM backtestthis.special_sessions
           WHERE exchange_code = $1
           ORDER BY session_date, start_time"#,
    )
    .bind(&code)
    .fetch_all(pool)
    .await
    .map_err(|e| format!("load special_sessions {code}: {e}"))?;
    for r in specials {
        let session_date: NaiveDate = r.get("session_date");
        let start: Option<NaiveTime> = r.get("start_time");
        let end: Option<NaiveTime> = r.get("end_time");
        let is_closed: bool = r.get("is_closed");
        cal.add_special(session_date, is_closed, start, end);
    }

    let holidays = sqlx::query(
        r#"SELECT holiday_date
           FROM backtestthis.market_holidays
           WHERE exchange_code = $1"#,
    )
    .bind(&code)
    .fetch_all(pool)
    .await
    .map_err(|e| format!("load market_holidays {code}: {e}"))?;
    for r in holidays {
        let holiday_date: NaiveDate = r.get("holiday_date");
        cal.add_holiday(holiday_date);
    }

    Ok(Some(cal))
}

pub fn annotate_with_calendar(
    bars: &mut [Bar],
    step_secs: i64,
    calendar: Option<&ExchangeCalendar>,
    is_live_tail: bool,
) {
    if let Some(cal) = calendar {
        cal.annotate_bars(bars, step_secs, is_live_tail);
    } else {
        annotate_bars(bars, step_secs);
        if is_live_tail {
            crate::model::annotate_live_tail(bars, step_secs);
        }
    }
}

pub async fn load_quotes(
    pool: &PgPool,
    symbol_id: uuid::Uuid,
    timeframe: &str,
    from: DateTime<Utc>,
    to: DateTime<Utc>,
    calendar: Option<&ExchangeCalendar>,
) -> Result<Vec<Bar>, String> {
    let step = timeframe_step_secs(timeframe)?;
    let is_daily = is_daily_timeframe(timeframe);
    let use_calendar_agg = calendar.is_some_and(ExchangeCalendar::has_schedule);
    if !is_daily && step > 60 && !use_calendar_agg {
        let rows = sqlx::query(
            r#"SELECT to_timestamp((floor(extract(epoch from datetime))::bigint / $4) * $4) AS bucket,
                      (array_agg(open::float8 ORDER BY datetime ASC))[1] AS open,
                      max(high::float8) AS high,
                      min(low::float8) AS low,
                      (array_agg(close::float8 ORDER BY datetime DESC))[1] AS close,
                      sum(volume::float8) AS volume
               FROM backtestthis.quotes
               WHERE symbol_id = $1 AND "interval" = '1min'
                 AND datetime >= $2 AND datetime <= $3
                 AND open IS NOT NULL AND high IS NOT NULL AND low IS NOT NULL
                 AND close IS NOT NULL AND volume IS NOT NULL
               GROUP BY 1
               ORDER BY 1 ASC"#,
        )
        .bind(symbol_id)
        .bind(from)
        .bind(to)
        .bind(step)
        .fetch_all(pool)
        .await
        .map_err(|e| format!("read quotes: {e}"))?;
        let mut bars: Vec<Bar> = rows
            .into_iter()
            .map(|row| {
                Bar::new(
                    row.get("bucket"),
                    row.get("open"),
                    row.get("high"),
                    row.get("low"),
                    row.get("close"),
                    row.get("volume"),
                )
            })
            .collect();
        annotate_with_calendar(&mut bars, step, calendar, false);
        return Ok(bars);
    }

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
    let bars: Vec<Bar> = rows
        .into_iter()
        .map(|row| {
            Bar::new(
                row.get("datetime"),
                row.get("open"),
                row.get("high"),
                row.get("low"),
                row.get("close"),
                row.get("volume"),
            )
        })
        .collect();
    let mut aggregated = if is_daily || step == 60 {
        bars
    } else {
        aggregate_bars_with_calendar(&bars, step, calendar)
            .into_iter()
            .map(|(b, _)| b)
            .collect()
    };
    annotate_with_calendar(&mut aggregated, step, calendar, false);
    Ok(aggregated)
}

/// Converts a required number of trading bars into a conservative calendar
/// lookback duration so markets with overnight closures, weekends and holidays
/// (e.g. MOEX) still receive the full bar count.
pub fn warmup_calendar_lookback(bars: usize, step_secs: i64) -> Duration {
    let n = (bars as i64).max(1);
    let step = step_secs.max(60);
    if step >= 86400 {
        let days = ((n as f64) * 1.7).ceil() as i64 + 14;
        Duration::days(days)
    } else {
        // ~4x trading-to-calendar ratio plus a 7-day buffer for holiday weeks.
        Duration::seconds(n.saturating_mul(step).saturating_mul(4)) + Duration::days(7)
    }
}

/// Loads quotes for `[date_from, date_to]` preceded by at least `min_warmup_bars`
/// trading bars and at least `min_warmup_days` calendar days (when available),
/// trimming excess pre-window bars so 24/7 markets do not pay for the
/// conservative calendar multiplier.
pub async fn load_quotes_with_warmup_days(
    pool: &PgPool,
    symbol_id: uuid::Uuid,
    timeframe: &str,
    date_from: DateTime<Utc>,
    date_to: DateTime<Utc>,
    min_warmup_bars: usize,
    min_warmup_days: usize,
    calendar: Option<&ExchangeCalendar>,
) -> Result<Vec<Bar>, String> {
    let step = timeframe_step_secs(timeframe)?;
    let bar_lookback = match calendar {
        Some(cal) => cal.warmup_lookback(date_from, min_warmup_bars.max(2), step),
        None => warmup_calendar_lookback(min_warmup_bars.max(2), step),
    };
    let lookback = if min_warmup_days > 0 {
        bar_lookback.max(Duration::days(min_warmup_days as i64 + 1))
    } else {
        bar_lookback
    };
    let from = date_from - lookback;
    let to = date_to + Duration::seconds(step);
    let mut bars = load_quotes(pool, symbol_id, timeframe, from, to, calendar).await?;
    let keep_pre = min_warmup_bars.saturating_add(32);
    let first_in_window = bars
        .iter()
        .position(|b| b.datetime >= date_from)
        .unwrap_or(bars.len());
    if min_warmup_days == 0 && first_in_window > keep_pre {
        bars = bars.split_off(first_in_window - keep_pre);
        annotate_with_calendar(&mut bars, step, calendar, false);
    }
    Ok(bars)
}

/// Reads the streamer's live:open:{symbol} snapshot (forming or just-closed
/// minute) for tick evaluation.
pub async fn load_live_open(redis_url: &str, symbol: &str) -> Result<Option<Bar>, String> {
    let client = redis::Client::open(redis_url).map_err(|e| format!("redis open: {e}"))?;
    let mut conn = client
        .get_multiplexed_tokio_connection()
        .await
        .map_err(|e| format!("redis connect: {e}"))?;
    let key = format!("live:open:{symbol}");
    let payload: Option<String> = conn
        .get(&key)
        .await
        .map_err(|e| format!("get {key}: {e}"))?;
    let Some(payload) = payload else {
        return Ok(None);
    };
    let value: serde_json::Value =
        serde_json::from_str(&payload).map_err(|e| format!("parse {key}: {e}"))?;
    let bar = value.get("bar").cloned().unwrap_or(serde_json::Value::Null);
    let Some(datetime) = bar
        .get("datetime")
        .and_then(|v| v.as_str())
        .and_then(|s| DateTime::parse_from_rfc3339(s).ok())
        .map(|d| d.with_timezone(&Utc))
    else {
        return Ok(None);
    };
    let num = |name: &str| bar.get(name).and_then(|v| v.as_f64()).unwrap_or(0.0);
    Ok(Some(Bar::new(
        datetime,
        num("open"),
        num("high"),
        num("low"),
        num("close"),
        num("volume"),
    )))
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
            bars.push(Bar::new(
                dt,
                g("open"),
                g("high"),
                g("low"),
                g("close"),
                g("volume"),
            ));
            let _ = &mut v;
        }
    }
    bars.sort_by_key(|b| b.datetime);
    bars.dedup_by_key(|b| bucket_ts(b.ts(), step));
    annotate_bars(bars, step);
    Ok(())
}
