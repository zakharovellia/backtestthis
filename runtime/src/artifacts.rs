use crate::indicators::is_native;
use serde_json::Value;
use sqlx::{PgPool, Row};
use std::collections::HashMap;
use std::sync::{Arc, Mutex};
use tokio::runtime::Handle;

#[derive(Clone, Debug)]
pub struct ResolvedArtifact {
    pub code: String,
    pub version_hash: Option<String>,
    pub is_native: bool,
    pub source: Option<String>,
    pub scale: String,
    pub output_type: String,
    pub outputs: Vec<String>,
    pub params_schema: Value,
    pub min_bars: usize,
}

#[derive(Clone)]
pub struct ArtifactResolver {
    pool: Option<PgPool>,
    handle: Option<Handle>,
    drafts: Arc<HashMap<String, String>>,
    cache: Arc<Mutex<HashMap<String, ResolvedArtifact>>>,
}

impl ArtifactResolver {
    pub fn new(
        pool: Option<PgPool>,
        handle: Option<Handle>,
        drafts: HashMap<String, String>,
    ) -> Self {
        Self {
            pool,
            handle,
            drafts: Arc::new(drafts),
            cache: Arc::new(Mutex::new(HashMap::new())),
        }
    }

    pub fn with_drafts(&self, drafts: HashMap<String, String>) -> Self {
        Self {
            pool: self.pool.clone(),
            handle: self.handle.clone(),
            drafts: Arc::new(drafts),
            cache: self.cache.clone(),
        }
    }

    pub fn resolve(&self, reference: &str) -> Result<ResolvedArtifact, String> {
        let raw = reference.trim();
        let code = raw.strip_prefix("custom:").unwrap_or(raw).trim();
        if code.is_empty() {
            return Err("пустая ссылка на индикатор".to_string());
        }
        if let Some(source) = self.lookup_draft(raw).or_else(|| self.lookup_draft(code)) {
            return Ok(ResolvedArtifact {
                code: code.to_string(),
                version_hash: Some("draft".to_string()),
                is_native: false,
                source: Some(source),
                scale: "separate".to_string(),
                output_type: "line".to_string(),
                outputs: vec!["value".to_string()],
                params_schema: Value::Array(vec![]),
                min_bars: 0,
            });
        }
        if is_native(code) {
            let canonical = if code == "vwap" { "session_vwap" } else { code };
            return Ok(ResolvedArtifact {
                code: canonical.to_string(),
                version_hash: None,
                is_native: true,
                source: None,
                scale: "price".to_string(),
                output_type: "line".to_string(),
                outputs: vec!["value".to_string()],
                params_schema: Value::Array(vec![]),
                min_bars: 0,
            });
        }
        if let Some(hit) = self.cache.lock().ok().and_then(|c| c.get(raw).cloned()) {
            return Ok(hit);
        }
        let artifact = self.resolve_db(raw, code)?;
        if let Ok(mut cache) = self.cache.lock() {
            cache.insert(raw.to_string(), artifact.clone());
        }
        Ok(artifact)
    }

    fn lookup_draft(&self, key: &str) -> Option<String> {
        self.drafts.get(key).cloned()
    }

    fn resolve_db(&self, raw: &str, code: &str) -> Result<ResolvedArtifact, String> {
        let pool = self
            .pool
            .as_ref()
            .ok_or_else(|| format!("индикатор {code} не найден"))?;
        let handle = self
            .handle
            .as_ref()
            .ok_or_else(|| "runtime handle unavailable".to_string())?;
        let (base_code, pinned) = match raw.split_once('@') {
            Some((c, h)) if !h.is_empty() => (c, Some(h.to_string())),
            _ => (code, None),
        };
        let result: Result<Option<(String, String, String, String, String, Value, Value, i32)>, sqlx::Error> = handle.block_on(async {
            let row = if let Some(hash) = pinned {
                sqlx::query(
                    r#"SELECT i.code, iv.version_hash, iv.source, iv.scale, iv.output_type, iv.outputs, iv.params_schema, iv.min_bars
                       FROM backtestthis.indicators i
                       JOIN backtestthis.indicator_versions iv ON iv.indicator_id = i.id
                       WHERE i.code = $1 AND iv.version_hash LIKE $2 || '%'
                       ORDER BY iv.created_at DESC LIMIT 1"#,
                )
                .bind(base_code)
                .bind(hash)
                .fetch_optional(pool)
                .await?
            } else {
                sqlx::query(
                    r#"SELECT i.code, iv.version_hash, iv.source, iv.scale, iv.output_type, iv.outputs, iv.params_schema, iv.min_bars
                       FROM backtestthis.indicators i
                       JOIN backtestthis.indicator_versions iv ON iv.version_hash = i.active_version_hash
                       WHERE i.code = $1 LIMIT 1"#,
                )
                .bind(base_code)
                .fetch_optional(pool)
                .await?
            };
            Ok(row.map(|r| {
                (
                    r.get::<String, _>("code"),
                    r.get::<String, _>("version_hash"),
                    r.get::<String, _>("source"),
                    r.get::<String, _>("scale"),
                    r.get::<String, _>("output_type"),
                    r.get::<Value, _>("outputs"),
                    r.get::<Value, _>("params_schema"),
                    r.get::<i32, _>("min_bars"),
                )
            }))
        });
        let Some((
            code,
            version_hash,
            source,
            scale,
            output_type,
            outputs_val,
            params_schema,
            min_bars,
        )) = result.map_err(|e| format!("ошибка загрузки индикатора {base_code}: {e}"))?
        else {
            return Err(format!("индикатор {base_code} не найден"));
        };
        let outputs = outputs_val
            .as_array()
            .map(|arr| {
                arr.iter()
                    .filter_map(|v| {
                        v.as_str().map(|s| s.to_string()).or_else(|| {
                            v.get("key").and_then(|k| k.as_str()).map(|s| s.to_string())
                        })
                    })
                    .collect::<Vec<_>>()
            })
            .unwrap_or_default();
        Ok(ResolvedArtifact {
            code,
            version_hash: Some(version_hash),
            is_native: false,
            source: Some(source),
            scale,
            output_type,
            outputs,
            params_schema,
            min_bars: min_bars.max(0) as usize,
        })
    }
}
