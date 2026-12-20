use crate::model::Bar;
use serde_json::{Map, Value};
use std::collections::VecDeque;

pub const NATIVE_CODES: &[&str] = &[
    "sma",
    "ema",
    "smma",
    "wma",
    "rsi",
    "macd",
    "bollinger",
    "atr",
    "williams_r",
    "stochastic",
    "cci",
    "mfi",
    "obv",
    "session_vwap",
    "vwap",
    "swings",
    "donchian",
    "keltner",
    "adx",
    "supertrend",
];

pub fn is_native(code: &str) -> bool {
    NATIVE_CODES.contains(&code)
}

pub fn native_catalog_entry(code: &str) -> Option<Value> {
    let (name, outputs, params, min_bars) = match code {
        "sma" => (
            "Simple Moving Average",
            vec!["value"],
            vec![
                serde_json::json!({"name":"period","type":"int","default":20,"min":1,"max":500}),
                serde_json::json!({"name":"source","type":"source","default":"close"}),
            ],
            20,
        ),
        "ema" => (
            "Exponential Moving Average",
            vec!["value"],
            vec![
                serde_json::json!({"name":"period","type":"int","default":20,"min":1,"max":500}),
                serde_json::json!({"name":"source","type":"source","default":"close"}),
            ],
            20,
        ),
        "smma" => (
            "Smoothed Moving Average",
            vec!["value"],
            vec![
                serde_json::json!({"name":"period","type":"int","default":14,"min":1,"max":500}),
                serde_json::json!({"name":"source","type":"source","default":"close"}),
            ],
            14,
        ),
        "wma" => (
            "Weighted Moving Average",
            vec!["value"],
            vec![
                serde_json::json!({"name":"period","type":"int","default":20,"min":1,"max":500}),
                serde_json::json!({"name":"source","type":"source","default":"close"}),
            ],
            20,
        ),
        "rsi" => (
            "Relative Strength Index",
            vec!["value"],
            vec![serde_json::json!({"name":"period","type":"int","default":14,"min":2,"max":200})],
            15,
        ),
        "macd" => (
            "MACD",
            vec!["macd", "signal", "histogram"],
            vec![
                serde_json::json!({"name":"fast","type":"int","default":12,"min":1,"max":200}),
                serde_json::json!({"name":"slow","type":"int","default":26,"min":2,"max":400}),
                serde_json::json!({"name":"signal","type":"int","default":9,"min":1,"max":100}),
            ],
            34,
        ),
        "bollinger" => (
            "Bollinger Bands",
            vec!["upper", "middle", "lower"],
            vec![
                serde_json::json!({"name":"period","type":"int","default":20,"min":2,"max":500}),
                serde_json::json!({"name":"std_dev","type":"float","default":2.0,"min":0.1,"max":10.0}),
                serde_json::json!({"name":"source","type":"source","default":"close"}),
            ],
            20,
        ),
        "atr" => (
            "Average True Range",
            vec!["value"],
            vec![serde_json::json!({"name":"period","type":"int","default":14,"min":1,"max":200})],
            15,
        ),
        "williams_r" => (
            "Williams %R",
            vec!["value"],
            vec![serde_json::json!({"name":"period","type":"int","default":14,"min":1,"max":200})],
            14,
        ),
        "stochastic" => (
            "Stochastic Oscillator",
            vec!["k", "d"],
            vec![
                serde_json::json!({"name":"k_period","type":"int","default":14,"min":1,"max":200}),
                serde_json::json!({"name":"k_slowing","type":"int","default":1,"min":1,"max":50}),
                serde_json::json!({"name":"d_period","type":"int","default":3,"min":1,"max":50}),
            ],
            18,
        ),
        "cci" => (
            "Commodity Channel Index",
            vec!["value"],
            vec![serde_json::json!({"name":"period","type":"int","default":20,"min":2,"max":200})],
            20,
        ),
        "mfi" => (
            "Money Flow Index",
            vec!["value"],
            vec![serde_json::json!({"name":"period","type":"int","default":14,"min":2,"max":200})],
            15,
        ),
        "obv" => ("On-Balance Volume", vec!["value"], vec![], 2),
        "session_vwap" | "vwap" => (
            "Session VWAP",
            vec!["value"],
            vec![
                serde_json::json!({"name":"anchor","type":"enum","default":"session","enum":["session","cumulative"]}),
            ],
            1,
        ),
        "swings" => (
            "Swing Highs/Lows",
            vec![
                "last_high",
                "last_low",
                "confirmed_high",
                "confirmed_low",
                "high_ts",
                "low_ts",
            ],
            vec![serde_json::json!({"name":"window","type":"int","default":3,"min":1,"max":20})],
            7,
        ),
        "donchian" => (
            "Donchian Channel",
            vec!["upper", "middle", "lower"],
            vec![serde_json::json!({"name":"period","type":"int","default":20,"min":2,"max":500})],
            21,
        ),
        "keltner" => (
            "Keltner Channel",
            vec!["upper", "middle", "lower"],
            vec![
                serde_json::json!({"name":"ema_period","type":"int","default":20,"min":2,"max":200}),
                serde_json::json!({"name":"atr_period","type":"int","default":10,"min":1,"max":200}),
                serde_json::json!({"name":"multiplier","type":"float","default":2.0,"min":0.1,"max":10.0}),
            ],
            21,
        ),
        "adx" => (
            "Average Directional Index",
            vec!["adx", "plus_di", "minus_di"],
            vec![serde_json::json!({"name":"period","type":"int","default":14,"min":2,"max":200})],
            28,
        ),
        "supertrend" => (
            "Supertrend",
            vec!["value", "direction"],
            vec![
                serde_json::json!({"name":"period","type":"int","default":10,"min":1,"max":200}),
                serde_json::json!({"name":"multiplier","type":"float","default":3.0,"min":0.5,"max":10.0}),
            ],
            11,
        ),
        _ => return None,
    };
    Some(serde_json::json!({
        "code": code,
        "kind": "system",
        "name": name,
        "description": "",
        "output_type": if outputs.len() > 1 { "band" } else { "line" },
        "scale": if matches!(code, "rsi"|"macd"|"atr"|"williams_r"|"stochastic"|"cci"|"mfi"|"obv"|"adx") { "separate" } else { "price" },
        "outputs": outputs.iter().map(|k| serde_json::json!({"key": k, "name": k})).collect::<Vec<_>>(),
        "parameters": params,
        "min_bars": min_bars,
        "is_published": true,
        "version": null,
    }))
}

