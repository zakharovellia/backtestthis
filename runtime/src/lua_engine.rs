use crate::artifacts::ArtifactResolver;
use crate::calendar::ExchangeCalendar;
use crate::indicators::NativeIndicator;
use crate::model::{aggregate_bars_with_calendar, timeframe_step_secs, Bar, InstrumentSpec};
use mlua::{
    ChunkMode, Error as LuaError, Function, Lua, LuaOptions, MultiValue, RegistryKey,
    Result as LuaResult, StdLib, Table, UserData, UserDataMethods, Value as LuaValue, VmState,
};
use serde_json::{Map, Value};
use std::cell::RefCell;
use std::collections::{HashMap, VecDeque};
use std::rc::Rc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

pub const LUAU_MEMORY_LIMIT: usize = 16 * 1024 * 1024;
pub const DEFAULT_DAG_CAPACITY: usize = 16_384;
pub const MAX_DAG_CAPACITY: usize = 262_144;
pub const AUTO_HTF_REPLAY_CAP: usize = 15_000;
pub const MAX_REPLAY_BARS: usize = 100_000;

#[derive(Clone)]
pub struct Deadline {
    inner: Arc<DeadlineInner>,
}

struct DeadlineInner {
    soft_ms: u64,
    hard_until: Mutex<Instant>,
    soft_until: Mutex<Instant>,
    tripped: AtomicBool,
    pub cancelled: Arc<AtomicBool>,
}

impl Deadline {
    pub fn new(soft_ms: u64, total_ms: u64) -> Self {
        let now = Instant::now();
        Self {
            inner: Arc::new(DeadlineInner {
                soft_ms,
                hard_until: Mutex::new(now + Duration::from_millis(total_ms)),
                soft_until: Mutex::new(now + Duration::from_secs(3600)),
                tripped: AtomicBool::new(false),
                cancelled: Arc::new(AtomicBool::new(false)),
            }),
        }
    }

    /// Resets the overall wall-clock budget starting from now (e.g. once DB quotes
    /// have finished loading and the actual bar count is known).
    pub fn set_total_budget(&self, total_ms: u64) {
        if self.inner.tripped.load(Ordering::SeqCst) || self.is_cancelled() {
            return;
        }
        if let Ok(mut hard) = self.inner.hard_until.lock() {
            *hard = Instant::now() + Duration::from_millis(total_ms);
        }
    }

    #[cfg(test)]
    pub fn remaining_total_ms(&self) -> u64 {
        if let Ok(hard) = self.inner.hard_until.lock() {
            hard.saturating_duration_since(Instant::now()).as_millis() as u64
        } else {
            0
        }
    }

    pub fn reset_bar(&self) {
        if let Ok(mut until) = self.inner.soft_until.lock() {
            *until = Instant::now() + Duration::from_millis(self.inner.soft_ms);
        }
    }

    pub fn cancel(&self) {
        self.inner.cancelled.store(true, Ordering::SeqCst);
    }

    pub fn is_cancelled(&self) -> bool {
        self.inner.cancelled.load(Ordering::SeqCst)
    }

    pub fn exhausted(&self) -> bool {
        if self.inner.tripped.load(Ordering::SeqCst) || self.is_cancelled() {
            return true;
        }
        let now = Instant::now();
        if let Ok(hard) = self.inner.hard_until.lock() {
            if now >= *hard {
                self.inner.tripped.store(true, Ordering::SeqCst);
                return true;
            }
        }
        if let Ok(soft) = self.inner.soft_until.lock() {
            if now >= *soft {
                self.inner.tripped.store(true, Ordering::SeqCst);
                return true;
            }
        }
        false
    }
}

fn sandboxed_lua(deadline: Deadline) -> Result<Lua, String> {
    let lua = Lua::new_with(
        StdLib::MATH | StdLib::TABLE | StdLib::STRING | StdLib::UTF8,
        LuaOptions::default(),
    )
    .map_err(|e| format!("lua init: {e}"))?;
    {
        let globals = lua.globals();
        for name in [
            "require",
            "loadstring",
            "load",
            "collectgarbage",
            "getfenv",
            "setfenv",
            "dofile",
            "loadfile",
        ] {
            let _ = globals.set(name, LuaValue::Nil);
        }
    }
    let _ = lua.sandbox(true);
    let _ = lua.set_memory_limit(LUAU_MEMORY_LIMIT);
    let globals = lua.globals();
    let _ = globals.set_readonly(true);
    let watchdog = deadline.clone();
    lua.set_interrupt(move |_| {
        if watchdog.exhausted() {
            return Err(LuaError::RuntimeError("deadline_exceeded".to_string()));
        }
        Ok(VmState::Continue)
    });
    Ok(lua)
}

fn load_text(lua: &Lua, name: &str, source: &str) -> Result<Function, String> {
    lua.load(source)
        .set_name(name)
        .set_mode(ChunkMode::Text)
        .into_function()
        .map_err(|e| format!("ошибка компиляции {name}: {e}"))
}

pub fn json_to_lua(lua: &Lua, value: &Value) -> LuaResult<LuaValue> {
    Ok(match value {
        Value::Null => LuaValue::Nil,
        Value::Bool(b) => LuaValue::Boolean(*b),
        Value::Number(n) => {
            if let Some(i) = n.as_i64() {
                if i >= i32::MIN as i64 && i <= i32::MAX as i64 {
                    LuaValue::Integer(i as i32)
                } else {
                    LuaValue::Number(n.as_f64().unwrap_or(0.0))
                }
            } else {
                LuaValue::Number(n.as_f64().unwrap_or(0.0))
            }
        }
        Value::String(s) => LuaValue::String(lua.create_string(s)?),
        Value::Array(items) => {
            let t = lua.create_table()?;
            for (i, item) in items.iter().enumerate() {
                t.set(i + 1, json_to_lua(lua, item)?)?;
            }
            LuaValue::Table(t)
        }
        Value::Object(map) => {
            let t = lua.create_table()?;
            for (k, v) in map {
                if !v.is_null() {
                    t.set(k.as_str(), json_to_lua(lua, v)?)?;
                }
            }
            LuaValue::Table(t)
        }
    })
}

pub fn lua_to_json(value: LuaValue) -> Value {
    match value {
        LuaValue::Nil => Value::Null,
        LuaValue::Boolean(b) => Value::Bool(b),
        LuaValue::Integer(i) => Value::Number(serde_json::Number::from(i as i64)),
        LuaValue::Number(n) => serde_json::Number::from_f64(n)
            .map(Value::Number)
            .unwrap_or(Value::Null),
        LuaValue::String(s) => Value::String(s.to_str().map(|x| x.to_string()).unwrap_or_default()),
        LuaValue::Table(table) => {
            let mut entries: Vec<(LuaValue, LuaValue)> = Vec::new();
            for pair in table.pairs::<LuaValue, LuaValue>() {
                if let Ok((k, v)) = pair {
                    entries.push((k, v));
                }
            }
            let mut int_count = 0usize;
            let mut max_int = 0i64;
            let mut all_int = true;
            for (k, _) in &entries {
                match k {
                    LuaValue::Integer(i) if *i >= 1 => {
                        int_count += 1;
                        if *i as i64 > max_int {
                            max_int = *i as i64;
                        }
                    }
                    LuaValue::Number(n) if n.fract() == 0.0 && *n >= 1.0 => {
                        int_count += 1;
                        if (*n as i64) > max_int {
                            max_int = *n as i64;
                        }
                    }
                    _ => {
                        all_int = false;
                        break;
                    }
                }
            }
            if all_int && !entries.is_empty() && int_count as i64 == max_int {
                let mut arr = vec![Value::Null; max_int as usize];
                for (k, v) in entries {
                    let idx = match k {
                        LuaValue::Integer(i) => i as usize - 1,
                        LuaValue::Number(n) => n as usize - 1,
                        _ => continue,
                    };
                    if idx < arr.len() {
                        arr[idx] = lua_to_json(v);
                    }
                }
                Value::Array(arr)
            } else {
                let mut map = Map::new();
                for (k, v) in entries {
                    let key = match &k {
                        LuaValue::String(s) => {
                            s.to_str().map(|x| x.to_string()).unwrap_or_default()
                        }
                        LuaValue::Integer(i) => i.to_string(),
                        LuaValue::Number(n) => n.to_string(),
                        _ => continue,
                    };
                    map.insert(key, lua_to_json(v));
                }
                Value::Object(map)
            }
        }
        LuaValue::UserData(_) => Value::Null,
        other => Value::String(format!("{other:?}")),
    }
}

