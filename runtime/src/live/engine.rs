use std::collections::HashMap;
use std::time::Duration;

use serde_json::Value;
use uuid::Uuid;

use crate::calendar::{timeframe_secs, Bar, ExchangeCalendar};
use crate::db::InstrumentSpec;
use crate::indicator::{IndValue, IndicatorEngine, IndicatorSpec};
use crate::strategy::{LiveAction, PositionView, StrategyError, StrategyMeta, StrategyVm};

const MAX_WINDOW_BARS: usize = 2_000;

#[derive(Clone, Debug, PartialEq, Eq, Hash)]
pub struct ActorKey {
    pub runtime_id: Uuid,
    pub symbol: String,
}

#[derive(Clone, Debug)]
pub struct TickBar {
    pub ts_ms: i64,
    pub open: f64,
    pub high: f64,
    pub low: f64,
    pub close: f64,
    pub volume: f64,
    pub closed: bool,
}

#[derive(Clone, Debug)]
pub struct TickOutcome {
    pub bar_ts_ms: i64,
    pub bar_close: f64,
    pub is_closed: bool,
    pub actions: Vec<LiveAction>,
    pub state_snapshot: Option<Value>,
}

/// Aggregates incoming 1-minute ticks into a higher (or 1min) timeframe candle
/// without double-counting volume on intra-minute updates.
#[derive(Clone, Debug)]
struct FormingBucket {
    start_ms: i64,
    end_ms: i64,
    bar: Bar,
    committed_volume: f64,
    last_min_ts_ms: i64,
    last_min_volume: f64,
}

impl FormingBucket {
    fn new(start_ms: i64, end_ms: i64, tick: &TickBar) -> Self {
        let committed_volume = if tick.closed { tick.volume } else { 0.0 };
        let last_min_volume = if tick.closed { 0.0 } else { tick.volume };
        Self {
            start_ms,
            end_ms,
            bar: Bar::new(
                start_ms,
                tick.open,
                tick.high,
                tick.low,
                tick.close,
                tick.volume,
            ),
            committed_volume,
            last_min_ts_ms: tick.ts_ms,
            last_min_volume,
        }
    }

    fn update(&mut self, tick: &TickBar) {
        if tick.high > self.bar.high {
            self.bar.high = tick.high;
        }
        if tick.low < self.bar.low {
            self.bar.low = tick.low;
        }
        self.bar.close = tick.close;

        if tick.ts_ms > self.last_min_ts_ms {
            // Previous minute implicitly closed before this newer minute arrived.
            self.committed_volume += self.last_min_volume;
            self.last_min_ts_ms = tick.ts_ms;
            self.last_min_volume = 0.0;
        }
        if tick.closed {
            self.committed_volume += tick.volume;
            self.last_min_volume = 0.0;
            self.last_min_ts_ms = tick.ts_ms + 60_000;
        } else {
            self.last_min_volume = tick.volume;
        }
        self.bar.volume = self.committed_volume + self.last_min_volume;
    }
}

pub struct HtfState {
    pub timeframe: String,
    pub step_secs: i64,
    pub bars: Vec<Bar>,
    pub specs: Vec<IndicatorSpec>,
    pub inds: Vec<(String, IndValue)>,
    forming: Option<FormingBucket>,
}

impl HtfState {
    pub fn new(
        timeframe: String,
        step_secs: i64,
        bars: Vec<Bar>,
        specs: Vec<IndicatorSpec>,
        inds: Vec<(String, IndValue)>,
    ) -> Self {
        Self {
            timeframe,
            step_secs,
            bars,
            specs,
            inds,
            forming: None,
        }
    }

