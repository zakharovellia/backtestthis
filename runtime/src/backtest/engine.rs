use std::collections::{BTreeMap, HashMap};
use std::sync::atomic::AtomicBool;
use std::sync::Arc;
use std::time::Duration;

use serde_json::{json, Value};

use crate::calendar::{timeframe_secs, Bar};
use crate::db::{BacktestOutcome, EventRow, InstrumentSpec, SignalRow};
use crate::indicator::{IndValue, IndicatorSeries};
use crate::strategy::{
    Action, DrawingItem, OrderOpts, PositionView, StrategyError, StrategyMeta, StrategyVm,
};

const MAX_LEVERAGE: f64 = 10.0;
const MAX_EQUITY_POINTS: usize = 1_500;
const MAX_MARKERS: usize = 2_000;
const MAX_DRAWINGS: usize = 2_000;
const MAX_EVENTS: usize = 20_000;

#[derive(Clone, Debug)]
pub struct BacktestConfig {
    pub date_from_ms: i64,
    pub date_to_ms: i64,
    pub initial_capital: f64,
    pub position_size_pct: f64,
    pub risk_pct: Option<f64>,
    pub commission_pct: f64,
    pub slippage_pct: f64,
    pub instrument: InstrumentSpec,
    pub timeout: Duration,
    pub resolved_deps: Value,
}

#[derive(Clone, Debug)]
pub struct TfSeries {
    pub timeframe: String,
    pub step_secs: i64,
    pub bars: Vec<Bar>,
    pub indicators: HashMap<String, IndicatorSeries>,
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Side {
    Long,
    Short,
}

impl Side {
    fn as_str(self) -> &'static str {
        match self {
            Side::Long => "long",
            Side::Short => "short",
        }
    }
}

#[derive(Clone, Debug)]
struct Position {
    side: Side,
    qty: f64,
    avg_price: f64,
    entry_fee_remaining: f64,
    stop_loss: Option<f64>,
    take_profit: Option<f64>,
    bars: i32,
}

#[derive(Clone, Debug)]
struct EquityPoint {
    datetime: String,
    equity: f64,
    buy_hold_equity: f64,
    drawdown_pct: f64,
}

struct Book {
    cfg: BacktestConfig,
    puv: f64,
    cash_equity: f64,
    pos: Option<Position>,
    signals: Vec<SignalRow>,
    events: Vec<EventRow>,
    markers: Vec<Value>,
    markers_truncated: bool,
    drawings: Vec<DrawingItem>,
    drawings_truncated: bool,
    total_commission: f64,
}

impl Book {
    fn new(cfg: BacktestConfig) -> Self {
        let puv = cfg.instrument.price_unit_value();
        let cash_equity = cfg.initial_capital;
        Self {
            cfg,
            puv,
            cash_equity,
            pos: None,
            signals: Vec::new(),
            events: Vec::new(),
            markers: Vec::new(),
            markers_truncated: false,
            drawings: Vec::new(),
            drawings_truncated: false,
            total_commission: 0.0,
        }
    }

    fn mtm_equity(&self, price: f64) -> f64 {
        let Some(pos) = self.pos.as_ref() else {
            return self.cash_equity;
        };
        let unrealized = match pos.side {
            Side::Long => (price - pos.avg_price) * pos.qty * self.puv,
            Side::Short => (pos.avg_price - price) * pos.qty * self.puv,
        };
        self.cash_equity + unrealized
    }

    fn apply_slippage(&self, price: f64, is_buy: bool) -> f64 {
        let s = self.cfg.slippage_pct / 100.0;
        if is_buy {
            price * (1.0 + s)
        } else {
            (price * (1.0 - s)).max(1e-9)
        }
    }

