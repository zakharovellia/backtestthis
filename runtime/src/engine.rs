use crate::artifacts::ArtifactResolver;
use crate::db::{
    annotate_with_calendar, append_live_redis_bars, load_exchange_calendar, load_live_open,
    load_quotes, load_quotes_with_warmup_days, warmup_calendar_lookback,
};
use crate::lua_engine::{Program, RootSpec};
use crate::model::{
    aggregate_bars_with_calendar, bucket_ts, timeframe_step_secs, Bar, InstrumentSpec,
};
use chrono::{DateTime, Datelike, Duration, Utc};
use redis::AsyncCommands;
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use sha2::{Digest, Sha256};
use sqlx::PgPool;
use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use tokio::runtime::Handle;
use uuid::Uuid;

/// Baseline pre-window / live-replay trading bars fed into stateful strategies
/// (such as multi-swing wave patterns with 60-bar trend lookback + 4 swings +
/// up to 150-bar wait). Automatically scaled up for intraday HTF strategies
/// (or overridden via `M.meta.replay_bars`).
pub const STATEFUL_REPLAY_BARS: usize = 350;

/// Default base timeframe used when neither the request nor `M.meta.timeframe`
/// specifies one.
pub const STRATEGY_BASE_TIMEFRAME: &str = "1min";

pub const DEFAULT_PER_BAR_TIMEOUT_MS: u64 = 50;
pub const DEFAULT_BACKTEST_BASE_TIMEOUT_MS: u64 = 60_000;
pub const DEFAULT_BACKTEST_MS_PER_1K_BARS: u64 = 600;
pub const DEFAULT_BACKTEST_MAX_TIMEOUT_MS: u64 = 600_000;

/// Scales the total Luau wall-clock execution budget with the number of loaded
/// bars so multi-year M1 backtests do not hit a fixed 60s cutoff while per-bar
/// soft limits still catch infinite loops.
pub fn compute_backtest_budget_ms(
    bar_count: usize,
    base_ms: u64,
    ms_per_1k_bars: u64,
    max_ms: u64,
) -> u64 {
    let chunks = ((bar_count as u64).saturating_add(999)) / 1_000;
    base_ms
        .saturating_add(chunks.saturating_mul(ms_per_1k_bars))
        .min(max_ms.max(base_ms))
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct BacktestRequest {
    pub version_hash: String,
    pub symbol: String,
    #[serde(default)]
    pub exchange: Option<String>,
    /// Explicit working timeframe (e.g. `"1min"`, `"5min"`, `"1h"`, `"1D"`).
    /// When absent, the strategy's `M.meta.timeframe` / `M.meta.timeframes` or `"1min"` is used.
    #[serde(default)]
    pub timeframe: Option<String>,
    pub date_from: DateTime<Utc>,
    pub date_to: DateTime<Utc>,
    pub initial_capital: f64,
    pub position_size_pct: f64,
    /// Optional risk-per-trade percentage (as in Python: sizes qty from distance
    /// to stop_loss with a 10x leverage cap; falls back to `position_size_pct`
    /// when no stop_loss is set).
    #[serde(default)]
    pub risk_pct: Option<f64>,
    #[serde(default)]
    pub commission_pct: f64,
    #[serde(default)]
    pub slippage_pct: f64,
    /// Optional explicit warmup override in base-timeframe bars.
    #[serde(default)]
    pub warmup_bars: Option<usize>,
    /// Optional per-timeframe context depth overrides in bars (e.g. `{"1D": 200, "1h": 210}`).
    #[serde(default)]
    pub context_bars: HashMap<String, usize>,
    #[serde(default)]
    pub params: Map<String, Value>,
    /// Dashboard overrides for the strategy's indicators, keyed by indicator code.
    #[serde(default)]
    pub indicator_params: Map<String, Value>,
    /// Contract / lot / tick specification loaded from `symbols` (or provided in tests).
    #[serde(default)]
    pub instrument: InstrumentSpec,
}

/// Flat chronological fill record (Python-style signal log) capturing every
/// open, scale-in (averaging), partial exit, full close, and position reversal.
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct SignalRow {
    pub ordinal: i32,
    pub time: DateTime<Utc>,
    /// Execution direction: `"buy"` or `"sell"`.
    pub side: String,
    /// Resulting position transition: `"open"`, `"add"`, `"reduce"`, `"close"`, `"reverse"`.
    pub action: String,
    pub qty: f64,
    pub price: f64,
    /// Position state immediately after this fill: `"flat"`, `"long"`, or `"short"`.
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

#[derive(Clone, Debug, Serialize, Deserialize)]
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
    pub wave_segments: Value,
    pub wave_segments_truncated: bool,
    pub drawings: Value,
    pub drawings_truncated: bool,
    pub signals: Vec<SignalRow>,
    pub events: Vec<EventRow>,
    pub trade_count: usize,
    pub net_profit_pct: f64,
    pub max_drawdown_pct: f64,
    pub sharpe: f64,
    pub resolved_deps: Value,
}

#[derive(Clone)]
struct OpenPosition {
    side: String, // "long" | "short"
    qty: f64,
    avg_price: f64,
    entry_fee_remaining: f64,
    stop_loss: Option<f64>,
    take_profit: Option<f64>,
    bars: i32,
    opened_ts: i64,
}

const MAX_LEVERAGE: f64 = 10.0;

fn fnum(v: &Value, key: &str) -> Option<f64> {
    v.get(key).and_then(|x| x.as_f64())
}
fn sval(v: &Value, key: &str, default: &str) -> String {
    v.get(key)
        .and_then(|x| x.as_str())
        .unwrap_or(default)
        .to_string()
}

fn side_sign(side: &str) -> f64 {
    if side == "short" {
        -1.0
    } else {
        1.0
    }
}

fn classify_exit_kind(reason: &str) -> &'static str {
    let upper = reason.trim().to_ascii_uppercase();
    match upper.as_str() {
        "STOP_LOSS" | "SL" => "exit_sl",
        "TAKE_PROFIT" | "TP" => "exit_tp",
        "SESSION_END" | "EOD" | "CLEARING" | "WINDOW_END" => "exit_session_end",
        "END_OF_TEST" => "exit_end_of_test",
        "TIMEOUT" | "TIME_EXIT" | "MAX_BARS" => "exit_timeout",
        _ => "exit_signal",
    }
}

/// Computes order quantity using explicit `qty`, risk-based sizing from distance
/// to `stop_loss` (capped at `MAX_LEVERAGE`× equity, matching Python), or
/// percentage-of-equity sizing.
#[allow(clippy::too_many_arguments)]
fn compute_order_qty(
    explicit_qty: Option<f64>,
    order_risk_pct: Option<f64>,
    order_size_pct: Option<f64>,
    req: &BacktestRequest,
    equity: f64,
    fill_price: f64,
    stop_loss: Option<f64>,
) -> f64 {
    if let Some(q) = explicit_qty.filter(|q| q.is_finite() && *q > 0.0) {
        return req.instrument.round_qty(q);
    }
    let mult = req.instrument.price_unit_value();
    let unit_notional = fill_price * mult;
    if !(equity > 0.0) || !(unit_notional > 0.0) {
        return 0.0;
    }
    let eff_risk = order_risk_pct
        .or(req.risk_pct)
        .filter(|r| r.is_finite() && *r > 0.0);
    let raw_qty = if let (Some(risk_pct), Some(sl)) = (eff_risk, stop_loss) {
        let risk_per_unit = (fill_price - sl).abs() * mult;
        if risk_per_unit > 0.0 {
            let by_risk = (equity * risk_pct / 100.0) / risk_per_unit;
            let max_by_lev = (equity * MAX_LEVERAGE) / unit_notional;
            by_risk.min(max_by_lev)
        } else {
            let size_pct = order_size_pct
                .filter(|s| s.is_finite() && *s > 0.0)
                .unwrap_or(req.position_size_pct);
            (equity * size_pct / 100.0) / unit_notional
        }
    } else {
        let size_pct = order_size_pct
            .filter(|s| s.is_finite() && *s > 0.0)
            .unwrap_or(req.position_size_pct);
        (equity * size_pct / 100.0) / unit_notional
    };
    req.instrument.round_qty(raw_qty)
}

