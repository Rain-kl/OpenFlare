mod invalidation;

use crate::protocol::config::CachePurgeCommand;
use crate::runtime::performance::LivePolicy;
use async_trait::async_trait;
use bytes::{Buf, BufMut, Bytes, BytesMut};
use lru::LruCache;
use openflare_mesh::{
    Capability, ChannelKind, Mesh, MeshError, RouteFilter, RpcHandler, RpcRequest, RpcResponse,
};
use openflare_ofc::peer::fill::select_http_peers;
use openflare_ofc::{self as ofc, BlockKey, BlockRef, PinAllOutcome, BLOCK_SIZE};
use pingora::cache::{
    eviction::CacheEntryId,
    key::CompactCacheKey,
    storage::{
        HandleHit, HandleMiss, HitHandler, MissFinishType, MissHandler, PurgeOutcome, PurgeTarget,
        PurgeType, Storage,
    },
    trace::SpanHandle,
    CacheKey, CacheMeta,
};
use pingora_error::{Error, ErrorType::InternalError, Result};
use serde::{Deserialize, Serialize};
use std::{
    any::Any,
    collections::{HashMap, HashSet},
    mem::size_of,
    sync::{
        atomic::{AtomicU64, Ordering},
        Arc, Mutex, OnceLock, Weak,
    },
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};
use tokio::sync::{OwnedSemaphorePermit, Semaphore};

pub(super) type ResourceId = [u8; 16];

#[derive(Clone, Copy)]
pub(super) struct RemoteMeshHit;

pub(crate) const HTTP_CACHE_SERVICE: &str = "http-cache.v3";
const METHOD_GET: &str = "get";
const METHOD_INVALIDATE: &str = "invalidate";
const WIRE_HTTP_META_VERSION: u8 = 1;
const MIN_INDEX_BYTES: usize = 4 << 20;
const MAX_INDEX_BYTES: usize = 64 << 20;
const HEAP_RECORD_OVERHEAD: usize = 256;
const RESOURCE_INDEX_OVERHEAD: usize = 256;
const MIB: usize = 1 << 20;
const FENCE_PRUNE_MIN: usize = 4096;
const FIRST_BLOCK_BUDGET: Duration = Duration::from_millis(20);
const MAX_FILL_DURATION: Duration = Duration::from_secs(30);
const MAX_DISTRIBUTED_OBJECT_BYTES: usize = 1536 << 10;
const PEER_GET_BUDGET: Duration = Duration::from_millis(75);
const MAX_GET_REQUEST_BYTES: usize = 512;
const MAX_WIRE_META_BYTES: usize = 64 << 10;

#[derive(Clone, Copy)]
pub(super) struct LookupPolicy {
    pub(super) max_object_bytes: usize,
    pub(super) distributed_allowed: bool,
    pub(super) first_block_index: usize,
}

pub(in crate::proxy) struct HttpStorage {
    blocks: Arc<ofc::Cache>,
    mesh: Option<Arc<OnceLock<Arc<Mesh>>>>,
    performance: Option<LivePolicy>,
    index: Mutex<Index>,
    invalidations: Mutex<invalidation::Queue>,
    hits: Arc<Semaphore>,
    peer_gets: Arc<Semaphore>,
    fills: Arc<Semaphore>,
}