fn lua_to_json_state(value: LuaValue) -> Option<Value> {
    match value {
        LuaValue::Nil => None,
        LuaValue::Boolean(b) => Some(Value::Bool(b)),
        LuaValue::Integer(i) => Some(Value::Number(serde_json::Number::from(i as i64))),
        LuaValue::Number(n) => serde_json::Number::from_f64(n).map(Value::Number),
        LuaValue::String(s) => Some(Value::String(
            s.to_str().map(|x| x.to_string()).unwrap_or_default(),
        )),
        LuaValue::Table(table) => {
            let mut entries: Vec<(LuaValue, Value)> = Vec::new();
            for pair in table.pairs::<LuaValue, LuaValue>() {
                if let Ok((k, v)) = pair {
                    if let Some(jv) = lua_to_json_state(v) {
                        entries.push((k, jv));
                    }
                }
            }
            let mut int_count = 0usize;
            let mut max_int = 0i64;
            let mut all_int = true;
            for (k, _) in &entries {
                match k {
                    LuaValue::Integer(i) if *i >= 1 => {
                        int_count += 1;
                        if *i as i64 > max_int {
                            max_int = *i as i64;
                        }
                    }
                    LuaValue::Number(n) if n.fract() == 0.0 && *n >= 1.0 => {
                        int_count += 1;
                        if (*n as i64) > max_int {
                            max_int = *n as i64;
                        }
                    }
                    _ => {
                        all_int = false;
                        break;
                    }
                }
            }
            if all_int && !entries.is_empty() && int_count as i64 == max_int {
                let mut arr = vec![Value::Null; max_int as usize];
                for (k, v) in entries {
                    let idx = match k {
                        LuaValue::Integer(i) => i as usize - 1,
                        LuaValue::Number(n) => n as usize - 1,
                        _ => continue,
                    };
                    if idx < arr.len() {
                        arr[idx] = v;
                    }
                }
                Some(Value::Array(arr))
            } else {
                let mut map = Map::new();
                for (k, v) in entries {
                    let key = match &k {
                        LuaValue::String(s) => {
                            s.to_str().map(|x| x.to_string()).unwrap_or_default()
                        }
                        LuaValue::Integer(i) => i.to_string(),
                        LuaValue::Number(n) => n.to_string(),
                        _ => continue,
                    };
                    map.insert(key, v);
                }
                Some(Value::Object(map))
            }
        }
        LuaValue::UserData(_) | LuaValue::Function(_) => None,
        _ => None,
    }
}

fn canonicalize(v: &Value) -> Value {
    match v {
        Value::Object(m) => {
            let mut keys: Vec<&String> = m.keys().collect();
            keys.sort();
            let mut out = Map::new();
            for k in keys {
                out.insert(k.clone(), canonicalize(&m[k]));
            }
            Value::Object(out)
        }
        Value::Array(a) => Value::Array(a.iter().map(canonicalize).collect()),
        _ => v.clone(),
    }
}

pub struct DagStore {
    pub nodes: Vec<VecDeque<Value>>,
    pub schemas: Vec<Vec<String>>,
    pub capacities: Vec<usize>,
}

impl DagStore {
    fn new() -> Self {
        Self {
            nodes: Vec::new(),
            schemas: Vec::new(),
            capacities: Vec::new(),
        }
    }
    fn register(&mut self, schema: Vec<String>) {
        self.schemas.push(schema);
        self.nodes.push(VecDeque::new());
        self.capacities.push(DEFAULT_DAG_CAPACITY);
    }
    pub fn ensure_capacity(&mut self, idx: usize, min_cap: usize) {
        let clamped = min_cap.clamp(DEFAULT_DAG_CAPACITY, MAX_DAG_CAPACITY);
        if let Some(cap) = self.capacities.get_mut(idx) {
            *cap = (*cap).max(clamped);
        }
    }
    pub fn capacity_of(&self, idx: usize) -> usize {
        self.capacities
            .get(idx)
            .copied()
            .unwrap_or(DEFAULT_DAG_CAPACITY)
    }
    fn push(&mut self, idx: usize, value: Value) {
        let cap = self.capacity_of(idx);
        if let Some(ring) = self.nodes.get_mut(idx) {
            ring.push_back(value);
            while ring.len() > cap {
                ring.pop_front();
            }
        }
    }
}

#[derive(Clone)]
struct IndicatorHandle {
    node: usize,
    store: Rc<RefCell<DagStore>>,
}

impl UserData for IndicatorHandle {
    fn add_methods<M: UserDataMethods<Self>>(methods: &mut M) {
        methods.add_method("len", |_lua, this, ()| -> LuaResult<usize> {
            let store = this.store.borrow();
            Ok(store.nodes.get(this.node).map(|r| r.len()).unwrap_or(0))
        });
        methods.add_method(
            "at",
            |lua, this, (offset, field): (i64, Option<String>)| -> LuaResult<LuaValue> {
                let store = this.store.borrow();
                let ring = store
                    .nodes
                    .get(this.node)
                    .ok_or_else(|| LuaError::RuntimeError("indicator not ready".into()))?;
                let idx = ring.len() as i64 - 1 - offset;
                if idx < 0 {
                    return Ok(LuaValue::Nil);
                }
                let value = &ring[idx as usize];
                match field {
                    None => {
                        if value.is_null() {
                            Ok(LuaValue::Nil)
                        } else {
                            json_to_lua(lua, value)
                        }
                    }
                    Some(field) => {
                        let schema = store.schemas.get(this.node).cloned().unwrap_or_default();
                        if !schema.is_empty() && !schema.contains(&field) {
                            return Err(LuaError::RuntimeError(format!(
                                "у индикатора нет поля {field}, доступные поля: {}",
                                schema.join(", ")
                            )));
                        }
                        match value {
                            Value::Object(map) => match map.get(&field) {
                                None | Some(Value::Null) => Ok(LuaValue::Nil),
                                Some(v) => json_to_lua(lua, v),
                            },
                            Value::Number(_) => Err(LuaError::RuntimeError(format!(
                                "индикатор возвращает одно число, поле {field} недоступно"
                            ))),
                            _ => Ok(LuaValue::Nil),
                        }
                    }
                }
            },
        );
    }
}

/// True when `value` is the very table the method was registered on. Compares
/// raw pointers instead of holding a `Table` handle on purpose: a handle keeps
/// its table in the Lua registry (a GC root), and the Luau GC cannot trace a
/// Rust closure, so `registry -> ctx -> wrapper -> closure -> ctx` would never
/// become garbage.
fn is_self_arg(value: &LuaValue, owner_ptr: usize) -> bool {
    match value {
        LuaValue::Table(t) => t.to_pointer() as usize == owner_ptr,
        _ => false,
    }
}

/// Registers `inner` as a ctx method callable both ways the SDK allows:
/// with a colon (`ctx:position()`) Lua passes the ctx table as the first
/// argument, with a dot (`ctx.position()`) it passes only the declared
/// arguments. Strip that self argument so the bound closure always sees the
/// parameters declared in sdk.d.luau.
fn ctx_method(lua: &Lua, ctx: &Table, inner: Function) -> LuaResult<Function> {
    let owner_ptr = ctx.to_pointer() as usize;
    lua.create_function(move |_lua, mut args: MultiValue| -> LuaResult<MultiValue> {
        if args.front().is_some_and(|v| is_self_arg(v, owner_ptr)) {
            args.pop_front();
        }
        inner.call::<MultiValue>(args)
    })
}

