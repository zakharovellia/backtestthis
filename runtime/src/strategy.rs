//! Unified sandboxed Luau strategy VM shared between `backtest` and `live`.
//! Guarantees identical `meta` parsing, `bar` / `ind` / `ctx` contracts, and
//! deterministic execution across historical simulation and live trading.

use std::cell::RefCell;
use std::collections::{HashMap, HashSet};
use std::rc::Rc;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use mlua::{Function, Lua, LuaOptions, StdLib, Table, Value as LuaValue, VmState};
use serde::Serialize;
use serde_json::{Map as JsonMap, Value as JsonValue};
use thiserror::Error;

use crate::calendar::{normalize_timeframe, Bar};
use crate::db::InstrumentSpec;
use crate::indicator::{IndValue, IndicatorSpec};

const DEFAULT_MEMORY_BYTES: usize = 32 * 1024 * 1024;
const MAX_JSON_DEPTH: usize = 16;

#[derive(Debug, Error)]
pub enum StrategyError {
    #[error("luau error: {0}")]
    Luau(String),
    #[error("cancelled")]
    Cancelled,
    #[error("timeout exceeded")]
    Timeout,
}

#[derive(Clone, Debug)]
pub struct StrategyMeta {
    pub name: String,
    pub timeframe: String,
    pub timeframes: Vec<String>,
    pub warmup_bars: usize,
    pub params: HashMap<String, JsonValue>,
    pub indicators: Vec<IndicatorSpec>,
}

#[derive(Clone, Debug, Default)]
pub struct OrderOpts {
    pub qty: Option<f64>,
    pub size_pct: Option<f64>,
    pub risk_pct: Option<f64>,
    pub sl: Option<f64>,
    pub tp: Option<f64>,
    pub reason: String,
}

#[derive(Clone, Debug, Serialize)]
pub struct DrawingItem {
    pub id: String,
    pub kind: String,
    pub t1_ms: i64,
    pub p1: f64,
    pub t2_ms: i64,
    pub p2: f64,
    pub color: String,
    pub label: String,
    pub style: String,
}

#[derive(Clone, Debug)]
pub enum Action {
    Buy(OrderOpts),
    Sell(OrderOpts),
    Close {
        qty: Option<f64>,
        close_pct: Option<f64>,
        reason: String,
    },
    SetSlTp {
        sl: Option<f64>,
        tp: Option<f64>,
    },
    Draw(DrawingItem),
}

/// Wire format published by `live` mode to Redis Stream `backtestthis:live:signals`.
#[derive(Clone, Debug, Serialize)]
pub struct LiveAction {
    /// "buy" | "sell" | "close" | "set_sl_tp"
    pub action: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub qty: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub size_pct: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub risk_pct: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub close_pct: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub stop_loss: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub take_profit: Option<f64>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub reason: String,
}

impl Action {
    pub fn into_live_action(self) -> Option<LiveAction> {
        match self {
            Action::Buy(o) => Some(LiveAction {
                action: "buy".into(),
                qty: o.qty,
                size_pct: o.size_pct,
                risk_pct: o.risk_pct,
                close_pct: None,
                stop_loss: o.sl,
                take_profit: o.tp,
                reason: o.reason,
            }),
            Action::Sell(o) => Some(LiveAction {
                action: "sell".into(),
                qty: o.qty,
                size_pct: o.size_pct,
                risk_pct: o.risk_pct,
                close_pct: None,
                stop_loss: o.sl,
                take_profit: o.tp,
                reason: o.reason,
            }),
            Action::Close {
                qty,
                close_pct,
                reason,
            } => Some(LiveAction {
                action: "close".into(),
                qty,
                size_pct: None,
                risk_pct: None,
                close_pct,
                stop_loss: None,
                take_profit: None,
                reason,
            }),
            Action::SetSlTp { sl, tp } => Some(LiveAction {
                action: "set_sl_tp".into(),
                qty: None,
                size_pct: None,
                risk_pct: None,
                close_pct: None,
                stop_loss: sl,
                take_profit: tp,
                reason: String::new(),
            }),
            Action::Draw(_) => None,
        }
    }
}

