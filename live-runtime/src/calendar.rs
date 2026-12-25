use std::collections::{HashMap, HashSet};

use chrono::{
    DateTime, Datelike, Duration, LocalResult, NaiveDate, NaiveDateTime, NaiveTime, TimeZone, Utc,
};
use chrono_tz::Tz;

#[derive(Clone, Debug)]
pub struct Bar {
    pub ts_ms: i64,
    pub open: f64,
    pub high: f64,
    pub low: f64,
    pub close: f64,
    pub volume: f64,
    pub trading_date: String,
    pub is_session_start: bool,
    pub is_session_end: bool,
    pub seconds_to_session_end: i64,
    pub in_session: bool,
}

impl Bar {
    pub fn new(ts_ms: i64, open: f64, high: f64, low: f64, close: f64, volume: f64) -> Self {
        Self {
            ts_ms,
            open,
            high,
            low,
            close,
            volume,
            trading_date: String::new(),
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            in_session: true,
        }
    }

    pub fn datetime(&self) -> DateTime<Utc> {
        DateTime::from_timestamp_millis(self.ts_ms).unwrap_or(DateTime::UNIX_EPOCH)
    }
}

pub fn normalize_timeframe(raw: &str) -> Option<&'static str> {
    match raw.trim().to_ascii_lowercase().as_str() {
        "1m" | "1min" | "m1" => Some("1min"),
        "5m" | "5min" | "m5" => Some("5min"),
        "15m" | "15min" | "m15" => Some("15min"),
        "30m" | "30min" | "m30" => Some("30min"),
        "1h" | "60m" | "60min" | "h1" => Some("1h"),
        "4h" | "240m" | "240min" | "h4" => Some("4h"),
        "1d" | "d1" | "day" | "daily" => Some("1D"),
        _ => None,
    }
}

pub fn timeframe_secs(tf: &str) -> Option<i64> {
    match normalize_timeframe(tf)? {
        "1min" => Some(60),
        "5min" => Some(300),
        "15min" => Some(900),
        "30min" => Some(1_800),
        "1h" => Some(3_600),
        "4h" => Some(14_400),
        "1D" => Some(86_400),
        _ => None,
    }
}

#[derive(Clone, Debug)]
pub struct SpecialSession {
    pub start: Option<NaiveTime>,
    pub end: Option<NaiveTime>,
    pub is_closed: bool,
}

#[derive(Clone, Debug)]
pub struct ExchangeCalendar {
    pub timezone: Tz,
    pub is_24_7: bool,
    weekly: HashMap<u32, Vec<(NaiveTime, NaiveTime)>>,
    special: HashMap<NaiveDate, SpecialSession>,
    holidays: HashSet<NaiveDate>,
}

impl Default for ExchangeCalendar {
    fn default() -> Self {
        Self {
            timezone: chrono_tz::UTC,
            is_24_7: true,
            weekly: HashMap::new(),
            special: HashMap::new(),
            holidays: HashSet::new(),
        }
    }
}

impl ExchangeCalendar {
    pub fn new(
        tz_name: &str,
        is_24_7: bool,
        weekly: HashMap<u32, Vec<(NaiveTime, NaiveTime)>>,
        special: HashMap<NaiveDate, SpecialSession>,
        holidays: HashSet<NaiveDate>,
    ) -> Self {
        let timezone = tz_name.parse::<Tz>().unwrap_or(chrono_tz::UTC);
        Self {
            timezone,
            is_24_7,
            weekly,
            special,
            holidays,
        }
    }

    pub fn warmup_lookback(&self, warmup_bars: usize, step_secs: i64) -> Duration {
        let bars = warmup_bars.max(1) as i64;
        let secs = if self.is_24_7 {
            bars * step_secs + 3_600
        } else if step_secs >= 86_400 {
            (bars * 2 + 14) * 86_400
        } else {
            let trading_secs_per_day = 23_400i64;
            let days = (bars * step_secs) / trading_secs_per_day + 1;
            (days * 2 + 10) * 86_400
        };
        Duration::seconds(secs.max(86_400))
    }

