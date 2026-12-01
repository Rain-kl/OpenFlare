use super::sharing::{self, SharedLookup};
use crate::ofc::{self, BlockKey, BlockRef, BLOCK_SIZE};
use crate::{
    config::AppliedConfig,
    ofc::peer::{http_cache, CachePeers},
};
use async_trait::async_trait;
use bytes::{Buf, Bytes, BytesMut};
use lru::LruCache;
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
use std::{
    any::Any,
    collections::HashMap,
    mem::size_of,
    sync::{Arc, Mutex},
    time::{Duration, Instant, SystemTime},
};
use tokio::sync::{OwnedSemaphorePermit, Semaphore};

const INDEX_BYTES: usize = 4 << 20;
const HEAP_RECORD_OVERHEAD: usize = 256;
const MIB: usize = 1 << 20;

pub(in crate::proxy) struct HttpStorage {
    blocks: Arc<ofc::Cache>,
    peers: CachePeers,
    index: Mutex<Index>,
    hits: Arc<Semaphore>,
    fills: Arc<Semaphore>,
    imports: Arc<Semaphore>,
}

struct Index {
    entries: LruCache<CompactCacheKey, Record>,
    used: usize,
    pending: HashMap<CompactCacheKey, CacheEntryId>,
    next: u64,
    peer_fence: u64,
    directory: Option<sharing::Directory>,
    generation: Option<http_cache::Directory>,
    snapshot: Option<String>,
    invalidated: LruCache<[u8; 16], ()>,
    sharing_suspended: bool,
}

#[derive(Clone)]
struct Record {
    id: CacheEntryId,
    revision: u64,
    metadata: Arc<(Vec<u8>, Vec<u8>)>,
    blocks: Arc<[BlockKey]>,
    length: usize,
    touched: Instant,
    scope: Option<[u8; 32]>,
    share_header: Option<sharing::PublishedHeaders>,
}

#[derive(Clone, Copy, PartialEq, Eq)]
struct Revision {
    id: CacheEntryId,
    number: u64,
}

