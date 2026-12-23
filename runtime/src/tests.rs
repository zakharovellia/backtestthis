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
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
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
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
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
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
        })
        .collect();
    crate::model::annotate_bars(&mut bars, 3600);
    let req = crate::engine::BacktestRequest {
        version_hash: "v1".into(),
        symbol: "TEST".into(),
        exchange: None,
        timeframe: None,
        date_from: bars[0].datetime,
        date_to: bars[5].datetime,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        risk_pct: None,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        warmup_bars: None,
        context_bars: HashMap::new(),
        params: Map::new(),
        indicator_params: Map::new(),
        instrument: crate::model::InstrumentSpec::default(),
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
    assert_eq!(outcome.signals[0].time, bars[4].datetime);
    assert!((outcome.signals[0].price - 105.0).abs() < 1e-6);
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
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
        });
    }
    crate::model::annotate_bars(&mut bars, 3600);
    let req = crate::engine::BacktestRequest {
        version_hash: "v1".into(),
        symbol: "TEST".into(),
        exchange: None,
        timeframe: None,
        date_from: bars[20].datetime,
        date_to: bars[24].datetime,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        risk_pct: None,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        warmup_bars: None,
        context_bars: HashMap::new(),
        params: Map::new(),
        indicator_params: Map::new(),
        instrument: crate::model::InstrumentSpec::default(),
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
        outcome.signals[0].time >= req.date_from,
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
        timeframe: None,
        date_from: bars[0].datetime,
        date_to: bars.last().unwrap().datetime,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        risk_pct: None,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        warmup_bars: None,
        context_bars: HashMap::new(),
        params: Map::new(),
        indicator_params: Map::new(),
        instrument: crate::model::InstrumentSpec::default(),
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
        timeframe: None,
        date_from: bars[0].datetime,
        date_to: bars.last().unwrap().datetime,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        risk_pct: None,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        warmup_bars: None,
        context_bars: HashMap::new(),
        params: Map::new(),
        indicator_params: Map::new(),
        instrument: crate::model::InstrumentSpec::default(),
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

#[test]
fn instrument_spec_multiplier_and_lot_rounding() {
    use crate::model::InstrumentSpec;

    // MOEX NG futures: tick_size=0.001, point_value=8.49 RUB -> multiplier=8490.0, lot=1
    let ng = InstrumentSpec {
        symbol: "NGZ6".into(),
        exchange: "MOEX".into(),
        asset_type: Some("FUTURES".into()),
        tick_size: Some(0.001),
        point_value: Some(8.49),
        lot_size: Some(1.0),
    };
    assert!((ng.price_unit_value() - 8490.0).abs() < 1e-6);
    assert!(ng.is_futures());
    assert_eq!(ng.round_qty(1.84), 1.0);
    assert_eq!(ng.round_qty(0.99), 0.0);

    // MOEX stock SBER: lot_size=10, no point_value -> multiplier=1.0
    let sber = InstrumentSpec {
        symbol: "SBER".into(),
        exchange: "MOEX".into(),
        asset_type: Some("EQUITIES".into()),
        tick_size: Some(0.01),
        point_value: None,
        lot_size: Some(10.0),
    };
    assert_eq!(sber.price_unit_value(), 1.0);
    assert!(!sber.is_futures());
    assert_eq!(sber.round_qty(33.9), 30.0);
    assert_eq!(sber.round_qty(9.9), 0.0);

    // Bybit linear perp BTCUSDT: qtyStep=0.001 (float epsilon 1000 / 100000 = 0.01)
    let btc = InstrumentSpec {
        symbol: "BTCUSDT".into(),
        exchange: "BYBIT".into(),
        asset_type: None,
        tick_size: Some(0.1),
        point_value: None,
        lot_size: Some(0.001),
    };
    assert_eq!(btc.price_unit_value(), 1.0);
    assert_eq!(btc.round_qty(1000.0 / 100_000.0), 0.01);
    assert_eq!(btc.round_qty(0.0039), 0.003);
}

fn test_req(
    symbol: &str,
    from: chrono::DateTime<Utc>,
    to: chrono::DateTime<Utc>,
) -> crate::engine::BacktestRequest {
    crate::engine::BacktestRequest {
        version_hash: "v1".into(),
        symbol: symbol.into(),
        exchange: None,
        timeframe: None,
        date_from: from,
        date_to: to,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        risk_pct: None,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        warmup_bars: None,
        context_bars: HashMap::new(),
        params: Map::new(),
        indicator_params: Map::new(),
        instrument: crate::model::InstrumentSpec::default(),
    }
}

fn moex_calendar() -> crate::calendar::ExchangeCalendar {
    use crate::calendar::{parse_timezone, ExchangeCalendar};
    use chrono::NaiveTime;
    let mut moex = ExchangeCalendar::new("MOEX", parse_timezone("Europe/Moscow").unwrap(), false);
    for wd in 1..=5 {
        moex.add_session(
            wd,
            NaiveTime::from_hms_opt(9, 50, 0).unwrap(),
            NaiveTime::from_hms_opt(18, 40, 0).unwrap(),
        );
        moex.add_session(
            wd,
            NaiveTime::from_hms_opt(19, 0, 0).unwrap(),
            NaiveTime::from_hms_opt(23, 50, 0).unwrap(),
        );
    }
    moex
}

#[test]
fn backtest_futures_multiplier_sizes_contracts_and_computes_rub_pnl() {
    // MOEX NG futures: tick=0.001, point_value=8.49 -> 8490 RUB per 1.0 price unit.
    // Price opens at 3.200 -> 1 contract notional = 27_168 RUB.
    // Capital = 100_000, position_size_pct = 50% (target 50_000) -> 1 whole contract.
    // Exit at 3.300 (+0.100) -> gross PnL = 0.100 * 1 * 8490 = 849 RUB.
    // Commission 0.1% on entry (27.168) + exit (28.017) = 55.185 RUB -> net PnL = 793.815 RUB.
    let strategy = r#"
local M = {}
function M.init(ctx)
    local inst = ctx:instrument()
    return {
        entered = false,
        init_mult = inst.price_unit_value,
        init_is_futures = inst.is_futures,
    }
end
function M.on_bar(state, bar, ctx)
    local inst = ctx:instrument()
    assert(inst.tick_size == 0.001, "expected tick_size 0.001")
    assert(math.abs(inst.price_unit_value - 8490.0) < 1e-6, "expected mult 8490")
    assert(state.init_is_futures == true, "expected is_futures in init")
    if not state.entered and ctx:position() == nil then
        state.entered = true
        ctx:enter_market({ side = "long", reason = "FUT_LONG" })
    elseif ctx:position() ~= nil and bar.close >= 3.300 then
        ctx:exit_market({ reason = "FUT_EXIT" })
    end
end
return M
"#;
    let prices = [3.180, 3.200, 3.250, 3.300, 3.300];
    let mut bars: Vec<Bar> = prices
        .iter()
        .enumerate()
        .map(|(i, &p)| {
            Bar::new(
                Utc.with_ymd_and_hms(2026, 2, 10, 10, i as u32, 0).unwrap(),
                p,
                p + 0.005,
                p - 0.005,
                p,
                100.0,
            )
        })
        .collect();
    crate::model::annotate_bars(&mut bars, 60);
    let ng_spec = crate::model::InstrumentSpec {
        symbol: "NGZ6".into(),
        exchange: "MOEX".into(),
        asset_type: Some("FUTURES".into()),
        tick_size: Some(0.001),
        point_value: Some(8.49),
        lot_size: Some(1.0),
    };
    let mut req = test_req("NGZ6", bars[0].datetime, bars.last().unwrap().datetime);
    req.exchange = Some("MOEX".into());
    req.position_size_pct = 50.0;
    req.commission_pct = 0.1;
    req.instrument = ng_spec.clone();
    let mut program = Program::build_strategy_with_options(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        None,
        strategy,
        Map::new(),
        Map::new(),
        ng_spec,
        0,
        HashMap::new(),
        50,
        5000,
    )
    .unwrap();
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    assert_eq!(outcome.trade_count, 1);
    assert_eq!(outcome.signals.len(), 2);
    let entry_sig = &outcome.signals[0];
    let exit_sig = &outcome.signals[1];
    assert_eq!(entry_sig.qty, 1.0, "must buy 1 whole futures contract");
    assert!((entry_sig.price - 3.200).abs() < 1e-9);
    assert!((exit_sig.price - 3.300).abs() < 1e-9);
    let expected_entry_notional = 3.200 * 1.0 * 8490.0;
    let expected_exit_notional = 3.300 * 1.0 * 8490.0;
    let expected_gross = (3.300 - 3.200) * 1.0 * 8490.0;
    let expected_fee = (expected_entry_notional + expected_exit_notional) * 0.001;
    let expected_pnl = expected_gross - expected_fee;
    assert!(
        (exit_sig.realized_pnl - expected_pnl).abs() < 1e-6,
        "pnl_abs={} want {}",
        exit_sig.realized_pnl,
        expected_pnl
    );
    assert!(
        (exit_sig.realized_pnl_pct - expected_pnl / expected_entry_notional * 100.0).abs() < 1e-6,
        "pnl_pct={}",
        exit_sig.realized_pnl_pct
    );
    // Mark-to-market on bar 2 (close 3.250): cash(100_000 - entry_fee) + 0.050 * 8490
    let eq_bar2 = outcome.equity.as_array().unwrap()[2]["equity"]
        .as_f64()
        .unwrap();
    let expected_eq_bar2 = 100_000.0 - expected_entry_notional * 0.001 + 0.050 * 8490.0;
    assert!(
        (eq_bar2 - expected_eq_bar2).abs() < 1e-6,
        "mtm equity bar2={} want {}",
        eq_bar2,
        expected_eq_bar2
    );
    assert_eq!(
        outcome.resolved_deps["instrument"]["price_unit_value"].as_f64(),
        Some(8490.0)
    );
}

#[test]
fn backtest_skips_entry_cleanly_when_budget_below_one_lot() {
    // 1 contract of RI costs 100_000 * 1.65 = 165_000 RUB; budget is 10_000 RUB -> qty = 0.
    // Must not open a position, charge commission, or emit phantom entry events.
    let strategy = r#"
local M = {}
function M.on_bar(state, bar, ctx)
    if ctx:position() == nil then
        ctx:enter_market({ side = "long", reason = "TOO_SMALL" })
    end
end
return M
"#;
    let bars = synth_bars(5);
    let ri_spec = crate::model::InstrumentSpec {
        symbol: "RIH7".into(),
        exchange: "MOEX".into(),
        asset_type: Some("FUTURES".into()),
        tick_size: Some(10.0),
        point_value: Some(16.5),
        lot_size: Some(1.0),
    };
    let mut req = test_req("RIH7", bars[0].datetime, bars.last().unwrap().datetime);
    req.exchange = Some("MOEX".into());
    req.initial_capital = 100.0;
    req.commission_pct = 1.0;
    req.instrument = ri_spec.clone();
    let mut program = Program::build_strategy_with_options(
        ArtifactResolver::new(None, None, HashMap::new()),
        "5min",
        None,
        strategy,
        Map::new(),
        Map::new(),
        ri_spec,
        0,
        HashMap::new(),
        50,
        5000,
    )
    .unwrap();
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 300, |_, _, _| Ok(())).unwrap();
    assert_eq!(outcome.trade_count, 0);
    assert!(outcome.events.is_empty(), "must not emit phantom events");
    assert_eq!(outcome.net_profit_pct, 0.0, "must not deduct phantom fee");
}

