//! Unified test suite covering indicator computation + gRPC, backtest engine +
//! calendar + sizing, live warm actors + state persistence, and in-process
//! indicator integration.

use std::collections::{HashMap, HashSet};
use std::sync::atomic::AtomicBool;
use std::sync::Arc;
use std::time::Duration;

use chrono::{NaiveDate, NaiveTime, TimeZone, Utc};
use serde_json::json;
use tonic::Request;
use uuid::Uuid;

use crate::backtest::engine::{run_backtest, BacktestConfig, TfSeries};
use crate::calendar::{Bar, ExchangeCalendar, SpecialSession};
use crate::db::InstrumentSpec;
use crate::indicator::builtin::{compute_builtin, list_builtin};
use crate::indicator::luau::{compute_custom, validate_custom, SandboxLimits};
use crate::indicator::pb::indicator_request::Source;
use crate::indicator::pb::indicator_service_server::IndicatorService;
use crate::indicator::pb::{
    param_value, Bars, ComputeRequest, CustomIndicator, HealthRequest, IndicatorRequest,
    ListBuiltinRequest, ParamValue, ValidateCustomRequest,
};
use crate::indicator::service::{BuildInfo, IndicatorRpc};
use crate::indicator::{IndValue, IndicatorEngine, IndicatorSeries, IndicatorSpec};
use crate::live::engine::{shard_of, ActorKey, LiveActor, TickBar};
use crate::strategy::parse_strategy_meta;

fn ts(y: i32, m: u32, d: u32, h: u32, min: u32) -> i64 {
    Utc.with_ymd_and_hms(y, m, d, h, min, 0)
        .unwrap()
        .timestamp_millis()
}

fn default_inst() -> InstrumentSpec {
    InstrumentSpec {
        symbol_id: Uuid::new_v4(),
        symbol: "TEST".into(),
        exchange: "BYBIT".into(),
        tick_size: None,
        point_value: None,
        lot_size: Some(1.0),
    }
}

fn base_cfg(bars: &[Bar]) -> BacktestConfig {
    BacktestConfig {
        date_from_ms: bars.first().unwrap().ts_ms,
        date_to_ms: bars.last().unwrap().ts_ms,
        initial_capital: 100_000.0,
        position_size_pct: 50.0,
        risk_pct: None,
        commission_pct: 0.1,
        slippage_pct: 0.0,
        instrument: default_inst(),
        timeout: Duration::from_secs(10),
        resolved_deps: json!({}),
    }
}

fn sample_pb_bars(n: usize) -> Bars {
    let mut ts_ms = Vec::with_capacity(n);
    let mut open = Vec::with_capacity(n);
    let mut high = Vec::with_capacity(n);
    let mut low = Vec::with_capacity(n);
    let mut close = Vec::with_capacity(n);
    let mut volume = Vec::with_capacity(n);

    for i in 0..n {
        let base = 100.0 + (i as f64) * 0.5 + ((i as f64) * 0.4).sin() * 2.0;
        ts_ms.push(1_700_000_000_000 + (i as i64) * 60_000);
        open.push(base);
        high.push(base + 1.5);
        low.push(base - 1.2);
        close.push(base + 0.3);
        volume.push(100.0 + (i % 7) as f64 * 25.0);
    }

    Bars {
        ts_ms,
        open,
        high,
        low,
        close,
        volume,
        session_starts: vec![],
    }
}

fn int_val(v: i64) -> ParamValue {
    ParamValue {
        kind: Some(param_value::Kind::IntValue(v)),
    }
}

fn float_val(v: f64) -> ParamValue {
    ParamValue {
        kind: Some(param_value::Kind::FloatValue(v)),
    }
}

// ============================================================================
// Indicator tests (built-ins, Luau sandbox, gRPC server, in-process engine)
// ============================================================================

#[test]
fn all_builtin_indicators_compute_and_match_catalog() {
    let bars = sample_pb_bars(80);
    let catalog = list_builtin();
    assert!(catalog.iter().any(|m| m.code == "vwap"));
    assert!(catalog.len() >= 20);

    for meta in &catalog {
        let series = compute_builtin(&meta.code, &bars, &HashMap::new())
            .unwrap_or_else(|e| panic!("builtin '{}' failed: {e}", meta.code));
        assert_eq!(series.len(), meta.outputs.len());
        for s in &series {
            assert_eq!(s.values.len(), 80);
            assert!(s.values.last().copied().unwrap_or(f64::NAN).is_finite());
        }
    }
}