    /// Updates HTF forming candle from a 1min tick. Returns `true` if a new closed HTF bar was appended.
    fn apply_tick(&mut self, cal: &ExchangeCalendar, tick: &TickBar) -> bool {
        let (b_start, b_end) = cal.bucket_bounds_ms(tick.ts_ms, self.step_secs);
        let mut closed_any = false;

        if let Some(prev) = self.forming.take() {
            if b_start > prev.start_ms {
                self.push_closed(cal, prev.bar);
                closed_any = true;
                self.forming = Some(FormingBucket::new(b_start, b_end, tick));
            } else {
                let mut cur = prev;
                cur.update(tick);
                self.forming = Some(cur);
            }
        } else {
            self.forming = Some(FormingBucket::new(b_start, b_end, tick));
        }

        if let Some(cur) = self.forming.as_ref() {
            if tick.closed && tick.ts_ms + 60_000 >= cur.end_ms {
                let finished = self.forming.take().unwrap().bar;
                self.push_closed(cal, finished);
                closed_any = true;
            }
        }
        closed_any
    }

    fn push_closed(&mut self, cal: &ExchangeCalendar, mut bar: Bar) {
        if self.bars.last().map(|b| b.ts_ms) == Some(bar.ts_ms) {
            self.bars.pop();
        }
        let prev_td = self.bars.last().map(|b| b.trading_date.as_str());
        cal.annotate_one(&mut bar, prev_td);
        self.bars.push(bar);
        if self.bars.len() > MAX_WINDOW_BARS {
            let excess = self.bars.len() - MAX_WINDOW_BARS;
            self.bars.drain(0..excess);
        }
    }
}

/// Warm in-memory stateful actor for one `(runtime_id, symbol)` pair.
pub struct LiveActor {
    pub version_hash: String,
    pub base_step_secs: i64,
    pub calendar: ExchangeCalendar,
    pub vm: StrategyVm,
    pub base_bars: Vec<Bar>,
    pub base_specs: Vec<IndicatorSpec>,
    pub base_inds: Vec<(String, IndValue)>,
    pub htfs: Vec<HtfState>,
    forming_base: Option<FormingBucket>,
    last_closed_ts_ms: i64,
}

impl LiveActor {
    #[allow(clippy::too_many_arguments)]
    pub fn new(
        version_hash: String,
        source: &str,
        meta: &StrategyMeta,
        instrument: InstrumentSpec,
        calendar: ExchangeCalendar,
        saved_state: Option<&Value>,
        base_bars: Vec<Bar>,
        base_specs: Vec<IndicatorSpec>,
        base_inds: Vec<(String, IndValue)>,
        htfs: Vec<HtfState>,
        tick_timeout: Duration,
    ) -> Result<Self, StrategyError> {
        let vm = StrategyVm::new_live(source, meta, instrument, saved_state, tick_timeout)?;
        let base_step_secs = timeframe_secs(&meta.timeframe).unwrap_or(60);
        let last_closed_ts_ms = base_bars.last().map(|b| b.ts_ms).unwrap_or(0);
        Ok(Self {
            version_hash,
            base_step_secs,
            calendar,
            vm,
            base_bars,
            base_specs,
            base_inds,
            htfs,
            forming_base: None,
            last_closed_ts_ms,
        })
    }

    pub fn export_state(&self) -> (Value, i64) {
        (self.vm.export_state_json(), self.last_closed_ts_ms)
    }

