use std::collections::HashMap;
use std::time::Duration;

use tonic::Request;

use crate::builtin::{compute_builtin, list_builtin};
use crate::luau::{compute_custom, validate_custom, SandboxLimits};
use crate::pb::indicator_request::Source;
use crate::pb::indicator_service_server::IndicatorService;
use crate::pb::{
    param_value, Bars, ComputeRequest, CustomIndicator, HealthRequest, IndicatorRequest,
    ListBuiltinRequest, ParamValue, ValidateCustomRequest,
};
use crate::service::{BuildInfo, IndicatorRpc};

fn sample_bars(n: usize) -> Bars {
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

#[test]
fn all_builtin_indicators_compute_and_match_catalog() {
    let bars = sample_bars(80);
    let catalog = list_builtin();
    assert!(catalog.iter().any(|m| m.code == "vwap"));
    assert!(catalog.len() >= 20);

    for meta in &catalog {
        let series = compute_builtin(&meta.code, &bars, &HashMap::new())
            .unwrap_or_else(|e| panic!("builtin '{}' failed: {e}", meta.code));
        assert_eq!(
            series.len(),
            meta.outputs.len(),
            "output count mismatch for '{}'",
            meta.code
        );
        for s in &series {
            assert_eq!(
                s.values.len(),
                80,
                "series len mismatch for '{}'",
                meta.code
            );
            assert!(
                s.values.last().copied().unwrap_or(f64::NAN).is_finite(),
                "last value should be finite for '{}'",
                meta.code
            );
        }
    }
}

#[test]
fn vwap_computes_exact_values_and_resets_at_session_starts() {
    // Session 1: bars 0..2, Session 2: bars 2..4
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
    // (10*10 + 20*30) / 40 = 17.5
    assert!((v[1] - 17.5).abs() < 1e-9);
    // Reset at bar 2: 100.0, then (100*5 + 110*5) / 10 = 105.0
    assert!((v[2] - 100.0).abs() < 1e-9);
    assert!((v[3] - 105.0).abs() < 1e-9);
}

#[test]
fn builtin_short_history_returns_nan_and_bad_params_fail() {
    let short = sample_bars(5);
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
    let bars = sample_bars(40);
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
    assert_eq!(out.outputs[0].key, "upper");
    assert_eq!(out.outputs[1].key, "lower");
    assert_eq!(out.outputs[0].values.len(), 40);
    assert!(out.outputs[0].values[0].is_nan());
    let last_up = *out.outputs[0].values.last().unwrap();
    let last_lo = *out.outputs[1].values.last().unwrap();
    assert!(last_up > last_lo);
    assert_eq!(out.drawings.len(), 1);
    assert_eq!(out.drawings[0].kind, "level");
    assert_eq!(out.drawings[0].label, "mid");
}

#[test]
fn luau_sandbox_blocks_infinite_loops_and_unsafe_globals() {
    let bars = sample_bars(5);
    let tight = SandboxLimits {
        memory_bytes: 8 * 1024 * 1024,
        timeout: Duration::from_millis(80),
    };

    let loop_src = r#"
function on_bar(state, bar)
    while true do end
end
"#;
    let err = compute_custom("loop", loop_src, &bars, &HashMap::new(), &tight)
        .err()
        .expect("infinite loop must fail");
    assert!(
        err.to_string().contains("timeout"),
        "unexpected error: {err}"
    );

    let escape_src = r#"
function on_bar(state, bar)
    return io.open("/etc/passwd")
end
"#;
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

    let bars = sample_bars(30);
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
    assert_eq!(resp.results[0].outputs[0].values.len(), 30);
    assert!(resp.results[1].error.is_empty());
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

    let bad_val = validate_custom(
        "broken",
        "function on_bar(",
        &HashMap::new(),
        None,
        &SandboxLimits::default(),
    );
    assert!(bad_val.is_err());
}
