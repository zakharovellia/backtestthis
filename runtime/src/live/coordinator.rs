use std::collections::{HashMap, HashSet};
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::{Arc, RwLock};
use std::time::Duration;

use chrono::{DateTime, Utc};
use futures_util::StreamExt;
use serde::{Deserialize, Serialize};
use serde_json::Value;
use sqlx::PgPool;
use tokio::sync::mpsc;
use tracing::{error, info, warn};
use uuid::Uuid;

use crate::calendar::timeframe_secs;
use crate::db::{self, ActiveRuntime};
use crate::indicator::IndicatorEngine;
use crate::live::engine::{shard_of, split_specs_by_tf, ActorKey, HtfState, LiveActor, TickBar};
use crate::strategy::{parse_strategy_meta, LiveAction, PositionView};

pub const TICK_CHANNEL_PREFIX: &str = "live:ticks:";
pub const CONTROL_CHANNEL: &str = "backtestthis:live:control";
pub const SIGNALS_STREAM: &str = "backtestthis:live:signals";
const SIGNALS_MAXLEN: usize = 10_000;
const RECONCILE_SECS: u64 = 15;
const TICK_MAX_AGE_SECS: i64 = 120;

#[derive(Clone)]
pub struct CoordinatorConfig {
    pub shard_threads: usize,
    pub node_shard_id: usize,
    pub node_shard_count: usize,
    pub tick_timeout: Duration,
}

#[derive(Deserialize)]
struct StreamerTickPayload {
    bar: StreamerBar,
    #[serde(default)]
    updated_at: Option<DateTime<Utc>>,
    #[serde(default)]
    closed: bool,
}

#[derive(Deserialize)]
struct StreamerBar {
    datetime: DateTime<Utc>,
    open: f64,
    high: f64,
    low: f64,
    close: f64,
    #[serde(default)]
    volume: f64,
}

#[derive(Serialize)]
struct SignalStreamMessage {
    runtime_id: Uuid,
    symbol: String,
    bar_time: DateTime<Utc>,
    bar_close: f64,
    is_closed: bool,
    actions: Vec<LiveAction>,
}

struct PersistJob {
    runtime_id: Uuid,
    symbol: String,
    version_hash: String,
    state_data: Value,
    bar_ts: DateTime<Utc>,
}

enum ShardCmd {
    Load {
        key: ActorKey,
        spec: Box<ActorBootstrap>,
    },
    Unload {
        key: ActorKey,
    },
    Tick {
        key: ActorKey,
        tick: TickBar,
    },
    Shutdown,
}

struct ActorBootstrap {
    version_hash: String,
    source: String,
    meta: crate::strategy::StrategyMeta,
    instrument: db::InstrumentSpec,
    calendar: crate::calendar::ExchangeCalendar,
    saved_state: Option<Value>,
    base_bars: Vec<crate::calendar::Bar>,
    base_specs: Vec<crate::indicator::IndicatorSpec>,
    base_inds: Vec<(String, crate::indicator::IndValue)>,
    htfs: Vec<HtfState>,
}

type SymbolRouteMap = Arc<RwLock<HashMap<String, Vec<ActorKey>>>>;

