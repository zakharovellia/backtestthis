use crate::model::{annotate_bars as annotate_bars_utc, annotate_live_tail, bucket_ts, Bar};
use chrono::{
    DateTime, Datelike, Duration, NaiveDate, NaiveDateTime, NaiveTime, TimeZone, Timelike, Utc,
};
use chrono_tz::Tz;
use std::collections::{HashMap, HashSet};

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SessionWindow {
    pub start: NaiveTime,
    pub end: NaiveTime,
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct SpecialDay {
    pub is_closed: bool,
    pub windows: Vec<SessionWindow>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SessionBounds {
    pub start_utc: DateTime<Utc>,
    pub end_utc: DateTime<Utc>,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct BarSessionInfo {
    pub trading_date: NaiveDate,
    pub outer: SessionBounds,
    pub window: Option<SessionBounds>,
    pub window_index: i32,
    pub in_session: bool,
}

/// Exchange trading calendar backed by `exchanges`, `trading_sessions`,
/// `special_sessions`, and `market_holidays`.
///
/// Mirrors `backend/internal/backend/market/calendar.go`:
/// - `is_24_7` exchanges trade `[00:00Z, 24:00Z)` every UTC day;
/// - otherwise a holiday beats a special day, a special day beats the weekly
///   ISO-weekday grid (1 = Mon .. 7 = Sun), and overnight windows (`end <= start`)
///   from the previous local date belong to the date on which they end.
#[derive(Clone, Debug)]
pub struct ExchangeCalendar {
    pub code: String,
    pub tz: Tz,
    pub is_24_7: bool,
    pub grid: HashMap<u32, Vec<SessionWindow>>,
    pub specials: HashMap<NaiveDate, SpecialDay>,
    pub holidays: HashSet<NaiveDate>,
}

impl ExchangeCalendar {
    pub fn new(code: impl Into<String>, tz: Tz, is_24_7: bool) -> Self {
        Self {
            code: code.into(),
            tz,
            is_24_7,
            grid: HashMap::new(),
            specials: HashMap::new(),
            holidays: HashSet::new(),
        }
    }

    pub fn add_session(&mut self, weekday: u32, start: NaiveTime, end: NaiveTime) {
        self.grid
            .entry(weekday)
            .or_default()
            .push(SessionWindow { start, end });
    }

    pub fn add_special(
        &mut self,
        date: NaiveDate,
        is_closed: bool,
        start: Option<NaiveTime>,
        end: Option<NaiveTime>,
    ) {
        let entry = self.specials.entry(date).or_default();
        entry.is_closed = entry.is_closed || is_closed;
        if let (Some(s), Some(e)) = (start, end) {
            entry.windows.push(SessionWindow { start: s, end: e });
        }
    }

    pub fn add_holiday(&mut self, date: NaiveDate) {
        self.holidays.insert(date);
    }

    pub fn has_schedule(&self) -> bool {
        !self.is_24_7 && (!self.grid.is_empty() || !self.specials.is_empty())
    }

    pub fn local_date(&self, dt: DateTime<Utc>) -> NaiveDate {
        if self.is_24_7 {
            dt.date_naive()
        } else {
            dt.with_timezone(&self.tz).date_naive()
        }
    }

    fn day_windows(&self, date: NaiveDate) -> (&[SessionWindow], bool) {
        if self.holidays.contains(&date) {
            return (&[], true);
        }
        if let Some(special) = self.specials.get(&date) {
            return (&special.windows, special.is_closed);
        }
        match self.grid.get(&date.weekday().number_from_monday()) {
            Some(list) => (list.as_slice(), false),
            None => (&[], false),
        }
    }

    fn local_to_utc(&self, date: NaiveDate, time: NaiveTime) -> Option<DateTime<Utc>> {
        let naive = NaiveDateTime::new(date, time);
        match self.tz.from_local_datetime(&naive) {
            chrono::LocalResult::Single(dt) => Some(dt.with_timezone(&Utc)),
            chrono::LocalResult::Ambiguous(early, _) => Some(early.with_timezone(&Utc)),
            chrono::LocalResult::None => {
                // Spring-forward DST gap: shift forward by 1 hour to the first valid local instant.
                let shifted = naive + Duration::hours(1);
                self.tz
                    .from_local_datetime(&shifted)
                    .earliest()
                    .map(|dt| dt.with_timezone(&Utc))
            }
        }
    }

    /// Returns all active session windows attributed to `local_date`, sorted by start time.
    /// For example, MOEX returns two windows (main 09:50–18:40 and evening 19:00–23:50 MSK),
    /// separated by the evening clearing break.
    pub fn session_windows(&self, local_date: NaiveDate) -> Vec<SessionBounds> {
        if self.is_24_7 {
            let Some(start_ndt) = local_date.and_hms_opt(0, 0, 0) else {
                return Vec::new();
            };
            let Some(next) = local_date.succ_opt() else {
                return Vec::new();
            };
            let Some(end_ndt) = next.and_hms_opt(0, 0, 0) else {
                return Vec::new();
            };
            return vec![SessionBounds {
                start_utc: Utc.from_utc_datetime(&start_ndt),
                end_utc: Utc.from_utc_datetime(&end_ndt),
            }];
        }

        let mut spans: Vec<SessionBounds> = Vec::new();
        let (windows, closed) = self.day_windows(local_date);
        if !closed {
            for w in windows {
                if w.end > w.start {
                    if let (Some(s), Some(e)) = (
                        self.local_to_utc(local_date, w.start),
                        self.local_to_utc(local_date, w.end),
                    ) {
                        spans.push(SessionBounds {
                            start_utc: s,
                            end_utc: e,
                        });
                    }
                }
            }
        }
        if let Some(prev) = local_date.pred_opt() {
            let (prev_windows, prev_closed) = self.day_windows(prev);
            if !prev_closed {
                for w in prev_windows {
                    if w.end <= w.start {
                        if let (Some(s), Some(e)) = (
                            self.local_to_utc(prev, w.start),
                            self.local_to_utc(local_date, w.end),
                        ) {
                            spans.push(SessionBounds {
                                start_utc: s,
                                end_utc: e,
                            });
                        }
                    }
                }
            }
        }
        spans.sort_by_key(|s| (s.start_utc, s.end_utc));
        spans
    }

    /// Returns the outer `[start_utc, end_utc)` bounds of all session windows
    /// attributed to `local_date`.
    pub fn session_bounds(&self, local_date: NaiveDate) -> Option<SessionBounds> {
        let spans = self.session_windows(local_date);
        if spans.is_empty() {
            return None;
        }
        let start_utc = spans.iter().map(|s| s.start_utc).min()?;
        let end_utc = spans.iter().map(|s| s.end_utc).max()?;
        Some(SessionBounds { start_utc, end_utc })
    }

    fn local_midnight_ts(&self, date: NaiveDate) -> i64 {
        self.local_to_utc(date, NaiveTime::MIN)
            .map(|m| m.timestamp())
            .unwrap_or(0)
    }

    fn match_session_day(&self, date: NaiveDate, dt: DateTime<Utc>) -> Option<BarSessionInfo> {
        let wins = self.session_windows(date);
        let outer = SessionBounds {
            start_utc: wins.iter().map(|w| w.start_utc).min()?,
            end_utc: wins.iter().map(|w| w.end_utc).max()?,
        };
        let matched = wins
            .iter()
            .enumerate()
            .find(|(_, w)| dt >= w.start_utc && dt < w.end_utc);
        Some(BarSessionInfo {
            trading_date: date,
            outer,
            window: matched.map(|(_, w)| w.clone()),
            window_index: matched.map(|(i, _)| i as i32).unwrap_or(-1),
            in_session: matched.is_some(),
        })
    }

    /// Resolves the full session + sub-session window context for `dt`, including
    /// clearing breaks (where `in_session == false`, `window == None`, `window_index == -1`).
    pub fn bar_session_info(&self, dt: DateTime<Utc>) -> Option<BarSessionInfo> {
        let local = self.local_date(dt);
        if let Some(next_info) = local
            .succ_opt()
            .and_then(|next| self.match_session_day(next, dt))
            .filter(|info| dt >= info.outer.start_utc && dt < info.outer.end_utc)
        {
            return Some(next_info);
        }
        self.match_session_day(local, dt)
    }

    /// Resolves which trading session (and its local `trading_date`) a bar belongs to.
    pub fn session_for_bar(&self, dt: DateTime<Utc>) -> Option<(NaiveDate, SessionBounds)> {
        self.bar_session_info(dt)
            .map(|info| (info.trading_date, info.outer))
    }

    /// Computes an exchange-calendar-anchored intraday bucket `(bucket_start_ts,
    /// bucket_close_ts, trading_date, window_index)` for `step_secs < 86400`.
    pub fn intraday_bucket(&self, dt: DateTime<Utc>, step_secs: i64) -> (i64, i64, String, i32) {
        let step = step_secs.max(60);
        let ts = dt.timestamp();
        if !self.has_schedule() {
            let b = bucket_ts(ts, step);
            return (b, b + step, dt.date_naive().to_string(), 0);
        }
        let info = self.bar_session_info(dt);
        let tdate = info
            .as_ref()
            .map(|i| i.trading_date)
            .unwrap_or_else(|| self.local_date(dt));
        if let Some(info) = info {
            if let Some(win) = info.window {
                let win_start = win.start_utc.timestamp();
                let win_end = win.end_utc.timestamp();
                let anchor = if win.start_utc.with_timezone(&self.tz).minute() == 30 && step >= 3600
                {
                    win_start
                } else {
                    self.local_midnight_ts(tdate)
                };
                let raw = anchor + (ts - anchor).div_euclid(step) * step;
                let bucket_start = raw.max(win_start);
                let bucket_close = (raw + step).min(win_end).max(bucket_start + 60);
                return (
                    bucket_start,
                    bucket_close,
                    tdate.to_string(),
                    info.window_index,
                );
            }
        }
        let anchor = self.local_midnight_ts(tdate);
        let raw = anchor + (ts - anchor).div_euclid(step) * step;
        (raw, raw + step, tdate.to_string(), -1)
    }

    /// Computes the calendar lookback duration needed to cover `bars_needed`
    /// trading bars ending before `until`, skipping weekends and holidays.
    pub fn warmup_lookback(
        &self,
        until: DateTime<Utc>,
        bars_needed: usize,
        step_secs: i64,
    ) -> Duration {
        let step = step_secs.max(60);
        let target_bars = (bars_needed as i64).max(1) + 2;
        if self.is_24_7 {
            return Duration::seconds(target_bars.saturating_mul(step));
        }
        if !self.is_24_7 && !self.has_schedule() {
            return crate::db::warmup_calendar_lookback(bars_needed, step);
        }

        let until_ts = until.timestamp();
        let mut collected_bars: i64 = 0;
        let mut cursor = self.local_date(until);
        let mut oldest_ts = until_ts;

        // Scan at most 4000 calendar days (~11 years) to bound the loop.
        for _ in 0..4000 {
            if let Some(bounds) = self.session_bounds(cursor) {
                let start_ts = bounds.start_utc.timestamp();
                let end_ts = bounds.end_utc.timestamp().min(until_ts);
                if end_ts > start_ts {
                    let day_bars = if step >= 86_400 {
                        1
                    } else {
                        ((end_ts - start_ts) / step).max(1)
                    };
                    collected_bars += day_bars;
                    oldest_ts = start_ts;
                    if collected_bars >= target_bars {
                        break;
                    }
                }
            }
            let Some(prev) = cursor.pred_opt() else {
                break;
            };
            cursor = prev;
        }

        // Add one extra day margin to ensure boundary inclusivity.
        Duration::seconds((until_ts - oldest_ts).max(step)) + Duration::days(1)
    }

    /// Annotates `bars` with real exchange `trading_date`, `is_session_start`,
    /// `is_session_end`, and `seconds_to_session_end`.
    ///
    /// When `is_live_tail` is `false` (historical backtest / chart), the last bar
    /// of a session whose next bar is on a different trading date is also marked
    /// `is_session_end = true` so early halts never carry intraday positions overnight.
    /// When `is_live_tail` is `true`, the trailing in-progress session relies solely
    /// on the calendar's real closing time (`end_utc`).
    pub fn annotate_bars(&self, bars: &mut [Bar], step_secs: i64, is_live_tail: bool) {
        if bars.is_empty() {
            return;
        }
        if !self.is_24_7 && !self.has_schedule() {
            annotate_bars_utc(bars, step_secs);
            if is_live_tail {
                annotate_live_tail(bars, step_secs);
            }
            return;
        }

        let step = step_secs.max(60);
        if step >= 86_400 {
            for (idx, bar) in bars.iter_mut().enumerate() {
                bar.index = idx as i64;
                bar.trading_date = bar.datetime.date_naive().to_string();
                bar.is_session_start = true;
                bar.is_session_end = true;
                bar.seconds_to_session_end = 0;
                bar.session_index = 0;
                bar.is_window_end = true;
                bar.seconds_to_window_end = 0;
                bar.in_session = true;
            }
            return;
        }

        let mut resolved: Vec<Option<BarSessionInfo>> = Vec::with_capacity(bars.len());
        for (idx, bar) in bars.iter_mut().enumerate() {
            bar.index = idx as i64;
            if let Some(info) = self.bar_session_info(bar.datetime) {
                bar.trading_date = info.trading_date.to_string();
                bar.session_index = info.window_index;
                bar.in_session = info.in_session;
                resolved.push(Some(info));
            } else {
                bar.trading_date = self.local_date(bar.datetime).to_string();
                bar.session_index = -1;
                bar.in_session = false;
                resolved.push(None);
            }
        }

        let len = bars.len();
        for idx in 0..len {
            let bar_ts = bars[idx].ts();
            let bar_end = bar_ts + step;
            let first_of_date = idx == 0 || bars[idx].trading_date != bars[idx - 1].trading_date;
            let next_diff_date =
                idx + 1 < len && bars[idx + 1].trading_date != bars[idx].trading_date;

            if let Some(info) = &resolved[idx] {
                let start_ts = info.outer.start_utc.timestamp();
                let end_ts = info.outer.end_utc.timestamp();
                bars[idx].is_session_start =
                    first_of_date || (bar_ts <= start_ts && start_ts < bar_end);
                let calendar_end = bar_ts < end_ts && end_ts <= bar_end;
                let past_end = bar_ts >= end_ts;
                let last_historical_bar = !is_live_tail && idx + 1 == len && calendar_end;
                let ended = calendar_end || past_end || next_diff_date || last_historical_bar;
                bars[idx].is_session_end = ended;
                bars[idx].seconds_to_session_end =
                    if ended { 0 } else { (end_ts - bar_end).max(0) };

                if let Some(win) = &info.window {
                    let win_end = win.end_utc.timestamp();
                    let next_diff_window = idx + 1 < len
                        && (bars[idx + 1].trading_date != bars[idx].trading_date
                            || bars[idx + 1].session_index != bars[idx].session_index);
                    let win_cal_end = bar_ts < win_end && win_end <= bar_end;
                    let win_ended = win_cal_end || bar_ts >= win_end || next_diff_window;
                    bars[idx].is_window_end = win_ended;
                    bars[idx].seconds_to_window_end = if win_ended {
                        0
                    } else {
                        (win_end - bar_end).max(0)
                    };
                } else {
                    bars[idx].is_window_end = false;
                    bars[idx].seconds_to_window_end = 0;
                }
            } else {
                // Fallback for bars on days absent from schedule (e.g. unexpected holiday data).
                bars[idx].is_session_start = first_of_date;
                let ended = next_diff_date || (!is_live_tail && idx + 1 == len);
                bars[idx].is_session_end = ended;
                bars[idx].seconds_to_session_end = 0;
                bars[idx].is_window_end = ended;
                bars[idx].seconds_to_window_end = 0;
            }
        }
    }
}

pub fn parse_timezone(name: &str) -> Result<Tz, String> {
    name.trim()
        .parse::<Tz>()
        .map_err(|_| format!("неизвестная таймзона биржи: {name}"))
}