fn make_setup_ctx(
    lua: &Lua,
    builder: Rc<RefCell<BuilderState>>,
    store: Rc<RefCell<DagStore>>,
    params: Map<String, Value>,
    base_tf: String,
    instrument: InstrumentSpec,
) -> LuaResult<Table> {
    let ctx = lua.create_table()?;
    // Also expose parameter values directly on ctx so custom indicators written
    // with either `function M.init(ctx, params)` or `function M.init(params)`
    // (like trading_helper's krechetov_waves.luau) both read params cleanly.
    for (k, v) in &params {
        if k != "param" && k != "indicator" && k != "instrument" && !v.is_null() {
            ctx.set(k.as_str(), json_to_lua(lua, v)?)?;
        }
    }
    let params_param = params.clone();
    let param = lua.create_function(move |lua, name: String| match params_param.get(&name) {
        Some(v) => json_to_lua(lua, v),
        None => Ok(LuaValue::Nil),
    })?;
    ctx.set("param", ctx_method(lua, &ctx, param)?)?;
    let inst_json = instrument.to_lua_json();
    let inst_fn = lua.create_function(move |lua, ()| json_to_lua(lua, &inst_json))?;
    ctx.set("instrument", ctx_method(lua, &ctx, inst_fn)?)?;
    let builder_ind = builder.clone();
    let store_ind = store.clone();
    let base_tf_ind = base_tf.clone();
    let indicator = lua.create_function(
        move |lua,
              (reference, params, opts): (String, Option<Table>, Option<Table>)|
              -> LuaResult<LuaValue> {
            let params_json = params
                .map(|t| lua_to_json(LuaValue::Table(t)))
                .unwrap_or_else(|| Value::Object(Map::new()));
            let params_map = match params_json {
                Value::Object(m) => m,
                _ => Map::new(),
            };
            let mut requested_tf: Option<String> = None;
            let mut opt_alias: Option<String> = None;
            let mut opt_context_bars: Option<usize> = None;
            let mut opt_context_days: Option<usize> = None;
            let mut opt_history_bars: Option<usize> = None;
            if let Some(o) = opts {
                if let Ok(LuaValue::String(s)) = o.get::<LuaValue>("timeframe") {
                    requested_tf = s.to_str().ok().map(|x| x.to_string());
                }
                if let Ok(LuaValue::String(s)) = o
                    .get::<LuaValue>("alias")
                    .or_else(|_| o.get::<LuaValue>("id"))
                {
                    if let Ok(t) = s.to_str() {
                        let trimmed = t.trim();
                        if !trimmed.is_empty() {
                            opt_alias = Some(trimmed.to_string());
                        }
                    }
                }
                if let Ok(v) = o.get::<LuaValue>("context_bars") {
                    opt_context_bars = lua_positive_usize(&v);
                }
                if let Ok(v) = o.get::<LuaValue>("context_days") {
                    opt_context_days = lua_positive_usize(&v);
                }
                if let Ok(v) = o.get::<LuaValue>("history_bars") {
                    opt_history_bars = lua_positive_usize(&v);
                }
            }
            let idx = resolve_indicator(
                lua,
                &builder_ind,
                &store_ind,
                &reference,
                params_map,
                requested_tf.as_deref(),
                opt_alias.as_deref(),
                &base_tf_ind,
            )
            .map_err(LuaError::RuntimeError)?;
            if let Some(hist) = opt_history_bars {
                store_ind.borrow_mut().ensure_capacity(idx, hist);
            }
            if opt_context_bars.is_some() || opt_context_days.is_some() {
                let mut b = builder_ind.borrow_mut();
                let node_tf = b.nodes[idx].tf_secs;
                if let Some(bars) = opt_context_bars {
                    let entry = b.htf_context_bars.entry(node_tf).or_insert(0);
                    *entry = (*entry).max(bars);
                    store_ind
                        .borrow_mut()
                        .ensure_capacity(idx, bars.saturating_add(64));
                }
                if let Some(days) = opt_context_days {
                    let entry = b.htf_context_days.entry(node_tf).or_insert(0);
                    *entry = (*entry).max(days);
                }
            }
            if let Some(frame) = builder_ind.borrow_mut().dep_stack.last_mut() {
                frame.push(idx);
            }
            let handle = IndicatorHandle {
                node: idx,
                store: store_ind.clone(),
            };
            Ok(LuaValue::UserData(lua.create_userdata(handle)?))
        },
    )?;
    ctx.set("indicator", ctx_method(lua, &ctx, indicator)?)?;
    Ok(ctx)
}

fn table_to_map(value: LuaValue) -> Value {
    match value {
        LuaValue::Table(_) => lua_to_json(value),
        _ => Value::Null,
    }
}

fn push_action(actions: &Rc<RefCell<Vec<Value>>>, action: Value) {
    actions.borrow_mut().push(action);
}

fn build_enter_action(
    opts: Option<Table>,
    order_type: &str,
    price_keys: &[&str],
    include_null_price: bool,
) -> Value {
    let map = opts
        .map(|t| table_to_map(LuaValue::Table(t)))
        .unwrap_or(Value::Null);
    let mut action = Map::new();
    action.insert("action".into(), Value::String("enter".into()));
    action.insert("order_type".into(), Value::String(order_type.to_string()));
    action.insert(
        "side".into(),
        Value::String(
            map.get("side")
                .and_then(|v| v.as_str())
                .unwrap_or("long")
                .to_string(),
        ),
    );
    let price = price_keys
        .iter()
        .find_map(|k| map.get(*k))
        .cloned()
        .unwrap_or(Value::Null);
    if !price.is_null() || include_null_price {
        action.insert("price".into(), price);
    }
    for key in [
        "stop_loss",
        "take_profit",
        "reason",
        "id",
        "oco_group",
        "ttl",
        "bars_ttl",
        "tif",
        "qty",
        "size_pct",
        "risk_pct",
    ] {
        if let Some(v) = map.get(key) {
            action.insert(key.to_string(), v.clone());
        }
    }
    Value::Object(action)
}

fn make_trade_ctx(
    lua: &Lua,
    params: Map<String, Value>,
    position: Option<Value>,
    working_orders: &[Value],
    instrument: &InstrumentSpec,
    actions: Rc<RefCell<Vec<Value>>>,
) -> LuaResult<Table> {
    let ctx = lua.create_table()?;
    let params_param = params;
    let param = lua.create_function(move |lua, name: String| match params_param.get(&name) {
        Some(v) => json_to_lua(lua, v),
        None => Ok(LuaValue::Nil),
    })?;
    ctx.set("param", ctx_method(lua, &ctx, param)?)?;
    let inst_json = instrument.to_lua_json();
    let inst_fn = lua.create_function(move |lua, ()| json_to_lua(lua, &inst_json))?;
    ctx.set("instrument", ctx_method(lua, &ctx, inst_fn)?)?;
    let position_c = position;
    let position_fn = lua.create_function(move |lua, ()| match &position_c {
        Some(v) => json_to_lua(lua, v),
        None => Ok(LuaValue::Nil),
    })?;
    ctx.set("position", ctx_method(lua, &ctx, position_fn)?)?;
    let orders_val = Value::Array(working_orders.to_vec());
    let orders_fn = lua.create_function(move |lua, ()| json_to_lua(lua, &orders_val))?;
    ctx.set("orders", ctx_method(lua, &ctx, orders_fn)?)?;

    let a = actions.clone();
    let enter_fn = lua.create_function(
        move |_lua, (opts, order_type): (Option<Table>, Option<String>)| -> LuaResult<()> {
            let kind = order_type.unwrap_or_else(|| "market".to_string());
            push_action(
                &a,
                build_enter_action(
                    opts,
                    &kind,
                    &["price", "trigger_price", "limit_price"],
                    false,
                ),
            );
            Ok(())
        },
    )?;
    let a = actions.clone();
    let enter_market = lua.create_function(move |_lua, opts: Option<Table>| -> LuaResult<()> {
        push_action(&a, build_enter_action(opts, "market", &["price"], false));
        Ok(())
    })?;
    let a = actions.clone();
    let order_stop = lua.create_function(move |_lua, opts: Option<Table>| -> LuaResult<()> {
        push_action(
            &a,
            build_enter_action(opts, "stop", &["price", "trigger_price"], true),
        );
        Ok(())
    })?;
    let a = actions.clone();
    let order_limit = lua.create_function(move |_lua, opts: Option<Table>| -> LuaResult<()> {
        push_action(
            &a,
            build_enter_action(opts, "limit", &["price", "limit_price"], true),
        );
        Ok(())
    })?;
    let exit_actions = actions.clone();
    let exit_market = lua.create_function(move |_lua, opts: Option<Table>| -> LuaResult<()> {
        let map = opts
            .map(|t| table_to_map(LuaValue::Table(t)))
            .unwrap_or(Value::Null);
        let mut action = Map::new();
        action.insert("action".into(), Value::String("exit".into()));
        action.insert("order_type".into(), Value::String("market".into()));
        for key in ["reason", "price", "qty", "close_pct"] {
            if let Some(v) = map.get(key) {
                action.insert(key.to_string(), v.clone());
            }
        }
        push_action(&exit_actions, Value::Object(action));
        Ok(())
    })?;
    let cancel_actions = actions.clone();
    let cancel_orders =
        lua.create_function(move |_lua, arg: Option<LuaValue>| -> LuaResult<()> {
            let mut action = Map::new();
            action.insert("action".into(), Value::String("cancel_orders".into()));
            match arg {
                Some(LuaValue::String(s)) => {
                    if let Ok(id) = s.to_str() {
                        if !id.trim().is_empty() {
                            action.insert("id".into(), Value::String(id.trim().to_string()));
                        }
                    }
                }
                Some(LuaValue::Table(t)) => {
                    let map = table_to_map(LuaValue::Table(t));
                    for key in ["id", "oco_group"] {
                        if let Some(v) = map.get(key) {
                            if !v.is_null() {
                                action.insert(key.to_string(), v.clone());
                            }
                        }
                    }
                }
                _ => {}
            }
            push_action(&cancel_actions, Value::Object(action));
            Ok(())
        })?;
    let be_actions = actions.clone();
    let move_sl_be = lua.create_function(move |_lua, opts: Option<Table>| -> LuaResult<()> {
        let map = opts
            .map(|t| table_to_map(LuaValue::Table(t)))
            .unwrap_or(Value::Null);
        let mut action = Map::new();
        action.insert("action".into(), Value::String("move_sl_be".into()));
        for key in ["reason", "buffer_pct"] {
            if let Some(v) = map.get(key) {
                action.insert(key.to_string(), v.clone());
            }
        }
        push_action(&be_actions, Value::Object(action));
        Ok(())
    })?;
    let stop_actions = actions.clone();
    let move_stop = lua.create_function(move |_lua, opts: Option<Table>| -> LuaResult<()> {
        let map = opts
            .map(|t| table_to_map(LuaValue::Table(t)))
            .unwrap_or(Value::Null);
        let mut action = Map::new();
        action.insert("action".into(), Value::String("modify_sl_tp".into()));
        for key in ["stop_loss", "take_profit", "reason"] {
            if let Some(v) = map.get(key) {
                action.insert(key.to_string(), v.clone());
            }
        }
        push_action(&stop_actions, Value::Object(action));
        Ok(())
    })?;
    let wave_actions = actions.clone();
    let emit_wave = lua.create_function(move |_lua, seg: Option<Table>| -> LuaResult<()> {
        let map = seg
            .map(|t| table_to_map(LuaValue::Table(t)))
            .unwrap_or(Value::Null);
        if map.is_object() {
            push_action(
                &wave_actions,
                serde_json::json!({"action": "emit_wave", "segment": map}),
            );
        }
        Ok(())
    })?;
    let draw_actions = actions;
    let draw = lua.create_function(move |_lua, prim: Option<Table>| -> LuaResult<()> {
        let map = prim
            .map(|t| table_to_map(LuaValue::Table(t)))
            .unwrap_or(Value::Null);
        if map.is_object() {
            push_action(
                &draw_actions,
                serde_json::json!({"action": "draw", "primitive": map}),
            );
        }
        Ok(())
    })?;
    ctx.set("enter", ctx_method(lua, &ctx, enter_fn)?)?;
    ctx.set("enter_market", ctx_method(lua, &ctx, enter_market)?)?;
    ctx.set("order_stop", ctx_method(lua, &ctx, order_stop)?)?;
    ctx.set("order_limit", ctx_method(lua, &ctx, order_limit)?)?;
    ctx.set("exit", ctx_method(lua, &ctx, exit_market.clone())?)?;
    ctx.set("exit_market", ctx_method(lua, &ctx, exit_market)?)?;
    ctx.set(
        "cancel_order",
        ctx_method(lua, &ctx, cancel_orders.clone())?,
    )?;
    ctx.set("cancel_orders", ctx_method(lua, &ctx, cancel_orders)?)?;
    ctx.set("move_sl_be", ctx_method(lua, &ctx, move_sl_be)?)?;
    ctx.set("move_stop", ctx_method(lua, &ctx, move_stop)?)?;
    ctx.set("emit_wave", ctx_method(lua, &ctx, emit_wave)?)?;
    ctx.set("draw", ctx_method(lua, &ctx, draw)?)?;
    Ok(ctx)
}

