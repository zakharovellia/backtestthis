use std::collections::HashMap;
use std::time::Duration;

use serde_json::Value;
use thiserror::Error;
use tonic::transport::Channel;

use crate::calendar::{session_start_indices, Bar};

pub mod pb {
    tonic::include_proto!("backtestthis.indicators.v1");
}

use pb::indicator_request::Source;
use pb::indicator_service_client::IndicatorServiceClient;

const MAX_MSG_BYTES: usize = 32 * 1024 * 1024;

#[derive(Debug, Error)]
pub enum ClientError {
    #[error("invalid indicator runtime address: {0}")]
    InvalidAddr(String),
    #[error("indicator-runtime gRPC error: {0}")]
    Grpc(String),
    #[error("indicator '{id}' failed: {detail}")]
    IndicatorFailed { id: String, detail: String },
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
pub enum IndValue {
    Scalar(f64),
    Multi(Vec<(String, f64)>),
}

#[derive(Clone)]
pub struct IndicatorClient {
    rpc: IndicatorServiceClient<Channel>,
}

impl IndicatorClient {
    pub fn connect_lazy(addr: &str) -> Result<Self, ClientError> {
        let endpoint = if addr.starts_with("http://") || addr.starts_with("https://") {
            addr.to_string()
        } else {
            format!("http://{addr}")
        };
        let channel = Channel::from_shared(endpoint)
            .map_err(|e| ClientError::InvalidAddr(e.to_string()))?
            .timeout(Duration::from_secs(15))
            .connect_lazy();
        let rpc = IndicatorServiceClient::new(channel)
            .max_decoding_message_size(MAX_MSG_BYTES)
            .max_encoding_message_size(MAX_MSG_BYTES);
        Ok(Self { rpc })
    }

    /// Computes indicators on `bars` and returns each indicator's **last** bar value.
    pub async fn compute_latest(
        &self,
        bars: &[Bar],
        specs: &[IndicatorSpec],
    ) -> Result<Vec<(String, IndValue)>, ClientError> {
        if specs.is_empty() || bars.is_empty() {
            return Ok(Vec::new());
        }
        let pb_bars = pb::Bars {
            ts_ms: bars.iter().map(|b| b.ts_ms).collect(),
            open: bars.iter().map(|b| b.open).collect(),
            high: bars.iter().map(|b| b.high).collect(),
            low: bars.iter().map(|b| b.low).collect(),
            close: bars.iter().map(|b| b.close).collect(),
            volume: bars.iter().map(|b| b.volume).collect(),
            session_starts: session_start_indices(bars),
        };

        let indicators = specs
            .iter()
            .map(|spec| {
                let params = spec
                    .params
                    .iter()
                    .filter_map(|(k, v)| json_to_param(v).map(|pv| (k.clone(), pv)))
                    .collect();
                let source = match &spec.custom_source {
                    Some(src) => Source::Custom(pb::CustomIndicator {
                        code: spec.code.clone(),
                        luau_source: src.clone(),
                    }),
                    None => Source::BuiltinCode(spec.code.clone()),
                };
                pb::IndicatorRequest {
                    id: spec.alias.clone(),
                    params,
                    source: Some(source),
                }
            })
            .collect();

        let mut rpc = self.rpc.clone();
        let resp = rpc
            .compute(pb::ComputeRequest {
                bars: Some(pb_bars),
                indicators,
            })
            .await
            .map_err(|e| ClientError::Grpc(e.to_string()))?
            .into_inner();

        let last_idx = bars.len() - 1;
        let mut out = Vec::with_capacity(resp.results.len());
        for res in resp.results {
            if !res.error.is_empty() {
                return Err(ClientError::IndicatorFailed {
                    id: res.id,
                    detail: res.error,
                });
            }
            let val = if res.outputs.len() == 1 {
                let v = res.outputs[0]
                    .values
                    .get(last_idx)
                    .copied()
                    .unwrap_or(f64::NAN);
                IndValue::Scalar(v)
            } else {
                let items = res
                    .outputs
                    .into_iter()
                    .map(|s| (s.key, s.values.get(last_idx).copied().unwrap_or(f64::NAN)))
                    .collect();
                IndValue::Multi(items)
            };
            out.push((res.id, val));
        }
        Ok(out)
    }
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