    fn local_to_utc(&self, dt: NaiveDateTime) -> DateTime<Utc> {
        match self.timezone.from_local_datetime(&dt) {
            LocalResult::Single(t) => t.with_timezone(&Utc),
            LocalResult::Ambiguous(t, _) => t.with_timezone(&Utc),
            LocalResult::None => self
                .timezone
                .from_local_datetime(&(dt + Duration::hours(1)))
                .earliest()
                .map(|t| t.with_timezone(&Utc))
                .unwrap_or_else(|| DateTime::from_naive_utc_and_offset(dt, Utc)),
        }
    }

    pub fn windows_for_date(&self, date: NaiveDate) -> Vec<(DateTime<Utc>, DateTime<Utc>)> {
        if self.is_24_7 {
            let s = self.local_to_utc(date.and_hms_opt(0, 0, 0).unwrap());
            let e = self.local_to_utc((date + Duration::days(1)).and_hms_opt(0, 0, 0).unwrap());
            return vec![(s, e)];
        }
        if let Some(sp) = self.special.get(&date) {
            if sp.is_closed {
                return Vec::new();
            }
            if let (Some(st), Some(en)) = (sp.start, sp.end) {
                let end_date = if en <= st {
                    date + Duration::days(1)
                } else {
                    date
                };
                return vec![(
                    self.local_to_utc(date.and_time(st)),
                    self.local_to_utc(end_date.and_time(en)),
                )];
            }
        }
        if self.holidays.contains(&date) {
            return Vec::new();
        }
        let wd = date.weekday().number_from_monday();
        let Some(sessions) = self.weekly.get(&wd) else {
            return Vec::new();
        };
        sessions
            .iter()
            .map(|&(st, en)| {
                let end_date = if en <= st {
                    date + Duration::days(1)
                } else {
                    date
                };
                (
                    self.local_to_utc(date.and_time(st)),
                    self.local_to_utc(end_date.and_time(en)),
                )
            })
            .collect()
    }

    pub fn annotate_one(&self, bar: &mut Bar, prev_trading_date: Option<&str>) {
        let local = bar.datetime().with_timezone(&self.timezone);
        let date = local.date_naive();
        bar.trading_date = date.format("%Y-%m-%d").to_string();
        bar.is_session_start = match prev_trading_date {
            Some(prev) => prev != bar.trading_date,
            None => true,
        };
        bar.is_session_end = false;

        if self.is_24_7 || self.weekly.is_empty() {
            let day_end = self
                .local_to_utc((date + Duration::days(1)).and_hms_opt(0, 0, 0).unwrap())
                .timestamp_millis();
            bar.in_session = true;
            bar.seconds_to_session_end = ((day_end - bar.ts_ms) / 1000).max(0);
            return;
        }

        let wins: Vec<(i64, i64)> = self
            .windows_for_date(date)
            .into_iter()
            .map(|(s, e)| (s.timestamp_millis(), e.timestamp_millis()))
            .collect();
        let matched = wins.iter().any(|&(s, e)| bar.ts_ms >= s && bar.ts_ms < e);
        if let Some((_, day_last_end)) = wins.last().copied() {
            bar.in_session = matched;
            bar.seconds_to_session_end = ((day_last_end - bar.ts_ms) / 1000).max(0);
        } else {
            bar.in_session = false;
            bar.seconds_to_session_end = 0;
        }
    }

