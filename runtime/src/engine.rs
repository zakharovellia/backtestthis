use crate::artifacts::ArtifactResolver;
use crate::db::{
    append_live_redis_bars, load_live_open, load_quotes, load_quotes_with_warmup,
    warmup_calendar_lookback,
};
use crate::lua_engine::{defaults_from_schema, Program, RootSpec};
use crate::model::{
    aggregate_bars, annotate_bars, annotate_live_tail, bucket_ts, timeframe_step_secs, Bar,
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

/// Minimum pre-window / live-replay trading bars fed into stateful strategies
/// (such as multi-swing wave patterns with 60-bar trend lookback + 4 swings +
/// up to 150-bar wait) so strategy-internal state is warmed up before live
/// evaluation or `date_from`.
pub const STATEFUL_REPLAY_BARS: usize = 350;

/// Every strategy runs on one-minute bars; higher-timeframe indicators
/// aggregate from them via `ctx.indicator(..., { timeframe = ... })`.
pub const STRATEGY_BASE_TIMEFRAME: &str = "1min";
pub const STRATEGY_BASE_STEP_SECS: i64 = 60;

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct BacktestRequest {
    pub version_hash: String,
    pub symbol: String,
    #[serde(default)]
    pub exchange: Option<String>,
    pub date_from: DateTime<Utc>,
    pub date_to: DateTime<Utc>,
    pub initial_capital: f64,
    pub position_size_pct: f64,
    #[serde(default)]
    pub commission_pct: f64,
    #[serde(default)]
    pub slippage_pct: f64,
    #[serde(default)]
    pub params: Map<String, Value>,
    /// Dashboard overrides for the strategy's indicators, keyed by indicator code.
    #[serde(default)]
    pub indicator_params: Map<String, Value>,
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct TradeRow {
    pub ordinal: i32,
    pub side: String,
    pub qty: f64,
    pub entry_time: DateTime<Utc>,
    pub entry_price: f64,
    pub entry_reason: String,
    pub exit_time: DateTime<Utc>,
    pub exit_price: f64,
    pub exit_reason: String,
    pub pnl_abs: f64,
    pub pnl_pct: f64,
    pub bars: i32,
    pub mae_pct: Option<f64>,
    pub mfe_pct: Option<f64>,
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
    pub wave_segments: Value,
    pub trades: Vec<TradeRow>,
    pub events: Vec<EventRow>,
    pub trade_count: usize,
    pub net_profit_pct: f64,
    pub max_drawdown_pct: f64,
    pub sharpe: f64,
    pub warmup_bars: usize,
    pub resolved_deps: Value,
}

#[derive(Clone)]
struct OpenPosition {
    ordinal: i32,
    side: String,
    qty: f64,
    entry_time: DateTime<Utc>,
    entry_price: f64,
    entry_reason: String,
    stop_loss: Option<f64>,
    take_profit: Option<f64>,
    entry_notional: f64,
    bars: i32,
    mae_pct: f64,
    mfe_pct: f64,
    entry_ts: i64,
}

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

fn apply_exit(
    pos: &mut OpenPosition,
    price: f64,
    time: DateTime<Utc>,
    reason: &str,
    commission_pct: f64,
    slippage_pct: f64,
    cash: &mut f64,
    trades: &mut Vec<TradeRow>,
    events: &mut Vec<EventRow>,
) {
    let slip = slippage_pct / 100.0;
    let exit_price = if pos.side == "long" {
        price * (1.0 - slip)
    } else {
        price * (1.0 + slip)
    };
    let gross = (exit_price - pos.entry_price) * pos.qty * side_sign(&pos.side);
    let exit_notional = exit_price * pos.qty;
    let fee = exit_notional * commission_pct / 100.0;
    *cash += gross - fee;
    let pnl_abs = (exit_price - pos.entry_price) * pos.qty * side_sign(&pos.side)
        - (pos.entry_notional + exit_notional) * commission_pct / 100.0;
    let pnl_pct = if pos.entry_notional > 0.0 {
        pnl_abs / pos.entry_notional * 100.0
    } else {
        0.0
    };
    trades.push(TradeRow {
        ordinal: pos.ordinal,
        side: pos.side.clone(),
        qty: pos.qty,
        entry_time: pos.entry_time,
        entry_price: pos.entry_price,
        entry_reason: pos.entry_reason.clone(),
        exit_time: time,
        exit_price,
        exit_reason: reason.to_string(),
        pnl_abs,
        pnl_pct,
        bars: pos.bars,
        mae_pct: Some(pos.mae_pct),
        mfe_pct: Some(pos.mfe_pct),
    });
    let kind = match reason {
        "STOP_LOSS" => "exit_sl",
        "TAKE_PROFIT" => "exit_tp",
        "SESSION_END" => "exit_timeout",
        _ => "exit_timeout",
    };
    if events.len() < 20_000 {
        events.push(EventRow {
            ordinal: events.len() as i32 + 1,
            time,
            kind: kind.to_string(),
            is_marker: true,
            side: pos.side.clone(),
            trade_ordinal: Some(pos.ordinal),
            price: Some(exit_price),
            stop_loss: pos.stop_loss,
            take_profit: pos.take_profit,
            qty: Some(pos.qty),
            message: reason.to_string(),
            payload: serde_json::json!({"pnl_pct": pnl_pct, "pnl_abs": pnl_abs}),
        });
    }
}

fn open_position(
    side: &str,
    price: f64,
    time: DateTime<Utc>,
    reason: &str,
    stop_loss: Option<f64>,
    take_profit: Option<f64>,
    equity: f64,
    position_size_pct: f64,
    commission_pct: f64,
    slippage_pct: f64,
    cash: &mut f64,
    ordinal: i32,
    events: &mut Vec<EventRow>,
    kind: &str,
) -> OpenPosition {
    let slip = slippage_pct / 100.0;
    let fill = if side == "long" {
        price * (1.0 + slip)
    } else {
        price * (1.0 - slip)
    };
    let notional = (equity * position_size_pct / 100.0).max(0.0);
    let qty = if fill > 0.0 { notional / fill } else { 0.0 };
    let fee = notional * commission_pct / 100.0;
    *cash -= fee;
    if events.len() < 20_000 {
        events.push(EventRow {
            ordinal: events.len() as i32 + 1,
            time,
            kind: kind.to_string(),
            is_marker: true,
            side: side.to_string(),
            trade_ordinal: Some(ordinal),
            price: Some(fill),
            stop_loss,
            take_profit,
            qty: Some(qty),
            message: reason.to_string(),
            payload: Value::Object(Map::new()),
        });
    }
    OpenPosition {
        ordinal,
        side: side.to_string(),
        qty,
        entry_time: time,
        entry_price: fill,
        entry_reason: reason.to_string(),
        stop_loss,
        take_profit,
        entry_notional: notional,
        bars: 0,
        mae_pct: 0.0,
        mfe_pct: 0.0,
        entry_ts: time.timestamp(),
    }
}

fn check_stops(
    pos: &mut OpenPosition,
    bar: &Bar,
    commission_pct: f64,
    slippage_pct: f64,
    cash: &mut f64,
    trades: &mut Vec<TradeRow>,
    events: &mut Vec<EventRow>,
) -> bool {
    if pos.qty <= 0.0 {
        return false;
    }
    let (high_move, low_move) = if pos.side == "long" {
        (
            (bar.high - pos.entry_price) / pos.entry_price * 100.0,
            (bar.low - pos.entry_price) / pos.entry_price * 100.0,
        )
    } else {
        (
            (pos.entry_price - bar.low) / pos.entry_price * 100.0,
            (pos.entry_price - bar.high) / pos.entry_price * 100.0,
        )
    };
    pos.mfe_pct = pos.mfe_pct.max(high_move);
    pos.mae_pct = pos.mae_pct.min(low_move);

    let sl_hit = pos
        .stop_loss
        .map(|sl| {
            if pos.side == "long" {
                bar.low <= sl
            } else {
                bar.high >= sl
            }
        })
        .unwrap_or(false);
    let tp_hit = pos
        .take_profit
        .map(|tp| {
            if pos.side == "long" {
                bar.high >= tp
            } else {
                bar.low <= tp
            }
        })
        .unwrap_or(false);
    if !sl_hit && !tp_hit {
        return false;
    }
    let exit_price;
    let reason;
    if sl_hit && tp_hit {
        let gap_tp = match pos.take_profit {
            Some(tp) => {
                if pos.side == "long" {
                    bar.open >= tp
                } else {
                    bar.open <= tp
                }
            }
            None => false,
        };
        if gap_tp {
            exit_price = pos.take_profit.unwrap();
            reason = "TAKE_PROFIT";
        } else {
            exit_price = pos.stop_loss.unwrap();
            reason = "STOP_LOSS";
        }
    } else if sl_hit {
        let sl = pos.stop_loss.unwrap();
        let gap = if pos.side == "long" {
            bar.open <= sl
        } else {
            bar.open >= sl
        };
        exit_price = if gap { bar.open } else { sl };
        reason = "STOP_LOSS";
    } else {
        let tp = pos.take_profit.unwrap();
        let gap = if pos.side == "long" {
            bar.open >= tp
        } else {
            bar.open <= tp
        };
        exit_price = if gap { bar.open } else { tp };
        reason = "TAKE_PROFIT";
    }
    apply_exit(
        pos,
        exit_price,
        bar.datetime,
        reason,
        commission_pct,
        slippage_pct,
        cash,
        trades,
        events,
    );
    true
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

fn try_fill_entry(action: &Value, bar: &Bar) -> Option<(f64, &'static str)> {
    let side = sval(action, "side", "long");
    let order_type = sval(action, "order_type", "market");
    let trigger = fnum(action, "price");
    match order_type.as_str() {
        "market" => Some((trigger.unwrap_or(bar.open), "entry_market")),
        "stop" => {
            let t = trigger?;
            if side == "long" && bar.high >= t {
                Some((bar.open.max(t), "entry_break"))
            } else if side == "short" && bar.low <= t {
                Some((bar.open.min(t), "entry_break"))
            } else {
                None
            }
        }
        "limit" => {
            let t = trigger?;
            if side == "long" && bar.low <= t {
                Some((bar.open.min(t), "entry_touch"))
            } else if side == "short" && bar.high >= t {
                Some((bar.open.max(t), "entry_touch"))
            } else {
                None
            }
        }
        _ => None,
    }
}

fn route_on_bar_actions(
    out: Vec<Value>,
    immediate_actions: &mut Vec<Value>,
    working_orders: &mut Vec<Value>,
    bar_ts: i64,
    tracker: &mut SegmentTracker,
) {
    let mut next_working: Vec<Value> = Vec::new();
    let mut replace_working = false;
    for action in out {
        let kind = sval(&action, "action", "");
        match kind.as_str() {
            "emit_wave" => {
                if let Some(seg) = action.get("segment") {
                    tracker.observe(bar_ts, seg);
                }
            }
            "cancel_orders" => {
                replace_working = true;
                next_working.clear();
            }
            "enter" => {
                let order_type = sval(&action, "order_type", "market");
                if order_type == "stop" || order_type == "limit" {
                    replace_working = true;
                    next_working.push(action);
                } else {
                    replace_working = true;
                    next_working.clear();
                    immediate_actions.push(action);
                }
            }
            _ => {
                immediate_actions.push(action);
            }
        }
    }
    if replace_working {
        *working_orders = next_working;
    }
}

#[allow(clippy::too_many_arguments)]
pub fn run_backtest_bars(
    program: &mut Program,
    bars: &[Bar],
    req: &BacktestRequest,
    step: i64,
    mut on_progress: impl FnMut(usize, usize, &str) -> Result<(), String>,
) -> Result<BacktestOutcome, String> {
    if bars.is_empty() {
        return Err(format!("нет котировок {}", req.symbol));
    }
    let warmup = program.warmup_bars;
    program.prepare_htf(bars);

    let total_bars = bars.len().max(1);
    let sample_stride = (total_bars / 1500).max(1);
    on_progress(0, total_bars, "running")?;

    let mut cash = req.initial_capital;
    let mut position: Option<OpenPosition> = None;
    let mut immediate_actions: Vec<Value> = Vec::new();
    let mut working_orders: Vec<Value> = Vec::new();
    let mut trades: Vec<TradeRow> = Vec::new();
    let mut events: Vec<EventRow> = Vec::new();
    let mut node_trackers: Vec<SegmentTracker> = (0..program.node_count())
        .map(|_| SegmentTracker::new())
        .collect();
    let mut strategy_tracker = SegmentTracker::new();
    let mut trade_ordinal = 0i32;
    let mut equity_points: Vec<Value> = Vec::new();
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
    let mut prev_equity = req.initial_capital;
    let mut ret_sum = 0.0;
    let mut ret_sq_sum = 0.0;
    let mut downside_sq_sum = 0.0;
    let mut ret_count = 0usize;
    let mut monthly: std::collections::BTreeMap<String, (f64, f64)> =
        std::collections::BTreeMap::new();
    let mut exposure_bars = 0usize;
    let mut traded_bars = 0usize;

    for (idx, bar) in bars.iter().enumerate() {
        if idx % 500 == 0 {
            on_progress(idx, total_bars, "running")?;
        }
        let in_window = bar.datetime >= req.date_from && bar.datetime <= req.date_to;

        // 1. Execute pending immediate actions and check working stop/limit orders.
        let actions = std::mem::take(&mut immediate_actions);
        for action in actions {
            let kind = sval(&action, "action", "");
            match kind.as_str() {
                "cancel_orders" => {
                    working_orders.clear();
                }
                "move_sl_be" => {
                    if let Some(pos) = position.as_mut() {
                        let buffer = fnum(&action, "buffer_pct").unwrap_or(0.0) / 100.0;
                        pos.stop_loss = Some(if pos.side == "long" {
                            pos.entry_price * (1.0 + buffer)
                        } else {
                            pos.entry_price * (1.0 - buffer)
                        });
                    }
                }
                "modify_sl_tp" => {
                    if let Some(pos) = position.as_mut() {
                        if let Some(sl) = fnum(&action, "stop_loss") {
                            pos.stop_loss = Some(sl);
                        }
                        if let Some(tp) = fnum(&action, "take_profit") {
                            pos.take_profit = Some(tp);
                        }
                    }
                }
                "exit" => {
                    if let Some(mut pos) = position.take() {
                        let price = fnum(&action, "price").unwrap_or(bar.open);
                        let reason = sval(&action, "reason", "EXIT");
                        apply_exit(
                            &mut pos,
                            price,
                            bar.datetime,
                            &reason,
                            req.commission_pct,
                            req.slippage_pct,
                            &mut cash,
                            &mut trades,
                            &mut events,
                        );
                    }
                }
                "enter" => {
                    if position.is_none() {
                        if let Some((price, fill_kind)) = try_fill_entry(&action, bar) {
                            let side = sval(&action, "side", "long");
                            trade_ordinal += 1;
                            let equity_now = equity_at(&position, bar.close, cash);
                            let pos = open_position(
                                &side,
                                price,
                                bar.datetime,
                                &sval(&action, "reason", "ENTRY"),
                                fnum(&action, "stop_loss"),
                                fnum(&action, "take_profit"),
                                equity_now,
                                req.position_size_pct,
                                req.commission_pct,
                                req.slippage_pct,
                                &mut cash,
                                trade_ordinal,
                                &mut events,
                                fill_kind,
                            );
                            if pos.qty > 0.0 {
                                position = Some(pos);
                                working_orders.clear();
                            } else {
                                trade_ordinal -= 1;
                            }
                        }
                    }
                }
                _ => {}
            }
        }

        if position.is_none() && !working_orders.is_empty() {
            let mut filled = false;
            for order in &working_orders {
                if let Some((price, fill_kind)) = try_fill_entry(order, bar) {
                    let side = sval(order, "side", "long");
                    trade_ordinal += 1;
                    let equity_now = equity_at(&position, bar.close, cash);
                    let pos = open_position(
                        &side,
                        price,
                        bar.datetime,
                        &sval(order, "reason", "ENTRY"),
                        fnum(order, "stop_loss"),
                        fnum(order, "take_profit"),
                        equity_now,
                        req.position_size_pct,
                        req.commission_pct,
                        req.slippage_pct,
                        &mut cash,
                        trade_ordinal,
                        &mut events,
                        fill_kind,
                    );
                    if pos.qty > 0.0 {
                        position = Some(pos);
                        filled = true;
                        break;
                    } else {
                        trade_ordinal -= 1;
                    }
                }
            }
            if filled {
                working_orders.clear();
            }
        } else if position.is_some() && !working_orders.is_empty() {
            working_orders.clear();
        }

        // 2. Stops and take-profits on this bar.
        let mut closed_by_stop = false;
        if let Some(pos) = position.as_mut() {
            closed_by_stop = check_stops(
                pos,
                bar,
                req.commission_pct,
                req.slippage_pct,
                &mut cash,
                &mut trades,
                &mut events,
            );
        }
        if closed_by_stop {
            position = None;
        }
        if let Some(pos) = position.as_mut() {
            if in_window && pos.entry_ts < bar.ts() {
                pos.bars += 1;
            }
        }

        // 3. Update indicators.
        program.deadline.reset_bar();
        program.update_indicators(bar)?;
        for (node_idx, tracker) in node_trackers.iter_mut().enumerate() {
            let raw = program.node_last_value(node_idx);
            tracker.observe(bar.ts(), &raw);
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
                        "entry_price": p.entry_price,
                        "stop_loss": p.stop_loss,
                        "take_profit": p.take_profit,
                        "bars": p.bars,
                    })
                });
                program.deadline.reset_bar();
                let out = program.call_on_bar(bar, pos_json)?;
                route_on_bar_actions(
                    out,
                    &mut immediate_actions,
                    &mut working_orders,
                    bar.ts(),
                    &mut strategy_tracker,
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
            let equity = equity_at(&position, bar.close, cash);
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
            if prev_equity > 0.0 {
                let r = equity / prev_equity - 1.0;
                ret_sum += r;
                ret_sq_sum += r * r;
                if r < 0.0 {
                    downside_sq_sum += r * r;
                }
                ret_count += 1;
            }
            prev_equity = equity;
            let month = format!("{:04}-{:02}", bar.datetime.year(), bar.datetime.month());
            let entry = monthly.entry(month).or_insert((equity, equity));
            entry.1 = equity;
            let buy_hold = if first_close > 0.0 {
                req.initial_capital * bar.close / first_close
            } else {
                req.initial_capital
            };
            if idx % sample_stride == 0 || idx + 1 == bars.len() {
                equity_points.push(serde_json::json!({
                    "datetime": bar.datetime.to_rfc3339_opts(chrono::SecondsFormat::Secs, true),
                    "equity": equity,
                    "buy_hold_equity": buy_hold,
                    "drawdown_pct": if dd_pct > 0.0 { Some(-dd_pct) } else { Some(0.0) },
                }));
            }
        }
    }

    // Close any open position at the last bar close.
    if let Some(mut pos) = position.take() {
        if let Some(last) = bars.last() {
            apply_exit(
                &mut pos,
                last.close,
                last.datetime,
                "END_OF_TEST",
                req.commission_pct,
                req.slippage_pct,
                &mut cash,
                &mut trades,
                &mut events,
            );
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
    let mean_ret = if ret_count > 0 {
        ret_sum / ret_count as f64
    } else {
        0.0
    };
    let var = if ret_count > 1 {
        (ret_sq_sum / ret_count as f64) - mean_ret * mean_ret
    } else {
        0.0
    };
    let std = var.max(0.0).sqrt();
    let bars_per_year = 365.25 * 86400.0 / step as f64;
    let sharpe = if std > 0.0 {
        mean_ret / std * bars_per_year.sqrt()
    } else {
        0.0
    };
    let down_std = if ret_count > 0 {
        (downside_sq_sum / ret_count as f64).sqrt()
    } else {
        0.0
    };
    let sortino = if down_std > 0.0 {
        mean_ret / down_std * bars_per_year.sqrt()
    } else {
        0.0
    };
    let wins: Vec<&TradeRow> = trades.iter().filter(|t| t.pnl_abs > 0.0).collect();
    let losses: Vec<&TradeRow> = trades.iter().filter(|t| t.pnl_abs < 0.0).collect();
    let gross_profit: f64 = wins.iter().map(|t| t.pnl_abs).sum();
    let gross_loss: f64 = losses.iter().map(|t| t.pnl_abs.abs()).sum();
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
    let win_rate = if trades.is_empty() {
        0.0
    } else {
        wins.len() as f64 / trades.len() as f64 * 100.0
    };
    let long_count = trades.iter().filter(|t| t.side == "long").count();
    let short_count = trades.iter().filter(|t| t.side == "short").count();
    let avg_trade_pct = if trades.is_empty() {
        0.0
    } else {
        trades.iter().map(|t| t.pnl_pct).sum::<f64>() / trades.len() as f64
    };
    let avg_bars = if trades.is_empty() {
        0.0
    } else {
        trades.iter().map(|t| t.bars as f64).sum::<f64>() / trades.len() as f64
    };
    let exposure_pct = if traded_bars > 0 {
        exposure_bars as f64 / traded_bars as f64 * 100.0
    } else {
        0.0
    };
    let max_dd_money = max_dd_money;
    let calmar = if max_dd_pct > 0.0 {
        cagr * 100.0 / max_dd_pct
    } else {
        0.0
    };
    let kpis = serde_json::json!({
        "NET_PROFIT": net_profit,
        "RETURN_PCT": net_profit_pct,
        "BUY_HOLD_RETURN_PCT": if first_close > 0.0 { (bars.last().map(|b| b.close).unwrap_or(first_close) / first_close - 1.0) * 100.0 } else { 0.0 },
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
        "TRADE_COUNT": trades.len(),
        "LONG_COUNT": long_count,
        "SHORT_COUNT": short_count,
        "AVG_TRADE_PCT": avg_trade_pct,
        "AVG_BARS": avg_bars,
        "EXPOSURE_PCT": exposure_pct,
    });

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
            let count = trades.iter().filter(|t| t.pnl_pct >= *from && t.pnl_pct < *to).count();
            serde_json::json!({"from_pct": if from.is_finite() { *from } else { -100.0 }, "to_pct": if to.is_finite() { *to } else { 100.0 }, "count": count})
        })
        .collect();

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

    let last_bar_ts = bars
        .last()
        .map(|b| b.ts())
        .unwrap_or(req.date_to.timestamp());
    let from_ts = req.date_from.timestamp();
    let to_ts = req.date_to.timestamp();
    let mut wave_segments: Vec<Value> = Vec::new();
    for tracker in node_trackers {
        wave_segments.extend(tracker.finish(last_bar_ts, from_ts, to_ts, 2000));
    }
    wave_segments.extend(strategy_tracker.finish(last_bar_ts, from_ts, to_ts, 2000));
    if wave_segments.len() > 2000 {
        wave_segments = wave_segments.split_off(wave_segments.len() - 2000);
    }
    for (idx, seg) in wave_segments.iter_mut().enumerate() {
        if let Value::Object(m) = seg {
            if !m.contains_key("ordinal") {
                m.insert("ordinal".to_string(), serde_json::json!(idx as i64 + 1));
            }
        }
    }

    on_progress(total_bars, total_bars, "done")?;

    Ok(BacktestOutcome {
        kpis,
        equity: Value::Array(equity_points),
        monthly_returns: Value::Array(monthly_returns),
        pnl_histogram: Value::Array(pnl_histogram),
        markers: Value::Array(markers),
        wave_segments: Value::Array(wave_segments),
        trade_count: trades.len(),
        net_profit_pct,
        max_drawdown_pct: max_dd_pct,
        sharpe,
        trades,
        events,
        warmup_bars: warmup,
        resolved_deps: Value::Object(program.resolved_deps.clone()),
    })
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
    let mut program = Program::build_strategy(
        resolver,
        STRATEGY_BASE_TIMEFRAME,
        source,
        req.params.clone(),
        req.indicator_params.clone(),
        0,
        50,
        60_000,
    )?;
    let warmup = program.warmup_bars;
    let step = program.base_step_secs;
    let timeframe = program.base_tf.clone();
    let (symbol_id, _exchange) = handle.block_on(crate::db::resolve_symbol(
        pool,
        &req.symbol,
        req.exchange.as_deref(),
    ))?;
    let pre_bars = warmup.max(STATEFUL_REPLAY_BARS);
    let bars = handle.block_on(load_quotes_with_warmup(
        pool,
        symbol_id,
        &timeframe,
        req.date_from,
        req.date_to,
        pre_bars,
    ))?;
    let mut progress_conn = None;
    run_backtest_bars(&mut program, &bars, req, step, |completed, total, stage| {
        if stage != "done"
            && (cancel.load(Ordering::SeqCst) || check_cancel(handle, redis_url, run_id))
        {
            return Err("cancelled".to_string());
        }
        publish_progress(handle, &mut progress_conn, run_id, completed, total, stage);
        Ok(())
    })
}