#[test]
fn vwap_computes_exact_values_and_resets_at_session_starts() {
    let bars = Bars {
        ts_ms: vec![1, 2, 3, 4],
        open: vec![10.0, 20.0, 100.0, 110.0],
        high: vec![10.0, 20.0, 100.0, 110.0],
        low: vec![10.0, 20.0, 100.0, 110.0],
        close: vec![10.0, 20.0, 100.0, 110.0],
        volume: vec![10.0, 30.0, 5.0, 5.0],
        session_starts: vec![0, 2],
    };
    let out = compute_builtin("vwap", &bars, &HashMap::new()).unwrap();
    let v = &out[0].values;
    assert!((v[0] - 10.0).abs() < 1e-9);
    assert!((v[1] - 17.5).abs() < 1e-9);
    assert!((v[2] - 100.0).abs() < 1e-9);
    assert!((v[3] - 105.0).abs() < 1e-9);
}

#[test]
fn builtin_short_history_returns_nan_and_bad_params_fail() {
    let short = sample_pb_bars(5);
    let sma = compute_builtin(
        "sma",
        &short,
        &HashMap::from([("period".into(), int_val(20))]),
    )
    .unwrap();
    assert_eq!(sma[0].values.len(), 5);
    assert!(sma[0].values.iter().all(|v| v.is_nan()));

    assert!(compute_builtin(
        "sma",
        &short,
        &HashMap::from([("period".into(), int_val(1))])
    )
    .is_err());
    assert!(compute_builtin(
        "macd",
        &short,
        &HashMap::from([
            ("fast_period".into(), int_val(20)),
            ("slow_period".into(), int_val(10)),
        ])
    )
    .is_err());
    assert!(compute_builtin("nope", &short, &HashMap::new()).is_err());
}

#[test]
fn luau_custom_indicator_uses_builtin_inputs_and_emits_drawings() {
    let bars = sample_pb_bars(40);
    let src = r##"
meta = {
    name = "ATR Channel",
    scale = "price",
    outputs = { "upper", "lower" },
    params = { mult = 2.0 },
    inputs = {
        mid = { code = "ema", period = 10 },
        atr = { code = "atr", period = 10 },
    },
}

function init(params)
    return { mult = params.mult, marked = false }
end

function on_bar(state, bar, inputs)
    if inputs.mid == nil or inputs.atr == nil then
        return nil
    end
    local res = {
        upper = inputs.mid + inputs.atr * state.mult,
        lower = inputs.mid - inputs.atr * state.mult,
    }
    if not state.marked then
        state.marked = true
        res.draw = {
            { id = "first", kind = "level", p1 = inputs.mid, color = "#00ff00", label = "mid" },
        }
    end
    return res
end
"##;

    let out = compute_custom(
        "atr_channel",
        src,
        &bars,
        &HashMap::from([("mult".into(), float_val(1.5))]),
        &SandboxLimits::default(),
    )
    .unwrap();

    assert_eq!(out.meta.name, "ATR Channel");
    assert_eq!(out.outputs.len(), 2);
    assert_eq!(out.outputs[0].values.len(), 40);
    assert!(out.outputs[0].values[0].is_nan());
    assert!(*out.outputs[0].values.last().unwrap() > *out.outputs[1].values.last().unwrap());
    assert_eq!(out.drawings.len(), 1);
    assert_eq!(out.drawings[0].kind, "level");
}

#[test]
fn luau_sandbox_blocks_infinite_loops_and_unsafe_globals() {
    let bars = sample_pb_bars(5);
    let tight = SandboxLimits {
        memory_bytes: 8 * 1024 * 1024,
        timeout: Duration::from_millis(80),
    };

    let loop_src = "function on_bar(state, bar) while true do end end";
    let err = compute_custom("loop", loop_src, &bars, &HashMap::new(), &tight)
        .err()
        .expect("infinite loop must fail");
    assert!(err.to_string().contains("timeout"));

    let escape_src = r#"function on_bar(state, bar) return io.open("/etc/passwd") end"#;
    assert!(compute_custom("escape", escape_src, &bars, &HashMap::new(), &tight).is_err());
}