    fn compute_qty(&self, price: f64, opts: &OrderOpts) -> f64 {
        let equity = self.mtm_equity(price).max(0.0);
        if equity <= 0.0 || price <= 0.0 {
            return 0.0;
        }
        let raw = if let Some(q) = opts.qty {
            q
        } else if let Some(risk) = opts.risk_pct.or(self.cfg.risk_pct) {
            if let Some(sl) = opts.sl {
                let stop_dist = (price - sl).abs() * self.puv;
                if stop_dist > 1e-12 {
                    let risk_qty = (equity * (risk / 100.0)) / stop_dist;
                    let max_qty = (equity * MAX_LEVERAGE) / (price * self.puv);
                    risk_qty.min(max_qty)
                } else {
                    let pct = opts.size_pct.unwrap_or(self.cfg.position_size_pct);
                    (equity * (pct / 100.0)) / (price * self.puv)
                }
            } else {
                let pct = opts.size_pct.unwrap_or(self.cfg.position_size_pct);
                (equity * (pct / 100.0)) / (price * self.puv)
            }
        } else {
            let pct = opts.size_pct.unwrap_or(self.cfg.position_size_pct);
            (equity * (pct / 100.0)) / (price * self.puv)
        };
        self.cfg.instrument.round_qty(raw)
    }

    fn record_event(
        &mut self,
        bar: &Bar,
        kind: &str,
        is_marker: bool,
        side: Side,
        trade_ordinal: Option<i32>,
        price: Option<f64>,
        sl: Option<f64>,
        tp: Option<f64>,
        qty: Option<f64>,
        message: &str,
    ) {
        if self.events.len() < MAX_EVENTS {
            let ordinal = (self.events.len() + 1) as i32;
            self.events.push(EventRow {
                ordinal,
                time: bar.datetime(),
                kind: kind.into(),
                is_marker,
                side: side.as_str().into(),
                trade_ordinal,
                price,
                stop_loss: sl,
                take_profit: tp,
                qty,
                message: message.into(),
                payload: json!({}),
            });
        }
        if is_marker {
            if self.markers.len() < MAX_MARKERS {
                let ordinal = (self.markers.len() + 1) as i32;
                self.markers.push(json!({
                    "ordinal": ordinal,
                    "time": bar.iso_string(),
                    "kind": kind,
                    "side": side.as_str(),
                    "trade_ordinal": trade_ordinal,
                    "price": price.unwrap_or(bar.close),
                    "stop_loss": sl,
                    "take_profit": tp,
                    "qty": qty,
                    "message": message,
                }));
            } else {
                self.markers_truncated = true;
            }
        }
    }

