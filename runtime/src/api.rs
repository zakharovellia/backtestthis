use crate::artifacts::ArtifactResolver;
use crate::engine::{
    compute_series_blocking, evaluate_live_blocking, run_smoke_blocking, LiveRequest,
    SeriesRequest, SmokeRequest,
};
use crate::indicators::{native_catalog_entry, NATIVE_CODES};
use crate::lua_engine::inspect_module;
use axum::extract::State;
use axum::http::StatusCode;
use axum::response::{IntoResponse, Response};
use axum::routing::{get, post};
use axum::{Json, Router};
use serde::Deserialize;
use serde_json::{json, Value};
use sqlx::{PgPool, Row};
use std::collections::HashMap;
use tokio::runtime::Handle;

pub const SDK_SOURCE: &str = include_str!("../sdk/sdk.d.luau");

#[derive(Clone)]
pub struct AppState {
    pub pool: PgPool,
    pub redis_url: String,
    pub handle: Handle,
}

pub struct ApiError {
    status: StatusCode,
    detail: String,
}

impl ApiError {
    fn bad(detail: impl Into<String>) -> Self {
        Self {
            status: StatusCode::BAD_REQUEST,
            detail: detail.into(),
        }
    }
    fn internal(detail: impl Into<String>) -> Self {
        Self {
            status: StatusCode::INTERNAL_SERVER_ERROR,
            detail: detail.into(),
        }
    }
}

impl IntoResponse for ApiError {
    fn into_response(self) -> Response {
        (self.status, Json(json!({"detail": self.detail}))).into_response()
    }
}

pub fn router(state: AppState) -> Router {
    Router::new()
        .route("/health", get(health))
        .route("/internal/v1/catalog", get(catalog))
        .route("/internal/v1/indicators/compute", post(compute_series))
        .route("/internal/v1/artifacts/inspect", post(inspect_artifact))
        .route("/internal/v1/artifacts/smoke", post(smoke_artifact))
        .route("/internal/v1/live/on_bar", post(live_on_bar))
        .route("/internal/v1/live/evaluate", post(live_on_bar))
        .with_state(state)
}

async fn health(State(state): State<AppState>) -> Result<Json<Value>, ApiError> {
    sqlx::query("SELECT 1")
        .execute(&state.pool)
        .await
        .map_err(|e| ApiError {
            status: StatusCode::SERVICE_UNAVAILABLE,
            detail: format!("postgres: {e}"),
        })?;
    static STARTED_AT: std::sync::OnceLock<String> = std::sync::OnceLock::new();
    let started_at = STARTED_AT
        .get_or_init(|| chrono::Utc::now().to_rfc3339_opts(chrono::SecondsFormat::Secs, true));
    let version = option_env!("APP_VERSION")
        .filter(|s| !s.is_empty())
        .unwrap_or("dev");
    let commit = option_env!("APP_COMMIT").unwrap_or("");
    let built_at = option_env!("APP_BUILT_AT").unwrap_or("");
    Ok(Json(json!({
        "status": "healthy",
        "version": version,
        "commit": commit,
        "built_at": built_at,
        "started_at": started_at,
    })))
}

async fn catalog(State(state): State<AppState>) -> Result<Json<Value>, ApiError> {
    let system: Vec<Value> = NATIVE_CODES
        .iter()
        .filter_map(|code| native_catalog_entry(code))
        .collect();
    let rows = sqlx::query(
        r#"SELECT i.code, i.name, i.description, i.is_public, iv.version_hash,
                  iv.scale, iv.output_type, iv.outputs, iv.params_schema, iv.min_bars
           FROM backtestthis.indicators i
           JOIN backtestthis.indicator_versions iv ON iv.version_hash = i.active_version_hash
           ORDER BY i.code"#,
    )
    .fetch_all(&state.pool)
    .await
    .unwrap_or_default();
    let user: Vec<Value> = rows
        .into_iter()
        .filter_map(|r| {
            let code: String = r.get("code");
            let name: String = r.get("name");
            let description: String = r.get("description");
            let is_public: bool = r.get("is_public");
            let version_hash: String = r.get("version_hash");
            let scale: String = r.get("scale");
            let output_type: String = r.get("output_type");
            let outputs: Value = r.get("outputs");
            let params_schema: Value = r.get("params_schema");
            let min_bars: i32 = r.get("min_bars");
            Some(json!({
                "code": code, "kind": "user", "name": name, "description": description,
                "is_public": is_public, "version": version_hash, "scale": scale,
                "output_type": output_type, "outputs": outputs, "parameters": params_schema,
                "min_bars": min_bars,
            }))
        })
        .collect();
    Ok(Json(json!({
        "system_indicators": system,
        "user_indicators": user,
        "sdk": SDK_SOURCE,
    })))
}