#[derive(Clone, Debug)]
pub struct PositionView {
    pub side: String,
    pub qty: f64,
    pub avg_price: f64,
    pub stop_loss: Option<f64>,
    pub take_profit: Option<f64>,
    pub bars: Option<i32>,
}

struct StepState {
    position: Option<PositionView>,
    equity: f64,
    bar_ts_ms: i64,
    actions: Vec<Action>,
}

fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

pub fn lua_to_json(v: &LuaValue, depth: usize) -> Option<JsonValue> {
    if depth > MAX_JSON_DEPTH {
        return None;
    }
    match v {
        LuaValue::Nil => Some(JsonValue::Null),
        LuaValue::Boolean(b) => Some(JsonValue::Bool(*b)),
        LuaValue::Integer(i) => Some(JsonValue::Number((*i as i64).into())),
        LuaValue::Number(f) => serde_json::Number::from_f64(*f).map(JsonValue::Number),
        LuaValue::String(s) => Some(JsonValue::String(s.to_str().ok()?.to_string())),
        LuaValue::Table(t) => {
            let len = t.raw_len();
            let mut key_count = 0usize;
            for pair in t.pairs::<LuaValue, LuaValue>() {
                if pair.is_ok() {
                    key_count += 1;
                }
            }
            if len > 0 && key_count == len {
                let mut arr = Vec::with_capacity(len);
                for idx in 1..=len {
                    let item = t.raw_get::<LuaValue>(idx).ok()?;
                    arr.push(lua_to_json(&item, depth + 1).unwrap_or(JsonValue::Null));
                }
                Some(JsonValue::Array(arr))
            } else {
                let mut map = JsonMap::new();
                for pair in t.pairs::<LuaValue, LuaValue>().flatten() {
                    let key = match pair.0 {
                        LuaValue::String(s) => match s.to_str() {
                            Ok(st) => st.to_string(),
                            Err(_) => continue,
                        },
                        LuaValue::Integer(i) => i.to_string(),
                        LuaValue::Number(n) => n.to_string(),
                        _ => continue,
                    };
                    if let Some(val) = lua_to_json(&pair.1, depth + 1) {
                        map.insert(key, val);
                    }
                }
                Some(JsonValue::Object(map))
            }
        }
        _ => None,
    }
}

pub fn json_to_lua(lua: &Lua, v: &JsonValue, depth: usize) -> Result<LuaValue, StrategyError> {
    if depth > MAX_JSON_DEPTH {
        return Ok(LuaValue::Nil);
    }
    let out = match v {
        JsonValue::Null => LuaValue::Nil,
        JsonValue::Bool(b) => LuaValue::Boolean(*b),
        JsonValue::Number(n) => {
            if let Some(i) = n.as_i64() {
                if i >= i32::MIN as i64 && i <= i32::MAX as i64 {
                    LuaValue::Integer(i as i32)
                } else {
                    LuaValue::Number(i as f64)
                }
            } else {
                LuaValue::Number(n.as_f64().unwrap_or(0.0))
            }
        }
        JsonValue::String(s) => LuaValue::String(
            lua.create_string(s)
                .map_err(|e| StrategyError::Luau(e.to_string()))?,
        ),
        JsonValue::Array(arr) => {
            let t = lua
                .create_table()
                .map_err(|e| StrategyError::Luau(e.to_string()))?;
            for (idx, item) in arr.iter().enumerate() {
                t.set(idx + 1, json_to_lua(lua, item, depth + 1)?)
                    .map_err(|e| StrategyError::Luau(e.to_string()))?;
            }
            LuaValue::Table(t)
        }
        JsonValue::Object(map) => {
            let t = lua
                .create_table()
                .map_err(|e| StrategyError::Luau(e.to_string()))?;
            for (k, val) in map {
                t.set(k.as_str(), json_to_lua(lua, val, depth + 1)?)
                    .map_err(|e| StrategyError::Luau(e.to_string()))?;
            }
            LuaValue::Table(t)
        }
    };
    Ok(out)
}