#[tokio::test]
async fn grpc_service_roundtrip_builtin_custom_and_validate() {
    let rpc = IndicatorRpc::new(
        BuildInfo {
            version: "test".into(),
            commit: "abc1234".into(),
            built_at: "2026-12-24T00:00:00Z".into(),
        },
        SandboxLimits::default(),
    );

    let health = rpc
        .health(Request::new(HealthRequest {}))
        .await
        .unwrap()
        .into_inner();
    assert_eq!(health.status, "ok");
    assert_eq!(health.version, "test");

    let list = rpc
        .list_builtin(Request::new(ListBuiltinRequest {}))
        .await
        .unwrap()
        .into_inner();
    assert!(list.indicators.iter().any(|m| m.code == "vwap"));

    let bars = sample_pb_bars(30);
    let resp = rpc
        .compute(Request::new(ComputeRequest {
            bars: Some(bars.clone()),
            indicators: vec![
                IndicatorRequest {
                    id: "v1".into(),
                    params: HashMap::new(),
                    source: Some(Source::BuiltinCode("vwap".into())),
                },
                IndicatorRequest {
                    id: "c1".into(),
                    params: HashMap::new(),
                    source: Some(Source::Custom(CustomIndicator {
                        code: "body".into(),
                        luau_source: "function on_bar(_, bar) return bar.close - bar.open end"
                            .into(),
                    })),
                },
            ],
        }))
        .await
        .unwrap()
        .into_inner();

    assert_eq!(resp.results.len(), 2);
    assert!(resp.results[0].error.is_empty());
    assert!((resp.results[1].outputs[0].values[0] - 0.3).abs() < 1e-9);

    let ok_val = rpc
        .validate_custom(Request::new(ValidateCustomRequest {
            code: "body".into(),
            luau_source: "function on_bar(_, bar) return bar.close end".into(),
            params: HashMap::new(),
            sample_bars: Some(bars),
        }))
        .await
        .unwrap()
        .into_inner();
    assert!(ok_val.ok);
    assert_eq!(ok_val.output_count, 1);

    assert!(validate_custom(
        "broken",
        "function on_bar(",
        &HashMap::new(),
        None,
        &SandboxLimits::default(),
    )
    .is_err());
}

#[tokio::test]
async fn in_process_indicator_engine_computes_builtin_and_custom_directly() {
    let mut bars: Vec<Bar> = (0..30)
        .map(|i| {
            let p = 100.0 + i as f64;
            Bar::new(
                ts(2026, 5, 1, 10, i as u32),
                p,
                p + 1.0,
                p - 1.0,
                p + 0.5,
                50.0,
            )
        })
        .collect();
    ExchangeCalendar::default().annotate_bars(&mut bars);

    let specs = vec![
        IndicatorSpec {
            alias: "ema5".into(),
            code: "ema".into(),
            timeframe: "1min".into(),
            params: HashMap::from([("period".into(), json!(5))]),
            custom_source: None,
        },
        IndicatorSpec {
            alias: "spread".into(),
            code: "spread".into(),
            timeframe: "1min".into(),
            params: HashMap::new(),
            custom_source: Some("function on_bar(_, bar) return bar.high - bar.low end".into()),
        },
    ];

    let engine = IndicatorEngine::default();
    let full = engine.compute(&bars, &specs).await.unwrap();
    assert_eq!(full["ema5"].outputs[0].1.len(), 30);
    assert!((full["spread"].outputs[0].1[0] - 2.0).abs() < 1e-9);

    let latest: HashMap<String, IndValue> = engine
        .compute_latest(&bars, &specs)
        .await
        .unwrap()
        .into_iter()
        .collect();
    match latest.get("spread") {
        Some(IndValue::Scalar(v)) => assert!((*v - 2.0).abs() < 1e-9),
        other => panic!("unexpected spread value: {other:?}"),
    }
}

// ============================================================================
// Calendar and backtest tests
// ============================================================================

