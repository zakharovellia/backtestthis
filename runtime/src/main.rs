mod api;
mod artifacts;
mod calendar;
mod config;
mod db;
mod engine;
mod indicators;
mod lua_engine;
mod model;
#[cfg(test)]
mod tests;
mod worker;

use config::Config;
use sqlx::postgres::PgPoolOptions;
use std::time::Duration;
use tracing_subscriber::EnvFilter;

#[tokio::main]
async fn main() {
    if let Err(error) = run().await {
        eprintln!("runtime: {error}");
        std::process::exit(1);
    }
}

async fn run() -> Result<(), String> {
    let cfg = Config::from_env()?;
    let filter =
        EnvFilter::try_from_default_env().unwrap_or_else(|_| EnvFilter::new(cfg.log_level.clone()));
    tracing_subscriber::fmt().with_env_filter(filter).init();

    let pool = PgPoolOptions::new()
        .max_connections(cfg.db_max_connections)
        .acquire_timeout(Duration::from_secs(10))
        .connect(&cfg.database_url)
        .await
        .map_err(|e| format!("connect postgres: {e}"))?;
    sqlx::query("SELECT 1")
        .execute(&pool)
        .await
        .map_err(|e| format!("postgres ping: {e}"))?;

    match cfg.role.as_str() {
        "worker" => {
            let handle = tokio::runtime::Handle::current();
            worker::run_worker(pool, cfg.redis_url, handle, cfg.worker_concurrency).await
        }
        _ => {
            let handle = tokio::runtime::Handle::current();
            let state = api::AppState {
                pool,
                redis_url: cfg.redis_url,
                handle,
            };
            let app = api::router(state);
            let listener = tokio::net::TcpListener::bind(&cfg.listen_addr)
                .await
                .map_err(|e| format!("bind {}: {e}", cfg.listen_addr))?;
            tracing::info!("runtime-api listening on {}", cfg.listen_addr);
            axum::serve(listener, app)
                .await
                .map_err(|e| format!("http server: {e}"))
        }
    }
}