fn new_sandbox(
    memory_bytes: usize,
    deadline_ms: Arc<AtomicU64>,
    cancelled: Arc<AtomicBool>,
) -> Result<Lua, StrategyError> {
    let lua = Lua::new_with(StdLib::ALL_SAFE, LuaOptions::default())
        .map_err(|e| StrategyError::Luau(e.to_string()))?;
    lua.sandbox(true)
        .map_err(|e| StrategyError::Luau(e.to_string()))?;
    lua.set_memory_limit(memory_bytes)
        .map_err(|e| StrategyError::Luau(e.to_string()))?;

    lua.set_interrupt(move |_| {
        if cancelled.load(Ordering::Relaxed) {
            Err(mlua::Error::RuntimeError("__CANCELLED__".into()))
        } else {
            let dl = deadline_ms.load(Ordering::Relaxed);
            if dl > 0 && now_ms() >= dl {
                Err(mlua::Error::RuntimeError("__TIMEOUT__".into()))
            } else {
                Ok(VmState::Continue)
            }
        }
    });
    Ok(lua)
}

fn map_lua_err(e: mlua::Error) -> StrategyError {
    let msg = e.to_string();
    if msg.contains("__CANCELLED__") {
        StrategyError::Cancelled
    } else if msg.contains("__TIMEOUT__") {
        StrategyError::Timeout
    } else {
        StrategyError::Luau(msg)
    }
}

/// Parses strategy `meta` and applies run-level timeframe & parameter overrides.
/// Accepts both nested `{ strategy: {...}, indicators: {...} }` and flat parameter maps.
pub fn parse_strategy_meta(
    source: &str,
    run_timeframe: Option<&str>,
    params_snapshot: &JsonValue,
) -> Result<StrategyMeta, StrategyError> {
    let deadline = Arc::new(AtomicU64::new(now_ms() + 5_000));
    let lua = new_sandbox(
        DEFAULT_MEMORY_BYTES,
        deadline,
        Arc::new(AtomicBool::new(false)),
    )?;
    lua.load(source)
        .set_name("strategy")
        .exec()
        .map_err(map_lua_err)?;

    let mut name = String::new();
    let mut meta_tf = "1min".to_string();
    let mut warmup_bars = 50usize;
    let mut extra_tfs: HashSet<String> = HashSet::new();
    let mut params: HashMap<String, JsonValue> = HashMap::new();
    let mut indicators: Vec<IndicatorSpec> = Vec::new();

    if let Ok(meta) = lua.globals().get::<Table>("meta") {
        if let Ok(n) = meta.get::<String>("name") {
            name = n;
        }
        if let Ok(tf) = meta.get::<String>("timeframe") {
            if let Some(norm) = normalize_timeframe(&tf) {
                meta_tf = norm.to_string();
            }
        }
        if let Ok(w) = meta.get::<usize>("warmup_bars") {
            warmup_bars = w;
        }
        if let Ok(tfs) = meta.get::<Table>("timeframes") {
            for val in tfs.sequence_values::<String>().flatten() {
                if let Some(norm) = normalize_timeframe(&val) {
                    extra_tfs.insert(norm.to_string());
                }
            }
        }
        if let Ok(p_tbl) = meta.get::<Table>("params") {
            for (k, v) in p_tbl.pairs::<String, LuaValue>().flatten() {
                if let Some(jv) = lua_to_json(&v, 0) {
                    params.insert(k, jv);
                }
            }
        }
        if let Ok(ind_tbl) = meta.get::<Table>("indicators") {
            for pair in ind_tbl.pairs::<String, Table>() {
                let (alias, spec) = pair.map_err(map_lua_err)?;
                let code: String = spec.get("code").map_err(|e| {
                    StrategyError::Luau(format!("meta.indicators.{alias}.code required: {e}"))
                })?;
                let ind_tf = spec
                    .get::<String>("timeframe")
                    .ok()
                    .and_then(|s| normalize_timeframe(&s))
                    .map(String::from)
                    .unwrap_or_default();
                let mut ind_params = HashMap::new();
                for kv in spec.pairs::<String, LuaValue>() {
                    let (k, v) = kv.map_err(map_lua_err)?;
                    if k == "code" || k == "timeframe" {
                        continue;
                    }
                    if let Some(jv) = lua_to_json(&v, 0) {
                        ind_params.insert(k, jv);
                    }
                }
                indicators.push(IndicatorSpec {
                    alias,
                    code,
                    timeframe: ind_tf,
                    params: ind_params,
                    custom_source: None,
                });
            }
        }
    }

    let timeframe = run_timeframe
        .and_then(normalize_timeframe)
        .map(String::from)
        .unwrap_or(meta_tf);

    if let Some(obj) = params_snapshot.as_object() {
        let strat_map = obj
            .get("strategy")
            .and_then(|v| v.as_object())
            .unwrap_or(obj);
        for (k, v) in strat_map {
            if k == "indicators" && obj.contains_key("strategy") {
                continue;
            }
            params.insert(k.clone(), v.clone());
        }
    }

    let ind_overrides = params_snapshot
        .get("indicators")
        .and_then(|v| v.as_object());
    for ind in &mut indicators {
        if ind.timeframe.is_empty() {
            ind.timeframe = timeframe.clone();
        }
        if ind.timeframe != timeframe {
            extra_tfs.insert(ind.timeframe.clone());
        }
        if let Some(map) = ind_overrides {
            if let Some(ov) = map
                .get(&ind.alias)
                .or_else(|| map.get(&ind.code))
                .and_then(|v| v.as_object())
            {
                for (k, v) in ov {
                    ind.params.insert(k.clone(), v.clone());
                }
            }
        }
    }
    indicators.sort_by(|a, b| a.alias.cmp(&b.alias));

    extra_tfs.remove(&timeframe);
    let mut timeframes: Vec<String> = extra_tfs.into_iter().collect();
    timeframes.sort();

    Ok(StrategyMeta {
        name,
        timeframe,
        timeframes,
        warmup_bars,
        params,
        indicators,
    })
}