    /// Unified fill handler matching legacy Python trade log accounting:
    /// open / add (weighted avg_price) / reduce / close / reverse with exact
    /// proportional entry commission allocation.
    fn execute_fill(
        &mut self,
        bar: &Bar,
        is_buy: bool,
        qty: f64,
        raw_price: f64,
        sl: Option<f64>,
        tp: Option<f64>,
        reason: &str,
        event_kind: &str,
    ) {
        if qty <= 0.0 || !qty.is_finite() {
            return;
        }
        let fill = self.apply_slippage(raw_price, is_buy);
        let total_fee = fill * qty * self.puv * (self.cfg.commission_pct / 100.0);
        self.total_commission += total_fee;

        let order_side = if is_buy { Side::Long } else { Side::Short };
        let side_str = if is_buy { "buy" } else { "sell" };
        let pre_equity = self.mtm_equity(fill).max(1e-9);

        let (action, realized_pnl, pos_side, pos_qty, avg_price, pos_sl, pos_tp, ev_side) =
            match self.pos.take() {
                None => {
                    self.cash_equity -= total_fee;
                    let p = Position {
                        side: order_side,
                        qty,
                        avg_price: fill,
                        entry_fee_remaining: total_fee,
                        stop_loss: sl,
                        take_profit: tp,
                        bars: 0,
                    };
                    self.pos = Some(p);
                    (
                        "open",
                        0.0,
                        order_side.as_str(),
                        qty,
                        fill,
                        sl,
                        tp,
                        order_side,
                    )
                }
                Some(mut p) if p.side == order_side => {
                    self.cash_equity -= total_fee;
                    let new_qty = p.qty + qty;
                    p.avg_price = (p.avg_price * p.qty + fill * qty) / new_qty;
                    p.qty = new_qty;
                    p.entry_fee_remaining += total_fee;
                    if sl.is_some() {
                        p.stop_loss = sl;
                    }
                    if tp.is_some() {
                        p.take_profit = tp;
                    }
                    let (ps, pq, pa, psl, ptp) = (
                        p.side.as_str(),
                        p.qty,
                        p.avg_price,
                        p.stop_loss,
                        p.take_profit,
                    );
                    self.pos = Some(p);
                    ("add", 0.0, ps, pq, pa, psl, ptp, order_side)
                }
                Some(mut p) => {
                    let close_qty = qty.min(p.qty);
                    let close_ratio = (close_qty / p.qty).clamp(0.0, 1.0);
                    let alloc_entry_fee = p.entry_fee_remaining * close_ratio;
                    let exit_fee_part = total_fee * (close_qty / qty);
                    let gross = match p.side {
                        Side::Long => (fill - p.avg_price) * close_qty * self.puv,
                        Side::Short => (p.avg_price - fill) * close_qty * self.puv,
                    };
                    let net_pnl = gross - alloc_entry_fee - exit_fee_part;
                    // Entry fee was already deducted from cash_equity on open/add;
                    // now apply gross minus exit_fee_part to cash_equity.
                    self.cash_equity += gross - exit_fee_part;
                    let closed_side = p.side;

                    let rem_old = p.qty - close_qty;
                    let rem_new = qty - close_qty;

                    if rem_old > 1e-12 {
                        p.qty = rem_old;
                        p.entry_fee_remaining -= alloc_entry_fee;
                        let (ps, pq, pa, psl, ptp) = (
                            p.side.as_str(),
                            p.qty,
                            p.avg_price,
                            p.stop_loss,
                            p.take_profit,
                        );
                        self.pos = Some(p);
                        ("reduce", net_pnl, ps, pq, pa, psl, ptp, closed_side)
                    } else if rem_new > 1e-12 {
                        let open_fee_part = total_fee - exit_fee_part;
                        self.cash_equity -= open_fee_part;
                        let next_p = Position {
                            side: order_side,
                            qty: rem_new,
                            avg_price: fill,
                            entry_fee_remaining: open_fee_part,
                            stop_loss: sl,
                            take_profit: tp,
                            bars: 0,
                        };
                        self.pos = Some(next_p);
                        (
                            "reverse",
                            net_pnl,
                            order_side.as_str(),
                            rem_new,
                            fill,
                            sl,
                            tp,
                            closed_side,
                        )
                    } else {
                        ("close", net_pnl, "flat", 0.0, 0.0, None, None, closed_side)
                    }
                }
            };

        let ordinal = (self.signals.len() + 1) as i32;
        let realized_pnl_pct = if action == "reduce" || action == "close" || action == "reverse" {
            (realized_pnl / pre_equity) * 100.0
        } else {
            0.0
        };

        self.signals.push(SignalRow {
            ordinal,
            time: bar.datetime(),
            side: side_str.into(),
            action: action.into(),
            qty,
            price: fill,
            position_side: pos_side.into(),
            position_qty: pos_qty,
            avg_price,
            stop_loss: pos_sl,
            take_profit: pos_tp,
            commission: total_fee,
            realized_pnl,
            realized_pnl_pct,
            reason: reason.into(),
        });

        self.record_event(
            bar,
            event_kind,
            true,
            ev_side,
            Some(ordinal),
            Some(fill),
            pos_sl,
            pos_tp,
            Some(qty),
            reason,
        );
    }