pub async fn run_coordinator(
    pool: PgPool,
    redis_client: redis::Client,
    ind_engine: IndicatorEngine,
    cfg: CoordinatorConfig,
    active_actors: Arc<AtomicUsize>,
    shutdown: Arc<AtomicBool>,
) {
    let shard_count = cfg.shard_threads.max(1);
    let (sig_tx, mut sig_rx) = mpsc::unbounded_channel::<SignalStreamMessage>();
    let (persist_tx, mut persist_rx) = mpsc::unbounded_channel::<PersistJob>();

    // Background Redis Stream signal publisher (never blocks tick threads).
    let sig_redis = redis_client.clone();
    let sig_pool = pool.clone();
    let sig_task = tokio::spawn(async move {
        let mut conn = sig_redis.get_multiplexed_async_connection().await.ok();
        while let Some(msg) = sig_rx.recv().await {
            let Ok(payload) = serde_json::to_string(&msg) else {
                continue;
            };
            if conn.is_none() {
                conn = sig_redis.get_multiplexed_async_connection().await.ok();
            }
            if let Some(c) = conn.as_mut() {
                let res: Result<String, _> = redis::cmd("XADD")
                    .arg(SIGNALS_STREAM)
                    .arg("MAXLEN")
                    .arg("~")
                    .arg(SIGNALS_MAXLEN)
                    .arg("*")
                    .arg("payload")
                    .arg(&payload)
                    .query_async(c)
                    .await;
                if let Err(err) = res {
                    warn!(error = %err, "XADD live signal failed, reconnecting");
                    conn = None;
                }
            }
            db::touch_heartbeat(&sig_pool, msg.runtime_id).await;
        }
    });

    // Background state persister (Redis + Postgres, off the hot tick path).
    let pers_pool = pool.clone();
    let pers_redis = redis_client.clone();
    let pers_task = tokio::spawn(async move {
        while let Some(job) = persist_rx.recv().await {
            db::save_state(
                &pers_pool,
                &pers_redis,
                job.runtime_id,
                &job.symbol,
                &job.version_hash,
                &job.state_data,
                job.bar_ts,
            )
            .await;
            db::touch_heartbeat(&pers_pool, job.runtime_id).await;
        }
    });

    // Spawn dedicated OS threads for actor shards (each owns !Send Luau VMs with zero locks).
    let mut shard_txs = Vec::with_capacity(shard_count);
    let mut shard_handles = Vec::with_capacity(shard_count);
    for shard_idx in 0..shard_count {
        let (tx, rx) = mpsc::unbounded_channel::<ShardCmd>();
        shard_txs.push(tx);
        let s_pool = pool.clone();
        let s_ind = ind_engine.clone();
        let s_sig = sig_tx.clone();
        let s_pers = persist_tx.clone();
        let s_active = active_actors.clone();
        let tick_timeout = cfg.tick_timeout;

        let handle = std::thread::Builder::new()
            .name(format!("live-shard-{shard_idx}"))
            .spawn(move || {
                let rt = tokio::runtime::Builder::new_current_thread()
                    .enable_all()
                    .build()
                    .expect("build shard runtime");
                rt.block_on(run_shard_loop(
                    rx,
                    s_pool,
                    s_ind,
                    s_sig,
                    s_pers,
                    s_active,
                    tick_timeout,
                ));
            })
            .expect("spawn shard thread");
        shard_handles.push(handle);
    }

    let routes: SymbolRouteMap = Arc::new(RwLock::new(HashMap::new()));
    let mut loaded_versions: HashMap<ActorKey, String> = HashMap::new();

    // Initial reconciliation of all running strategies.
    reconcile_strategies(
        &pool,
        &redis_client,
        &ind_engine,
        &cfg,
        &shard_txs,
        &routes,
        &mut loaded_versions,
    )
    .await;

    // Channel used by Pub/Sub listener to request immediate strategy reload.
    let (reload_tx, mut reload_rx) = mpsc::unbounded_channel::<()>();

    // Redis Pub/Sub listener for live:ticks:* and backtestthis:live:control.
    let ps_redis = redis_client.clone();
    let ps_routes = routes.clone();
    let ps_shards = shard_txs.clone();
    let ps_shutdown = shutdown.clone();
    let ps_task = tokio::spawn(async move {
        run_pubsub_loop(ps_redis, ps_routes, ps_shards, reload_tx, ps_shutdown).await;
    });

    // Periodic reconciliation loop + instant reload on control events.
    let mut reconcile_interval = tokio::time::interval(Duration::from_secs(RECONCILE_SECS));
    reconcile_interval.tick().await; // skip immediate tick (already reconciled)

    while !shutdown.load(Ordering::Relaxed) {
        tokio::select! {
            _ = reconcile_interval.tick() => {
                reconcile_strategies(
                    &pool,
                    &redis_client,
                    &ind_engine,
                    &cfg,
                    &shard_txs,
                    &routes,
                    &mut loaded_versions,
                )
                .await;
            }
            Some(()) = reload_rx.recv() => {
                // Drain bursty control messages.
                while reload_rx.try_recv().is_ok() {}
                reconcile_strategies(
                    &pool,
                    &redis_client,
                    &ind_engine,
                    &cfg,
                    &shard_txs,
                    &routes,
                    &mut loaded_versions,
                )
                .await;
            }
            _ = tokio::time::sleep(Duration::from_millis(250)) => {}
        }
    }

    info!("live-runtime shutting down shards and flushing state snapshots");
    ps_task.abort();
    for tx in &shard_txs {
        let _ = tx.send(ShardCmd::Shutdown);
    }
    for h in shard_handles {
        let _ = h.join();
    }
    drop(sig_tx);
    drop(persist_tx);
    let _ = sig_task.await;
    let _ = pers_task.await;
}

