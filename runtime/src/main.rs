mod backtest;
mod calendar;
mod db;
mod indicator;
mod live;
mod quotes_parquet;
mod strategy;
#[cfg(test)]
mod tests;

fn env_or(key: &str, default: &str) -> String {
    std::env::var(key)
        .ok()
        .filter(|v| !v.trim().is_empty())
        .unwrap_or_else(|| default.into())
}

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    tracing_subscriber::fmt()
        .with_env_filter(env_or("RUST_LOG", "info"))
        .init();

    let mode = std::env::args()
        .nth(1)
        .or_else(|| {
            std::env::var("RUNTIME_MODE")
                .ok()
                .filter(|v| !v.trim().is_empty())
        })
        .unwrap_or_default();

    match mode.trim().to_ascii_lowercase().as_str() {
        "indicator" | "indicators" => indicator::run_server().await,
        "backtest" => backtest::run().await,
        "live" => live::run().await,
        other => {
            eprintln!(
                "Usage: runtime <indicator|backtest|live> (or set RUNTIME_MODE). Got: '{other}'"
            );
            std::process::exit(2);
        }
    }
}