#[test]
fn exchange_calendar_moex_clearing_holidays_and_htf_aggregation() {
    let mut weekly = HashMap::new();
    for wd in 1..=5 {
        weekly.insert(
            wd,
            vec![
                (
                    NaiveTime::from_hms_opt(9, 50, 0).unwrap(),
                    NaiveTime::from_hms_opt(18, 40, 0).unwrap(),
                ),
                (
                    NaiveTime::from_hms_opt(19, 0, 0).unwrap(),
                    NaiveTime::from_hms_opt(23, 50, 0).unwrap(),
                ),
            ],
        );
    }
    let holidays = HashSet::from([NaiveDate::from_ymd_opt(2026, 1, 1).unwrap()]);
    let cal = ExchangeCalendar::new("Europe/Moscow", false, weekly, HashMap::new(), holidays);

    assert!(cal
        .windows_for_date(NaiveDate::from_ymd_opt(2026, 1, 1).unwrap())
        .is_empty());

    let mut mins = vec![
        Bar::new(ts(2026, 3, 2, 15, 35), 100.0, 101.0, 99.0, 100.5, 10.0),
        Bar::new(ts(2026, 3, 2, 15, 45), 100.5, 100.5, 100.5, 100.5, 0.0),
        Bar::new(ts(2026, 3, 2, 16, 5), 102.0, 103.0, 101.5, 102.5, 20.0),
    ];
    cal.annotate_bars(&mut mins);
    assert!(mins[0].in_session);
    assert!(!mins[1].in_session);
    assert!(mins[2].in_session);

    let hourly = cal.aggregate_bars(&[mins[0].clone(), mins[2].clone()], 3600);
    assert_eq!(hourly.len(), 2);
}

#[test]
fn exchange_calendar_nyse_early_close_anchors_hourly_to_half_hour() {
    let mut weekly = HashMap::new();
    for wd in 1..=5 {
        weekly.insert(
            wd,
            vec![(
                NaiveTime::from_hms_opt(9, 30, 0).unwrap(),
                NaiveTime::from_hms_opt(16, 0, 0).unwrap(),
            )],
        );
    }
    let mut special = HashMap::new();
    special.insert(
        NaiveDate::from_ymd_opt(2026, 12, 24).unwrap(),
        SpecialSession {
            start: Some(NaiveTime::from_hms_opt(9, 30, 0).unwrap()),
            end: Some(NaiveTime::from_hms_opt(13, 0, 0).unwrap()),
            is_closed: false,
        },
    );
    let cal = ExchangeCalendar::new("America/New_York", false, weekly, special, HashSet::new());
    let mut mins = vec![
        Bar::new(ts(2026, 12, 24, 14, 30), 10.0, 11.0, 9.0, 10.5, 100.0),
        Bar::new(ts(2026, 12, 24, 15, 25), 10.5, 12.0, 10.0, 11.5, 100.0),
        Bar::new(ts(2026, 12, 24, 15, 35), 11.5, 13.0, 11.0, 12.5, 100.0),
    ];
    cal.annotate_bars(&mut mins);
    let h1 = cal.aggregate_bars(&mins, 3600);
    assert_eq!(h1.len(), 2);
    assert_eq!(h1[0].ts_ms, ts(2026, 12, 24, 14, 30));
    assert_eq!(h1[1].ts_ms, ts(2026, 12, 24, 15, 30));
}

