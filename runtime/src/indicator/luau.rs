use std::collections::{HashMap, HashSet};
use std::time::{Duration, Instant};

use mlua::{Function, Lua, LuaOptions, StdLib, Table, Value, VmState};

use crate::indicator::builtin::compute_builtin;
use crate::indicator::pb::{
    out_line, param_value, validate_bars, Bars, Drawing, IndicatorError, IndicatorMeta, OutputMeta,
    ParamMeta, ParamType, ParamValue, Scale, Series,
};

const DEFAULT_MEMORY_LIMIT_BYTES: usize = 16 * 1024 * 1024;
const MAX_DRAWINGS: usize = 5_000;

#[derive(Clone, Debug)]
pub struct SandboxLimits {
    pub memory_bytes: usize,
    pub timeout: Duration,
}

impl Default for SandboxLimits {
    fn default() -> Self {
        Self {
            memory_bytes: DEFAULT_MEMORY_LIMIT_BYTES,
            timeout: Duration::from_secs(10),
        }
    }
}

pub struct CustomOutput {
    pub meta: IndicatorMeta,
    pub outputs: Vec<Series>,
    pub drawings: Vec<Drawing>,
}

struct InputSpec {
    alias: String,
    code: String,
    params: HashMap<String, ParamValue>,
}

fn new_sandbox(limits: &SandboxLimits) -> Result<Lua, IndicatorError> {
    let lua = Lua::new_with(StdLib::ALL_SAFE, LuaOptions::default())
        .map_err(|e| IndicatorError::Luau(e.to_string()))?;
    lua.sandbox(true)
        .map_err(|e| IndicatorError::Luau(e.to_string()))?;
    lua.set_memory_limit(limits.memory_bytes)
        .map_err(|e| IndicatorError::Luau(e.to_string()))?;

    let deadline = Instant::now() + limits.timeout;
    lua.set_interrupt(move |_| {
        if Instant::now() >= deadline {
            Err(mlua::Error::RuntimeError(
                "indicator execution timeout exceeded".into(),
            ))
        } else {
            Ok(VmState::Continue)
        }
    });
    Ok(lua)
}

fn param_to_lua(lua: &Lua, value: &ParamValue) -> Result<Value, IndicatorError> {
    let v = match value.kind.as_ref() {
        None => Value::Nil,
        Some(param_value::Kind::FloatValue(f)) => Value::Number(*f),
        Some(param_value::Kind::IntValue(i)) => Value::Integer(*i as i32),
        Some(param_value::Kind::BoolValue(b)) => Value::Boolean(*b),
        Some(param_value::Kind::StringValue(s)) => Value::String(
            lua.create_string(s)
                .map_err(|e| IndicatorError::Luau(e.to_string()))?,
        ),
    };
    Ok(v)
}

fn lua_to_param(value: &Value) -> Option<ParamValue> {
    let kind = match value {
        Value::Boolean(b) => param_value::Kind::BoolValue(*b),
        Value::Integer(i) => param_value::Kind::IntValue(*i as i64),
        Value::Number(f) => {
            if f.is_finite() && f.fract() == 0.0 && *f >= i64::MIN as f64 && *f <= i64::MAX as f64 {
                param_value::Kind::IntValue(*f as i64)
            } else {
                param_value::Kind::FloatValue(*f)
            }
        }
        Value::String(s) => param_value::Kind::StringValue(s.to_str().ok()?.to_string()),
        _ => return None,
    };
    Some(ParamValue { kind: Some(kind) })
}