pub struct StrategyVm {
    lua: Lua,
    state: LuaValue,
    entry_fn: Function,
    bar_tbl: Table,
    htf_tbl: Table,
    ind_tbl: Table,
    ctx_tbl: Table,
    step: Rc<RefCell<StepState>>,
    deadline_ms: Arc<AtomicU64>,
    per_tick_timeout: Option<Duration>,
    bar_index: i64,
}

impl StrategyVm {
    /// Creates a VM for a bounded backtest run (shared run timeout + cancellation flag).
    pub fn new_backtest(
        source: &str,
        meta: &StrategyMeta,
        instrument: InstrumentSpec,
        run_timeout: Duration,
        cancelled: Arc<AtomicBool>,
    ) -> Result<Self, StrategyError> {
        let deadline_ms = Arc::new(AtomicU64::new(
            now_ms().saturating_add(run_timeout.as_millis() as u64),
        ));
        Self::build(
            source,
            meta,
            instrument,
            None,
            deadline_ms,
            None,
            cancelled,
            true,
        )
    }

    /// Creates a warm long-lived VM for live trading (per-tick timeout + optional JSON state restore).
    pub fn new_live(
        source: &str,
        meta: &StrategyMeta,
        instrument: InstrumentSpec,
        saved_state: Option<&JsonValue>,
        tick_timeout: Duration,
    ) -> Result<Self, StrategyError> {
        let deadline_ms = Arc::new(AtomicU64::new(now_ms() + 2_000));
        let vm = Self::build(
            source,
            meta,
            instrument,
            saved_state,
            deadline_ms.clone(),
            Some(tick_timeout),
            Arc::new(AtomicBool::new(false)),
            false,
        )?;
        deadline_ms.store(0, Ordering::Relaxed);
        Ok(vm)
    }