fn p_i64(params: &Map<String, Value>, key: &str, default: i64) -> i64 {
    params
        .get(key)
        .and_then(|v| match v {
            Value::Number(n) => n.as_i64().or_else(|| n.as_f64().map(|f| f as i64)),
            Value::String(s) => s.trim().parse::<f64>().ok().map(|f| f as i64),
            _ => None,
        })
        .filter(|v| *v >= 1)
        .unwrap_or(default)
}

fn p_f64(params: &Map<String, Value>, key: &str, default: f64) -> f64 {
    params
        .get(key)
        .and_then(|v| match v {
            Value::Number(n) => n.as_f64(),
            Value::String(s) => s.trim().parse::<f64>().ok(),
            _ => None,
        })
        .filter(|v| v.is_finite())
        .unwrap_or(default)
}

fn p_str(params: &Map<String, Value>, key: &str, default: &str) -> String {
    params
        .get(key)
        .and_then(|v| v.as_str())
        .map(|s| s.to_string())
        .unwrap_or_else(|| default.to_string())
}

pub fn source_value(bar: &Bar, source: &str) -> f64 {
    match source {
        "open" => bar.open,
        "high" => bar.high,
        "low" => bar.low,
        "hl2" => (bar.high + bar.low) / 2.0,
        "hlc3" => (bar.high + bar.low + bar.close) / 3.0,
        "ohlc4" => (bar.open + bar.high + bar.low + bar.close) / 4.0,
        _ => bar.close,
    }
}

fn num(x: f64) -> Value {
    if x.is_finite() {
        Value::Number(serde_json::Number::from_f64(x).unwrap())
    } else {
        Value::Null
    }
}

fn obj(fields: &[(&str, Option<f64>)]) -> Value {
    let mut m = Map::new();
    for (k, v) in fields {
        m.insert((*k).to_string(), v.map(num).unwrap_or(Value::Null));
    }
    Value::Object(m)
}

#[derive(Clone)]
struct EmaCore {
    period: usize,
    seed: VecDeque<f64>,
    value: Option<f64>,
}

impl EmaCore {
    fn new(period: usize) -> Self {
        Self {
            period: period.max(1),
            seed: VecDeque::new(),
            value: None,
        }
    }
    fn update(&mut self, x: f64) -> Option<f64> {
        if let Some(v) = self.value {
            let k = 2.0 / (self.period as f64 + 1.0);
            let next = v + k * (x - v);
            self.value = Some(next);
            Some(next)
        } else {
            self.seed.push_back(x);
            if self.seed.len() >= self.period {
                let sum: f64 = self.seed.iter().sum();
                let seed = sum / self.period as f64;
                self.value = Some(seed);
                Some(seed)
            } else {
                None
            }
        }
    }
}