struct CustomNode {
    update: RegistryKey,
    state: RegistryKey,
}

struct NodeRuntime {
    code: String,
    alias: String,
    tf_secs: i64,
    native: Option<NativeIndicator>,
    custom: Option<CustomNode>,
    deps: Vec<usize>,
    min_bars: usize,
    output_keys: Vec<String>,
}

struct BuilderState {
    resolver: ArtifactResolver,
    nodes: Vec<NodeRuntime>,
    cache: HashMap<String, usize>,
    active_stack: Vec<String>,
    base_step_secs: i64,
    resolved_deps: Map<String, Value>,
    dep_stack: Vec<Vec<usize>>,
    indicator_params: Map<String, Value>,
    instrument: InstrumentSpec,
    htf_context_bars: HashMap<i64, usize>,
    htf_context_days: HashMap<i64, usize>,
}

fn lua_positive_usize(v: &LuaValue) -> Option<usize> {
    match v {
        LuaValue::Integer(n) if *n > 0 => Some(*n as usize),
        LuaValue::Number(n) if n.is_finite() && *n > 0.0 => Some(n.floor() as usize),
        _ => None,
    }
}

fn lua_non_negative_usize(v: &LuaValue) -> Option<usize> {
    match v {
        LuaValue::Integer(n) if *n >= 0 => Some(*n as usize),
        LuaValue::Number(n) if n.is_finite() && *n >= 0.0 => Some(n.floor() as usize),
        _ => None,
    }
}

fn parse_meta_tf_map(meta: &Table, field: &str) -> Result<HashMap<i64, usize>, String> {
    let mut out = HashMap::new();
    let Ok(LuaValue::Table(tbl)) = meta.get::<LuaValue>(field) else {
        return Ok(out);
    };
    for pair in tbl.pairs::<LuaValue, LuaValue>() {
        let Ok((k, v)) = pair else { continue };
        let LuaValue::String(ks) = k else { continue };
        let Ok(tf_str) = ks.to_str() else { continue };
        let step = timeframe_step_secs(tf_str.trim())?;
        if let Some(n) = lua_positive_usize(&v) {
            let entry = out.entry(step).or_insert(0);
            *entry = (*entry).max(n);
        }
    }
    Ok(out)
}

/// Merges dashboard overrides for one indicator into the params its strategy
/// asked for: the override wins per key, the strategy value stays for keys the
/// dashboard did not send. Lookup priority avoids multi-instance collisions:
///   1. explicit `alias` (from `ctx:indicator(..., { alias = "fast_sma" })`)
///   2. `"<code>@<tf>"` (e.g. `"sma@1h"`)
///   3. indicator `code` / bare reference (legacy single-instance compatibility)
fn merge_indicator_params(
    params: Map<String, Value>,
    overrides: &Map<String, Value>,
    reference: &str,
    code: &str,
    alias: Option<&str>,
    tf: &str,
) -> Map<String, Value> {
    let bare = reference
        .strip_prefix("custom:")
        .unwrap_or(reference)
        .split_once('@')
        .map(|(c, _)| c)
        .unwrap_or_else(|| reference.strip_prefix("custom:").unwrap_or(reference));
    let code_tf = format!("{code}@{tf}");
    let bare_tf = format!("{bare}@{tf}");
    let picked = alias
        .filter(|a| !a.is_empty())
        .and_then(|a| overrides.get(a))
        .or_else(|| overrides.get(&code_tf))
        .or_else(|| overrides.get(&bare_tf))
        .or_else(|| overrides.get(code))
        .or_else(|| overrides.get(bare));
    let Some(Value::Object(overrides)) = picked else {
        return params;
    };
    let mut merged = params;
    for (key, value) in overrides {
        if !value.is_null() {
            merged.insert(key.clone(), value.clone());
        }
    }
    merged
}