#[derive(Clone)]
pub(crate) struct CachePurger(&'static HttpStorage, crate::config::SnapshotStore);

impl CachePurger {
    pub(crate) fn apply(&self, cmd: &CachePurgeCommand) -> Option<usize> {
        let current = self.1.current();
        let route = current.as_ref().and_then(|cfg| cfg.routes().find(|r| r.id == cmd.route_id));
        self.0.apply_purge(cmd, route)
    }

    pub(crate) fn reconcile(&self, config: &crate::config::AppliedConfig) {
        for route in config.routes().filter(|r| r.cache_purge_generation > 0) {
            self.reconcile_route(route);
        }
    }

    fn reconcile_route(&self, route: &crate::protocol::config::Route) {
        let latest = route.cache_purge_generation;
        if latest == 0 {
            return;
        }
        let mut logs = Vec::new();
        {
            let mut index = self
                .0
                .index
                .lock()
                .expect("OFC HTTP cache index lock poisoned");
            let mut consumed = index.sequence(route.id);
            if consumed >= latest {
                return;
            }
            let mut flushed = false;
            for cmd in &route.cache_purge_history {
                if cmd.route_id != route.id
                    || cmd.generation <= consumed
                    || cmd.generation > latest
                {
                    continue;
                }
                let Some((flush, evicted)) =
                    self.0.apply_purge_locked(&mut index, cmd, Some(route))
                else {
                    continue;
                };
                consumed = cmd.generation;
                logs.push((
                    cmd.request_id.clone(),
                    cmd.generation,
                    cmd.mode.clone(),
                    flush,
                    evicted,
                ));
                if flush {
                    flushed = true;
                    break;
                }
            }
            // A missing or incomplete tail must never leave the route at an older sequence.
            if consumed < latest {
                if flushed {
                    index.applied_purges.insert(route.id, latest);
                } else {
                    let fallback = CachePurgeCommand {
                        route_id: route.id,
                        generation: latest,
                        mode: "site".into(),
                        ..Default::default()
                    };
                    if let Some((flush, evicted)) =
                        self.0.apply_purge_locked(&mut index, &fallback, Some(route))
                    {
                        logs.push((
                            fallback.request_id,
                            fallback.generation,
                            fallback.mode,
                            flush,
                            evicted,
                        ));
                    }
                }
            }
        }
        for (request_id, generation, mode, flush, evicted) in logs {
            tracing::info!(
                request_id = %request_id,
                route_id = route.id,
                generation,
                mode = %mode,
                flush,
                evicted,
                "applied active edge cache purge"
            );
        }
    }
}

struct Index {
    // Bound residency by bytes and LRU. HTTP freshness is checked separately,
    // so infrequent reads can still use long-lived responses and validators.
    entries: LruCache<CompactCacheKey, Record>,
    used: usize,
    max_bytes: usize,
    pending: HashMap<CompactCacheKey, CacheEntryId>,
    resources: HashMap<ResourceKey, HashSet<CompactCacheKey>>,
    // Include in-flight fills before their first variant becomes resident.
    targets: HashMap<u64, HashMap<Arc<str>, HashSet<ResourceKey>>>,
    active_fences: HashMap<ResourceKey, (Arc<str>, Weak<AtomicU64>)>,
    route_generations: HashMap<u64, Arc<AtomicU64>>,
    applied_purges: HashMap<u64, u64>,
    fence_prune_at: usize,
    next: u64,
}

#[derive(Clone)]
struct Record {
    local_only: bool,
    id: CacheEntryId,
    revision: u64,
    metadata: Arc<(Vec<u8>, Vec<u8>)>,
    blocks: Arc<[BlockKey]>,
    length: usize,
    route_id: u64,
    target: Arc<str>,
    resource: Option<ResourceKey>,
}

#[derive(Clone, Copy, PartialEq, Eq)]
struct Revision {
    id: CacheEntryId,
    number: u64,
}

impl Record {
    fn cost(&self) -> usize {
        HEAP_RECORD_OVERHEAD
            + self.resource.map_or(0, |_| RESOURCE_INDEX_OVERHEAD)
            + self.metadata.0.len()
            + self.metadata.1.len()
            + self.blocks.len() * size_of::<BlockKey>()
            + self.target.len()
    }

    fn decode(&self) -> Result<CacheMeta> {
        let mut meta = CacheMeta::deserialize(&self.metadata.0, &self.metadata.1)?;
        meta.extensions_mut().insert(self.revision());
        Ok(meta)
    }

    fn revision(&self) -> Revision {
        Revision {
            id: self.id,
            number: self.revision,
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash)]
struct ResourceKey {
    route: u64,
    target: ResourceId,
}

#[derive(Clone)]
struct ResourceStamp {
    id: ResourceKey,
    target: Arc<str>,
    counter: Arc<AtomicU64>,
    version: u64,
    route_counter: Arc<AtomicU64>,
    route_version: u64,
    purge_sequence: u64,
}

impl ResourceStamp {
    fn is_current(&self) -> bool {
        self.counter.load(Ordering::Acquire) == self.version
            && self.route_counter.load(Ordering::Acquire) == self.route_version
    }
}

impl Index {
    fn prune_fences_if_needed(&mut self) {
        if self.active_fences.len() >= self.fence_prune_at {
            self.active_fences.retain(|key, (target, weak)| {
                if weak.strong_count() > 0 || self.resources.contains_key(key) {
                    return true;
                }
                if let Some(targets) = self.targets.get_mut(&key.route) {
                    if let Some(ids) = targets.get_mut(target) {
                        ids.remove(key);
                        if ids.is_empty() {
                            targets.remove(target);
                        }
                    }
                    if targets.is_empty() {
                        self.targets.remove(&key.route);
                    }
                }
                false
            });
            self.fence_prune_at = (self.active_fences.len() * 2).max(FENCE_PRUNE_MIN);
        }
    }

    fn sequence(&self, route_id: u64) -> u64 {
        self.applied_purges.get(&route_id).copied().unwrap_or(0)
    }

    fn route_generation(&mut self, route_id: u64) -> Arc<AtomicU64> {
        Arc::clone(
            self.route_generations
                .entry(route_id)
                .or_insert_with(|| Arc::new(AtomicU64::new(0))),
        )
    }

    fn bump_route_generation(&mut self, route_id: u64) {
        self.route_generation(route_id)
            .fetch_add(1, Ordering::Release);
    }

    fn stamp(&mut self, id: ResourceKey, target: Arc<str>) -> ResourceStamp {
        self.prune_fences_if_needed();
        let (target, weak) = self.active_fences.entry(id).or_insert_with(|| {
            self.targets
                .entry(id.route)
                .or_default()
                .entry(target.clone())
                .or_default()
                .insert(id);
            (target, Weak::new())
        });
        let target = target.clone();
        let counter = weak.upgrade().unwrap_or_else(|| {
            let counter = Arc::new(AtomicU64::new(0));
            *weak = Arc::downgrade(&counter);
            counter
        });
        let route_counter = self.route_generation(id.route);
        ResourceStamp {
            purge_sequence: self.sequence(id.route),
            id,
            target,
            version: counter.load(Ordering::Acquire),
            counter,
            route_version: route_counter.load(Ordering::Acquire),
            route_counter,
        }
    }

    fn invalidate_resource(&mut self, id: ResourceKey) -> bool {
        let mut invalidated = false;
        if let Some((_, weak)) = self.active_fences.get(&id) {
            if let Some(counter) = weak.upgrade() {
                counter.fetch_add(1, Ordering::Release);
                invalidated = true;
            }
        }
        if let Some(keys) = self.resources.remove(&id) {
            for key in keys {
                if self.remove(&key).is_some() {
                    invalidated = true;
                }
            }
        }
        // Every in-flight resource fill holds its stamp until finish or
        // cancellation. Advancing it fences the fill without scanning pending.
        invalidated
    }

    fn take_fill(&mut self, key: &CompactCacheKey, id: CacheEntryId) -> bool {
        if self.pending.get(key) != Some(&id) {
            return false;
        }
        self.pending.remove(key);
        true
    }

    fn remove(&mut self, key: &CompactCacheKey) -> Option<Record> {
        let record = self.entries.pop(key)?;
        self.forget(key, &record);
        Some(record)
    }

    fn forget(&mut self, key: &CompactCacheKey, record: &Record) {
        self.used -= record.cost();
        if let Some(id) = record.resource {
            if let Some(keys) = self.resources.get_mut(&id) {
                keys.remove(key);
                if keys.is_empty() {
                    self.resources.remove(&id);
                }
            }
        }
    }

    fn insert(&mut self, key: CompactCacheKey, record: Record) -> bool {
        let cost = record.cost();
        if cost > self.max_bytes {
            return false;
        }
        self.remove(&key);
        while self.used + cost > self.max_bytes {
            let (key, oldest) = self.entries.pop_lru().expect("live OFC HTTP cache record");
            self.forget(&key, &oldest);
        }
        self.used += cost;
        if let Some(id) = record.resource {
            self.resources.entry(id).or_default().insert(key.clone());
        }
        self.entries.put(key, record);
        true
    }
}

impl HttpStorage {
    pub(super) fn new(
        blocks: Arc<ofc::Cache>,
        mesh: Option<Arc<OnceLock<Arc<Mesh>>>>,
        performance: Option<LivePolicy>,
    ) -> Self {
        let settings = blocks.settings();
        let max_bytes = ((settings
            .ofc_memory_capacity_mib
            .saturating_add(settings.ofc_disk_capacity_mib))
        .saturating_mul(MIB)
            / 64)
            .clamp(MIN_INDEX_BYTES, MAX_INDEX_BYTES);
        Self {
            blocks,
            mesh,
            performance,
            invalidations: Mutex::default(),
            index: Mutex::new(Index {
                entries: LruCache::unbounded(),
                used: 0,
                max_bytes,
                pending: HashMap::new(),
                resources: HashMap::new(),
                targets: HashMap::new(),
                active_fences: HashMap::new(),
                route_generations: HashMap::new(),
                applied_purges: HashMap::new(),
                fence_prune_at: FENCE_PRUNE_MIN,
                next: 0,
            }),
            hits: Arc::new(Semaphore::new(64)),
            peer_gets: Arc::new(Semaphore::new(24)),
            fills: Arc::new(Semaphore::new(32)),
        }
    }

    pub(super) fn rpc_handler(&'static self) -> Arc<dyn RpcHandler> {
        Arc::new(HttpCacheRpc(self))
    }

    pub(super) fn purger(&'static self, state: crate::config::SnapshotStore) -> CachePurger {
        CachePurger(self, state)
    }

    fn apply_purge(
        &self,
        cmd: &CachePurgeCommand,
        route: Option<&crate::protocol::config::Route>,
    ) -> Option<usize> {
        let (flush, evicted) = {
            let mut index = self.index.lock().expect("OFC HTTP cache index lock poisoned");
            self.apply_purge_locked(&mut index, cmd, route)?
        };
        tracing::info!(request_id = %cmd.request_id, route_id = cmd.route_id,
            generation = cmd.generation, mode = %cmd.mode, flush, evicted,
            "applied active edge cache purge");
        Some(evicted)
    }

    fn apply_purge_locked(
        &self,
        index: &mut Index,
        cmd: &CachePurgeCommand,
        route: Option<&crate::protocol::config::Route>,
    ) -> Option<(bool, usize)> {
        let route_id = cmd.route_id;
        let valid = match cmd.mode.as_str() {
            "site" => true,
            "prefix" | "url" => cmd.target.starts_with('/'),
            _ => false,
        };
        if !valid || cmd.generation == 0 || route_id == 0 {
            return None;
        }
        let host = cmd.host.trim().trim_end_matches('.').to_ascii_lowercase();
        if !cmd.host.is_empty() && host.is_empty() {
            return None;
        }
        let previous = index.sequence(route_id);
        if cmd.generation <= previous {
            return Some((false, 0));
        }
        let normalized = route
            .filter(|_| cmd.mode == "url" && !cmd.path_only)
            .map(|r| super::invalidation_target(r, cmd.target.as_bytes()));
        let exact = normalized.as_deref().unwrap_or(cmd.target.as_bytes());
        // A gap can hide an invalidation of any key. Only a route flush closes it safely.
        let gap = cmd.generation != previous + 1;
        let flush = gap || (cmd.mode == "site" && host.is_empty());
        let mut selected = Vec::new();
        if flush {
            index.bump_route_generation(route_id);
        }
        if let Some(targets) = index.targets.get(&route_id) {
            let mut collect = |target: &str, ids: &HashSet<ResourceKey>| {
                if flush || host.is_empty() {
                    selected.extend(ids.iter().copied());
                } else {
                    let id = ResourceKey {
                        route: route_id,
                        target: super::resource_id_for_target(route_id, &host, target.as_bytes()),
                    };
                    if ids.contains(&id) {
                        selected.push(id);
                    }
                }
            };
            // Exact lookups touch only this target and its host/representation variants.
            if !gap && cmd.mode == "url" && !cmd.path_only && route.is_some() {
                let target = std::str::from_utf8(exact).ok()?;
                if let Some(ids) = targets.get(target) {
                    collect(target, ids);
                }
            } else {
                let wanted = cmd.target.split('?').next().unwrap_or_default();
                for (target, ids) in targets {
                    let path = target.split('?').next().unwrap_or(target);
                    let matches = flush || match cmd.mode.as_str() {
                        "site" => true,
                        "url" => path == wanted,
                        _ => {
                            if super::path_prefix_matches(path, wanted) {
                                true
                            } else if path.contains(['%', '\\'])
                                || path.contains("/.")
                                || path.contains("//")
                            {
                                let decoded = crate::policy::percent_decode(path);
                                super::path_prefix_matches(&decoded, wanted)
                                    || super::path_prefix_matches(
                                        &super::normalize_match_path(&decoded),
                                        wanted,
                                    )
                            } else {
                                false
                            }
                        }
                    };
                    if matches {
                        collect(target, ids);
                    }
                }
            }
        }
        let before = index.entries.len();
        for id in selected {
            index.invalidate_resource(id);
        }
        let evicted = before - index.entries.len();
        index.applied_purges.insert(route_id, cmd.generation);
        Some((flush, evicted))
    }

    fn distributed_enabled(&self) -> bool {
        self.performance
            .as_ref()
            .and_then(|perf| perf.current().policy.settings.clone())
            .is_none_or(|settings| {
                settings.cache.cache_enabled && settings.cache.cache_distributed_enabled
            })
    }

    #[cfg(test)]
    pub(super) fn bind_request(
        &self,
        key: &mut CacheKey,
        route: u64,
        resource: ResourceId,
        policy: LookupPolicy,
    ) {
        self.bind_request_with_target(key, route, resource, "", policy);
    }

    pub(super) fn bind_request_with_target(
        &self,
        key: &mut CacheKey,
        route: u64,
        resource: ResourceId,
        target: &str,
        policy: LookupPolicy,
    ) {
        let mut index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        key.extensions.insert(index.stamp(
            ResourceKey {
                route,
                target: resource,
            },
            Arc::from(target),
        ));
        key.extensions.insert(policy);
    }

    pub(super) fn notify_write(&self, route: u64, resource: ResourceId, broadcast_if_unhit: bool) {
        let id = ResourceKey {
            route,
            target: resource,
        };
        let touched = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned")
            .invalidate_resource(id);
        if (!touched && !broadcast_if_unhit) || !self.distributed_enabled() {
            return;
        }
        if let Some(mesh) = self
            .mesh
            .as_ref()
            .and_then(|lock| lock.get())
            .filter(|mesh| mesh.is_active())
        {
            self.invalidations
                .lock()
                .expect("HTTP invalidation lock poisoned")
                .enqueue(mesh, id);
        }
    }

    fn reserve_fill(
        &self,
        key: CompactCacheKey,
        metadata: (Vec<u8>, Vec<u8>),
        declared_length: Option<usize>,
        local_only: bool,
        resource: Option<ResourceStamp>,
    ) -> Option<Admission> {
        if resource.as_ref().is_some_and(|stamp| !stamp.is_current()) {
            return None;
        }
        let permit = self.fills.clone().try_acquire_owned().ok()?;
        let mut index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        if resource.as_ref().is_some_and(|stamp| !stamp.is_current()) {
            return None;
        }
        index.next += 1;
        let id = CacheEntryId::new(index.next);
        index.pending.insert(key, id);
        Some(Admission {
            local_only,
            id,
            metadata,
            declared_length,
            resource,
            started: Instant::now(),
            _permit: permit,
        })
    }

    pub(super) fn max_object_bytes(memory_mib: usize, disk_mib: usize) -> usize {
        // Keep one filling object below the disk probation budget. The memory
        // backend needs room for both a hit and a filling response.
        if disk_mib == 0 {
            memory_mib * MIB / 2
        } else {
            (disk_mib * MIB / 5).saturating_sub(BLOCK_SIZE)
        }
    }
}

impl HttpStorage {
    async fn lookup_local(
        &'static self,
        compact: &CompactCacheKey,
        max_object_bytes: Option<usize>,
        first_block_index: usize,
        resource: Option<&ResourceStamp>,
    ) -> Result<Option<(CacheMeta, HitHandler)>> {
        if resource.is_some_and(|stamp| !stamp.is_current()) {
            return Ok(None);
        }
        let record = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned")
            .entries
            .get(compact)
            .cloned();
        let Some(record) = record else {
            return Ok(None);
        };
        if max_object_bytes.is_some_and(|limit| record.length > limit) {
            return Ok(None);
        }

        enum Prepared {
            Ready(CacheMeta, Vec<BlockRef>, usize, Bytes),
            BusyOrTimeout,
            MissingOrCorrupt,
        }

        let prepared = match (self.blocks.pin_all(&record.blocks), record.decode()) {
            (PinAllOutcome::Busy, Ok(_)) => Prepared::BusyOrTimeout,
            (PinAllOutcome::Missing, _) | (_, Err(_)) => Prepared::MissingOrCorrupt,
            (PinAllOutcome::Pinned(blocks), Ok(meta)) => {
                let prefetch_idx = if first_block_index < blocks.len() {
                    first_block_index
                } else {
                    0
                };
                match blocks.get(prefetch_idx) {
                    Some(block) if block.is_memory() => {
                        match block.read(&self.blocks).await {
                            Some(first) => Prepared::Ready(meta, blocks, prefetch_idx, first),
                            None => Prepared::MissingOrCorrupt,
                        }
                    }
                    Some(block) => match self.hits.clone().try_acquire_owned() {
                        Ok(permit) => {
                            let res =
                                tokio::time::timeout(FIRST_BLOCK_BUDGET, block.read(&self.blocks))
                                    .await;
                            drop(permit);
                            match res {
                                Ok(Some(first)) => {
                                    Prepared::Ready(meta, blocks, prefetch_idx, first)
                                }
                                Ok(None) => Prepared::MissingOrCorrupt,
                                Err(_) => Prepared::BusyOrTimeout,
                            }
                        }
                        Err(_) => Prepared::BusyOrTimeout,
                    },
                    None => Prepared::Ready(meta, blocks, 0, Bytes::new()),
                }
            }
        };

        match prepared {
            Prepared::Ready(meta, blocks, prefetch_idx, first) => {
                if resource.is_some_and(|stamp| !stamp.is_current()) {
                    return Ok(None);
                }
                let mut optional_blocks: Vec<Option<BlockRef>> =
                    blocks.into_iter().map(Some).collect();
                let prefetched = (!optional_blocks.is_empty()).then(|| {
                    optional_blocks[prefetch_idx] = None;
                    (prefetch_idx, first)
                });
                let hit = Hit {
                    storage: self,
                    blocks: optional_blocks,
                    block_keys: record.blocks,
                    prefetched,
                    transient: None,
                    offset: 0,
                    end: record.length,
                    length: record.length,
                    id: record.id,
                };
                Ok(Some((meta, Box::new(hit))))
            }
            Prepared::BusyOrTimeout => Ok(None),
            Prepared::MissingOrCorrupt => {
                let mut index = self
                    .index
                    .lock()
                    .expect("OFC HTTP cache index lock poisoned");
                if index
                    .entries
                    .peek(compact)
                    .is_some_and(|entry| entry.revision() == record.revision())
                {
                    index.remove(compact);
                }
                Ok(None)
            }
        }
    }

    async fn lookup_remote(
        &'static self,
        compact: &CompactCacheKey,
        max_bytes: usize,
        resource: Option<ResourceStamp>,
    ) -> Result<Option<(CacheMeta, HitHandler)>> {
        let Some(mesh) = self.mesh.as_ref().and_then(|lock| lock.get().cloned()) else {
            return Ok(None);
        };
        if !mesh.is_active() {
            return Ok(None);
        }
        let Ok(routes) = mesh.select_routes(&RouteFilter {
            channel: ChannelKind::CacheRpc,
            targets: None,
            max_rtt: Some(Duration::from_millis(20)),
            max_hops: 1,
            required_capability: Some(Capability::Cache),
        }) else {
            return Ok(None);
        };
        if routes.is_empty() {
            return Ok(None);
        }
        let targets = select_http_peers(mesh.node_id(), compact.primary, routes);
        let Ok(payload) = serde_json::to_vec(&HttpGetRequest {
            purge_sequence: resource.as_ref().map_or(0, |stamp| stamp.purge_sequence),
            primary: compact.primary,
            variance: compact.variance.as_deref().copied(),
            max_bytes,
        }) else {
            return Ok(None);
        };
        let payload = Bytes::from(payload);

        for candidate in targets.into_iter().flatten() {
            let resp = match mesh
                .invoke_rpc(
                    &candidate,
                    ChannelKind::CacheRpc,
                    RpcRequest {
                        service: HTTP_CACHE_SERVICE.to_owned(),
                        method: METHOD_GET.to_owned(),
                        payload: payload.clone(),
                        metadata: Default::default(),
                    },
                    PEER_GET_BUDGET,
                )
                .await
            {
                Ok(resp) => resp,
                Err(error) => {
                    tracing::debug!(peer = %candidate.destination, %error, "HTTP cache peer RPC failed");
                    continue;
                }
            };
            if resp.payload.is_empty() {
                continue;
            }
            let Some((mut meta, body)) = decode_http_response(
                resp.payload,
                compact.variance.as_deref().copied(),
                max_bytes,
            ) else {
                tracing::debug!(peer = %candidate.destination, "rejected invalid HTTP cache peer payload");
                continue;
            };
            if let Some(hit) = self
                .admit_remote_hit(compact, &mut meta, body, resource.as_ref())
                .await?
            {
                return Ok(Some((meta, hit)));
            }
            // If a local write invalidated this resource in-flight, do not fall back to a second peer.
            if resource.as_ref().is_some_and(|stamp| !stamp.is_current()) {
                return Ok(None);
            }
        }
        Ok(None)
    }

    async fn admit_remote_hit(
        &'static self,
        compact: &CompactCacheKey,
        meta: &mut CacheMeta,
        body: Bytes,
        resource: Option<&ResourceStamp>,
    ) -> Result<Option<HitHandler>> {
        if resource.is_some_and(|stamp| !stamp.is_current()) {
            return Ok(None);
        }
        let serialized_meta = meta.serialize()?;
        let length = body.len();
        let ns = key_namespace(compact);
        let mut staged = Vec::with_capacity(length.div_ceil(BLOCK_SIZE));
        let mut stage_ok = true;
        for offset in (0..length).step_by(BLOCK_SIZE) {
            let end = (offset + BLOCK_SIZE).min(length);
            if let Some(block) = self.blocks.stage(ns, body.slice(offset..end)).await {
                staged.push(block);
            } else {
                stage_ok = false;
                break;
            }
        }
        if stage_ok {
            let block_keys: Arc<[BlockKey]> = staged.iter().map(BlockRef::key).collect();
            let inserted_id = {
                let mut index = self
                    .index
                    .lock()
                    .expect("OFC HTTP cache index lock poisoned");
                if resource.is_some_and(|stamp| !stamp.is_current()) {
                    return Ok(None);
                }
                index.next += 1;
                let id = CacheEntryId::new(index.next);
                let record = Record {
                    local_only: false,
                    id,
                    revision: 0,
                    metadata: Arc::new(serialized_meta),
                    blocks: block_keys.clone(),
                    length,
                    route_id: resource.map_or(0, |stamp| stamp.id.route),
                    target: resource.map_or_else(|| Arc::from(""), |stamp| stamp.target.clone()),
                    resource: resource.map(|stamp| stamp.id),
                };
                index.insert(compact.clone(), record).then_some(id)
            };
            if let Some(id) = inserted_id {
                meta.extensions_mut().insert(Revision { id, number: 0 });
                meta.extensions_mut().insert(RemoteMeshHit);
                let first = if length == 0 {
                    Bytes::new()
                } else {
                    body.slice(..length.min(BLOCK_SIZE))
                };
                let mut optional_blocks: Vec<Option<BlockRef>> =
                    staged.into_iter().map(Some).collect();
                let prefetched = (!optional_blocks.is_empty()).then(|| {
                    optional_blocks[0] = None;
                    (0, first)
                });
                return Ok(Some(Box::new(Hit {
                    storage: self,
                    blocks: optional_blocks,
                    block_keys,
                    prefetched,
                    transient: None,
                    offset: 0,
                    end: length,
                    length,
                    id,
                })));
            }
        }
        if resource.is_some_and(|stamp| !stamp.is_current()) {
            return Ok(None);
        }
        meta.extensions_mut().insert(RemoteMeshHit);
        Ok(Some(Box::new(Hit {
            storage: self,
            blocks: Vec::new(),
            block_keys: Arc::from([]),
            prefetched: None,
            transient: Some(body),
            offset: 0,
            end: length,
            length,
            id: CacheEntryId::new(0),
        })))
    }

    async fn serve_peer_get(
        &'static self,
        compact: CompactCacheKey,
        max_bytes: usize,
        purge_sequence: u64,
    ) -> Option<Bytes> {
        let _permit = self.peer_gets.clone().try_acquire_owned().ok()?;
        let (blocks, length, metadata) = {
            let mut index = self
                .index
                .lock()
                .expect("OFC HTTP cache index lock poisoned");
            let lookup_key = if index.entries.peek(&compact).is_some() {
                Some(compact)
            } else if let Some(want_var) = compact.variance.as_deref().copied() {
                // Fall back to the primary slot (variance = None) when the requested Vary variant
                // happened to be cached first on this peer.
                let primary_key = CompactCacheKey {
                    primary: compact.primary,
                    variance: None,
                    user_tag: compact.user_tag.clone(),
                };
                index
                    .entries
                    .peek(&primary_key)
                    .and_then(|entry| {
                        CacheMeta::deserialize(&entry.metadata.0, &entry.metadata.1).ok()
                    })
                    .is_some_and(|meta| meta.variance() == Some(want_var))
                    .then_some(primary_key)
            } else {
                None
            }?;
            let route_id = index.entries.peek(&lookup_key)?.route_id;
            if index.sequence(route_id) != purge_sequence {
                return None;
            }
            let entry = index.entries.get(&lookup_key)?;
            if entry.local_only
                || entry.length > max_bytes
                || entry.blocks.len() > max_bytes.div_ceil(BLOCK_SIZE)
            {
                return None;
            }
            (
                entry.blocks.clone(),
                entry.length,
                entry.metadata.clone(),
            )
        };
        let meta = CacheMeta::deserialize(&metadata.0, &metadata.1).ok()?;
        if !super::response_allows_distributed(meta.response_header()) {
            return None;
        }
        let now = SystemTime::now();
        let remaining_ttl_ms = meta
            .fresh_until()
            .duration_since(now)
            .ok()?
            .as_millis()
            .min(u64::MAX as u128) as u64;
        if remaining_ttl_ms == 0 {
            return None;
        }
        let age_ms = meta.age().as_millis().min(u64::MAX as u128) as u64;
        let mut out = WireHttpMeta {
            meta_internal: &metadata.0,
            meta_header: &metadata.1,
            remaining_ttl_ms,
            age_ms,
            stale_while_revalidate_sec: meta.stale_while_revalidate_sec(),
            stale_if_error_sec: meta.stale_if_error_sec(),
            variance: meta.variance(),
        }
        .start_response(length)?;
        // A disk read can block. Keep only the wire bytes, not both header representations.
        drop(meta);
        drop(metadata);
        let expected_len = out.len() + length;
        let out = tokio::time::timeout(PEER_GET_BUDGET, async move {
            for key in blocks.iter() {
                let block = self.blocks.read_local(*key).await?;
                out.extend_from_slice(&block);
            }
            (out.len() == expected_len).then_some(out)
        })
        .await
        .ok()??;

        Some(out.freeze())
    }
}

#[async_trait]
impl Storage for HttpStorage {
    async fn lookup(
        &'static self,
        key: &CacheKey,
        _: &SpanHandle,
    ) -> Result<Option<(CacheMeta, HitHandler)>> {
        let policy = key.extensions.get::<LookupPolicy>().copied();
        let resource = key.extensions.get::<ResourceStamp>().cloned();
        let compact = key.to_compact();
        if let Some(hit) = self
            .lookup_local(
                &compact,
                policy.map(|p| p.max_object_bytes),
                policy.map_or(0, |p| p.first_block_index),
                resource.as_ref(),
            )
            .await?
        {
            return Ok(Some(hit));
        }
        if !policy.is_some_and(|p| p.distributed_allowed) || !self.distributed_enabled() {
            return Ok(None);
        }
        let max_bytes = policy
            .map_or(MAX_DISTRIBUTED_OBJECT_BYTES, |p| p.max_object_bytes)
            .min(MAX_DISTRIBUTED_OBJECT_BYTES);
        if max_bytes == 0 {
            return Ok(None);
        }
        self.lookup_remote(&compact, max_bytes, resource).await
    }

    async fn get_miss_handler(
        &'static self,
        key: &CacheKey,
        meta: &CacheMeta,
        _: &SpanHandle,
    ) -> Result<MissHandler> {
        let resource = key.extensions.get::<ResourceStamp>().cloned();
        let local_only = key.user_tag == "local";
        let key = key.to_compact();
        let admission = self.reserve_fill(
            key.clone(),
            meta.serialize()?,
            meta.headers()
                .get(http::header::CONTENT_LENGTH)
                .and_then(|value| value.to_str().ok()?.parse().ok()),
            local_only,
            resource,
        );
        Ok(Box::new(Miss::new(self, key, admission)))
    }

    async fn purge(
        &'static self,
        target: PurgeTarget<'_>,
        _: PurgeType,
        _: &SpanHandle,
    ) -> Result<PurgeOutcome> {
        let key = target.key();
        let mut index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        if let PurgeTarget::Exact(entry) = target {
            if !index
                .entries
                .peek(key)
                .is_some_and(|record| Some(record.id) == entry.entry_id())
            {
                return Ok(PurgeOutcome::NotFound);
            }
        } else {
            index.pending.remove(key);
        }
        Ok(index.remove(key).map_or(PurgeOutcome::NotFound, |record| {
            PurgeOutcome::Purged(Some(record.id))
        }))
    }

    async fn expire(
        &'static self,
        target: PurgeTarget<'_>,
        _: &SpanHandle,
    ) -> Result<PurgeOutcome> {
        let key = target.key();
        let mut index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        let Some(mut record) = index.entries.peek(key).cloned() else {
            return Ok(PurgeOutcome::NotFound);
        };
        if let PurgeTarget::Exact(entry) = target {
            if Some(record.id) != entry.entry_id() {
                return Ok(PurgeOutcome::NotFound);
            }
        }
        let mut meta = record.decode()?;
        meta.expire_at(SystemTime::now());
        record.metadata = Arc::new(meta.serialize()?);
        record.revision += 1;
        index.pending.remove(key);
        if index.insert(key.clone(), record) {
            Ok(PurgeOutcome::Expired)
        } else {
            Ok(index.remove(key).map_or(PurgeOutcome::NotFound, |record| {
                PurgeOutcome::Purged(Some(record.id))
            }))
        }
    }

    async fn update_meta(
        &'static self,
        key: &CacheKey,
        meta: &CacheMeta,
        _: &SpanHandle,
    ) -> Result<bool> {
        let key = key.to_compact();
        let metadata = meta.serialize()?;
        let mut index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        let Some(mut record) = index.entries.peek(&key).cloned() else {
            return Ok(false);
        };
        if meta.extensions().get::<Revision>() != Some(&record.revision()) {
            return Ok(false);
        }
        record.metadata = Arc::new(metadata);
        record.revision += 1;
        Ok(index.insert(key, record))
    }

    fn as_any(&self) -> &(dyn Any + Send + Sync + 'static) {
        self
    }
}

struct Admission {
    local_only: bool,
    id: CacheEntryId,
    metadata: (Vec<u8>, Vec<u8>),
    declared_length: Option<usize>,
    resource: Option<ResourceStamp>,
    started: Instant,
    _permit: OwnedSemaphorePermit,
}

struct Miss {
    storage: &'static HttpStorage,
    key: CompactCacheKey,
    admission: Option<Admission>,
    blocks: Vec<BlockRef>,
    pending: BytesMut,
    length: usize,
}

impl Miss {
    fn new(
        storage: &'static HttpStorage,
        key: CompactCacheKey,
        admission: Option<Admission>,
    ) -> Self {
        Self {
            storage,
            key,
            admission,
            blocks: Vec::new(),
            pending: BytesMut::new(),
            length: 0,
        }
    }

    fn cancel(&mut self) {
        if let Some(admission) = self.admission.take() {
            let mut index = self
                .storage
                .index
                .lock()
                .expect("OFC HTTP cache index lock poisoned");
            index.take_fill(&self.key, admission.id);
        }
        self.blocks.clear();
        self.pending = BytesMut::new();
    }

    async fn stage(&mut self, bytes: Bytes) {
        let namespace = key_namespace(&self.key);
        if let Some(block) = self.storage.blocks.stage(namespace, bytes).await {
            self.blocks.push(block);
        } else {
            self.cancel();
        }
    }

    async fn append(&mut self, mut data: Bytes) {
        if self
            .admission
            .as_ref()
            .is_none_or(|admission| admission.started.elapsed() > MAX_FILL_DURATION)
        {
            self.cancel();
            return;
        }
        self.length += data.len();
        while !data.is_empty() && self.admission.is_some() {
            let count = data.len().min(BLOCK_SIZE - self.pending.len());
            self.pending.extend_from_slice(&data[..count]);
            data.advance(count);
            if self.pending.len() == BLOCK_SIZE {
                let block = self.pending.split().freeze();
                self.stage(block).await;
            }
        }
    }
}

impl Drop for Miss {
    fn drop(&mut self) {
        self.cancel();
    }
}

#[async_trait]
impl HandleMiss for Miss {
    async fn write_body(&mut self, data: Bytes, _eof: bool) -> Result<()> {
        self.append(data).await;
        Ok(())
    }

    async fn finish(mut self: Box<Self>) -> Result<MissFinishType> {
        if self.admission.is_some() && !self.pending.is_empty() {
            let remaining = self.pending.split().freeze();
            self.stage(remaining).await;
        }
        let Some(admission) = self.admission.take() else {
            return Err(Error::explain(
                InternalError,
                "OFC HTTP cache admission unavailable",
            ));
        };
        let mut index = self
            .storage
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        if !index.take_fill(&self.key, admission.id)
            || admission
                .resource
                .as_ref()
                .is_some_and(|stamp| !stamp.is_current())
        {
            return Err(Error::explain(
                InternalError,
                "OFC HTTP cache admission was superseded",
            ));
        }
        if admission
            .declared_length
            .is_some_and(|length| length != self.length)
            || !index.insert(
                self.key.clone(),
                Record {
                    local_only: admission.local_only,
                    id: admission.id,
                    revision: 0,
                    metadata: Arc::new(admission.metadata),
                    blocks: self.blocks.iter().map(BlockRef::key).collect(),
                    length: self.length,
                    route_id: admission.resource.as_ref().map_or(0, |stamp| stamp.id.route),
                    target: admission
                        .resource
                        .as_ref()
                        .map_or_else(|| Arc::from(""), |stamp| stamp.target.clone()),
                    resource: admission.resource.map(|stamp| stamp.id),
                },
            )
        {
            return Err(Error::explain(
                InternalError,
                "OFC HTTP cache object was incomplete or exceeded the index budget",
            ));
        }
        Ok(MissFinishType::Created(self.length))
    }

    fn entry_id(&self) -> Option<CacheEntryId> {
        self.admission.as_ref().map(|admission| admission.id)
    }
}

struct Hit {
    storage: &'static HttpStorage,
    blocks: Vec<Option<BlockRef>>,
    block_keys: Arc<[BlockKey]>,
    prefetched: Option<(usize, Bytes)>,
    transient: Option<Bytes>,
    offset: usize,
    end: usize,
    length: usize,
    id: CacheEntryId,
}

#[async_trait]
impl HandleHit for Hit {
    async fn read_body(&mut self) -> Result<Option<Bytes>> {
        if self.offset == self.end {
            return Ok(None);
        }
        if let Some(transient) = self.transient.as_ref() {
            let start = self.offset;
            let end = (start + BLOCK_SIZE).min(self.end);
            self.offset = end;
            return Ok(Some(transient.slice(start..end)));
        }
        let index = self.offset / BLOCK_SIZE;
        let bytes = if let Some((_, bytes)) = self
            .prefetched
            .as_ref()
            .filter(|(prefetched_idx, _)| *prefetched_idx == index)
        {
            bytes.clone()
        } else if let Some(block) = self.blocks[index].as_ref().filter(|b| b.is_memory()) {
            block
                .read(&self.storage.blocks)
                .await
                .ok_or_else(|| Error::explain(InternalError, "OFC HTTP cache block is unreadable"))?
        } else {
            let _permit = self
                .storage
                .hits
                .acquire()
                .await
                .map_err(|_| Error::explain(InternalError, "OFC HTTP cache closed"))?;
            if let Some(block) = self.blocks[index].as_ref() {
                block.read(&self.storage.blocks).await
            } else {
                self.storage.blocks.read_local(self.block_keys[index]).await
            }
            .ok_or_else(|| Error::explain(InternalError, "OFC HTTP cache block is unreadable"))?
        };
        let start = self.offset % BLOCK_SIZE;
        let count = (self.end - self.offset).min(bytes.len() - start);
        self.offset += count;
        let block_end = ((index + 1) * BLOCK_SIZE).min(self.length);
        if self.offset >= block_end {
            self.blocks[index] = None;
            if self
                .prefetched
                .as_ref()
                .is_some_and(|(prefetched_idx, _)| *prefetched_idx == index)
            {
                self.prefetched = None;
            }
        }
        Ok(Some(bytes.slice(start..start + count)))
    }

    async fn finish(
        self: Box<Self>,
        _: &'static (dyn Storage + Sync),
        _: &CacheKey,
        _: &SpanHandle,
    ) -> Result<()> {
        Ok(())
    }

    fn can_seek(&self) -> bool {
        true
    }

    fn seek(&mut self, start: usize, end: Option<usize>) -> Result<()> {
        let end = end.unwrap_or(self.length);
        if start > end || end > self.length {
            return Err(Error::explain(
                InternalError,
                "invalid OFC HTTP cache range",
            ));
        }
        self.offset = start;
        self.end = end;
        if self.transient.is_some() {
            return Ok(());
        }
        let keep_start = start / BLOCK_SIZE;
        let keep_end = if start == end {
            keep_start
        } else {
            end.div_ceil(BLOCK_SIZE)
        };
        for (idx, slot) in self.blocks.iter_mut().enumerate() {
            if idx < keep_start || idx >= keep_end {
                *slot = None;
            }
        }
        if self
            .prefetched
            .as_ref()
            .is_some_and(|(idx, _)| *idx < keep_start || *idx >= keep_end)
        {
            self.prefetched = None;
        }
        Ok(())
    }

    fn entry_id(&self) -> Option<CacheEntryId> {
        self.transient.is_none().then_some(self.id)
    }

    fn as_any(&self) -> &(dyn Any + Send + Sync) {
        self
    }

    fn as_any_mut(&mut self) -> &mut (dyn Any + Send + Sync) {
        self
    }
}

fn key_namespace(key: &CompactCacheKey) -> u64 {
    let namespace = u64::from_le_bytes(
        key.primary[..8]
            .try_into()
            .expect("fixed-size HTTP cache key"),
    );
    // Page project IDs are positive signed database identifiers.
    namespace | (1 << 63)
}

#[derive(Serialize, Deserialize)]
struct HttpGetRequest {
    purge_sequence: u64,
    primary: [u8; 16],
    variance: Option<[u8; 16]>,
    max_bytes: usize,
}

struct WireHttpMeta<'a> {
    meta_internal: &'a [u8],
    meta_header: &'a [u8],
    remaining_ttl_ms: u64,
    age_ms: u64,
    stale_while_revalidate_sec: u32,
    stale_if_error_sec: u32,
    variance: Option<[u8; 16]>,
}

impl<'a> WireHttpMeta<'a> {
    fn start_response(&self, body_len: usize) -> Option<BytesMut> {
        let internal_len = u32::try_from(self.meta_internal.len()).ok()?;
        let header_len = u32::try_from(self.meta_header.len()).ok()?;
        let total = 1usize
            + 8
            + 8
            + 4
            + 4
            + 1
            + self.variance.map_or(0, |_| 16)
            + 4
            + self.meta_internal.len()
            + 4
            + self.meta_header.len();
        if total > MAX_WIRE_META_BYTES {
            return None;
        }
        let mut out = BytesMut::with_capacity(4 + total + body_len);
        out.put_u32(total as u32);
        out.put_u8(WIRE_HTTP_META_VERSION);
        out.put_u64(self.remaining_ttl_ms);
        out.put_u64(self.age_ms);
        out.put_u32(self.stale_while_revalidate_sec);
        out.put_u32(self.stale_if_error_sec);
        match self.variance {
            Some(var) => {
                out.put_u8(1);
                out.extend_from_slice(&var);
            }
            None => out.put_u8(0),
        }
        out.put_u32(internal_len);
        out.extend_from_slice(self.meta_internal);
        out.put_u32(header_len);
        out.extend_from_slice(self.meta_header);
        Some(out)
    }

    fn decode_binary(mut buf: &'a [u8]) -> Option<Self> {
        let version = take_u8(&mut buf)?;
        if version != WIRE_HTTP_META_VERSION {
            return None;
        }
        let remaining_ttl_ms = take_u64(&mut buf)?;
        let age_ms = take_u64(&mut buf)?;
        let stale_while_revalidate_sec = take_u32(&mut buf)?;
        let stale_if_error_sec = take_u32(&mut buf)?;
        let has_variance = take_u8(&mut buf)?;
        let variance = match has_variance {
            0 => None,
            1 => {
                let raw = take_slice(&mut buf, 16)?;
                Some(raw.try_into().ok()?)
            }
            _ => return None,
        };
        let internal_len = usize::try_from(take_u32(&mut buf)?).ok()?;
        let meta_internal = take_slice(&mut buf, internal_len)?;
        let header_len = usize::try_from(take_u32(&mut buf)?).ok()?;
        let meta_header = take_slice(&mut buf, header_len)?;
        if !buf.is_empty() {
            return None;
        }
        Some(Self {
            meta_internal,
            meta_header,
            remaining_ttl_ms,
            age_ms,
            stale_while_revalidate_sec,
            stale_if_error_sec,
            variance,
        })
    }
}

fn take_u8(buf: &mut &[u8]) -> Option<u8> {
    let (&byte, rest) = buf.split_first()?;
    *buf = rest;
    Some(byte)
}

fn take_u32(buf: &mut &[u8]) -> Option<u32> {
    let raw: [u8; 4] = take_slice(buf, 4)?.try_into().ok()?;
    Some(u32::from_be_bytes(raw))
}

fn take_u64(buf: &mut &[u8]) -> Option<u64> {
    let raw: [u8; 8] = take_slice(buf, 8)?.try_into().ok()?;
    Some(u64::from_be_bytes(raw))
}

fn take_slice<'a>(buf: &mut &'a [u8], len: usize) -> Option<&'a [u8]> {
    if buf.len() < len {
        return None;
    }
    let (head, tail) = buf.split_at(len);
    *buf = tail;
    Some(head)
}

