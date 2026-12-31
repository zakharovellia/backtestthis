pub mod engine;
pub mod worker;

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::time::Duration;

use sqlx::postgres::PgPoolOptions;
use tracing::info;
use uuid::Uuid;

use crate::backtest::worker::WorkerConfig;
use crate::indicator::IndicatorEngine;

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

/// Entry point for `runtime backtest` (single-slot async backtest worker; scale via Docker).
pub async fn run() -> Result<(), Box<dyn std::error::Error>> {
    let database_url = std::env::var("DATABASE_URL")
        .map_err(|_| "DATABASE_URL environment variable is required")?;
    let redis_url = env_or("REDIS_URL", "");
    let run_timeout = Duration::from_secs(env_u64("RUN_TIMEOUT_SECS", 900));
    let worker_id = env_or(
        "WORKER_ID",
        &format!("bt-{}", &Uuid::new_v4().to_string()[..8]),
    );

    let pool = PgPoolOptions::new()
        .max_connections(4)
        .acquire_timeout(Duration::from_secs(10))
        .connect(&database_url)
        .await?;

    let redis_client = if redis_url.is_empty() {
        None
    } else {
        Some(redis::Client::open(redis_url)?)
    };

    let ind_engine = IndicatorEngine::from_env();

    let shutdown = Arc::new(AtomicBool::new(false));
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
        info!("shutdown signal received, finishing current run");
        sig_flag.store(true, Ordering::Relaxed);
    });

    worker::run_loop(
        pool,
        redis_client,
        ind_engine,
        WorkerConfig {
            worker_id,
            run_timeout,
        },
        shutdown,
    )
    .await;

    Ok(())
}
