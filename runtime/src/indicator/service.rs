use tonic::{Request, Response, Status};

use crate::indicator::builtin::{compute_builtin, list_builtin};
use crate::indicator::luau::{compute_custom, validate_custom, SandboxLimits};
use crate::indicator::pb::indicator_request::Source;
use crate::indicator::pb::indicator_service_server::IndicatorService;
use crate::indicator::pb::{
    validate_bars, ComputeRequest, ComputeResponse, HealthRequest, HealthResponse, IndicatorError,
    IndicatorResult, ListBuiltinRequest, ListBuiltinResponse, ValidateCustomRequest,
    ValidateCustomResponse,
};

#[derive(Clone, Debug)]
pub struct BuildInfo {
    pub version: String,
    pub commit: String,
    pub built_at: String,
}

#[derive(Clone, Debug)]
pub struct IndicatorRpc {
    pub build: BuildInfo,
    pub limits: SandboxLimits,
}

impl IndicatorRpc {
    pub fn new(build: BuildInfo, limits: SandboxLimits) -> Self {
        Self { build, limits }
    }
}

#[tonic::async_trait]
impl IndicatorService for IndicatorRpc {
    async fn health(
        &self,
        _request: Request<HealthRequest>,
    ) -> Result<Response<HealthResponse>, Status> {
        Ok(Response::new(HealthResponse {
            status: "ok".into(),
            version: self.build.version.clone(),
            commit: self.build.commit.clone(),
            built_at: self.build.built_at.clone(),
        }))
    }

    async fn list_builtin(
        &self,
        _request: Request<ListBuiltinRequest>,
    ) -> Result<Response<ListBuiltinResponse>, Status> {
        Ok(Response::new(ListBuiltinResponse {
            indicators: list_builtin(),
        }))
    }

    async fn compute(
        &self,
        request: Request<ComputeRequest>,
    ) -> Result<Response<ComputeResponse>, Status> {
        let req = request.into_inner();
        let bars = req.bars.unwrap_or_default();
        if let Err(err) = validate_bars(&bars) {
            return Err(Status::invalid_argument(err.to_string()));
        }

        let limits = self.limits.clone();
        let specs = req.indicators;

        let results = tokio::task::spawn_blocking(move || {
            specs
                .into_iter()
                .map(|spec| {
                    let id = spec.id;
                    match spec.source {
                        Some(Source::BuiltinCode(code)) => {
                            match compute_builtin(&code, &bars, &spec.params) {
                                Ok(outputs) => IndicatorResult {
                                    id,
                                    code,
                                    outputs,
                                    drawings: vec![],
                                    error: String::new(),
                                },
                                Err(err) => IndicatorResult {
                                    id,
                                    code,
                                    outputs: vec![],
                                    drawings: vec![],
                                    error: err.to_string(),
                                },
                            }
                        }
                        Some(Source::Custom(custom)) => {
                            match compute_custom(
                                &custom.code,
                                &custom.luau_source,
                                &bars,
                                &spec.params,
                                &limits,
                            ) {
                                Ok(out) => IndicatorResult {
                                    id,
                                    code: custom.code,
                                    outputs: out.outputs,
                                    drawings: out.drawings,
                                    error: String::new(),
                                },
                                Err(err) => IndicatorResult {
                                    id,
                                    code: custom.code,
                                    outputs: vec![],
                                    drawings: vec![],
                                    error: err.to_string(),
                                },
                            }
                        }
                        None => IndicatorResult {
                            id,
                            code: String::new(),
                            outputs: vec![],
                            drawings: vec![],
                            error: IndicatorError::UnknownIndicator("missing source".into())
                                .to_string(),
                        },
                    }
                })
                .collect::<Vec<_>>()
        })
        .await
        .map_err(|e| Status::internal(format!("compute task failed: {e}")))?;

        Ok(Response::new(ComputeResponse { results }))
    }

    async fn validate_custom(
        &self,
        request: Request<ValidateCustomRequest>,
    ) -> Result<Response<ValidateCustomResponse>, Status> {
        let req = request.into_inner();
        let limits = self.limits.clone();

        let resp = tokio::task::spawn_blocking(move || {
            match validate_custom(
                &req.code,
                &req.luau_source,
                &req.params,
                req.sample_bars.as_ref(),
                &limits,
            ) {
                Ok((meta, output_count, drawing_count)) => ValidateCustomResponse {
                    ok: true,
                    error: String::new(),
                    meta: Some(meta),
                    output_count: output_count as u32,
                    drawing_count: drawing_count as u32,
                },
                Err(err) => ValidateCustomResponse {
                    ok: false,
                    error: err.to_string(),
                    meta: None,
                    output_count: 0,
                    drawing_count: 0,
                },
            }
        })
        .await
        .map_err(|e| Status::internal(format!("validate task failed: {e}")))?;

        Ok(Response::new(resp))
    }
}