    /// Processes one incoming 1min tick (forming or closed).
    /// - Intra-bar ticks run purely in RAM (~0.1 ms, zero DB / zero gRPC).
    /// - Bar-close ticks refresh indicators in-process via `IndicatorEngine` once and emit a state snapshot.
    pub async fn on_tick(
        &mut self,
        tick: &TickBar,
        ind_engine: Option<&IndicatorEngine>,
        position: Option<PositionView>,
        equity: f64,
    ) -> Result<TickOutcome, StrategyError> {
        // Update HTFs first so any newly closed HTF bar is visible without lookahead.
        for htf in &mut self.htfs {
            if htf.apply_tick(&self.calendar, tick) {
                if let Some(engine) = ind_engine {
                    if !htf.specs.is_empty() {
                        if let Ok(vals) = engine.compute_latest(&htf.bars, &htf.specs).await {
                            htf.inds = vals;
                        }
                    }
                }
            }
        }

        let (b_start, b_end) = self
            .calendar
            .bucket_bounds_ms(tick.ts_ms, self.base_step_secs);

        // If a previous base bucket rolled over without an explicit final closed tick, close it now.
        if let Some(prev) = self.forming_base.take() {
            if b_start > prev.start_ms {
                self.push_base_closed(prev.bar);
                self.forming_base = Some(FormingBucket::new(b_start, b_end, tick));
            } else {
                let mut cur = prev;
                cur.update(tick);
                self.forming_base = Some(cur);
            }
        } else {
            self.forming_base = Some(FormingBucket::new(b_start, b_end, tick));
        }

        let bar_closed = self
            .forming_base
            .as_ref()
            .map(|cur| tick.closed && tick.ts_ms + 60_000 >= cur.end_ms)
            .unwrap_or(false);

        let eval_bar = if bar_closed {
            let finished = self.forming_base.take().unwrap().bar;
            self.push_base_closed(finished);
            if let Some(engine) = ind_engine {
                if !self.base_specs.is_empty() {
                    if let Ok(vals) = engine
                        .compute_latest(&self.base_bars, &self.base_specs)
                        .await
                    {
                        self.base_inds = vals;
                    }
                }
            }
            self.base_bars.last().unwrap().clone()
        } else {
            let mut b = self.forming_base.as_ref().unwrap().bar.clone();
            let prev_td = self.base_bars.last().map(|x| x.trading_date.as_str());
            self.calendar.annotate_one(&mut b, prev_td);
            b
        };

        let htf_refs: Vec<(&str, Option<&Bar>)> = self
            .htfs
            .iter()
            .map(|h| (h.timeframe.as_str(), h.bars.last()))
            .collect();

        let mut all_inds: Vec<(&str, IndValue)> = Vec::with_capacity(self.base_inds.len() + 8);
        for (k, v) in &self.base_inds {
            all_inds.push((k.as_str(), v.clone()));
        }
        for h in &self.htfs {
            for (k, v) in &h.inds {
                all_inds.push((k.as_str(), v.clone()));
            }
        }

        let actions = self.vm.step_live(
            &eval_bar, bar_closed, &htf_refs, &all_inds, position, equity,
        )?;

        let state_snapshot = if bar_closed {
            Some(self.vm.export_state_json())
        } else {
            None
        };

        Ok(TickOutcome {
            bar_ts_ms: eval_bar.ts_ms,
            bar_close: eval_bar.close,
            is_closed: bar_closed,
            actions,
            state_snapshot,
        })
    }

    fn push_base_closed(&mut self, mut bar: Bar) {
        if self.base_bars.last().map(|b| b.ts_ms) == Some(bar.ts_ms) {
            self.base_bars.pop();
        }
        let prev_td = self.base_bars.last().map(|b| b.trading_date.as_str());
        self.calendar.annotate_one(&mut bar, prev_td);
        self.last_closed_ts_ms = bar.ts_ms;
        self.base_bars.push(bar);
        if self.base_bars.len() > MAX_WINDOW_BARS {
            let excess = self.base_bars.len() - MAX_WINDOW_BARS;
            self.base_bars.drain(0..excess);
        }
    }
}

/// Deterministic shard assignment so a `(runtime_id, symbol)` pair always runs on the same thread/node.
pub fn shard_of(key: &ActorKey, shard_count: usize) -> usize {
    if shard_count <= 1 {
        return 0;
    }
    let mut h: u64 = 14695981039346656037;
    for b in key.runtime_id.as_bytes() {
        h ^= *b as u64;
        h = h.wrapping_mul(1099511628211);
    }
    for b in key.symbol.as_bytes() {
        h ^= *b as u64;
        h = h.wrapping_mul(1099511628211);
    }
    (h as usize) % shard_count
}

/// Helper to split indicator specs by timeframe.
pub fn split_specs_by_tf(
    base_tf: &str,
    specs: &[IndicatorSpec],
) -> (Vec<IndicatorSpec>, HashMap<String, Vec<IndicatorSpec>>) {
    let mut base = Vec::new();
    let mut htfs: HashMap<String, Vec<IndicatorSpec>> = HashMap::new();
    for s in specs {
        if s.timeframe == base_tf || s.timeframe.is_empty() {
            base.push(s.clone());
        } else {
            htfs.entry(s.timeframe.clone()).or_default().push(s.clone());
        }
    }
    (base, htfs)
}
