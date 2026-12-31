use std::collections::HashMap;

use kand::{ohlcv, stats, KandError};

use crate::indicator::pb::{
    float_param, int_param, out_hist, out_line, param_f64, param_source, param_usize, source_param,
    validate_bars, Bars, IndicatorError, IndicatorMeta, ParamValue, Scale, Series,
};

fn zero_vec(len: usize) -> Vec<f64> {
    vec![0.0; len]
}

fn nan_vec(len: usize) -> Vec<f64> {
    vec![f64::NAN; len]
}

fn series_or_nan(key: &str, ok: bool, values: Vec<f64>) -> Series {
    let len = values.len();
    Series {
        key: key.into(),
        values: if ok { values } else { nan_vec(len) },
    }
}

/// Maps `KandError::InsufficientData` to `Ok(false)` (caller returns NaN-filled series)
/// while propagating genuine validation errors.
fn run_kand(res: Result<(), KandError>) -> Result<bool, IndicatorError> {
    match res {
        Ok(()) => Ok(true),
        Err(KandError::InsufficientData) => Ok(false),
        Err(err) => Err(IndicatorError::Kand(err.to_string())),
    }
}

/// Computes VWAP via `kand::ohlcv::vwap`. When `bars.session_starts` is non-empty,
/// resets cumulative PV/V at each session boundary.
fn compute_vwap(bars: &Bars, len: usize) -> Result<Vec<f64>, IndicatorError> {
    let mut out = nan_vec(len);
    if len == 0 {
        return Ok(out);
    }

    let mut boundaries: Vec<usize> = bars
        .session_starts
        .iter()
        .map(|&i| i as usize)
        .filter(|&i| i > 0 && i < len)
        .collect();
    boundaries.sort_unstable();
    boundaries.dedup();

    let mut start = 0usize;
    for end in boundaries.into_iter().chain(std::iter::once(len)) {
        if end <= start {
            continue;
        }
        let seg_len = end - start;
        let mut cum_pv = vec![0.0; seg_len];
        let mut cum_vol = vec![0.0; seg_len];
        run_kand(ohlcv::vwap::vwap(
            &bars.high[start..end],
            &bars.low[start..end],
            &bars.close[start..end],
            &bars.volume[start..end],
            &mut out[start..end],
            &mut cum_pv,
            &mut cum_vol,
        ))?;
        start = end;
    }
    Ok(out)
}