    #[allow(clippy::too_many_arguments)]
    fn build(
        source: &str,
        meta: &StrategyMeta,
        instrument: InstrumentSpec,
        saved_state: Option<&JsonValue>,
        deadline_ms: Arc<AtomicU64>,
        per_tick_timeout: Option<Duration>,
        cancelled: Arc<AtomicBool>,
        collect_drawings: bool,
    ) -> Result<Self, StrategyError> {
        let lua = new_sandbox(DEFAULT_MEMORY_BYTES, deadline_ms.clone(), cancelled)?;
        lua.load(source)
            .set_name("strategy")
            .exec()
            .map_err(map_lua_err)?;

        let entry_fn: Function = lua
            .globals()
            .get::<Function>("on_tick")
            .or_else(|_| lua.globals().get::<Function>("on_bar"))
            .map_err(|_| {
                StrategyError::Luau(
                    "function on_tick(state, bar, ind, ctx) or on_bar(...) is required".into(),
                )
            })?;

        let params_tbl = lua.create_table().map_err(map_lua_err)?;
        for (k, v) in &meta.params {
            params_tbl
                .set(k.as_str(), json_to_lua(&lua, v, 0)?)
                .map_err(map_lua_err)?;
        }

        let mut state = match lua.globals().get::<Function>("init") {
            Ok(init_fn) => init_fn.call(params_tbl).map_err(map_lua_err)?,
            Err(_) => LuaValue::Table(lua.create_table().map_err(map_lua_err)?),
        };

        if let Some(saved) = saved_state {
            if !saved.is_null() {
                if let (LuaValue::Table(base), JsonValue::Object(saved_map)) = (&state, saved) {
                    for (k, v) in saved_map {
                        base.set(k.as_str(), json_to_lua(&lua, v, 0)?)
                            .map_err(map_lua_err)?;
                    }
                } else {
                    state = json_to_lua(&lua, saved, 0)?;
                }
            }
        }

        let step = Rc::new(RefCell::new(StepState {
            position: None,
            equity: 0.0,
            bar_ts_ms: 0,
            actions: Vec::new(),
        }));

        let ctx_tbl = build_ctx(&lua, step.clone(), instrument, collect_drawings)?;
        let bar_tbl = lua.create_table().map_err(map_lua_err)?;
        let htf_tbl = lua.create_table().map_err(map_lua_err)?;
        bar_tbl.set("htf", htf_tbl.clone()).map_err(map_lua_err)?;
        let ind_tbl = lua.create_table().map_err(map_lua_err)?;

        Ok(Self {
            lua,
            state,
            entry_fn,
            bar_tbl,
            htf_tbl,
            ind_tbl,
            ctx_tbl,
            step,
            deadline_ms,
            per_tick_timeout,
            bar_index: 0,
        })
    }

    pub fn on_bar(
        &mut self,
        index: usize,
        bar: &Bar,
        htf: &[(&str, Option<&Bar>)],
        ind: &[(&str, IndValue)],
        position: Option<PositionView>,
        equity: f64,
    ) -> Result<Vec<Action>, StrategyError> {
        self.eval(
            Some((index + 1) as i64),
            bar,
            true,
            htf,
            ind,
            position,
            equity,
        )
    }

    pub fn step_live(
        &mut self,
        bar: &Bar,
        is_closed: bool,
        htf: &[(&str, Option<&Bar>)],
        ind: &[(&str, IndValue)],
        position: Option<PositionView>,
        equity: f64,
    ) -> Result<Vec<LiveAction>, StrategyError> {
        let actions = self.eval(None, bar, is_closed, htf, ind, position, equity)?;
        Ok(actions
            .into_iter()
            .filter_map(Action::into_live_action)
            .collect())
    }