fn parse_meta_and_inputs(
    code: &str,
    lua: &Lua,
) -> Result<(IndicatorMeta, Vec<InputSpec>), IndicatorError> {
    let mut meta = IndicatorMeta {
        code: code.into(),
        name: code.into(),
        description: String::new(),
        scale: Scale::Separate as i32,
        outputs: vec![],
        params: vec![],
        min_bars: 1,
    };
    let mut inputs = Vec::new();

    let Ok(table) = lua.globals().get::<Table>("meta") else {
        return Ok((meta, inputs));
    };

    if let Ok(name) = table.get::<String>("name") {
        if !name.is_empty() {
            meta.name = name;
        }
    }
    if let Ok(desc) = table.get::<String>("description") {
        meta.description = desc;
    }
    if let Ok(scale) = table.get::<String>("scale") {
        meta.scale = match scale.to_ascii_lowercase().as_str() {
            "price" => Scale::Price as i32,
            _ => Scale::Separate as i32,
        };
    }
    if let Ok(min_bars) = table.get::<u32>("min_bars") {
        meta.min_bars = min_bars.max(1);
    }

    if let Ok(outputs_tbl) = table.get::<Table>("outputs") {
        for pair in outputs_tbl.sequence_values::<Value>() {
            let val = pair.map_err(|e| IndicatorError::Luau(e.to_string()))?;
            match val {
                Value::String(s) => {
                    let key = s
                        .to_str()
                        .map_err(|e| IndicatorError::Luau(e.to_string()))?;
                    meta.outputs.push(out_line(&key, &key));
                }
                Value::Table(t) => {
                    let key: String = t
                        .get("key")
                        .map_err(|e| IndicatorError::Luau(format!("meta.outputs[].key: {e}")))?;
                    let name = t.get::<String>("name").unwrap_or_else(|_| key.clone());
                    let kind = t.get::<String>("kind").unwrap_or_else(|_| "line".into());
                    meta.outputs.push(OutputMeta { key, name, kind });
                }
                _ => {}
            }
        }
    }

    if let Ok(params_tbl) = table.get::<Table>("params") {
        for pair in params_tbl.pairs::<String, Value>() {
            let (name, val) = pair.map_err(|e| IndicatorError::Luau(e.to_string()))?;
            let Some(default_value) = lua_to_param(&val) else {
                continue;
            };
            let ptype = match default_value.kind.as_ref() {
                Some(param_value::Kind::IntValue(_)) => ParamType::Int,
                Some(param_value::Kind::BoolValue(_)) => ParamType::Bool,
                Some(param_value::Kind::StringValue(_)) => ParamType::String,
                _ => ParamType::Float,
            };
            meta.params.push(ParamMeta {
                name,
                r#type: ptype as i32,
                default_value: Some(default_value),
                min: None,
                max: None,
                enum_values: vec![],
            });
        }
        meta.params.sort_by(|a, b| a.name.cmp(&b.name));
    }

    if let Ok(inputs_tbl) = table.get::<Table>("inputs") {
        for pair in inputs_tbl.pairs::<String, Table>() {
            let (alias, spec) = pair.map_err(|e| IndicatorError::Luau(e.to_string()))?;
            let dep_code: String = spec.get("code").map_err(|e| {
                IndicatorError::Luau(format!("meta.inputs.{alias}.code required: {e}"))
            })?;
            let mut dep_params = HashMap::new();
            for kv in spec.pairs::<String, Value>() {
                let (k, v) = kv.map_err(|e| IndicatorError::Luau(e.to_string()))?;
                if k == "code" {
                    continue;
                }
                if let Some(pv) = lua_to_param(&v) {
                    dep_params.insert(k, pv);
                }
            }
            inputs.push(InputSpec {
                alias,
                code: dep_code,
                params: dep_params,
            });
        }
        inputs.sort_by(|a, b| a.alias.cmp(&b.alias));
    }

    Ok((meta, inputs))
}

fn parse_drawings(
    draw_tbl: &Table,
    default_ts: i64,
    out: &mut Vec<Drawing>,
    by_id: &mut HashMap<String, usize>,
) -> Result<(), IndicatorError> {
    for item in draw_tbl.sequence_values::<Table>() {
        let t = item.map_err(|e| IndicatorError::Luau(e.to_string()))?;
        let kind = t.get::<String>("kind").unwrap_or_else(|_| "line".into());
        let id = t.get::<String>("id").unwrap_or_default();
        let t1_ms = t
            .get::<i64>("t1_ms")
            .or_else(|_| t.get::<i64>("t1"))
            .unwrap_or(default_ts);
        let p1 = t
            .get::<f64>("p1")
            .or_else(|_| t.get::<f64>("price"))
            .unwrap_or(f64::NAN);
        let t2_ms = t
            .get::<i64>("t2_ms")
            .or_else(|_| t.get::<i64>("t2"))
            .unwrap_or(t1_ms);
        let p2 = t.get::<f64>("p2").unwrap_or(p1);
        let color = t.get::<String>("color").unwrap_or_default();
        let label = t.get::<String>("label").unwrap_or_default();
        let style = t.get::<String>("style").unwrap_or_else(|_| "solid".into());
        let drawing = Drawing {
            id: id.clone(),
            kind,
            t1_ms,
            p1,
            t2_ms,
            p2,
            color,
            label,
            style,
        };
        if !id.is_empty() {
            if let Some(&idx) = by_id.get(&id) {
                out[idx] = drawing;
                continue;
            }
        }
        if out.len() >= MAX_DRAWINGS {
            break;
        }
        if !id.is_empty() {
            by_id.insert(id, out.len());
        }
        out.push(drawing);
    }
    Ok(())
}