async fn run_shard_loop(
    mut rx: mpsc::UnboundedReceiver<ShardCmd>,
    pool: PgPool,
    ind_engine: IndicatorEngine,
    sig_tx: mpsc::UnboundedSender<SignalStreamMessage>,
    persist_tx: mpsc::UnboundedSender<PersistJob>,
    active_actors: Arc<AtomicUsize>,
    tick_timeout: Duration,
) {
    let mut actors: HashMap<ActorKey, LiveActor> = HashMap::new();

    while let Some(cmd) = rx.recv().await {
        match cmd {
            ShardCmd::Load { key, spec } => {
                let b = *spec;
                match LiveActor::new(
                    b.version_hash,
                    &b.source,
                    &b.meta,
                    b.instrument,
                    b.calendar,
                    b.saved_state.as_ref(),
                    b.base_bars,
                    b.base_specs,
                    b.base_inds,
                    b.htfs,
                    tick_timeout,
                ) {
                    Ok(actor) => {
                        let existed = actors.insert(key.clone(), actor).is_some();
                        if !existed {
                            active_actors.fetch_add(1, Ordering::Relaxed);
                        }
                        info!(runtime_id = %key.runtime_id, symbol = %key.symbol, "live actor warmed");
                    }
                    Err(err) => {
                        error!(runtime_id = %key.runtime_id, symbol = %key.symbol, error = %err, "failed to init live actor");
                    }
                }
            }
            ShardCmd::Unload { key } => {
                if let Some(actor) = actors.remove(&key) {
                    active_actors.fetch_sub(1, Ordering::Relaxed);
                    let (state_data, last_ts) = actor.export_state();
                    let bar_ts = DateTime::from_timestamp_millis(last_ts).unwrap_or_else(Utc::now);
                    let _ = persist_tx.send(PersistJob {
                        runtime_id: key.runtime_id,
                        symbol: key.symbol.clone(),
                        version_hash: actor.version_hash,
                        state_data,
                        bar_ts,
                    });
                    info!(runtime_id = %key.runtime_id, symbol = %key.symbol, "live actor unloaded");
                }
            }
            ShardCmd::Tick { key, tick } => {
                let Some(actor) = actors.get_mut(&key) else {
                    continue;
                };
                let pos = db::load_open_position(&pool, key.runtime_id, &key.symbol)
                    .await
                    .map(|p| PositionView {
                        side: p.side,
                        qty: p.qty,
                        avg_price: p.avg_price,
                        stop_loss: p.stop_loss,
                        take_profit: p.take_profit,
                        bars: None,
                    });

                match actor.on_tick(&tick, Some(&ind_engine), pos, 0.0).await {
                    Ok(outcome) => {
                        let bar_dt = DateTime::from_timestamp_millis(outcome.bar_ts_ms)
                            .unwrap_or_else(Utc::now);
                        if !outcome.actions.is_empty() {
                            let _ = sig_tx.send(SignalStreamMessage {
                                runtime_id: key.runtime_id,
                                symbol: key.symbol.clone(),
                                bar_time: bar_dt,
                                bar_close: outcome.bar_close,
                                is_closed: outcome.is_closed,
                                actions: outcome.actions,
                            });
                        }
                        if let Some(state_data) = outcome.state_snapshot {
                            let _ = persist_tx.send(PersistJob {
                                runtime_id: key.runtime_id,
                                symbol: key.symbol.clone(),
                                version_hash: actor.version_hash.clone(),
                                state_data,
                                bar_ts: bar_dt,
                            });
                        }
                    }
                    Err(err) => {
                        warn!(runtime_id = %key.runtime_id, symbol = %key.symbol, error = %err, "on_tick failed");
                    }
                }
            }
            ShardCmd::Shutdown => {
                for (key, actor) in actors.drain() {
                    active_actors.fetch_sub(1, Ordering::Relaxed);
                    let (state_data, last_ts) = actor.export_state();
                    let bar_ts = DateTime::from_timestamp_millis(last_ts).unwrap_or_else(Utc::now);
                    let _ = persist_tx.send(PersistJob {
                        runtime_id: key.runtime_id,
                        symbol: key.symbol,
                        version_hash: actor.version_hash,
                        state_data,
                        bar_ts,
                    });
                }
                break;
            }
        }
    }
}