#[allow(clippy::too_many_arguments)]
fn resolve_indicator(
    lua: &Lua,
    builder_rc: &Rc<RefCell<BuilderState>>,
    store_rc: &Rc<RefCell<DagStore>>,
    reference: &str,
    params: Map<String, Value>,
    requested_tf: Option<&str>,
    alias: Option<&str>,
    base_tf: &str,
) -> Result<usize, String> {
    let artifact = {
        let b = builder_rc.borrow();
        b.resolver.resolve(reference)?
    };
    let tf = requested_tf.unwrap_or(base_tf).to_string();
    let tf_secs = timeframe_step_secs(&tf)?;
    let base_step = { builder_rc.borrow().base_step_secs };
    if tf_secs < base_step {
        return Err(format!("таймфрейм {tf} ниже базового таймфрейма {base_tf}"));
    }
    let params = {
        let b = builder_rc.borrow();
        merge_indicator_params(
            params,
            &b.indicator_params,
            reference,
            &artifact.code,
            alias,
            &tf,
        )
    };
    let canonical_params = canonicalize(&Value::Object(params.clone()));
    let params_str = serde_json::to_string(&canonical_params).unwrap_or_default();
    let code = artifact.code.clone();
    let node_alias = alias.filter(|a| !a.is_empty()).unwrap_or(&code).to_string();

    if artifact.is_native {
        let key = format!("native:{code}:{tf}:{params_str}");
        if let Some(idx) = builder_rc.borrow().cache.get(&key).copied() {
            return Ok(idx);
        }
        let native = NativeIndicator::build(&code, &params)?;
        let output_keys: Vec<String> = native.output_keys().iter().map(|s| s.to_string()).collect();
        let min_bars = native.min_bars();
        let idx = builder_rc.borrow().nodes.len();
        store_rc.borrow_mut().register(output_keys.clone());
        let mut b = builder_rc.borrow_mut();
        b.nodes.push(NodeRuntime {
            code: code.clone(),
            alias: node_alias,
            tf_secs,
            native: Some(native),
            custom: None,
            deps: Vec::new(),
            min_bars,
            output_keys: output_keys.clone(),
        });
        b.cache.insert(key, idx);
        b.resolved_deps.insert(code, Value::Null);
        return Ok(idx);
    }

    let source = artifact
        .source
        .clone()
        .ok_or_else(|| format!("у индикатора {code} нет исходника"))?;
    let version_hash = artifact
        .version_hash
        .clone()
        .unwrap_or_else(|| "draft".to_string());
    let key = format!("luau:{code}@{version_hash}:{tf}:{params_str}");
    if let Some(idx) = builder_rc.borrow().cache.get(&key).copied() {
        return Ok(idx);
    }
    if builder_rc.borrow().active_stack.contains(&key) {
        return Err(format!("цикл в зависимостях индикаторов: {code}"));
    }
    builder_rc.borrow_mut().active_stack.push(key.clone());

    let result: Result<usize, String> = (|| {
        let func = load_text(lua, &code, &source)?;
        let module: Table = func
            .call(())
            .map_err(|e| format!("ошибка модуля индикатора {code}: {e}"))?;
        let mut output_keys = artifact.outputs.clone();
        let mut declared_min_bars = artifact.min_bars;
        let mut effective_params = defaults_from_schema(&artifact.params_schema);
        if let Ok(LuaValue::Table(meta)) = module.get::<LuaValue>("meta") {
            if let Ok(LuaValue::Table(outputs)) = meta.get::<LuaValue>("outputs") {
                let mut parsed = Vec::new();
                for item in outputs.sequence_values::<LuaValue>() {
                    match item {
                        Ok(LuaValue::String(s)) => {
                            if let Ok(t) = s.to_str() {
                                parsed.push(t.to_string());
                            }
                        }
                        Ok(LuaValue::Table(t)) => {
                            if let Ok(LuaValue::String(k)) = t.get::<LuaValue>("key") {
                                if let Ok(ks) = k.to_str() {
                                    parsed.push(ks.to_string());
                                }
                            }
                        }
                        _ => {}
                    }
                }
                if !parsed.is_empty() {
                    output_keys = parsed;
                }
            }
            if let Ok(params_val) = meta.get::<LuaValue>("params") {
                for (k, v) in defaults_from_schema(&lua_to_json(params_val)) {
                    effective_params.entry(k).or_insert(v);
                }
            }
            if let Ok(LuaValue::Integer(n)) = meta.get::<LuaValue>("min_bars") {
                declared_min_bars = declared_min_bars.max(n.max(0) as usize);
            }
        }
        for (k, v) in &params {
            if !v.is_null() {
                effective_params.insert(k.clone(), v.clone());
            }
        }
        if let Ok(LuaValue::Integer(n)) = module.get::<LuaValue>("min_bars") {
            declared_min_bars = declared_min_bars.max(n.max(0) as usize);
        }
        if output_keys.is_empty() {
            output_keys.push("value".to_string());
        }
        let update: Function = module
            .get("update")
            .map_err(|_| format!("у индикатора {code} нет функции update"))?;
        let init: Option<Function> = module.get("init").ok();
        builder_rc.borrow_mut().dep_stack.push(Vec::new());
        let ind_instrument = builder_rc.borrow().instrument.clone();
        let ctx = make_setup_ctx(
            lua,
            builder_rc.clone(),
            store_rc.clone(),
            effective_params.clone(),
            base_tf.to_string(),
            ind_instrument,
        )
        .map_err(|e| e.to_string())?;
        let params_lua =
            json_to_lua(lua, &Value::Object(effective_params)).map_err(|e| e.to_string())?;
        let state_val: LuaValue = match init {
            Some(f) => f
                .call((ctx, params_lua))
                .map_err(|e| format!("ошибка init индикатора {code}: {e}"))?,
            None => LuaValue::Nil,
        };
        let state_key = lua
            .create_registry_value(state_val)
            .map_err(|e| e.to_string())?;
        let update_key = lua
            .create_registry_value(update)
            .map_err(|e| e.to_string())?;
        let deps: Vec<usize> = builder_rc.borrow_mut().dep_stack.pop().unwrap_or_default();
        let idx = builder_rc.borrow().nodes.len();
        store_rc.borrow_mut().register(output_keys.clone());
        let mut b = builder_rc.borrow_mut();
        b.nodes.push(NodeRuntime {
            code: code.clone(),
            alias: node_alias,
            tf_secs,
            native: None,
            custom: Some(CustomNode {
                update: update_key,
                state: state_key,
            }),
            deps,
            min_bars: declared_min_bars,
            output_keys: output_keys.clone(),
        });
        b.cache.insert(key.clone(), idx);
        b.resolved_deps.insert(
            format!("{code}@{version_hash}"),
            Value::String(version_hash.clone()),
        );
        Ok(idx)
    })();
    builder_rc.borrow_mut().active_stack.pop();
    result
}

pub struct RootSpec {
    pub reference: String,
    pub params: Map<String, Value>,
    pub timeframe: Option<String>,
}

/// Resolves the strategy's declared working timeframe from `M.meta`:
/// prefers singular `M.meta.timeframe`, falling back to legacy `M.meta.timeframes`.
fn meta_declared_timeframe(meta: &Table) -> Option<String> {
    if let Ok(LuaValue::String(s)) = meta.get::<LuaValue>("timeframe") {
        if let Ok(tf) = s.to_str() {
            let trimmed = tf.trim();
            if !trimmed.is_empty() && timeframe_step_secs(trimmed).is_ok() {
                return Some(trimmed.to_string());
            }
        }
    }
    let raw = meta.get::<LuaValue>("timeframes").ok()?;
    let candidate = match raw {
        LuaValue::String(s) => s.to_str().ok()?.trim().to_string(),
        LuaValue::Table(t) => t
            .sequence_values::<LuaValue>()
            .filter_map(|item| match item.ok()? {
                LuaValue::String(s) => s.to_str().ok().map(|x| x.trim().to_string()),
                _ => None,
            })
            .find(|s| !s.is_empty())?,
        _ => return None,
    };
    if timeframe_step_secs(&candidate).is_ok() {
        Some(candidate)
    } else {
        None
    }
}

pub struct Program {
    pub lua: Lua,
    pub nodes: Vec<NodeRuntime>,
    pub store: Rc<RefCell<DagStore>>,
    on_bar: Option<RegistryKey>,
    state_key: Option<RegistryKey>,
    pub params: Map<String, Value>,
    pub instrument: InstrumentSpec,
    pub warmup_bars: usize,
    declared_warmup: usize,
    pub declared_replay_bars: Option<usize>,
    node_warmup: Vec<usize>,
    pub htf_context_bars: HashMap<i64, usize>,
    pub htf_context_days: HashMap<i64, usize>,
    pub base_step_secs: i64,
    pub base_tf: String,
    pub deadline: Deadline,
    pub manifest: Vec<Value>,
    pub resolved_deps: Map<String, Value>,
    pub roots: Vec<usize>,
    pub calendar: Option<ExchangeCalendar>,
    external_daily_bars: Vec<Bar>,
    htf_bars: HashMap<i64, Vec<(Bar, i64)>>,
    htf_pos: Vec<usize>,
}

impl Program {
    #[allow(clippy::too_many_arguments)]
    pub fn build_strategy(
        resolver: ArtifactResolver,
        base_tf: &str,
        source: &str,
        params: Map<String, Value>,
        indicator_params: Map<String, Value>,
        declared_warmup: usize,
        soft_ms: u64,
        total_ms: u64,
    ) -> Result<Self, String> {
        Self::build_strategy_with_options(
            resolver,
            base_tf,
            None,
            source,
            params,
            indicator_params,
            InstrumentSpec::default(),
            declared_warmup,
            HashMap::new(),
            soft_ms,
            total_ms,
        )
    }

