use crate::calendar::ExchangeCalendar;
use chrono::{DateTime, Datelike, NaiveDate, TimeZone, Utc};
use serde::{Deserialize, Serialize};
use serde_json::Value;

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq)]
pub struct InstrumentSpec {
    #[serde(default)]
    pub symbol: String,
    #[serde(default)]
    pub exchange: String,
    #[serde(default)]
    pub asset_type: Option<String>,
    #[serde(default)]
    pub tick_size: Option<f64>,
    #[serde(default)]
    pub point_value: Option<f64>,
    #[serde(default)]
    pub lot_size: Option<f64>,
}

impl InstrumentSpec {
    /// Monetary multiplier per 1.0 of price movement: `point_value / tick_size`
    /// for futures contracts, `1.0` for spot/equities/linear perpetuals.
    pub fn price_unit_value(&self) -> f64 {
        match (self.tick_size, self.point_value) {
            (Some(ts), Some(pv)) if ts.is_finite() && pv.is_finite() && ts > 0.0 && pv > 0.0 => {
                pv / ts
            }
            _ => 1.0,
        }
    }

    pub fn is_futures(&self) -> bool {
        if self
            .asset_type
            .as_deref()
            .is_some_and(|t| t.eq_ignore_ascii_case("FUTURES"))
        {
            return true;
        }
        matches!(
            (self.tick_size, self.point_value),
            (Some(ts), Some(pv)) if ts.is_finite() && pv.is_finite() && ts > 0.0 && pv > 0.0
        )
    }

    pub fn effective_lot_size(&self) -> Option<f64> {
        if let Some(step) = self.lot_size {
            if step.is_finite() && step > 0.0 {
                return Some(step);
            }
        }
        if self.is_futures() {
            return Some(1.0);
        }
        None
    }

    /// Floors `raw_qty` to whole multiples of `effective_lot_size`.
    /// Returns `0.0` when capital is below one lot/contract.
    pub fn round_qty(&self, raw_qty: f64) -> f64 {
        if !raw_qty.is_finite() || raw_qty <= 0.0 {
            return 0.0;
        }
        let Some(step) = self.effective_lot_size() else {
            return raw_qty;
        };
        let lots = (raw_qty / step + 1e-9).floor();
        if lots < 1.0 {
            return 0.0;
        }
        ((lots * step) * 1e10).round() / 1e10
    }

    pub fn is_empty(&self) -> bool {
        self.symbol.is_empty()
            && self.exchange.is_empty()
            && self.asset_type.is_none()
            && self.tick_size.is_none()
            && self.point_value.is_none()
            && self.lot_size.is_none()
    }

