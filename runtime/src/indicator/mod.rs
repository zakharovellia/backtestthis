//! Indicator computation engine (in-process for backtest & live) and gRPC server
//! (`runtime indicator`, serving Go backend chart & validation requests on :50051).

pub mod builtin;
pub mod luau;
pub mod pb;
pub mod service;

use std::collections::HashMap;
use std::net::SocketAddr;
use std::time::Duration;

use serde_json::Value;
use thiserror::Error;
use tonic::transport::Server;
use tracing::info;

use crate::calendar::{session_start_indices, Bar};
use crate::indicator::builtin::compute_builtin;
use crate::indicator::luau::{compute_custom, SandboxLimits};
use crate::indicator::pb::indicator_service_server::IndicatorServiceServer;
use crate::indicator::service::{BuildInfo, IndicatorRpc};

#[derive(Debug, Error)]
pub enum IndicatorEngineError {
    #[error("indicator '{id}' failed: {detail}")]
    IndicatorFailed { id: String, detail: String },
    #[error("indicator task failed: {0}")]
    Task(String),
}

#[derive(Clone, Debug)]
pub struct IndicatorSpec {
    pub alias: String,
    pub code: String,
    pub timeframe: String,
    pub params: HashMap<String, Value>,
    pub custom_source: Option<String>,
}

#[derive(Clone, Debug)]
pub struct IndicatorSeries {
    pub outputs: Vec<(String, Vec<f64>)>,
    pub drawings: Vec<pb::Drawing>,
}

#[derive(Clone, Debug)]
pub enum IndValue {
    Scalar(f64),
    Multi(Vec<(String, f64)>),
}

/// Direct in-process indicator engine (no gRPC/network overhead for backtest & live).
#[derive(Clone, Debug)]
pub struct IndicatorEngine {
    limits: SandboxLimits,
}

impl Default for IndicatorEngine {
    fn default() -> Self {
        Self::new(SandboxLimits::default())
    }
}

impl IndicatorEngine {
    pub fn new(limits: SandboxLimits) -> Self {
        Self { limits }
    }

    pub fn from_env() -> Self {
        let memory_mb = std::env::var("LUAU_MEMORY_MB")
            .ok()
            .and_then(|v| v.parse::<usize>().ok())
            .unwrap_or(16);
        let timeout_ms = std::env::var("LUAU_TIMEOUT_MS")
            .ok()
            .and_then(|v| v.parse::<u64>().ok())
            .unwrap_or(10_000);
        Self::new(SandboxLimits {
            memory_bytes: memory_mb * 1024 * 1024,
            timeout: Duration::from_millis(timeout_ms),
        })
    }

    /// Computes full series + drawings for every indicator in `specs` on `bars`.
    pub async fn compute(
        &self,
        bars: &[Bar],
        specs: &[IndicatorSpec],
    ) -> Result<HashMap<String, IndicatorSeries>, IndicatorEngineError> {
        if specs.is_empty() {
            return Ok(HashMap::new());
        }
        let pb_bars = bars_to_pb(bars);
        let specs_owned = specs.to_vec();
        let limits = self.limits.clone();

        tokio::task::spawn_blocking(move || compute_sync(&pb_bars, &specs_owned, &limits))
            .await
            .map_err(|e| IndicatorEngineError::Task(e.to_string()))?
    }

    /// Computes indicators on `bars` and returns each indicator's **last** bar value.
    pub async fn compute_latest(
        &self,
        bars: &[Bar],
        specs: &[IndicatorSpec],
    ) -> Result<Vec<(String, IndValue)>, IndicatorEngineError> {
        if specs.is_empty() || bars.is_empty() {
            return Ok(Vec::new());
        }
        let last_idx = bars.len() - 1;
        let map = self.compute(bars, specs).await?;
        let mut out = Vec::with_capacity(map.len());
        for (alias, ser) in map {
            let val = if ser.outputs.len() == 1 {
                let v = ser.outputs[0].1.get(last_idx).copied().unwrap_or(f64::NAN);
                IndValue::Scalar(v)
            } else {
                let items = ser
                    .outputs
                    .into_iter()
                    .map(|(k, vs)| (k, vs.get(last_idx).copied().unwrap_or(f64::NAN)))
                    .collect();
                IndValue::Multi(items)
            };
            out.push((alias, val));
        }
        Ok(out)
    }
}

fn bars_to_pb(bars: &[Bar]) -> pb::Bars {
    pb::Bars {
        ts_ms: bars.iter().map(|b| b.ts_ms).collect(),
        open: bars.iter().map(|b| b.open).collect(),
        high: bars.iter().map(|b| b.high).collect(),
        low: bars.iter().map(|b| b.low).collect(),
        close: bars.iter().map(|b| b.close).collect(),
        volume: bars.iter().map(|b| b.volume).collect(),
        session_starts: session_start_indices(bars),
    }
}