#[test]
fn exchange_calendar_moex_sessions_and_live_tail() {
    use crate::calendar::{parse_timezone, ExchangeCalendar};
    use chrono::NaiveTime;

    let mut moex = ExchangeCalendar::new("MOEX", parse_timezone("Europe/Moscow").unwrap(), false);
    for wd in 1..=5 {
        moex.add_session(
            wd,
            NaiveTime::from_hms_opt(9, 50, 0).unwrap(),
            NaiveTime::from_hms_opt(18, 40, 0).unwrap(),
        );
        moex.add_session(
            wd,
            NaiveTime::from_hms_opt(19, 0, 0).unwrap(),
            NaiveTime::from_hms_opt(23, 50, 0).unwrap(),
        );
    }

    // 2026-02-10 is a Tuesday (MSK = UTC+3):
    // 09:50 MSK = 06:50Z, 18:39 MSK = 15:39Z, 23:49 MSK = 20:49Z (closes at 20:50Z)
    let times = [
        Utc.with_ymd_and_hms(2026, 2, 10, 6, 50, 0).unwrap(),
        Utc.with_ymd_and_hms(2026, 2, 10, 15, 39, 0).unwrap(),
        Utc.with_ymd_and_hms(2026, 2, 10, 20, 48, 0).unwrap(),
        Utc.with_ymd_and_hms(2026, 2, 10, 20, 49, 0).unwrap(),
    ];
    let mut bars: Vec<Bar> = times
        .iter()
        .map(|&dt| Bar {
            datetime: dt,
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
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
        })
        .collect();
    moex.annotate_bars(&mut bars, 60, false);

    assert!(bars[0].is_session_start);
    assert!(!bars[0].is_session_end);
    assert_eq!(bars[0].trading_date, "2026-02-10");
    assert_eq!(bars[0].seconds_to_session_end, 839 * 60);

    // End of main session (18:39 MSK) is NOT session end because evening session runs until 23:50 MSK.
    assert!(!bars[1].is_session_end);
    assert_eq!(bars[1].seconds_to_session_end, 310 * 60);

    // 23:48 MSK -> 60s left; 23:49 MSK -> session end, 0s left.
    assert!(!bars[2].is_session_end);
    assert_eq!(bars[2].seconds_to_session_end, 60);
    assert!(bars[3].is_session_end);
    assert_eq!(bars[3].seconds_to_session_end, 0);

    // Live tail mid-day (14:00 MSK = 11:00Z): must NOT be marked session_end.
    let mut live_bars = vec![Bar {
        datetime: Utc.with_ymd_and_hms(2026, 2, 10, 11, 0, 0).unwrap(),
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
        session_index: 0,
        is_window_end: false,
        seconds_to_window_end: 0,
        in_session: true,
    }];
    moex.annotate_bars(&mut live_bars, 60, true);
    assert!(!live_bars[0].is_session_end);
    assert_eq!(live_bars[0].seconds_to_session_end, 589 * 60);
}

#[test]
fn exchange_calendar_nyse_dst_holidays_and_special_short_day() {
    use crate::calendar::{parse_timezone, ExchangeCalendar};
    use chrono::{NaiveDate, NaiveTime};

    let mut nyse =
        ExchangeCalendar::new("NYSE", parse_timezone("America/New_York").unwrap(), false);
    for wd in 1..=5 {
        nyse.add_session(
            wd,
            NaiveTime::from_hms_opt(9, 30, 0).unwrap(),
            NaiveTime::from_hms_opt(16, 0, 0).unwrap(),
        );
    }
    // Black Friday short session: 09:30–13:00 EST (14:30–18:00 UTC)
    nyse.add_special(
        NaiveDate::from_ymd_opt(2026, 11, 27).unwrap(),
        false,
        NaiveTime::from_hms_opt(9, 30, 0),
        NaiveTime::from_hms_opt(13, 0, 0),
    );
    // Thanksgiving holiday beats special/grid
    nyse.add_holiday(NaiveDate::from_ymd_opt(2026, 11, 26).unwrap());

    assert!(nyse
        .session_bounds(NaiveDate::from_ymd_opt(2026, 11, 26).unwrap())
        .is_none());

    // Summer EDT (UTC-4): 16:00 EDT = 20:00Z -> bar 19:59Z is session end.
    // Winter EST (UTC-5): 16:00 EST = 21:00Z -> bar 19:59Z has 1 hour left, 20:59Z is session end.
    // Short day 2026-11-27 (EST): 13:00 EST = 18:00Z -> bar 17:59Z is session end.
    let make_bar = |dt| Bar {
        datetime: dt,
        open: 100.0,
        high: 101.0,
        low: 99.0,
        close: 100.0,
        volume: 1.0,
        index: 0,
        is_session_start: false,
        is_session_end: false,
        seconds_to_session_end: 0,
        trading_date: String::new(),
        session_index: 0,
        is_window_end: false,
        seconds_to_window_end: 0,
        in_session: true,
    };
    let mut summer = vec![make_bar(
        Utc.with_ymd_and_hms(2026, 6, 10, 19, 59, 0).unwrap(),
    )];
    nyse.annotate_bars(&mut summer, 60, true);
    assert!(summer[0].is_session_end);
    assert_eq!(summer[0].seconds_to_session_end, 0);

    let mut winter = vec![
        make_bar(Utc.with_ymd_and_hms(2026, 1, 14, 19, 59, 0).unwrap()),
        make_bar(Utc.with_ymd_and_hms(2026, 1, 14, 20, 59, 0).unwrap()),
    ];
    nyse.annotate_bars(&mut winter, 60, true);
    assert!(!winter[0].is_session_end);
    assert_eq!(winter[0].seconds_to_session_end, 3600);
    assert!(winter[1].is_session_end);
    assert_eq!(winter[1].seconds_to_session_end, 0);

    let mut short_day = vec![make_bar(
        Utc.with_ymd_and_hms(2026, 11, 27, 17, 59, 0).unwrap(),
    )];
    nyse.annotate_bars(&mut short_day, 60, true);
    assert!(short_day[0].is_session_end);
    assert_eq!(short_day[0].seconds_to_session_end, 0);
}