    /// Checks SL/TP intrabar with conservative SL-first ordering and gap handling.
    fn check_sl_tp(&mut self, bar: &Bar) {
        let Some(p) = self.pos.clone() else {
            return;
        };
        let (sl_hit, sl_price) = match (p.side, p.stop_loss) {
            (Side::Long, Some(sl)) if bar.low <= sl => (true, bar.open.min(sl)),
            (Side::Short, Some(sl)) if bar.high >= sl => (true, bar.open.max(sl)),
            _ => (false, 0.0),
        };
        if sl_hit {
            let is_buy = p.side == Side::Short;
            self.execute_fill(
                bar,
                is_buy,
                p.qty,
                sl_price,
                None,
                None,
                "STOP_LOSS",
                "exit_sl",
            );
            return;
        }

        let (tp_hit, tp_price) = match (p.side, p.take_profit) {
            (Side::Long, Some(tp)) if bar.high >= tp => (true, bar.open.max(tp)),
            (Side::Short, Some(tp)) if bar.low <= tp => (true, bar.open.min(tp)),
            _ => (false, 0.0),
        };
        if tp_hit {
            let is_buy = p.side == Side::Short;
            self.execute_fill(
                bar,
                is_buy,
                p.qty,
                tp_price,
                None,
                None,
                "TAKE_PROFIT",
                "exit_tp",
            );
        }
    }
}