#[derive(Clone)]
struct SmmaCore {
    period: usize,
    seed: VecDeque<f64>,
    value: Option<f64>,
}

impl SmmaCore {
    fn new(period: usize) -> Self {
        Self {
            period: period.max(1),
            seed: VecDeque::new(),
            value: None,
        }
    }
    fn update(&mut self, x: f64) -> Option<f64> {
        if let Some(v) = self.value {
            let p = self.period as f64;
            let next = (v * (p - 1.0) + x) / p;
            self.value = Some(next);
            Some(next)
        } else {
            self.seed.push_back(x);
            if self.seed.len() >= self.period {
                let sum: f64 = self.seed.iter().sum();
                let seed = sum / self.period as f64;
                self.value = Some(seed);
                Some(seed)
            } else {
                None
            }
        }
    }
}

pub enum NativeIndicator {
    Sma {
        period: usize,
        source: String,
        buf: VecDeque<f64>,
        sum: f64,
    },
    Ema {
        core: EmaCore,
        source: String,
    },
    Smma {
        core: SmmaCore,
        source: String,
    },
    Wma {
        period: usize,
        source: String,
        buf: VecDeque<f64>,
    },
    Rsi {
        period: usize,
        closes: VecDeque<f64>,
        avg_gain: f64,
        avg_loss: f64,
        ready: bool,
    },
    Macd {
        fast: EmaCore,
        slow: EmaCore,
        signal: EmaCore,
        source: String,
    },
    Bollinger {
        period: usize,
        std_dev: f64,
        source: String,
        buf: VecDeque<f64>,
        sum: f64,
    },
    Atr {
        period: usize,
        prev_close: Option<f64>,
        seed: VecDeque<f64>,
        value: Option<f64>,
    },
    WilliamsR {
        period: usize,
        bars: VecDeque<(f64, f64)>,
        close: f64,
    },
    Stochastic {
        k_period: usize,
        k_slowing: usize,
        d_period: usize,
        bars: VecDeque<(f64, f64)>,
        k_raw: VecDeque<f64>,
        k_vals: VecDeque<f64>,
    },
    Cci {
        period: usize,
        buf: VecDeque<f64>,
    },
    Mfi {
        period: usize,
        prev_tp: Option<f64>,
        flows: VecDeque<(f64, f64)>,
    },
    Obv {
        value: f64,
        prev_close: Option<f64>,
    },
    SessionVwap {
        anchor: String,
        cum_pv: f64,
        cum_vol: f64,
        last_date: String,
    },
    Swings {
        window: usize,
        bars: VecDeque<Bar>,
        last_high: Option<f64>,
        last_low: Option<f64>,
        high_ts: Option<i64>,
        low_ts: Option<i64>,
        confirmed_high: bool,
        confirmed_low: bool,
    },
    Donchian {
        period: usize,
        highs: VecDeque<f64>,
        lows: VecDeque<f64>,
    },
    Keltner {
        ema: EmaCore,
        atr: Box<NativeIndicator>,
        multiplier: f64,
        source: String,
    },
    Adx {
        period: usize,
        prev: Option<(f64, f64, f64)>,
        tr_s: f64,
        plus_s: f64,
        minus_s: f64,
        adx: Option<f64>,
        count: usize,
        prev_dx: Option<f64>,
    },
    Supertrend {
        period: usize,
        multiplier: f64,
        atr: Box<NativeIndicator>,
        trend: i8,
        upper: f64,
        lower: f64,
        prev_close: Option<f64>,
    },
}

