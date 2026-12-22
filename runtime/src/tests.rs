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
        Program::build_strategy(resolver, "5min", strategy, params, Map::new(), 0, 50, 5000)
            .unwrap();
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
    let mut program = Program::build_strategy(
        resolver,
        "5min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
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
    let mut program = Program::build_strategy(
        resolver,
        "5min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        20,
        1000,
    )
    .unwrap();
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

/// Compares a JSON field with a number: Lua hands back integral floats as
/// integers, so 98.0 and 98 must compare equal here.
fn assert_num(actual: &Value, expected: f64, what: &str) {
    assert_eq!(
        actual.as_f64(),
        Some(expected),
        "{what}: {actual:?} вместо {expected}"
    );
}

/// Runs one on_bar call with a fixed position and returns the action the
/// strategy pushed through the ctx.
fn actions_for(strategy: &str, position: Option<Value>) -> Vec<Value> {
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut program = Program::build_strategy(
        resolver,
        "5min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    let bars = synth_bars(6);
    program.prepare_htf(&bars);
    for b in &bars {
        program.update_indicators(b).unwrap();
    }
    program.deadline.reset_bar();
    program.call_on_bar(&bars[5], position).unwrap()
}

#[test]
fn trade_ctx_colon_calls_keep_every_option() {
    let strategy = r#"
local M = {}
function M.on_bar(state, bar, ctx)
  ctx:enter_market({ side = "short", stop_loss = 101.5, take_profit = 95.25, reason = "COLON" })
  ctx:order_stop({ side = "long", price = 99.5, stop_loss = 98.0, take_profit = 104.0, reason = "STOP" })
  ctx:order_limit({ side = "long", price = 97.75, stop_loss = 96.5, take_profit = 103.25, reason = "LIMIT" })
  ctx:move_sl_be({ buffer_pct = 0.4, reason = "BE" })
  ctx:move_stop({ stop_loss = 102.0, take_profit = 110.0, reason = "TRAIL" })
  ctx:cancel_orders()
  ctx:exit_market({ reason = "FIX", price = 88.0 })
end
return M
"#;
    let actions = actions_for(strategy, None);
    let by_type = |kind: &str, price: bool| -> &Value {
        actions
            .iter()
            .find(|a| {
                a.get("action").and_then(|v| v.as_str()) == Some("enter")
                    && a.get("order_type").and_then(|v| v.as_str()) == Some(kind)
                    && a.get("reason").and_then(|v| v.as_str()).is_some()
                    && (!price || a.get("price").is_some_and(|p| !p.is_null()))
            })
            .unwrap_or_else(|| panic!("нет действия {kind} в {actions:?}"))
    };
    let market = by_type("market", false);
    assert_eq!(market["side"], json!("short"));
    assert_num(&market["stop_loss"], 101.5, "enter_market stop_loss");
    assert_num(&market["take_profit"], 95.25, "enter_market take_profit");
    assert_eq!(market["reason"], json!("COLON"));

    let stop = by_type("stop", true);
    assert_eq!(stop["side"], json!("long"));
    assert_num(&stop["price"], 99.5, "order_stop price");
    assert_num(&stop["stop_loss"], 98.0, "order_stop stop_loss");
    assert_num(&stop["take_profit"], 104.0, "order_stop take_profit");

    let limit = by_type("limit", true);
    assert_num(&limit["price"], 97.75, "order_limit price");
    assert_num(&limit["stop_loss"], 96.5, "order_limit stop_loss");
    assert_num(&limit["take_profit"], 103.25, "order_limit take_profit");

    let be = actions
        .iter()
        .find(|a| a["action"] == json!("move_sl_be"))
        .expect("move_sl_be");
    assert_num(&be["buffer_pct"], 0.4, "move_sl_be buffer_pct");
    assert_eq!(be["reason"], json!("BE"));

    let trail = actions
        .iter()
        .find(|a| a["action"] == json!("modify_sl_tp"))
        .expect("move_stop");
    assert_num(&trail["stop_loss"], 102.0, "move_stop stop_loss");
    assert_num(&trail["take_profit"], 110.0, "move_stop take_profit");

    assert!(actions
        .iter()
        .any(|a| a["action"] == json!("cancel_orders")));
    let exit = actions
        .iter()
        .find(|a| a["action"] == json!("exit"))
        .expect("exit_market");
    assert_num(&exit["price"], 88.0, "exit_market price");
    assert_eq!(exit["reason"], json!("FIX"));
}

#[test]
fn trade_ctx_colon_position_and_param_are_visible() {
    let strategy = r#"
local M = {}
function M.on_bar(state, bar, ctx)
  local pos = ctx:position()
  if pos == nil then return end
  if pos.side ~= "short" or pos.qty ~= 2 or pos.entry_price ~= 100.5 then
    error("позиция потерялась: " .. tostring(pos.side))
  end
  if ctx:param("multiplier") ~= 3 then
    error("параметр потерялся")
  end
  ctx:exit_market({ reason = "POS" })
end
return M
"#;
    let position = json!({"side": "short", "qty": 2.0, "entry_price": 100.5, "bars": 4});
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut params = Map::new();
    params.insert("multiplier".into(), json!(3));
    let mut program =
        Program::build_strategy(resolver, "5min", strategy, params, Map::new(), 0, 50, 5000)
            .unwrap();
    let bars = synth_bars(6);
    program.prepare_htf(&bars);
    for b in &bars {
        program.update_indicators(b).unwrap();
    }
    program.deadline.reset_bar();
    let actions = program.call_on_bar(&bars[5], Some(position)).unwrap();
    assert_eq!(actions.len(), 1, "{actions:?}");
    assert_eq!(actions[0]["reason"], json!("POS"));
}

#[test]
fn setup_ctx_colon_calls_resolve_indicators_and_params() {
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut params = Map::new();
    params.insert("period".into(), json!(4));
    let strategy = r#"
local M = {}
function M.init(ctx)
  if ctx:param("period") ~= 4 then error("параметр потерялся") end
  return {
    sma = ctx:indicator("sma", { period = ctx:param("period") }),
    htf = ctx:indicator("sma", { period = 2 }, { timeframe = "15min" }),
  }
end
function M.on_bar(state, bar, ctx)
  if state.sma:at(0) == nil then return end
  ctx:enter_market({ side = "long", reason = "SETUP" })
end
return M
"#;
    let mut program =
        Program::build_strategy(resolver, "5min", strategy, params, Map::new(), 0, 50, 5000)
            .unwrap();
    let manifest = serde_json::Value::Array(program.manifest.clone());
    let sma = manifest
        .as_array()
        .unwrap()
        .iter()
        .find(|n| n["code"] == json!("sma") && n["timeframe"] == json!("5min"))
        .expect("sma 5min in manifest");
    assert_eq!(sma["min_bars"], json!(4), "period из ctx:param не доехал");
    let htf = manifest
        .as_array()
        .unwrap()
        .iter()
        .find(|n| n["code"] == json!("sma") && n["timeframe"] == json!("900"))
        .expect("sma 15min in manifest");
    assert_eq!(htf["min_bars"], json!(2), "opts.timeframe потерялся");
    let bars = synth_bars(40);
    program.prepare_htf(&bars);
    let mut actions = Vec::new();
    for (i, b) in bars.iter().enumerate() {
        program.update_indicators(b).unwrap();
        if i >= program.warmup_bars {
            program.deadline.reset_bar();
            let out = program.call_on_bar(b, None).unwrap();
            if !out.is_empty() {
                actions = out;
            }
        }
    }
    assert_eq!(actions[0]["reason"], json!("SETUP"));
}

fn bars_at(stamps: &[(u32, u32, u32)]) -> Vec<Bar> {
    stamps
        .iter()
        .map(|&(day, hour, minute)| Bar {
            datetime: Utc
                .with_ymd_and_hms(2023, 11, day, hour, minute, 0)
                .single()
                .unwrap(),
            open: 100.0,
            high: 101.0,
            low: 99.0,
            close: 100.5,
            volume: 10.0,
            index: 0,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: String::new(),
        })
        .collect()
}

#[test]
fn annotate_bars_marks_session_ends_in_one_pass() {
    // Три 5-минутных бара 14 ноября, затем три бара 15 ноября.
    let mut bars = bars_at(&[
        (14, 23, 45),
        (14, 23, 50),
        (14, 23, 55),
        (15, 0, 0),
        (15, 0, 5),
        (15, 0, 10),
    ]);
    assert!(
        bars.iter().all(|b| b.trading_date.is_empty()),
        "бары должны приходить без trading_date"
    );
    crate::model::annotate_bars(&mut bars, 300);

    let dates: Vec<&str> = bars.iter().map(|b| b.trading_date.as_str()).collect();
    assert_eq!(
        dates,
        [
            "2023-11-14",
            "2023-11-14",
            "2023-11-14",
            "2023-11-15",
            "2023-11-15",
            "2023-11-15"
        ],
        "trading_date берётся из datetime каждого бара"
    );
    let ends: Vec<bool> = bars.iter().map(|b| b.is_session_end).collect();
    assert_eq!(
        ends,
        [false, false, true, false, false, true],
        "конец сессии ровно на стыке дней и на последнем баре"
    );
    let starts: Vec<bool> = bars.iter().map(|b| b.is_session_start).collect();
    assert_eq!(starts, [true, false, false, true, false, false]);
    let to_end: Vec<i64> = bars.iter().map(|b| b.seconds_to_session_end).collect();
    assert_eq!(
        to_end,
        [600, 300, 0, 600, 300, 0],
        "до конца сессии — время до последнего бара того же торгового дня"
    );
}

#[test]
fn worker_reads_strategy_and_indicator_params_from_snapshot() {
    use crate::worker::{alias_map, indicator_params, strategy_params};
    let snapshot = json!({
        "strategy": {"period": 14, "risk": 0.5},
        "indicators": {
            "fast_sma": {"period": 9, "source": "close"},
            "rsi": {"period": 21},
            "orphan_alias": {"period": 3}
        }
    });
    let manifest = json!([
        {"alias": "fast_sma", "indicator": "sma"},
        {"alias": "rsi", "indicator": "rsi"}
    ]);
    let strategy = strategy_params(&snapshot);
    assert_eq!(strategy["period"], json!(14));
    assert_eq!(strategy["risk"], json!(0.5));

    let overrides = indicator_params(&snapshot, &alias_map(&manifest));
    assert_eq!(overrides["sma"], json!({"period": 9, "source": "close"}));
    assert_eq!(overrides["rsi"], json!({"period": 21}));
    assert_eq!(
        overrides["orphan_alias"],
        json!({"period": 3}),
        "альяс вне манифеста не теряется, ключ сохраняется как есть"
    );
    assert!(
        overrides.get("fast_sma").is_none(),
        "альясы из манифеста переписаны в коды индикаторов: {overrides:?}"
    );
}

#[test]
fn worker_snapshot_without_indicator_params_is_empty_not_an_error() {
    use crate::worker::{indicator_params, strategy_params};
    let snapshot = json!({"strategy": {"a": 1}});
    assert!(indicator_params(&snapshot, &HashMap::new()).is_empty());
    assert_eq!(strategy_params(&snapshot)["a"], json!(1));
    let empty = json!({});
    assert!(strategy_params(&empty).is_empty());
    assert!(indicator_params(&empty, &HashMap::new()).is_empty());
    assert!(strategy_params(&json!({"strategy": "not an object"})).is_empty());
}

#[test]
fn worker_fails_a_run_after_the_recovery_cap() {
    use crate::worker::{recovery_after_lost_lease, Recovery, MAX_RECOVERY_ATTEMPTS};
    assert_eq!(
        recovery_after_lost_lease(0, MAX_RECOVERY_ATTEMPTS),
        Recovery::Requeue
    );
    assert_eq!(
        recovery_after_lost_lease(MAX_RECOVERY_ATTEMPTS - 1, MAX_RECOVERY_ATTEMPTS),
        Recovery::Requeue
    );
    match recovery_after_lost_lease(MAX_RECOVERY_ATTEMPTS, MAX_RECOVERY_ATTEMPTS) {
        Recovery::Exhausted { message } => {
            assert!(message.contains("лимит восстановлений"), "{message}");
            assert!(
                message.contains(&MAX_RECOVERY_ATTEMPTS.to_string()),
                "{message}"
            );
        }
        Recovery::Requeue => panic!("за лимитом восстановлений прогон должен падать"),
    }
    assert!(matches!(
        recovery_after_lost_lease(99, MAX_RECOVERY_ATTEMPTS),
        Recovery::Exhausted { .. }
    ));
}

#[test]
fn indicator_params_override_the_params_the_strategy_asked_for() {
    let strategy = r#"
local M = {}
function M.init(ctx)
  return { fast = ctx.indicator("sma", { period = 2 }), slow = ctx.indicator("sma", { period = 50 }) }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut overrides = Map::new();
    overrides.insert("sma".into(), json!({"period": 7}));
    let program = Program::build_strategy(
        resolver,
        "5min",
        strategy,
        Map::new(),
        overrides,
        0,
        50,
        5000,
    )
    .unwrap();
    let periods: Vec<i64> = program
        .manifest
        .iter()
        .filter(|n| n["code"] == json!("sma"))
        .map(|n| n["min_bars"].as_i64().unwrap())
        .collect();
    assert_eq!(
        periods,
        vec![7],
        "переопределение из дашборда заменяет period, одинаковые запросы схлопываются в один узел"
    );
}

#[test]
fn dot_calls_and_legacy_enter_still_work() {
    // Стратегии, написанные до SDK с двоеточием, вызывают ctx по-старому.
    let strategy = r#"
local M = {}
function M.on_bar(state, bar, ctx)
  local pos = ctx.position()
  if ctx.param("flag") ~= true then error("параметр потерялся") end
  ctx.enter({ side = "long", price = 123.5, stop_loss = 120.0 }, "limit")
  ctx.exit({ reason = "DOT" })
end
return M
"#;
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut params = Map::new();
    params.insert("flag".into(), json!(true));
    let mut program =
        Program::build_strategy(resolver, "5min", strategy, params, Map::new(), 0, 50, 5000)
            .unwrap();
    let bars = synth_bars(6);
    program.prepare_htf(&bars);
    for b in &bars {
        program.update_indicators(b).unwrap();
    }
    program.deadline.reset_bar();
    let actions = program.call_on_bar(&bars[5], None).unwrap();
    let enter = actions
        .iter()
        .find(|a| a["action"] == json!("enter"))
        .expect("enter");
    assert_eq!(enter["order_type"], json!("limit"));
    assert_eq!(enter["side"], json!("long"));
    assert_num(&enter["price"], 123.5, "enter price");
    assert_num(&enter["stop_loss"], 120.0, "enter stop_loss");
    let exit = actions
        .iter()
        .find(|a| a["action"] == json!("exit"))
        .expect("exit");
    assert_eq!(exit["reason"], json!("DOT"));
}

#[test]
fn trade_ctx_does_not_leak_when_called_every_bar() {
    // ctx_method wraps every ctx method in a Rust closure. If that closure
    // holds an mlua::Table handle on ctx, the table stays in the Lua registry
    // (a GC root) while the Luau GC cannot trace the Rust closure, so the cycle
    // registry -> ctx -> wrapper -> closure -> ctx never becomes garbage and
    // every bar leaks a whole trade ctx. Run thousands of bars and require the
    // VM to stay flat: with the leak it hits the 8 MiB limit before bar 1700.
    let strategy = r#"
local M = {}
function M.on_bar(state, bar, ctx)
  if ctx:position() == nil or ctx:param("flag") ~= true then error("ctx поломан") end
  ctx:enter_market({ side = "long", reason = "LEAK", stop_loss = bar.close * 0.95 })
end
return M
"#;
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut params = Map::new();
    params.insert("flag".into(), json!(true));
    let mut program = Program::build_strategy(
        resolver,
        "5min",
        strategy,
        params,
        Map::new(),
        0,
        50,
        60_000,
    )
    .unwrap();
    let bars = synth_bars(6000);
    program.prepare_htf(&bars);
    let position = json!({"side": "long", "qty": 1.0, "entry_price": 100.5});
    let mut baseline = 0;
    for (i, bar) in bars.iter().enumerate() {
        program.update_indicators(bar).unwrap();
        program.deadline.reset_bar();
        let actions = program
            .call_on_bar(bar, Some(position.clone()))
            .unwrap_or_else(|e| panic!("бар {i}: {e}; память Lua {}", program.lua.used_memory()));
        assert_eq!(actions.len(), 1, "бар {i}: {}", actions.len());
        if i == 200 {
            // Снимаем линию после прогрева, когда JIT и таблицы уже разложены.
            program.lua.gc_collect().unwrap();
            baseline = program.lua.used_memory();
            assert!(baseline > 0, "базовая линия памяти не снята");
        }
    }
    program.lua.gc_collect().unwrap();
    let after = program.lua.used_memory();
    println!("память Lua: бар 200 = {baseline} байт, бар 5999 = {after} байт");
    assert!(
        after <= baseline + 1024 * 1024,
        "память Lua растёт на каждом баре: бар 200 = {baseline} байт, бар 5999 = {after} байт"
    );
}

#[test]
fn annotate_live_tail_keeps_in_progress_session_open() {
    // Day 1 completes at 20:00 UTC; Day 2 is live at 11:00 UTC.
    let mut bars = bars_at(&[
        (14, 10, 0),
        (14, 15, 0),
        (14, 20, 0),
        (15, 10, 0),
        (15, 11, 0),
    ]);
    crate::model::annotate_bars(&mut bars, 3600);
    crate::model::annotate_live_tail(&mut bars, 3600);

    // Day 1 still ends cleanly at 20:00.
    assert!(bars[2].is_session_end);
    assert_eq!(bars[2].seconds_to_session_end, 0);
    assert_eq!(bars[0].seconds_to_session_end, 10 * 3600);

    // Day 2 live bar at 11:00 has 9h left until the 20:00 close, NOT 0!
    assert!(!bars[4].is_session_end);
    assert_eq!(bars[4].seconds_to_session_end, 9 * 3600);
    assert_eq!(bars[3].seconds_to_session_end, 10 * 3600);

    // Once Day 2 reaches 20:00, it marks session end properly.
    let mut closed = bars_at(&[(14, 10, 0), (14, 20, 0), (15, 20, 0)]);
    crate::model::annotate_bars(&mut closed, 3600);
    crate::model::annotate_live_tail(&mut closed, 3600);
    assert!(closed[2].is_session_end);
    assert_eq!(closed[2].seconds_to_session_end, 0);
}

#[test]
fn legacy_meta_timeframe_keeps_old_strategy_bar_size() {
    let legacy = r#"
local M = {}
M.meta = { timeframes = { "H1" }, warmup_bars = 5 }
function M.init(ctx)
    return { sma = ctx.indicator("sma", { period = 3 }) }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let program = Program::build_strategy(
        resolver.clone(),
        "1min",
        legacy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    assert_eq!(program.base_tf, "H1");
    assert_eq!(program.base_step_secs, 3600);
    assert_eq!(program.manifest[0]["timeframe"], json!("H1"));

    let current = r#"
local M = {}
M.meta = { warmup_bars = 5 }
function M.init(ctx)
    return { sma = ctx.indicator("sma", { period = 3 }) }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    let program = Program::build_strategy(
        resolver,
        "1min",
        current,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    assert_eq!(program.base_tf, "1min");
    assert_eq!(program.base_step_secs, 60);
    assert_eq!(program.manifest[0]["timeframe"], json!("1min"));
}

#[test]
fn live_tick_update_reaches_on_bar_within_the_same_minute() {
    let strategy = r#"
local M = {}
function M.on_bar(state, bar, ctx)
  if ctx:position() == nil and bar.close >= 105 then
    ctx:enter_market({ side = "long", reason = "TICK_BREAK" })
  end
end
return M
"#;
    let run = |close: f64| -> Vec<Value> {
        let resolver = ArtifactResolver::new(None, None, HashMap::new());
        let mut program = Program::build_strategy(
            resolver,
            "1min",
            strategy,
            Map::new(),
            Map::new(),
            0,
            50,
            5000,
        )
        .unwrap();
        let mut bars = bars_at(&[(14, 10, 0), (14, 10, 1)]);
        bars[1].close = close;
        bars[1].high = close;
        crate::engine::run_live_bars(&mut program, &bars, None).unwrap()
    };
    assert!(run(104.0).is_empty(), "below the level must stay silent");
    let actions = run(105.5);
    assert_eq!(actions.len(), 1, "{actions:?}");
    assert_eq!(actions[0]["reason"], json!("TICK_BREAK"));
}

#[test]
fn live_request_accepts_a_tick_snapshot() {
    let req: crate::engine::LiveRequest = serde_json::from_value(json!({
        "version_hash": "v1",
        "symbol": "SBER",
        "tick": {
            "datetime": "2026-01-01T10:00:00Z",
            "open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5, "volume": 10.0,
            "closed": false
        }
    }))
    .unwrap();
    let tick = req.tick.expect("tick snapshot parsed");
    assert!((tick.close - 1.5).abs() < 1e-9);
    assert!(!tick.closed);
}

#[test]
fn strategy_meta_params_defaults_are_applied_and_overridable() {
    let strategy = r#"
local M = {}
M.meta = {
  params = {
    { name = "window", type = "int", default = 3 },
    { name = "min_trend_pct", type = "float", default = 0.02 },
  },
}
function M.init(ctx)
  return {
    w = ctx:param("window"),
    t = ctx:param("min_trend_pct"),
  }
end
function M.on_bar(state, bar, ctx)
  if state.w ~= 5 or math.abs(state.t - 0.02) > 1e-9 then
    error("unexpected params: " .. tostring(state.w) .. " / " .. tostring(state.t))
  end
  if bar.ts_epoch ~= bar.ts then
    error("bar.ts_epoch mismatch")
  end
  ctx:enter_market({ side = "long", reason = "DEFAULTS_OK" })
end
return M
"#;
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut overrides = Map::new();
    overrides.insert("window".into(), json!(5));
    let mut program =
        Program::build_strategy(resolver, "1h", strategy, overrides, Map::new(), 0, 50, 5000)
            .unwrap();
    let bars = synth_bars(5);
    let actions = crate::engine::run_live_bars(&mut program, &bars, None).unwrap();
    assert_eq!(actions.len(), 1);
    assert_eq!(actions[0]["reason"], json!("DEFAULTS_OK"));
}

#[test]
fn backtest_working_stop_order_persists_across_bars_and_cancels() {
    let strategy = r#"
local M = {}
function M.init(ctx)
  return { placed = false }
end
function M.on_bar(state, bar, ctx)
  if not state.placed and ctx:position() == nil then
    state.placed = true
    -- Trigger at 105.0: bar 1..3 stay below 105, bar 4 breaks above 105.
    ctx:order_stop({ side = "long", price = 105.0, stop_loss = 99.0, take_profit = 120.0, reason = "BREAK" })
  end
end
return M
"#;
    let prices = [
        (100.0, 101.0, 99.5, 100.5),
        (100.5, 102.0, 100.0, 101.5),
        (101.5, 103.0, 101.0, 102.0),
        (102.0, 104.0, 101.5, 103.5),
        (104.0, 106.5, 103.5, 106.0),
        (106.0, 108.0, 105.5, 107.0),
    ];
    let mut bars: Vec<Bar> = prices
        .iter()
        .enumerate()
        .map(|(i, &(o, h, l, c))| Bar {
            datetime: Utc
                .with_ymd_and_hms(2026, 1, 10, 10 + i as u32, 0, 0)
                .single()
                .unwrap(),
            open: o,
            high: h,
            low: l,
            close: c,
            volume: 100.0,
            index: 0,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: String::new(),
        })
        .collect();
    crate::model::annotate_bars(&mut bars, 3600);
    let req = crate::engine::BacktestRequest {
        version_hash: "v1".into(),
        symbol: "TEST".into(),
        exchange: None,
        date_from: bars[0].datetime,
        date_to: bars[5].datetime,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        params: Map::new(),
        indicator_params: Map::new(),
    };
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut program = Program::build_strategy(
        resolver,
        "1h",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 3600, |_, _, _| Ok(()))
            .unwrap();
    assert_eq!(
        outcome.trade_count, 1,
        "stop order must persist until bar 4 breaks 105"
    );
    assert_eq!(outcome.trades[0].entry_time, bars[4].datetime);
    assert!((outcome.trades[0].entry_price - 105.0).abs() < 1e-6);
}

#[test]
fn backtest_pre_window_warms_up_stateful_pattern_without_early_trades() {
    // Strategy requires 20 bars accumulated inside `on_bar` before it can enter.
    let strategy = r#"
local M = {}
function M.init(ctx)
  return { seen = 0 }
end
function M.on_bar(state, bar, ctx)
  state.seen = state.seen + 1
  if state.seen >= 20 and ctx:position() == nil and bar.seconds_to_session_end > 3600 then
    ctx:enter_market({ side = "long", reason = "WARM_STATE" })
  end
end
return M
"#;
    // 25 hourly bars: first 20 before date_from, last 5 inside window on one day.
    let mut bars = Vec::new();
    for i in 0..25 {
        let day = 10 + (i / 10) as u32;
        let hour = 8 + (i % 10) as u32;
        bars.push(Bar {
            datetime: Utc
                .with_ymd_and_hms(2026, 1, day, hour, 0, 0)
                .single()
                .unwrap(),
            open: 100.0,
            high: 101.0,
            low: 99.0,
            close: 100.5,
            volume: 50.0,
            index: 0,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: String::new(),
        });
    }
    crate::model::annotate_bars(&mut bars, 3600);
    let req = crate::engine::BacktestRequest {
        version_hash: "v1".into(),
        symbol: "TEST".into(),
        exchange: None,
        date_from: bars[20].datetime,
        date_to: bars[24].datetime,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        params: Map::new(),
        indicator_params: Map::new(),
    };
    let resolver = ArtifactResolver::new(None, None, HashMap::new());
    let mut program = Program::build_strategy(
        resolver,
        "1h",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 3600, |_, _, _| Ok(()))
            .unwrap();
    assert_eq!(
        outcome.trade_count, 1,
        "pre-window replay should warm up state before date_from"
    );
    assert!(
        outcome.trades[0].entry_time >= req.date_from,
        "no trades may open before date_from"
    );
}

#[test]
fn warmup_calendar_lookback_scales_for_non_24_7_markets() {
    let h1 = crate::db::warmup_calendar_lookback(60, 3600);
    assert!(
        h1.num_days() >= 14,
        "60 H1 bars need at least 2 weeks of calendar lookback for equities/MOEX, got {}d",
        h1.num_days()
    );
    let d1 = crate::db::warmup_calendar_lookback(60, 86400);
    assert!(d1.num_days() >= 110, "60 D1 bars need >= 110 calendar days");
}

#[test]
fn backtest_collects_and_deduplicates_wave_segments_from_custom_indicator() {
    let custom_ind = r#"
local M = {}
M.meta = {
    code = "test_waves",
    output_type = "segments",
    scale = "price",
    outputs = { "segments" },
    params = { { name = "mult", type = "float", default = 1.0 } },
}
function M.init(ctx, params)
    return { n = 0, mult = params.mult or 1.0 }
end
function M.update(state, bar)
    state.n = state.n + 1
    if state.n < 2 then return { segments = {} } end
    return {
        segments = {
            {
                ordinal = 1,
                side = "short",
                status = state.n >= 4 and "touched" or "armed",
                armed_at = bar.datetime,
                ended_at = bar.datetime,
                p1 = { time = bar.datetime, price = 100.0 * state.mult },
                n1 = { time = bar.datetime, price = 95.0 },
                p2 = { time = bar.datetime, price = 105.0 },
                n2 = { time = bar.datetime, price = 98.0 },
                wave_end_price = 107.0,
                neck_end_price = 99.0,
                trigger_price = 107.0,
            }
        }
    }
end
return M
"#;
    let strategy = r#"
local M = {}
function M.init(ctx)
    return { w = ctx.indicator("test_waves", {}) }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    let mut drafts = HashMap::new();
    drafts.insert("test_waves".to_string(), custom_ind.to_string());
    let resolver = ArtifactResolver::new(None, None, drafts);
    let bars = synth_bars(6);
    let req = crate::engine::BacktestRequest {
        version_hash: "v1".into(),
        symbol: "TEST".into(),
        exchange: None,
        date_from: bars[0].datetime,
        date_to: bars.last().unwrap().datetime,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        params: Map::new(),
        indicator_params: Map::new(),
    };
    let mut program = Program::build_strategy(
        resolver,
        "1min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    let segs = outcome
        .wave_segments
        .as_array()
        .expect("wave_segments array");
    assert_eq!(
        segs.len(),
        1,
        "segment ordinal=1 should be updated in place"
    );
    assert_eq!(segs[0]["status"], json!("touched"));
    assert_eq!(segs[0]["p1"]["price"].as_f64(), Some(100.0));
}

#[test]
fn trading_helper_style_setup_and_signals_produce_wave_segments() {
    // Mirrors trading_helper/backtest_engine/luau/krechetov_waves.luau:
    // 1-arg init(params) + returning { short_setup, long_setup, signals } with numeric ts.
    let custom_ind = r#"
local M = {}
M.meta = {
    code = "krechetov_waves",
    output_type = "segments",
    scale = "price",
    outputs = { "segments" },
    params = { { name = "min_trend_pct", type = "float", default = 0.02 } },
}
function M.init(params)
    return { n = 0, min_trend_pct = tonumber(params.min_trend_pct) or 0.02, p1_ts = nil }
end
function M.update(state, bar)
    state.n = state.n + 1
    if state.n == 1 then
        state.p1_ts = bar.ts_epoch
        return { signals = {} }
    end
    local p1 = { ts = state.p1_ts, price = 100.0 }
    local n1 = { ts = state.p1_ts + 60, price = 95.0 }
    local p2 = { ts = state.p1_ts + 120, price = 104.0 }
    local n2 = { ts = state.p1_ts + 180, price = 97.0 }
    if state.n < 5 then
        return {
            short_setup = {
                armed = true,
                p1 = p1, n1 = n1, p2 = p2, n2 = n2,
                line_price = 106.0,
                neck_price = 98.0,
            },
            signals = {},
        }
    elseif state.n == 5 then
        return {
            signals = {
                {
                    side = "short",
                    entry_price = bar.close,
                    wave = 108.0,
                    neck = 98.5,
                    p1 = p1, n1 = n1, p2 = p2, n2 = n2,
                    armed_ts = state.p1_ts + 180,
                    trigger_price = 107.5,
                }
            }
        }
    end
    return { signals = {} }
end
return M
"#;
    let strategy = r#"
local M = {}
function M.init(ctx)
    return { kw = ctx.indicator("krechetov_waves", { min_trend_pct = 0.01 }) }
end
function M.on_bar(state, bar, ctx)
    local v = state.kw:at(0)
    if type(v) == "table" and type(v.signals) == "table" and #v.signals > 0 then
        local sig = v.signals[1]
        ctx.enter_market({ side = sig.side, price = sig.entry_price, reason = "KRECHETOV" })
    end
end
return M
"#;
    let mut drafts = HashMap::new();
    drafts.insert("krechetov_waves".to_string(), custom_ind.to_string());
    let resolver = ArtifactResolver::new(None, None, drafts);
    let bars = synth_bars(8);
    let req = crate::engine::BacktestRequest {
        version_hash: "v1".into(),
        symbol: "TEST".into(),
        exchange: None,
        date_from: bars[0].datetime,
        date_to: bars.last().unwrap().datetime,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        params: Map::new(),
        indicator_params: Map::new(),
    };
    let mut program = Program::build_strategy(
        resolver,
        "1min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    let segs = outcome.wave_segments.as_array().expect("wave_segments");
    assert_eq!(segs.len(), 1, "expected 1 triggered krechetov segment");
    assert_eq!(segs[0]["side"], json!("short"));
    assert_eq!(segs[0]["status"], json!("triggered"));
    assert_eq!(segs[0]["wave_end_price"].as_f64(), Some(108.0));
    assert_eq!(segs[0]["neck_end_price"].as_f64(), Some(98.5));
    assert!(
        segs[0]["p1"]["time"].as_str().unwrap_or("").ends_with('Z'),
        "p1.time must be normalized to RFC3339 UTC"
    );
    assert_eq!(outcome.trade_count, 1, "strategy should enter on signal");
}

#[test]
fn live_state_export_and_restore_preserves_state_and_handles() {
    let strategy = r#"
local M = {}
function M.init(ctx)
    return {
        sma = ctx.indicator("sma", { period = 2 }),
        counter = 0,
        note = "init",
    }
end
function M.on_bar(state, bar, ctx)
    state.counter = (state.counter or 0) + 1
    local v = state.sma:at(0)
    if v ~= nil and state.counter == 3 then
        state.note = "fired"
        ctx.enter_market({ side = "long", price = bar.close, reason = "STATEFUL" })
    end
end
return M
"#;
    let bars = synth_bars(6);
    // Tick 1: run bars 0..=3 (sma warmup=2 -> on_bar runs on idx 2 and 3 => counter reaches 2).
    let mut p1 = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    let actions1 =
        crate::engine::run_live_bars_with_state(&mut p1, &bars[..4], None, None, None).unwrap();
    assert!(actions1.is_empty());
    let saved = p1.export_state();
    assert_eq!(saved["counter"].as_i64(), Some(2));
    assert!(
        saved.get("sma").is_none(),
        "UserData handle must not serialize"
    );

    // Tick 2: fresh VM restores saved_state and evaluates only new bar 4 -> counter == 3 -> fires!
    let mut p2 = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    let actions2 = crate::engine::run_live_bars_with_state(
        &mut p2,
        &bars[..5],
        None,
        Some(&saved),
        Some(bars[3].ts()),
    )
    .unwrap();
    assert_eq!(
        actions2.len(),
        1,
        "restored counter=2 + new bar => fires at 3"
    );
    assert_eq!(actions2[0]["reason"], json!("STATEFUL"));
    let saved2 = p2.export_state();
    assert_eq!(saved2["counter"].as_i64(), Some(3));
    assert_eq!(saved2["note"], json!("fired"));
}