impl Record {
    fn cost(&self) -> usize {
        HEAP_RECORD_OVERHEAD
            + self.metadata.0.len()
            + self.metadata.1.len()
            + self.blocks.len() * size_of::<BlockKey>()
            + self
                .share_header
                .as_ref()
                .map_or(0, |header| header.bytes.len())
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

impl Index {
    fn peer_invalidated(&self, key: &[u8; 16]) -> bool {
        self.sharing_suspended || self.invalidated.contains(key)
    }

    fn invalidate_remote(&mut self, key: &CompactCacheKey) {
        self.peer_fence = self.peer_fence.wrapping_add(1);
        if let Some((old, _)) = self.invalidated.push(key.primary, ()) {
            if old != key.primary {
                // Once the bounded tombstones overflow, stop remote reuse until
                // the controller changes the namespace.
                self.sharing_suspended = true;
            }
        }
    }

    fn namespace_changed(&mut self) {
        self.peer_fence = self.peer_fence.wrapping_add(1);
        self.invalidated.clear();
        self.sharing_suspended = false;
    }

    fn remove(&mut self, key: &CompactCacheKey) -> Option<Record> {
        let record = self.entries.pop(key)?;
        self.used -= record.cost();
        Some(record)
    }

    fn insert(&mut self, key: CompactCacheKey, record: Record) -> bool {
        let cost = record.cost();
        if cost > INDEX_BYTES {
            return false;
        }
        self.remove(&key);
        while self.used + cost > INDEX_BYTES {
            let (_, oldest) = self.entries.pop_lru().expect("live OFC HTTP cache record");
            self.used -= oldest.cost();
        }
        self.used += cost;
        self.entries.put(key, record);
        true
    }
}

impl HttpStorage {
    pub(super) fn new(blocks: Arc<ofc::Cache>, peers: CachePeers) -> Self {
        Self {
            blocks,
            peers,
            index: Mutex::new(Index {
                entries: LruCache::unbounded(),
                used: 0,
                pending: HashMap::new(),
                next: 0,
                peer_fence: 0,
                directory: None,
                generation: None,
                snapshot: None,
                invalidated: LruCache::new(
                    std::num::NonZeroUsize::new(1024).expect("nonzero cache tombstone capacity"),
                ),
                sharing_suspended: false,
            }),
            hits: Arc::new(Semaphore::new(64)),
            fills: Arc::new(Semaphore::new(8)),
            imports: Arc::new(Semaphore::new(4)),
        }
    }

    pub(super) fn scope_key(
        &self,
        key: &mut CacheKey,
        route: u64,
        snapshot: &AppliedConfig,
        max_object: usize,
        request: &pingora_http::RequestHeader,
    ) {
        let index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        if index.snapshot.as_deref() != Some(snapshot.payload_checksum.as_str()) {
            return;
        }
        if let Some(scope) = index
            .directory
            .as_ref()
            .and_then(|directory| sharing::scope(directory, route, &snapshot.payload_checksum))
        {
            sharing::set_key(key, scope, route, max_object, request);
        }
    }

    fn peer_lookup_allowed(index: &Index, lookup: &SharedLookup) -> bool {
        index
            .directory
            .as_ref()
            .zip(index.snapshot.as_ref())
            .and_then(|(directory, snapshot)| sharing::scope(directory, lookup.route, snapshot))
            == Some(lookup.scope)
    }

    async fn lookup_peer(
        &'static self,
        key: &CacheKey,
        compact: CompactCacheKey,
        permit: OwnedSemaphorePermit,
    ) -> Option<(CacheMeta, HitHandler)> {
        let lookup = key.extensions.get::<SharedLookup>()?;
        let remaining = lookup.deadline.checked_duration_since(Instant::now())?;
        let regional = self.peers.get()?;
        let import = self.imports.clone().try_acquire_owned().ok()?;
        let variant = lookup.variant.as_ref()?;
        let fence = {
            let index = self
                .index
                .lock()
                .expect("OFC HTTP cache index lock poisoned");
            if !Self::peer_lookup_allowed(&index, lookup)
                || index.pending.contains_key(&compact)
                || index.peer_invalidated(&lookup.primary)
            {
                return None;
            }
            index.peer_fence
        };
        let response = regional
            .fetch_http(
                http_cache::Key {
                    route: lookup.route,
                    scope: lookup.scope,
                    primary: lookup.primary,
                    variance: compact.variance.as_deref().copied(),
                },
                variant.clone(),
                remaining,
            )
            .await?;
        if response.length > lookup.max_object {
            return None;
        }
        let meta = sharing::decode(&response.metadata, response.length).ok()?;
        if response.streamed && sharing::peer_variance(&meta, variant) != meta.variance() {
            return None;
        }
        let index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        if index.peer_fence != fence
            || !Self::peer_lookup_allowed(&index, lookup)
            || !meta.is_fresh(SystemTime::now())
            || index.entries.contains(&compact)
            || index.pending.contains_key(&compact)
            || compact
                .variance
                .as_ref()
                .is_some_and(|variant| meta.variance().as_ref() != Some(variant.as_ref()))
        {
            return None;
        }
        tracing::debug!(route = lookup.route, "OFC HTTP cache peer hit");
        drop(index);
        let copy = meta.serialize().ok().map(|metadata| PeerCopy {
            key: compact,
            fence: PeerFence {
                route: lookup.route,
                scope: lookup.scope,
                fence,
                expires: meta.fresh_until(),
            },
            metadata,
            chunks: Vec::new(),
        });
        Some((
            meta,
            Box::new(PeerHit {
                storage: self,
                response,
                copy,
                _import: import,
                _hit: permit,
            }),
        ))
    }

    fn reserve_fill(
        &self,
        key: CompactCacheKey,
        metadata: (Vec<u8>, Vec<u8>),
        scope: Option<[u8; 32]>,
        declared_length: Option<usize>,
        peer: Option<PeerFence>,
    ) -> Option<Admission> {
        let permit = self.fills.clone().try_acquire_owned().ok()?;
        let mut index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        if let Some(peer) = &peer {
            if !peer.current(&index)
                || index.pending.contains_key(&key)
                || index.entries.contains(&key)
            {
                return None;
            }
        }
        index.next += 1;
        let id = CacheEntryId::new(index.next);
        index.pending.insert(key, id);
        Some(Admission {
            id,
            metadata,
            scope,
            declared_length,
            peer,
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

    pub(super) fn sweep(&self, inactive: Duration) {
        let mut index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        while let Some((_, record)) = index.entries.peek_lru() {
            if record.touched.elapsed() < inactive {
                break;
            }
            let (_, record) = index
                .entries
                .pop_lru()
                .expect("OFC HTTP cache record exists");
            index.used -= record.cost();
        }
    }
}

impl http_cache::Source for HttpStorage {
    fn set_http_directory(&self, directory: Option<http_cache::Directory>) {
        let incoming = directory.filter(http_cache::Directory::valid);
        let mut index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        if let Some(policy) = incoming.as_ref() {
            let changed = index
                .generation
                .as_ref()
                .is_none_or(|old| old.group != policy.group || old.generation != policy.generation);
            if changed {
                index.namespace_changed();
                index.generation = Some(policy.clone());
                tracing::debug!(
                    generation = policy.generation,
                    "OFC HTTP cache directory applied"
                );
            }
        }
        if index.directory.as_ref().map(|entry| &entry.policy) != incoming.as_ref() {
            index.peer_fence = index.peer_fence.wrapping_add(1);
        }
        index.directory = incoming.map(|policy| sharing::Directory {
            policy,
            expires: Instant::now() + http_cache::LEASE,
        });
    }

    fn set_http_snapshot(&self, snapshot: Option<&str>) {
        let mut index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        if index.snapshot.as_deref() != snapshot {
            index.namespace_changed();
            index.snapshot = snapshot.map(str::to_owned);
        }
    }

    fn fresh_http(
        &self,
        key: http_cache::Key,
        variant: Option<&http_cache::VariantHeaders>,
    ) -> Option<http_cache::Export> {
        let mut compact = CompactCacheKey {
            primary: key.primary,
            variance: key.variance.map(Box::new),
            user_tag: "".into(),
        };
        let index = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        let scope = sharing::scope(
            index.directory.as_ref()?,
            key.route,
            index.snapshot.as_deref()?,
        )?;
        if scope != key.scope || index.peer_invalidated(&key.primary) {
            return None;
        }
        let mut record = index.entries.peek(&compact);
        if let Some(variant) = variant.filter(|_| compact.variance.is_none() || record.is_none()) {
            // The primary entry carries the origin's Vary rules for this URL.
            let exact = compact.variance.take();
            let primary = index.entries.peek(&compact)?;
            let meta = primary.decode().ok()?;
            let desired = sharing::peer_variance(&meta, variant);
            if exact.is_some() && desired.as_ref() != exact.as_deref() {
                return None;
            }
            record = if desired == meta.variance() {
                Some(primary)
            } else {
                compact.variance = Some(Box::new(desired?));
                index.entries.peek(&compact)
            };
        }
        let record = record?;
        let metadata = record.share_header.as_ref()?;
        if record.scope != Some(scope) || !metadata.fresh() {
            return None;
        }
        let blocks = record
            .blocks
            .iter()
            .map(|key| self.blocks.pin(*key))
            .collect::<Option<Vec<_>>>()?;
        Some(http_cache::Export {
            metadata: metadata.bytes.clone(),
            length: record.length,
            blocks,
            cache: self.blocks.clone(),
        })
    }
}

#[async_trait]
impl Storage for HttpStorage {
    async fn lookup(
        &'static self,
        key: &CacheKey,
        _: &SpanHandle,
    ) -> Result<Option<(CacheMeta, HitHandler)>> {
        let Ok(permit) = self.hits.clone().try_acquire_owned() else {
            return Ok(None);
        };
        let compact = key.to_compact();
        let record = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned")
            .entries
            .get_mut(&compact)
            .map(|entry| {
                entry.touched = Instant::now();
                entry.clone()
            });
        if let Some(record) = record {
            let blocks = record
                .blocks
                .iter()
                .map(|key| self.blocks.pin(*key))
                .collect::<Option<Vec<_>>>();
            if let Some(blocks) = blocks {
                let hit = Hit {
                    storage: self,
                    blocks,
                    offset: 0,
                    end: record.length,
                    length: record.length,
                    id: Some(record.id),
                    _permit: permit,
                };
                return Ok(Some((record.decode()?, Box::new(hit))));
            }
            let mut index = self
                .index
                .lock()
                .expect("OFC HTTP cache index lock poisoned");
            if index
                .entries
                .peek(&compact)
                .is_some_and(|entry| entry.revision() == record.revision())
            {
                index.remove(&compact);
            }
        }
        Ok(self.lookup_peer(key, compact, permit).await)
    }

    async fn get_miss_handler(
        &'static self,
        key: &CacheKey,
        meta: &CacheMeta,
        _: &SpanHandle,
    ) -> Result<MissHandler> {
        let scope = key
            .extensions
            .get::<SharedLookup>()
            .filter(|_| sharing::explicit_public(meta))
            .map(|lookup| lookup.scope);
        let key = key.to_compact();
        let admission = self.reserve_fill(
            key.clone(),
            meta.serialize()?,
            scope,
            meta.headers()
                .get(http::header::CONTENT_LENGTH)
                .and_then(|value| value.to_str().ok()?.parse().ok()),
            None,
        );
        Ok(Box::new(Miss::new(self, key, admission)))
    }

    async fn purge(
        &'static self,
        target: PurgeTarget<'_>,
        reason: PurgeType,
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
        if matches!(reason, PurgeType::Invalidation) {
            index.invalidate_remote(key);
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
            if matches!(target, PurgeTarget::Active(_)) {
                index.invalidate_remote(key);
            }
            return Ok(PurgeOutcome::NotFound);
        };
        if let PurgeTarget::Exact(entry) = target {
            if Some(record.id) != entry.entry_id() {
                return Ok(PurgeOutcome::NotFound);
            }
        }
        index.invalidate_remote(key);
        let mut meta = record.decode()?;
        meta.expire_at(SystemTime::now());
        record.metadata = Arc::new(meta.serialize()?);
        record.share_header = None;
        record.revision += 1;
        record.touched = Instant::now();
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
        // A 304 keeps the original data but may change its privacy or freshness policy.
        record.share_header = record
            .scope
            .and_then(|_| sharing::encode(meta, record.length).ok());
        record.revision += 1;
        record.touched = Instant::now();
        Ok(index.insert(key, record))
    }

    fn as_any(&self) -> &(dyn Any + Send + Sync + 'static) {
        self
    }
}

struct Admission {
    id: CacheEntryId,
    metadata: (Vec<u8>, Vec<u8>),
    scope: Option<[u8; 32]>,
    declared_length: Option<usize>,
    peer: Option<PeerFence>,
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
            if index.pending.get(&self.key) == Some(&admission.id) {
                index.pending.remove(&self.key);
            }
        }
        self.blocks.clear();
        self.pending = BytesMut::new();
    }

    async fn stage(&mut self, bytes: Bytes) {
        let namespace = u64::from_le_bytes(
            self.key.primary[..8]
                .try_into()
                .expect("fixed-size HTTP cache key"),
        );
        // Page project IDs are positive signed database identifiers.
        let namespace = namespace | (1 << 63);
        if let Some(block) = self.storage.blocks.stage(namespace, bytes).await {
            self.blocks.push(block);
        } else {
            self.cancel();
        }
    }

    async fn append(&mut self, mut data: Bytes) {
        if self.admission.is_none() {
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
        let share_header = admission.scope.and_then(|_| {
            let meta = CacheMeta::deserialize(&admission.metadata.0, &admission.metadata.1).ok()?;
            sharing::encode(&meta, self.length).ok()
        });
        let mut index = self
            .storage
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned");
        if index.pending.get(&self.key) != Some(&admission.id) {
            return Err(Error::explain(
                InternalError,
                "OFC HTTP cache admission was superseded",
            ));
        }
        index.pending.remove(&self.key);
        if admission
            .peer
            .as_ref()
            .is_some_and(|peer| !peer.current(&index))
            || admission
                .declared_length
                .is_some_and(|length| length != self.length)
            || !index.insert(
                self.key.clone(),
                Record {
                    id: admission.id,
                    revision: 0,
                    metadata: Arc::new(admission.metadata),
                    blocks: self.blocks.iter().map(BlockRef::key).collect(),
                    length: self.length,
                    touched: Instant::now(),
                    scope: admission.scope,
                    share_header,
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

struct PeerFence {
    route: u64,
    scope: [u8; 32],
    fence: u64,
    expires: SystemTime,
}

impl PeerFence {
    fn current(&self, index: &Index) -> bool {
        index.peer_fence == self.fence
            && self.expires > SystemTime::now()
            && index
                .directory
                .as_ref()
                .zip(index.snapshot.as_ref())
                .and_then(|(directory, snapshot)| sharing::scope(directory, self.route, snapshot))
                == Some(self.scope)
    }
}

struct PeerCopy {
    key: CompactCacheKey,
    fence: PeerFence,
    metadata: (Vec<u8>, Vec<u8>),
    chunks: Vec<Bytes>,
}

struct PeerHit {
    storage: &'static HttpStorage,
    response: http_cache::Response,
    copy: Option<PeerCopy>,
    _import: OwnedSemaphorePermit,
    _hit: OwnedSemaphorePermit,
}

impl PeerHit {
    fn store_copy(&mut self) {
        let Some(copy) = self.copy.take() else {
            return;
        };
        let route = copy.fence.route;
        let admission = self.storage.reserve_fill(
            copy.key.clone(),
            copy.metadata,
            None,
            Some(self.response.length),
            Some(copy.fence),
        );
        if admission.is_none() {
            return;
        }
        let mut miss = Box::new(Miss::new(self.storage, copy.key, admission));
        tokio::spawn(async move {
            for chunk in copy.chunks {
                miss.append(chunk).await;
            }
            match miss.finish().await {
                Ok(_) => tracing::debug!(route, "OFC HTTP cache peer copy stored"),
                Err(error) => tracing::debug!(%error, route, "OFC HTTP cache peer copy failed"),
            }
        });
    }
}

#[async_trait]
impl HandleHit for PeerHit {
    async fn read_body(&mut self) -> Result<Option<Bytes>> {
        let bytes =
            self.response.read_body().await.map_err(|error| {
                Error::because(InternalError, "OFC HTTP peer stream failed", error)
            })?;
        if let (Some(copy), Some(chunk)) = (self.copy.as_mut(), bytes.as_ref()) {
            copy.chunks.push(chunk.clone());
        }
        if self.response.complete() {
            self.store_copy();
        }
        Ok(bytes)
    }

    async fn finish(
        mut self: Box<Self>,
        _: &'static (dyn Storage + Sync),
        _: &CacheKey,
        _: &SpanHandle,
    ) -> Result<()> {
        if self.response.complete() {
            self.store_copy();
        }
        Ok(())
    }

    fn as_any(&self) -> &(dyn Any + Send + Sync) {
        self
    }

    fn as_any_mut(&mut self) -> &mut (dyn Any + Send + Sync) {
        self
    }
}

struct Hit {
    storage: &'static HttpStorage,
    blocks: Vec<BlockRef>,
    offset: usize,
    end: usize,
    length: usize,
    id: Option<CacheEntryId>,
    _permit: OwnedSemaphorePermit,
}

#[async_trait]
impl HandleHit for Hit {
    async fn read_body(&mut self) -> Result<Option<Bytes>> {
        if self.offset == self.end {
            return Ok(None);
        }
        let block = &self.blocks[self.offset / BLOCK_SIZE];
        let bytes = block
            .read(&self.storage.blocks)
            .await
            .ok_or_else(|| Error::explain(InternalError, "OFC HTTP cache block is unreadable"))?;
        let start = self.offset % BLOCK_SIZE;
        let count = (self.end - self.offset).min(bytes.len() - start);
        self.offset += count;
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
        Ok(())
    }

    fn entry_id(&self) -> Option<CacheEntryId> {
        self.id
    }

    fn as_any(&self) -> &(dyn Any + Send + Sync) {
        self
    }

    fn as_any_mut(&mut self) -> &mut (dyn Any + Send + Sync) {
        self
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use pingora::cache::trace::Span;
    use pingora_http::ResponseHeader;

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
        let storage = Box::leak(Box::new(HttpStorage::new(blocks, Default::default())));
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

        let index = storage.index.lock().unwrap();
        assert!(index.peer_invalidated(&compact.primary));
    }
}