pub fn run_backtest(
    source: &str,
    meta: &StrategyMeta,
    base: TfSeries,
    htfs: Vec<TfSeries>,
    cfg: BacktestConfig,
    cancelled: Arc<AtomicBool>,
) -> Result<BacktestOutcome, StrategyError> {
    let mut vm =
        StrategyVm::new_backtest(source, meta, cfg.instrument.clone(), cfg.timeout, cancelled)?;

    let mut book = Book::new(cfg.clone());
    // Collect indicator drawings from both base TF and HTFs.
    let all_ind_series = base
        .indicators
        .values()
        .chain(htfs.iter().flat_map(|h| h.indicators.values()));
    for s in all_ind_series {
        for d in &s.drawings {
            if book.drawings.len() < MAX_DRAWINGS {
                book.drawings.push(DrawingItem {
                    id: d.id.clone(),
                    kind: d.kind.clone(),
                    t1_ms: d.t1_ms,
                    p1: d.p1,
                    t2_ms: d.t2_ms,
                    p2: d.p2,
                    color: d.color.clone(),
                    label: d.label.clone(),
                    style: d.style.clone(),
                });
            } else {
                book.drawings_truncated = true;
            }
        }
    }

    let base_step_ms = timeframe_secs(&base.timeframe).unwrap_or(60) * 1000;
    let mut htf_cursors: Vec<Option<usize>> = vec![None; htfs.len()];
    let mut pending: Vec<Action> = Vec::new();

    let mut equity_raw: Vec<EquityPoint> = Vec::new();
    let mut first_close: Option<f64> = None;
    let mut last_window_bar: Option<Bar> = None;
    let mut peak = cfg.initial_capital;
    let mut peak_ts_ms = cfg.date_from_ms;
    let mut max_dd_pct = 0.0f64;
    let mut max_dd_money = 0.0f64;
    let mut max_dd_days = 0.0f64;
    let mut window_bars = 0usize;
    let mut exposed_bars = 0usize;
    let mut month_start: BTreeMap<String, f64> = BTreeMap::new();
    let mut month_end: BTreeMap<String, f64> = BTreeMap::new();

    for (i, bar) in base.bars.iter().enumerate() {
        if bar.ts_ms > cfg.date_to_ms {
            break;
        }
        let in_window = bar.ts_ms >= cfg.date_from_ms;

        // Advance HTF closed-bar cursors strictly without lookahead.
        let base_end = bar.ts_ms + base_step_ms;
        for (h_idx, h) in htfs.iter().enumerate() {
            let h_step_ms = h.step_secs * 1000;
            let mut next = htf_cursors[h_idx].map(|c| c + 1).unwrap_or(0);
            while next < h.bars.len() {
                let h_end = if h.step_secs >= 86_400 {
                    h.bars
                        .get(next + 1)
                        .map(|nb| nb.ts_ms)
                        .unwrap_or(h.bars[next].ts_ms + h_step_ms)
                } else {
                    h.bars[next].ts_ms + h_step_ms
                };
                if h_end <= base_end {
                    htf_cursors[h_idx] = Some(next);
                    next += 1;
                } else {
                    break;
                }
            }
        }

        if in_window {
            // 1. Execute pending market actions from bar i-1 at bar.open.
            for act in pending.drain(..) {
                match act {
                    Action::SetSlTp { sl, tp } => {
                        if let Some(p) = book.pos.as_mut() {
                            if sl.is_some() {
                                p.stop_loss = sl;
                            }
                            if tp.is_some() {
                                p.take_profit = tp;
                            }
                            let (side, sl_v, tp_v, qty) =
                                (p.side, p.stop_loss, p.take_profit, p.qty);
                            book.record_event(
                                bar,
                                "trail",
                                true,
                                side,
                                None,
                                Some(bar.open),
                                sl_v,
                                tp_v,
                                Some(qty),
                                "SET_SL_TP",
                            );
                        }
                    }
                    Action::Close {
                        qty,
                        close_pct,
                        reason,
                    } => {
                        if let Some(p) = book.pos.clone() {
                            let close_q = if let Some(q) = qty {
                                q.min(p.qty)
                            } else if let Some(pct) = close_pct {
                                book.cfg
                                    .instrument
                                    .round_qty(p.qty * (pct.clamp(0.0, 100.0) / 100.0))
                                    .min(p.qty)
                            } else {
                                p.qty
                            };
                            let is_buy = p.side == Side::Short;
                            let r = if reason.is_empty() {
                                "EXIT_SIGNAL"
                            } else {
                                &reason
                            };
                            book.execute_fill(
                                bar,
                                is_buy,
                                close_q,
                                bar.open,
                                None,
                                None,
                                r,
                                "exit_signal",
                            );
                        }
                    }
                    Action::Buy(opts) => {
                        let q = book.compute_qty(bar.open, &opts);
                        let r = if opts.reason.is_empty() {
                            "BUY"
                        } else {
                            &opts.reason
                        };
                        book.execute_fill(
                            bar,
                            true,
                            q,
                            bar.open,
                            opts.sl,
                            opts.tp,
                            r,
                            "entry_market",
                        );
                    }
                    Action::Sell(opts) => {
                        let q = book.compute_qty(bar.open, &opts);
                        let r = if opts.reason.is_empty() {
                            "SELL"
                        } else {
                            &opts.reason
                        };
                        book.execute_fill(
                            bar,
                            false,
                            q,
                            bar.open,
                            opts.sl,
                            opts.tp,
                            r,
                            "entry_market",
                        );
                    }
                    Action::Draw(d) => {
                        if book.drawings.len() < MAX_DRAWINGS {
                            book.drawings.push(d);
                        } else {
                            book.drawings_truncated = true;
                        }
                    }
                }
            }

            // 2. Check SL/TP intrabar.
            book.check_sl_tp(bar);
            if let Some(p) = book.pos.as_mut() {
                p.bars += 1;
            }
        }

        // 3. Build indicator snapshot (closed bars only) and invoke strategy.on_bar.
        let mut htf_refs: Vec<(&str, Option<&Bar>)> = Vec::with_capacity(htfs.len());
        let mut ind_vals: Vec<(&str, IndValue)> = Vec::new();
        for (alias, ser) in &base.indicators {
            ind_vals.push((alias.as_str(), extract_ind_value(ser, i)));
        }
        for (h_idx, h) in htfs.iter().enumerate() {
            let cur = htf_cursors[h_idx];
            htf_refs.push((h.timeframe.as_str(), cur.map(|c| &h.bars[c])));
            for (alias, ser) in &h.indicators {
                let val = match cur {
                    Some(c) => extract_ind_value(ser, c),
                    None => IndValue::Scalar(f64::NAN),
                };
                ind_vals.push((alias.as_str(), val));
            }
        }

        let pos_view = if in_window {
            book.pos.as_ref().map(|p| PositionView {
                side: p.side.as_str().into(),
                qty: p.qty,
                avg_price: p.avg_price,
                stop_loss: p.stop_loss,
                take_profit: p.take_profit,
                bars: Some(p.bars),
            })
        } else {
            None
        };
        let eq_now = if in_window {
            book.mtm_equity(bar.close)
        } else {
            cfg.initial_capital
        };

        let actions = vm.on_bar(i, bar, &htf_refs, &ind_vals, pos_view, eq_now)?;
        if in_window {
            for act in actions {
                if let Action::Draw(d) = act {
                    if book.drawings.len() < MAX_DRAWINGS {
                        book.drawings.push(d);
                    } else {
                        book.drawings_truncated = true;
                    }
                } else {
                    pending.push(act);
                }
            }

            // 4. Mark-to-market equity & drawdown.
            let fc = *first_close.get_or_insert(bar.close);
            let buy_hold = if fc > 0.0 {
                cfg.initial_capital * (bar.close / fc)
            } else {
                cfg.initial_capital
            };
            let eq = book.mtm_equity(bar.close);
            if eq >= peak {
                peak = eq;
                peak_ts_ms = bar.ts_ms;
            }
            let dd_money = (peak - eq).max(0.0);
            let dd_pct = if peak > 0.0 {
                (dd_money / peak) * 100.0
            } else {
                0.0
            };
            if dd_pct > max_dd_pct {
                max_dd_pct = dd_pct;
            }
            if dd_money > max_dd_money {
                max_dd_money = dd_money;
            }
            let dd_days = ((bar.ts_ms - peak_ts_ms).max(0) as f64) / 86_400_000.0;
            if dd_money > 0.0 && dd_days > max_dd_days {
                max_dd_days = dd_days;
            }

            window_bars += 1;
            if book.pos.is_some() {
                exposed_bars += 1;
            }

            let ym = bar.trading_date.get(0..7).unwrap_or("1970-01").to_string();
            month_start.entry(ym.clone()).or_insert(eq);
            month_end.insert(ym, eq);

            equity_raw.push(EquityPoint {
                datetime: bar.iso_string(),
                equity: eq,
                buy_hold_equity: buy_hold,
                drawdown_pct: dd_pct,
            });
            last_window_bar = Some(bar.clone());
        }
    }

    // Close any open position at last bar inside [date_from, date_to].
    if let (Some(p), Some(last)) = (book.pos.clone(), last_window_bar.as_ref()) {
        let is_buy = p.side == Side::Short;
        book.execute_fill(
            last,
            is_buy,
            p.qty,
            last.close,
            None,
            None,
            "END_OF_TEST",
            "exit_end_of_test",
        );
        let final_eq = book.cash_equity;
        if let Some(ep) = equity_raw.last_mut() {
            ep.equity = final_eq;
            let dd_m = (peak - final_eq).max(0.0);
            ep.drawdown_pct = if peak > 0.0 {
                (dd_m / peak) * 100.0
            } else {
                0.0
            };
            if ep.drawdown_pct > max_dd_pct {
                max_dd_pct = ep.drawdown_pct;
            }
            if dd_m > max_dd_money {
                max_dd_money = dd_m;
            }
        }
        let ym = last.trading_date.get(0..7).unwrap_or("1970-01").to_string();
        month_end.insert(ym, final_eq);
    }

    let final_equity = book.cash_equity;
    let net_profit = final_equity - cfg.initial_capital;
    let return_pct = (net_profit / cfg.initial_capital) * 100.0;
    let buy_hold_return_pct = match (first_close, last_window_bar.as_ref()) {
        (Some(fc), Some(last)) if fc > 0.0 => ((last.close - fc) / fc) * 100.0,
        _ => 0.0,
    };

    let years =
        ((cfg.date_to_ms - cfg.date_from_ms).max(86_400_000) as f64) / (365.25 * 86_400_000.0);
    let cagr = if final_equity > 0.0 && years > 0.0 {
        ((final_equity / cfg.initial_capital).powf(1.0 / years) - 1.0) * 100.0
    } else {
        -100.0
    };
    let calmar = if max_dd_pct > 1e-9 {
        Some(cagr / max_dd_pct)
    } else {
        None
    };
    let recovery_factor = if max_dd_money > 1e-9 {
        Some(net_profit / max_dd_money)
    } else {
        None
    };

    let mut trade_count = 0i32;
    let mut long_count = 0i32;
    let mut short_count = 0i32;
    let mut wins = 0i32;
    let mut losses = 0i32;
    let mut gross_profit = 0.0f64;
    let mut gross_loss = 0.0f64;
    let mut closing_pcts: Vec<f64> = Vec::new();

    for s in &book.signals {
        let closing = matches!(s.action.as_str(), "reduce" | "close" | "reverse");
        if !closing {
            continue;
        }
        trade_count += 1;
        // Closing a long happens via sell; closing a short happens via buy.
        if s.side == "sell" {
            long_count += 1;
        } else {
            short_count += 1;
        }
        closing_pcts.push(s.realized_pnl_pct);
        if s.realized_pnl > 0.0 {
            wins += 1;
            gross_profit += s.realized_pnl;
        } else if s.realized_pnl < 0.0 {
            losses += 1;
            gross_loss += s.realized_pnl.abs();
        }
    }

    let decided = wins + losses;
    let win_rate = if decided > 0 {
        Some((wins as f64 / decided as f64) * 100.0)
    } else {
        None
    };
    let profit_factor = if gross_loss > 0.0 {
        Some(gross_profit / gross_loss)
    } else {
        None
    };
    let payoff = if wins > 0 && losses > 0 {
        let avg_win = gross_profit / wins as f64;
        let avg_loss = gross_loss / losses as f64;
        if avg_loss > 0.0 {
            Some(avg_win / avg_loss)
        } else {
            None
        }
    } else {
        None
    };
    let exposure_pct = if window_bars > 0 {
        (exposed_bars as f64 / window_bars as f64) * 100.0
    } else {
        0.0
    };

    let kpis = json!({
        "NET_PROFIT": net_profit,
        "RETURN_PCT": return_pct,
        "BUY_HOLD_RETURN_PCT": buy_hold_return_pct,
        "CAGR": cagr,
        "CALMAR": calmar,
        "MAX_DRAWDOWN_PCT": max_dd_pct,
        "MAX_DRAWDOWN_MONEY": max_dd_money,
        "MAX_DRAWDOWN_DAYS": max_dd_days,
        "RECOVERY_FACTOR": recovery_factor,
        "TOTAL_COMMISSION": book.total_commission,
        "EXPOSURE_PCT": exposure_pct,
        "TRADE_COUNT": trade_count,
        "SIGNAL_COUNT": book.signals.len(),
        "LONG_COUNT": long_count,
        "SHORT_COUNT": short_count,
        "WIN_RATE": win_rate,
        "PROFIT_FACTOR": profit_factor,
        "PAYOFF": payoff,
    });

    let monthly_returns: Vec<Value> = month_start
        .iter()
        .filter_map(|(ym, &st)| {
            let en = *month_end.get(ym)?;
            let pct = if st > 0.0 {
                ((en - st) / st) * 100.0
            } else {
                0.0
            };
            Some(json!({ "month": ym, "return_pct": pct }))
        })
        .collect();

    let equity_ds = downsample_equity(&equity_raw, MAX_EQUITY_POINTS);
    let equity_json: Vec<Value> = equity_ds
        .into_iter()
        .map(|p| {
            json!({
                "datetime": p.datetime,
                "equity": p.equity,
                "buy_hold_equity": p.buy_hold_equity,
                "drawdown_pct": p.drawdown_pct,
            })
        })
        .collect();

    let hist = build_pnl_histogram(&closing_pcts);

    Ok(BacktestOutcome {
        kpis,
        equity: Value::Array(equity_json),
        monthly_returns: Value::Array(monthly_returns),
        pnl_histogram: Value::Array(hist),
        markers: Value::Array(book.markers),
        markers_truncated: book.markers_truncated,
        drawings: serde_json::to_value(&book.drawings).unwrap_or_else(|_| json!([])),
        drawings_truncated: book.drawings_truncated,
        signals: book.signals,
        events: book.events,
        net_profit_pct: return_pct,
        max_drawdown_pct: max_dd_pct,
        trade_count,
        resolved_deps: cfg.resolved_deps,
    })
}