    #[allow(clippy::too_many_arguments)]
    fn eval(
        &mut self,
        explicit_index: Option<i64>,
        bar: &Bar,
        is_closed: bool,
        htf: &[(&str, Option<&Bar>)],
        ind: &[(&str, IndValue)],
        position: Option<PositionView>,
        equity: f64,
    ) -> Result<Vec<Action>, StrategyError> {
        let idx = match explicit_index {
            Some(i) => i,
            None => {
                if is_closed {
                    self.bar_index += 1;
                    self.bar_index
                } else {
                    self.bar_index + 1
                }
            }
        };

        {
            let mut st = self.step.borrow_mut();
            st.position = position;
            st.equity = equity;
            st.bar_ts_ms = bar.ts_ms;
            st.actions.clear();
        }

        self.bar_tbl.set("index", idx).map_err(map_lua_err)?;
        self.bar_tbl.set("ts", bar.ts_ms).map_err(map_lua_err)?;
        self.bar_tbl.set("open", bar.open).map_err(map_lua_err)?;
        self.bar_tbl.set("high", bar.high).map_err(map_lua_err)?;
        self.bar_tbl.set("low", bar.low).map_err(map_lua_err)?;
        self.bar_tbl.set("close", bar.close).map_err(map_lua_err)?;
        self.bar_tbl
            .set("volume", bar.volume)
            .map_err(map_lua_err)?;
        self.bar_tbl
            .set("trading_date", bar.trading_date.as_str())
            .map_err(map_lua_err)?;
        self.bar_tbl
            .set("is_session_start", bar.is_session_start)
            .map_err(map_lua_err)?;
        self.bar_tbl
            .set("is_session_end", bar.is_session_end)
            .map_err(map_lua_err)?;
        self.bar_tbl
            .set("seconds_to_session_end", bar.seconds_to_session_end)
            .map_err(map_lua_err)?;
        self.bar_tbl
            .set("in_session", bar.in_session)
            .map_err(map_lua_err)?;
        self.bar_tbl
            .set("is_closed", is_closed)
            .map_err(map_lua_err)?;

        for &(tf, maybe_bar) in htf {
            match maybe_bar {
                Some(hb) => {
                    let t = self.lua.create_table().map_err(map_lua_err)?;
                    t.set("ts", hb.ts_ms).map_err(map_lua_err)?;
                    t.set("open", hb.open).map_err(map_lua_err)?;
                    t.set("high", hb.high).map_err(map_lua_err)?;
                    t.set("low", hb.low).map_err(map_lua_err)?;
                    t.set("close", hb.close).map_err(map_lua_err)?;
                    t.set("volume", hb.volume).map_err(map_lua_err)?;
                    self.htf_tbl.set(tf, t).map_err(map_lua_err)?;
                }
                None => {
                    self.htf_tbl.set(tf, LuaValue::Nil).map_err(map_lua_err)?;
                }
            }
        }

        for (alias, val) in ind {
            match val {
                IndValue::Scalar(v) => {
                    if v.is_nan() {
                        self.ind_tbl
                            .set(*alias, LuaValue::Nil)
                            .map_err(map_lua_err)?;
                    } else {
                        self.ind_tbl.set(*alias, *v).map_err(map_lua_err)?;
                    }
                }
                IndValue::Multi(items) => {
                    let sub = self.lua.create_table().map_err(map_lua_err)?;
                    for (k, v) in items {
                        if v.is_nan() {
                            sub.set(k.as_str(), LuaValue::Nil).map_err(map_lua_err)?;
                        } else {
                            sub.set(k.as_str(), *v).map_err(map_lua_err)?;
                        }
                    }
                    self.ind_tbl.set(*alias, sub).map_err(map_lua_err)?;
                }
            }
        }

        if let Some(t) = self.per_tick_timeout {
            self.deadline_ms.store(
                now_ms().saturating_add(t.as_millis() as u64),
                Ordering::Relaxed,
            );
        }
        let call_res: Result<LuaValue, mlua::Error> = self.entry_fn.call((
            self.state.clone(),
            self.bar_tbl.clone(),
            self.ind_tbl.clone(),
            self.ctx_tbl.clone(),
        ));
        if self.per_tick_timeout.is_some() {
            self.deadline_ms.store(0, Ordering::Relaxed);
        }
        call_res.map_err(map_lua_err)?;

        let actions = std::mem::take(&mut self.step.borrow_mut().actions);
        Ok(actions)
    }