fn compute_sync(
    pb_bars: &pb::Bars,
    specs: &[IndicatorSpec],
    limits: &SandboxLimits,
) -> Result<HashMap<String, IndicatorSeries>, IndicatorEngineError> {
    let mut out = HashMap::with_capacity(specs.len());
    for spec in specs {
        let params: HashMap<String, pb::ParamValue> = spec
            .params
            .iter()
            .filter_map(|(k, v)| json_to_param(v).map(|pv| (k.clone(), pv)))
            .collect();
        match &spec.custom_source {
            Some(src) => {
                let res =
                    compute_custom(&spec.code, src, pb_bars, &params, limits).map_err(|err| {
                        IndicatorEngineError::IndicatorFailed {
                            id: spec.alias.clone(),
                            detail: err.to_string(),
                        }
                    })?;
                let outputs = res.outputs.into_iter().map(|s| (s.key, s.values)).collect();
                out.insert(
                    spec.alias.clone(),
                    IndicatorSeries {
                        outputs,
                        drawings: res.drawings,
                    },
                );
            }
            None => {
                let series = compute_builtin(&spec.code, pb_bars, &params).map_err(|err| {
                    IndicatorEngineError::IndicatorFailed {
                        id: spec.alias.clone(),
                        detail: err.to_string(),
                    }
                })?;
                let outputs = series.into_iter().map(|s| (s.key, s.values)).collect();
                out.insert(
                    spec.alias.clone(),
                    IndicatorSeries {
                        outputs,
                        drawings: Vec::new(),
                    },
                );
            }
        }
    }
    Ok(out)
}

fn json_to_param(v: &Value) -> Option<pb::ParamValue> {
    let kind = match v {
        Value::Bool(b) => pb::param_value::Kind::BoolValue(*b),
        Value::Number(n) => {
            if let Some(i) = n.as_i64() {
                pb::param_value::Kind::IntValue(i)
            } else {
                pb::param_value::Kind::FloatValue(n.as_f64()?)
            }
        }
        Value::String(s) => pb::param_value::Kind::StringValue(s.clone()),
        _ => return None,
    };
    Some(pb::ParamValue { kind: Some(kind) })
}

fn env_or(key: &str, default: &str) -> String {
    std::env::var(key)
        .ok()
        .filter(|v| !v.trim().is_empty())
        .unwrap_or_else(|| default.into())
}

fn env_u64(key: &str, default: u64) -> u64 {
    std::env::var(key)
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(default)
}

/// Entry point for `runtime indicator` (gRPC server on :50051 for Go backend).
pub async fn run_server() -> Result<(), Box<dyn std::error::Error>> {
    let addr: SocketAddr = env_or("GRPC_ADDR", "0.0.0.0:50051").parse()?;
    let max_msg_bytes = (env_u64("MAX_MSG_MB", 64) as usize) * 1024 * 1024;
    let limits = SandboxLimits {
        memory_bytes: (env_u64("LUAU_MEMORY_MB", 16) as usize) * 1024 * 1024,
        timeout: Duration::from_millis(env_u64("LUAU_TIMEOUT_MS", 10_000)),
    };

    let build = BuildInfo {
        version: option_env!("APP_VERSION").unwrap_or("dev").into(),
        commit: option_env!("APP_COMMIT").unwrap_or("").into(),
        built_at: option_env!("APP_BUILT_AT").unwrap_or("").into(),
    };

    let (health_reporter, health_service) = tonic_health::server::health_reporter();
    health_reporter
        .set_serving::<IndicatorServiceServer<IndicatorRpc>>()
        .await;

    let rpc = IndicatorRpc::new(build, limits);
    let svc = IndicatorServiceServer::new(rpc)
        .max_decoding_message_size(max_msg_bytes)
        .max_encoding_message_size(max_msg_bytes);

    info!(%addr, max_msg_bytes, "runtime indicator gRPC server listening");

    Server::builder()
        .add_service(health_service)
        .add_service(svc)
        .serve_with_shutdown(addr, shutdown_signal())
        .await?;

    Ok(())
}

async fn shutdown_signal() {
    let ctrl_c = async {
        let _ = tokio::signal::ctrl_c().await;
    };
    #[cfg(unix)]
    let terminate = async {
        if let Ok(mut sig) =
            tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
        {
            sig.recv().await;
        }
    };
    #[cfg(not(unix))]
    let terminate = std::future::pending::<()>();

    tokio::select! {
        _ = ctrl_c => {},
        _ = terminate => {},
    }
    info!("runtime indicator shutting down");
}