#[test]
fn flat_signals_averaging_partial_close_reverse_and_pnl_reconciliation() {
    let mut bars = vec![
        Bar::new(ts(2026, 1, 1, 10, 0), 100.0, 101.0, 99.0, 100.0, 100.0),
        Bar::new(ts(2026, 1, 1, 10, 5), 100.0, 101.0, 99.0, 100.0, 100.0),
        Bar::new(ts(2026, 1, 1, 10, 10), 110.0, 111.0, 109.0, 110.0, 100.0),
        Bar::new(ts(2026, 1, 1, 10, 15), 120.0, 121.0, 119.0, 120.0, 100.0),
        Bar::new(ts(2026, 1, 1, 10, 20), 130.0, 131.0, 129.0, 130.0, 100.0),
        Bar::new(ts(2026, 1, 1, 10, 25), 125.0, 126.0, 124.0, 125.0, 100.0),
    ];
    ExchangeCalendar::default().annotate_bars(&mut bars);

    let src = r#"
meta = { timeframe = "5min" }
function on_bar(state, bar, ind, ctx)
    if bar.index == 1 then
        ctx.buy({ qty = 10, reason = "entry1" })
    elseif bar.index == 2 then
        ctx.buy({ qty = 10, reason = "add2" })
    elseif bar.index == 3 then
        ctx.close({ qty = 5, reason = "partial" })
    elseif bar.index == 4 then
        ctx.sell({ qty = 25, reason = "flip" })
    end
end
"#;
    let meta = parse_strategy_meta(src, None, &json!({})).unwrap();
    let cfg = base_cfg(&bars);
    let base = TfSeries {
        timeframe: "5min".into(),
        step_secs: 300,
        bars,
        indicators: HashMap::new(),
    };

    let out = run_backtest(
        src,
        &meta,
        base,
        vec![],
        cfg,
        Arc::new(AtomicBool::new(false)),
    )
    .unwrap();

    let actions: Vec<&str> = out.signals.iter().map(|s| s.action.as_str()).collect();
    assert_eq!(actions, vec!["open", "add", "reduce", "reverse", "close"]);
    assert!((out.signals[1].avg_price - 105.0).abs() < 1e-9);
    assert_eq!(out.signals[2].position_qty, 15.0);
    assert_eq!(out.signals[3].position_side, "short");
    assert_eq!(out.signals[3].position_qty, 10.0);

    let sum_pnl: f64 = out.signals.iter().map(|s| s.realized_pnl).sum();
    let net_profit = out.kpis["NET_PROFIT"].as_f64().unwrap();
    assert!((sum_pnl - net_profit).abs() < 1e-6);
    assert!(out.kpis.get("SHARPE").is_none());
    assert!(out.kpis["TOTAL_COMMISSION"].as_f64().unwrap() > 0.0);
}

#[test]
fn risk_pct_sizing_futures_multiplier_and_leverage_cap() {
    let mut bars = vec![
        Bar::new(ts(2026, 2, 1, 10, 0), 100.0, 101.0, 99.0, 100.0, 100.0),
        Bar::new(ts(2026, 2, 1, 10, 5), 100.0, 101.0, 99.0, 100.0, 100.0),
        Bar::new(ts(2026, 2, 1, 10, 10), 110.0, 111.0, 109.0, 110.0, 100.0),
    ];
    ExchangeCalendar::default().annotate_bars(&mut bars);

    let src = r#"
meta = { timeframe = "5min" }
function on_bar(state, bar, ind, ctx)
    if bar.index == 1 then
        ctx.buy({ risk_pct = 2.0, sl = 95.0, reason = "risk_entry" })
    end
end
"#;
    let meta = parse_strategy_meta(src, None, &json!({})).unwrap();
    let mut cfg = base_cfg(&bars);
    cfg.commission_pct = 0.0;
    cfg.instrument = InstrumentSpec {
        symbol_id: Uuid::new_v4(),
        symbol: "SiH6".into(),
        exchange: "MOEX".into(),
        tick_size: Some(1.0),
        point_value: Some(10.0),
        lot_size: Some(1.0),
    };
    let base = TfSeries {
        timeframe: "5min".into(),
        step_secs: 300,
        bars,
        indicators: HashMap::new(),
    };
    let out = run_backtest(
        src,
        &meta,
        base,
        vec![],
        cfg,
        Arc::new(AtomicBool::new(false)),
    )
    .unwrap();

    assert_eq!(out.signals[0].qty, 40.0);
    assert!((out.kpis["NET_PROFIT"].as_f64().unwrap() - 4_000.0).abs() < 1e-6);
}