async fn run_pubsub_loop(
    redis_client: redis::Client,
    routes: SymbolRouteMap,
    shards: Vec<mpsc::UnboundedSender<ShardCmd>>,
    reload_tx: mpsc::UnboundedSender<()>,
    shutdown: Arc<AtomicBool>,
) {
    while !shutdown.load(Ordering::Relaxed) {
        let Ok(mut pubsub) = redis_client.get_async_pubsub().await else {
            warn!("redis pubsub connect failed, retrying in 2s");
            tokio::time::sleep(Duration::from_secs(2)).await;
            continue;
        };
        if let Err(err) = pubsub.psubscribe(format!("{TICK_CHANNEL_PREFIX}*")).await {
            warn!(error = %err, "psubscribe live:ticks:* failed");
            tokio::time::sleep(Duration::from_secs(2)).await;
            continue;
        }
        if let Err(err) = pubsub.subscribe(CONTROL_CHANNEL).await {
            warn!(error = %err, "subscribe control channel failed");
            tokio::time::sleep(Duration::from_secs(2)).await;
            continue;
        }
        info!("subscribed to live:ticks:* and backtestthis:live:control");

        let mut stream = pubsub.on_message();
        while let Some(msg) = stream.next().await {
            if shutdown.load(Ordering::Relaxed) {
                break;
            }
            let channel = msg.get_channel_name();
            if channel == CONTROL_CHANNEL {
                let _ = reload_tx.send(());
                continue;
            }
            let Some(symbol) = channel.strip_prefix(TICK_CHANNEL_PREFIX) else {
                continue;
            };
            let keys: Vec<ActorKey> = {
                let guard = routes.read().unwrap();
                match guard.get(symbol) {
                    Some(list) if !list.is_empty() => list.clone(),
                    _ => continue,
                }
            };
            let Ok(payload) = msg.get_payload::<String>() else {
                continue;
            };
            let Ok(snap) = serde_json::from_str::<StreamerTickPayload>(&payload) else {
                continue;
            };
            // Drop stale replayed snapshots older than TICK_MAX_AGE_SECS.
            if let Some(updated_at) = snap.updated_at {
                let age = (Utc::now() - updated_at).num_seconds();
                if age > TICK_MAX_AGE_SECS {
                    continue;
                }
            }
            let tick = TickBar {
                ts_ms: snap.bar.datetime.timestamp_millis(),
                open: snap.bar.open,
                high: snap.bar.high,
                low: snap.bar.low,
                close: snap.bar.close,
                volume: snap.bar.volume,
                closed: snap.closed,
            };
            for key in keys {
                let idx = shard_of(&key, shards.len());
                let _ = shards[idx].send(ShardCmd::Tick {
                    key,
                    tick: tick.clone(),
                });
            }
        }
        warn!("redis pubsub stream ended, reconnecting in 1s");
        tokio::time::sleep(Duration::from_secs(1)).await;
    }
}

async fn reconcile_strategies(
    pool: &PgPool,
    redis_client: &redis::Client,
    ind_engine: &IndicatorEngine,
    cfg: &CoordinatorConfig,
    shards: &[mpsc::UnboundedSender<ShardCmd>],
    routes: &SymbolRouteMap,
    loaded: &mut HashMap<ActorKey, String>,
) {
    let runtimes = match db::load_active_runtimes(pool).await {
        Ok(list) => list,
        Err(err) => {
            error!(error = %err, "load_active_runtimes failed");
            return;
        }
    };

    let mut desired: HashMap<ActorKey, (ActiveRuntime, String)> = HashMap::new();
    for rt in runtimes {
        for sym in &rt.symbols {
            let key = ActorKey {
                runtime_id: rt.id,
                symbol: sym.clone(),
            };
            if cfg.node_shard_count > 1 && shard_of(&key, cfg.node_shard_count) != cfg.node_shard_id
            {
                continue;
            }
            let sig = format!("{}:{}", rt.version_hash, rt.params);
            desired.insert(key, (rt.clone(), sig));
        }
    }

    // Unload stopped/paused/removed actors.
    let to_remove: Vec<ActorKey> = loaded
        .keys()
        .filter(|k| !desired.contains_key(*k))
        .cloned()
        .collect();
    for key in to_remove {
        loaded.remove(&key);
        let idx = shard_of(&key, shards.len());
        let _ = shards[idx].send(ShardCmd::Unload { key });
    }

    // Load new or updated actors.
    for (key, (rt, sig)) in &desired {
        if loaded.get(key) == Some(sig) {
            continue;
        }
        match bootstrap_actor(pool, redis_client, ind_engine, &rt, &key.symbol).await {
            Ok(spec) => {
                let idx = shard_of(key, shards.len());
                let _ = shards[idx].send(ShardCmd::Load {
                    key: key.clone(),
                    spec: Box::new(spec),
                });
                loaded.insert(key.clone(), sig.clone());
            }
            Err(err) => {
                warn!(runtime_id = %key.runtime_id, symbol = %key.symbol, error = %err, "bootstrap actor failed");
            }
        }
    }

    // Rebuild fast symbol -> ActorKey routing table.
    let mut new_routes: HashMap<String, Vec<ActorKey>> = HashMap::new();
    let active_keys: HashSet<&ActorKey> = loaded.keys().collect();
    for key in active_keys {
        new_routes
            .entry(key.symbol.clone())
            .or_default()
            .push(key.clone());
    }
    *routes.write().unwrap() = new_routes;
}