/// Applies a single buy/sell execution to `position`, supporting open, scale-in
/// (weighted average price), partial close, full close, and reversal.
/// Appends one flat `SignalRow` and one marker `EventRow`.
#[allow(clippy::too_many_arguments)]
fn execute_fill(
    position: &mut Option<OpenPosition>,
    is_buy: bool,
    qty: f64,
    raw_price: f64,
    time: DateTime<Utc>,
    reason: &str,
    stop_loss: Option<f64>,
    take_profit: Option<f64>,
    entry_event_kind: Option<&str>,
    req: &BacktestRequest,
    cash: &mut f64,
    signals: &mut Vec<SignalRow>,
    events: &mut Vec<EventRow>,
    closed_bars: &mut Vec<i32>,
) -> bool {
    if !qty.is_finite() || qty <= 0.0 || !raw_price.is_finite() || raw_price <= 0.0 {
        return false;
    }
    let slip = req.slippage_pct / 100.0;
    let fill = if is_buy {
        raw_price * (1.0 + slip)
    } else {
        raw_price * (1.0 - slip)
    };
    let mult = req.instrument.price_unit_value();
    let comm_rate = req.commission_pct / 100.0;
    let fill_pos_side = if is_buy { "long" } else { "short" };
    let fill_side_str = if is_buy { "buy" } else { "sell" };

    let action: &str;
    let mut realized_pnl = 0.0;
    let mut realized_pnl_pct = 0.0;
    let total_fee = fill * qty * mult * comm_rate;
    let event_side: String;
    let event_kind: &str;

    match position.as_mut() {
        None => {
            *cash -= total_fee;
            *position = Some(OpenPosition {
                side: fill_pos_side.to_string(),
                qty,
                avg_price: fill,
                entry_fee_remaining: total_fee,
                stop_loss,
                take_profit,
                bars: 0,
                opened_ts: time.timestamp(),
            });
            action = "open";
            event_side = fill_pos_side.to_string();
            event_kind = entry_event_kind.unwrap_or("entry_market");
        }
        Some(pos) if pos.side == fill_pos_side => {
            // Scale-in (averaging into existing position).
            let new_qty = pos.qty + qty;
            pos.avg_price = (pos.avg_price * pos.qty + fill * qty) / new_qty;
            pos.qty = new_qty;
            pos.entry_fee_remaining += total_fee;
            if stop_loss.is_some() {
                pos.stop_loss = stop_loss;
            }
            if take_profit.is_some() {
                pos.take_profit = take_profit;
            }
            *cash -= total_fee;
            action = "add";
            event_side = pos.side.clone();
            event_kind = entry_event_kind.unwrap_or("entry_market");
        }
        Some(pos) => {
            // Opposite direction: reduce, close, or reverse.
            let close_qty = qty.min(pos.qty);
            let rem_qty = (qty - close_qty).max(0.0);
            let frac = if pos.qty > 0.0 {
                (close_qty / pos.qty).clamp(0.0, 1.0)
            } else {
                1.0
            };
            let closed_entry_fee = pos.entry_fee_remaining * frac;
            pos.entry_fee_remaining = (pos.entry_fee_remaining - closed_entry_fee).max(0.0);
            let close_fee = fill * close_qty * mult * comm_rate;
            let open_fee = fill * rem_qty * mult * comm_rate;
            let gross = (fill - pos.avg_price) * close_qty * mult * side_sign(&pos.side);
            *cash += gross - close_fee - open_fee;
            realized_pnl = gross - closed_entry_fee - close_fee;
            let closed_notional = pos.avg_price * close_qty * mult;
            realized_pnl_pct = if closed_notional > 0.0 {
                realized_pnl / closed_notional * 100.0
            } else {
                0.0
            };
            closed_bars.push(pos.bars);
            event_side = pos.side.clone();

            let remaining_pos = pos.qty - close_qty;
            if rem_qty > 1e-12 {
                *position = Some(OpenPosition {
                    side: fill_pos_side.to_string(),
                    qty: rem_qty,
                    avg_price: fill,
                    entry_fee_remaining: open_fee,
                    stop_loss,
                    take_profit,
                    bars: 0,
                    opened_ts: time.timestamp(),
                });
                action = "reverse";
                event_kind = entry_event_kind.unwrap_or("entry_market");
            } else if remaining_pos > 1e-12 {
                pos.qty = remaining_pos;
                action = "reduce";
                event_kind = classify_exit_kind(reason);
            } else {
                *position = None;
                action = "close";
                event_kind = classify_exit_kind(reason);
            }
        }
    }

    let (position_side, position_qty, avg_price, active_sl, active_tp) = match position.as_ref() {
        Some(p) => (
            p.side.clone(),
            p.qty,
            p.avg_price,
            p.stop_loss,
            p.take_profit,
        ),
        None => ("flat".to_string(), 0.0, 0.0, None, None),
    };
    let sig_ordinal = signals.len() as i32 + 1;
    signals.push(SignalRow {
        ordinal: sig_ordinal,
        time,
        side: fill_side_str.to_string(),
        action: action.to_string(),
        qty,
        price: fill,
        position_side,
        position_qty,
        avg_price,
        stop_loss: active_sl.or(stop_loss),
        take_profit: active_tp.or(take_profit),
        commission: total_fee,
        realized_pnl,
        realized_pnl_pct,
        reason: reason.to_string(),
    });
    let payload = if matches!(action, "reduce" | "close" | "reverse") {
        serde_json::json!({
            "action": action,
            "pnl_pct": realized_pnl_pct,
            "pnl_abs": realized_pnl,
            "commission": total_fee,
        })
    } else {
        serde_json::json!({"action": action, "commission": total_fee})
    };
    push_event(
        events,
        time,
        event_kind,
        true,
        &event_side,
        Some(sig_ordinal),
        Some(fill),
        active_sl.or(stop_loss),
        active_tp.or(take_profit),
        Some(qty),
        reason.to_string(),
        payload,
    );
    true
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum EntryBarMode {
    ExistingBar,
    FilledAtOpen,
    FilledIntrabar,
}

#[allow(clippy::too_many_arguments)]
fn check_stops(
    position: &mut Option<OpenPosition>,
    bar: &Bar,
    entry_mode: EntryBarMode,
    req: &BacktestRequest,
    cash: &mut f64,
    signals: &mut Vec<SignalRow>,
    events: &mut Vec<EventRow>,
    closed_bars: &mut Vec<i32>,
) {
    let Some(pos) = position.as_ref() else {
        return;
    };
    if pos.qty <= 0.0 {
        return;
    }
    let is_long = pos.side == "long";
    let close_qty = pos.qty;

    let hit: Option<(f64, &str)> = if entry_mode == EntryBarMode::FilledIntrabar {
        // Intrabar stop/limit fill: wick order is unknown, check conservatively on bar.close.
        let sl_hit = pos.stop_loss.is_some_and(|sl| {
            if is_long {
                bar.close <= sl
            } else {
                bar.close >= sl
            }
        });
        let tp_hit = pos.take_profit.is_some_and(|tp| {
            if is_long {
                bar.close >= tp
            } else {
                bar.close <= tp
            }
        });
        if sl_hit {
            Some((pos.stop_loss.unwrap(), "STOP_LOSS"))
        } else if tp_hit {
            Some((pos.take_profit.unwrap(), "TAKE_PROFIT"))
        } else {
            None
        }
    } else {
        let sl_hit = pos.stop_loss.is_some_and(|sl| {
            if is_long {
                bar.low <= sl
            } else {
                bar.high >= sl
            }
        });
        let tp_hit = pos.take_profit.is_some_and(|tp| {
            if is_long {
                bar.high >= tp
            } else {
                bar.low <= tp
            }
        });
        match (sl_hit, tp_hit) {
            (false, false) => None,
            (true, true) => {
                let sl = pos.stop_loss.unwrap();
                let tp = pos.take_profit.unwrap();
                let gap_sl = if is_long {
                    bar.open <= sl
                } else {
                    bar.open >= sl
                };
                let gap_tp = if is_long {
                    bar.open >= tp
                } else {
                    bar.open <= tp
                };
                if gap_sl {
                    Some((bar.open, "STOP_LOSS"))
                } else if gap_tp {
                    Some((bar.open, "TAKE_PROFIT"))
                } else {
                    Some((sl, "STOP_LOSS"))
                }
            }
            (true, false) => {
                let sl = pos.stop_loss.unwrap();
                let gap = if is_long {
                    bar.open <= sl
                } else {
                    bar.open >= sl
                };
                Some((if gap { bar.open } else { sl }, "STOP_LOSS"))
            }
            (false, true) => {
                let tp = pos.take_profit.unwrap();
                let gap = if is_long {
                    bar.open >= tp
                } else {
                    bar.open <= tp
                };
                Some((if gap { bar.open } else { tp }, "TAKE_PROFIT"))
            }
        }
    };

    if let Some((exit_price, reason)) = hit {
        execute_fill(
            position,
            !is_long,
            close_qty,
            exit_price,
            bar.datetime,
            reason,
            None,
            None,
            None,
            req,
            cash,
            signals,
            events,
            closed_bars,
        );
    }
}

fn publish_progress(
    handle: &Handle,
    conn: &mut Option<redis::aio::MultiplexedConnection>,
    run_id: Option<Uuid>,
    completed: usize,
    total: usize,
    stage: &str,
) {
    let Some(id) = run_id else { return };
    if conn.is_none() {
        if let Ok(client) = redis::Client::open(std::env::var("REDIS_URL").unwrap_or_default()) {
            if let Ok(c) = handle.block_on(client.get_multiplexed_tokio_connection()) {
                *conn = Some(c);
            }
        }
    }
    if let Some(c) = conn.as_mut() {
        let key = format!("backtestthis:bt:progress:{id}");
        let _ = handle.block_on(async {
            let _: redis::RedisResult<()> = c
                .hset_multiple(
                    &key,
                    &[
                        ("completed", completed.to_string()),
                        ("total", total.to_string()),
                        ("stage", stage.to_string()),
                    ],
                )
                .await;
            let _: redis::RedisResult<bool> = c.expire(&key, 3600).await;
        });
    }
}

fn check_cancel(handle: &Handle, redis_url: &str, run_id: Option<Uuid>) -> bool {
    let Some(id) = run_id else { return false };
    if redis_url.is_empty() {
        return false;
    }
    handle.block_on(async {
        if let Ok(client) = redis::Client::open(redis_url) {
            if let Ok(mut conn) = client.get_multiplexed_tokio_connection().await {
                let key = format!("backtestthis:bt:cancel:{id}");
                let exists: redis::RedisResult<bool> = conn.exists(&key).await;
                return exists.unwrap_or(false);
            }
        }
        false
    })
}

#[derive(Clone, Debug)]
struct WorkingOrder {
    id: String,
    named: bool,
    order_type: String,
    side: String,
    price: f64,
    qty: Option<f64>,
    size_pct: Option<f64>,
    risk_pct: Option<f64>,
    stop_loss: Option<f64>,
    take_profit: Option<f64>,
    reason: String,
    oco_group: Option<String>,
    tif: String,
    ttl_remaining: Option<usize>,
    placed_date: String,
}

impl WorkingOrder {
    fn from_action(action: &Value, next_seq: &mut u64, bar: &Bar) -> Option<Self> {
        let order_type = sval(action, "order_type", "market");
        if order_type != "stop" && order_type != "limit" {
            return None;
        }
        let price = fnum(action, "price")?;
        if !price.is_finite() || price <= 0.0 {
            return None;
        }
        let raw_id = action
            .get("id")
            .and_then(|v| v.as_str())
            .map(str::trim)
            .filter(|s| !s.is_empty());
        let oco_group = action
            .get("oco_group")
            .and_then(|v| v.as_str())
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(str::to_string);
        let named = raw_id.is_some() || oco_group.is_some();
        let id = match raw_id {
            Some(s) => s.to_string(),
            None => {
                *next_seq += 1;
                format!("ord_{}", *next_seq)
            }
        };
        let raw_tif = action
            .get("tif")
            .and_then(|v| v.as_str())
            .map(|s| s.trim().to_ascii_uppercase())
            .unwrap_or_else(|| "GTC".to_string());
        let tif = match raw_tif.as_str() {
            "DAY" => "DAY".to_string(),
            "BAR" => "BAR".to_string(),
            _ => "GTC".to_string(),
        };
        let explicit_ttl = action
            .get("ttl")
            .or_else(|| action.get("bars_ttl"))
            .and_then(|v| v.as_u64().or_else(|| v.as_f64().map(|f| f.max(0.0) as u64)))
            .filter(|&n| n > 0)
            .map(|n| n as usize);
        let ttl_remaining = if tif == "BAR" {
            Some(explicit_ttl.map(|n| n.min(1)).unwrap_or(1))
        } else {
            explicit_ttl
        };
        Some(Self {
            id,
            named,
            order_type,
            side: sval(action, "side", "long"),
            price,
            qty: fnum(action, "qty"),
            size_pct: fnum(action, "size_pct"),
            risk_pct: fnum(action, "risk_pct"),
            stop_loss: fnum(action, "stop_loss"),
            take_profit: fnum(action, "take_profit"),
            reason: sval(action, "reason", "ENTRY"),
            oco_group,
            tif,
            ttl_remaining,
            placed_date: bar.trading_date.clone(),
        })
    }

    fn to_lua_json(&self) -> Value {
        serde_json::json!({
            "id": self.id,
            "order_type": self.order_type,
            "side": self.side,
            "price": self.price,
            "stop_loss": self.stop_loss,
            "take_profit": self.take_profit,
            "reason": self.reason,
            "oco_group": self.oco_group,
            "tif": self.tif,
            "ttl_remaining": self.ttl_remaining,
        })
    }

    fn try_fill(&self, bar: &Bar) -> Option<(f64, &'static str, bool)> {
        fill_order(&self.order_type, &self.side, Some(self.price), bar)
    }
}

fn fill_order(
    order_type: &str,
    side: &str,
    trigger: Option<f64>,
    bar: &Bar,
) -> Option<(f64, &'static str, bool)> {
    match order_type {
        // Market entries always execute at next bar.open (ignoring fabricated prices).
        "market" => Some((bar.open, "entry_market", true)),
        "stop" => {
            let t = trigger?;
            if side == "long" && bar.high >= t {
                Some((bar.open.max(t), "entry_break", bar.open >= t))
            } else if side == "short" && bar.low <= t {
                Some((bar.open.min(t), "entry_break", bar.open <= t))
            } else {
                None
            }
        }
        "limit" => {
            let t = trigger?;
            if side == "long" && bar.low <= t {
                Some((bar.open.min(t), "entry_touch", bar.open <= t))
            } else if side == "short" && bar.high >= t {
                Some((bar.open.max(t), "entry_touch", bar.open >= t))
            } else {
                None
            }
        }
        _ => None,
    }
}

fn record_order_event(
    events: &mut Vec<EventRow>,
    time: DateTime<Utc>,
    kind: &str,
    ord: &WorkingOrder,
    message: String,
    payload: Value,
) {
    push_event(
        events,
        time,
        kind,
        false,
        &ord.side,
        None,
        Some(ord.price),
        ord.stop_loss,
        ord.take_profit,
        None,
        message,
        payload,
    );
}

#[allow(clippy::too_many_arguments)]
fn push_event(
    events: &mut Vec<EventRow>,
    time: DateTime<Utc>,
    kind: &str,
    is_marker: bool,
    side: &str,
    trade_ordinal: Option<i32>,
    price: Option<f64>,
    stop_loss: Option<f64>,
    take_profit: Option<f64>,
    qty: Option<f64>,
    message: String,
    payload: Value,
) {
    if events.len() < 20_000 {
        events.push(EventRow {
            ordinal: events.len() as i32 + 1,
            time,
            kind: kind.to_string(),
            is_marker,
            side: side.to_string(),
            trade_ordinal,
            price,
            stop_loss,
            take_profit,
            qty,
            message,
            payload,
        });
    }
}

fn try_fill_entry(action: &Value, bar: &Bar) -> Option<(f64, &'static str, bool)> {
    fill_order(
        &sval(action, "order_type", "market"),
        &sval(action, "side", "long"),
        fnum(action, "price"),
        bar,
    )
}

#[allow(clippy::too_many_arguments)]
fn route_on_bar_actions(
    out: Vec<Value>,
    immediate_actions: &mut Vec<Value>,
    working_orders: &mut Vec<WorkingOrder>,
    order_seq: &mut u64,
    bar: &Bar,
    events: &mut Vec<EventRow>,
    tracker: &mut SegmentTracker,
    drawings: &mut DrawingCollector,
) {
    let bar_ts = bar.ts();
    let mut cleared_unnamed_this_bar = false;
    for action in out {
        let kind = sval(&action, "action", "");
        match kind.as_str() {
            "emit_wave" => {
                if let Some(seg) = action.get("segment") {
                    tracker.observe(bar_ts, seg);
                }
            }
            "draw" => {
                if let Some(prim) = action.get("primitive") {
                    drawings.observe_primitive(bar_ts, prim);
                }
            }
            "cancel_orders" => {
                let target_id = action
                    .get("id")
                    .and_then(|v| v.as_str())
                    .map(str::trim)
                    .filter(|s| !s.is_empty());
                let target_oco = action
                    .get("oco_group")
                    .and_then(|v| v.as_str())
                    .map(str::trim)
                    .filter(|s| !s.is_empty());
                let mut removed = Vec::new();
                working_orders.retain(|ord| {
                    let drop = match (target_id, target_oco) {
                        (Some(id), _) => ord.id == id,
                        (None, Some(grp)) => ord.oco_group.as_deref() == Some(grp),
                        (None, None) => true,
                    };
                    if drop {
                        removed.push(ord.clone());
                    }
                    !drop
                });
                for ord in removed {
                    record_order_event(
                        events,
                        bar.datetime,
                        "order_cancelled",
                        &ord,
                        format!("cancel {}", ord.id),
                        serde_json::json!({"order_id": ord.id, "oco_group": ord.oco_group}),
                    );
                }
            }
            "enter" => {
                let order_type = sval(&action, "order_type", "market");
                if order_type == "stop" || order_type == "limit" {
                    if let Some(ord) = WorkingOrder::from_action(&action, order_seq, bar) {
                        if ord.named {
                            working_orders.retain(|existing| existing.id != ord.id);
                        } else if !cleared_unnamed_this_bar {
                            working_orders.retain(|existing| existing.named);
                            cleared_unnamed_this_bar = true;
                        }
                        record_order_event(
                            events,
                            bar.datetime,
                            "order_placed",
                            &ord,
                            format!("{} {} @ {}", ord.order_type, ord.id, ord.price),
                            serde_json::json!({
                                "order_id": ord.id,
                                "order_type": ord.order_type,
                                "oco_group": ord.oco_group,
                                "tif": ord.tif,
                                "ttl": ord.ttl_remaining,
                            }),
                        );
                        working_orders.push(ord);
                    }
                } else {
                    immediate_actions.push(action);
                }
            }
            _ => {
                immediate_actions.push(action);
            }
        }
    }
}

pub struct RawEquityPoint {
    pub datetime: DateTime<Utc>,
    pub equity: f64,
    pub buy_hold_equity: f64,
    pub drawdown_pct: f64,
}

/// Min-max bucket downsampling preserves the first and last points plus the
/// minimum and maximum equity point inside each bucket so peaks and drawdown
/// troughs are never dropped from long M1 curves.
pub fn downsample_equity_minmax(raw: &[RawEquityPoint], max_points: usize) -> Vec<Value> {
    let to_json = |p: &RawEquityPoint| {
        serde_json::json!({
            "datetime": p.datetime.to_rfc3339_opts(chrono::SecondsFormat::Secs, true),
            "equity": p.equity,
            "buy_hold_equity": p.buy_hold_equity,
            "drawdown_pct": if p.drawdown_pct > 0.0 { Some(-p.drawdown_pct) } else { Some(0.0) },
        })
    };
    if raw.len() <= max_points || max_points < 4 {
        return raw.iter().map(to_json).collect();
    }
    let interior = &raw[1..raw.len() - 1];
    let buckets = ((max_points - 2) / 2).max(1);
    let mut out = Vec::with_capacity(max_points);
    out.push(to_json(&raw[0]));
    for b in 0..buckets {
        let start = b * interior.len() / buckets;
        let end = ((b + 1) * interior.len() / buckets).min(interior.len());
        if start >= end {
            continue;
        }
        let mut min_i = start;
        let mut max_i = start;
        for i in (start + 1)..end {
            if interior[i].equity < interior[min_i].equity {
                min_i = i;
            }
            if interior[i].equity > interior[max_i].equity {
                max_i = i;
            }
        }
        if min_i == max_i {
            out.push(to_json(&interior[min_i]));
        } else if min_i < max_i {
            out.push(to_json(&interior[min_i]));
            out.push(to_json(&interior[max_i]));
        } else {
            out.push(to_json(&interior[max_i]));
            out.push(to_json(&interior[min_i]));
        }
    }
    out.push(to_json(&raw[raw.len() - 1]));
    out
}

/// Computes annualized Sharpe and Sortino ratios from daily (trading-date)
/// equity snapshots, using 252 trading days for scheduled markets and 365 for
/// 24/7 markets.
fn compute_daily_sharpe_sortino(
    daily_equity: &std::collections::BTreeMap<String, f64>,
    initial_capital: f64,
    annual_days: f64,
) -> (f64, f64) {
    if daily_equity.len() < 2 || initial_capital <= 0.0 {
        return (0.0, 0.0);
    }
    let mut returns = Vec::with_capacity(daily_equity.len());
    let mut prev = initial_capital;
    for &eq in daily_equity.values() {
        if prev > 0.0 {
            returns.push(eq / prev - 1.0);
        }
        prev = eq;
    }
    let n = returns.len();
    if n < 2 {
        return (0.0, 0.0);
    }
    let mean = returns.iter().sum::<f64>() / n as f64;
    let var = returns.iter().map(|r| (r - mean) * (r - mean)).sum::<f64>() / (n - 1) as f64;
    let std = var.max(0.0).sqrt();
    let down_std = (returns
        .iter()
        .map(|r| {
            let d = r.min(0.0);
            d * d
        })
        .sum::<f64>()
        / n as f64)
        .sqrt();
    let scale = annual_days.sqrt();
    let sharpe = if std > 1e-12 { mean / std * scale } else { 0.0 };
    let sortino = if down_std > 1e-12 {
        mean / down_std * scale
    } else {
        0.0
    };
    (sharpe, sortino)
}

#[allow(clippy::too_many_arguments)]
pub fn run_backtest_bars(
    program: &mut Program,
    bars: &[Bar],
    req: &BacktestRequest,
    step: i64,
    mut on_progress: impl FnMut(usize, usize, &str) -> Result<(), String>,
) -> Result<BacktestOutcome, String> {
    let _ = step;
    if bars.is_empty() {
        return Err(format!("нет котировок {}", req.symbol));
    }
    let warmup = program.warmup_bars;
    if program.instrument.is_empty() && !req.instrument.is_empty() {
        program.instrument = req.instrument.clone();
    }
    let price_unit_value = req.instrument.price_unit_value();
    program.prepare_htf(bars);

    let total_bars = bars.len().max(1);
    on_progress(0, total_bars, "running")?;

    let mut cash = req.initial_capital;
    let mut position: Option<OpenPosition> = None;
    let mut immediate_actions: Vec<Value> = Vec::new();
    let mut working_orders: Vec<WorkingOrder> = Vec::new();
    let mut order_seq = 0u64;
    let mut signals: Vec<SignalRow> = Vec::new();
    let mut events: Vec<EventRow> = Vec::new();
    let mut closed_bars: Vec<i32> = Vec::new();
    let mut node_trackers: Vec<SegmentTracker> = (0..program.node_count())
        .map(|_| SegmentTracker::new())
        .collect();
    let mut strategy_tracker = SegmentTracker::new();
    let mut drawings_collector = DrawingCollector::new();
    let mut raw_equity: Vec<RawEquityPoint> = Vec::new();
    let mut peak_equity = req.initial_capital;
    let mut max_dd_pct = 0.0f64;
    let mut max_dd_money = 0.0f64;
    let mut max_dd_days = 0.0f64;
    let mut peak_time = req.date_from;
    let first_close = bars
        .iter()
        .find(|b| b.datetime >= req.date_from && b.datetime <= req.date_to)
        .map(|b| b.close)
        .unwrap_or(1.0);
    let mut first_equity_ts: Option<DateTime<Utc>> = None;
    let mut last_equity_ts: Option<DateTime<Utc>> = None;
    let mut last_in_window_bar: Option<&Bar> = None;
    let mut daily_equity: std::collections::BTreeMap<String, f64> =
        std::collections::BTreeMap::new();
    let mut monthly: std::collections::BTreeMap<String, (f64, f64)> =
        std::collections::BTreeMap::new();
    let mut exposure_bars = 0usize;
    let mut traded_bars = 0usize;

    for (idx, bar) in bars.iter().enumerate() {
        if bar.datetime > req.date_to {
            // Strict window invariant: never open/close trades or record equity past date_to.
            break;
        }
        if idx % 500 == 0 {
            on_progress(idx, total_bars, "running")?;
        }
        let in_window = bar.datetime >= req.date_from && bar.datetime <= req.date_to;
        let mut entry_mode = EntryBarMode::ExistingBar;

        // 0. Expire DAY orders whose trading date has already rolled over.
        if in_window && !working_orders.is_empty() {
            let mut expired = Vec::new();
            working_orders.retain(|ord| {
                let roll = ord.tif == "DAY"
                    && !ord.placed_date.is_empty()
                    && !bar.trading_date.is_empty()
                    && ord.placed_date != bar.trading_date;
                if roll {
                    expired.push(ord.clone());
                }
                !roll
            });
            for ord in expired {
                record_order_event(
                    &mut events,
                    bar.datetime,
                    "order_expired",
                    &ord,
                    format!("DAY expired {}", ord.id),
                    serde_json::json!({"order_id": ord.id, "tif": ord.tif}),
                );
            }
        }

        // 1. Execute pending immediate actions and check working stop/limit orders.
        let actions = std::mem::take(&mut immediate_actions);
        for action in actions {
            let kind = sval(&action, "action", "");
            match kind.as_str() {
                "cancel_orders" => {
                    for ord in std::mem::take(&mut working_orders) {
                        record_order_event(
                            &mut events,
                            bar.datetime,
                            "order_cancelled",
                            &ord,
                            format!("cancel {}", ord.id),
                            serde_json::json!({"order_id": ord.id, "oco_group": ord.oco_group}),
                        );
                    }
                }
                "move_sl_be" => {
                    if let Some(pos) = position.as_mut() {
                        let buffer = fnum(&action, "buffer_pct").unwrap_or(0.0) / 100.0;
                        let new_sl = if pos.side == "long" {
                            pos.avg_price * (1.0 + buffer)
                        } else {
                            pos.avg_price * (1.0 - buffer)
                        };
                        let changed = pos.stop_loss.is_none_or(|old| (old - new_sl).abs() > 1e-12);
                        pos.stop_loss = Some(new_sl);
                        if changed {
                            push_event(
                                &mut events,
                                bar.datetime,
                                "move_sl_be",
                                true,
                                &pos.side,
                                None,
                                Some(bar.open),
                                pos.stop_loss,
                                pos.take_profit,
                                Some(pos.qty),
                                sval(&action, "reason", "MOVE_SL_BE"),
                                serde_json::json!({"buffer_pct": buffer * 100.0}),
                            );
                        }
                    }
                }
                "modify_sl_tp" => {
                    if let Some(pos) = position.as_mut() {
                        let mut changed = false;
                        if let Some(sl) = fnum(&action, "stop_loss") {
                            if pos.stop_loss.is_none_or(|old| (old - sl).abs() > 1e-12) {
                                pos.stop_loss = Some(sl);
                                changed = true;
                            }
                        }
                        if let Some(tp) = fnum(&action, "take_profit") {
                            if pos.take_profit.is_none_or(|old| (old - tp).abs() > 1e-12) {
                                pos.take_profit = Some(tp);
                                changed = true;
                            }
                        }
                        if changed {
                            push_event(
                                &mut events,
                                bar.datetime,
                                "trail",
                                true,
                                &pos.side,
                                None,
                                Some(bar.open),
                                pos.stop_loss,
                                pos.take_profit,
                                Some(pos.qty),
                                sval(&action, "reason", "TRAIL"),
                                Value::Object(Map::new()),
                            );
                        }
                    }
                }
                "exit" => {
                    if let Some(pos) = position.as_ref() {
                        let is_long = pos.side == "long";
                        let pos_qty = pos.qty;
                        let close_qty = if let Some(q) =
                            fnum(&action, "qty").filter(|v| v.is_finite() && *v > 0.0)
                        {
                            req.instrument.round_qty(q).min(pos_qty)
                        } else if let Some(pct) = fnum(&action, "close_pct")
                            .filter(|v| v.is_finite() && *v > 0.0 && *v < 100.0)
                        {
                            req.instrument.round_qty(pos_qty * pct / 100.0).min(pos_qty)
                        } else {
                            pos_qty
                        };
                        let raw_price = fnum(&action, "price").unwrap_or(bar.open);
                        let price = if raw_price.is_finite() {
                            raw_price.clamp(bar.low.min(bar.high), bar.high.max(bar.low))
                        } else {
                            bar.open
                        };
                        let reason = sval(&action, "reason", "EXIT");
                        execute_fill(
                            &mut position,
                            !is_long,
                            close_qty,
                            price,
                            bar.datetime,
                            &reason,
                            None,
                            None,
                            None,
                            req,
                            &mut cash,
                            &mut signals,
                            &mut events,
                            &mut closed_bars,
                        );
                    }
                }
                "enter" => {
                    if in_window {
                        if let Some((price, fill_kind, at_open)) = try_fill_entry(&action, bar) {
                            let side = sval(&action, "side", "long");
                            let is_buy = side != "short";
                            let sl = fnum(&action, "stop_loss");
                            let tp = fnum(&action, "take_profit");
                            let equity_now = equity_at(&position, bar.open, cash, price_unit_value);
                            let qty = compute_order_qty(
                                fnum(&action, "qty"),
                                fnum(&action, "risk_pct"),
                                fnum(&action, "size_pct"),
                                req,
                                equity_now,
                                price,
                                sl,
                            );
                            if execute_fill(
                                &mut position,
                                is_buy,
                                qty,
                                price,
                                bar.datetime,
                                &sval(&action, "reason", "ENTRY"),
                                sl,
                                tp,
                                Some(fill_kind),
                                req,
                                &mut cash,
                                &mut signals,
                                &mut events,
                                &mut closed_bars,
                            ) {
                                entry_mode = if at_open {
                                    EntryBarMode::FilledAtOpen
                                } else {
                                    EntryBarMode::FilledIntrabar
                                };
                            }
                        }
                    }
                }
                _ => {}
            }
        }

        if in_window && !working_orders.is_empty() {
            let mut filled_indices: Vec<usize> = Vec::new();
            let mut cancelled_oco: std::collections::HashSet<String> =
                std::collections::HashSet::new();
            let mut filled_by_oco: HashMap<String, String> = HashMap::new();
            for (oi, order) in working_orders.iter().enumerate() {
                if order
                    .oco_group
                    .as_ref()
                    .is_some_and(|g| cancelled_oco.contains(g))
                {
                    continue;
                }
                if let Some((price, fill_kind, at_open)) = order.try_fill(bar) {
                    let is_buy = order.side != "short";
                    let equity_now = equity_at(&position, bar.open, cash, price_unit_value);
                    let qty = compute_order_qty(
                        order.qty,
                        order.risk_pct,
                        order.size_pct,
                        req,
                        equity_now,
                        price,
                        order.stop_loss,
                    );
                    if execute_fill(
                        &mut position,
                        is_buy,
                        qty,
                        price,
                        bar.datetime,
                        &order.reason,
                        order.stop_loss,
                        order.take_profit,
                        Some(fill_kind),
                        req,
                        &mut cash,
                        &mut signals,
                        &mut events,
                        &mut closed_bars,
                    ) {
                        entry_mode = if at_open {
                            EntryBarMode::FilledAtOpen
                        } else {
                            EntryBarMode::FilledIntrabar
                        };
                        filled_indices.push(oi);
                        if let Some(grp) = &order.oco_group {
                            cancelled_oco.insert(grp.clone());
                            filled_by_oco.insert(grp.clone(), order.id.clone());
                        }
                    }
                }
            }
            if !filled_indices.is_empty() {
                let mut next_orders = Vec::with_capacity(working_orders.len());
                for (oi, ord) in working_orders.drain(..).enumerate() {
                    if filled_indices.contains(&oi) {
                        continue;
                    }
                    if let Some(grp) = ord
                        .oco_group
                        .as_ref()
                        .filter(|g| cancelled_oco.contains(*g))
                    {
                        let filled_id = filled_by_oco.get(grp).cloned().unwrap_or_default();
                        record_order_event(
                            &mut events,
                            bar.datetime,
                            "order_cancelled",
                            &ord,
                            format!("OCO cancelled {} (filled {})", ord.id, filled_id),
                            serde_json::json!({
                                "order_id": ord.id,
                                "oco_group": ord.oco_group,
                                "filled_order_id": filled_id,
                            }),
                        );
                        continue;
                    }
                    next_orders.push(ord);
                }
                working_orders = next_orders;
            }
            // Decrement TTL and expire BAR/DAY orders at end of bar/session.
            if !working_orders.is_empty() {
                let mut expired = Vec::new();
                working_orders.retain_mut(|ord| {
                    let mut drop = false;
                    if let Some(rem) = ord.ttl_remaining.as_mut() {
                        *rem = rem.saturating_sub(1);
                        if *rem == 0 {
                            drop = true;
                        }
                    }
                    if ord.tif == "DAY" && bar.is_session_end {
                        drop = true;
                    }
                    if drop {
                        expired.push(ord.clone());
                    }
                    !drop
                });
                for ord in expired {
                    record_order_event(
                        &mut events,
                        bar.datetime,
                        "order_expired",
                        &ord,
                        format!("expired {}", ord.id),
                        serde_json::json!({"order_id": ord.id, "tif": ord.tif}),
                    );
                }
            }
        }

        // 2. Stops and take-profits on this bar.
        check_stops(
            &mut position,
            bar,
            entry_mode,
            req,
            &mut cash,
            &mut signals,
            &mut events,
            &mut closed_bars,
        );
        if let Some(pos) = position.as_mut() {
            if in_window && pos.opened_ts < bar.ts() {
                pos.bars += 1;
            }
        }

        // 3. Update indicators.
        program.deadline.reset_bar();
        program.update_indicators(bar)?;
        for (node_idx, tracker) in node_trackers.iter_mut().enumerate() {
            let raw = program.node_last_value(node_idx);
            tracker.observe(bar.ts(), &raw);
            drawings_collector.observe_indicator_output(bar.ts(), &raw);
        }

        // 4. Strategy on_bar:
        //    - Pre-window bars (after indicator warmup): replay state silently
        //      (discarding trade actions) so stateful strategies like Krechetov
        //      Waves have a warm pattern buffer right at `date_from`.
        //    - In-window bars (after indicator warmup): route actions normally.
        if idx >= warmup {
            if in_window {
                let pos_json = position.as_ref().map(|p| {
                    serde_json::json!({
                        "side": p.side,
                        "qty": p.qty,
                        "avg_price": p.avg_price,
                        "entry_price": p.avg_price,
                        "stop_loss": p.stop_loss,
                        "take_profit": p.take_profit,
                        "bars": p.bars,
                    })
                });
                let orders_json: Vec<Value> =
                    working_orders.iter().map(|o| o.to_lua_json()).collect();
                program.deadline.reset_bar();
                let out = program.call_on_bar_with_orders(bar, pos_json, &orders_json)?;
                route_on_bar_actions(
                    out,
                    &mut immediate_actions,
                    &mut working_orders,
                    &mut order_seq,
                    bar,
                    &mut events,
                    &mut strategy_tracker,
                    &mut drawings_collector,
                );
                traded_bars += 1;
                if position.is_some() {
                    exposure_bars += 1;
                }
            } else if bar.datetime < req.date_from {
                program.deadline.reset_bar();
                let _ = program.call_on_bar(bar, None)?;
            }
        }

        // 5. Mark-to-market and metrics.
        if in_window {
            last_in_window_bar = Some(bar);
            let equity = equity_at(&position, bar.close, cash, price_unit_value);
            if first_equity_ts.is_none() {
                first_equity_ts = Some(bar.datetime);
            }
            last_equity_ts = Some(bar.datetime);
            if equity > peak_equity {
                peak_equity = equity;
                peak_time = bar.datetime;
            }
            let dd_money = peak_equity - equity;
            let dd_pct = if peak_equity > 0.0 {
                dd_money / peak_equity * 100.0
            } else {
                0.0
            };
            if dd_pct > max_dd_pct {
                max_dd_pct = dd_pct;
            }
            if dd_money > max_dd_money {
                max_dd_money = dd_money;
            }
            let dd_days = (bar.datetime - peak_time).num_seconds() as f64 / 86400.0;
            if dd_days > max_dd_days {
                max_dd_days = dd_days;
            }
            let day_key = if !bar.trading_date.is_empty() {
                bar.trading_date.clone()
            } else {
                bar.datetime.date_naive().to_string()
            };
            daily_equity.insert(day_key, equity);
            let month = format!("{:04}-{:02}", bar.datetime.year(), bar.datetime.month());
            let entry = monthly.entry(month).or_insert((equity, equity));
            entry.1 = equity;
            let buy_hold = if first_close > 0.0 {
                req.initial_capital * bar.close / first_close
            } else {
                req.initial_capital
            };
            raw_equity.push(RawEquityPoint {
                datetime: bar.datetime,
                equity,
                buy_hold_equity: buy_hold,
                drawdown_pct: dd_pct,
            });
        }
    }

    // Close any open position strictly at the last bar inside `[date_from, date_to]`
    // and reconcile final equity, drawdown, daily equity, and monthly returns.
    if let Some(pos_ref) = position.as_ref() {
        if let Some(last) = last_in_window_bar {
            let is_long = pos_ref.side == "long";
            let close_qty = pos_ref.qty;
            execute_fill(
                &mut position,
                !is_long,
                close_qty,
                last.close,
                last.datetime,
                "END_OF_TEST",
                None,
                None,
                None,
                req,
                &mut cash,
                &mut signals,
                &mut events,
                &mut closed_bars,
            );
            let final_eq = cash;
            if final_eq > peak_equity {
                peak_equity = final_eq;
            }
            let dd_money = (peak_equity - final_eq).max(0.0);
            let dd_pct = if peak_equity > 0.0 {
                dd_money / peak_equity * 100.0
            } else {
                0.0
            };
            if dd_pct > max_dd_pct {
                max_dd_pct = dd_pct;
            }
            if dd_money > max_dd_money {
                max_dd_money = dd_money;
            }
            let day_key = if !last.trading_date.is_empty() {
                last.trading_date.clone()
            } else {
                last.datetime.date_naive().to_string()
            };
            daily_equity.insert(day_key, final_eq);
            let month = format!("{:04}-{:02}", last.datetime.year(), last.datetime.month());
            let entry = monthly.entry(month).or_insert((final_eq, final_eq));
            entry.1 = final_eq;
            if let Some(last_pt) = raw_equity.last_mut() {
                last_pt.equity = final_eq;
                last_pt.drawdown_pct = dd_pct;
            }
        }
    }
    let final_equity = cash;
    let net_profit = final_equity - req.initial_capital;
    let net_profit_pct = if req.initial_capital > 0.0 {
        net_profit / req.initial_capital * 100.0
    } else {
        0.0
    };
    let total_return = net_profit_pct / 100.0;
    let years = match (first_equity_ts, last_equity_ts) {
        (Some(a), Some(b)) => ((b - a).num_seconds() as f64 / (365.25 * 86400.0)).max(1.0 / 365.25),
        _ => 1.0 / 365.25,
    };
    let cagr = if total_return > -1.0 {
        (1.0 + total_return).powf(1.0 / years) - 1.0
    } else {
        -1.0
    };
    let annual_days = if program.calendar.as_ref().is_some_and(|c| !c.is_24_7) {
        252.0
    } else {
        365.0
    };
    let (sharpe, sortino) =
        compute_daily_sharpe_sortino(&daily_equity, req.initial_capital, annual_days);
    let closures: Vec<&SignalRow> = signals
        .iter()
        .filter(|s| matches!(s.action.as_str(), "reduce" | "close" | "reverse"))
        .collect();
    let wins: Vec<&&SignalRow> = closures.iter().filter(|s| s.realized_pnl > 0.0).collect();
    let losses: Vec<&&SignalRow> = closures.iter().filter(|s| s.realized_pnl < 0.0).collect();
    let gross_profit: f64 = wins.iter().map(|s| s.realized_pnl).sum();
    let gross_loss: f64 = losses.iter().map(|s| s.realized_pnl.abs()).sum();
    let profit_factor = if gross_loss > 0.0 {
        gross_profit / gross_loss
    } else if gross_profit > 0.0 {
        99.0
    } else {
        0.0
    };
    let payoff = if losses.is_empty() && wins.is_empty() {
        0.0
    } else if losses.is_empty() {
        99.0
    } else if wins.is_empty() {
        0.0
    } else {
        (gross_profit / wins.len() as f64) / (gross_loss / losses.len() as f64)
    };
    let win_rate = if closures.is_empty() {
        0.0
    } else {
        wins.len() as f64 / closures.len() as f64 * 100.0
    };
    let long_count = signals
        .iter()
        .filter(|s| s.side == "buy" && matches!(s.action.as_str(), "open" | "add" | "reverse"))
        .count();
    let short_count = signals
        .iter()
        .filter(|s| s.side == "sell" && matches!(s.action.as_str(), "open" | "add" | "reverse"))
        .count();
    let avg_trade_pct = if closures.is_empty() {
        0.0
    } else {
        closures.iter().map(|s| s.realized_pnl_pct).sum::<f64>() / closures.len() as f64
    };
    let avg_bars = if closed_bars.is_empty() {
        0.0
    } else {
        closed_bars.iter().map(|&b| b as f64).sum::<f64>() / closed_bars.len() as f64
    };
    let exposure_pct = if traded_bars > 0 {
        exposure_bars as f64 / traded_bars as f64 * 100.0
    } else {
        0.0
    };
    let calmar = if max_dd_pct > 0.0 {
        cagr * 100.0 / max_dd_pct
    } else {
        0.0
    };
    let buy_hold_last = last_in_window_bar.map(|b| b.close).unwrap_or(first_close);
    let kpis = serde_json::json!({
        "NET_PROFIT": net_profit,
        "RETURN_PCT": net_profit_pct,
        "BUY_HOLD_RETURN_PCT": if first_close > 0.0 { (buy_hold_last / first_close - 1.0) * 100.0 } else { 0.0 },
        "CAGR": cagr * 100.0,
        "CALMAR": calmar,
        "MAX_DRAWDOWN_PCT": max_dd_pct,
        "MAX_DRAWDOWN_MONEY": max_dd_money,
        "MAX_DRAWDOWN_DAYS": max_dd_days,
        "SHARPE": sharpe,
        "SORTINO": sortino,
        "PROFIT_FACTOR": profit_factor,
        "PAYOFF": payoff,
        "WIN_RATE": win_rate,
        "TRADE_COUNT": closures.len(),
        "SIGNAL_COUNT": signals.len(),
        "LONG_COUNT": long_count,
        "SHORT_COUNT": short_count,
        "AVG_TRADE_PCT": avg_trade_pct,
        "AVG_BARS": avg_bars,
        "EXPOSURE_PCT": exposure_pct,
    });

    let equity_points = downsample_equity_minmax(&raw_equity, 1500);

    let monthly_returns: Vec<Value> = monthly
        .iter()
        .map(|(month, (start, end))| {
            let pct = if *start > 0.0 {
                (end / start - 1.0) * 100.0
            } else {
                0.0
            };
            serde_json::json!({"month": month, "return_pct": pct})
        })
        .collect();

    let bins: [(f64, f64); 9] = [
        (f64::NEG_INFINITY, -5.0),
        (-5.0, -2.0),
        (-2.0, -1.0),
        (-1.0, 0.0),
        (0.0, 1.0),
        (1.0, 2.0),
        (2.0, 5.0),
        (5.0, 10.0),
        (10.0, f64::INFINITY),
    ];
    let pnl_histogram: Vec<Value> = bins
        .iter()
        .map(|(from, to)| {
            let count = closures
                .iter()
                .filter(|s| s.realized_pnl_pct >= *from && s.realized_pnl_pct < *to)
                .count();
            serde_json::json!({"from_pct": if from.is_finite() { *from } else { -100.0 }, "to_pct": if to.is_finite() { *to } else { 100.0 }, "count": count})
        })
        .collect();

    let all_marker_count = events.iter().filter(|e| e.is_marker).count();
    let markers_truncated = all_marker_count > 2000;
    let markers: Vec<Value> = events
        .iter()
        .filter(|e| e.is_marker)
        .take(2000)
        .map(|e| {
            serde_json::json!({
                "ordinal": e.ordinal,
                "time": e.time.to_rfc3339_opts(chrono::SecondsFormat::Secs, true),
                "kind": e.kind,
                "side": e.side,
                "trade_ordinal": e.trade_ordinal,
                "price": e.price,
                "stop_loss": e.stop_loss,
                "take_profit": e.take_profit,
                "qty": e.qty,
                "message": e.message,
            })
        })
        .collect();

    let last_bar_ts = last_in_window_bar
        .map(|b| b.ts())
        .unwrap_or(req.date_to.timestamp());
    let from_ts = req.date_from.timestamp();
    let to_ts = req.date_to.timestamp();
    let mut wave_segments: Vec<Value> = Vec::new();
    let mut wave_segments_truncated = false;
    for tracker in node_trackers {
        let (segs, trunc) = tracker.finish(last_bar_ts, from_ts, to_ts, 2000);
        wave_segments_truncated |= trunc;
        wave_segments.extend(segs);
    }
    let (strat_segs, strat_trunc) = strategy_tracker.finish(last_bar_ts, from_ts, to_ts, 2000);
    wave_segments_truncated |= strat_trunc;
    wave_segments.extend(strat_segs);
    if wave_segments.len() > 2000 {
        wave_segments_truncated = true;
        wave_segments = wave_segments.split_off(wave_segments.len() - 2000);
    }
    for (idx, seg) in wave_segments.iter_mut().enumerate() {
        if let Value::Object(m) = seg {
            if !m.contains_key("ordinal") {
                m.insert("ordinal".to_string(), serde_json::json!(idx as i64 + 1));
            }
        }
    }
    let (drawings, drawings_truncated) = drawings_collector.finish(from_ts, to_ts, 2000);

    on_progress(total_bars, total_bars, "done")?;

    let mut resolved_deps = program.resolved_deps.clone();
    resolved_deps.insert(
        "timeframe".to_string(),
        Value::String(program.base_tf.clone()),
    );
    if !req.instrument.is_empty() {
        resolved_deps.insert("instrument".to_string(), req.instrument.to_lua_json());
    }
    if let Some(cal) = &program.calendar {
        resolved_deps.insert(
            "calendar".to_string(),
            serde_json::json!({
                "exchange": cal.code,
                "timezone": cal.tz.name(),
                "is_24_7": cal.is_24_7,
            }),
        );
    }

    let trade_count = closures.len();
    Ok(BacktestOutcome {
        kpis,
        equity: Value::Array(equity_points),
        monthly_returns: Value::Array(monthly_returns),
        pnl_histogram: Value::Array(pnl_histogram),
        markers: Value::Array(markers),
        markers_truncated,
        wave_segments: Value::Array(wave_segments),
        wave_segments_truncated,
        drawings: Value::Array(drawings),
        drawings_truncated,
        trade_count,
        net_profit_pct,
        max_drawdown_pct: max_dd_pct,
        sharpe,
        signals,
        events,
        resolved_deps: Value::Object(resolved_deps),
    })
}

fn load_daily_htf_if_needed(
    handle: &Handle,
    pool: &PgPool,
    symbol_id: Uuid,
    from_ref: DateTime<Utc>,
    to_ref: DateTime<Utc>,
    extra_bars: usize,
    program: &mut Program,
    calendar: Option<&crate::calendar::ExchangeCalendar>,
) -> Result<(), String> {
    let Some((bars_needed, days_needed)) = program.needs_daily_htf() else {
        return Ok(());
    };
    let want_bars = bars_needed.saturating_add(extra_bars);
    let cal_lookback = match calendar {
        Some(cal) => cal.warmup_lookback(from_ref, want_bars, 86_400),
        None => warmup_calendar_lookback(want_bars, 86_400),
    };
    let lookback = if days_needed > 0 {
        cal_lookback.max(Duration::days(days_needed as i64 + 1))
    } else {
        cal_lookback
    };
    let daily = handle.block_on(load_quotes(
        pool,
        symbol_id,
        "1D",
        from_ref - lookback,
        to_ref + Duration::days(1),
        calendar,
    ))?;
    if !daily.is_empty() {
        program.set_external_daily_bars(daily);
    }
    Ok(())
}

#[allow(clippy::too_many_arguments)]
pub fn execute_backtest_blocking(
    handle: &Handle,
    pool: &PgPool,
    redis_url: &str,
    run_id: Option<Uuid>,
    resolver: ArtifactResolver,
    req: &BacktestRequest,
    source: &str,
    cancel: Arc<AtomicBool>,
) -> Result<BacktestOutcome, String> {
    let (symbol_id, db_spec) = handle.block_on(crate::db::resolve_symbol_spec(
        pool,
        &req.symbol,
        req.exchange.as_deref(),
    ))?;
    let mut effective_req = req.clone();
    if effective_req.instrument.is_empty() {
        effective_req.instrument = db_spec;
    }
    let calendar = handle.block_on(load_exchange_calendar(
        pool,
        &effective_req.instrument.exchange,
    ))?;
    let mut program = Program::build_strategy_with_options(
        resolver,
        STRATEGY_BASE_TIMEFRAME,
        effective_req.timeframe.as_deref(),
        source,
        effective_req.params.clone(),
        effective_req.indicator_params.clone(),
        effective_req.instrument.clone(),
        effective_req.warmup_bars.unwrap_or(0),
        effective_req.context_bars.clone(),
        DEFAULT_PER_BAR_TIMEOUT_MS,
        DEFAULT_BACKTEST_BASE_TIMEOUT_MS,
    )?;
    program.set_calendar(calendar.clone());
    load_daily_htf_if_needed(
        handle,
        pool,
        symbol_id,
        effective_req.date_from,
        effective_req.date_to,
        0,
        &mut program,
        calendar.as_ref(),
    )?;
    let step = program.base_step_secs;
    let timeframe = program.base_tf.clone();
    let replay_bars = program.recommended_replay_bars(STATEFUL_REPLAY_BARS);
    let pre_bars = program
        .required_base_pre_bars()
        .max(program.warmup_bars.saturating_add(replay_bars));
    let pre_days = program.required_base_pre_days();
    let bars = handle.block_on(load_quotes_with_warmup_days(
        pool,
        symbol_id,
        &timeframe,
        effective_req.date_from,
        effective_req.date_to,
        pre_bars,
        pre_days,
        calendar.as_ref(),
    ))?;
    program
        .deadline
        .set_total_budget(compute_backtest_budget_ms(
            bars.len(),
            DEFAULT_BACKTEST_BASE_TIMEOUT_MS,
            DEFAULT_BACKTEST_MS_PER_1K_BARS,
            DEFAULT_BACKTEST_MAX_TIMEOUT_MS,
        ));
    let deadline_handle = program.deadline.clone();
    let mut progress_conn = None;
    run_backtest_bars(
        &mut program,
        &bars,
        &effective_req,
        step,
        |completed, total, stage| {
            if stage != "done"
                && (cancel.load(Ordering::SeqCst) || check_cancel(handle, redis_url, run_id))
            {
                deadline_handle.cancel();
                return Err("cancelled".to_string());
            }
            publish_progress(handle, &mut progress_conn, run_id, completed, total, stage);
            Ok(())
        },
    )
}

fn equity_at(position: &Option<OpenPosition>, price: f64, cash: f64, price_unit_value: f64) -> f64 {
    match position {
        Some(p) if p.qty > 0.0 => {
            cash + (price - p.avg_price) * p.qty * price_unit_value * side_sign(&p.side)
        }
        _ => cash,
    }
}

#[derive(Clone, Debug, Deserialize)]
pub struct SmokeRequest {
    pub source: String,
    #[serde(default)]
    pub drafts: HashMap<String, String>,
    #[serde(default)]
    pub symbol: Option<String>,
    #[serde(default)]
    pub exchange: Option<String>,
    #[serde(default)]
    pub timeframe: Option<String>,
    #[serde(default)]
    pub bars: Option<usize>,
    #[serde(default)]
    pub params: Map<String, Value>,
    #[serde(default)]
    pub indicator_params: Map<String, Value>,
    #[serde(default)]
    pub date_to: Option<DateTime<Utc>>,
}

pub fn run_smoke_blocking(
    handle: &Handle,
    pool: &PgPool,
    resolver: ArtifactResolver,
    req: &SmokeRequest,
) -> Value {
    let limit_bars = req.bars.unwrap_or(500).clamp(50, 5000);
    let run = || -> Result<Value, String> {
        let symbol = req.symbol.clone().unwrap_or_else(|| "BTCUSDT".to_string());
        let (symbol_id, spec) = handle.block_on(crate::db::resolve_symbol_spec(
            pool,
            &symbol,
            req.exchange.as_deref(),
        ))?;
        let calendar = handle.block_on(load_exchange_calendar(pool, &spec.exchange))?;
        let mut program = Program::build_strategy_with_options(
            resolver.clone(),
            STRATEGY_BASE_TIMEFRAME,
            req.timeframe.as_deref(),
            &req.source,
            req.params.clone(),
            req.indicator_params.clone(),
            spec,
            0,
            HashMap::new(),
            DEFAULT_PER_BAR_TIMEOUT_MS,
            5000,
        )?;
        program.set_calendar(calendar.clone());
        let date_to = req.date_to.unwrap_or_else(Utc::now);
        load_daily_htf_if_needed(
            handle,
            pool,
            symbol_id,
            date_to,
            date_to,
            10,
            &mut program,
            calendar.as_ref(),
        )?;
        let warmup = program.warmup_bars;
        let step = program.base_step_secs;
        let timeframe = program.base_tf.clone();
        let needed = program.required_base_pre_bars().max(warmup) + limit_bars + 2;
        let cal_lookback = match &calendar {
            Some(cal) => cal.warmup_lookback(date_to, needed + 5, step),
            None => warmup_calendar_lookback(needed + 5, step),
        };
        let pre_days = program.required_base_pre_days();
        let lookback = if pre_days > 0 {
            cal_lookback.max(Duration::days(pre_days as i64 + 1))
        } else {
            cal_lookback
        };
        let from = date_to - lookback;
        let mut bars = handle.block_on(load_quotes(
            pool,
            symbol_id,
            &timeframe,
            from,
            date_to + Duration::seconds(step),
            calendar.as_ref(),
        ))?;
        if bars.len() > needed {
            bars = bars.split_off(bars.len() - needed);
        }
        if bars.is_empty() {
            return Err(format!("нет котировок для {symbol}"));
        }
        annotate_with_calendar(&mut bars, step, calendar.as_ref(), false);
        program.prepare_htf(&bars);
        program
            .deadline
            .set_total_budget(compute_backtest_budget_ms(bars.len(), 5_000, 200, 20_000));
        let mut trade_actions = 0usize;
        let mut errors: Vec<String> = Vec::new();
        let mut bars_processed = 0usize;
        let mut last_actions = Vec::new();
        for (idx, bar) in bars.iter().enumerate() {
            program.deadline.reset_bar();
            program.update_indicators(bar)?;
            if idx >= warmup.min(bars.len().saturating_sub(10)) {
                let pos = if trade_actions > 0 {
                    Some(
                        serde_json::json!({"side": "long", "qty": 1.0, "entry_price": bar.open, "bars": 1}),
                    )
                } else {
                    None
                };
                let out = program.call_on_bar(bar, pos)?;
                if !out.is_empty() {
                    trade_actions += out.len();
                    last_actions = out;
                }
                bars_processed += 1;
            }
        }
        if bars_processed == 0 {
            errors.push("недостаточно баров для прогрева индикаторов".to_string());
        }
        Ok(serde_json::json!({
            "ok": true,
            "warmup_bars": warmup,
            "bars_loaded": bars.len(),
            "bars_processed": bars_processed,
            "signal_actions": trade_actions,
            "trades_count": 0,
            "last_actions": last_actions,
            "indicators": program.manifest,
            "resolved_deps": program.resolved_deps,
            "last_values": program.last_values(),
            "warnings": errors,
        }))
    };
    match run() {
        Ok(v) => v,
        Err(e) => serde_json::json!({
            "ok": false,
            "error": e,
            "warnings": [],
        }),
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct LiveTick {
    pub datetime: DateTime<Utc>,
    pub open: f64,
    pub high: f64,
    pub low: f64,
    pub close: f64,
    pub volume: f64,
    #[serde(default)]
    pub closed: bool,
}

impl LiveTick {
    fn to_bar(&self) -> Bar {
        Bar::new(
            self.datetime,
            self.open,
            self.high,
            self.low,
            self.close,
            self.volume,
        )
    }
}

#[derive(Clone, Debug, Deserialize)]
pub struct LiveRequest {
    pub version_hash: String,
    #[serde(default)]
    pub source: Option<String>,
    pub symbol: String,
    #[serde(default)]
    pub exchange: Option<String>,
    #[serde(default)]
    pub timeframe: Option<String>,
    #[serde(default)]
    pub params: Map<String, Value>,
    #[serde(default)]
    pub indicator_params: Map<String, Value>,
    #[serde(default)]
    pub position: Option<Value>,
    #[serde(default)]
    pub bar_time: Option<DateTime<Utc>>,
    #[serde(default)]
    pub now: Option<DateTime<Utc>>,
    /// The streamer's current tick snapshot. When absent the runtime reads
    /// `live:open:{symbol}` from Redis.
    #[serde(default, alias = "bar")]
    pub tick: Option<LiveTick>,
    /// Persisted strategy state from previous live evaluations (matches
    /// trading_helper's StateManager).
    #[serde(default)]
    pub saved_state: Option<Value>,
    /// Last bar timestamp already processed into `saved_state`.
    #[serde(default)]
    pub last_bar_ts: Option<DateTime<Utc>>,
}

#[cfg(test)]
pub fn run_live_bars(
    program: &mut Program,
    bars: &[Bar],
    position: Option<Value>,
) -> Result<Vec<Value>, String> {
    run_live_bars_with_state(program, bars, position, None, None)
}

pub fn run_live_bars_with_state(
    program: &mut Program,
    bars: &[Bar],
    position: Option<Value>,
    saved_state: Option<&Value>,
    last_bar_ts: Option<i64>,
) -> Result<Vec<Value>, String> {
    if bars.is_empty() {
        return Ok(Vec::new());
    }
    let warmup = program.warmup_bars;
    program.prepare_htf(bars);
    let mut restored = false;
    if let Some(saved) = saved_state {
        if saved.is_object() {
            program.restore_state(saved)?;
            restored = true;
        }
    }
    let last_idx = bars.len() - 1;
    let mut actions = Vec::new();
    for (idx, bar) in bars.iter().enumerate() {
        program.deadline.reset_bar();
        program.update_indicators(bar)?;
        let is_last = idx == last_idx;
        if restored {
            let is_new = last_bar_ts.map(|t| bar.ts() > t).unwrap_or(false);
            if !is_last && !is_new {
                continue;
            }
        }
        if idx >= warmup || is_last {
            let pos_arg = if is_last { position.clone() } else { None };
            let out = program.call_on_bar(bar, pos_arg)?;
            if is_last {
                actions = out
                    .into_iter()
                    .filter(|a| !matches!(sval(a, "action", "").as_str(), "emit_wave" | "draw"))
                    .collect();
            }
        }
    }
    Ok(actions)
}

pub fn evaluate_live_blocking(
    handle: &Handle,
    pool: &PgPool,
    redis_url: &str,
    resolver: ArtifactResolver,
    source: &str,
    req: &LiveRequest,
) -> Result<Value, String> {
    let (symbol_id, spec) = handle.block_on(crate::db::resolve_symbol_spec(
        pool,
        &req.symbol,
        req.exchange.as_deref(),
    ))?;
    let calendar = handle.block_on(load_exchange_calendar(pool, &spec.exchange))?;
    let mut program = Program::build_strategy_with_options(
        resolver,
        STRATEGY_BASE_TIMEFRAME,
        req.timeframe.as_deref(),
        source,
        req.params.clone(),
        req.indicator_params.clone(),
        spec,
        0,
        HashMap::new(),
        DEFAULT_PER_BAR_TIMEOUT_MS,
        15_000,
    )?;
    program.set_calendar(calendar.clone());
    let step = program.base_step_secs;
    let timeframe = program.base_tf.clone();
    let now = req.now.unwrap_or_else(Utc::now);
    let tick_bar = match req.tick.as_ref() {
        Some(tick) => Some(tick.to_bar()),
        None if !redis_url.is_empty() => handle
            .block_on(load_live_open(redis_url, &req.symbol))
            .ok()
            .flatten(),
        None => None,
    };
    let target_start = if let Some(tick) = tick_bar.as_ref() {
        bucket_ts(tick.ts(), step)
    } else if let Some(bar_time) = req.bar_time {
        bucket_ts(bar_time.timestamp(), step)
    } else {
        bucket_ts(now.timestamp(), step)
    };
    let target_dt = DateTime::<Utc>::from_timestamp(target_start, 0).unwrap_or(now);
    let target_end = target_start + step;
    load_daily_htf_if_needed(
        handle,
        pool,
        symbol_id,
        target_dt,
        target_dt,
        5,
        &mut program,
        calendar.as_ref(),
    )?;
    let warmup = program.warmup_bars;
    let replay_bars = program
        .required_base_pre_bars()
        .max(warmup.saturating_add(program.recommended_replay_bars(STATEFUL_REPLAY_BARS)))
        .max(400);
    let cal_lookback = match &calendar {
        Some(cal) => cal.warmup_lookback(target_dt, replay_bars, step),
        None => warmup_calendar_lookback(replay_bars, step),
    };
    let pre_days = program.required_base_pre_days();
    let lookback = if pre_days > 0 {
        cal_lookback.max(Duration::days(pre_days as i64 + 1))
    } else {
        cal_lookback
    };
    let from = target_dt - lookback;
    let to = target_dt + Duration::seconds(step);
    let mut bars = handle.block_on(load_quotes(
        pool,
        symbol_id,
        &timeframe,
        from,
        to,
        calendar.as_ref(),
    ))?;
    if step == 60 {
        if !redis_url.is_empty() {
            let _ = handle.block_on(async {
                append_live_redis_bars(redis_url, &req.symbol, &mut bars, "1min").await
            });
        }
        bars.retain(|b| b.ts() < target_end);
        if let Some(tick) = tick_bar.clone() {
            let tick_start = bucket_ts(tick.ts(), step);
            bars.retain(|b| bucket_ts(b.ts(), step) != tick_start);
            bars.push(tick);
        }
    } else {
        // Legacy sources keep their coarser base frame: rebuild the trailing
        // buckets from 1-minute history (DB plus streamer Redis bars) and the
        // live tick, so the forming higher-timeframe bar reacts to the tick.
        let tail_start = target_start.saturating_sub(step * 2);
        let tail_from = DateTime::<Utc>::from_timestamp(tail_start, 0).unwrap_or(target_dt);
        let mut tail_1m = handle.block_on(load_quotes(
            pool,
            symbol_id,
            STRATEGY_BASE_TIMEFRAME,
            tail_from,
            to,
            calendar.as_ref(),
        ))?;
        if !redis_url.is_empty() {
            let _ = handle.block_on(async {
                append_live_redis_bars(redis_url, &req.symbol, &mut tail_1m, "1min").await
            });
        }
        if let Some(tick) = tick_bar.clone() {
            let tick_start = bucket_ts(tick.ts(), 60);
            tail_1m.retain(|b| b.ts() < tick_start);
            tail_1m.push(tick);
            tail_1m.sort_by_key(|b| b.datetime);
        }
        let tail_bars: Vec<Bar> = aggregate_bars_with_calendar(&tail_1m, step, calendar.as_ref())
            .into_iter()
            .map(|(b, _)| b)
            .collect();
        bars.retain(|b| b.ts() < bucket_ts(tail_start, step));
        bars.extend(tail_bars.into_iter().filter(|b| b.ts() < target_end));
    }
    bars.sort_by_key(|b| b.datetime);
    bars.retain(|b| b.ts() < target_end);
    let max_keep = replay_bars.saturating_add(32);
    if bars.len() > max_keep {
        bars = bars.split_off(bars.len() - max_keep);
    }
    if bars.is_empty() {
        return Err(format!("нет котировок для {}", req.symbol));
    }
    annotate_with_calendar(&mut bars, step, calendar.as_ref(), true);
    program
        .deadline
        .set_total_budget(compute_backtest_budget_ms(bars.len(), 15_000, 200, 45_000));
    let actions = run_live_bars_with_state(
        &mut program,
        &bars,
        req.position.clone(),
        req.saved_state.as_ref(),
        req.last_bar_ts.map(|t| t.timestamp()),
    )?;
    let exported_state = program.export_state();
    let last_bar = bars
        .last()
        .cloned()
        .unwrap_or_else(|| Bar::new(target_dt, 0.0, 0.0, 0.0, 0.0, 0.0));
    let tick_datetime = tick_bar.as_ref().map(|b| {
        b.datetime
            .to_rfc3339_opts(chrono::SecondsFormat::Secs, true)
    });
    Ok(serde_json::json!({
        "ok": true,
        "bar": {
            "datetime": last_bar.datetime.to_rfc3339_opts(chrono::SecondsFormat::Secs, true),
            "open": last_bar.open, "high": last_bar.high, "low": last_bar.low,
            "close": last_bar.close, "volume": last_bar.volume,
        },
        "tick_datetime": tick_datetime,
        "actions": actions,
        "state": exported_state,
        "warmup_bars": warmup,
        "indicators": program.manifest,
        "resolved_deps": program.resolved_deps,
        "last_values": program.last_values(),
    }))
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct SeriesIndicatorRequest {
    pub instance_id: String,
    pub code: String,
    #[serde(default)]
    pub params: Map<String, Value>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct SeriesRequest {
    pub symbol: String,
    #[serde(default)]
    pub exchange: Option<String>,
    pub interval: String,
    pub date_from: DateTime<Utc>,
    pub date_to: DateTime<Utc>,
    pub indicators: Vec<SeriesIndicatorRequest>,
}

pub fn compute_series_blocking(
    handle: &Handle,
    pool: &PgPool,
    redis_url: &str,
    resolver: ArtifactResolver,
    req: &SeriesRequest,
) -> Result<Value, String> {
    if req.indicators.is_empty() {
        return Err("нужен хотя бы один индикатор".to_string());
    }
    if req.indicators.len() > 20 {
        return Err("не больше 20 индикаторов за запрос".to_string());
    }
    let step = timeframe_step_secs(&req.interval)?;
    let cache_key = {
        let raw = serde_json::to_vec(&serde_json::json!({
            "symbol": req.symbol, "exchange": req.exchange, "interval": req.interval,
            "from": req.date_from, "to": req.date_to, "items": req.indicators,
        }))
        .unwrap_or_default();
        let mut hasher = Sha256::new();
        hasher.update(&raw);
        format!("backtestthis:ind:cache:{}", hex::encode(hasher.finalize()))
    };
    if !redis_url.is_empty() {
        let cached: Option<String> = handle.block_on(async {
            if let Ok(client) = redis::Client::open(redis_url) {
                if let Ok(mut conn) = client.get_multiplexed_tokio_connection().await {
                    return conn.get(&cache_key).await.ok();
                }
            }
            None
        });
        if let Some(s) = cached {
            if let Ok(Value::Object(mut map)) = serde_json::from_str::<Value>(&s) {
                map.insert("cached".to_string(), Value::Bool(true));
                return Ok(Value::Object(map));
            }
        }
    }
    let mut roots_spec = Vec::new();
    let mut metadata = Vec::new();
    for item in &req.indicators {
        let art = resolver.resolve(&item.code)?;
        roots_spec.push(RootSpec {
            reference: item.code.clone(),
            params: item.params.clone(),
            timeframe: None,
        });
        metadata.push((item, art));
    }
    let mut program = Program::build_indicators(
        resolver,
        &req.interval,
        roots_spec,
        DEFAULT_PER_BAR_TIMEOUT_MS,
        15_000,
    )?;
    let (symbol_id, exchange) = handle.block_on(crate::db::resolve_symbol(
        pool,
        &req.symbol,
        req.exchange.as_deref(),
    ))?;
    let calendar = handle.block_on(load_exchange_calendar(pool, &exchange))?;
    program.set_calendar(calendar.clone());
    let warmup = program.warmup_bars.max(1);
    let lookback = match &calendar {
        Some(cal) => cal.warmup_lookback(req.date_from, warmup + 2, step),
        None => warmup_calendar_lookback(warmup + 2, step),
    };
    let from = req.date_from - lookback;
    let to = req.date_to + Duration::seconds(step);
    let bars = handle.block_on(load_quotes(
        pool,
        symbol_id,
        &req.interval,
        from,
        to,
        calendar.as_ref(),
    ))?;
    if bars.is_empty() {
        return Err("нет котировок за выбранный период".to_string());
    }
    program.prepare_htf(&bars);
    program
        .deadline
        .set_total_budget(compute_backtest_budget_ms(bars.len(), 15_000, 150, 60_000));
    let root_indices = program.roots.clone();
    let mut points: Vec<Vec<Value>> = vec![Vec::new(); root_indices.len()];
    let mut trackers: Vec<SegmentTracker> =
        root_indices.iter().map(|_| SegmentTracker::new()).collect();
    let mut drawing_collectors: Vec<DrawingCollector> = root_indices
        .iter()
        .map(|_| DrawingCollector::new())
        .collect();
    let out_keys: Vec<Vec<String>> = root_indices
        .iter()
        .map(|idx| program.node_output_keys(*idx))
        .collect();
    for bar in &bars {
        program.deadline.reset_bar();
        program.update_indicators(bar)?;
        for (ri, node_idx) in root_indices.iter().enumerate() {
            let raw = program.node_last_value(*node_idx);
            trackers[ri].observe(bar.ts(), &raw);
            drawing_collectors[ri].observe_indicator_output(bar.ts(), &raw);
            if bar.datetime < req.date_from || bar.datetime > req.date_to {
                continue;
            }
            let dt = bar
                .datetime
                .to_rfc3339_opts(chrono::SecondsFormat::Secs, true);
            let mut values = Map::new();
            let keys = &out_keys[ri];
            if let Value::Object(m) = &raw {
                for key in keys {
                    values.insert(key.clone(), m.get(key).cloned().unwrap_or(Value::Null));
                }
            } else {
                let key = keys.first().cloned().unwrap_or_else(|| "value".to_string());
                values.insert(key, raw);
            }
            points[ri].push(serde_json::json!({"datetime": dt, "values": Value::Object(values)}));
        }
    }
    let last_bar_ts = bars
        .last()
        .map(|b| b.ts())
        .unwrap_or(req.date_to.timestamp());
    let from_ts = req.date_from.timestamp();
    let to_ts = req.date_to.timestamp();
    let segments: Vec<Vec<Value>> = trackers
        .into_iter()
        .map(|t| t.finish(last_bar_ts, from_ts, to_ts, 1000).0)
        .collect();
    let drawings_list: Vec<Vec<Value>> = drawing_collectors
        .into_iter()
        .map(|c| c.finish(from_ts, to_ts, 1000).0)
        .collect();
    let indicators: Vec<Value> = metadata
        .iter()
        .enumerate()
        .map(|(ri, (item, art))| {
            let keys = out_keys
                .get(ri)
                .cloned()
                .unwrap_or_else(|| vec!["value".to_string()]);
            let segs = segments.get(ri).cloned().unwrap_or_default();
            let draws = drawings_list.get(ri).cloned().unwrap_or_default();
            let mut obj = serde_json::json!({
                "instance_id": item.instance_id,
                "code": item.code,
                "kind": if art.is_native { "system" } else { "user" },
                "output_type": art.output_type,
                "scale": art.scale,
                "outputs": keys,
                "params": item.params,
                "points": points.get(ri).cloned().unwrap_or_default(),
            });
            if art.output_type == "segments" || !segs.is_empty() {
                if let Value::Object(ref mut m) = obj {
                    m.insert("segments".to_string(), Value::Array(segs));
                }
            }
            if !draws.is_empty() {
                if let Value::Object(ref mut m) = obj {
                    m.insert("drawings".to_string(), Value::Array(draws));
                }
            }
            obj
        })
        .collect();
    let response = serde_json::json!({
        "symbol": req.symbol,
        "exchange": req.exchange.clone().unwrap_or(exchange),
        "interval": req.interval,
        "indicators": indicators,
        "warnings": [],
        "cached": false,
        "computed_at": Utc::now().to_rfc3339_opts(chrono::SecondsFormat::Secs, true),
    });
    if !redis_url.is_empty() {
        let payload = response.to_string();
        let _ = handle.block_on(async {
            if let Ok(client) = redis::Client::open(redis_url) {
                if let Ok(mut conn) = client.get_multiplexed_tokio_connection().await {
                    let _: redis::RedisResult<()> = conn.set_ex(&cache_key, payload, 3600).await;
                }
            }
        });
    }
    Ok(response)
}

#[derive(Clone, Debug)]
struct SegPoint {
    ts: i64,
    price: f64,
}

#[derive(Clone, Debug)]
struct OpenSegment {
    side: String,
    armed_at: i64,
    p1: SegPoint,
    n1: SegPoint,
    p2: SegPoint,
    n2: SegPoint,
    wave_end_price: f64,
    neck_end_price: f64,
}

/// Tracks wave segments across bar updates for both explicit `segments` arrays
/// AND `trading_helper`-style `{ short_setup, long_setup, signals }` tables.
pub(crate) struct SegmentTracker {
    open: std::collections::BTreeMap<String, OpenSegment>,
    segments: Vec<Value>,
    by_ordinal: HashMap<i64, usize>,
    next_ordinal: i64,
}

impl SegmentTracker {
    pub(crate) fn new() -> Self {
        Self {
            open: std::collections::BTreeMap::new(),
            segments: Vec::new(),
            by_ordinal: HashMap::new(),
            next_ordinal: 1,
        }
    }

    pub(crate) fn observe(&mut self, bar_ts: i64, raw: &Value) {
        if let Value::Object(m) = raw {
            if let Some(Value::Array(arr)) = m.get("segments") {
                for seg in arr {
                    self.push_normalized(seg, bar_ts);
                }
            } else if m.contains_key("p1")
                && m.contains_key("n1")
                && m.contains_key("p2")
                && m.contains_key("n2")
            {
                self.push_normalized(raw, bar_ts);
            }
            self.observe_trading_helper_setups(bar_ts, m);
        } else if let Value::Array(arr) = raw {
            for seg in arr {
                if let Value::Object(m) = seg {
                    if m.contains_key("p1") && m.contains_key("n1") {
                        self.push_normalized(seg, bar_ts);
                    }
                }
            }
        }
    }

    fn observe_trading_helper_setups(&mut self, bar_ts: i64, map: &Map<String, Value>) {
        let has_setup_keys = map.contains_key("short_setup")
            || map.contains_key("long_setup")
            || map.contains_key("signals");
        if !has_setup_keys {
            return;
        }
        if let Some(Value::Array(signals)) = map.get("signals") {
            for signal in signals {
                let Some(sig) = signal.as_object() else {
                    continue;
                };
                let side = sig
                    .get("side")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_string();
                let (Some(p1), Some(n1), Some(p2), Some(n2)) = (
                    read_seg_point(sig.get("p1")),
                    read_seg_point(sig.get("n1")),
                    read_seg_point(sig.get("p2")),
                    read_seg_point(sig.get("n2")),
                ) else {
                    continue;
                };
                let armed_at = sig
                    .get("armed_ts")
                    .and_then(parse_ts_value)
                    .or_else(|| self.open.get(&side).map(|s| s.armed_at))
                    .unwrap_or(p1.ts);
                let wave = sig
                    .get("wave")
                    .and_then(Value::as_f64)
                    .or_else(|| self.open.get(&side).map(|s| s.wave_end_price))
                    .unwrap_or(p2.price);
                let neck = sig
                    .get("neck")
                    .and_then(Value::as_f64)
                    .or_else(|| self.open.get(&side).map(|s| s.neck_end_price))
                    .unwrap_or(n2.price);
                let trigger = sig.get("trigger_price").and_then(Value::as_f64);
                let seg = OpenSegment {
                    side: side.clone(),
                    armed_at,
                    p1,
                    n1,
                    p2,
                    n2,
                    wave_end_price: wave,
                    neck_end_price: neck,
                };
                self.open.remove(&side);
                self.finalize_open(seg, "triggered", bar_ts, trigger);
            }
        }
        for (key, side) in [("short_setup", "short"), ("long_setup", "long")] {
            let setup = map.get(key).and_then(Value::as_object);
            match setup {
                Some(setup) => {
                    let (Some(p1), Some(n1), Some(p2), Some(n2)) = (
                        read_seg_point(setup.get("p1")),
                        read_seg_point(setup.get("n1")),
                        read_seg_point(setup.get("p2")),
                        read_seg_point(setup.get("n2")),
                    ) else {
                        continue;
                    };
                    let line = setup
                        .get("line_price")
                        .or_else(|| setup.get("wave_price"))
                        .and_then(Value::as_f64)
                        .unwrap_or(p2.price);
                    let neck = setup
                        .get("neck_price")
                        .and_then(Value::as_f64)
                        .unwrap_or(n2.price);
                    match self.open.get_mut(side) {
                        Some(cur) if cur.p1.ts == p1.ts && cur.p2.ts == p2.ts => {
                            cur.wave_end_price = line;
                            cur.neck_end_price = neck;
                        }
                        Some(_) => {
                            if let Some(prev) = self.open.remove(side) {
                                self.finalize_open(prev, "expired", bar_ts, None);
                            }
                            self.open.insert(
                                side.to_string(),
                                OpenSegment {
                                    side: side.to_string(),
                                    armed_at: bar_ts,
                                    p1,
                                    n1,
                                    p2,
                                    n2,
                                    wave_end_price: line,
                                    neck_end_price: neck,
                                },
                            );
                        }
                        None => {
                            self.open.insert(
                                side.to_string(),
                                OpenSegment {
                                    side: side.to_string(),
                                    armed_at: bar_ts,
                                    p1,
                                    n1,
                                    p2,
                                    n2,
                                    wave_end_price: line,
                                    neck_end_price: neck,
                                },
                            );
                        }
                    }
                }
                None => {
                    if let Some(prev) = self.open.remove(side) {
                        self.finalize_open(prev, "expired", bar_ts, None);
                    }
                }
            }
        }
    }

    fn finalize_open(
        &mut self,
        seg: OpenSegment,
        status: &str,
        ended_at: i64,
        trigger_price: Option<f64>,
    ) {
        let ord = self.next_ordinal;
        self.next_ordinal += 1;
        let record = serde_json::json!({
            "ordinal": ord,
            "side": seg.side,
            "status": status,
            "armed_at": ts_to_iso(seg.armed_at),
            "ended_at": ts_to_iso(ended_at),
            "p1": {"time": ts_to_iso(seg.p1.ts), "price": seg.p1.price},
            "n1": {"time": ts_to_iso(seg.n1.ts), "price": seg.n1.price},
            "p2": {"time": ts_to_iso(seg.p2.ts), "price": seg.p2.price},
            "n2": {"time": ts_to_iso(seg.n2.ts), "price": seg.n2.price},
            "wave_end_price": seg.wave_end_price,
            "neck_end_price": seg.neck_end_price,
            "trigger_price": trigger_price,
        });
        let idx = self.segments.len();
        self.by_ordinal.insert(ord, idx);
        self.segments.push(record);
    }

    fn push_normalized(&mut self, seg: &Value, bar_ts: i64) {
        let Some(m) = seg.as_object() else {
            return;
        };
        let mut norm = m.clone();
        for key in ["p1", "n1", "p2", "n2"] {
            if let Some(pt) = read_seg_point(m.get(key)) {
                norm.insert(
                    key.to_string(),
                    serde_json::json!({"time": ts_to_iso(pt.ts), "price": pt.price}),
                );
            }
        }
        if let Some(ts) = m
            .get("armed_at")
            .or_else(|| m.get("armed_ts"))
            .and_then(parse_ts_value)
        {
            norm.insert("armed_at".to_string(), Value::String(ts_to_iso(ts)));
        }
        if let Some(ts) = m
            .get("ended_at")
            .or_else(|| m.get("ended_ts"))
            .and_then(parse_ts_value)
        {
            norm.insert("ended_at".to_string(), Value::String(ts_to_iso(ts)));
        } else if !norm.contains_key("ended_at") {
            norm.insert("ended_at".to_string(), Value::String(ts_to_iso(bar_ts)));
        }
        let val = Value::Object(norm);
        if let Some(ord) = val.get("ordinal").and_then(|v| v.as_i64()) {
            if ord >= self.next_ordinal {
                self.next_ordinal = ord + 1;
            }
            if let Some(&idx) = self.by_ordinal.get(&ord) {
                self.segments[idx] = val;
                return;
            }
            let idx = self.segments.len();
            self.by_ordinal.insert(ord, idx);
            self.segments.push(val);
        } else if self.segments.last() != Some(&val) {
            self.segments.push(val);
        }
    }

    pub(crate) fn finish(
        mut self,
        last_ts: i64,
        from_ts: i64,
        to_ts: i64,
        max_segments: usize,
    ) -> (Vec<Value>, bool) {
        let remaining: Vec<OpenSegment> = std::mem::take(&mut self.open).into_values().collect();
        for seg in remaining {
            self.finalize_open(seg, "armed", last_ts, None);
        }
        let mut filtered: Vec<Value> = self
            .segments
            .into_iter()
            .filter(|seg| segment_overlaps(seg, from_ts, to_ts))
            .collect();
        let truncated = filtered.len() > max_segments;
        if truncated {
            filtered = filtered.split_off(filtered.len() - max_segments);
        }
        (filtered, truncated)
    }
}

/// Strategy-agnostic collector for typed graphical primitives (`line`, `box`,
/// `level`, `marker`) emitted either by `ctx:draw(...)` from strategies or in
/// `{ drawings = { ... } }` from custom indicators.
pub(crate) struct DrawingCollector {
    items: Vec<Value>,
    by_id: HashMap<String, usize>,
}

impl DrawingCollector {
    pub(crate) fn new() -> Self {
        Self {
            items: Vec::new(),
            by_id: HashMap::new(),
        }
    }

    pub(crate) fn observe_indicator_output(&mut self, bar_ts: i64, raw: &Value) {
        if let Value::Object(m) = raw {
            if let Some(Value::Array(arr)) = m.get("drawings") {
                for prim in arr {
                    self.observe_primitive(bar_ts, prim);
                }
            }
        }
    }

    pub(crate) fn observe_primitive(&mut self, bar_ts: i64, raw: &Value) {
        let Some(m) = raw.as_object() else {
            return;
        };
        let kind = m
            .get("kind")
            .and_then(Value::as_str)
            .map(|s| s.trim().to_ascii_lowercase())
            .unwrap_or_default();
        if !matches!(kind.as_str(), "line" | "box" | "level" | "marker") {
            return;
        }
        let mut norm = m.clone();
        norm.insert("kind".to_string(), Value::String(kind.clone()));
        for pt_key in ["from", "to"] {
            if let Some(pt) = read_seg_point(m.get(pt_key)) {
                norm.insert(
                    pt_key.to_string(),
                    serde_json::json!({"time": ts_to_iso(pt.ts), "price": pt.price}),
                );
            }
        }
        for ts_key in ["time", "from_time", "to_time"] {
            if let Some(ts) = m.get(ts_key).and_then(parse_ts_value) {
                norm.insert(ts_key.to_string(), Value::String(ts_to_iso(ts)));
            }
        }
        if kind == "marker" && !norm.contains_key("time") {
            norm.insert("time".to_string(), Value::String(ts_to_iso(bar_ts)));
        }
        if kind == "level" && !norm.contains_key("from_time") {
            norm.insert("from_time".to_string(), Value::String(ts_to_iso(bar_ts)));
        }
        let val = Value::Object(norm);
        if let Some(id) = val
            .get("id")
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|s| !s.is_empty())
        {
            if let Some(&idx) = self.by_id.get(id) {
                self.items[idx] = val;
                return;
            }
            let idx = self.items.len();
            self.by_id.insert(id.to_string(), idx);
            self.items.push(val);
        } else if self.items.last() != Some(&val) {
            self.items.push(val);
        }
    }

    pub(crate) fn finish(self, from_ts: i64, to_ts: i64, max_items: usize) -> (Vec<Value>, bool) {
        let mut filtered: Vec<Value> = self
            .items
            .into_iter()
            .filter(|prim| drawing_overlaps(prim, from_ts, to_ts))
            .collect();
        let truncated = filtered.len() > max_items;
        if truncated {
            filtered = filtered.split_off(filtered.len() - max_items);
        }
        (filtered, truncated)
    }
}

fn drawing_overlaps(prim: &Value, from_ts: i64, to_ts: i64) -> bool {
    let Some(m) = prim.as_object() else {
        return false;
    };
    let start = m
        .get("from")
        .and_then(|v| v.get("time"))
        .and_then(parse_ts_value)
        .or_else(|| m.get("from_time").and_then(parse_ts_value))
        .or_else(|| m.get("time").and_then(parse_ts_value));
    let end = m
        .get("to")
        .and_then(|v| v.get("time"))
        .and_then(parse_ts_value)
        .or_else(|| m.get("to_time").and_then(parse_ts_value))
        .or(start);
    match (start, end) {
        (Some(s), Some(e)) => e >= from_ts && s <= to_ts,
        _ => true,
    }
}

fn ts_to_iso(ts: i64) -> String {
    DateTime::<Utc>::from_timestamp(ts, 0)
        .map(|dt| dt.to_rfc3339_opts(chrono::SecondsFormat::Secs, true))
        .unwrap_or_default()
}

fn parse_ts_value(val: &Value) -> Option<i64> {
    match val {
        Value::Number(n) => {
            let v = n.as_i64().or_else(|| n.as_f64().map(|f| f as i64))?;
            // Normalize milliseconds to seconds when needed.
            Some(if v > 10_000_000_000 { v / 1000 } else { v })
        }
        Value::String(s) => DateTime::parse_from_rfc3339(s)
            .ok()
            .map(|dt| dt.timestamp())
            .or_else(|| s.trim().parse::<i64>().ok()),
        _ => None,
    }
}

fn read_seg_point(val: Option<&Value>) -> Option<SegPoint> {
    let obj = val?.as_object()?;
    let ts = obj
        .get("ts")
        .or_else(|| obj.get("ts_epoch"))
        .or_else(|| obj.get("time"))
        .and_then(parse_ts_value)?;
    let price = obj.get("price").and_then(Value::as_f64)?;
    if !price.is_finite() {
        return None;
    }
    Some(SegPoint { ts, price })
}

fn segment_overlaps(seg: &Value, from_ts: i64, to_ts: i64) -> bool {
    let Some(m) = seg.as_object() else {
        return false;
    };
    let start = m
        .get("p1")
        .and_then(|v| v.get("time"))
        .and_then(parse_ts_value)
        .or_else(|| m.get("armed_at").and_then(parse_ts_value));
    let end = m
        .get("ended_at")
        .and_then(parse_ts_value)
        .or_else(|| {
            m.get("n2")
                .and_then(|v| v.get("time"))
                .and_then(parse_ts_value)
        })
        .or(start);
    match (start, end) {
        (Some(s), Some(e)) => e >= from_ts && s <= to_ts,
        _ => true,
    }
}