impl NativeIndicator {
    pub fn build(code: &str, params: &Map<String, Value>) -> Result<Self, String> {
        let code = if code == "vwap" { "session_vwap" } else { code };
        Ok(match code {
            "sma" => {
                let period = p_i64(params, "period", 20).max(1) as usize;
                NativeIndicator::Sma {
                    period,
                    source: p_str(params, "source", "close"),
                    buf: VecDeque::new(),
                    sum: 0.0,
                }
            }
            "ema" => {
                let period = p_i64(params, "period", 20).max(1) as usize;
                NativeIndicator::Ema {
                    core: EmaCore::new(period),
                    source: p_str(params, "source", "close"),
                }
            }
            "smma" => {
                let period = p_i64(params, "period", 14).max(1) as usize;
                NativeIndicator::Smma {
                    core: SmmaCore::new(period),
                    source: p_str(params, "source", "close"),
                }
            }
            "wma" => {
                let period = p_i64(params, "period", 20).max(1) as usize;
                NativeIndicator::Wma {
                    period,
                    source: p_str(params, "source", "close"),
                    buf: VecDeque::new(),
                }
            }
            "rsi" => {
                let period = p_i64(params, "period", 14).max(2) as usize;
                NativeIndicator::Rsi {
                    period,
                    closes: VecDeque::new(),
                    avg_gain: 0.0,
                    avg_loss: 0.0,
                    ready: false,
                }
            }
            "macd" => {
                let fast = p_i64(params, "fast", 12) as usize;
                let slow = p_i64(params, "slow", 26) as usize;
                let signal = p_i64(params, "signal", 9) as usize;
                if slow <= fast {
                    return Err("macd requires slow > fast".to_string());
                }
                NativeIndicator::Macd {
                    fast: EmaCore::new(fast),
                    slow: EmaCore::new(slow),
                    signal: EmaCore::new(signal),
                    source: p_str(params, "source", "close"),
                }
            }
            "bollinger" => {
                let period = p_i64(params, "period", 20).max(2) as usize;
                NativeIndicator::Bollinger {
                    period,
                    std_dev: p_f64(params, "std_dev", 2.0),
                    source: p_str(params, "source", "close"),
                    buf: VecDeque::new(),
                    sum: 0.0,
                }
            }
            "atr" => NativeIndicator::Atr {
                period: p_i64(params, "period", 14).max(1) as usize,
                prev_close: None,
                seed: VecDeque::new(),
                value: None,
            },
            "williams_r" => NativeIndicator::WilliamsR {
                period: p_i64(params, "period", 14).max(1) as usize,
                bars: VecDeque::new(),
                close: 0.0,
            },
            "stochastic" => NativeIndicator::Stochastic {
                k_period: p_i64(params, "k_period", 14).max(1) as usize,
                k_slowing: p_i64(params, "k_slowing", 1).max(1) as usize,
                d_period: p_i64(params, "d_period", 3).max(1) as usize,
                bars: VecDeque::new(),
                k_raw: VecDeque::new(),
                k_vals: VecDeque::new(),
            },
            "cci" => NativeIndicator::Cci {
                period: p_i64(params, "period", 20).max(2) as usize,
                buf: VecDeque::new(),
            },
            "mfi" => NativeIndicator::Mfi {
                period: p_i64(params, "period", 14).max(2) as usize,
                prev_tp: None,
                flows: VecDeque::new(),
            },
            "obv" => NativeIndicator::Obv {
                value: 0.0,
                prev_close: None,
            },
            "session_vwap" => NativeIndicator::SessionVwap {
                anchor: p_str(params, "anchor", "session"),
                cum_pv: 0.0,
                cum_vol: 0.0,
                last_date: String::new(),
            },
            "swings" => NativeIndicator::Swings {
                window: p_i64(params, "window", 3).max(1) as usize,
                bars: VecDeque::new(),
                last_high: None,
                last_low: None,
                high_ts: None,
                low_ts: None,
                confirmed_high: false,
                confirmed_low: false,
            },
            "donchian" => NativeIndicator::Donchian {
                period: p_i64(params, "period", 20).max(2) as usize,
                highs: VecDeque::new(),
                lows: VecDeque::new(),
            },
            "keltner" => NativeIndicator::Keltner {
                ema: EmaCore::new(p_i64(params, "ema_period", 20).max(2) as usize),
                atr: Box::new(NativeIndicator::build("atr", &{
                    let mut m = Map::new();
                    m.insert(
                        "period".into(),
                        serde_json::json!(p_i64(params, "atr_period", 10)),
                    );
                    m
                })?),
                multiplier: p_f64(params, "multiplier", 2.0),
                source: p_str(params, "source", "close"),
            },
            "adx" => NativeIndicator::Adx {
                period: p_i64(params, "period", 14).max(2) as usize,
                prev: None,
                tr_s: 0.0,
                plus_s: 0.0,
                minus_s: 0.0,
                adx: None,
                count: 0,
                prev_dx: None,
            },
            "supertrend" => NativeIndicator::Supertrend {
                period: p_i64(params, "period", 10).max(1) as usize,
                multiplier: p_f64(params, "multiplier", 3.0),
                atr: Box::new(NativeIndicator::build("atr", &{
                    let mut m = Map::new();
                    m.insert(
                        "period".into(),
                        serde_json::json!(p_i64(params, "period", 10)),
                    );
                    m
                })?),
                trend: 1,
                upper: 0.0,
                lower: 0.0,
                prev_close: None,
            },
            other => return Err(format!("unknown system indicator {other}")),
        })
    }

