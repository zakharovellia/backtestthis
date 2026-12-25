use std::time::Duration;

use chrono::{TimeZone, Utc};
use serde_json::json;
use uuid::Uuid;

use crate::calendar::{Bar, ExchangeCalendar};
use crate::db::InstrumentSpec;
use crate::engine::{shard_of, ActorKey, LiveActor, TickBar};
use crate::indicators::IndValue;
use crate::strategy::parse_strategy_meta;

fn ts(y: i32, m: u32, d: u32, h: u32, min: u32) -> i64 {
    Utc.with_ymd_and_hms(y, m, d, h, min, 0)
        .unwrap()
        .timestamp_millis()
}

fn inst() -> InstrumentSpec {
    InstrumentSpec {
        symbol_id: Uuid::new_v4(),
        symbol: "SBER".into(),
        exchange: "BYBIT".into(),
        tick_size: None,
        point_value: None,
        lot_size: Some(1.0),
    }
}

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
    -- Intra-bar breakout reaction on live tick!
    if bar.close >= state.threshold and ind.ema ~= nil and bar.close > ind.ema then
        ctx.buy({ qty = 2, sl = 100.0, tp = 115.0, reason = "tick_breakout" })
    end
end
"#;
    let meta = parse_strategy_meta(src, &json!({})).unwrap();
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
        inst(),
        cal.clone(),
        None,
        seed_bars.clone(),
        vec![],
        vec![("ema".into(), IndValue::Scalar(102.0))],
        vec![],
        Duration::from_millis(200),
    )
    .unwrap();

    // 1. Forming tick below threshold -> silent, no state snapshot yet.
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

    // 2. Forming tick breaks threshold -> immediate buy signal inside the bar!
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

    // 3. Closed tick finishes the minute -> bar.is_closed == true, state snapshot emitted.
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

    // 4. Simulate container restart: restore actor from saved JSON snapshot!
    let mut restored = LiveActor::new(
        "v1".into(),
        src,
        &meta,
        inst(),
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
    let meta = parse_strategy_meta(src, &json!({})).unwrap();
    let mut actor = LiveActor::new(
        "v1".into(),
        src,
        &meta,
        inst(),
        ExchangeCalendar::default(),
        None,
        vec![],
        vec![],
        vec![],
        vec![],
        Duration::from_millis(200),
    )
    .unwrap();

    // Minute 10:00 open -> updated -> closed (vol = 10)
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
    assert!(!r2.is_closed, "10:00 minute must NOT close a 5min bar");

    // Minute 10:04 closed (vol = 25) closes [10:00..10:05) -> total volume = 10 + 25 = 35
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
    assert!(r3.is_closed, "10:04 closed minute must close 5min bucket");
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