async fn compute_series(
    State(state): State<AppState>,
    Json(req): Json<SeriesRequest>,
) -> Result<Json<Value>, ApiError> {
    let pool = state.pool.clone();
    let redis_url = state.redis_url.clone();
    let handle = state.handle.clone();
    let resolver = ArtifactResolver::new(
        Some(state.pool.clone()),
        Some(handle.clone()),
        HashMap::new(),
    );
    let result = tokio::task::spawn_blocking(move || {
        compute_series_blocking(&handle, &pool, &redis_url, resolver, &req)
    })
    .await
    .map_err(|e| ApiError::internal(format!("join: {e}")))?;
    match result {
        Ok(v) => Ok(Json(v)),
        Err(e) => Err(ApiError::bad(e)),
    }
}

#[derive(Deserialize)]
struct InspectRequest {
    source: String,
    #[serde(default)]
    drafts: HashMap<String, String>,
    #[serde(default)]
    kind: Option<String>,
}

async fn inspect_artifact(
    State(state): State<AppState>,
    Json(req): Json<InspectRequest>,
) -> Json<Value> {
    let handle = state.handle.clone();
    let resolver =
        ArtifactResolver::new(Some(state.pool.clone()), Some(handle.clone()), req.drafts);
    let is_indicator = req.kind.as_deref() == Some("indicator");
    let result = tokio::task::spawn_blocking(move || {
        inspect_module(
            &req.source,
            resolver,
            crate::engine::STRATEGY_BASE_TIMEFRAME,
            is_indicator,
        )
    })
    .await
    .unwrap_or_else(|e| Err(format!("join: {e}")));
    match result {
        Ok(v) => Json(v),
        Err(e) => Json(json!({"ok": false, "error": e})),
    }
}

async fn smoke_artifact(
    State(state): State<AppState>,
    Json(req): Json<SmokeRequest>,
) -> Json<Value> {
    let pool = state.pool.clone();
    let handle = state.handle.clone();
    let resolver = ArtifactResolver::new(
        Some(state.pool.clone()),
        Some(handle.clone()),
        req.drafts.clone(),
    );
    let result =
        tokio::task::spawn_blocking(move || run_smoke_blocking(&handle, &pool, resolver, &req))
            .await
            .unwrap_or_else(|e| json!({"ok": false, "error": format!("join: {e}")}));
    Json(result)
}

async fn live_on_bar(
    State(state): State<AppState>,
    Json(req): Json<LiveRequest>,
) -> Result<Json<Value>, ApiError> {
    let source = match req.source.clone() {
        Some(s) if !s.is_empty() => s,
        _ => crate::db::load_strategy_source(&state.pool, &req.version_hash)
            .await
            .map_err(ApiError::bad)?,
    };
    let pool = state.pool.clone();
    let redis_url = state.redis_url.clone();
    let handle = state.handle.clone();
    let resolver = ArtifactResolver::new(
        Some(state.pool.clone()),
        Some(handle.clone()),
        HashMap::new(),
    );
    let req_clone = req.clone();
    let result = tokio::task::spawn_blocking(move || {
        evaluate_live_blocking(&handle, &pool, &redis_url, resolver, &source, &req_clone)
    })
    .await
    .map_err(|e| ApiError::internal(format!("join: {e}")))?;
    match result {
        Ok(v) => Ok(Json(v)),
        Err(e) => Err(ApiError::bad(e)),
    }
}