fn equity_at(position: &Option<OpenPosition>, price: f64, cash: f64) -> f64 {
    match position {
        Some(p) if p.qty > 0.0 => cash + (price - p.entry_price) * p.qty * side_sign(&p.side),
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
        let mut program = Program::build_strategy(
            resolver.clone(),
            STRATEGY_BASE_TIMEFRAME,
            &req.source,
            req.params.clone(),
            req.indicator_params.clone(),
            0,
            50,
            5000,
        )?;
        let warmup = program.warmup_bars;
        let step = program.base_step_secs;
        let timeframe = program.base_tf.clone();
        let needed = warmup + limit_bars + 2;
        let symbol = req.symbol.clone().unwrap_or_else(|| "BTCUSDT".to_string());
        let (symbol_id, _) = handle.block_on(crate::db::resolve_symbol(
            pool,
            &symbol,
            req.exchange.as_deref(),
        ))?;
        let date_to = req.date_to.unwrap_or_else(Utc::now);
        let from = date_to - warmup_calendar_lookback(needed + 5, step);
        let mut bars = handle.block_on(load_quotes(
            pool,
            symbol_id,
            &timeframe,
            from,
            date_to + Duration::seconds(step),
        ))?;
        if bars.len() > needed {
            bars = bars.split_off(bars.len() - needed);
        }
        if bars.is_empty() {
            return Err(format!("нет котировок для {symbol}"));
        }
        annotate_bars(&mut bars, step);
        program.prepare_htf(&bars);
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
        Bar {
            datetime: self.datetime,
            open: self.open,
            high: self.high,
            low: self.low,
            close: self.close,
            volume: self.volume,
            index: 0,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: String::new(),
        }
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
                    .filter(|a| sval(a, "action", "") != "emit_wave")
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
    let mut program = Program::build_strategy(
        resolver,
        STRATEGY_BASE_TIMEFRAME,
        source,
        req.params.clone(),
        req.indicator_params.clone(),
        0,
        50,
        15_000,
    )?;
    let warmup = program.warmup_bars;
    let step = program.base_step_secs;
    let timeframe = program.base_tf.clone();
    let replay_bars = warmup.saturating_add(STATEFUL_REPLAY_BARS).max(400);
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
    let (symbol_id, _) = handle.block_on(crate::db::resolve_symbol(
        pool,
        &req.symbol,
        req.exchange.as_deref(),
    ))?;
    let target_dt = DateTime::<Utc>::from_timestamp(target_start, 0).unwrap_or(now);
    let target_end = target_start + step;
    let from = target_dt - warmup_calendar_lookback(replay_bars, step);
    let to = target_dt + Duration::seconds(step);
    let mut bars = handle.block_on(load_quotes(pool, symbol_id, &timeframe, from, to))?;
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
        let tail_bars = aggregate_bars(&tail_1m, step);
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
    annotate_bars(&mut bars, step);
    annotate_live_tail(&mut bars, step);
    let actions = run_live_bars_with_state(
        &mut program,
        &bars,
        req.position.clone(),
        req.saved_state.as_ref(),
        req.last_bar_ts.map(|t| t.timestamp()),
    )?;
    let exported_state = program.export_state();
    let last_bar = bars.last().cloned().unwrap_or_else(|| Bar {
        datetime: target_dt,
        open: 0.0,
        high: 0.0,
        low: 0.0,
        close: 0.0,
        volume: 0.0,
        index: 0,
        is_session_start: false,
        is_session_end: false,
        seconds_to_session_end: 0,
        trading_date: String::new(),
    });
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
    let mut program = Program::build_indicators(resolver, &req.interval, roots_spec, 50, 5000)?;
    let warmup = program.warmup_bars.max(1);
    let from = req.date_from - warmup_calendar_lookback(warmup + 2, step);
    let to = req.date_to + Duration::seconds(step);
    let (symbol_id, exchange) = handle.block_on(crate::db::resolve_symbol(
        pool,
        &req.symbol,
        req.exchange.as_deref(),
    ))?;
    let bars = handle.block_on(load_quotes(pool, symbol_id, &req.interval, from, to))?;
    if bars.is_empty() {
        return Err("нет котировок за выбранный период".to_string());
    }
    program.prepare_htf(&bars);
    let root_indices = program.roots.clone();
    let mut points: Vec<Vec<Value>> = vec![Vec::new(); root_indices.len()];
    let mut trackers: Vec<SegmentTracker> =
        root_indices.iter().map(|_| SegmentTracker::new()).collect();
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
        .map(|t| t.finish(last_bar_ts, from_ts, to_ts, 1000))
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
    ) -> Vec<Value> {
        let remaining: Vec<OpenSegment> = std::mem::take(&mut self.open).into_values().collect();
        for seg in remaining {
            self.finalize_open(seg, "armed", last_ts, None);
        }
        let mut filtered: Vec<Value> = self
            .segments
            .into_iter()
            .filter(|seg| segment_overlaps(seg, from_ts, to_ts))
            .collect();
        if filtered.len() > max_segments {
            filtered = filtered.split_off(filtered.len() - max_segments);
        }
        filtered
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

pub fn default_params(schema: &Value) -> Map<String, Value> {
    defaults_from_schema(schema)
}

pub fn indicator_series_metadata(
    resolver: &ArtifactResolver,
    code: &str,
) -> Result<crate::artifacts::ResolvedArtifact, String> {
    resolver.resolve(code)
}

pub fn aggregate_custom_bars(bars: &[Bar], step: i64) -> Vec<Bar> {
    aggregate_bars(bars, step)
}