    pub fn export_state_json(&self) -> JsonValue {
        lua_to_json(&self.state, 0).unwrap_or(JsonValue::Object(JsonMap::new()))
    }
}

fn parse_order_opts(opts: Option<Table>) -> OrderOpts {
    let Some(t) = opts else {
        return OrderOpts::default();
    };
    OrderOpts {
        qty: t
            .get::<f64>("qty")
            .ok()
            .filter(|v| v.is_finite() && *v > 0.0),
        size_pct: t
            .get::<f64>("size_pct")
            .ok()
            .filter(|v| v.is_finite() && *v > 0.0),
        risk_pct: t
            .get::<f64>("risk_pct")
            .ok()
            .filter(|v| v.is_finite() && *v > 0.0),
        sl: t
            .get::<f64>("sl")
            .or_else(|_| t.get::<f64>("stop_loss"))
            .ok()
            .filter(|v| v.is_finite() && *v > 0.0),
        tp: t
            .get::<f64>("tp")
            .or_else(|_| t.get::<f64>("take_profit"))
            .ok()
            .filter(|v| v.is_finite() && *v > 0.0),
        reason: t.get::<String>("reason").unwrap_or_default(),
    }
}

fn build_ctx(
    lua: &Lua,
    step: Rc<RefCell<StepState>>,
    inst: InstrumentSpec,
    collect_drawings: bool,
) -> Result<Table, StrategyError> {
    let ctx = lua.create_table().map_err(map_lua_err)?;

    {
        let st = step.clone();
        ctx.set(
            "position",
            lua.create_function(move |lua, ()| {
                let guard = st.borrow();
                let Some(pos) = guard.position.as_ref() else {
                    return Ok(LuaValue::Nil);
                };
                let t = lua.create_table()?;
                t.set("side", pos.side.as_str())?;
                t.set("qty", pos.qty)?;
                t.set("avg_price", pos.avg_price)?;
                t.set("entry_price", pos.avg_price)?;
                if let Some(sl) = pos.stop_loss {
                    t.set("stop_loss", sl)?;
                    t.set("sl", sl)?;
                }
                if let Some(tp) = pos.take_profit {
                    t.set("take_profit", tp)?;
                    t.set("tp", tp)?;
                }
                if let Some(bars) = pos.bars {
                    t.set("bars", bars)?;
                }
                Ok(LuaValue::Table(t))
            })
            .map_err(map_lua_err)?,
        )
        .map_err(map_lua_err)?;
    }

    {
        let st = step.clone();
        ctx.set(
            "equity",
            lua.create_function(move |_, ()| Ok(st.borrow().equity))
                .map_err(map_lua_err)?,
        )
        .map_err(map_lua_err)?;
    }

    {
        let inst_clone = inst.clone();
        ctx.set(
            "instrument",
            lua.create_function(move |lua, ()| {
                let t = lua.create_table()?;
                t.set("symbol", inst_clone.symbol.as_str())?;
                t.set("exchange", inst_clone.exchange.as_str())?;
                t.set("price_unit_value", inst_clone.price_unit_value())?;
                if let Some(v) = inst_clone.tick_size {
                    t.set("tick_size", v)?;
                }
                if let Some(v) = inst_clone.point_value {
                    t.set("point_value", v)?;
                }
                if let Some(v) = inst_clone.lot_size {
                    t.set("lot_size", v)?;
                }
                Ok(t)
            })
            .map_err(map_lua_err)?,
        )
        .map_err(map_lua_err)?;
    }

    {
        let st = step.clone();
        ctx.set(
            "buy",
            lua.create_function(move |_, opts: Option<Table>| {
                st.borrow_mut()
                    .actions
                    .push(Action::Buy(parse_order_opts(opts)));
                Ok(())
            })
            .map_err(map_lua_err)?,
        )
        .map_err(map_lua_err)?;
    }

    {
        let st = step.clone();
        ctx.set(
            "sell",
            lua.create_function(move |_, opts: Option<Table>| {
                st.borrow_mut()
                    .actions
                    .push(Action::Sell(parse_order_opts(opts)));
                Ok(())
            })
            .map_err(map_lua_err)?,
        )
        .map_err(map_lua_err)?;
    }

    {
        let st = step.clone();
        ctx.set(
            "close",
            lua.create_function(move |_, opts: Option<Table>| {
                let (qty, close_pct, reason) = match opts {
                    Some(t) => (
                        t.get::<f64>("qty")
                            .ok()
                            .filter(|v| v.is_finite() && *v > 0.0),
                        t.get::<f64>("close_pct")
                            .or_else(|_| t.get::<f64>("pct"))
                            .ok()
                            .filter(|v| v.is_finite() && *v > 0.0),
                        t.get::<String>("reason").unwrap_or_default(),
                    ),
                    None => (None, None, String::new()),
                };
                st.borrow_mut().actions.push(Action::Close {
                    qty,
                    close_pct,
                    reason,
                });
                Ok(())
            })
            .map_err(map_lua_err)?,
        )
        .map_err(map_lua_err)?;
    }

    {
        let st = step.clone();
        ctx.set(
            "set_sl_tp",
            lua.create_function(move |_, args: mlua::MultiValue| {
                let mut iter = args.into_iter();
                let (sl, tp) = match iter.next() {
                    Some(LuaValue::Table(t)) => (
                        t.get::<f64>("sl")
                            .or_else(|_| t.get::<f64>("stop_loss"))
                            .ok(),
                        t.get::<f64>("tp")
                            .or_else(|_| t.get::<f64>("take_profit"))
                            .ok(),
                    ),
                    first => {
                        let to_num = |v: Option<LuaValue>| match v {
                            Some(LuaValue::Number(n)) => Some(n),
                            Some(LuaValue::Integer(i)) => Some(i as f64),
                            _ => None,
                        };
                        (to_num(first), to_num(iter.next()))
                    }
                };
                st.borrow_mut().actions.push(Action::SetSlTp {
                    sl: sl.filter(|v| v.is_finite() && *v > 0.0),
                    tp: tp.filter(|v| v.is_finite() && *v > 0.0),
                });
                Ok(())
            })
            .map_err(map_lua_err)?,
        )
        .map_err(map_lua_err)?;
    }

    if collect_drawings {
        let st = step;
        ctx.set(
            "draw",
            lua.create_function(move |_, t: Table| {
                let ts = st.borrow().bar_ts_ms;
                let t1 = t
                    .get::<i64>("t1_ms")
                    .or_else(|_| t.get::<i64>("t1"))
                    .unwrap_or(ts);
                let p1 = t
                    .get::<f64>("p1")
                    .or_else(|_| t.get::<f64>("price"))
                    .unwrap_or(f64::NAN);
                let t2 = t
                    .get::<i64>("t2_ms")
                    .or_else(|_| t.get::<i64>("t2"))
                    .unwrap_or(t1);
                let p2 = t.get::<f64>("p2").unwrap_or(p1);
                st.borrow_mut().actions.push(Action::Draw(DrawingItem {
                    id: t.get::<String>("id").unwrap_or_default(),
                    kind: t.get::<String>("kind").unwrap_or_else(|_| "line".into()),
                    t1_ms: t1,
                    p1,
                    t2_ms: t2,
                    p2,
                    color: t.get::<String>("color").unwrap_or_default(),
                    label: t.get::<String>("label").unwrap_or_default(),
                    style: t.get::<String>("style").unwrap_or_else(|_| "solid".into()),
                }));
                Ok(())
            })
            .map_err(map_lua_err)?,
        )
        .map_err(map_lua_err)?;
    } else {
        ctx.set(
            "draw",
            lua.create_function(move |_, _opts: Option<Table>| Ok(()))
                .map_err(map_lua_err)?,
        )
        .map_err(map_lua_err)?;
    }

    Ok(ctx)
}