#[test]
fn sl_tp_conservative_sl_first_and_htf_no_lookahead() {
    let mut base_bars = vec![
        Bar::new(ts(2026, 3, 1, 10, 0), 100.0, 101.0, 99.0, 100.0, 10.0),
        Bar::new(ts(2026, 3, 1, 10, 30), 100.0, 101.0, 99.0, 100.0, 10.0),
        Bar::new(ts(2026, 3, 1, 11, 0), 100.0, 115.0, 90.0, 105.0, 10.0),
    ];
    ExchangeCalendar::default().annotate_bars(&mut base_bars);

    let mut h1_bars = vec![
        Bar::new(ts(2026, 3, 1, 10, 0), 100.0, 101.0, 99.0, 100.0, 20.0),
        Bar::new(ts(2026, 3, 1, 11, 0), 100.0, 115.0, 90.0, 105.0, 10.0),
    ];
    ExchangeCalendar::default().annotate_bars(&mut h1_bars);

    let src = r#"
meta = {
    timeframe = "30min",
    indicators = {
        h1_val = { code = "sma", period = 2, timeframe = "1h" },
    },
}
function on_bar(state, bar, ind, ctx)
    if bar.index == 1 then
        assert(ind.h1_val == nil, "HTF lookahead detected!")
    elseif bar.index == 2 then
        assert(ind.h1_val == 555.0, "expected closed H1 value")
        ctx.buy({ qty = 1, sl = 95.0, tp = 110.0, reason = "htf_ok" })
    end
end
"#;
    let meta = parse_strategy_meta(src, None, &json!({})).unwrap();
    let mut cfg = base_cfg(&base_bars);
    cfg.commission_pct = 0.0;

    let base = TfSeries {
        timeframe: "30min".into(),
        step_secs: 1800,
        bars: base_bars,
        indicators: HashMap::new(),
    };
    let htf = TfSeries {
        timeframe: "1h".into(),
        step_secs: 3600,
        bars: h1_bars,
        indicators: HashMap::from([(
            "h1_val".into(),
            IndicatorSeries {
                outputs: vec![("value".into(), vec![555.0, 999.0])],
                drawings: vec![],
            },
        )]),
    };

    let out = run_backtest(
        src,
        &meta,
        base,
        vec![htf],
        cfg,
        Arc::new(AtomicBool::new(false)),
    )
    .unwrap();

    assert_eq!(out.signals.len(), 2);
    assert_eq!(out.signals[1].reason, "STOP_LOSS");
    assert_eq!(out.signals[1].price, 95.0);
}

// ============================================================================
// Live warm actor tests
// ============================================================================

#[tokio::test]
async fn warm_on_tick_handles_open_and_closed_bars_and_persists_nested_state() {
    let src = r#"
meta = {
    timeframe = "1min",
    params = { threshold = 105.0 },
}
function init(params)
    return {
        threshold = params.threshold,
        closed_bars = 0,
        ticks_seen = 0,
        history = {},
    }
end
function on_tick(state, bar, ind, ctx)
    state.ticks_seen = state.ticks_seen + 1
    if bar.is_closed then
        state.closed_bars = state.closed_bars + 1
        table.insert(state.history, bar.close)
        return
    end
    if bar.close >= state.threshold and ind.ema ~= nil and bar.close > ind.ema then
        ctx.buy({ qty = 2, sl = 100.0, tp = 115.0, reason = "tick_breakout" })
    end
end
"#;
    let meta = parse_strategy_meta(src, None, &json!({})).unwrap();
    let cal = ExchangeCalendar::default();
    let mut seed_bars = vec![Bar::new(
        ts(2026, 4, 1, 10, 0),
        100.0,
        101.0,
        99.0,
        100.0,
        10.0,
    )];
    cal.annotate_bars(&mut seed_bars);

    let mut actor = LiveActor::new(
        "v1".into(),
        src,
        &meta,
        default_inst(),
        cal.clone(),
        None,
        seed_bars.clone(),
        vec![],
        vec![("ema".into(), IndValue::Scalar(102.0))],
        vec![],
        Duration::from_millis(200),
    )
    .unwrap();

    let out1 = actor
        .on_tick(
            &TickBar {
                ts_ms: ts(2026, 4, 1, 10, 1),
                open: 100.0,
                high: 103.0,
                low: 99.5,
                close: 103.0,
                volume: 5.0,
                closed: false,
            },
            None,
            None,
            100_000.0,
        )
        .await
        .unwrap();
    assert!(!out1.is_closed);
    assert!(out1.actions.is_empty());
    assert!(out1.state_snapshot.is_none());

    let out2 = actor
        .on_tick(
            &TickBar {
                ts_ms: ts(2026, 4, 1, 10, 1),
                open: 100.0,
                high: 106.0,
                low: 99.5,
                close: 106.0,
                volume: 12.0,
                closed: false,
            },
            None,
            None,
            100_000.0,
        )
        .await
        .unwrap();
    assert!(!out2.is_closed);
    assert_eq!(out2.actions.len(), 1);
    assert_eq!(out2.actions[0].action, "buy");
    assert_eq!(out2.actions[0].reason, "tick_breakout");
    assert_eq!(out2.actions[0].stop_loss, Some(100.0));

    let out3 = actor
        .on_tick(
            &TickBar {
                ts_ms: ts(2026, 4, 1, 10, 1),
                open: 100.0,
                high: 106.0,
                low: 99.5,
                close: 105.5,
                volume: 20.0,
                closed: true,
            },
            None,
            None,
            100_000.0,
        )
        .await
        .unwrap();
    assert!(out3.is_closed);
    let snap = out3.state_snapshot.expect("expected state snapshot");
    assert_eq!(snap["closed_bars"], json!(1));
    assert_eq!(snap["ticks_seen"], json!(3));
    assert_eq!(snap["history"], json!([105.5]));

    let mut restored = LiveActor::new(
        "v1".into(),
        src,
        &meta,
        default_inst(),
        cal,
        Some(&snap),
        seed_bars,
        vec![],
        vec![("ema".into(), IndValue::Scalar(102.0))],
        vec![],
        Duration::from_millis(200),
    )
    .unwrap();
    let out4 = restored
        .on_tick(
            &TickBar {
                ts_ms: ts(2026, 4, 1, 10, 2),
                open: 105.5,
                high: 106.0,
                low: 105.0,
                close: 105.8,
                volume: 15.0,
                closed: true,
            },
            None,
            None,
            100_000.0,
        )
        .await
        .unwrap();
    let snap2 = out4.state_snapshot.unwrap();
    assert_eq!(snap2["closed_bars"], json!(2));
    assert_eq!(snap2["ticks_seen"], json!(4));
    assert_eq!(snap2["history"], json!([105.5, 105.8]));
}