    #[allow(clippy::too_many_arguments)]
    pub fn build_strategy_with_options(
        resolver: ArtifactResolver,
        base_tf: &str,
        override_tf: Option<&str>,
        source: &str,
        params: Map<String, Value>,
        indicator_params: Map<String, Value>,
        instrument: InstrumentSpec,
        declared_warmup: usize,
        context_bars_override: HashMap<String, usize>,
        soft_ms: u64,
        total_ms: u64,
    ) -> Result<Self, String> {
        let deadline = Deadline::new(soft_ms, total_ms);
        let lua = sandboxed_lua(deadline.clone())?;
        let func = load_text(&lua, "strategy", source)?;
        let module: Table = func
            .call(())
            .map_err(|e| format!("ошибка выполнения стратегии: {e}"))?;
        let on_bar: Function = module
            .get("on_bar")
            .map_err(|_| "у стратегии нет on_bar".to_string())?;
        let init: Option<Function> = module.get("init").ok();
        let mut strategy_declared = declared_warmup;
        let mut declared_replay_bars: Option<usize> = None;
        let mut declared_history_bars: usize = 0;
        let mut effective_params = Map::new();
        let mut effective_base_tf = base_tf.to_string();
        let mut meta_context_bars: HashMap<i64, usize> = HashMap::new();
        let mut meta_context_days: HashMap<i64, usize> = HashMap::new();
        if let Ok(LuaValue::Table(meta)) = module.get::<LuaValue>("meta") {
            if let Ok(LuaValue::Integer(n)) = meta.get::<LuaValue>("warmup_bars") {
                strategy_declared = strategy_declared.max(n.max(0) as usize);
            }
            if let Ok(v) = meta.get::<LuaValue>("replay_bars") {
                if let Some(n) = lua_non_negative_usize(&v) {
                    declared_replay_bars = Some(n.min(MAX_REPLAY_BARS));
                }
            }
            if let Ok(v) = meta.get::<LuaValue>("history_bars") {
                if let Some(n) = lua_positive_usize(&v) {
                    declared_history_bars = declared_history_bars.max(n.min(MAX_DAG_CAPACITY));
                }
            }
            if let Ok(params_val) = meta.get::<LuaValue>("params") {
                effective_params = defaults_from_schema(&lua_to_json(params_val));
            }
            if let Some(tf) = meta_declared_timeframe(&meta) {
                effective_base_tf = tf;
            }
            meta_context_bars = parse_meta_tf_map(&meta, "context_bars")?;
            meta_context_days = parse_meta_tf_map(&meta, "context_days")?;
        }
        if let Some(tf) = override_tf.map(str::trim).filter(|s| !s.is_empty()) {
            timeframe_step_secs(tf)?;
            effective_base_tf = tf.to_string();
        }
        for (tf_key, bars) in context_bars_override {
            let step = timeframe_step_secs(tf_key.trim())?;
            if bars > 0 {
                meta_context_bars.insert(step, bars);
            }
        }
        for (k, v) in params {
            if !v.is_null() {
                effective_params.insert(k, v);
            }
        }
        if let Ok(LuaValue::Integer(n)) = module.get::<LuaValue>("warmup_bars") {
            strategy_declared = strategy_declared.max(n.max(0) as usize);
        }
        let store = Rc::new(RefCell::new(DagStore::new()));
        let base_step_secs = timeframe_step_secs(&effective_base_tf)?;
        let builder = Rc::new(RefCell::new(BuilderState {
            resolver,
            nodes: Vec::new(),
            cache: HashMap::new(),
            active_stack: Vec::new(),
            base_step_secs,
            resolved_deps: Map::new(),
            dep_stack: Vec::new(),
            indicator_params,
            instrument: instrument.clone(),
            htf_context_bars: meta_context_bars,
            htf_context_days: meta_context_days,
        }));
        builder.borrow_mut().dep_stack.push(Vec::new());
        let ctx = make_setup_ctx(
            &lua,
            builder.clone(),
            store.clone(),
            effective_params.clone(),
            effective_base_tf.clone(),
            instrument.clone(),
        )
        .map_err(|e| e.to_string())?;
        let state_val: LuaValue = match init {
            Some(f) => f
                .call(ctx)
                .map_err(|e| format!("ошибка init стратегии: {e}"))?,
            None => LuaValue::Nil,
        };
        let _ = builder.borrow_mut().dep_stack.pop();
        let state_key = lua
            .create_registry_value(state_val)
            .map_err(|e| e.to_string())?;
        let on_bar_key = lua
            .create_registry_value(on_bar)
            .map_err(|e| e.to_string())?;
        let mut program = Self::finish(
            lua,
            store,
            builder,
            base_step_secs,
            &effective_base_tf,
            effective_params,
            instrument,
            deadline,
            strategy_declared,
            declared_replay_bars,
            declared_history_bars,
            Some(on_bar_key),
            Some(state_key),
            Vec::new(),
        )?;
        program.session_manifest();
        Ok(program)
    }

    pub fn build_indicators(
        resolver: ArtifactResolver,
        base_tf: &str,
        roots_spec: Vec<RootSpec>,
        soft_ms: u64,
        total_ms: u64,
    ) -> Result<Self, String> {
        let deadline = Deadline::new(soft_ms, total_ms);
        let lua = sandboxed_lua(deadline.clone())?;
        let store = Rc::new(RefCell::new(DagStore::new()));
        let base_step_secs = timeframe_step_secs(base_tf)?;
        let builder = Rc::new(RefCell::new(BuilderState {
            resolver,
            nodes: Vec::new(),
            cache: HashMap::new(),
            active_stack: Vec::new(),
            base_step_secs,
            resolved_deps: Map::new(),
            dep_stack: Vec::new(),
            indicator_params: Map::new(),
            instrument: InstrumentSpec::default(),
            htf_context_bars: HashMap::new(),
            htf_context_days: HashMap::new(),
        }));
        let mut roots = Vec::new();
        for root in roots_spec {
            let idx = resolve_indicator(
                &lua,
                &builder,
                &store,
                &root.reference,
                root.params,
                root.timeframe.as_deref(),
                None,
                base_tf,
            )?;
            roots.push(idx);
        }
        Self::finish(
            lua,
            store,
            builder,
            base_step_secs,
            base_tf,
            Map::new(),
            InstrumentSpec::default(),
            deadline,
            0,
            None,
            0,
            None,
            None,
            roots,
        )
    }

    #[allow(clippy::too_many_arguments)]
    fn finish(
        lua: Lua,
        store: Rc<RefCell<DagStore>>,
        builder: Rc<RefCell<BuilderState>>,
        base_step_secs: i64,
        base_tf: &str,
        params: Map<String, Value>,
        instrument: InstrumentSpec,
        deadline: Deadline,
        declared_warmup: usize,
        declared_replay_bars: Option<usize>,
        declared_history_bars: usize,
        on_bar: Option<RegistryKey>,
        state_key: Option<RegistryKey>,
        roots: Vec<usize>,
    ) -> Result<Self, String> {
        let (nodes, resolved_deps, htf_context_bars, htf_context_days) = {
            let mut b = builder.borrow_mut();
            (
                std::mem::take(&mut b.nodes),
                b.resolved_deps.clone(),
                std::mem::take(&mut b.htf_context_bars),
                std::mem::take(&mut b.htf_context_days),
            )
        };
        // Warmup per node in own timeframe.
        let mut node_warmup = vec![0usize; nodes.len()];
        for (i, node) in nodes.iter().enumerate() {
            let mut conv_max = 0usize;
            for &dep in &node.deps {
                let dep_node = &nodes[dep];
                let dep_w = node_warmup[dep];
                let conv = if dep_node.tf_secs == node.tf_secs {
                    dep_w
                } else {
                    ((dep_w as i64 * dep_node.tf_secs + node.tf_secs - 1) / node.tf_secs) as usize
                };
                conv_max = conv_max.max(conv);
            }
            node_warmup[i] = node.min_bars + conv_max;
        }
        {
            let mut st = store.borrow_mut();
            for (i, node) in nodes.iter().enumerate() {
                let ctx_for_tf = htf_context_bars.get(&node.tf_secs).copied().unwrap_or(0);
                let needed = node_warmup[i]
                    .max(ctx_for_tf)
                    .saturating_add(64)
                    .max(declared_history_bars);
                st.ensure_capacity(i, needed);
            }
        }
        let total_warmup =
            Self::compute_warmup_bars(&nodes, &node_warmup, declared_warmup, base_step_secs, false);
        let mut seen_aliases: std::collections::HashSet<String> = std::collections::HashSet::new();
        let manifest = nodes
            .iter()
            .enumerate()
            .map(|(i, n)| {
                let tf_label = if n.tf_secs == base_step_secs {
                    base_tf.to_string()
                } else {
                    n.tf_secs.to_string()
                };
                let alias_label = if seen_aliases.insert(n.alias.clone()) {
                    n.alias.clone()
                } else {
                    format!("{}#{}", n.alias, i)
                };
                serde_json::json!({
                    "alias": alias_label,
                    "code": n.code,
                    "timeframe": tf_label,
                    "outputs": n.output_keys,
                    "min_bars": n.min_bars,
                })
            })
            .collect();
        Ok(Self {
            lua,
            nodes,
            store,
            on_bar,
            state_key,
            params,
            instrument,
            warmup_bars: total_warmup,
            declared_warmup,
            declared_replay_bars,
            node_warmup,
            htf_context_bars,
            htf_context_days,
            base_step_secs,
            base_tf: base_tf.to_string(),
            deadline,
            manifest,
            resolved_deps,
            roots,
            calendar: None,
            external_daily_bars: Vec::new(),
            htf_bars: HashMap::new(),
            htf_pos: Vec::new(),
        })
    }