pub fn compute_custom(
    code: &str,
    source: &str,
    bars: &Bars,
    params: &HashMap<String, ParamValue>,
    limits: &SandboxLimits,
) -> Result<CustomOutput, IndicatorError> {
    let len = validate_bars(bars)?;
    let lua = new_sandbox(limits)?;

    lua.load(source)
        .set_name(code)
        .exec()
        .map_err(|e| IndicatorError::Luau(e.to_string()))?;

    let (mut meta, input_specs) = parse_meta_and_inputs(code, &lua)?;

    let on_bar: Function = lua.globals().get("on_bar").map_err(|_| {
        IndicatorError::Luau("function on_bar(state, bar, inputs) is required".into())
    })?;

    // Compute any built-in Rust indicator dependencies upfront in batch via `kand`.
    let mut resolved_inputs: Vec<(String, Vec<Series>)> = Vec::with_capacity(input_specs.len());
    for spec in &input_specs {
        let series = compute_builtin(&spec.code, bars, &spec.params)?;
        resolved_inputs.push((spec.alias.clone(), series));
    }

    // Build merged params table (meta defaults overridden by request params).
    let params_tbl = lua
        .create_table()
        .map_err(|e| IndicatorError::Luau(e.to_string()))?;
    for p in &meta.params {
        if let Some(dv) = p.default_value.as_ref() {
            params_tbl
                .set(p.name.as_str(), param_to_lua(&lua, dv)?)
                .map_err(|e| IndicatorError::Luau(e.to_string()))?;
        }
    }
    for (k, v) in params {
        params_tbl
            .set(k.as_str(), param_to_lua(&lua, v)?)
            .map_err(|e| IndicatorError::Luau(e.to_string()))?;
    }

    let state: Value = match lua.globals().get::<Function>("init") {
        Ok(init_fn) => init_fn
            .call(params_tbl)
            .map_err(|e| IndicatorError::Luau(format!("init(): {e}")))?,
        Err(_) => Value::Table(
            lua.create_table()
                .map_err(|e| IndicatorError::Luau(e.to_string()))?,
        ),
    };

    let session_set: HashSet<usize> = bars.session_starts.iter().map(|&i| i as usize).collect();

    let mut series_order: Vec<String> = meta.outputs.iter().map(|o| o.key.clone()).collect();
    let mut series_map: HashMap<String, Vec<f64>> = series_order
        .iter()
        .map(|k| (k.clone(), vec![f64::NAN; len]))
        .collect();
    let mut drawings: Vec<Drawing> = Vec::new();
    let mut drawings_by_id: HashMap<String, usize> = HashMap::new();

    // Reuse bar & inputs tables across iterations to minimize GC pressure in the sandbox.
    let bar_tbl = lua
        .create_table()
        .map_err(|e| IndicatorError::Luau(e.to_string()))?;
    let inputs_tbl = lua
        .create_table()
        .map_err(|e| IndicatorError::Luau(e.to_string()))?;
    let mut sub_tables: Vec<Option<Table>> = resolved_inputs
        .iter()
        .map(|(_, list)| {
            if list.len() > 1 {
                lua.create_table().ok()
            } else {
                None
            }
        })
        .collect();

    for i in 0..len {
        let ts = bars.ts_ms[i];
        bar_tbl.set("index", (i + 1) as i64).map_err(luau_err)?;
        bar_tbl.set("ts", ts).map_err(luau_err)?;
        bar_tbl.set("open", bars.open[i]).map_err(luau_err)?;
        bar_tbl.set("high", bars.high[i]).map_err(luau_err)?;
        bar_tbl.set("low", bars.low[i]).map_err(luau_err)?;
        bar_tbl.set("close", bars.close[i]).map_err(luau_err)?;
        bar_tbl.set("volume", bars.volume[i]).map_err(luau_err)?;
        bar_tbl
            .set("is_session_start", session_set.contains(&i))
            .map_err(luau_err)?;

        for (idx, (alias, list)) in resolved_inputs.iter().enumerate() {
            if list.len() == 1 {
                let v = list[0].values[i];
                if v.is_nan() {
                    inputs_tbl
                        .set(alias.as_str(), Value::Nil)
                        .map_err(luau_err)?;
                } else {
                    inputs_tbl.set(alias.as_str(), v).map_err(luau_err)?;
                }
            } else if let Some(sub) = sub_tables[idx].as_mut() {
                for s in list {
                    let v = s.values[i];
                    if v.is_nan() {
                        sub.set(s.key.as_str(), Value::Nil).map_err(luau_err)?;
                    } else {
                        sub.set(s.key.as_str(), v).map_err(luau_err)?;
                    }
                }
                inputs_tbl
                    .set(alias.as_str(), sub.clone())
                    .map_err(luau_err)?;
            }
        }

        let ret: Value = on_bar
            .call((state.clone(), bar_tbl.clone(), inputs_tbl.clone()))
            .map_err(|e| IndicatorError::Luau(format!("on_bar(bar #{i}): {e}")))?;

        match ret {
            Value::Nil => {}
            Value::Number(v) => {
                let key = series_order
                    .first()
                    .cloned()
                    .unwrap_or_else(|| "value".into());
                ensure_series(&mut series_order, &mut series_map, &key, len)[i] = v;
            }
            Value::Integer(v) => {
                let key = series_order
                    .first()
                    .cloned()
                    .unwrap_or_else(|| "value".into());
                ensure_series(&mut series_order, &mut series_map, &key, len)[i] = v as f64;
            }
            Value::Table(tbl) => {
                for pair in tbl.pairs::<String, Value>() {
                    let (k, v) = pair.map_err(luau_err)?;
                    if k == "draw" {
                        if let Value::Table(draw_tbl) = v {
                            parse_drawings(&draw_tbl, ts, &mut drawings, &mut drawings_by_id)?;
                        }
                        continue;
                    }
                    match v {
                        Value::Number(num) => {
                            ensure_series(&mut series_order, &mut series_map, &k, len)[i] = num;
                        }
                        Value::Integer(num) => {
                            ensure_series(&mut series_order, &mut series_map, &k, len)[i] =
                                num as f64;
                        }
                        Value::Nil => {}
                        _ => {}
                    }
                }
            }
            other => {
                return Err(IndicatorError::Luau(format!(
                    "on_bar must return nil, number, or table; got {}",
                    other.type_name()
                )));
            }
        }
    }

    if meta.outputs.is_empty() {
        meta.outputs = series_order.iter().map(|k| out_line(k, k)).collect();
    }

    let outputs = series_order
        .into_iter()
        .map(|key| Series {
            values: series_map
                .remove(&key)
                .unwrap_or_else(|| vec![f64::NAN; len]),
            key,
        })
        .collect();

    Ok(CustomOutput {
        meta,
        outputs,
        drawings,
    })
}

pub fn validate_custom(
    code: &str,
    source: &str,
    params: &HashMap<String, ParamValue>,
    sample_bars: Option<&Bars>,
    limits: &SandboxLimits,
) -> Result<(IndicatorMeta, usize, usize), IndicatorError> {
    if let Some(bars) = sample_bars.filter(|b| !b.ts_ms.is_empty()) {
        let out = compute_custom(code, source, bars, params, limits)?;
        return Ok((out.meta, out.outputs.len(), out.drawings.len()));
    }
    let empty = Bars::default();
    let out = compute_custom(code, source, &empty, params, limits)?;
    Ok((out.meta, out.outputs.len(), out.drawings.len()))
}

fn ensure_series<'a>(
    order: &mut Vec<String>,
    map: &'a mut HashMap<String, Vec<f64>>,
    key: &str,
    len: usize,
) -> &'a mut Vec<f64> {
    if !map.contains_key(key) {
        order.push(key.to_string());
        map.insert(key.to_string(), vec![f64::NAN; len]);
    }
    map.get_mut(key).unwrap()
}

fn luau_err(err: mlua::Error) -> IndicatorError {
    IndicatorError::Luau(err.to_string())
}