#[test]
fn exchange_calendar_warmup_skips_long_holidays_and_overnight_daily_aggregation() {
    use crate::calendar::{parse_timezone, ExchangeCalendar};
    use chrono::{NaiveDate, NaiveTime};

    // MOEX with Jan 1–8 closed (New Year holidays): warmup before Jan 12 must reach back to December.
    let mut moex = ExchangeCalendar::new("MOEX", parse_timezone("Europe/Moscow").unwrap(), false);
    for wd in 1..=5 {
        moex.add_session(
            wd,
            NaiveTime::from_hms_opt(9, 50, 0).unwrap(),
            NaiveTime::from_hms_opt(23, 50, 0).unwrap(),
        );
    }
    for day in 1..=8 {
        moex.add_holiday(NaiveDate::from_ymd_opt(2026, 1, day).unwrap());
    }
    let until = Utc.with_ymd_and_hms(2026, 1, 12, 7, 0, 0).unwrap();
    let lookback = moex.warmup_lookback(until, 5, 86_400);
    assert!(
        lookback.num_days() >= 18,
        "5 trading days across 8-day holiday must look back >=18 calendar days, got {}d",
        lookback.num_days()
    );

    // CME Globex overnight session: 17:00–16:00 America/Chicago (crosses midnight).
    let mut cme = ExchangeCalendar::new("CME", parse_timezone("America/Chicago").unwrap(), false);
    for wd in 1..=5 {
        cme.add_session(
            wd,
            NaiveTime::from_hms_opt(17, 0, 0).unwrap(),
            NaiveTime::from_hms_opt(16, 0, 0).unwrap(),
        );
    }
    // 2026-03-10 18:00 CDT = 23:00Z -> belongs to 2026-03-11 session (closes 2026-03-11 21:00Z).
    // 2026-03-11 15:59 CDT = 20:59Z -> same 2026-03-11 session, last minute!
    let mut bars = vec![
        Bar {
            datetime: Utc.with_ymd_and_hms(2026, 3, 10, 23, 0, 0).unwrap(),
            open: 5000.0,
            high: 5010.0,
            low: 4995.0,
            close: 5005.0,
            volume: 10.0,
            index: 0,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: String::new(),
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
        },
        Bar {
            datetime: Utc.with_ymd_and_hms(2026, 3, 11, 20, 59, 0).unwrap(),
            open: 5005.0,
            high: 5020.0,
            low: 5000.0,
            close: 5015.0,
            volume: 20.0,
            index: 0,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: String::new(),
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
        },
    ];
    cme.annotate_bars(&mut bars, 60, false);
    assert_eq!(bars[0].trading_date, "2026-03-11");
    assert_eq!(bars[1].trading_date, "2026-03-11");
    assert!(bars[1].is_session_end);
    assert_eq!(bars[1].seconds_to_session_end, 0);

    // Daily HTF aggregation must merge both bars into ONE 2026-03-11 daily bar closing at 21:00Z.
    let daily = crate::model::aggregate_bars_with_calendar(&bars, 86_400, Some(&cme));
    assert_eq!(daily.len(), 1);
    assert_eq!(daily[0].0.trading_date, "2026-03-11");
    assert_eq!(daily[0].0.open, 5000.0);
    assert_eq!(daily[0].0.high, 5020.0);
    assert_eq!(daily[0].0.low, 4995.0);
    assert_eq!(daily[0].0.close, 5015.0);
    assert_eq!(daily[0].0.volume, 30.0);
    assert_eq!(
        daily[0].1,
        Utc.with_ymd_and_hms(2026, 3, 11, 21, 0, 0)
            .unwrap()
            .timestamp()
    );
}