    fn compute_warmup_bars(
        nodes: &[NodeRuntime],
        node_warmup: &[usize],
        declared_warmup: usize,
        base_step_secs: i64,
        has_external_daily: bool,
    ) -> usize {
        let mut total = declared_warmup;
        for (i, node) in nodes.iter().enumerate() {
            if has_external_daily && base_step_secs < 86_400 && node.tf_secs >= 86_400 {
                continue;
            }
            let w = node_warmup[i];
            let conv = if node.tf_secs == base_step_secs {
                w
            } else {
                ((w as i64 * node.tf_secs + base_step_secs - 1) / base_step_secs) as usize
            };
            total = total.max(conv);
        }
        total
    }

    pub fn set_calendar(&mut self, calendar: Option<ExchangeCalendar>) {
        self.calendar = calendar;
    }

    /// Returns `(daily_bars_needed, calendar_days_needed)` when the strategy
    /// runs on an intraday base timeframe and needs `1D` HTF indicators/context.
    pub fn needs_daily_htf(&self) -> Option<(usize, usize)> {
        if self.base_step_secs >= 86_400 {
            return None;
        }
        let mut max_bars = 0usize;
        let mut has_daily = false;
        for (i, node) in self.nodes.iter().enumerate() {
            if node.tf_secs >= 86_400 {
                has_daily = true;
                max_bars = max_bars.max(self.node_warmup[i]);
            }
        }
        if let Some(&bars) = self.htf_context_bars.get(&86_400) {
            has_daily = true;
            max_bars = max_bars.max(bars);
        }
        let days = self.htf_context_days.get(&86_400).copied().unwrap_or(0);
        if days > 0 {
            has_daily = true;
        }
        if has_daily {
            Some((max_bars.max(2), days))
        } else {
            None
        }
    }

    /// Attaches preloaded `1D` bars from `quotes(interval = '1D')` so intraday
    /// strategies get full multi-month daily context without loading months of M1 bars.
    pub fn set_external_daily_bars(&mut self, bars: Vec<Bar>) {
        let has_daily = !bars.is_empty();
        self.external_daily_bars = bars;
        self.warmup_bars = Self::compute_warmup_bars(
            &self.nodes,
            &self.node_warmup,
            self.declared_warmup,
            self.base_step_secs,
            has_daily,
        );
    }

    /// Required pre-window base bars covering indicator warmup and explicit
    /// `context_bars` for the base timeframe and all intraday HTF timeframes.
    pub fn required_base_pre_bars(&self) -> usize {
        let mut pre = self.warmup_bars;
        for (&tf, &bars) in &self.htf_context_bars {
            if self.base_step_secs < 86_400 && tf >= 86_400 && !self.external_daily_bars.is_empty()
            {
                continue;
            }
            let conv = if tf <= self.base_step_secs {
                bars
            } else {
                ((bars as i64 * tf + self.base_step_secs - 1) / self.base_step_secs) as usize
            };
            pre = pre.max(conv);
        }
        pre
    }

    /// Computes how many pre-window base bars should be replayed silently through
    /// `on_bar` after indicator warmup so stateful strategies (e.g. multi-swing
    /// wave patterns on H1 tracked from M1) have warm internal state at `date_from`.
    ///
    /// - If the strategy explicitly declares `M.meta.replay_bars`, that value wins
    ///   (including `0` for stateless strategies), capped at `MAX_REPLAY_BARS`.
    /// - Otherwise, starts at `default_replay_bars` (350) and automatically scales
    ///   by the highest intraday HTF ratio (capped at `AUTO_HTF_REPLAY_CAP`, e.g.
    ///   15 000 M1 bars = 250 H1 bars) when intraday HTF nodes/context are present.
    pub fn recommended_replay_bars(&self, default_replay_bars: usize) -> usize {
        if let Some(declared) = self.declared_replay_bars {
            return declared.min(MAX_REPLAY_BARS);
        }
        let mut max_intraday_htf = self.base_step_secs;
        for node in &self.nodes {
            if node.tf_secs > max_intraday_htf && node.tf_secs < 86_400 {
                max_intraday_htf = node.tf_secs;
            }
        }
        for &tf in self.htf_context_bars.keys() {
            if tf > max_intraday_htf && tf < 86_400 {
                max_intraday_htf = tf;
            }
        }
        if max_intraday_htf > self.base_step_secs && self.base_step_secs > 0 {
            let ratio = ((max_intraday_htf + self.base_step_secs - 1) / self.base_step_secs).max(1)
                as usize;
            default_replay_bars
                .saturating_mul(ratio)
                .min(AUTO_HTF_REPLAY_CAP)
                .max(default_replay_bars)
        } else {
            default_replay_bars
        }
    }

    /// Required pre-window calendar days from `M.meta.context_days` (excluding `1D`
    /// when `external_daily_bars` are loaded directly).
    pub fn required_base_pre_days(&self) -> usize {
        let mut days = 0usize;
        for (&tf, &d) in &self.htf_context_days {
            if self.base_step_secs < 86_400 && tf >= 86_400 && !self.external_daily_bars.is_empty()
            {
                continue;
            }
            days = days.max(d);
        }
        days
    }

    fn session_manifest(&mut self) {
        // roots intentionally empty for strategy; manifest already records nodes.
        let _ = &self.roots;
    }

    pub fn prepare_htf(&mut self, base_bars: &[Bar]) {
        let mut tfs: Vec<i64> = self
            .nodes
            .iter()
            .map(|n| n.tf_secs)
            .filter(|s| *s > self.base_step_secs)
            .collect();
        tfs.sort();
        tfs.dedup();
        self.htf_bars.clear();
        for tf in tfs {
            if tf >= 86_400 && !self.external_daily_bars.is_empty() {
                let mut merged: Vec<(Bar, i64)> = self
                    .external_daily_bars
                    .iter()
                    .map(|b| {
                        let date = b.datetime.date_naive();
                        let close_ts = self
                            .calendar
                            .as_ref()
                            .and_then(|cal| cal.session_bounds(date))
                            .map(|bounds| bounds.end_utc.timestamp())
                            .unwrap_or_else(|| b.ts() + 86_400);
                        let mut cloned = b.clone();
                        if cloned.trading_date.is_empty() {
                            cloned.trading_date = date.to_string();
                        }
                        cloned.is_session_start = true;
                        cloned.is_session_end = true;
                        cloned.seconds_to_session_end = 0;
                        (cloned, close_ts)
                    })
                    .collect();
                let last_ext_date = merged
                    .last()
                    .map(|(b, _)| b.trading_date.clone())
                    .unwrap_or_default();
                let trailing = aggregate_bars_with_calendar(base_bars, tf, self.calendar.as_ref());
                for (bar, close_ts) in trailing {
                    if bar.trading_date > last_ext_date {
                        merged.push((bar, close_ts));
                    }
                }
                for (idx, (b, _)) in merged.iter_mut().enumerate() {
                    b.index = idx as i64;
                }
                self.htf_bars.insert(tf, merged);
            } else {
                self.htf_bars.insert(
                    tf,
                    aggregate_bars_with_calendar(base_bars, tf, self.calendar.as_ref()),
                );
            }
        }
        self.htf_pos = vec![0; self.nodes.len()];
    }

    fn update_node(&mut self, idx: usize, bar: &Bar) -> Result<(), String> {
        let tf = self.nodes[idx].tf_secs;
        let code = self.nodes[idx].code.clone();
        let value = if let Some(native) = self.nodes[idx].native.as_mut() {
            native.update(bar)
        } else if let Some(custom) = self.nodes[idx].custom.as_ref() {
            let update: Function = self
                .lua
                .registry_value(&custom.update)
                .map_err(|e| format!("function registry: {e}"))?;
            let state: LuaValue = self
                .lua
                .registry_value(&custom.state)
                .map_err(|e| format!("state registry: {e}"))?;
            let bar_lua = json_to_lua(&self.lua, &bar.to_lua_json()).map_err(|e| e.to_string())?;
            let result: LuaValue = update
                .call((state, bar_lua))
                .map_err(|e| format!("ошибка update индикатора {code}: {e}"))?;
            lua_to_json(result)
        } else {
            Value::Null
        };
        let _ = tf;
        self.store.borrow_mut().push(idx, value);
        Ok(())
    }

