mod calendar;
mod coordinator;
mod db;
mod quotes_parquet;
mod engine;
mod indicators;
mod strategy;
#[cfg(test)]
mod tests;

use std::net::SocketAddr;
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::Duration;

use axum::{routing::get, Json, Router};
use chrono::Utc;
use serde_json::json;
use sqlx::postgres::PgPoolOptions;
use tracing::info;

use crate::coordinator::CoordinatorConfig;
use crate::indicators::IndicatorClient;

fn env_or(key: &str, default: &str) -> String {
    std::env::var(key)
        .ok()
        .filter(|v| !v.trim().is_empty())
        .unwrap_or_else(|| default.into())
}

fn env_usize(key: &str, default: usize) -> usize {
    std::env::var(key)
        .ok()
        .and_then(|v| v.parse().ok())
        .unwrap_or(default)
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

    let database_url = std::env::var("DATABASE_URL")
        .map_err(|_| "DATABASE_URL environment variable is required")?;
    let redis_url =
        std::env::var("REDIS_URL").map_err(|_| "REDIS_URL environment variable is required")?;
    let indicator_addr = env_or("INDICATOR_RUNTIME_ADDR", "indicator-runtime:50051");
    let health_addr: SocketAddr = env_or("HEALTH_ADDR", "0.0.0.0:8093").parse()?;
    let default_threads = std::thread::available_parallelism()
        .map(|n| n.get())
        .unwrap_or(2);
    let shard_threads = env_usize("SHARD_THREADS", default_threads).max(1);
    let node_shard_id = env_usize("SHARD_ID", 0);
    let node_shard_count = env_usize("SHARD_COUNT", 1).max(1);
    let tick_timeout = Duration::from_millis(env_u64("TICK_TIMEOUT_MS", 200));

    let pool = PgPoolOptions::new()
        .max_connections(8)
        .acquire_timeout(Duration::from_secs(10))
        .connect(&database_url)
        .await?;

    let redis_client = redis::Client::open(redis_url)?;
    let ind_client = IndicatorClient::connect_lazy(&indicator_addr)?;

    let active_actors = Arc::new(AtomicUsize::new(0));
    let shutdown = Arc::new(AtomicBool::new(false));
    let started_at = Utc::now().format("%Y-%m-%dT%H:%M:%SZ").to_string();
    let version = option_env!("APP_VERSION").unwrap_or("dev").to_string();
    let commit = option_env!("APP_COMMIT").unwrap_or("").to_string();
    let built_at = option_env!("APP_BUILT_AT").unwrap_or("").to_string();

    // Lightweight /health HTTP server.
    let h_actors = active_actors.clone();
    let health_router = Router::new().route(
        "/health",
        get(move || {
            let actors = h_actors.load(Ordering::Relaxed);
            let body = json!({
                "status": "healthy",
                "version": version,
                "commit": commit,
                "built_at": built_at,
                "started_at": started_at,
                "active_actors": actors,
            });
            async move { Json(body) }
        }),
    );

    let listener = tokio::net::TcpListener::bind(health_addr).await?;
    info!(
        %health_addr,
        shard_threads,
        node_shard_id,
        node_shard_count,
        "live-runtime started"
    );

    let http_shutdown = shutdown.clone();
    let http_task = tokio::spawn(async move {
        let _ = axum::serve(listener, health_router)
            .with_graceful_shutdown(async move {
                while !http_shutdown.load(Ordering::Relaxed) {
                    tokio::time::sleep(Duration::from_millis(200)).await;
                }
            })
            .await;
    });

    let sig_flag = shutdown.clone();
    tokio::spawn(async move {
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
        info!("shutdown signal received");
        sig_flag.store(true, Ordering::Relaxed);
    });

    coordinator::run_coordinator(
        pool,
        redis_client,
        ind_client,
        CoordinatorConfig {
            shard_threads,
            node_shard_id,
            node_shard_count,
            tick_timeout,
        },
        active_actors,
        shutdown,
    )
    .await;

    let _ = http_task.await;
    Ok(())
}