async fn bootstrap_actor(
    pool: &PgPool,
    redis_client: &redis::Client,
    ind_engine: &IndicatorEngine,
    rt: &ActiveRuntime,
    symbol: &str,
) -> Result<ActorBootstrap, String> {
    let instrument = db::load_instrument_by_symbol(pool, symbol)
        .await
        .map_err(|e| format!("load instrument: {e}"))?
        .ok_or_else(|| format!("symbol {symbol} not found"))?;
    let calendar = db::load_calendar(pool, &instrument.exchange)
        .await
        .map_err(|e| format!("load calendar: {e}"))?;
    let source = db::load_strategy_source(pool, &rt.version_hash)
        .await
        .map_err(|e| format!("load strategy source: {e}"))?;
    let mut meta =
        parse_strategy_meta(&source, None, &rt.params).map_err(|e| format!("parse meta: {e}"))?;

    for ind in &mut meta.indicators {
        if let Some((_ver_hash, src)) = db::load_custom_indicator_source(pool, &ind.code)
            .await
            .map_err(|e| format!("load indicator {}: {e}", ind.code))?
        {
            ind.custom_source = Some(src);
        }
    }

    let now = Utc::now();
    let base_step = timeframe_secs(&meta.timeframe)
        .ok_or_else(|| format!("unsupported timeframe {}", meta.timeframe))?;
    let warmup = meta.warmup_bars.max(100);
    let base_from = now - calendar.warmup_lookback(warmup, base_step);

    let base_bars = load_tf_bars(
        pool,
        redis_client,
        instrument.symbol_id,
        symbol,
        &calendar,
        &meta.timeframe,
        base_from,
        now,
    )
    .await?;

    let (base_specs, mut htf_specs_map) = split_specs_by_tf(&meta.timeframe, &meta.indicators);
    let base_inds = ind_engine
        .compute_latest(&base_bars, &base_specs)
        .await
        .map_err(|e| e.to_string())?;

    let mut htfs = Vec::with_capacity(meta.timeframes.len());
    for tf in &meta.timeframes {
        let step = timeframe_secs(tf).unwrap_or(3600);
        let h_from = now - calendar.warmup_lookback(warmup, step);
        let h_bars = load_tf_bars(
            pool,
            redis_client,
            instrument.symbol_id,
            symbol,
            &calendar,
            tf,
            h_from,
            now,
        )
        .await?;
        let specs = htf_specs_map.remove(tf).unwrap_or_default();
        let inds = ind_engine
            .compute_latest(&h_bars, &specs)
            .await
            .map_err(|e| e.to_string())?;
        htfs.push(HtfState::new(tf.clone(), step, h_bars, specs, inds));
    }

    let saved_state =
        db::load_saved_state(pool, redis_client, rt.id, symbol, &rt.version_hash).await;

    Ok(ActorBootstrap {
        version_hash: rt.version_hash.clone(),
        source,
        meta,
        instrument,
        calendar,
        saved_state,
        base_bars,
        base_specs,
        base_inds,
        htfs,
    })
}

#[allow(clippy::too_many_arguments)]
async fn load_tf_bars(
    pool: &PgPool,
    redis_client: &redis::Client,
    symbol_id: Uuid,
    symbol: &str,
    cal: &crate::calendar::ExchangeCalendar,
    tf: &str,
    from: DateTime<Utc>,
    to: DateTime<Utc>,
) -> Result<Vec<crate::calendar::Bar>, String> {
    let step = timeframe_secs(tf).ok_or_else(|| format!("invalid timeframe {tf}"))?;
    if tf == "1D" {
        let mut daily =
            db::load_merged_quotes(pool, redis_client, symbol_id, symbol, "1D", from, to)
                .await
                .map_err(|e| format!("load 1D quotes: {e}"))?;
        if !daily.is_empty() {
            cal.annotate_bars(&mut daily);
            return Ok(daily);
        }
    }
    let mut mins = db::load_merged_quotes(pool, redis_client, symbol_id, symbol, "1min", from, to)
        .await
        .map_err(|e| format!("load 1min quotes: {e}"))?;
    cal.annotate_bars(&mut mins);
    if step <= 60 {
        Ok(mins)
    } else {
        Ok(cal.aggregate_bars(&mins, step))
    }
}