#[test]
fn explicit_timeframe_and_htf_context_declarations_work() {
    let strategy = r#"
local M = {}
M.meta = {
    timeframe = "15min",
    warmup_bars = 10,
    context_bars = { ["1h"] = 40, ["1D"] = 200 },
    context_days = { ["1D"] = 400, ["1h"] = 30 },
}
function M.init(ctx)
    return {
        sma_h1 = ctx.indicator("sma", { period = 10 }, { timeframe = "1h", context_bars = 60 }),
        sma_d1 = ctx.indicator("sma", { period = 20 }, { timeframe = "1D" }),
    }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    // Without override: honors M.meta.timeframe = "15min"
    let prog = Program::build_strategy(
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
    assert_eq!(prog.base_tf, "15min");
    assert_eq!(prog.base_step_secs, 900);
    // Needs daily HTF: max(node_warmup=20, context_bars=200) = 200 bars, 400 days
    assert_eq!(prog.needs_daily_htf(), Some((200, 400)));
    // Intraday HTF 1h context_bars = max(40, 60) = 60 H1 bars = 240 M15 bars
    assert_eq!(prog.htf_context_bars.get(&3600), Some(&60));
    assert_eq!(prog.required_base_pre_days(), 400);

    // With explicit request override_tf = Some("1h") and context_bars override:
    let mut ctx_override = HashMap::new();
    ctx_override.insert("1D".to_string(), 250);
    let prog_override = Program::build_strategy_with_options(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        Some("1h"),
        strategy,
        Map::new(),
        Map::new(),
        crate::model::InstrumentSpec::default(),
        25,
        ctx_override,
        50,
        5000,
    )
    .unwrap();
    assert_eq!(prog_override.base_tf, "1h");
    assert_eq!(prog_override.base_step_secs, 3600);
    assert_eq!(prog_override.needs_daily_htf(), Some((250, 400)));
}

#[test]
fn external_daily_bars_warm_up_1d_indicator_for_m1_strategy_without_lookahead() {
    // M1 strategy uses 1D SMA(3). We provide 3 prior daily bars via set_external_daily_bars
    // (closes: 100, 110, 120 -> SMA(3) = 110.0) and only 3 minute bars on day 4!
    let strategy = r#"
local M = {}
function M.init(ctx)
    return {
        d1_sma = ctx.indicator("sma", { period = 3 }, { timeframe = "1D" }),
        entered = false,
    }
end
function M.on_bar(state, bar, ctx)
    local v = state.d1_sma:at(0)
    if v ~= nil and math.abs(v - 110.0) < 1e-6 and not state.entered then
        state.entered = true
        ctx:enter_market({ side = "long", reason = "D1_SMA_READY" })
    end
end
return M
"#;
    let mut program = Program::build_strategy(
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
    // Before attaching external daily bars, 1D SMA(3) would demand 3 * 1440 = 4320 M1 warmup bars.
    assert_eq!(program.warmup_bars, 4320);

    let daily_bars: Vec<Bar> = [(10, 100.0), (11, 110.0), (12, 120.0)]
        .iter()
        .map(|&(day, close)| Bar {
            datetime: Utc.with_ymd_and_hms(2026, 2, day, 0, 0, 0).unwrap(),
            open: close,
            high: close,
            low: close,
            close,
            volume: 1000.0,
            index: 0,
            is_session_start: true,
            is_session_end: true,
            seconds_to_session_end: 0,
            trading_date: format!("2026-02-{day:02}"),
            session_index: 0,
            is_window_end: true,
            seconds_to_window_end: 0,
            in_session: true,
        })
        .collect();
    program.set_external_daily_bars(daily_bars);
    // Now base warmup drops to 0 because 1D SMA(3) is warmed up by external_daily_bars!
    assert_eq!(program.warmup_bars, 0);

    // Only 3 minute bars on 2026-02-13: SMA(3) of Feb 10..12 (110.0) is immediately available.
    let mut m1_bars: Vec<Bar> = (0..3)
        .map(|m| Bar {
            datetime: Utc.with_ymd_and_hms(2026, 2, 13, 10, m, 0).unwrap(),
            open: 125.0,
            high: 126.0,
            low: 124.0,
            close: 125.0 + m as f64,
            volume: 10.0,
            index: 0,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: String::new(),
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
        })
        .collect();
    crate::model::annotate_bars(&mut m1_bars, 60);
    let req = crate::engine::BacktestRequest {
        version_hash: "v1".into(),
        symbol: "TEST".into(),
        exchange: None,
        timeframe: Some("1min".into()),
        date_from: m1_bars[0].datetime,
        date_to: m1_bars.last().unwrap().datetime,
        initial_capital: 100_000.0,
        position_size_pct: 10.0,
        risk_pct: None,
        commission_pct: 0.0,
        slippage_pct: 0.0,
        warmup_bars: None,
        context_bars: HashMap::new(),
        params: Map::new(),
        indicator_params: Map::new(),
        instrument: crate::model::InstrumentSpec::default(),
    };
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &m1_bars, &req, 60, |_, _, _| Ok(()))
            .unwrap();
    assert_eq!(
        outcome.trade_count, 1,
        "1D SMA(3) from external_daily_bars must fire on M1 bar 0 without needing 4320 M1 bars"
    );
    assert_eq!(outcome.signals[0].reason, "D1_SMA_READY");
    assert_eq!(outcome.resolved_deps["timeframe"], json!("1min"));
}

#[test]
fn moex_clearing_windows_and_session_anchored_intraday_aggregation() {
    let moex = moex_calendar();
    let mk = |h_utc: u32, m_utc: u32, close: f64| {
        Bar::new(
            Utc.with_ymd_and_hms(2026, 2, 10, h_utc, m_utc, 0).unwrap(),
            close - 0.5,
            close + 1.0,
            close - 1.0,
            close,
            10.0,
        )
    };

    // 2026-02-10 (Tuesday, MSK = UTC+3):
    // 09:50 MSK (06:50Z), 18:38 MSK (15:38Z), 18:39 MSK (15:39Z),
    // 18:45 MSK (15:45Z - clearing!), 19:00 MSK (16:00Z), 23:49 MSK (20:49Z)
    let mut bars = vec![
        mk(6, 50, 100.0),
        mk(15, 38, 101.0),
        mk(15, 39, 102.0),
        mk(15, 45, 102.5),
        mk(16, 0, 103.0),
        mk(20, 49, 104.0),
    ];
    moex.annotate_bars(&mut bars, 60, false);

    // Main session open 09:50 MSK
    assert_eq!(bars[0].session_index, 0);
    assert!(bars[0].in_session);
    assert!(bars[0].is_session_start);
    assert!(!bars[0].is_window_end);

    // 18:38 MSK: 1 minute left until clearing at 18:40 MSK
    assert_eq!(bars[1].session_index, 0);
    assert!(bars[1].in_session);
    assert!(!bars[1].is_window_end);
    assert_eq!(bars[1].seconds_to_window_end, 60);

    // 18:39 MSK: last bar before clearing -> is_window_end=true, is_session_end=false
    assert_eq!(bars[2].session_index, 0);
    assert!(bars[2].in_session);
    assert!(bars[2].is_window_end);
    assert_eq!(bars[2].seconds_to_window_end, 0);
    assert!(!bars[2].is_session_end);
    assert_eq!(bars[2].seconds_to_session_end, 310 * 60);

    // 18:45 MSK: inside evening clearing break -> in_session=false, session_index=-1
    assert!(!bars[3].in_session);
    assert_eq!(bars[3].session_index, -1);
    assert!(!bars[3].is_window_end);

    // 19:00 MSK: evening session window index 1
    assert!(bars[4].in_session);
    assert_eq!(bars[4].session_index, 1);
    assert!(!bars[4].is_window_end);
    assert_eq!(bars[4].seconds_to_window_end, 289 * 60);

    // 23:49 MSK: end of both evening window and outer trading session
    assert!(bars[5].in_session);
    assert_eq!(bars[5].session_index, 1);
    assert!(bars[5].is_window_end);
    assert!(bars[5].is_session_end);
    assert_eq!(bars[5].seconds_to_window_end, 0);
    assert_eq!(bars[5].seconds_to_session_end, 0);

    // Calendar-anchored 1h aggregation on MOEX:
    // 09:50 & 09:55 -> [09:50, 10:00) MSK (06:50Z..07:00Z)
    // 18:00 & 18:39 -> [18:00, 18:40) MSK (15:00Z..15:40Z) — clamped at clearing!
    // 19:00 & 19:30 -> [19:00, 20:00) MSK (16:00Z..17:00Z) — separate window!
    // 23:00 & 23:49 -> [23:00, 23:50) MSK (20:00Z..20:50Z) — clamped at close!
    let m1 = vec![
        mk(6, 50, 100.0),
        mk(6, 55, 101.0),
        mk(15, 0, 110.0),
        mk(15, 39, 112.0),
        mk(16, 0, 120.0),
        mk(16, 30, 121.0),
        mk(20, 0, 130.0),
        mk(20, 49, 131.0),
    ];
    let h1 = crate::model::aggregate_bars_with_calendar(&m1, 3600, Some(&moex));
    assert_eq!(h1.len(), 4);
    assert_eq!(
        h1[0].0.datetime,
        Utc.with_ymd_and_hms(2026, 2, 10, 6, 50, 0).unwrap()
    );
    assert_eq!(
        h1[0].1,
        Utc.with_ymd_and_hms(2026, 2, 10, 7, 0, 0)
            .unwrap()
            .timestamp()
    );
    assert_eq!(
        h1[1].0.datetime,
        Utc.with_ymd_and_hms(2026, 2, 10, 15, 0, 0).unwrap()
    );
    assert_eq!(
        h1[1].1,
        Utc.with_ymd_and_hms(2026, 2, 10, 15, 40, 0)
            .unwrap()
            .timestamp()
    );
    assert_eq!(h1[1].0.close, 112.0);
    assert_eq!(
        h1[2].0.datetime,
        Utc.with_ymd_and_hms(2026, 2, 10, 16, 0, 0).unwrap()
    );
    assert_eq!(h1[2].0.open, 119.5);
    assert_eq!(
        h1[3].1,
        Utc.with_ymd_and_hms(2026, 2, 10, 20, 50, 0)
            .unwrap()
            .timestamp()
    );

    // Calendar-anchored 4h aggregation on MOEX must NOT merge 16:00..18:39 with 19:00..19:59!
    let m1_4h = vec![
        mk(13, 0, 105.0),  // 16:00 MSK (window 0)
        mk(15, 39, 108.0), // 18:39 MSK (window 0)
        mk(16, 0, 115.0),  // 19:00 MSK (window 1)
        mk(16, 30, 116.0), // 19:30 MSK (window 1)
    ];
    let h4 = crate::model::aggregate_bars_with_calendar(&m1_4h, 4 * 3600, Some(&moex));
    assert_eq!(h4.len(), 2, "4h candle must split across MOEX clearing");
    assert_eq!(
        h4[0].0.datetime,
        Utc.with_ymd_and_hms(2026, 2, 10, 13, 0, 0).unwrap()
    );
    assert_eq!(
        h4[0].1,
        Utc.with_ymd_and_hms(2026, 2, 10, 15, 40, 0)
            .unwrap()
            .timestamp()
    );
    assert_eq!(
        h4[1].0.datetime,
        Utc.with_ymd_and_hms(2026, 2, 10, 16, 0, 0).unwrap()
    );
    assert_eq!(
        h4[1].1,
        Utc.with_ymd_and_hms(2026, 2, 10, 17, 0, 0)
            .unwrap()
            .timestamp()
    );
}

#[test]
fn nyse_intraday_aggregation_anchors_to_half_hour_session_open() {
    use crate::calendar::{parse_timezone, ExchangeCalendar};
    use chrono::NaiveTime;

    let mut nyse =
        ExchangeCalendar::new("NYSE", parse_timezone("America/New_York").unwrap(), false);
    for wd in 1..=5 {
        nyse.add_session(
            wd,
            NaiveTime::from_hms_opt(9, 30, 0).unwrap(),
            NaiveTime::from_hms_opt(16, 0, 0).unwrap(),
        );
    }

    let mk = |month: u32, day: u32, h_utc: u32, m_utc: u32, close: f64| {
        Bar::new(
            Utc.with_ymd_and_hms(2026, month, day, h_utc, m_utc, 0)
                .unwrap(),
            close,
            close + 1.0,
            close - 1.0,
            close,
            5.0,
        )
    };

    // Summer EDT (UTC-4): 09:30 EDT = 13:30Z, 10:29 EDT = 14:29Z, 10:30 EDT = 14:30Z
    let edt_bars = vec![
        mk(6, 10, 13, 30, 200.0),
        mk(6, 10, 14, 29, 202.0),
        mk(6, 10, 14, 30, 205.0),
        mk(6, 10, 15, 15, 206.0),
    ];
    let h1 = crate::model::aggregate_bars_with_calendar(&edt_bars, 3600, Some(&nyse));
    assert_eq!(h1.len(), 2);
    assert_eq!(
        h1[0].0.datetime,
        Utc.with_ymd_and_hms(2026, 6, 10, 13, 30, 0).unwrap()
    );
    assert_eq!(
        h1[0].1,
        Utc.with_ymd_and_hms(2026, 6, 10, 14, 30, 0)
            .unwrap()
            .timestamp()
    );
    assert_eq!(h1[0].0.close, 202.0);
    assert_eq!(
        h1[1].0.datetime,
        Utc.with_ymd_and_hms(2026, 6, 10, 14, 30, 0).unwrap()
    );
    assert_eq!(h1[1].0.open, 205.0);

    // Winter EST (UTC-5): 4h bars anchor at 09:30 EST (14:30Z) -> [14:30Z, 18:30Z), [18:30Z, 21:00Z)
    let est_bars = vec![
        mk(1, 14, 14, 30, 300.0),
        mk(1, 14, 18, 29, 304.0),
        mk(1, 14, 18, 30, 305.0),
        mk(1, 14, 20, 59, 310.0),
    ];
    let h4 = crate::model::aggregate_bars_with_calendar(&est_bars, 4 * 3600, Some(&nyse));
    assert_eq!(h4.len(), 2);
    assert_eq!(
        h4[0].0.datetime,
        Utc.with_ymd_and_hms(2026, 1, 14, 14, 30, 0).unwrap()
    );
    assert_eq!(
        h4[0].1,
        Utc.with_ymd_and_hms(2026, 1, 14, 18, 30, 0)
            .unwrap()
            .timestamp()
    );
    assert_eq!(
        h4[1].0.datetime,
        Utc.with_ymd_and_hms(2026, 1, 14, 18, 30, 0).unwrap()
    );
    assert_eq!(
        h4[1].1,
        Utc.with_ymd_and_hms(2026, 1, 14, 21, 0, 0)
            .unwrap()
            .timestamp()
    );
}

#[test]
fn lua_strategy_sees_clearing_window_fields_and_moex_clamped_htf_candle() {
    let moex = moex_calendar();

    // Strategy reads bar.is_window_end and 1h SMA(1):
    // When 18:39 MSK closes the clamped [18:00, 18:40) 1h candle, SMA(1) updates to 112.0 immediately!
    let strategy = r#"
local M = {}
function M.init(ctx)
    return {
        h1_sma = ctx:indicator("sma", { period = 1 }, { timeframe = "1h" }),
        entered = false,
    }
end
function M.on_bar(state, bar, ctx)
    if bar.is_window_end and bar.session_index == 0 and bar.in_session then
        local v = state.h1_sma:at(0)
        if v ~= nil and math.abs(v - 112.0) < 1e-6 and not state.entered then
            state.entered = true
            ctx:enter_market({ side = "long", reason = "PRE_CLEARING_H1" })
        end
    end
end
return M
"#;

    let mk = |h_utc: u32, m_utc: u32, close: f64| {
        Bar::new(
            Utc.with_ymd_and_hms(2026, 2, 10, h_utc, m_utc, 0).unwrap(),
            close,
            close + 0.5,
            close - 0.5,
            close,
            10.0,
        )
    };

    // 60+ minutes before 18:39 MSK so warmup (60 bars for 1h SMA(1)) is satisfied
    let mut bars = Vec::new();
    for m in 0..60 {
        bars.push(mk(14, m, 100.0)); // 17:00..17:59 MSK
    }
    bars.push(mk(15, 0, 110.0)); // 18:00 MSK
    bars.push(mk(15, 39, 112.0)); // 18:39 MSK -> closes [18:00, 18:40) 1h candle
    bars.push(mk(16, 0, 113.0)); // 19:00 MSK -> fills entry at open
    moex.annotate_bars(&mut bars, 60, false);

    let mut program = Program::build_strategy(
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
    program.set_calendar(Some(moex));

    let mut req = test_req("SBER", bars[60].datetime, bars.last().unwrap().datetime);
    req.exchange = Some("MOEX".into());
    req.timeframe = Some("1min".into());
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    assert_eq!(outcome.trade_count, 1);
    assert_eq!(outcome.signals[0].reason, "PRE_CLEARING_H1");
}

#[test]
fn backtest_budget_scales_with_bar_count_and_updates_deadline() {
    use crate::engine::{
        compute_backtest_budget_ms, DEFAULT_BACKTEST_BASE_TIMEOUT_MS,
        DEFAULT_BACKTEST_MAX_TIMEOUT_MS, DEFAULT_BACKTEST_MS_PER_1K_BARS,
    };
    use crate::lua_engine::Deadline;

    let small = compute_backtest_budget_ms(
        1_000,
        DEFAULT_BACKTEST_BASE_TIMEOUT_MS,
        DEFAULT_BACKTEST_MS_PER_1K_BARS,
        DEFAULT_BACKTEST_MAX_TIMEOUT_MS,
    );
    assert_eq!(small, 60_600);

    let year_m1 = compute_backtest_budget_ms(
        525_600,
        DEFAULT_BACKTEST_BASE_TIMEOUT_MS,
        DEFAULT_BACKTEST_MS_PER_1K_BARS,
        DEFAULT_BACKTEST_MAX_TIMEOUT_MS,
    );
    // 60_000 + 526 * 600 = 375_600 ms (~6.2 min)
    assert_eq!(year_m1, 375_600);

    let huge = compute_backtest_budget_ms(
        2_000_000,
        DEFAULT_BACKTEST_BASE_TIMEOUT_MS,
        DEFAULT_BACKTEST_MS_PER_1K_BARS,
        DEFAULT_BACKTEST_MAX_TIMEOUT_MS,
    );
    assert_eq!(huge, DEFAULT_BACKTEST_MAX_TIMEOUT_MS);

    let dl = Deadline::new(50, 1_000);
    assert!(dl.remaining_total_ms() <= 1_000);
    dl.set_total_budget(300_000);
    assert!(
        dl.remaining_total_ms() > 250_000,
        "set_total_budget must extend deadline after bar loading"
    );
    dl.cancel();
    assert!(dl.exhausted());
}

#[test]
fn stateful_replay_scales_for_intraday_htf_and_honors_meta_replay_bars() {
    use crate::engine::STATEFUL_REPLAY_BARS;
    use crate::lua_engine::AUTO_HTF_REPLAY_CAP;

    // 1. M1 strategy with 1h HTF indicator -> automatically scales replay up to AUTO_HTF_REPLAY_CAP (15_000 M1 = 250 H1)
    let m1_with_h1 = r#"
local M = {}
function M.init(ctx)
    return { h1 = ctx:indicator("sma", { period = 10 }, { timeframe = "1h" }) }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    let p1 = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        m1_with_h1,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    assert_eq!(
        p1.recommended_replay_bars(STATEFUL_REPLAY_BARS),
        AUTO_HTF_REPLAY_CAP
    );

    // 2. M1 strategy with 15min HTF indicator -> 350 * 15 = 5_250 M1 bars
    let m1_with_m15 = r#"
local M = {}
function M.init(ctx)
    return { m15 = ctx:indicator("sma", { period = 5 }, { timeframe = "15min" }) }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    let p2 = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        m1_with_m15,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    assert_eq!(p2.recommended_replay_bars(STATEFUL_REPLAY_BARS), 350 * 15);

    // 3. M1 strategy without HTF -> stays at baseline 350
    let m1_plain = r#"
local M = {}
function M.init(ctx)
    return { sma = ctx:indicator("sma", { period = 10 }) }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    let p3 = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        m1_plain,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    assert_eq!(
        p3.recommended_replay_bars(STATEFUL_REPLAY_BARS),
        STATEFUL_REPLAY_BARS
    );

    // 4. Explicit M.meta.replay_bars = 0 (stateless) and M.meta.replay_bars = 25000
    let stateless = r#"
local M = {}
M.meta = { replay_bars = 0 }
function M.on_bar(state, bar, ctx) end
return M
"#;
    let p4 = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        stateless,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    assert_eq!(p4.recommended_replay_bars(STATEFUL_REPLAY_BARS), 0);

    let deep_replay = r#"
local M = {}
M.meta = { replay_bars = 25000 }
function M.on_bar(state, bar, ctx) end
return M
"#;
    let p5 = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        deep_replay,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    assert_eq!(p5.recommended_replay_bars(STATEFUL_REPLAY_BARS), 25_000);
}

#[test]
fn dag_store_supports_deep_history_via_meta_and_indicator_opts() {
    let strategy = r#"
local M = {}
M.meta = { history_bars = 18000 }
function M.init(ctx)
    return {
        base = ctx:indicator("sma", { period = 1 }),
        deep = ctx:indicator("ema", { period = 1 }, { history_bars = 22000 }),
    }
end
function M.on_bar(state, bar, ctx)
    if bar.index == 19999 then
        assert(state.base:len() == 18000, "base len=" .. tostring(state.base:len()))
        assert(state.deep:len() == 20000, "deep len=" .. tostring(state.deep:len()))
        local old_deep = state.deep:at(19999)
        assert(old_deep ~= nil and math.abs(old_deep - 100.0) < 1e-6, "old_deep=" .. tostring(old_deep))
        assert(state.base:at(19000) == nil, "base past capacity should be nil")
        ctx:enter_market({ side = "long", reason = "DEEP_OK" })
    end
end
return M
"#;
    let mut program = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        200,
        10_000,
    )
    .unwrap();
    assert_eq!(program.store.borrow().capacity_of(0), 18_000);
    assert_eq!(program.store.borrow().capacity_of(1), 22_000);

    let start_ts = 1_700_000_000i64;
    let mut bars = Vec::with_capacity(20_000);
    for i in 0..20_000 {
        let price = 100.0 + i as f64 * 0.01;
        bars.push(Bar {
            datetime: Utc.timestamp_opt(start_ts + i as i64 * 60, 0).unwrap(),
            open: price,
            high: price,
            low: price,
            close: price,
            volume: 1.0,
            index: i as i64,
            is_session_start: i == 0,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: "2023-11-14".into(),
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
        });
    }
    program.prepare_htf(&bars);
    let mut last_actions = Vec::new();
    for (i, bar) in bars.iter().enumerate() {
        program.update_indicators(bar).unwrap();
        if i == 19_999 {
            program.deadline.reset_bar();
            last_actions = program.call_on_bar(bar, None).unwrap();
        }
    }
    assert_eq!(last_actions.len(), 1);
    assert_eq!(last_actions[0]["reason"], json!("DEEP_OK"));
}

#[test]
fn htf_update_indicators_stays_fast_on_large_m1_series() {
    let strategy = r#"
local M = {}
function M.init(ctx)
    return {
        h1 = ctx:indicator("sma", { period = 10 }, { timeframe = "1h" }),
        h4 = ctx:indicator("ema", { period = 10 }, { timeframe = "4h" }),
    }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    let mut program = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        100,
        10_000,
    )
    .unwrap();
    let start_ts = 1_700_000_000i64;
    let mut bars = Vec::with_capacity(20_000);
    for i in 0..20_000 {
        let price = 100.0 + (i % 100) as f64;
        bars.push(Bar {
            datetime: Utc.timestamp_opt(start_ts + i as i64 * 60, 0).unwrap(),
            open: price,
            high: price + 1.0,
            low: price - 1.0,
            close: price,
            volume: 10.0,
            index: i as i64,
            is_session_start: false,
            is_session_end: false,
            seconds_to_session_end: 0,
            trading_date: "2023-11-14".into(),
            session_index: 0,
            is_window_end: false,
            seconds_to_window_end: 0,
            in_session: true,
        });
    }
    program.prepare_htf(&bars);
    let started = std::time::Instant::now();
    for bar in &bars {
        program.update_indicators(bar).unwrap();
    }
    assert!(
        started.elapsed().as_millis() < 2_000,
        "20k M1 bars with 2 HTF indicators took {:?}",
        started.elapsed()
    );
    assert!(program.node_last_value(0).as_f64().is_some());
    assert!(program.node_last_value(1).as_f64().is_some());
}