#[tokio::test]
async fn five_minute_bucket_closes_only_on_fifth_minute_without_double_counting_volume() {
    let src = r#"
meta = { timeframe = "5min" }
function on_tick(state, bar, ind, ctx)
    if bar.is_closed then
        state.last_vol = bar.volume
        state.last_high = bar.high
        state.last_low = bar.low
    end
end
"#;
    let meta = parse_strategy_meta(src, None, &json!({})).unwrap();
    let mut actor = LiveActor::new(
        "v1".into(),
        src,
        &meta,
        default_inst(),
        ExchangeCalendar::default(),
        None,
        vec![],
        vec![],
        vec![],
        vec![],
        Duration::from_millis(200),
    )
    .unwrap();

    let r1 = actor
        .on_tick(
            &TickBar {
                ts_ms: ts(2026, 4, 1, 10, 0),
                open: 100.0,
                high: 102.0,
                low: 99.0,
                close: 101.0,
                volume: 4.0,
                closed: false,
            },
            None,
            None,
            0.0,
        )
        .await
        .unwrap();
    assert!(!r1.is_closed);

    let r2 = actor
        .on_tick(
            &TickBar {
                ts_ms: ts(2026, 4, 1, 10, 0),
                open: 100.0,
                high: 103.0,
                low: 99.0,
                close: 102.0,
                volume: 10.0,
                closed: true,
            },
            None,
            None,
            0.0,
        )
        .await
        .unwrap();
    assert!(!r2.is_closed);

    let r3 = actor
        .on_tick(
            &TickBar {
                ts_ms: ts(2026, 4, 1, 10, 4),
                open: 102.0,
                high: 108.0,
                low: 98.0,
                close: 107.0,
                volume: 25.0,
                closed: true,
            },
            None,
            None,
            0.0,
        )
        .await
        .unwrap();
    assert!(r3.is_closed);
    let snap = r3.state_snapshot.unwrap();
    assert_eq!(snap["last_vol"].as_f64(), Some(35.0));
    assert_eq!(snap["last_high"].as_f64(), Some(108.0));
    assert_eq!(snap["last_low"].as_f64(), Some(98.0));
}

#[test]
fn shard_routing_is_deterministic() {
    let key = ActorKey {
        runtime_id: Uuid::parse_str("11111111-1111-1111-1111-111111111111").unwrap(),
        symbol: "SBER".into(),
    };
    let s1 = shard_of(&key, 4);
    let s2 = shard_of(&key, 4);
    assert_eq!(s1, s2);
    assert!(s1 < 4);
    assert_eq!(shard_of(&key, 1), 0);
}
