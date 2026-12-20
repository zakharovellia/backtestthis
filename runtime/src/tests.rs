use crate::artifacts::ArtifactResolver;
use crate::indicators::NativeIndicator;
use crate::lua_engine::Program;
use crate::model::Bar;
use chrono::{TimeZone, Utc};
use serde_json::{json, Map, Value};
use std::collections::HashMap;

fn synth_bars(n: usize) -> Vec<Bar> {
    let mut bars = Vec::new();
    for i in 0..n {
        let base = 100.0 + (i as f64) * 0.5 + ((i % 5) as f64 - 2.0) * 0.3;
        bars.push(Bar {
            datetime: Utc
                .timestamp_opt(1_700_000_000 + i as i64 * 300, 0)
                .unwrap(),
            open: base - 0.2,
            high: base + 0.6,
            low: base - 0.6,
            close: base,
            volume: 100.0 + i as f64,
            index: i as i64,
            is_session_start: i == 0,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: "2023-11-14".to_string(),
        });
    }
    bars
}

#[test]
fn native_sma_ema_bollinger_work() {
    let mut sma =
        NativeIndicator::build("sma", &json!({"period": 3}).as_object().unwrap().clone()).unwrap();
    let bars = synth_bars(5);
    let mut last = Value::Null;
    for b in &bars {
        last = sma.update(b);
    }
    assert!(last.as_f64().unwrap() > 0.0);

    let mut bb = NativeIndicator::build(
        "bollinger",
        &json!({"period": 3}).as_object().unwrap().clone(),
    )
    .unwrap();
    let mut last_bb = Value::Null;
    for b in &bars {
        last_bb = bb.update(b);
    }
    assert!(
        last_bb.get("upper").and_then(|v| v.as_f64()).unwrap()
            > last_bb.get("lower").and_then(|v| v.as_f64()).unwrap()
    );
}

#[test]
fn strategy_loads_custom_indicator_with_dependencies() {
    let mut drafts = HashMap::new();
    drafts.insert(
        "vol_squeeze".to_string(),
        r#"
local M = {}
M.meta = { outputs = { { key = "ratio", name = "Ratio" } }, min_bars = 3 }
function M.init(ctx, params)
  return {
    fast = ctx.indicator("atr", { period = params.fast or 2 }),
    slow = ctx.indicator("atr", { period = params.slow or 4 }),
  }
end
function M.update(state, bar)
  local f = state.fast:at(0)
  local s = state.slow:at(0)
  if f == nil or s == nil or s <= 0 then return nil end
  return { ratio = f / s }
end
return M
"#
        .to_string(),
    );
    let strategy = r#"
local M = {}
function M.init(ctx)
  return {
    sq = ctx.indicator("vol_squeeze", { fast = 2, slow = 4 }),
    sma = ctx.indicator("sma", { period = 3 }),
  }
end
function M.on_bar(state, bar, ctx)
  local r = state.sq:at(0, "ratio")
  local s = state.sma:at(0)
  if r == nil or s == nil then return end
  if ctx.position() == nil and bar.close > s then
    ctx.enter_market({ side = "long", reason = "TEST", stop_loss = bar.close * 0.95, take_profit = bar.close * 1.1 })
  end
end
return M
"#;
    let resolver = ArtifactResolver::new(None, None, drafts);
    let mut params = Map::new();
    params.insert("dummy".into(), json!(1));
    let mut program =
        Program::build_strategy(resolver, "5min", strategy, params, 0, 50, 5000).unwrap();
    assert!(program.warmup_bars >= 5, "warmup {}", program.warmup_bars);
    let bars = synth_bars(30);
    program.prepare_htf(&bars);
    let mut actions = Vec::new();
    for (i, bar) in bars.iter().enumerate() {
        program.update_indicators(bar).unwrap();
        if i >= program.warmup_bars {
            program.deadline.reset_bar();
            let out = program.call_on_bar(bar, None).unwrap();
            if !out.is_empty() {
                actions = out;
            }
        }
    }
    assert!(actions
        .iter()
        .any(|a| a.get("action").and_then(|v| v.as_str()) == Some("enter")));
}

#[test]
fn unknown_indicator_field_is_loud() {
    let strategy = r#"
local M = {}
function M.init(ctx)
  return { sma = ctx.indicator("sma", { period = 2 }) }
end
function M.on_bar(state, bar, ctx)
  local x = state.sma:at(0, "upper")
  if x == nil then return end
end
return M
"#;
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut program =
        Program::build_strategy(resolver, "5min", strategy, Map::new(), 0, 50, 5000).unwrap();
    let bars = synth_bars(10);
    program.prepare_htf(&bars);
    for b in &bars {
        program.update_indicators(b).unwrap();
    }
    program.deadline.reset_bar();
    let err = program.call_on_bar(&bars[9], None).unwrap_err();
    assert!(err.contains("нет поля upper"), "{err}");
}

#[test]
fn luau_infinite_loop_hits_deadline() {
    let strategy = r#"
local M = {}
function M.on_bar(state, bar, ctx)
  while true do end
end
return M
"#;
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut program =
        Program::build_strategy(resolver, "5min", strategy, Map::new(), 0, 20, 1000).unwrap();
    let bars = synth_bars(3);
    program.prepare_htf(&bars);
    for b in &bars {
        program.update_indicators(b).unwrap();
    }
    program.deadline.reset_bar();
    let err = program.call_on_bar(&bars[2], None).unwrap_err();
    assert!(
        err.contains("deadline") || err.contains("interrupt"),
        "{err}"
    );
}

#[test]
fn syntax_error_is_reported() {
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let err = match Program::build_strategy(
        resolver,
        "5min",
        "function broken(",
        Map::new(),
        0,
        50,
        5000,
    ) {
        Ok(_) => panic!("expected syntax error"),
        Err(e) => e,
    };
    assert!(err.contains("ошибка компиляции"), "{err}");
}
