use chrono::{DateTime, Datelike, Utc};
use serde::{Deserialize, Serialize};
use serde_json::Value;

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
}

impl Bar {
    pub fn ts(&self) -> i64 {
        self.datetime.timestamp()
    }

    pub fn to_lua_json(&self) -> Value {
        serde_json::json!({
            "datetime": self.datetime.to_rfc3339_opts(chrono::SecondsFormat::Secs, true),
            "ts": self.ts(),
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
        let Some(last) = out.last_mut() else {
            let mut cloned = bar.clone();
            cloned.datetime = DateTime::<Utc>::from_timestamp(bucket, 0).unwrap_or(bar.datetime);
            out.push(cloned);
            continue;
        };
        if last.ts() == bucket {
            if bar.high > last.high {
                last.high = bar.high;
            }
            if bar.low < last.low {
                last.low = bar.low;
            }
            last.close = bar.close;
            last.volume += bar.volume;
        } else {
            let mut cloned = bar.clone();
            cloned.datetime = DateTime::<Utc>::from_timestamp(bucket, 0).unwrap_or(bar.datetime);
            out.push(cloned);
        }
    }
    out
}

pub fn annotate_bars(bars: &mut [Bar], base_step_secs: i64) {
    // trading_date of every bar must be filled before session flags are read
    // from neighbours: a single pass reads the next bar's date, and leaving it
    // empty would mark every bar as a session end.
    for (idx, bar) in bars.iter_mut().enumerate() {
        let dt = bar.datetime;
        bar.index = idx as i64;
        bar.trading_date = format!("{:04}-{:02}-{:02}", dt.year(), dt.month(), dt.day());
    }
    for idx in 0..bars.len() {
        bars[idx].is_session_start =
            idx == 0 || bars[idx].trading_date != bars[idx - 1].trading_date;
        let next_same_day = bars
            .get(idx + 1)
            .map(|next| next.trading_date == bars[idx].trading_date)
            .unwrap_or(false);
        bars[idx].is_session_end = !next_same_day;
        bars[idx].seconds_to_session_end = if next_same_day {
            let next_ts = bars[idx + 1].ts();
            (next_ts - bars[idx].ts()).max(0)
        } else {
            0
        };
    }
    let _ = base_step_secs;
}

pub fn json_f64(v: &Value) -> Option<f64> {
    v.as_f64().or_else(|| v.as_i64().map(|x| x as f64))
}