pub fn list_builtin() -> Vec<IndicatorMeta> {
    let price = Scale::Price as i32;
    let separate = Scale::Separate as i32;
    vec![
        IndicatorMeta {
            code: "sma".into(),
            name: "SMA".into(),
            description: "Simple Moving Average".into(),
            scale: price,
            outputs: vec![out_line("value", "SMA")],
            params: vec![int_param("period", 20, 2.0, 1000.0), source_param()],
            min_bars: 20,
        },
        IndicatorMeta {
            code: "ema".into(),
            name: "EMA".into(),
            description: "Exponential Moving Average".into(),
            scale: price,
            outputs: vec![out_line("value", "EMA")],
            params: vec![int_param("period", 20, 2.0, 1000.0), source_param()],
            min_bars: 20,
        },
        IndicatorMeta {
            code: "wma".into(),
            name: "WMA".into(),
            description: "Weighted Moving Average".into(),
            scale: price,
            outputs: vec![out_line("value", "WMA")],
            params: vec![int_param("period", 20, 2.0, 1000.0), source_param()],
            min_bars: 20,
        },
        IndicatorMeta {
            code: "rma".into(),
            name: "RMA".into(),
            description: "Wilder's Running Moving Average".into(),
            scale: price,
            outputs: vec![out_line("value", "RMA")],
            params: vec![int_param("period", 14, 2.0, 1000.0), source_param()],
            min_bars: 14,
        },
        IndicatorMeta {
            code: "dema".into(),
            name: "DEMA".into(),
            description: "Double Exponential Moving Average".into(),
            scale: price,
            outputs: vec![out_line("value", "DEMA")],
            params: vec![int_param("period", 20, 2.0, 1000.0), source_param()],
            min_bars: 39,
        },
        IndicatorMeta {
            code: "tema".into(),
            name: "TEMA".into(),
            description: "Triple Exponential Moving Average".into(),
            scale: price,
            outputs: vec![out_line("value", "TEMA")],
            params: vec![int_param("period", 20, 2.0, 1000.0), source_param()],
            min_bars: 58,
        },
        IndicatorMeta {
            code: "vwap".into(),
            name: "VWAP".into(),
            description: "Volume Weighted Average Price (resets on session_starts)".into(),
            scale: price,
            outputs: vec![out_line("value", "VWAP")],
            params: vec![],
            min_bars: 1,
        },
        IndicatorMeta {
            code: "bbands".into(),
            name: "Bollinger Bands".into(),
            description: "Bollinger Bands (upper, middle, lower)".into(),
            scale: price,
            outputs: vec![
                out_line("upper", "Upper"),
                out_line("middle", "Middle"),
                out_line("lower", "Lower"),
            ],
            params: vec![
                int_param("period", 20, 2.0, 1000.0),
                float_param("dev_up", 2.0, 0.1, 10.0),
                float_param("dev_down", 2.0, 0.1, 10.0),
                source_param(),
            ],
            min_bars: 20,
        },
        IndicatorMeta {
            code: "donchian".into(),
            name: "Donchian Channel".into(),
            description: "Rolling highest high / lowest low channel".into(),
            scale: price,
            outputs: vec![
                out_line("upper", "Upper"),
                out_line("middle", "Middle"),
                out_line("lower", "Lower"),
            ],
            params: vec![int_param("period", 20, 2.0, 1000.0)],
            min_bars: 20,
        },
        IndicatorMeta {
            code: "sar".into(),
            name: "Parabolic SAR".into(),
            description: "Parabolic Stop and Reverse".into(),
            scale: price,
            outputs: vec![out_line("value", "SAR")],
            params: vec![
                float_param("acceleration", 0.02, 0.001, 1.0),
                float_param("maximum", 0.2, 0.01, 2.0),
            ],
            min_bars: 2,
        },
        IndicatorMeta {
            code: "supertrend".into(),
            name: "Supertrend".into(),
            description: "ATR-based trend line and direction (+1 up, -1 down)".into(),
            scale: price,
            outputs: vec![out_line("value", "Supertrend"), out_line("trend", "Trend")],
            params: vec![
                int_param("period", 10, 2.0, 500.0),
                float_param("multiplier", 3.0, 0.1, 20.0),
            ],
            min_bars: 11,
        },
        IndicatorMeta {
            code: "rsi".into(),
            name: "RSI".into(),
            description: "Relative Strength Index".into(),
            scale: separate,
            outputs: vec![out_line("value", "RSI")],
            params: vec![int_param("period", 14, 2.0, 500.0), source_param()],
            min_bars: 15,
        },
        IndicatorMeta {
            code: "macd".into(),
            name: "MACD".into(),
            description: "Moving Average Convergence Divergence".into(),
            scale: separate,
            outputs: vec![
                out_line("macd", "MACD"),
                out_line("signal", "Signal"),
                out_hist("histogram", "Histogram"),
            ],
            params: vec![
                int_param("fast_period", 12, 2.0, 500.0),
                int_param("slow_period", 26, 2.0, 500.0),
                int_param("signal_period", 9, 2.0, 500.0),
                source_param(),
            ],
            min_bars: 34,
        },
        IndicatorMeta {
            code: "atr".into(),
            name: "ATR".into(),
            description: "Average True Range".into(),
            scale: separate,
            outputs: vec![out_line("value", "ATR")],
            params: vec![int_param("period", 14, 2.0, 500.0)],
            min_bars: 15,
        },
        IndicatorMeta {
            code: "adx".into(),
            name: "ADX".into(),
            description: "Average Directional Index".into(),
            scale: separate,
            outputs: vec![out_line("value", "ADX")],
            params: vec![int_param("period", 14, 2.0, 500.0)],
            min_bars: 28,
        },
        IndicatorMeta {
            code: "cci".into(),
            name: "CCI".into(),
            description: "Commodity Channel Index".into(),
            scale: separate,
            outputs: vec![out_line("value", "CCI")],
            params: vec![int_param("period", 20, 2.0, 500.0)],
            min_bars: 20,
        },
        IndicatorMeta {
            code: "mfi".into(),
            name: "MFI".into(),
            description: "Money Flow Index".into(),
            scale: separate,
            outputs: vec![out_line("value", "MFI")],
            params: vec![int_param("period", 14, 2.0, 500.0)],
            min_bars: 15,
        },
        IndicatorMeta {
            code: "obv".into(),
            name: "OBV".into(),
            description: "On Balance Volume".into(),
            scale: separate,
            outputs: vec![out_line("value", "OBV")],
            params: vec![],
            min_bars: 1,
        },
        IndicatorMeta {
            code: "stoch".into(),
            name: "Stochastic".into(),
            description: "Slow Stochastic Oscillator (%K, %D)".into(),
            scale: separate,
            outputs: vec![out_line("k", "%K"), out_line("d", "%D")],
            params: vec![
                int_param("k_period", 14, 2.0, 500.0),
                int_param("k_slow_period", 3, 1.0, 100.0),
                int_param("d_period", 3, 1.0, 100.0),
            ],
            min_bars: 18,
        },
        IndicatorMeta {
            code: "willr".into(),
            name: "Williams %R".into(),
            description: "Williams Percent Range".into(),
            scale: separate,
            outputs: vec![out_line("value", "%R")],
            params: vec![int_param("period", 14, 2.0, 500.0)],
            min_bars: 14,
        },
        IndicatorMeta {
            code: "aroon".into(),
            name: "Aroon".into(),
            description: "Aroon Up and Aroon Down".into(),
            scale: separate,
            outputs: vec![out_line("up", "Up"), out_line("down", "Down")],
            params: vec![int_param("period", 14, 2.0, 500.0)],
            min_bars: 15,
        },
        IndicatorMeta {
            code: "roc".into(),
            name: "ROC".into(),
            description: "Rate of Change (%)".into(),
            scale: separate,
            outputs: vec![out_line("value", "ROC")],
            params: vec![int_param("period", 10, 1.0, 500.0), source_param()],
            min_bars: 11,
        },
        IndicatorMeta {
            code: "mom".into(),
            name: "Momentum".into(),
            description: "Price Momentum".into(),
            scale: separate,
            outputs: vec![out_line("value", "MOM")],
            params: vec![int_param("period", 10, 1.0, 500.0), source_param()],
            min_bars: 11,
        },
    ]
}