struct HttpCacheRpc(&'static HttpStorage);

#[async_trait]
impl RpcHandler for HttpCacheRpc {
    async fn handle_rpc(
        &self,
        _peer_id: &str,
        request: RpcRequest,
    ) -> std::result::Result<RpcResponse, MeshError> {
        if request.service != HTTP_CACHE_SERVICE {
            return Err(MeshError::Unsupported(format!(
                "unknown service {}",
                request.service
            )));
        }
        match request.method.as_str() {
            METHOD_GET => {
                if !self.0.distributed_enabled() {
                    return Ok(RpcResponse {
                        payload: Bytes::new(),
                        metadata: Default::default(),
                    });
                }
                if request.payload.len() > MAX_GET_REQUEST_BYTES {
                    return Err(MeshError::InvalidRoute(
                        "HTTP cache get request too large".into(),
                    ));
                }
                let req: HttpGetRequest = serde_json::from_slice(&request.payload)
                    .map_err(|err| MeshError::InvalidRoute(err.to_string()))?;
                let max_bytes = req.max_bytes.min(MAX_DISTRIBUTED_OBJECT_BYTES);
                if max_bytes == 0 {
                    return Ok(RpcResponse {
                        payload: Bytes::new(),
                        metadata: Default::default(),
                    });
                }
                let compact = CompactCacheKey {
                    primary: req.primary,
                    variance: req.variance.map(Box::new),
                    user_tag: Box::from(""),
                };
                let payload = self
                    .0
                    .serve_peer_get(compact, max_bytes, req.purge_sequence)
                    .await
                    .unwrap_or_default();
                Ok(RpcResponse {
                    payload,
                    metadata: Default::default(),
                })
            }
            METHOD_INVALIDATE => {
                let keys = invalidation::decode(&request.payload)?;
                let mut index = self
                    .0
                    .index
                    .lock()
                    .expect("OFC HTTP cache index lock poisoned");
                for id in keys {
                    index.invalidate_resource(id);
                }
                Ok(RpcResponse {
                    payload: Bytes::new(),
                    metadata: Default::default(),
                })
            }
            other => Err(MeshError::Unsupported(format!(
                "unknown HTTP cache method {other}"
            ))),
        }
    }
}

fn decode_http_response(
    payload: Bytes,
    expected_variance: Option<[u8; 16]>,
    max_bytes: usize,
) -> Option<(CacheMeta, Bytes)> {
    if payload.len() < 4 {
        return None;
    }
    let meta_len = u32::from_be_bytes([payload[0], payload[1], payload[2], payload[3]]) as usize;
    if meta_len == 0 || meta_len > MAX_WIRE_META_BYTES || payload.len() < 4 + meta_len {
        return None;
    }
    let body = payload.slice(4 + meta_len..);
    if body.len() > max_bytes {
        return None;
    }
    let wire = WireHttpMeta::decode_binary(&payload[4..4 + meta_len])?;
    if wire.remaining_ttl_ms == 0 || wire.meta_header.is_empty() {
        return None;
    }
    if expected_variance.is_some() && wire.variance != expected_variance {
        return None;
    }
    let decoded = CacheMeta::deserialize(wire.meta_internal, wire.meta_header).ok()?;
    let header = decoded.response_header_copy();
    if !super::response_allows_distributed(&header) {
        return None;
    }
    if let Some(cl) = header
        .headers
        .get(http::header::CONTENT_LENGTH)
        .and_then(|v| v.to_str().ok()?.parse::<usize>().ok())
    {
        if cl != body.len() {
            return None;
        }
    }
    let now = SystemTime::now();
    let fresh_until = now.checked_add(Duration::from_millis(wire.remaining_ttl_ms))?;
    let mut meta = CacheMeta::new(
        fresh_until,
        now,
        wire.stale_while_revalidate_sec,
        wire.stale_if_error_sec,
        header,
    );
    if let Some(epoch) = now.checked_sub(Duration::from_millis(wire.age_ms)) {
        meta.set_epoch_override(epoch.max(UNIX_EPOCH));
    }
    if let Some(variance) = wire.variance {
        meta.set_variance_key(variance);
    }
    Some((meta, body))
}

#[cfg(test)]
mod tests {
    use super::*;
    use openflare_mesh::RouteCandidate;
    use pingora::cache::trace::Span;
    use pingora_http::ResponseHeader;
    use sha2::{Digest, Sha256};

    fn local_storage(blocks: Arc<ofc::Cache>) -> &'static HttpStorage {
        Box::leak(Box::new(HttpStorage::new(blocks, None, None)))
    }

    #[tokio::test]
    async fn long_lived_responses_keep_their_deadline_and_follow_lru_under_pressure() {
        let storage = local_storage(Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 1,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        )));
        let trace = Span::inactive().handle();
        let day = Duration::from_secs(86400);
        let now = SystemTime::now();
        let meta = CacheMeta::new(
            now + 4 * day,
            now - 3 * day,
            0,
            0,
            ResponseHeader::build(200, None).unwrap(),
        );
        let store = async |key: &CacheKey| {
            let mut fill = storage.get_miss_handler(key, &meta, &trace).await.unwrap();
            fill.write_body(Bytes::from_static(b"asset"), true)
                .await
                .unwrap();
            fill.finish().await.unwrap();
        };
        let [a, b, c] = ["a", "b", "c"].map(|name| CacheKey::new(name, ""));
        store(&a).await;
        store(&b).await;
        // Limit the index to two responses, then make A more recent than B.
        {
            let mut index = storage.index.lock().unwrap();
            index.max_bytes = index.used;
        }
        let (hit, _) = storage.lookup(&a, &trace).await.unwrap().unwrap();
        assert!(hit.is_fresh(now));
        assert!(!hit.is_fresh(now + 5 * day));
        store(&c).await;
        assert!(storage.lookup(&a, &trace).await.unwrap().is_some());
        assert!(storage.lookup(&b, &trace).await.unwrap().is_none());
        assert!(storage.lookup(&c, &trace).await.unwrap().is_some());
    }

    #[tokio::test]
    async fn invalidation_fences_in_flight_fills_and_revalidation() {
        let blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 1,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        let storage = local_storage(blocks);
        let trace = Span::inactive().handle();
        let key = CacheKey::new("test", "");
        let compact = key.to_compact();
        let target = PurgeTarget::Active(&compact);
        let now = SystemTime::now();
        let meta = CacheMeta::new(
            now + Duration::from_secs(60),
            now,
            0,
            0,
            ResponseHeader::build(200, None).unwrap(),
        );
        let mut old = storage.get_miss_handler(&key, &meta, &trace).await.unwrap();
        old.write_body(Bytes::from_static(b"old"), true)
            .await
            .unwrap();
        storage
            .purge(target, PurgeType::Invalidation, &trace)
            .await
            .unwrap();
        assert!(old.finish().await.is_err());
        assert!(storage.lookup(&key, &trace).await.unwrap().is_none());

        let mut fill = storage.get_miss_handler(&key, &meta, &trace).await.unwrap();
        fill.write_body(Bytes::from_static(b"current"), true)
            .await
            .unwrap();
        fill.finish().await.unwrap();
        let (before, _) = storage.lookup(&key, &trace).await.unwrap().unwrap();
        assert_eq!(
            storage.expire(target, &trace).await.unwrap(),
            PurgeOutcome::Expired
        );
        assert!(!storage.update_meta(&key, &before, &trace).await.unwrap());
        let (after, mut hit) = storage.lookup(&key, &trace).await.unwrap().unwrap();
        assert!(after.fresh_until() < before.fresh_until());
        assert_eq!(
            hit.read_body().await.unwrap().unwrap(),
            Bytes::from_static(b"current")
        );
    }

    #[tokio::test]
    async fn write_invalidates_all_resource_variants_and_fences_older_reads() {
        let blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 1,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        let storage = local_storage(blocks);
        let trace = Span::inactive().handle();
        let now = SystemTime::now();
        let meta = CacheMeta::new(
            now + Duration::from_secs(60),
            now,
            0,
            0,
            ResponseHeader::build(200, None).unwrap(),
        );
        let id = [1; 16];
        let mut local = CacheKey::new("local", "");
        let mut variant = CacheKey::new("variant", "");
        let mut other = CacheKey::new("other site", "");
        let policy = LookupPolicy {
            max_object_bytes: 1 << 20,
            distributed_allowed: false,
            first_block_index: 0,
        };
        for (key, route) in [(&mut local, 1), (&mut variant, 1), (&mut other, 2)] {
            storage.bind_request(key, route, id, policy);
            let mut fill = storage.get_miss_handler(key, &meta, &trace).await.unwrap();
            fill.write_body(Bytes::from_static(b"old"), true)
                .await
                .unwrap();
            fill.finish().await.unwrap();
        }
        let mut older = CacheKey::new("older request", "");
        storage.bind_request(&mut older, 1, id, policy);
        let mut pre_write = storage
            .get_miss_handler(&local, &meta, &trace)
            .await
            .unwrap();
        pre_write
            .write_body(Bytes::from_static(b"stale"), true)
            .await
            .unwrap();
        storage.notify_write(1, id, true);
        assert!(pre_write.finish().await.is_err());
        assert!(storage.index.lock().unwrap().pending.is_empty());
        assert!(storage.lookup(&local, &trace).await.unwrap().is_none());
        assert!(storage.lookup(&variant, &trace).await.unwrap().is_none());
        assert!(storage.lookup(&other, &trace).await.unwrap().is_some());
        let mut delayed = storage
            .get_miss_handler(&older, &meta, &trace)
            .await
            .unwrap();
        delayed
            .write_body(Bytes::from_static(b"old"), true)
            .await
            .unwrap();
        assert!(delayed.finish().await.is_err());
        assert!(storage.lookup(&older, &trace).await.unwrap().is_none());
    }

    #[tokio::test]
    async fn corrupt_first_disk_block_is_a_cache_miss() {
        let directory = tempfile::tempdir().unwrap();
        let blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 0,
                ofc_disk_capacity_mib: 4,
                ofc_archive_capacity_mib: 0,
                ofc_disk_reserve_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        blocks.initialize_disk(directory.path()).await;
        let storage = local_storage(blocks);
        let trace = Span::inactive().handle();
        let key = CacheKey::new("test", "");
        let now = SystemTime::now();
        let meta = CacheMeta::new(
            now + Duration::from_secs(60),
            now,
            0,
            0,
            ResponseHeader::build(200, None).unwrap(),
        );
        let mut fill = storage.get_miss_handler(&key, &meta, &trace).await.unwrap();
        fill.write_body(Bytes::from_static(b"disk data"), true)
            .await
            .unwrap();
        fill.finish().await.unwrap();
        assert!(storage.lookup(&key, &trace).await.unwrap().is_some());
        let segment = directory.path().join("ofc/0000000000000000.ofc");
        std::fs::OpenOptions::new()
            .write(true)
            .open(segment)
            .unwrap()
            .set_len(0)
            .unwrap();
        assert!(storage.lookup(&key, &trace).await.unwrap().is_none());
        assert!(storage.index.lock().unwrap().entries.is_empty());
    }

    #[test]
    fn wire_meta_borrows_fields_and_reserves_the_body_at_the_size_limit() {
        // With variance the fixed fields occupy 50 bytes, excluding the length prefix.
        let header = vec![b'h'; MAX_WIRE_META_BYTES - 50];
        let mut meta = WireHttpMeta {
            meta_internal: &[1],
            meta_header: &header[1..],
            remaining_ttl_ms: 27,
            age_ms: 8,
            stale_while_revalidate_sec: 2,
            stale_if_error_sec: 6,
            variance: Some([9; 16]),
        };
        let frame = meta.start_response(BLOCK_SIZE).unwrap();
        assert_eq!(frame.len(), 4 + MAX_WIRE_META_BYTES);
        assert_eq!(&frame[..4], &(MAX_WIRE_META_BYTES as u32).to_be_bytes());
        assert!(frame.capacity() >= frame.len() + BLOCK_SIZE);
        let view = WireHttpMeta::decode_binary(&frame[4..]).unwrap();
        assert_eq!(view.variance, meta.variance);
        assert!(std::ptr::eq(view.meta_internal, &frame[50..51]));
        assert!(std::ptr::eq(view.meta_header, &frame[55..]));

        meta.meta_header = &header;
        assert!(meta.start_response(0).is_none());
    }

    #[tokio::test]
    async fn distributed_http_cache_cross_hits_enforces_limits_invalidates_and_toggles() {
        use crate::runtime::{
            performance::{NodePolicy, Settings},
            Listeners,
        };
        use openflare_mesh::{peer_entry_for_test, MeshConfig, NoopRelayHandler, RpcRouter, TransportKind};

        let raw_perf = include_str!("../../../tests/performance_policy.json");
        let base_settings: Settings = serde_json::from_str(raw_perf).unwrap();
        let perf_dir = tempfile::tempdir().unwrap();
        let dummy_listeners = Listeners::new("127.0.0.1:18080", None).unwrap();

        let perf_a = LivePolicy::new(NodePolicy {
            settings: Some(base_settings.clone()),
        });
        let perf_b = LivePolicy::new(NodePolicy {
            settings: Some(base_settings.clone()),
        });

        let blocks_a = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 2,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        let blocks_b = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 2,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));

        let mesh_lock_a: Arc<OnceLock<Arc<Mesh>>> = Arc::default();
        let mesh_lock_b: Arc<OnceLock<Arc<Mesh>>> = Arc::default();
        let storage_a: &'static HttpStorage = Box::leak(Box::new(HttpStorage::new(
            blocks_a,
            Some(mesh_lock_a.clone()),
            Some(perf_a.clone()),
        )));
        let storage_b: &'static HttpStorage = Box::leak(Box::new(HttpStorage::new(
            blocks_b,
            Some(mesh_lock_b.clone()),
            Some(perf_b.clone()),
        )));

        let cfg = MeshConfig {
            cache_transport: TransportKind::Grpc,
            compute_transport: TransportKind::Quic,
            tunnel_transport: TransportKind::Quic,
            bind_grpc: true,
            bind_quic: false,
        };
        let mesh_a = Mesh::bind("node-a", 0, cfg.clone()).unwrap();
        let mesh_b = Mesh::bind("node-b", 0, cfg).unwrap();
        mesh_lock_a.set(mesh_a.clone()).ok().unwrap();
        mesh_lock_b.set(mesh_b.clone()).ok().unwrap();

        let router_a = Arc::new(RpcRouter::new().register(HTTP_CACHE_SERVICE, storage_a.rpc_handler()));
        let router_b = Arc::new(RpcRouter::new().register(HTTP_CACHE_SERVICE, storage_b.rpc_handler()));
        tokio::spawn(mesh_a.clone().run(router_a, Arc::new(NoopRelayHandler)));
        tokio::spawn(mesh_b.clone().run(router_b, Arc::new(NoopRelayHandler)));

        mesh_a
            .reconcile_peers(vec![peer_entry_for_test(&mesh_b).unwrap()])
            .await
            .unwrap();
        mesh_b
            .reconcile_peers(vec![peer_entry_for_test(&mesh_a).unwrap()])
            .await
            .unwrap();

        // Wait until `<20ms` route probe settles in both directions.
        tokio::time::timeout(Duration::from_secs(6), async {
            loop {
                let ok_a = mesh_a
                    .select_routes(&RouteFilter {
                        channel: ChannelKind::CacheRpc,
                        targets: None,
                        max_rtt: Some(Duration::from_millis(20)),
                        max_hops: 1,
                        required_capability: Some(Capability::Cache),
                    })
                    .is_ok();
                let ok_b = mesh_b
                    .select_routes(&RouteFilter {
                        channel: ChannelKind::CacheRpc,
                        targets: None,
                        max_rtt: Some(Duration::from_millis(20)),
                        max_hops: 1,
                        required_capability: Some(Capability::Cache),
                    })
                    .is_ok();
                if ok_a && ok_b {
                    break;
                }
                tokio::time::sleep(Duration::from_millis(30)).await;
            }
        })
        .await
        .expect("mesh peers ready");

        let trace = Span::inactive().handle();
        let resource = [7u8; 16];
        let allowed_policy = LookupPolicy {
            max_object_bytes: 256 << 10,
            distributed_allowed: true,
            first_block_index: 0,
        };

        // 1. Multi-block response with Vary + Content-Length on node-b -> node-a hits over mesh and admits locally.
        let large_body = Bytes::from(vec![b'k'; 96 << 10]);
        let mut resp_header = ResponseHeader::build(200, None).unwrap();
        resp_header
            .insert_header("Content-Length", large_body.len())
            .unwrap();
        resp_header.insert_header("Vary", "Accept-Encoding").unwrap();
        resp_header
            .insert_header("Cache-Control", "public, max-age=120")
            .unwrap();
        let now = SystemTime::now();
        let mut b_meta = CacheMeta::new(
            now + Duration::from_secs(90),
            now - Duration::from_secs(30),
            60,
            60,
            resp_header,
        );
        let var_key: [u8; 16] = [3u8; 16];
        b_meta.set_variance_key(var_key);

        let mut b_key = CacheKey::new("shared-asset", "");
        b_key.set_variance_key(var_key);
        storage_b.bind_request(&mut b_key, 10, resource, allowed_policy);
        let mut miss = storage_b.get_miss_handler(&b_key, &b_meta, &trace).await.unwrap();
        miss.write_body(large_body.clone(), true).await.unwrap();
        miss.finish().await.unwrap();

        // node-a with 32 KiB limit must miss (heterogeneous node size cap enforced).
        let mut a_small_key = CacheKey::new("shared-asset", "");
        a_small_key.set_variance_key(var_key);
        storage_a.bind_request(
            &mut a_small_key,
            10,
            resource,
            LookupPolicy {
                max_object_bytes: 32 << 10,
                distributed_allowed: true,
                first_block_index: 0,
            },
        );
        assert!(storage_a.lookup(&a_small_key, &trace).await.unwrap().is_none());

        // node-a with distributed_allowed=false (e.g. Cookie/Auth request) must miss.
        let mut a_priv_key = CacheKey::new("shared-asset", "");
        a_priv_key.set_variance_key(var_key);
        storage_a.bind_request(
            &mut a_priv_key,
            10,
            resource,
            LookupPolicy {
                max_object_bytes: 256 << 10,
                distributed_allowed: false,
                first_block_index: 0,
            },
        );
        assert!(storage_a.lookup(&a_priv_key, &trace).await.unwrap().is_none());

        // A peer which missed the command must not repopulate the purged node.
        let purge = CachePurgeCommand {
            route_id: 10,
            generation: 1,
            mode: "site".into(),
            ..Default::default()
        };
        assert_eq!(storage_a.apply_purge(&purge, None), Some(0));
        let mut isolated = CacheKey::new("shared-asset", "");
        isolated.set_variance_key(var_key);
        storage_a.bind_request(&mut isolated, 10, resource, allowed_policy);
        assert!(storage_a.lookup(&isolated, &trace).await.unwrap().is_none());
        assert_eq!(storage_b.apply_purge(&purge, None), Some(1));
        let mut refreshed = CacheKey::new("shared-asset", "");
        refreshed.set_variance_key(var_key);
        storage_b.bind_request(&mut refreshed, 10, resource, allowed_policy);
        let mut refill = storage_b.get_miss_handler(&refreshed, &b_meta, &trace).await.unwrap();
        refill.write_body(large_body.clone(), true).await.unwrap();
        refill.finish().await.unwrap();
        assert_eq!(storage_b.apply_purge(&purge, None), Some(0));

        // node-a with allowed_policy hits over mesh, reconstructs relative TTL & reads both blocks.
        let mut a_key = CacheKey::new("shared-asset", "");
        a_key.set_variance_key(var_key);
        storage_a.bind_request(&mut a_key, 10, resource, allowed_policy);
        let (hit_meta, mut hit) = storage_a
            .lookup(&a_key, &trace)
            .await
            .unwrap()
            .expect("node-a should hit node-b over mesh");
        assert!(hit_meta.extensions().get::<RemoteMeshHit>().is_some());
        assert_eq!(hit_meta.variance(), Some(var_key));
        let ttl_secs = hit_meta
            .fresh_until()
            .duration_since(SystemTime::now())
            .unwrap()
            .as_secs();
        assert!((80..=92).contains(&ttl_secs), "unexpected relative TTL: {ttl_secs}");
        let mut collected = Vec::new();
        while let Some(chunk) = hit.read_body().await.unwrap() {
            collected.extend_from_slice(&chunk);
        }
        assert_eq!(collected.len(), large_body.len());
        assert!(collected == large_body.as_ref());

        // Subsequent local hit on node-a no longer carries RemoteMeshHit.
        let (local_meta, _) = storage_a
            .lookup(&a_key, &trace)
            .await
            .unwrap()
            .expect("node-a should now hit locally");
        assert!(local_meta.extensions().get::<RemoteMeshHit>().is_none());

        // 1b. Primary Vary slot fallback + large 24 KiB headers over binary WireHttpMeta.
        let var_primary: [u8; 16] = [4u8; 16];
        let mut big_hdr = ResponseHeader::build(200, None).unwrap();
        big_hdr
            .insert_header("Cache-Control", "public, max-age=120")
            .unwrap();
        big_hdr.insert_header("Vary", "Accept-Encoding").unwrap();
        for i in 0..48 {
            big_hdr
                .append_header("X-Big-Meta", format!("entry-{i:02}-{}", "x".repeat(480)))
                .unwrap();
        }
        let mut primary_meta = CacheMeta::new(now + Duration::from_secs(120), now, 0, 0, big_hdr);
        primary_meta.set_variance_key(var_primary);
        let b_primary_key = CacheKey::new("vary-primary-slot", "");
        let mut b_primary_bound = b_primary_key.clone();
        storage_b.bind_request(&mut b_primary_bound, 10, [14u8; 16], allowed_policy);
        let mut pmiss = storage_b
            .get_miss_handler(&b_primary_bound, &primary_meta, &trace)
            .await
            .unwrap();
        pmiss
            .write_body(Bytes::from_static(b"primary-vary-body"), true)
            .await
            .unwrap();
        pmiss.finish().await.unwrap();

        // Request from node-a with explicit secondary variance key must hit node-b's primary slot.
        let mut a_secondary_key = CacheKey::new("vary-primary-slot", "");
        a_secondary_key.set_variance_key(var_primary);
        storage_a.bind_request(&mut a_secondary_key, 10, [14u8; 16], allowed_policy);
        let (vary_hit_meta, mut vary_hit) = storage_a
            .lookup(&a_secondary_key, &trace)
            .await
            .unwrap()
            .expect("secondary Vary key should hit primary slot over mesh");
        assert_eq!(vary_hit_meta.variance(), Some(var_primary));
        assert_eq!(
            vary_hit.read_body().await.unwrap().unwrap(),
            Bytes::from_static(b"primary-vary-body")
        );

        // 2. Security rejection: Set-Cookie / private responses stored on node-b never cross-hit.
        let mut secret_hdr = ResponseHeader::build(200, None).unwrap();
        secret_hdr.insert_header("Set-Cookie", "sid=1").unwrap();
        let secret_meta = CacheMeta::new(now + Duration::from_secs(60), now, 0, 0, secret_hdr);
        let mut b_secret = CacheKey::new("secret-cookie", "");
        storage_b.bind_request(&mut b_secret, 11, [8u8; 16], allowed_policy);
        let mut smiss = storage_b
            .get_miss_handler(&b_secret, &secret_meta, &trace)
            .await
            .unwrap();
        smiss.write_body(Bytes::from_static(b"secret"), true).await.unwrap();
        smiss.finish().await.unwrap();
        let mut a_secret = CacheKey::new("secret-cookie", "");
        storage_a.bind_request(&mut a_secret, 11, [8u8; 16], allowed_policy);
        assert!(storage_a.lookup(&a_secret, &trace).await.unwrap().is_none());

        // A cookie variant can occupy the primary slot. No peer may fetch that body.
        let mut cookie_header = ResponseHeader::build(200, None).unwrap();
        cookie_header.insert_header("Vary", "Cookie").unwrap();
        let mut cookie_meta =
            CacheMeta::new(now + Duration::from_secs(60), now, 0, 0, cookie_header);
        cookie_meta.set_variance_key(var_key);
        let mut cookie_key = CacheKey::new("cookie-variant", "");
        storage_b.bind_request(
            &mut cookie_key,
            11,
            [9; 16],
            LookupPolicy {
                distributed_allowed: false,
                ..allowed_policy
            },
        );
        let mut fill = storage_b
            .get_miss_handler(&cookie_key, &cookie_meta, &trace)
            .await
            .unwrap();
        fill.write_body(Bytes::from_static(b"local"), true)
            .await
            .unwrap();
        fill.finish().await.unwrap();
        assert!(storage_b
            .lookup(&cookie_key, &trace)
            .await
            .unwrap()
            .is_some());
        assert!(storage_b
            .serve_peer_get(cookie_key.to_compact(), 1024, 0)
            .await
            .is_none());

        // 3. Async write-invalidation broadcast removes locally admitted entry on node-a.
        storage_b.notify_write(10, resource, true);
        tokio::time::timeout(Duration::from_secs(2), async {
            loop {
                if storage_a.index.lock().unwrap().entries.peek(&a_key.to_compact()).is_none() {
                    break;
                }
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        })
        .await
        .expect("async invalidation should purge node-a");

        // A single-threaded burst exceeds the client's RPC permit count. All
        // keys must reach the peer without crossing the route boundary.
        let resources: Vec<_> = (0u128..257)
            .map(|i| ResourceKey {
                route: 17,
                target: i.to_be_bytes(),
            })
            .collect();
        let (stamps, unrelated) = {
            let mut index = storage_a.index.lock().unwrap();
            let stamps: Vec<_> = resources
                .iter()
                .map(|&id| index.stamp(id, Arc::from("")))
                .collect();
            let unrelated = index.stamp(
                ResourceKey {
                    route: 18,
                    ..resources[0]
                },
                Arc::from(""),
            );
            (stamps, unrelated)
        };
        storage_b.notify_write(resources[0].route, resources[0].target, true);
        for id in resources {
            storage_b.notify_write(id.route, id.target, true);
        }
        tokio::time::timeout(Duration::from_secs(2), async {
            while stamps.iter().any(ResourceStamp::is_current) {
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        })
        .await
        .expect("a burst must invalidate every resource on node-a");
        assert_eq!(
            stamps[0].counter.load(Ordering::Acquire),
            stamps[0].version + 1
        );
        assert!(unrelated.is_current());

        // 4. Disabling cache_distributed_enabled stops cross-node fetch without restart.
        let mut disabled_settings = base_settings;
        disabled_settings.cache.cache_distributed_enabled = false;
        assert!(!perf_a
            .reconcile(
                perf_dir.path(),
                &dummy_listeners,
                NodePolicy {
                    settings: Some(disabled_settings),
                },
            )
            .unwrap());
        let mut b_fresh = CacheKey::new("post-toggle", "");
        let mut public_hdr = ResponseHeader::build(200, None).unwrap();
        public_hdr
            .insert_header("Cache-Control", "public, max-age=60")
            .unwrap();
        let fresh_meta = CacheMeta::new(now + Duration::from_secs(60), now, 0, 0, public_hdr);
        storage_b.bind_request(&mut b_fresh, 12, [9u8; 16], allowed_policy);
        let mut fmiss = storage_b
            .get_miss_handler(&b_fresh, &fresh_meta, &trace)
            .await
            .unwrap();
        fmiss.write_body(Bytes::from_static(b"fresh"), true).await.unwrap();
        fmiss.finish().await.unwrap();

        let mut a_fresh = CacheKey::new("post-toggle", "");
        storage_a.bind_request(&mut a_fresh, 12, [9u8; 16], allowed_policy);
        assert!(storage_a.lookup(&a_fresh, &trace).await.unwrap().is_none());

        mesh_a.revoke();
        mesh_b.revoke();
    }

    #[tokio::test]
    async fn unrelated_write_burst_never_aborts_in_flight_fills_and_seek_unpins_unused_blocks() {
        let blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 1,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        let storage = local_storage(blocks);
        let trace = Span::inactive().handle();
        let policy = LookupPolicy {
            max_object_bytes: 1 << 20,
            distributed_allowed: false,
            first_block_index: 0,
        };
        let now = SystemTime::now();
        let meta = CacheMeta::new(
            now + Duration::from_secs(60),
            now,
            0,
            0,
            ResponseHeader::build(200, None).unwrap(),
        );

        let mut target = CacheKey::new("target-fill", "");
        storage.bind_request(&mut target, 100, [5; 16], policy);
        let mut fill = storage.get_miss_handler(&target, &meta, &trace).await.unwrap();
        let body = Bytes::from(vec![b'z'; BLOCK_SIZE * 3]);
        fill.write_body(body.clone(), true).await.unwrap();

        // Exceed 4,096 writes on completely unrelated resources before finishing the fill.
        for i in 0u64..4500 {
            let mut rid = [0u8; 16];
            rid[..8].copy_from_slice(&i.to_le_bytes());
            storage.notify_write(200, rid, false);
        }
        assert!(fill.finish().await.is_ok());

        let (_, mut hit) = storage.lookup(&target, &trace).await.unwrap().unwrap();
        hit.seek(BLOCK_SIZE * 2 + 10, Some(BLOCK_SIZE * 2 + 20))
            .unwrap();
        let hit_ref = hit.as_any().downcast_ref::<Hit>().unwrap();
        assert!(hit_ref.blocks[0].is_none());
        assert!(hit_ref.blocks[1].is_none());
        assert!(hit_ref.blocks[2].is_some());
        assert!(hit_ref.prefetched.is_none());
        assert_eq!(hit.read_body().await.unwrap().unwrap().len(), 10);
        assert!(hit.read_body().await.unwrap().is_none());
    }

    #[tokio::test]
    async fn busy_hit_semaphore_does_not_evict_healthy_local_record_and_memory_hits_stay_fast() {
        let mem_blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 1,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        let mem_storage = local_storage(mem_blocks);
        let trace = Span::inactive().handle();
        let mem_key = CacheKey::new("mem-hot", "");
        let now = SystemTime::now();
        let meta = CacheMeta::new(
            now + Duration::from_secs(60),
            now,
            0,
            0,
            ResponseHeader::build(200, None).unwrap(),
        );
        let mut fill = mem_storage.get_miss_handler(&mem_key, &meta, &trace).await.unwrap();
        fill.write_body(Bytes::from_static(b"mem-ok"), true)
            .await
            .unwrap();
        fill.finish().await.unwrap();

        // Memory-backed hits must bypass the disk `hits` semaphore completely.
        let _mem_permits = mem_storage.hits.acquire_many(64).await.unwrap();
        let _peer_permits = mem_storage.peer_gets.acquire_many(24).await.unwrap();
        let (_, mut mem_hit) = mem_storage
            .lookup(&mem_key, &trace)
            .await
            .unwrap()
            .expect("memory hit must not starve under disk hits saturation");
        assert_eq!(
            mem_hit.read_body().await.unwrap().unwrap(),
            Bytes::from_static(b"mem-ok")
        );

        let dir = tempfile::tempdir().unwrap();
        let disk_blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 0,
                ofc_disk_capacity_mib: 4,
                ofc_disk_reserve_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        disk_blocks.initialize_disk(dir.path()).await;
        let disk_storage = local_storage(disk_blocks);
        let disk_key = CacheKey::new("disk-healthy", "");
        let mut disk_fill = disk_storage
            .get_miss_handler(&disk_key, &meta, &trace)
            .await
            .unwrap();
        disk_fill
            .write_body(Bytes::from_static(b"disk-ok"), true)
            .await
            .unwrap();
        disk_fill.finish().await.unwrap();

        let disk_permits = disk_storage.hits.acquire_many(64).await.unwrap();
        assert!(disk_storage.lookup(&disk_key, &trace).await.unwrap().is_none());
        drop(disk_permits);
        assert!(disk_storage.lookup(&disk_key, &trace).await.unwrap().is_some());
    }

    #[tokio::test]
    async fn select_http_peers_uses_hrw_with_self_and_admit_remote_hit_serves_transient_body() {
        let route = |id: &str, rtt: u64| RouteCandidate {
            destination: id.to_owned(),
            first_hop: id.to_owned(),
            path: vec!["self".to_owned(), id.to_owned()],
            estimated_rtt: Duration::from_millis(rtt),
            hops: 1,
            transport: openflare_mesh::TransportKind::Grpc,
        };
        let routes = vec![
            route("peer-0", 1),
            route("peer-1", 2),
            route("peer-2", 3),
            route("peer-3", 4),
        ];

        // Find two primary keys: one where "owner-self" wins HRW, one where a remote peer wins.
        let mut owner_key = None;
        let mut remote_key = None;
        for i in 0u8..=255 {
            let mut k = CacheKey::new(format!("hrw-{i}"), "").to_compact();
            k.variance = Some(Box::new([i; 16]));
            let mut base = Sha256::new();
            base.update(b"openflare-http-cache-v1");
            base.update(k.primary);
            let score = |id: &str| -> [u8; 32] {
                let mut h = base.clone();
                h.update(id.as_bytes());
                h.finalize().into()
            };
            let self_score = score("owner-self");
            let max_peer = routes.iter().map(|r| score(&r.destination)).max().unwrap();
            if self_score >= max_peer && owner_key.is_none() {
                owner_key = Some(k);
            } else if self_score < max_peer && remote_key.is_none() {
                remote_key = Some(k);
            }
            if owner_key.is_some() && remote_key.is_some() {
                break;
            }
        }
        let owner_key = owner_key.expect("found self-owned HRW key");
        let mut remote_key = remote_key.expect("found peer-owned HRW key");

        let select =
            |key: &CompactCacheKey| select_http_peers("owner-self", key.primary, routes.clone());
        assert!(matches!(select(&owner_key), [Some(_), None]));
        let picked_a = select(&remote_key);
        assert!(matches!(picked_a, [Some(_), Some(_)]));
        remote_key.variance = Some(Box::new([99; 16]));
        let picked_b = select(&remote_key);
        // Variance does not split HRW routing.
        assert_eq!(picked_a, picked_b);

        // Zero-capacity storage cannot stage locally, yet admit_remote_hit still returns a transient
        // Hit supporting seek() and RemoteMeshHit tagging.
        let zero_blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 0,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        let storage = local_storage(zero_blocks);
        let now = SystemTime::now();
        let mut meta = CacheMeta::new(
            now + Duration::from_secs(60),
            now,
            0,
            0,
            ResponseHeader::build(200, None).unwrap(),
        );
        let payload = Bytes::from_static(b"0123456789abcdef");
        let mut hit = storage
            .admit_remote_hit(&remote_key, &mut meta, payload, None)
            .await
            .unwrap()
            .expect("transient Hit returned when local staging is unavailable");
        assert!(meta.extensions().get::<RemoteMeshHit>().is_some());
        assert!(hit.entry_id().is_none());
        hit.seek(4, Some(10)).unwrap();
        assert_eq!(
            hit.read_body().await.unwrap().unwrap(),
            Bytes::from_static(b"456789")
        );
        assert!(hit.read_body().await.unwrap().is_none());
    }

    #[tokio::test]
    async fn range_lookup_prefetches_target_block_and_index_scales_capacity() {
        let min_blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 1,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        assert_eq!(
            HttpStorage::new(min_blocks, None, None)
                .index
                .lock()
                .unwrap()
                .max_bytes,
            MIN_INDEX_BYTES
        );
        let mid_blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 64,
                ofc_disk_capacity_mib: 512,
                ofc_disk_reserve_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        assert_eq!(
            HttpStorage::new(mid_blocks, None, None)
                .index
                .lock()
                .unwrap()
                .max_bytes,
            9 * MIB
        );
        let max_blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 512,
                ofc_disk_capacity_mib: 4096,
                ofc_disk_reserve_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        assert_eq!(
            HttpStorage::new(max_blocks, None, None)
                .index
                .lock()
                .unwrap()
                .max_bytes,
            MAX_INDEX_BYTES
        );

        let blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 1,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        let storage = local_storage(blocks);
        let trace = Span::inactive().handle();
        let now = SystemTime::now();
        let meta = CacheMeta::new(
            now + Duration::from_secs(60),
            now,
            0,
            0,
            ResponseHeader::build(200, None).unwrap(),
        );

        let mut target = CacheKey::new("range-asset", "");
        storage.bind_request(
            &mut target,
            100,
            [6; 16],
            LookupPolicy {
                max_object_bytes: 1 << 20,
                distributed_allowed: false,
                first_block_index: 0,
            },
        );
        let mut fill = storage.get_miss_handler(&target, &meta, &trace).await.unwrap();
        let body = Bytes::from(vec![b'r'; BLOCK_SIZE * 3]);
        fill.write_body(body, true).await.unwrap();
        fill.finish().await.unwrap();

        let mut range_key = CacheKey::new("range-asset", "");
        storage.bind_request(
            &mut range_key,
            100,
            [6; 16],
            LookupPolicy {
                max_object_bytes: 1 << 20,
                distributed_allowed: false,
                first_block_index: 2,
            },
        );
        let (_, mut hit) = storage.lookup(&range_key, &trace).await.unwrap().unwrap();
        {
            let hit_ref = hit.as_any().downcast_ref::<Hit>().unwrap();
            assert_eq!(hit_ref.prefetched.as_ref().map(|(idx, _)| *idx), Some(2));
            assert!(hit_ref.blocks[2].is_none());
        }
        hit.seek(BLOCK_SIZE * 2 + 10, Some(BLOCK_SIZE * 2 + 20))
            .unwrap();
        let hit_ref = hit.as_any().downcast_ref::<Hit>().unwrap();
        assert_eq!(hit_ref.prefetched.as_ref().map(|(idx, _)| *idx), Some(2));
        assert_eq!(hit.read_body().await.unwrap().unwrap().len(), 10);
        assert!(hit.read_body().await.unwrap().is_none());
    }

    #[tokio::test]
    async fn active_purge_evicts_site_prefix_exact_and_fences_inflight_fills() {
        let blocks = Arc::new(ofc::Cache::new(
            ofc::Settings {
                ofc_memory_capacity_mib: 2,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            Default::default(),
        ));
        let storage = local_storage(blocks);
        let purger = storage.purger(Default::default());
        let trace = Span::inactive().handle();
        let now = SystemTime::now();
        let policy = LookupPolicy {
            max_object_bytes: 1 << 20,
            distributed_allowed: false,
            first_block_index: 0,
        };
        let make_meta = || {
            CacheMeta::new(
                now + Duration::from_secs(60),
                now,
                0,
                0,
                ResponseHeader::build(200, None).unwrap(),
            )
        };
        let put = |name: &'static str, route: u64, res: u8, target: &'static str| {
            let meta = make_meta();
            let local_trace = Span::inactive().handle();
            async move {
                let mut key = CacheKey::new(name, "");
                storage.bind_request_with_target(&mut key, route, [res; 16], target, policy);
                let mut fill = storage
                    .get_miss_handler(&key, &meta, &local_trace)
                    .await
                    .unwrap();
                fill.write_body(Bytes::from_static(b"ok"), true)
                    .await
                    .unwrap();
                fill.finish().await.unwrap();
                key
            }
        };

        let k_exact = put("k-exact", 7, 1, "/assets/app.js?v=1").await;
        let k_prefix = put("k-prefix", 7, 2, "/assets/sub/main.css").await;
        let k_other = put("k-other", 7, 3, "/public/logo.png").await;
        let k_route2 = put("k-route2", 8, 1, "/assets/app.js?v=1").await;
        let lookup_fresh = |name: &'static str, route: u64, res: u8, target: &'static str| {
            let mut key = CacheKey::new(name, "");
            storage.bind_request_with_target(&mut key, route, [res; 16], target, policy);
            key
        };

        assert_eq!(
            purger.apply(&CachePurgeCommand {
                route_id: 7,
                mode: "url".into(),
                target: "/assets/app.js?v=1".into(),
                request_id: "r1".into(),
                host: String::new(),
                generation: 1,
                path_only: false,
            }).unwrap(),
            1
        );
        assert!(storage
            .lookup(&lookup_fresh("k-exact", 7, 1, "/assets/app.js?v=1"), &trace)
            .await
            .unwrap()
            .is_none());
        assert!(storage
            .lookup(&lookup_fresh("k-prefix", 7, 2, "/assets/sub/main.css"), &trace)
            .await
            .unwrap()
            .is_some());
        assert!(storage.lookup(&k_route2, &trace).await.unwrap().is_some());
        drop((k_exact, k_prefix, k_other));

        // Start an in-flight fill matching prefix AND an unrelated fill on the same route.
        let mut k_inflight = CacheKey::new("k-inflight", "");
        storage.bind_request_with_target(
            &mut k_inflight,
            7,
            4u32.to_be_bytes().repeat(4)[..16].try_into().unwrap(),
            "/assets/new.js",
            policy,
        );
        let fill_meta = make_meta();
        let mut fill = storage
            .get_miss_handler(&k_inflight, &fill_meta, &trace)
            .await
            .unwrap();

        let mut k_unrelated = CacheKey::new("k-unrelated", "");
        storage.bind_request_with_target(
            &mut k_unrelated,
            7,
            5u32.to_be_bytes().repeat(4)[..16].try_into().unwrap(),
            "/public/unrelated.png",
            policy,
        );
        let unrelated_meta = make_meta();
        let mut unrelated_fill = storage
            .get_miss_handler(&k_unrelated, &unrelated_meta, &trace)
            .await
            .unwrap();

        assert_eq!(
            purger.apply(&CachePurgeCommand {
                route_id: 7,
                mode: "prefix".into(),
                target: "/assets/".into(),
                request_id: "r2".into(),
                host: String::new(),
                generation: 2,
                path_only: false,
            }).unwrap(),
            1
        );
        fill.write_body(Bytes::from_static(b"stale"), true)
            .await
            .unwrap();
        assert!(fill.finish().await.is_err());
        unrelated_fill
            .write_body(Bytes::from_static(b"fresh"), true)
            .await
            .unwrap();
        assert!(unrelated_fill.finish().await.is_ok());
        assert!(storage
            .lookup(&lookup_fresh("k-prefix", 7, 2, "/assets/sub/main.css"), &trace)
            .await
            .unwrap()
            .is_none());
        assert!(storage
            .lookup(
                &lookup_fresh("k-inflight", 7, 4, "/assets/new.js"),
                &trace
            )
            .await
            .unwrap()
            .is_none());
        assert!(storage
            .lookup(&lookup_fresh("k-other", 7, 3, "/public/logo.png"), &trace)
            .await
            .unwrap()
            .is_some());
        assert!(storage
            .lookup(&k_unrelated, &trace)
            .await
            .unwrap()
            .is_some());

        assert_eq!(
            purger.apply(&CachePurgeCommand {
                route_id: 7,
                mode: "site".into(),
                target: String::new(),
                request_id: "r3".into(),
                host: String::new(),
                generation: 3,
                path_only: false,
            }).unwrap(),
            2
        );
        assert!(storage
            .lookup(&lookup_fresh("k-other", 7, 3, "/public/logo.png"), &trace)
            .await
            .unwrap()
            .is_none());
        // Retain the reverse mapping after the last request stamp has been dropped.
        let one = super::super::resource_id_for_target(9, "one.example.com", b"/app.js");
        let two = super::super::resource_id_for_target(9, "two.example.com", b"/app.js");
        for (name, id) in [("one", one), ("two", two)] {
            let mut key = CacheKey::new(name, "");
            storage.bind_request_with_target(&mut key, 9, id, "/app.js", policy);
            let mut fill = storage
                .get_miss_handler(&key, &make_meta(), &trace)
                .await
                .unwrap();
            fill.write_body(Bytes::from_static(b"ok"), true).await.unwrap();
            fill.finish().await.unwrap();
        }
        {
            let mut index = storage.index.lock().unwrap();
            index.fence_prune_at = 0;
            index.prune_fences_if_needed();
        }
        let mut scoped = CachePurgeCommand {
            route_id: 9,
            mode: "url".into(),
            host: " ONE.Example.COM. ".into(),
            target: "/app.js".into(),
            generation: 1,
            ..Default::default()
        };
        let route = crate::protocol::config::Route::default();
        assert_eq!(storage.apply_purge(&scoped, Some(&route)), Some(1));
        scoped.host = "   ".into();
        scoped.generation = 2;
        assert_eq!(storage.apply_purge(&scoped, Some(&route)), None);
        scoped.host = "one.example.com".into();
        scoped.mode = "site".into();
        scoped.generation = 2;
        assert_eq!(storage.apply_purge(&scoped, Some(&route)), Some(0));
        scoped.host = "two.example.com".into();
        scoped.mode = "prefix".into();
        scoped.target = "/".into();
        scoped.generation = 3;
        assert_eq!(storage.apply_purge(&scoped, Some(&route)), Some(1));

        // A gap in targeted commands flushes only this route. Late commands are idempotent.
        put("k-new", 7, 8, "/new.js").await;
        let mut gap = CachePurgeCommand {
            route_id: 7,
            mode: "prefix".into(),
            target: "/unrelated/".into(),
            generation: 5,
            ..Default::default()
        };
        assert_eq!(purger.apply(&gap), Some(1));
        put("k-new", 7, 8, "/new.js").await;
        gap.generation = 4;
        gap.target = "/".into();
        assert_eq!(purger.apply(&gap), Some(0));
        assert!(storage
            .lookup(&lookup_fresh("k-route2", 8, 1, "/assets/app.js?v=1"), &trace)
            .await
            .unwrap()
            .is_some());

        // Reconcile replays sequential commands in one lock, keeping unrelated assets warm.
        put("r10-a", 10, 1, "/assets/a.js").await;
        put("r10-b", 10, 2, "/assets/b.js").await;
        put("r10-keep", 10, 3, "/public/keep.png").await;
        let replay_route = crate::protocol::config::Route {
            id: 10,
            cache_purge_generation: 2,
            cache_purge_history: vec![
                CachePurgeCommand {
                    route_id: 10,
                    generation: 1,
                    mode: "url".into(),
                    target: "/assets/a.js".into(),
                    path_only: true,
                    ..Default::default()
                },
                CachePurgeCommand {
                    route_id: 10,
                    generation: 2,
                    mode: "prefix".into(),
                    target: "/assets/".into(),
                    ..Default::default()
                },
            ],
            ..Default::default()
        };
        purger.reconcile_route(&replay_route);
        assert_eq!(storage.index.lock().unwrap().sequence(10), 2);
        assert!(storage
            .lookup(&lookup_fresh("r10-a", 10, 1, "/assets/a.js"), &trace)
            .await
            .unwrap()
            .is_none());
        assert!(storage
            .lookup(&lookup_fresh("r10-b", 10, 2, "/assets/b.js"), &trace)
            .await
            .unwrap()
            .is_none());
        assert!(storage
            .lookup(&lookup_fresh("r10-keep", 10, 3, "/public/keep.png"), &trace)
            .await
            .unwrap()
            .is_some());

        // A gap in reconcile history flushes the route once and jumps directly to latest.
        let gap_route = crate::protocol::config::Route {
            id: 10,
            cache_purge_generation: 6,
            cache_purge_history: vec![CachePurgeCommand {
                route_id: 10,
                generation: 4,
                mode: "prefix".into(),
                target: "/unrelated/".into(),
                ..Default::default()
            }],
            ..Default::default()
        };
        purger.reconcile_route(&gap_route);
        assert_eq!(storage.index.lock().unwrap().sequence(10), 6);
        assert!(storage
            .lookup(&lookup_fresh("r10-keep", 10, 3, "/public/keep.png"), &trace)
            .await
            .unwrap()
            .is_none());

        // An incomplete history tail without a gap falls back to flushing the route to latest.
        put("r10-tail", 10, 4, "/public/tail.png").await;
        let tail_route = crate::protocol::config::Route {
            id: 10,
            cache_purge_generation: 8,
            cache_purge_history: vec![CachePurgeCommand {
                route_id: 10,
                generation: 7,
                mode: "url".into(),
                target: "/other.js".into(),
                path_only: true,
                ..Default::default()
            }],
            ..Default::default()
        };
        purger.reconcile_route(&tail_route);
        assert_eq!(storage.index.lock().unwrap().sequence(10), 8);
        assert!(storage
            .lookup(&lookup_fresh("r10-tail", 10, 4, "/public/tail.png"), &trace)
            .await
            .unwrap()
            .is_none());
    }
}
