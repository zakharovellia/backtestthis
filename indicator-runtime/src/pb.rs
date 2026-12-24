use std::collections::HashMap;
use thiserror::Error;

pub mod indicators_v1 {
    tonic::include_proto!("backtestthis.indicators.v1");
}

pub use indicators_v1::*;

#[derive(Debug, Error)]
pub enum IndicatorError {
    #[error("unknown built-in indicator: {0}")]
    UnknownIndicator(String),
    #[error("invalid bars: {0}")]
    InvalidBars(String),
    #[error("invalid parameter '{name}': {detail}")]
    InvalidParam { name: String, detail: String },
    #[error("kand error: {0}")]
    Kand(String),
    #[error("luau error: {0}")]
    Luau(String),
}

pub fn validate_bars(bars: &Bars) -> Result<usize, IndicatorError> {
    let n = bars.ts_ms.len();
    if bars.open.len() != n
        || bars.high.len() != n
        || bars.low.len() != n
        || bars.close.len() != n
        || bars.volume.len() != n
    {
        return Err(IndicatorError::InvalidBars(
            "all OHLCV columns must have identical length".into(),
        ));
    }
    Ok(n)
}

pub fn param_usize(
    params: &HashMap<String, ParamValue>,
    name: &str,
    default: usize,
    min: usize,
    max: usize,
) -> Result<usize, IndicatorError> {
    let value = match params.get(name).and_then(|v| v.kind.as_ref()) {
        None => default,
        Some(param_value::Kind::IntValue(v)) => {
            if *v < 0 {
                return Err(IndicatorError::InvalidParam {
                    name: name.into(),
                    detail: format!("must be >= {min}"),
                });
            }
            *v as usize
        }
        Some(param_value::Kind::FloatValue(v)) => {
            if !v.is_finite() || *v < 0.0 {
                return Err(IndicatorError::InvalidParam {
                    name: name.into(),
                    detail: format!("must be >= {min}"),
                });
            }
            v.round() as usize
        }
        _ => {
            return Err(IndicatorError::InvalidParam {
                name: name.into(),
                detail: "expected integer".into(),
            })
        }
    };
    if value < min || value > max {
        return Err(IndicatorError::InvalidParam {
            name: name.into(),
            detail: format!("must be in [{min}, {max}], got {value}"),
        });
    }
    Ok(value)
}

pub fn param_f64(
    params: &HashMap<String, ParamValue>,
    name: &str,
    default: f64,
    min: f64,
    max: f64,
) -> Result<f64, IndicatorError> {
    let value = match params.get(name).and_then(|v| v.kind.as_ref()) {
        None => default,
        Some(param_value::Kind::FloatValue(v)) => *v,
        Some(param_value::Kind::IntValue(v)) => *v as f64,
        _ => {
            return Err(IndicatorError::InvalidParam {
                name: name.into(),
                detail: "expected number".into(),
            })
        }
    };
    if !value.is_finite() || value < min || value > max {
        return Err(IndicatorError::InvalidParam {
            name: name.into(),
            detail: format!("must be in [{min}, {max}], got {value}"),
        });
    }
    Ok(value)
}

pub fn param_source<'a>(
    bars: &'a Bars,
    params: &HashMap<String, ParamValue>,
) -> Result<&'a [f64], IndicatorError> {
    let key = match params.get("source").and_then(|v| v.kind.as_ref()) {
        None => "close",
        Some(param_value::Kind::StringValue(s)) => s.as_str(),
        _ => {
            return Err(IndicatorError::InvalidParam {
                name: "source".into(),
                detail: "expected string (open|high|low|close)".into(),
            })
        }
    };
    match key {
        "close" => Ok(&bars.close),
        "open" => Ok(&bars.open),
        "high" => Ok(&bars.high),
        "low" => Ok(&bars.low),
        other => Err(IndicatorError::InvalidParam {
            name: "source".into(),
            detail: format!("unsupported source '{other}'"),
        }),
    }
}

pub fn int_param(name: &str, default: i64, min: f64, max: f64) -> ParamMeta {
    ParamMeta {
        name: name.into(),
        r#type: ParamType::Int as i32,
        default_value: Some(ParamValue {
            kind: Some(param_value::Kind::IntValue(default)),
        }),
        min: Some(min),
        max: Some(max),
        enum_values: vec![],
    }
}

pub fn float_param(name: &str, default: f64, min: f64, max: f64) -> ParamMeta {
    ParamMeta {
        name: name.into(),
        r#type: ParamType::Float as i32,
        default_value: Some(ParamValue {
            kind: Some(param_value::Kind::FloatValue(default)),
        }),
        min: Some(min),
        max: Some(max),
        enum_values: vec![],
    }
}

pub fn source_param() -> ParamMeta {
    ParamMeta {
        name: "source".into(),
        r#type: ParamType::String as i32,
        default_value: Some(ParamValue {
            kind: Some(param_value::Kind::StringValue("close".into())),
        }),
        min: None,
        max: None,
        enum_values: vec!["close".into(), "open".into(), "high".into(), "low".into()],
    }
}

pub fn out_line(key: &str, name: &str) -> OutputMeta {
    OutputMeta {
        key: key.into(),
        name: name.into(),
        kind: "line".into(),
    }
}

pub fn out_hist(key: &str, name: &str) -> OutputMeta {
    OutputMeta {
        key: key.into(),
        name: name.into(),
        kind: "histogram".into(),
    }
}