    pub fn update_indicators(&mut self, bar: &Bar) -> Result<(), String> {
        let base_end = bar.ts() + self.base_step_secs;
        for i in 0..self.nodes.len() {
            let tf = self.nodes[i].tf_secs;
            if tf <= self.base_step_secs {
                self.update_node(i, bar)?;
            } else {
                loop {
                    let pos = self.htf_pos[i];
                    let next_bar = self
                        .htf_bars
                        .get(&tf)
                        .and_then(|list| list.get(pos))
                        .filter(|(_, close_ts)| *close_ts <= base_end)
                        .map(|(hbar, _)| hbar.clone());
                    let Some(hbar) = next_bar else {
                        break;
                    };
                    self.htf_pos[i] = pos + 1;
                    self.update_node(i, &hbar)?;
                }
            }
        }
        Ok(())
    }

    pub fn call_on_bar(
        &mut self,
        bar: &Bar,
        position: Option<Value>,
    ) -> Result<Vec<Value>, String> {
        self.call_on_bar_with_orders(bar, position, &[])
    }

    pub fn call_on_bar_with_orders(
        &mut self,
        bar: &Bar,
        position: Option<Value>,
        working_orders: &[Value],
    ) -> Result<Vec<Value>, String> {
        let on_bar = match &self.on_bar {
            Some(k) => self
                .lua
                .registry_value::<Function>(k)
                .map_err(|e| format!("on_bar registry: {e}"))?,
            None => return Ok(Vec::new()),
        };
        let state: LuaValue = match &self.state_key {
            Some(k) => self
                .lua
                .registry_value::<LuaValue>(k)
                .map_err(|e| format!("strategy state: {e}"))?,
            None => LuaValue::Nil,
        };
        let actions = Rc::new(RefCell::new(Vec::new()));
        let ctx_table = make_trade_ctx(
            &self.lua,
            self.params.clone(),
            position,
            working_orders,
            &self.instrument,
            actions.clone(),
        )
        .map_err(|e| format!("trade ctx: {e}"))?;
        let bar_lua = json_to_lua(&self.lua, &bar.to_lua_json()).map_err(|e| e.to_string())?;
        on_bar
            .call::<LuaValue>((state, bar_lua, ctx_table))
            .map_err(|e| format!("ошибка on_bar: {e}"))?;
        let out = actions.borrow().clone();
        Ok(out)
    }

    pub fn last_values(&self) -> Value {
        let store = self.store.borrow();
        let mut out = Map::new();
        for (i, node) in self.nodes.iter().enumerate() {
            let val = store
                .nodes
                .get(i)
                .and_then(|r| r.back())
                .cloned()
                .unwrap_or(Value::Null);
            out.insert(format!("{}#{}", node.code, i), val);
        }
        Value::Object(out)
    }

    pub fn node_count(&self) -> usize {
        self.nodes.len()
    }

    pub fn node_last_value(&self, idx: usize) -> Value {
        let store = self.store.borrow();
        store
            .nodes
            .get(idx)
            .and_then(|r| r.back())
            .cloned()
            .unwrap_or(Value::Null)
    }

    pub fn node_output_keys(&self, idx: usize) -> Vec<String> {
        self.nodes
            .get(idx)
            .map(|n| n.output_keys.clone())
            .unwrap_or_default()
    }

    /// Exports the strategy's Lua state table as JSON (skipping indicator
    /// handles / functions) so live evaluations can persist and restore state
    /// across ticks and restarts, matching trading_helper's StateManager.
    pub fn export_state(&self) -> Value {
        let Some(key) = &self.state_key else {
            return Value::Null;
        };
        let Ok(state) = self.lua.registry_value::<LuaValue>(key) else {
            return Value::Null;
        };
        lua_to_json_state(state).unwrap_or(Value::Null)
    }

    /// Restores previously persisted JSON fields into the freshly initialized
    /// strategy Lua state table while keeping any UserData indicator handles
    /// or Lua functions created by `M.init(ctx)` intact.
    pub fn restore_state(&mut self, saved: &Value) -> Result<(), String> {
        let Value::Object(saved_map) = saved else {
            return Ok(());
        };
        let Some(key) = &self.state_key else {
            return Ok(());
        };
        let state = self
            .lua
            .registry_value::<LuaValue>(key)
            .map_err(|e| format!("state registry: {e}"))?;
        let LuaValue::Table(table) = state else {
            return Ok(());
        };
        for (k, v) in saved_map {
            let existing = table.get::<LuaValue>(k.as_str()).unwrap_or(LuaValue::Nil);
            if matches!(existing, LuaValue::UserData(_) | LuaValue::Function(_)) {
                continue;
            }
            let lua_val = json_to_lua(&self.lua, v).map_err(|e| e.to_string())?;
            table
                .set(k.as_str(), lua_val)
                .map_err(|e| format!("restore_state {k}: {e}"))?;
        }
        Ok(())
    }
}

pub fn inspect_module(
    source: &str,
    resolver: ArtifactResolver,
    base_tf: &str,
    is_indicator: bool,
) -> Result<Value, String> {
    if is_indicator {
        let deadline = Deadline::new(2000, 5000);
        let lua = sandboxed_lua(deadline.clone())?;
        let store = Rc::new(RefCell::new(DagStore::new()));
        let builder = Rc::new(RefCell::new(BuilderState {
            resolver,
            nodes: Vec::new(),
            cache: HashMap::new(),
            active_stack: Vec::new(),
            base_step_secs: timeframe_step_secs(base_tf)?,
            resolved_deps: Map::new(),
            dep_stack: Vec::new(),
            indicator_params: Map::new(),
            instrument: InstrumentSpec::default(),
            htf_context_bars: HashMap::new(),
            htf_context_days: HashMap::new(),
        }));
        let func = load_text(&lua, "indicator", source)?;
        let module: Table = func.call(()).map_err(|e| format!("ошибка модуля: {e}"))?;
        let meta_json = module
            .get::<LuaValue>("meta")
            .ok()
            .map(lua_to_json)
            .unwrap_or(Value::Null);
        let params_schema = meta_json
            .get("params")
            .cloned()
            .unwrap_or_else(|| Value::Array(vec![]));
        let ctx = make_setup_ctx(
            &lua,
            builder.clone(),
            store.clone(),
            Map::new(),
            base_tf.to_string(),
            InstrumentSpec::default(),
        )
        .map_err(|e| e.to_string())?;
        let params_lua = json_to_lua(&lua, &Value::Object(defaults_from_schema(&params_schema)))
            .map_err(|e| e.to_string())?;
        if let Ok(init) = module.get::<Function>("init") {
            init.call::<LuaValue>((ctx, params_lua))
                .map_err(|e| format!("ошибка init индикатора: {e}"))?;
        }
        let deps: Vec<Value> = builder
            .borrow()
            .nodes
            .iter()
            .map(|n| serde_json::json!({"code": n.code, "min_bars": n.min_bars, "outputs": n.output_keys}))
            .collect();
        return Ok(serde_json::json!({
            "ok": true,
            "kind": "indicator",
            "meta": meta_json,
            "params_schema": params_schema,
            "dependencies": deps,
            "warmup_bars": builder.borrow().nodes.iter().map(|n| n.min_bars).max().unwrap_or(0),
        }));
    }
    let prog = Program::build_strategy(
        resolver,
        base_tf,
        source,
        Map::new(),
        Map::new(),
        0,
        2000,
        5000,
    )?;
    let manifest = prog.manifest.clone();
    let warmup = prog.warmup_bars;
    let base_tf = prog.base_tf.clone();
    Ok(serde_json::json!({
        "ok": true,
        "kind": "strategy",
        "timeframe": base_tf,
        "indicators": manifest,
        "warmup_bars": warmup,
        "resolved_deps": prog.resolved_deps,
    }))
}

pub fn defaults_from_schema(schema: &Value) -> Map<String, Value> {
    let mut map = Map::new();
    if let Some(items) = schema.as_array() {
        for item in items {
            if let Some(name) = item.get("name").and_then(|v| v.as_str()) {
                if let Some(default) = item.get("default") {
                    map.insert(name.to_string(), default.clone());
                }
            }
        }
    }
    map
}