    pub fn output_keys(&self) -> Vec<&'static str> {
        match self {
            NativeIndicator::Macd { .. } => vec!["macd", "signal", "histogram"],
            NativeIndicator::Bollinger { .. }
            | NativeIndicator::Donchian { .. }
            | NativeIndicator::Keltner { .. } => vec!["upper", "middle", "lower"],
            NativeIndicator::Stochastic { .. } => vec!["k", "d"],
            NativeIndicator::Swings { .. } => vec![
                "last_high",
                "last_low",
                "confirmed_high",
                "confirmed_low",
                "high_ts",
                "low_ts",
            ],
            NativeIndicator::Adx { .. } => vec!["adx", "plus_di", "minus_di"],
            NativeIndicator::Supertrend { .. } => vec!["value", "direction"],
            _ => vec!["value"],
        }
    }

    pub fn min_bars(&self) -> usize {
        match self {
            NativeIndicator::Sma { period, .. } => *period,
            NativeIndicator::Ema { core, .. } => core.period,
            NativeIndicator::Smma { core, .. } => core.period,
            NativeIndicator::Wma { period, .. } => *period,
            NativeIndicator::Rsi { period, .. } => *period + 1,
            NativeIndicator::Macd {
                fast, slow, signal, ..
            } => slow.period.max(fast.period) + signal.period - 1,
            NativeIndicator::Bollinger { period, .. } => *period,
            NativeIndicator::Atr { period, .. } => *period + 1,
            NativeIndicator::WilliamsR { period, .. } => *period,
            NativeIndicator::Stochastic {
                k_period,
                k_slowing,
                d_period,
                ..
            } => k_period + k_slowing + d_period - 2,
            NativeIndicator::Cci { period, .. } => *period,
            NativeIndicator::Mfi { period, .. } => *period + 1,
            NativeIndicator::Obv { .. } => 2,
            NativeIndicator::SessionVwap { .. } => 1,
            NativeIndicator::Swings { window, .. } => window * 2 + 1,
            NativeIndicator::Donchian { period, .. } => *period + 1,
            NativeIndicator::Keltner { ema, atr, .. } => ema.period.max(atr.min_bars()) + 1,
            NativeIndicator::Adx { period, .. } => *period * 2,
            NativeIndicator::Supertrend { period, .. } => *period + 1,
        }
    }

    pub fn update(&mut self, bar: &Bar) -> Value {
        match self {
            NativeIndicator::Sma {
                period,
                source,
                buf,
                sum,
            } => {
                let x = source_value(bar, source);
                buf.push_back(x);
                *sum += x;
                if buf.len() > *period {
                    if let Some(old) = buf.pop_front() {
                        *sum -= old;
                    }
                }
                if buf.len() == *period {
                    num(*sum / *period as f64)
                } else {
                    Value::Null
                }
            }
            NativeIndicator::Ema { core, source } => core
                .update(source_value(bar, source))
                .map(num)
                .unwrap_or(Value::Null),
            NativeIndicator::Smma { core, source } => core
                .update(source_value(bar, source))
                .map(num)
                .unwrap_or(Value::Null),
            NativeIndicator::Wma {
                period,
                source,
                buf,
            } => {
                buf.push_back(source_value(bar, source));
                if buf.len() > *period {
                    buf.pop_front();
                }
                if buf.len() == *period {
                    let denom = (*period * (*period + 1)) as f64;
                    let mut sum = 0.0;
                    for (i, v) in buf.iter().enumerate() {
                        sum += (*v) * ((i + 1) as f64);
                    }
                    num(sum / denom * 2.0)
                } else {
                    Value::Null
                }
            }
            NativeIndicator::Rsi {
                period,
                closes,
                avg_gain,
                avg_loss,
                ready,
            } => {
                closes.push_back(bar.close);
                if closes.len() > *period + 1 {
                    closes.pop_front();
                }
                if closes.len() < *period + 1 {
                    return Value::Null;
                }
                if !*ready {
                    let mut gain = 0.0;
                    let mut loss = 0.0;
                    for i in 1..closes.len() {
                        let d = closes[i] - closes[i - 1];
                        if d >= 0.0 {
                            gain += d;
                        } else {
                            loss -= d;
                        }
                    }
                    *avg_gain = gain / *period as f64;
                    *avg_loss = loss / *period as f64;
                    *ready = true;
                } else {
                    let d = closes[closes.len() - 1] - closes[closes.len() - 2];
                    let gain = if d > 0.0 { d } else { 0.0 };
                    let loss = if d < 0.0 { -d } else { 0.0 };
                    let p = *period as f64;
                    *avg_gain = (*avg_gain * (p - 1.0) + gain) / p;
                    *avg_loss = (*avg_loss * (p - 1.0) + loss) / p;
                }
                if *avg_loss == 0.0 {
                    num(100.0)
                } else {
                    let rs = *avg_gain / *avg_loss;
                    num(100.0 - 100.0 / (1.0 + rs))
                }
            }
            NativeIndicator::Macd {
                fast,
                slow,
                signal,
                source,
            } => {
                let x = source_value(bar, source);
                let f = fast.update(x);
                let s = slow.update(x);
                match (f, s) {
                    (Some(f), Some(s)) => {
                        let macd_val = f - s;
                        match signal.update(macd_val) {
                            Some(sig) => obj(&[
                                ("macd", Some(macd_val)),
                                ("signal", Some(sig)),
                                ("histogram", Some(macd_val - sig)),
                            ]),
                            None => obj(&[
                                ("macd", Some(macd_val)),
                                ("signal", None),
                                ("histogram", None),
                            ]),
                        }
                    }
                    _ => obj(&[("macd", None), ("signal", None), ("histogram", None)]),
                }
            }
            NativeIndicator::Bollinger {
                period,
                std_dev,
                source,
                buf,
                sum,
            } => {
                let x = source_value(bar, source);
                buf.push_back(x);
                *sum += x;
                if buf.len() > *period {
                    if let Some(old) = buf.pop_front() {
                        *sum -= old;
                    }
                }
                if buf.len() < *period {
                    return obj(&[("upper", None), ("middle", None), ("lower", None)]);
                }
                let mean = *sum / *period as f64;
                let var: f64 = buf.iter().map(|v| (v - mean).powi(2)).sum::<f64>() / *period as f64;
                let sd = var.sqrt() * *std_dev;
                obj(&[
                    ("upper", Some(mean + sd)),
                    ("middle", Some(mean)),
                    ("lower", Some(mean - sd)),
                ])
            }
            NativeIndicator::Atr {
                period,
                prev_close,
                seed,
                value,
            } => {
                let tr = match *prev_close {
                    Some(pc) => (bar.high - bar.low)
                        .max((bar.high - pc).abs())
                        .max((bar.low - pc).abs()),
                    None => bar.high - bar.low,
                };
                *prev_close = Some(bar.close);
                if let Some(v) = *value {
                    let p = *period as f64;
                    let next = (v * (p - 1.0) + tr) / p;
                    *value = Some(next);
                    num(next)
                } else {
                    seed.push_back(tr);
                    if seed.len() >= *period + 1 {
                        // Wilder seed needs period TR excluding first no-prev bar? Use all available TRs.
                        let avg: f64 = seed.iter().sum::<f64>() / seed.len() as f64;
                        *value = Some(avg);
                        num(avg)
                    } else {
                        Value::Null
                    }
                }
            }
            NativeIndicator::WilliamsR {
                period,
                bars,
                close,
            } => {
                bars.push_back((bar.high, bar.low));
                if bars.len() > *period {
                    bars.pop_front();
                }
                *close = bar.close;
                if bars.len() < *period {
                    return Value::Null;
                }
                let hh = bars.iter().map(|b| b.0).fold(f64::NEG_INFINITY, f64::max);
                let ll = bars.iter().map(|b| b.1).fold(f64::INFINITY, f64::min);
                let range = hh - ll;
                if range <= 0.0 {
                    num(-50.0)
                } else {
                    num(-100.0 * (hh - *close) / range)
                }
            }
            NativeIndicator::Stochastic {
                k_period,
                k_slowing,
                d_period,
                bars,
                k_raw,
                k_vals,
            } => {
                bars.push_back((bar.high, bar.low));
                if bars.len() > *k_period {
                    bars.pop_front();
                }
                if bars.len() < *k_period {
                    return obj(&[("k", None), ("d", None)]);
                }
                let hh = bars.iter().map(|b| b.0).fold(f64::NEG_INFINITY, f64::max);
                let ll = bars.iter().map(|b| b.1).fold(f64::INFINITY, f64::min);
                let raw = if hh - ll > 0.0 {
                    100.0 * (bar.close - ll) / (hh - ll)
                } else {
                    50.0
                };
                k_raw.push_back(raw);
                if k_raw.len() > *k_slowing {
                    k_raw.pop_front();
                }
                if k_raw.len() < *k_slowing {
                    return obj(&[("k", None), ("d", None)]);
                }
                let k = k_raw.iter().sum::<f64>() / k_raw.len() as f64;
                k_vals.push_back(k);
                if k_vals.len() > *d_period {
                    k_vals.pop_front();
                }
                let d = if k_vals.len() == *d_period {
                    Some(k_vals.iter().sum::<f64>() / *d_period as f64)
                } else {
                    None
                };
                obj(&[("k", Some(k)), ("d", d)])
            }
            NativeIndicator::Cci { period, buf } => {
                let tp = (bar.high + bar.low + bar.close) / 3.0;
                buf.push_back(tp);
                if buf.len() > *period {
                    buf.pop_front();
                }
                if buf.len() < *period {
                    return Value::Null;
                }
                let mean = buf.iter().sum::<f64>() / *period as f64;
                let md = buf.iter().map(|v| (v - mean).abs()).sum::<f64>() / *period as f64;
                if md == 0.0 {
                    num(0.0)
                } else {
                    num((tp - mean) / (0.015 * md))
                }
            }
            NativeIndicator::Mfi {
                period,
                prev_tp,
                flows,
            } => {
                let tp = (bar.high + bar.low + bar.close) / 3.0;
                let mf = tp * bar.volume;
                if let Some(prev) = *prev_tp {
                    let (pos, neg) = if tp > prev {
                        (mf, 0.0)
                    } else if tp < prev {
                        (0.0, mf)
                    } else {
                        (0.0, 0.0)
                    };
                    flows.push_back((pos, neg));
                    if flows.len() > *period {
                        flows.pop_front();
                    }
                }
                *prev_tp = Some(tp);
                if flows.len() < *period {
                    return Value::Null;
                }
                let pos: f64 = flows.iter().map(|f| f.0).sum();
                let neg: f64 = flows.iter().map(|f| f.1).sum();
                if pos + neg == 0.0 {
                    num(50.0)
                } else {
                    num(100.0 * pos / (pos + neg))
                }
            }
            NativeIndicator::Obv { value, prev_close } => {
                if let Some(pc) = *prev_close {
                    if bar.close > pc {
                        *value += bar.volume;
                    } else if bar.close < pc {
                        *value -= bar.volume;
                    }
                }
                *prev_close = Some(bar.close);
                num(*value)
            }
            NativeIndicator::SessionVwap {
                anchor,
                cum_pv,
                cum_vol,
                last_date,
            } => {
                let reset = (anchor != "cumulative")
                    && (bar.is_session_start || bar.trading_date != *last_date);
                if reset {
                    *cum_pv = 0.0;
                    *cum_vol = 0.0;
                    *last_date = bar.trading_date.clone();
                }
                let tp = (bar.high + bar.low + bar.close) / 3.0;
                *cum_pv += tp * bar.volume;
                *cum_vol += bar.volume;
                if *cum_vol <= 0.0 {
                    Value::Null
                } else {
                    num(*cum_pv / *cum_vol)
                }
            }
            NativeIndicator::Swings {
                window,
                bars,
                last_high,
                last_low,
                high_ts,
                low_ts,
                confirmed_high,
                confirmed_low,
            } => {
                *confirmed_high = false;
                *confirmed_low = false;
                bars.push_back(bar.clone());
                let need = *window * 2 + 1;
                if bars.len() > need {
                    bars.pop_front();
                }
                if bars.len() == need {
                    let mid = bars[*window].clone();
                    let is_high = bars.iter().all(|b| mid.high >= b.high);
                    let is_low = bars.iter().all(|b| mid.low <= b.low);
                    if is_high {
                        *last_high = Some(mid.high);
                        *high_ts = Some(mid.ts());
                        *confirmed_high = true;
                    }
                    if is_low {
                        *last_low = Some(mid.low);
                        *low_ts = Some(mid.ts());
                        *confirmed_low = true;
                    }
                }
                let mut m = Map::new();
                m.insert(
                    "last_high".into(),
                    last_high.map(num).unwrap_or(Value::Null),
                );
                m.insert("last_low".into(), last_low.map(num).unwrap_or(Value::Null));
                m.insert(
                    "high_ts".into(),
                    high_ts.map(|v| num(v as f64)).unwrap_or(Value::Null),
                );
                m.insert(
                    "low_ts".into(),
                    low_ts.map(|v| num(v as f64)).unwrap_or(Value::Null),
                );
                m.insert("confirmed_high".into(), Value::Bool(*confirmed_high));
                m.insert("confirmed_low".into(), Value::Bool(*confirmed_low));
                Value::Object(m)
            }
            NativeIndicator::Donchian {
                period,
                highs,
                lows,
            } => {
                let upper = if highs.len() >= *period {
                    highs.iter().copied().fold(f64::NEG_INFINITY, f64::max)
                } else {
                    f64::NAN
                };
                let lower = if lows.len() >= *period {
                    lows.iter().copied().fold(f64::INFINITY, f64::min)
                } else {
                    f64::NAN
                };
                highs.push_back(bar.high);
                lows.push_back(bar.low);
                if highs.len() > *period {
                    highs.pop_front();
                }
                if lows.len() > *period {
                    lows.pop_front();
                }
                if upper.is_nan() || lower.is_nan() {
                    obj(&[("upper", None), ("middle", None), ("lower", None)])
                } else {
                    obj(&[
                        ("upper", Some(upper)),
                        ("middle", Some((upper + lower) / 2.0)),
                        ("lower", Some(lower)),
                    ])
                }
            }
            NativeIndicator::Keltner {
                ema,
                atr,
                multiplier,
                source,
            } => {
                let mid = ema.update(source_value(bar, source));
                let a = atr.update(bar);
                match (mid, a.as_f64()) {
                    (Some(m), Some(atr_val)) => obj(&[
                        ("upper", Some(m + *multiplier * atr_val)),
                        ("middle", Some(m)),
                        ("lower", Some(m - *multiplier * atr_val)),
                    ]),
                    _ => obj(&[("upper", None), ("middle", None), ("lower", None)]),
                }
            }
            NativeIndicator::Adx {
                period,
                prev,
                tr_s,
                plus_s,
                minus_s,
                adx,
                count,
                prev_dx,
            } => {
                let p = *period as f64;
                if let Some((ph, pl, pc)) = *prev {
                    let tr = (bar.high - bar.low)
                        .max((bar.high - pc).abs())
                        .max((bar.low - pc).abs());
                    let up = bar.high - ph;
                    let down = pl - bar.low;
                    let plus_dm = if up > down && up > 0.0 { up } else { 0.0 };
                    let minus_dm = if down > up && down > 0.0 { down } else { 0.0 };
                    *tr_s = *tr_s - *tr_s / p + tr;
                    *plus_s = *plus_s - *plus_s / p + plus_dm;
                    *minus_s = *minus_s - *minus_s / p + minus_dm;
                    *count += 1;
                    *prev = Some((bar.high, bar.low, bar.close));
                    if *tr_s > 0.0 && *count >= *period as usize {
                        let plus_di = 100.0 * *plus_s / *tr_s;
                        let minus_di = 100.0 * *minus_s / *tr_s;
                        let dx = if plus_di + minus_di > 0.0 {
                            100.0 * (plus_di - minus_di).abs() / (plus_di + minus_di)
                        } else {
                            0.0
                        };
                        let next_adx = match *adx {
                            Some(a) => (a * (p - 1.0) + dx) / p,
                            None => dx,
                        };
                        *adx = Some(next_adx);
                        *prev_dx = Some(dx);
                        return obj(&[
                            ("adx", Some(next_adx)),
                            ("plus_di", Some(plus_di)),
                            ("minus_di", Some(minus_di)),
                        ]);
                    } else if *count >= *period as usize {
                        return obj(&[
                            ("adx", None),
                            ("plus_di", Some(0.0)),
                            ("minus_di", Some(0.0)),
                        ]);
                    }
                } else {
                    *prev = Some((bar.high, bar.low, bar.close));
                }
                let _ = prev_dx;
                obj(&[("adx", None), ("plus_di", None), ("minus_di", None)])
            }
            NativeIndicator::Supertrend {
                multiplier,
                atr,
                trend,
                upper,
                lower,
                prev_close,
                ..
            } => {
                let atr_val = atr.update(bar).as_f64();
                let hl2 = (bar.high + bar.low) / 2.0;
                let Some(a) = atr_val else {
                    *prev_close = Some(bar.close);
                    return obj(&[("value", None), ("direction", Some(*trend as f64))]);
                };
                let basic_upper = hl2 + *multiplier * a;
                let basic_lower = hl2 - *multiplier * a;
                if *upper == 0.0 || *lower == 0.0 {
                    *upper = basic_upper;
                    *lower = basic_lower;
                }
                let prev_c = *prev_close;
                let final_upper =
                    if basic_upper < *upper || prev_c.map(|c| c > *upper).unwrap_or(false) {
                        basic_upper
                    } else {
                        *upper
                    };
                let final_lower =
                    if basic_lower > *lower || prev_c.map(|c| c < *lower).unwrap_or(false) {
                        basic_lower
                    } else {
                        *lower
                    };
                *upper = final_upper;
                *lower = final_lower;
                if *trend >= 0 {
                    if bar.close < *lower {
                        *trend = -1;
                    }
                } else if bar.close > *upper {
                    *trend = 1;
                }
                *prev_close = Some(bar.close);
                let value = if *trend >= 0 { *lower } else { *upper };
                obj(&[("value", Some(value)), ("direction", Some(*trend as f64))])
            }
        }
    }
}

pub fn value_field(value: &Value, field: &str) -> Option<f64> {
    match value {
        Value::Number(n) => {
            if field == "value" {
                n.as_f64()
            } else {
                None
            }
        }
        Value::Object(m) => m.get(field).and_then(|v| v.as_f64()),
        _ => None,
    }
}