#[test]
fn live_request_accepts_explicit_timeframe_override() {
    let req: crate::engine::LiveRequest = serde_json::from_value(json!({
        "version_hash": "v1",
        "symbol": "SBER",
        "timeframe": "15min"
    }))
    .unwrap();
    assert_eq!(req.timeframe.as_deref(), Some("15min"));
}

#[test]
fn market_entry_ignores_fabricated_price_and_exit_clamps_to_bar_range() {
    let strategy = r#"
local M = {}
function M.init(ctx)
    return { step = 0 }
end
function M.on_bar(state, bar, ctx)
    state.step = state.step + 1
    if state.step == 1 then
        -- Attempt to paint an unrealistically cheap market entry price
        ctx:enter_market({ side = "long", price = 1.0, reason = "PAINT_ENTRY" })
    elseif state.step == 2 then
        -- Attempt to paint an unrealistically high market exit price
        ctx:exit_market({ price = 9999.0, reason = "SIGNAL_EXIT" })
    end
end
return M
"#;
    let specs = [
        (100.0, 102.0, 99.0, 101.0),
        (105.0, 108.0, 104.0, 107.0),
        (110.0, 112.0, 109.0, 111.0),
        (111.0, 113.0, 110.0, 112.0),
    ];
    let mut bars: Vec<Bar> = specs
        .iter()
        .enumerate()
        .map(|(i, &(o, h, l, c))| {
            Bar::new(
                Utc.with_ymd_and_hms(2026, 2, 10, 10, i as u32, 0).unwrap(),
                o,
                h,
                l,
                c,
                10.0,
            )
        })
        .collect();
    crate::model::annotate_bars(&mut bars, 60);
    let mut program = Program::build_strategy(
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
    let req = test_req("TEST", bars[0].datetime, bars[3].datetime);
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    assert_eq!(outcome.trade_count, 1);
    assert!(
        (outcome.signals[0].price - 105.0).abs() < 1e-9,
        "market entry must fill at next bar.open (105), got {}",
        outcome.signals[0].price
    );
    assert!(
        (outcome.signals[1].price - 112.0).abs() < 1e-9,
        "exit price must clamp to bar.high (112), got {}",
        outcome.signals[1].price
    );
    let exit_ev = outcome
        .events
        .iter()
        .find(|e| e.message == "SIGNAL_EXIT")
        .expect("exit event");
    assert_eq!(
        exit_ev.kind, "exit_signal",
        "custom strategy exit must be kind=exit_signal, not exit_timeout"
    );
}

#[test]
fn intrabar_stop_entry_avoids_false_wick_stopout_on_entry_bar() {
    let strategy = r#"
local M = {}
function M.init(ctx)
    return { placed = false }
end
function M.on_bar(state, bar, ctx)
    if not state.placed and ctx:position() == nil then
        state.placed = true
        ctx:order_stop({ side = "long", price = 105.0, stop_loss = 101.0, take_profit = 120.0, reason = "BRK" })
    end
end
return M
"#;
    // Bar 0: places stop @ 105, SL @ 101.
    // Bar 1: open=100, low=99 (wick below SL), high=106 (fills stop @ 105), close=105.5 (above SL).
    //        Must NOT falsely stop out on bar 1!
    // Bar 2: open=105, low=100.5 (hits SL @ 101), high=105.5, close=102 -> exits STOP_LOSS @ 101!
    let specs = [
        (100.0, 101.0, 99.5, 100.0),
        (100.0, 106.0, 99.0, 105.5),
        (105.0, 105.5, 100.5, 102.0),
    ];
    let mut bars: Vec<Bar> = specs
        .iter()
        .enumerate()
        .map(|(i, &(o, h, l, c))| {
            Bar::new(
                Utc.with_ymd_and_hms(2026, 2, 10, 10, i as u32, 0).unwrap(),
                o,
                h,
                l,
                c,
                10.0,
            )
        })
        .collect();
    crate::model::annotate_bars(&mut bars, 60);
    let mut program = Program::build_strategy(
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
    let req = test_req("TEST", bars[0].datetime, bars[2].datetime);
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    assert_eq!(outcome.trade_count, 1);
    assert_eq!(outcome.signals[0].time, bars[1].datetime);
    assert_eq!(
        outcome.signals[1].time, bars[2].datetime,
        "must stop out on bar 2, not on bar 1's ambiguous wick"
    );
    assert_eq!(outcome.signals[1].reason, "STOP_LOSS");
    assert!((outcome.signals[1].price - 101.0).abs() < 1e-9);
}

#[test]
fn working_orders_support_id_oco_ttl_tif_and_selective_cancel() {
    let strategy = r#"
local M = {}
function M.init(ctx)
    return { bar_n = 0 }
end
function M.on_bar(state, bar, ctx)
    state.bar_n = state.bar_n + 1
    if state.bar_n == 1 then
        -- Place an OCO bracket pair + a short-TTL limit + a cancelable order
        ctx:order_stop({ id = "brk_long", oco_group = "box", side = "long", price = 105.0, reason = "OCO_L" })
        ctx:order_stop({ id = "brk_short", oco_group = "box", side = "short", price = 95.0, reason = "OCO_S" })
        ctx:order_limit({ id = "ttl_ord", side = "long", price = 80.0, ttl = 1, reason = "TTL1" })
        ctx:order_limit({ id = "kill_me", side = "long", price = 70.0, reason = "KILL" })
    elseif state.bar_n == 2 then
        -- Bar 2: ttl_ord expired after bar 2 (ttl=1), kill_me still active -> selectively cancel kill_me
        local active = ctx:orders()
        assert(#active == 3, "expected 3 active orders after ttl_ord expired, got " .. tostring(#active))
        ctx:cancel_order("kill_me")
    end
end
return M
"#;
    // Bar 0: places 4 orders
    // Bar 1: stays inside [98, 102] -> ttl_ord expires, kill_me gets cancelled by on_bar
    // Bar 2: breaks above 105 -> fills brk_long, OCO cancels brk_short!
    let specs = [
        (100.0, 101.0, 99.0, 100.0),
        (100.0, 102.0, 98.0, 101.0),
        (101.0, 106.0, 100.5, 105.5),
    ];
    let mut bars: Vec<Bar> = specs
        .iter()
        .enumerate()
        .map(|(i, &(o, h, l, c))| {
            Bar::new(
                Utc.with_ymd_and_hms(2026, 2, 10, 10, i as u32, 0).unwrap(),
                o,
                h,
                l,
                c,
                10.0,
            )
        })
        .collect();
    crate::model::annotate_bars(&mut bars, 60);
    let mut program = Program::build_strategy(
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
    let req = test_req("TEST", bars[0].datetime, bars[2].datetime);
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    assert_eq!(outcome.trade_count, 1);
    assert_eq!(outcome.signals[0].reason, "OCO_L");
    assert!(outcome
        .events
        .iter()
        .any(|e| e.kind == "order_expired" && e.message.contains("ttl_ord")));
    assert!(outcome
        .events
        .iter()
        .any(|e| e.kind == "order_cancelled" && e.message.contains("kill_me")));
    assert!(outcome
        .events
        .iter()
        .any(|e| e.kind == "order_cancelled" && e.message.contains("OCO cancelled brk_short")));
}

#[test]
fn end_of_test_stays_within_date_to_reconciles_equity_and_computes_daily_sharpe() {
    let strategy = r#"
local M = {}
function M.init(ctx)
    return { entered = false }
end
function M.on_bar(state, bar, ctx)
    if not state.entered and ctx:position() == nil then
        state.entered = true
        ctx:enter_market({ side = "long", reason = "HOLD" })
    end
end
return M
"#;
    // 4 daily bars: Feb 10..13 inside [date_from, date_to], plus Feb 14 OUTSIDE date_to!
    let mut bars: Vec<Bar> = [
        (10, 100.0),
        (11, 102.0),
        (12, 101.0),
        (13, 106.0),
        (14, 200.0), // Past date_to — must NEVER be traded or used for END_OF_TEST!
    ]
    .iter()
    .map(|&(day, price)| Bar {
        datetime: Utc.with_ymd_and_hms(2026, 2, day, 10, 0, 0).unwrap(),
        open: price,
        high: price + 1.0,
        low: price - 1.0,
        close: price,
        volume: 100.0,
        index: 0,
        is_session_start: true,
        is_session_end: true,
        seconds_to_session_end: 0,
        trading_date: format!("2026-02-{day:02}"),
        session_index: 0,
        is_window_end: true,
        seconds_to_window_end: 0,
        in_session: true,
    })
    .collect();
    crate::model::annotate_bars(&mut bars, 86_400);
    let mut program = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "1D",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    let req = crate::engine::BacktestRequest {
        version_hash: "v1".into(),
        symbol: "TEST".into(),
        exchange: None,
        timeframe: Some("1D".into()),
        date_from: bars[0].datetime,
        date_to: bars[3].datetime,
        initial_capital: 100_000.0,
        position_size_pct: 50.0,
        risk_pct: None,
        commission_pct: 0.5,
        slippage_pct: 0.0,
        warmup_bars: None,
        context_bars: HashMap::new(),
        params: Map::new(),
        indicator_params: Map::new(),
        instrument: crate::model::InstrumentSpec::default(),
    };
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 86_400, |_, _, _| Ok(()))
            .unwrap();
    assert_eq!(outcome.trade_count, 1);
    assert_eq!(
        outcome.signals[1].time, bars[3].datetime,
        "END_OF_TEST must close strictly at last bar <= date_to"
    );
    assert!((outcome.signals[1].price - 106.0).abs() < 1e-9);
    let eot_ev = outcome
        .events
        .iter()
        .find(|e| e.message == "END_OF_TEST")
        .expect("END_OF_TEST event");
    assert_eq!(eot_ev.kind, "exit_end_of_test");

    // Final equity point must match initial_capital + NET_PROFIT (including END_OF_TEST exit fee!)
    let eq_arr = outcome.equity.as_array().unwrap();
    let last_eq = eq_arr.last().unwrap()["equity"].as_f64().unwrap();
    let net_profit = outcome.kpis["NET_PROFIT"].as_f64().unwrap();
    assert!(
        (last_eq - (100_000.0 + net_profit)).abs() < 1e-6,
        "last equity {last_eq} must reconcile with net_profit {net_profit}"
    );
    // Buy & Hold must use Feb 13 (106), NOT Feb 14 (200) -> +6.0%
    assert!((outcome.kpis["BUY_HOLD_RETURN_PCT"].as_f64().unwrap() - 6.0).abs() < 1e-6);
    // Daily Sharpe must be finite and positive
    assert!(outcome.sharpe.is_finite() && outcome.sharpe > 0.0);
    assert!(!outcome.markers_truncated);
    assert!(!outcome.wave_segments_truncated);
    assert!(!outcome.drawings_truncated);
}

#[test]
fn indicator_params_override_isolates_multiple_instances_by_alias() {
    use crate::worker::{alias_map, indicator_params};

    let manifest = json!([
        {"alias": "fast_sma", "indicator": "sma"},
        {"alias": "slow_sma", "indicator": "sma"},
        {"alias": "rsi", "indicator": "rsi"}
    ]);
    let snapshot = json!({
        "indicators": {
            "fast_sma": {"period": 5},
            "slow_sma": {"period": 20},
            "rsi": {"period": 10}
        }
    });
    let overrides = indicator_params(&snapshot, &alias_map(&manifest));
    assert_eq!(overrides["fast_sma"], json!({"period": 5}));
    assert_eq!(overrides["slow_sma"], json!({"period": 20}));
    assert_eq!(overrides["rsi"], json!({"period": 10}));

    let strategy = r#"
local M = {}
function M.init(ctx)
    return {
        fast = ctx:indicator("sma", { period = 2 }, { alias = "fast_sma" }),
        slow = ctx:indicator("sma", { period = 50 }, { alias = "slow_sma" }),
    }
end
function M.on_bar(state, bar, ctx) end
return M
"#;
    let prog = Program::build_strategy(
        ArtifactResolver::new(None, None, HashMap::new()),
        "5min",
        strategy,
        Map::new(),
        overrides,
        0,
        50,
        5000,
    )
    .unwrap();
    let fast_node = prog
        .manifest
        .iter()
        .find(|n| n["alias"] == json!("fast_sma"))
        .expect("fast_sma node");
    let slow_node = prog
        .manifest
        .iter()
        .find(|n| n["alias"] == json!("slow_sma"))
        .expect("slow_sma node");
    assert_eq!(fast_node["min_bars"], json!(5));
    assert_eq!(slow_node["min_bars"], json!(20));
}

#[test]
fn generic_drawings_collector_captures_strategy_and_indicator_primitives() {
    let custom_ind = r##"
local M = {}
M.meta = { code = "zones", outputs = { "value" } }
function M.init(ctx, params) return { n = 0 } end
function M.update(state, bar)
    state.n = state.n + 1
    if state.n == 2 then
        return {
            value = bar.close,
            drawings = {
                { id = "sup1", kind = "level", price = bar.low, label = "Support", color = "#30d158" }
            }
        }
    end
    return { value = bar.close }
end
return M
"##;
    let strategy = r##"
local M = {}
function M.init(ctx)
    return { z = ctx:indicator("zones", {}) }
end
function M.on_bar(state, bar, ctx)
    if bar.index == 3 then
        ctx:draw({
            id = "trend1",
            kind = "line",
            from = { time = bar.ts - 300, price = bar.low },
            to = { time = bar.ts, price = bar.high },
            color = "#0a84ff",
            label = "Trend",
        })
    elseif bar.index == 4 then
        -- Updating same id replaces in place rather than duplicating
        ctx:draw({
            id = "trend1",
            kind = "line",
            from = { time = bar.ts - 600, price = bar.low },
            to = { time = bar.ts, price = bar.high },
            color = "#0a84ff",
            label = "TrendUpdated",
        })
    end
end
return M
"##;
    let mut drafts = HashMap::new();
    drafts.insert("zones".to_string(), custom_ind.to_string());
    let bars = synth_bars(6);
    let mut program = Program::build_strategy(
        ArtifactResolver::new(None, None, drafts),
        "5min",
        strategy,
        Map::new(),
        Map::new(),
        0,
        50,
        5000,
    )
    .unwrap();
    let req = test_req("TEST", bars[0].datetime, bars.last().unwrap().datetime);
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 300, |_, _, _| Ok(())).unwrap();
    let draws = outcome.drawings.as_array().expect("drawings array");
    assert_eq!(
        draws.len(),
        2,
        "expected 1 indicator level + 1 deduplicated strategy line: {draws:?}"
    );
    assert!(draws
        .iter()
        .any(|d| d["id"] == json!("sup1") && d["kind"] == json!("level")));
    let line = draws
        .iter()
        .find(|d| d["id"] == json!("trend1"))
        .expect("trend1 line");
    assert_eq!(line["label"], json!("TrendUpdated"));
    assert!(line["from"]["time"].as_str().unwrap().ends_with('Z'));
}

#[test]
fn downsample_equity_minmax_preserves_peaks_and_troughs() {
    use crate::engine::{downsample_equity_minmax, RawEquityPoint};

    let base_ts = 1_700_000_000i64;
    let mut raw = Vec::with_capacity(5000);
    for i in 0..5000 {
        let eq = if i == 1234 {
            150_000.0 // sharp peak
        } else if i == 2345 {
            60_000.0 // deep drawdown trough
        } else {
            100_000.0 + (i as f64) * 0.1
        };
        raw.push(RawEquityPoint {
            datetime: Utc.timestamp_opt(base_ts + i as i64 * 60, 0).unwrap(),
            equity: eq,
            buy_hold_equity: 100_000.0,
            drawdown_pct: if eq < 150_000.0 {
                (150_000.0 - eq) / 150_000.0 * 100.0
            } else {
                0.0
            },
        });
    }
    let sampled = downsample_equity_minmax(&raw, 200);
    assert!(sampled.len() <= 200);
    let max_eq = sampled
        .iter()
        .filter_map(|p| p["equity"].as_f64())
        .fold(f64::NEG_INFINITY, f64::max);
    let min_eq = sampled
        .iter()
        .filter_map(|p| p["equity"].as_f64())
        .fold(f64::INFINITY, f64::min);
    assert_eq!(max_eq, 150_000.0, "peak must survive downsampling");
    assert_eq!(
        min_eq, 60_000.0,
        "drawdown trough must survive downsampling"
    );
}

#[test]
fn flat_signals_averaging_partial_close_and_pnl_reconciliation() {
    let strategy = r#"
local M = {}
function M.init(ctx) return { n = 0 } end
function M.on_bar(state, bar, ctx)
    state.n = state.n + 1
    if state.n == 1 then
        ctx:enter_market({ side = "long", qty = 2, reason = "OPEN_2" })
    elseif state.n == 2 then
        -- Scale-in / average up at next bar open (110) -> pos qty=4, avg=105
        ctx:enter_market({ side = "long", qty = 2, reason = "ADD_2" })
    elseif state.n == 3 then
        local pos = ctx:position()
        assert(pos ~= nil and pos.qty == 4 and math.abs(pos.avg_price - 105.0) < 1e-9,
            "expected qty=4 avg=105")
        -- Partial close 50% at next bar open (120) -> qty=2, pos=2 @ 105
        ctx:exit_market({ close_pct = 50, reason = "PARTIAL_50" })
    elseif state.n == 4 then
        local pos = ctx:position()
        assert(pos ~= nil and pos.qty == 2 and math.abs(pos.avg_price - 105.0) < 1e-9,
            "expected qty=2 avg=105 after partial close")
        ctx:exit_market({ reason = "CLOSE_REST" })
    end
end
return M
"#;
    let opens = [99.0, 100.0, 110.0, 120.0, 115.0, 115.0];
    let mut bars: Vec<Bar> = opens
        .iter()
        .enumerate()
        .map(|(i, &p)| {
            Bar::new(
                Utc.with_ymd_and_hms(2026, 2, 10, 10, i as u32, 0).unwrap(),
                p,
                p + 1.0,
                p - 1.0,
                p,
                100.0,
            )
        })
        .collect();
    crate::model::annotate_bars(&mut bars, 60);
    let mut program = Program::build_strategy(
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
    let mut req = test_req("TEST", bars[0].datetime, bars.last().unwrap().datetime);
    req.commission_pct = 0.1;
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    assert_eq!(outcome.signals.len(), 4);
    assert_eq!(outcome.signals[0].action, "open");
    assert_eq!(outcome.signals[0].position_qty, 2.0);
    assert_eq!(outcome.signals[1].action, "add");
    assert_eq!(outcome.signals[1].position_qty, 4.0);
    assert!((outcome.signals[1].avg_price - 105.0).abs() < 1e-9);
    assert_eq!(outcome.signals[2].action, "reduce");
    assert_eq!(outcome.signals[2].side, "sell");
    assert_eq!(outcome.signals[2].qty, 2.0);
    assert_eq!(outcome.signals[2].position_qty, 2.0);
    assert_eq!(outcome.signals[3].action, "close");
    assert_eq!(outcome.signals[3].position_side, "flat");
    assert_eq!(outcome.signals[3].position_qty, 0.0);

    // Sum of realized_pnl across flat signals must match NET_PROFIT exactly!
    let sum_realized: f64 = outcome.signals.iter().map(|s| s.realized_pnl).sum();
    let net_profit = outcome.kpis["NET_PROFIT"].as_f64().unwrap();
    assert!(
        (sum_realized - net_profit).abs() < 1e-6,
        "sum realized_pnl={sum_realized} != net_profit={net_profit}"
    );
}

#[test]
fn enter_opposite_side_reverses_position_in_one_signal() {
    let strategy = r#"
local M = {}
function M.init(ctx) return { n = 0 } end
function M.on_bar(state, bar, ctx)
    state.n = state.n + 1
    if state.n == 1 then
        ctx:enter_market({ side = "long", qty = 2, reason = "LONG_2" })
    elseif state.n == 2 then
        -- Sell 5 against long 2 -> closes long 2 (+20) and opens short 3 at 110
        ctx:enter_market({ side = "short", qty = 5, reason = "REV_SHORT_3" })
    elseif state.n == 3 then
        ctx:exit_market({ reason = "COVER" })
    end
end
return M
"#;
    let opens = [99.0, 100.0, 110.0, 105.0, 105.0];
    let mut bars: Vec<Bar> = opens
        .iter()
        .enumerate()
        .map(|(i, &p)| {
            Bar::new(
                Utc.with_ymd_and_hms(2026, 2, 10, 10, i as u32, 0).unwrap(),
                p,
                p + 1.0,
                p - 1.0,
                p,
                100.0,
            )
        })
        .collect();
    crate::model::annotate_bars(&mut bars, 60);
    let mut program = Program::build_strategy(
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
    let req = test_req("TEST", bars[0].datetime, bars.last().unwrap().datetime);
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    assert_eq!(outcome.signals.len(), 3);
    assert_eq!(outcome.signals[1].action, "reverse");
    assert_eq!(outcome.signals[1].side, "sell");
    assert_eq!(outcome.signals[1].qty, 5.0);
    assert_eq!(outcome.signals[1].position_side, "short");
    assert_eq!(outcome.signals[1].position_qty, 3.0);
    assert!((outcome.signals[1].realized_pnl - 20.0).abs() < 1e-9);
    assert!((outcome.signals[2].realized_pnl - 15.0).abs() < 1e-9);
    assert!((outcome.kpis["NET_PROFIT"].as_f64().unwrap() - 35.0).abs() < 1e-9);
}

#[test]
fn risk_pct_sizing_computes_qty_from_stop_distance_and_caps_leverage() {
    let strategy = r#"
local M = {}
function M.init(ctx) return { n = 0 } end
function M.on_bar(state, bar, ctx)
    state.n = state.n + 1
    if state.n == 1 then
        -- Entry at 100, SL at 96 (dist=4), capital=100_000, risk_pct=2% (2_000) -> qty=500
        ctx:enter_market({ side = "long", stop_loss = 96.0, reason = "RISK_NORMAL" })
    elseif state.n == 2 then
        ctx:exit_market({ reason = "FLAT" })
    elseif state.n == 3 then
        -- Tight SL 99.99 (dist=0.01 -> raw 200_000) must be capped at 10x leverage (10_000)
        ctx:enter_market({ side = "long", stop_loss = 99.99, reason = "RISK_CAPPED" })
    elseif state.n == 4 then
        ctx:exit_market({ reason = "FLAT2" })
    end
end
return M
"#;
    let mut bars: Vec<Bar> = (0..6)
        .map(|i| {
            Bar::new(
                Utc.with_ymd_and_hms(2026, 2, 10, 10, i as u32, 0).unwrap(),
                100.0,
                100.5,
                100.0,
                100.0,
                100.0,
            )
        })
        .collect();
    crate::model::annotate_bars(&mut bars, 60);
    let mut program = Program::build_strategy(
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
    let mut req = test_req("TEST", bars[0].datetime, bars.last().unwrap().datetime);
    req.risk_pct = Some(2.0);
    req.instrument.lot_size = Some(1.0);
    let outcome =
        crate::engine::run_backtest_bars(&mut program, &bars, &req, 60, |_, _, _| Ok(())).unwrap();
    assert_eq!(outcome.signals[0].qty, 500.0, "2% of 100k / dist 4 = 500");
    assert_eq!(
        outcome.signals[2].qty, 10_000.0,
        "10x leverage cap = 100k * 10 / 100 = 10_000"
    );
}
