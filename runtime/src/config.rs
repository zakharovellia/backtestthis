pub struct Config {
    pub role: String,
    pub database_url: String,
    pub redis_url: String,
    pub listen_addr: String,
    pub worker_concurrency: usize,
    pub log_level: String,
    pub db_max_connections: u32,
}

impl Config {
    pub fn from_env() -> Result<Self, String> {
        let role = std::env::var("RUNTIME_ROLE").unwrap_or_else(|_| "api".to_string());
        let database_url =
            std::env::var("DATABASE_URL").map_err(|_| "DATABASE_URL is required".to_string())?;
        let redis_url = std::env::var("REDIS_URL").unwrap_or_default();
        let listen_addr =
            std::env::var("RUNTIME_LISTEN_ADDR").unwrap_or_else(|_| "0.0.0.0:8095".to_string());
        let worker_concurrency = std::env::var("WORKER_CONCURRENCY")
            .ok()
            .and_then(|v| v.trim().parse::<usize>().ok())
            .unwrap_or_else(|| {
                std::thread::available_parallelism()
                    .map(|n| n.get().saturating_sub(2))
                    .unwrap_or(4)
                    .max(1)
            });
        let log_level = std::env::var("LOG_LEVEL").unwrap_or_else(|_| "info".to_string());
        let db_max_connections = std::env::var("RUNTIME_DB_MAX_CONNECTIONS")
            .ok()
            .and_then(|v| v.trim().parse::<u32>().ok())
            .unwrap_or(if role == "worker" { 8 } else { 16 });
        Ok(Self {
            role,
            database_url,
            redis_url,
            listen_addr,
            worker_concurrency,
            log_level,
            db_max_connections,
        })
    }
}
