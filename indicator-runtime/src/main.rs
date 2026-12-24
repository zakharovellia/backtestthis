mod builtin;
mod luau;
mod pb;
mod service;
#[cfg(test)]
mod tests;

use std::net::SocketAddr;
use std::time::Duration;

use tonic::transport::Server;
use tracing::info;

use crate::luau::SandboxLimits;
use crate::pb::indicator_service_server::IndicatorServiceServer;
use crate::service::{BuildInfo, IndicatorRpc};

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

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    tracing_subscriber::fmt()
        .with_env_filter(env_or("RUST_LOG", "info"))
        .init();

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

    info!(%addr, max_msg_bytes, "indicator-runtime gRPC server listening");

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
    info!("indicator-runtime shutting down");
}