    pub fn to_lua_json(&self) -> Value {
        serde_json::json!({
            "symbol": self.symbol,
            "exchange": self.exchange,
            "asset_type": self.asset_type,
            "tick_size": self.tick_size,
            "point_value": self.point_value,
            "lot_size": self.effective_lot_size(),
            "price_unit_value": self.price_unit_value(),
            "is_futures": self.is_futures(),
        })
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Bar {
    pub datetime: DateTime<Utc>,
    pub open: f64,
    pub high: f64,
    pub low: f64,
    pub close: f64,
    pub volume: f64,
    #[serde(default)]
    pub index: i64,
    #[serde(default)]
    pub is_session_start: bool,
    #[serde(default)]
    pub is_session_end: bool,
    #[serde(default)]
    pub seconds_to_session_end: i64,
    #[serde(default)]
    pub trading_date: String,
    #[serde(default)]
    pub session_index: i32,
    #[serde(default)]
    pub is_window_end: bool,
    #[serde(default)]
    pub seconds_to_window_end: i64,
    #[serde(default = "default_true")]
    pub in_session: bool,
}

fn default_true() -> bool {
    true
}

impl Bar {
    pub fn new(
        datetime: DateTime<Utc>,
        open: f64,
        high: f64,
        low: f64,
        close: f64,
        volume: f64,
    ) -> Self {
        Self {
            datetime,
            open,
            high,
            low,
            close,
            volume,
            index: 0,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: String::new(),
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
        }
    }

    pub fn merge_ohlcv(&mut self, bar: &Bar) {
        self.high = self.high.max(bar.high);
        self.low = self.low.min(bar.low);
        self.close = bar.close;
        self.volume += bar.volume;
    }

    pub fn ts(&self) -> i64 {
        self.datetime.timestamp()
    }

    pub fn to_lua_json(&self) -> Value {
        serde_json::json!({
            "datetime": self.datetime.to_rfc3339_opts(chrono::SecondsFormat::Secs, true),
            "ts": self.ts(),
            "ts_epoch": self.ts(),
            "open": self.open,
            "high": self.high,
            "low": self.low,
            "close": self.close,
            "volume": self.volume,
            "index": self.index,
            "is_session_start": self.is_session_start,
            "is_session_end": self.is_session_end,
            "seconds_to_session_end": self.seconds_to_session_end,
            "trading_date": self.trading_date,
            "session_index": self.session_index,
            "is_window_end": self.is_window_end,
            "seconds_to_window_end": self.seconds_to_window_end,
            "in_session": self.in_session,
        })
    }
}

pub fn timeframe_step_secs(tf: &str) -> Result<i64, String> {
    match tf {
        "1min" | "1m" | "1M" | "M1" => Ok(60),
        "3min" | "3m" | "M3" => Ok(180),
        "5min" | "5m" | "M5" => Ok(300),
        "15min" | "15m" | "M15" => Ok(900),
        "30min" | "30m" | "M30" => Ok(1800),
        "1h" | "60min" | "H1" => Ok(3600),
        "2h" | "H2" => Ok(7200),
        "4h" | "H4" => Ok(14400),
        "1D" | "1d" | "D" | "D1" => Ok(86400),
        other => Err(format!("unknown timeframe {other}")),
    }
}

pub fn is_daily_timeframe(tf: &str) -> bool {
    matches!(tf, "1D" | "1d" | "D" | "D1")
}

pub fn bucket_ts(ts: i64, step: i64) -> i64 {
    ts - ts.rem_euclid(step)
}

pub fn aggregate_bars(bars: &[Bar], step_secs: i64) -> Vec<Bar> {
    if bars.is_empty() || step_secs <= 60 {
        return bars.to_vec();
    }
    let mut out: Vec<Bar> = Vec::new();
    for bar in bars {
        let bucket = bucket_ts(bar.ts(), step_secs);
        if let Some(last) = out.last_mut().filter(|b| b.ts() == bucket) {
            last.merge_ohlcv(bar);
        } else {
            let mut cloned = bar.clone();
            cloned.datetime = DateTime::<Utc>::from_timestamp(bucket, 0).unwrap_or(bar.datetime);
            out.push(cloned);
        }
    }
    out
}

fn group_htf_bars<K: PartialEq>(
    bars: &[Bar],
    mut key_fn: impl FnMut(&Bar) -> (K, DateTime<Utc>, i64, Option<String>),
) -> Vec<(Bar, i64)> {
    let mut out: Vec<(Bar, i64)> = Vec::new();
    let mut cur_key: Option<K> = None;
    for bar in bars {
        let (key, dt, close_ts, tdate) = key_fn(bar);
        if cur_key.as_ref() == Some(&key) {
            if let Some((last, last_close)) = out.last_mut() {
                last.merge_ohlcv(bar);
                *last_close = (*last_close).max(close_ts);
            }
        } else {
            let mut cloned = bar.clone();
            cloned.datetime = dt;
            if let Some(d) = tdate {
                cloned.trading_date = d;
            }
            cur_key = Some(key);
            out.push((cloned, close_ts));
        }
    }
    out
}

/// Aggregates base bars into `(htf_bar, close_ts)` pairs.
/// - Daily (`step_secs >= 86400`): grouped by real exchange `trading_date`, closing at `end_utc`.
/// - Scheduled intraday (`60 < step < 86400`): grouped by `ExchangeCalendar::intraday_bucket`.
/// - 24/7 or unscheduled intraday: UTC epoch grid.
pub fn aggregate_bars_with_calendar(
    bars: &[Bar],
    step_secs: i64,
    calendar: Option<&ExchangeCalendar>,
) -> Vec<(Bar, i64)> {
    if bars.is_empty() {
        return Vec::new();
    }
    if step_secs <= 60 {
        return bars.iter().map(|b| (b.clone(), b.ts() + 60)).collect();
    }
    if step_secs >= 86_400 {
        let mut out = group_htf_bars(bars, |bar| {
            let (tdate, close_ts) = daily_key_and_close(bar, calendar);
            let dt = NaiveDate::parse_from_str(&tdate, "%Y-%m-%d")
                .ok()
                .and_then(|d| d.and_hms_opt(0, 0, 0))
                .map(|ndt| Utc.from_utc_datetime(&ndt))
                .unwrap_or(bar.datetime);
            (tdate.clone(), dt, close_ts, Some(tdate))
        });
        for (idx, (b, _)) in out.iter_mut().enumerate() {
            b.index = idx as i64;
            b.is_session_start = true;
            b.is_session_end = true;
            b.is_window_end = true;
            b.seconds_to_session_end = 0;
            b.seconds_to_window_end = 0;
        }
        return out;
    }

    if let Some(cal) = calendar.filter(|c| c.has_schedule()) {
        let grouped = group_htf_bars(bars, |bar| {
            let (b_start, b_close, tdate, win_idx) = cal.intraday_bucket(bar.datetime, step_secs);
            let dt = DateTime::<Utc>::from_timestamp(b_start, 0).unwrap_or(bar.datetime);
            ((tdate, win_idx, b_start), dt, b_close, None)
        });
        let (mut plain, closes): (Vec<Bar>, Vec<i64>) = grouped.into_iter().unzip();
        cal.annotate_bars(&mut plain, step_secs, false);
        return plain.into_iter().zip(closes).collect();
    }

    let mut aggregated = aggregate_bars(bars, step_secs);
    if let Some(cal) = calendar {
        cal.annotate_bars(&mut aggregated, step_secs, false);
    } else {
        annotate_bars(&mut aggregated, step_secs);
    }
    aggregated
        .into_iter()
        .map(|b| {
            let close_ts = b.ts() + step_secs;
            (b, close_ts)
        })
        .collect()
}

fn daily_key_and_close(bar: &Bar, calendar: Option<&ExchangeCalendar>) -> (String, i64) {
    let utc_next_midnight = |d: NaiveDate| {
        Utc.from_utc_datetime(&d.succ_opt().unwrap_or(d).and_hms_opt(0, 0, 0).unwrap())
            .timestamp()
    };
    if let Some(cal) = calendar {
        if let Some((d, bounds)) = cal.session_for_bar(bar.datetime) {
            return (d.to_string(), bounds.end_utc.timestamp());
        }
        let d = cal.local_date(bar.datetime);
        return (d.to_string(), utc_next_midnight(d));
    }
    if !bar.trading_date.is_empty() {
        let d = NaiveDate::parse_from_str(&bar.trading_date, "%Y-%m-%d")
            .unwrap_or_else(|_| bar.datetime.date_naive());
        return (bar.trading_date.clone(), utc_next_midnight(d));
    }
    let b = bucket_ts(bar.ts(), 86_400);
    (bar.datetime.date_naive().to_string(), b + 86_400)
}

pub fn annotate_bars(bars: &mut [Bar], base_step_secs: i64) {
    // trading_date of every bar must be filled before session flags are read
    // from neighbours: a single pass reads the next bar's date, and leaving it
    // empty would mark every bar as a session end.
    for (idx, bar) in bars.iter_mut().enumerate() {
        let dt = bar.datetime;
        bar.index = idx as i64;
        bar.trading_date = format!("{:04}-{:02}-{:02}", dt.year(), dt.month(), dt.day());
        bar.session_index = 0;
        bar.in_session = true;
    }
    for idx in 0..bars.len() {
        bars[idx].is_session_start =
            idx == 0 || bars[idx].trading_date != bars[idx - 1].trading_date;
    }
    // Backward pass computes the real seconds remaining until the last bar of
    // each contiguous trading_date session (not just the next bar).
    let mut session_end_ts: i64 = 0;
    for idx in (0..bars.len()).rev() {
        let next_same_day = bars
            .get(idx + 1)
            .map(|next| next.trading_date == bars[idx].trading_date)
            .unwrap_or(false);
        bars[idx].is_session_end = !next_same_day;
        bars[idx].is_window_end = !next_same_day;
        if !next_same_day {
            session_end_ts = bars[idx].ts();
            bars[idx].seconds_to_session_end = 0;
            bars[idx].seconds_to_window_end = 0;
        } else {
            let rem = (session_end_ts - bars[idx].ts()).max(0);
            bars[idx].seconds_to_session_end = rem;
            bars[idx].seconds_to_window_end = rem;
        }
    }
    let _ = base_step_secs;
}

/// Adjusts the trailing in-progress session in live replay so the latest closed
/// live bar is not falsely marked `is_session_end = true` / `seconds_to_session_end = 0`
/// in the middle of the trading day.
pub fn annotate_live_tail(bars: &mut [Bar], base_step_secs: i64) {
    let Some(last) = bars.last() else {
        return;
    };
    if base_step_secs >= 86400 {
        return;
    }
    let current_date = last.trading_date.clone();
    // Estimate the normal session end time-of-day (seconds since UTC midnight)
    // from the most recent completed previous trading day in the buffer.
    let completed_end_tod = bars
        .iter()
        .rev()
        .find(|b| b.trading_date != current_date && b.is_session_end)
        .map(|b| b.ts().rem_euclid(86400));
    let fallback_tod = (86400 - base_step_secs.clamp(60, 86400)).max(0);
    let session_end_tod = completed_end_tod.unwrap_or(fallback_tod);

    let last_day_start = bucket_ts(last.ts(), 86400);
    let est_session_end = last_day_start + session_end_tod;

    for bar in bars.iter_mut().rev() {
        if bar.trading_date != current_date {
            break;
        }
        let remaining = (est_session_end - bar.ts()).max(0);
        bar.seconds_to_session_end = remaining;
        bar.is_session_end = remaining == 0;
    }
}
