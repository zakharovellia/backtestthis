use std::collections::{HashMap, HashSet};
use std::sync::atomic::AtomicBool;
use std::sync::Arc;
use std::time::Duration;

use chrono::{NaiveDate, NaiveTime, TimeZone, Utc};
use serde_json::json;

use crate::calendar::{Bar, ExchangeCalendar, SpecialSession};
use crate::db::InstrumentSpec;
use crate::engine::{run_backtest, BacktestConfig, TfSeries};
use crate::indicators::IndicatorSeries;
use crate::strategy::parse_strategy_meta;

fn ts(y: i32, m: u32, d: u32, h: u32, min: u32) -> i64 {
    Utc.with_ymd_and_hms(y, m, d, h, min, 0)
        .unwrap()
        .timestamp_millis()
}

fn default_inst() -> InstrumentSpec {
    InstrumentSpec {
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

    // 2026-03-02 (Monday): 18:35 MSK = 15:35 UTC, 18:45 MSK = 15:45 UTC (clearing!), 19:05 MSK = 16:05 UTC.
    let mut mins = vec![
        Bar::new(ts(2026, 3, 2, 15, 35), 100.0, 101.0, 99.0, 100.5, 10.0),
        Bar::new(ts(2026, 3, 2, 15, 45), 100.5, 100.5, 100.5, 100.5, 0.0),
        Bar::new(ts(2026, 3, 2, 16, 5), 102.0, 103.0, 101.5, 102.5, 20.0),
    ];
    cal.annotate_bars(&mut mins);
    assert!(mins[0].in_session);
    assert!(
        !mins[1].in_session,
        "18:45 MSK must be outside session (clearing)"
    );
    assert!(mins[2].in_session);

    // Aggregating to 1h must NOT merge 18:35 MSK (day session) with 19:05 MSK (evening session).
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
    // 2026-12-24 (EST = UTC-5): 09:30 ET = 14:30 UTC, 10:25 ET = 15:25 UTC, 10:35 ET = 15:35 UTC.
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
        Bar::new(ts(2026, 1, 1, 10, 5), 100.0, 101.0, 99.0, 100.0, 100.0), // open buy 10 @ 100
        Bar::new(ts(2026, 1, 1, 10, 10), 110.0, 111.0, 109.0, 110.0, 100.0), // add buy 10 @ 110 -> avg 105
        Bar::new(ts(2026, 1, 1, 10, 15), 120.0, 121.0, 119.0, 120.0, 100.0), // reduce sell 5 @ 120
        Bar::new(ts(2026, 1, 1, 10, 20), 130.0, 131.0, 129.0, 130.0, 100.0), // reverse sell 25 @ 130 -> short 10
        Bar::new(ts(2026, 1, 1, 10, 25), 125.0, 126.0, 124.0, 125.0, 100.0), // END_OF_TEST close @ 125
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

    // Sum of realized PnLs across all signals must equal NET_PROFIT exactly.
    let sum_pnl: f64 = out.signals.iter().map(|s| s.realized_pnl).sum();
    let net_profit = out.kpis["NET_PROFIT"].as_f64().unwrap();
    assert!(
        (sum_pnl - net_profit).abs() < 1e-6,
        "sum_pnl={sum_pnl} vs net_profit={net_profit}"
    );
    // Removed metrics must not be emitted.
    assert!(out.kpis.get("SHARPE").is_none());
    assert!(out.kpis.get("SORTINO").is_none());
    assert!(out.kpis.get("AVG_TRADE_PCT").is_none());
    assert!(out.kpis.get("AVG_BARS").is_none());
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
    // Futures: tick_size = 1.0, point_value = 10.0 => price_unit_value = 10.0.
    // risk_amount = 100_000 * 2% = 2_000; stop_dist = (100 - 95) * 10 = 50 => qty = 40 contracts.
    cfg.instrument = InstrumentSpec {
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
    // Closed at 110: (110 - 100) * 40 * 10 = +4_000.
    assert!((out.kpis["NET_PROFIT"].as_f64().unwrap() - 4_000.0).abs() < 1e-6);
}

#[test]
fn sl_tp_conservative_sl_first_and_htf_no_lookahead() {
    let mut base_bars = vec![
        Bar::new(ts(2026, 3, 1, 10, 0), 100.0, 101.0, 99.0, 100.0, 10.0),
        Bar::new(ts(2026, 3, 1, 10, 30), 100.0, 101.0, 99.0, 100.0, 10.0), // opens at 100, H1 bar [10:00..11:00) closes at 11:00
        Bar::new(ts(2026, 3, 1, 11, 0), 100.0, 115.0, 90.0, 105.0, 10.0), // touches BOTH sl=95 and tp=110 -> SL-first!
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
    -- At 10:00 (closes 10:30), H1 bar [10:00..11:00) is NOT closed yet -> ind.h1_val must be nil!
    if bar.index == 1 then
        assert(ind.h1_val == nil, "HTF lookahead detected!")
    elseif bar.index == 2 then
        -- At 10:30 (closes 11:00), H1 bar [10:00..11:00) HAS closed -> ind.h1_val == 555!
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