    pub fn annotate_bars(&self, bars: &mut [Bar]) {
        if bars.is_empty() {
            return;
        }
        let mut cache: HashMap<NaiveDate, Vec<(i64, i64)>> = HashMap::new();
        for bar in bars.iter_mut() {
            let local = bar.datetime().with_timezone(&self.timezone);
            let date = local.date_naive();
            bar.trading_date = date.format("%Y-%m-%d").to_string();

            if self.is_24_7 || self.weekly.is_empty() {
                let day_end = self
                    .local_to_utc((date + Duration::days(1)).and_hms_opt(0, 0, 0).unwrap())
                    .timestamp_millis();
                bar.in_session = true;
                bar.seconds_to_session_end = ((day_end - bar.ts_ms) / 1000).max(0);
                continue;
            }

            let wins = cache.entry(date).or_insert_with(|| {
                self.windows_for_date(date)
                    .into_iter()
                    .map(|(s, e)| (s.timestamp_millis(), e.timestamp_millis()))
                    .collect()
            });
            let matched = wins.iter().any(|&(s, e)| bar.ts_ms >= s && bar.ts_ms < e);
            if let Some((_, day_last_end)) = wins.last().copied() {
                bar.in_session = matched;
                bar.seconds_to_session_end = ((day_last_end - bar.ts_ms) / 1000).max(0);
            } else {
                bar.in_session = false;
                bar.seconds_to_session_end = 0;
            }
        }
        let n = bars.len();
        for i in 0..n {
            bars[i].is_session_start = i == 0 || bars[i].trading_date != bars[i - 1].trading_date;
            bars[i].is_session_end = i + 1 == n || bars[i].trading_date != bars[i + 1].trading_date;
        }
    }

    /// Returns `(bucket_start_ms, bucket_end_ms)` for a bar timestamp on `step_secs`,
    /// aligned to exchange session windows.
    pub fn bucket_bounds_ms(&self, bar_ts_ms: i64, step_secs: i64) -> (i64, i64) {
        let step_ms = step_secs * 1000;
        if step_secs <= 60 {
            let start = bar_ts_ms - bar_ts_ms.rem_euclid(60_000);
            return (start, start + 60_000);
        }
        let dt = DateTime::from_timestamp_millis(bar_ts_ms).unwrap_or(DateTime::UNIX_EPOCH);
        let date = dt.with_timezone(&self.timezone).date_naive();
        if step_secs >= 86_400 {
            let wins = self.windows_for_date(date);
            if let (Some((first_s, _)), Some((_, last_e))) = (wins.first(), wins.last()) {
                return (first_s.timestamp_millis(), last_e.timestamp_millis());
            }
            let s = self
                .local_to_utc(date.and_hms_opt(0, 0, 0).unwrap())
                .timestamp_millis();
            let e = self
                .local_to_utc((date + Duration::days(1)).and_hms_opt(0, 0, 0).unwrap())
                .timestamp_millis();
            return (s, e);
        }
        if self.is_24_7 || self.weekly.is_empty() {
            let start = bar_ts_ms - bar_ts_ms.rem_euclid(step_ms);
            return (start, start + step_ms);
        }
        let wins = self.windows_for_date(date);
        for (ws, we) in wins {
            let s_ms = ws.timestamp_millis();
            let e_ms = we.timestamp_millis();
            if bar_ts_ms >= s_ms && bar_ts_ms < e_ms {
                let offset = (bar_ts_ms - s_ms) / step_ms;
                let b_start = s_ms + offset * step_ms;
                let b_end = (b_start + step_ms).min(e_ms);
                return (b_start, b_end);
            }
        }
        let start = bar_ts_ms - bar_ts_ms.rem_euclid(step_ms);
        (start, start + step_ms)
    }

    pub fn aggregate_bars(&self, bars: &[Bar], step_secs: i64) -> Vec<Bar> {
        if bars.is_empty() || step_secs <= 60 {
            return bars.to_vec();
        }
        let mut out: Vec<Bar> = Vec::new();
        let mut current_start: Option<i64> = None;

        for bar in bars {
            let (b_start, _) = self.bucket_bounds_ms(bar.ts_ms, step_secs);
            if current_start == Some(b_start) {
                if let Some(last) = out.last_mut() {
                    if bar.high > last.high {
                        last.high = bar.high;
                    }
                    if bar.low < last.low {
                        last.low = bar.low;
                    }
                    last.close = bar.close;
                    last.volume += bar.volume;
                }
            } else {
                current_start = Some(b_start);
                out.push(Bar::new(
                    b_start, bar.open, bar.high, bar.low, bar.close, bar.volume,
                ));
            }
        }

        self.annotate_bars(&mut out);
        out
    }
}

pub fn session_start_indices(bars: &[Bar]) -> Vec<u32> {
    bars.iter()
        .enumerate()
        .filter_map(|(i, b)| b.is_session_start.then_some(i as u32))
        .collect()
}