pub fn compute_builtin(
    code: &str,
    bars: &Bars,
    params: &HashMap<String, ParamValue>,
) -> Result<Vec<Series>, IndicatorError> {
    let len = validate_bars(bars)?;
    let normalized = code.trim().to_ascii_lowercase();
    let code = match normalized.as_str() {
        "session_vwap" => "vwap",
        "bollinger" => "bbands",
        "stochastic" => "stoch",
        "williams_r" => "willr",
        "smma" => "rma",
        other => other,
    };

    if len == 0 {
        let meta = list_builtin()
            .into_iter()
            .find(|m| m.code == code)
            .ok_or_else(|| IndicatorError::UnknownIndicator(code.into()))?;
        return Ok(meta
            .outputs
            .into_iter()
            .map(|o| series_or_nan(&o.key, true, vec![]))
            .collect());
    }

    match code {
        "sma" => {
            let period = param_usize(params, "period", 20, 2, 1000)?;
            let src = param_source(bars, params)?;
            let mut out = zero_vec(len);
            let ok = run_kand(ohlcv::sma::sma(src, period, &mut out))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "ema" => {
            let period = param_usize(params, "period", 20, 2, 1000)?;
            let src = param_source(bars, params)?;
            let mut out = zero_vec(len);
            let ok = run_kand(ohlcv::ema::ema(src, period, None, &mut out))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "wma" => {
            let period = param_usize(params, "period", 20, 2, 1000)?;
            let src = param_source(bars, params)?;
            let mut out = zero_vec(len);
            let ok = run_kand(ohlcv::wma::wma(src, period, &mut out))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "rma" => {
            let period = param_usize(params, "period", 14, 2, 1000)?;
            let src = param_source(bars, params)?;
            let mut out = zero_vec(len);
            let ok = run_kand(ohlcv::rma::rma(src, period, &mut out))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "dema" => {
            let period = param_usize(params, "period", 20, 2, 1000)?;
            let src = param_source(bars, params)?;
            let mut out = zero_vec(len);
            let mut ema1 = zero_vec(len);
            let mut ema2 = zero_vec(len);
            let ok = run_kand(ohlcv::dema::dema(
                src, period, &mut out, &mut ema1, &mut ema2,
            ))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "tema" => {
            let period = param_usize(params, "period", 20, 2, 1000)?;
            let src = param_source(bars, params)?;
            let mut out = zero_vec(len);
            let mut ema1 = zero_vec(len);
            let mut ema2 = zero_vec(len);
            let mut ema3 = zero_vec(len);
            let ok = run_kand(ohlcv::tema::tema(
                src, period, &mut out, &mut ema1, &mut ema2, &mut ema3,
            ))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "vwap" => Ok(vec![series_or_nan("value", true, compute_vwap(bars, len)?)]),
        "bbands" => {
            let period = param_usize(params, "period", 20, 2, 1000)?;
            let dev_up = param_f64(params, "dev_up", 2.0, 0.1, 10.0)?;
            let dev_down = param_f64(params, "dev_down", dev_up, 0.1, 10.0)?;
            let src = param_source(bars, params)?;
            let mut upper = zero_vec(len);
            let mut middle = zero_vec(len);
            let mut lower = zero_vec(len);
            let mut sma_buf = zero_vec(len);
            let mut var_buf = zero_vec(len);
            let mut sum_buf = zero_vec(len);
            let mut sum_sq_buf = zero_vec(len);
            let ok = run_kand(ohlcv::bbands::bbands(
                src,
                period,
                dev_up,
                dev_down,
                &mut upper,
                &mut middle,
                &mut lower,
                &mut sma_buf,
                &mut var_buf,
                &mut sum_buf,
                &mut sum_sq_buf,
            ))?;
            Ok(vec![
                series_or_nan("upper", ok, upper),
                series_or_nan("middle", ok, middle),
                series_or_nan("lower", ok, lower),
            ])
        }
        "donchian" => {
            let period = param_usize(params, "period", 20, 2, 1000)?;
            let mut upper = zero_vec(len);
            let mut lower = zero_vec(len);
            let ok_u = run_kand(stats::max::max(&bars.high, period, &mut upper))?;
            let ok_l = run_kand(stats::min::min(&bars.low, period, &mut lower))?;
            let ok = ok_u && ok_l;
            let middle: Vec<f64> = upper
                .iter()
                .zip(lower.iter())
                .map(|(u, l)| (u + l) * 0.5)
                .collect();
            Ok(vec![
                series_or_nan("upper", ok, upper),
                series_or_nan("middle", ok, middle),
                series_or_nan("lower", ok, lower),
            ])
        }
        "sar" => {
            let acc = param_f64(params, "acceleration", 0.02, 0.001, 1.0)?;
            let max = param_f64(params, "maximum", 0.2, 0.01, 2.0)?;
            let mut out = zero_vec(len);
            let mut is_long = vec![false; len];
            let mut af = zero_vec(len);
            let mut ep = zero_vec(len);
            let ok = run_kand(ohlcv::sar::sar(
                &bars.high,
                &bars.low,
                acc,
                max,
                &mut out,
                &mut is_long,
                &mut af,
                &mut ep,
            ))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "supertrend" => {
            let period = param_usize(params, "period", 10, 2, 500)?;
            let mult = param_f64(params, "multiplier", 3.0, 0.1, 20.0)?;
            let mut trend_i = vec![0i64; len];
            let mut out = zero_vec(len);
            let mut atr_buf = zero_vec(len);
            let mut upper = zero_vec(len);
            let mut lower = zero_vec(len);
            let ok = run_kand(ohlcv::supertrend::supertrend(
                &bars.high,
                &bars.low,
                &bars.close,
                period,
                mult,
                &mut trend_i,
                &mut out,
                &mut atr_buf,
                &mut upper,
                &mut lower,
            ))?;
            let trend = out
                .iter()
                .zip(trend_i.iter())
                .map(|(v, &t)| if v.is_nan() { f64::NAN } else { t as f64 })
                .collect();
            Ok(vec![
                series_or_nan("value", ok, out),
                series_or_nan("trend", ok, trend),
            ])
        }
        "rsi" => {
            let period = param_usize(params, "period", 14, 2, 500)?;
            let src = param_source(bars, params)?;
            let mut out = zero_vec(len);
            let mut avg_gain = zero_vec(len);
            let mut avg_loss = zero_vec(len);
            let ok = run_kand(ohlcv::rsi::rsi(
                src,
                period,
                &mut out,
                &mut avg_gain,
                &mut avg_loss,
            ))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "macd" => {
            let fast = param_usize(params, "fast_period", 12, 2, 500)?;
            let slow = param_usize(params, "slow_period", 26, 2, 500)?;
            let signal_p = param_usize(params, "signal_period", 9, 2, 500)?;
            if fast >= slow {
                return Err(IndicatorError::InvalidParam {
                    name: "fast_period".into(),
                    detail: "must be < slow_period".into(),
                });
            }
            let src = param_source(bars, params)?;
            let mut macd_line = zero_vec(len);
            let mut signal_line = zero_vec(len);
            let mut hist = zero_vec(len);
            let mut fast_ema = zero_vec(len);
            let mut slow_ema = zero_vec(len);
            let ok = run_kand(ohlcv::macd::macd(
                src,
                fast,
                slow,
                signal_p,
                &mut macd_line,
                &mut signal_line,
                &mut hist,
                &mut fast_ema,
                &mut slow_ema,
            ))?;
            Ok(vec![
                series_or_nan("macd", ok, macd_line),
                series_or_nan("signal", ok, signal_line),
                series_or_nan("histogram", ok, hist),
            ])
        }
        "atr" => {
            let period = param_usize(params, "period", 14, 2, 500)?;
            let mut out = zero_vec(len);
            let ok = run_kand(ohlcv::atr::atr(
                &bars.high,
                &bars.low,
                &bars.close,
                period,
                &mut out,
            ))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "adx" => {
            let period = param_usize(params, "period", 14, 2, 500)?;
            let mut out = zero_vec(len);
            let mut plus_dm = zero_vec(len);
            let mut minus_dm = zero_vec(len);
            let mut tr = zero_vec(len);
            let ok = run_kand(ohlcv::adx::adx(
                &bars.high,
                &bars.low,
                &bars.close,
                period,
                &mut out,
                &mut plus_dm,
                &mut minus_dm,
                &mut tr,
            ))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "cci" => {
            let period = param_usize(params, "period", 20, 2, 500)?;
            let mut out = zero_vec(len);
            let mut tp = zero_vec(len);
            let mut tp_sma = zero_vec(len);
            let mut mean_dev = zero_vec(len);
            let ok = run_kand(ohlcv::cci::cci(
                &bars.high,
                &bars.low,
                &bars.close,
                period,
                &mut out,
                &mut tp,
                &mut tp_sma,
                &mut mean_dev,
            ))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "mfi" => {
            let period = param_usize(params, "period", 14, 2, 500)?;
            let mut out = zero_vec(len);
            let mut tp = zero_vec(len);
            let mut mf = zero_vec(len);
            let mut pos = zero_vec(len);
            let mut neg = zero_vec(len);
            let ok = run_kand(ohlcv::mfi::mfi(
                &bars.high,
                &bars.low,
                &bars.close,
                &bars.volume,
                period,
                &mut out,
                &mut tp,
                &mut mf,
                &mut pos,
                &mut neg,
            ))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "obv" => {
            let mut out = zero_vec(len);
            let ok = run_kand(ohlcv::obv::obv(&bars.close, &bars.volume, &mut out))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "stoch" => {
            let k_period = param_usize(params, "k_period", 14, 2, 500)?;
            let k_slow = param_usize(params, "k_slow_period", 3, 1, 100)?;
            let d_period = param_usize(params, "d_period", 3, 1, 100)?;
            let mut fast_k = zero_vec(len);
            let mut k = zero_vec(len);
            let mut d = zero_vec(len);
            let ok = run_kand(ohlcv::stoch::stoch(
                &bars.high,
                &bars.low,
                &bars.close,
                k_period,
                k_slow,
                d_period,
                &mut fast_k,
                &mut k,
                &mut d,
            ))?;
            Ok(vec![series_or_nan("k", ok, k), series_or_nan("d", ok, d)])
        }
        "willr" => {
            let period = param_usize(params, "period", 14, 2, 500)?;
            let mut out = zero_vec(len);
            let mut hh = zero_vec(len);
            let mut ll = zero_vec(len);
            let ok = run_kand(ohlcv::willr::willr(
                &bars.high,
                &bars.low,
                &bars.close,
                period,
                &mut out,
                &mut hh,
                &mut ll,
            ))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "aroon" => {
            let period = param_usize(params, "period", 14, 2, 500)?;
            let mut up = zero_vec(len);
            let mut down = zero_vec(len);
            let mut prev_high = zero_vec(len);
            let mut prev_low = zero_vec(len);
            let mut days_high = vec![0usize; len];
            let mut days_low = vec![0usize; len];
            let ok = run_kand(ohlcv::aroon::aroon(
                &bars.high,
                &bars.low,
                period,
                &mut up,
                &mut down,
                &mut prev_high,
                &mut prev_low,
                &mut days_high,
                &mut days_low,
            ))?;
            Ok(vec![
                series_or_nan("up", ok, up),
                series_or_nan("down", ok, down),
            ])
        }
        "roc" => {
            let period = param_usize(params, "period", 10, 1, 500)?;
            let src = param_source(bars, params)?;
            let mut out = zero_vec(len);
            let ok = run_kand(ohlcv::roc::roc(src, period, &mut out))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        "mom" => {
            let period = param_usize(params, "period", 10, 1, 500)?;
            let src = param_source(bars, params)?;
            let mut out = zero_vec(len);
            let ok = run_kand(ohlcv::mom::mom(src, period, &mut out))?;
            Ok(vec![series_or_nan("value", ok, out)])
        }
        _ => Err(IndicatorError::UnknownIndicator(code.into())),
    }
}