fn extract_ind_value(ser: &IndicatorSeries, idx: usize) -> IndValue {
    if ser.outputs.len() == 1 {
        let v = ser.outputs[0].1.get(idx).copied().unwrap_or(f64::NAN);
        IndValue::Scalar(v)
    } else {
        IndValue::Multi(
            ser.outputs
                .iter()
                .map(|(k, vs)| (k.clone(), vs.get(idx).copied().unwrap_or(f64::NAN)))
                .collect(),
        )
    }
}

/// Min-max downsampling preserves every local peak and drawdown trough.
fn downsample_equity(points: &[EquityPoint], max_points: usize) -> Vec<EquityPoint> {
    if points.len() <= max_points || max_points < 4 {
        return points.to_vec();
    }
    let buckets = (max_points - 2) / 2;
    let inner = &points[1..points.len() - 1];
    let step = (inner.len() as f64) / (buckets as f64);
    let mut out = Vec::with_capacity(max_points);
    out.push(points[0].clone());
    for b in 0..buckets {
        let lo = (b as f64 * step) as usize;
        let hi = (((b + 1) as f64 * step) as usize).min(inner.len());
        if lo >= hi {
            continue;
        }
        let (mut min_i, mut max_i) = (lo, lo);
        for k in lo..hi {
            if inner[k].equity < inner[min_i].equity {
                min_i = k;
            }
            if inner[k].equity > inner[max_i].equity {
                max_i = k;
            }
        }
        if min_i == max_i {
            out.push(inner[min_i].clone());
        } else if min_i < max_i {
            out.push(inner[min_i].clone());
            out.push(inner[max_i].clone());
        } else {
            out.push(inner[max_i].clone());
            out.push(inner[min_i].clone());
        }
    }
    out.push(points[points.len() - 1].clone());
    out
}

fn build_pnl_histogram(pcts: &[f64]) -> Vec<Value> {
    let edges: &[(f64, f64)] = &[
        (-100.0, -5.0),
        (-5.0, -2.0),
        (-2.0, -1.0),
        (-1.0, 0.0),
        (0.0, 1.0),
        (1.0, 2.0),
        (2.0, 5.0),
        (5.0, 10.0),
        (10.0, 100.0),
    ];
    let mut counts = vec![0usize; edges.len()];
    for &p in pcts {
        for (i, &(lo, hi)) in edges.iter().enumerate() {
            let in_bucket = if i == 0 {
                p < hi
            } else if i + 1 == edges.len() {
                p >= lo
            } else {
                p >= lo && p < hi
            };
            if in_bucket {
                counts[i] += 1;
                break;
            }
        }
    }
    edges
        .iter()
        .zip(counts)
        .map(|(&(lo, hi), count)| json!({ "from_pct": lo, "to_pct": hi, "count": count }))
        .collect()
}
