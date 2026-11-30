use crate::ofc::{self, BlockKey, BlockRef, BLOCK_SIZE};
use crate::runtime::performance::DiskCacheSettings;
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
    pub(super) blocks: ofc::Cache,
    index: Mutex<Index>,
    hits: Arc<Semaphore>,
    fills: Arc<Semaphore>,
}

struct Index {
    entries: LruCache<CompactCacheKey, Record>,
    used: usize,
    pending: HashMap<CompactCacheKey, CacheEntryId>,
    next: u64,
}

#[derive(Clone)]
struct Record {
    id: CacheEntryId,
    revision: u64,
    metadata: Arc<(Vec<u8>, Vec<u8>)>,
    blocks: Arc<[BlockKey]>,
    length: usize,
    touched: Instant,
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
    pub(super) fn new(
        memory_mib: usize,
        disk: &DiskCacheSettings,
        reserve_mib: u64,
        volume: ofc::VolumeLedger,
    ) -> Self {
        Self {
            blocks: ofc::Cache::with_disk_limits(
                ofc::Settings {
                    ofc_memory_capacity_mib: memory_mib,
                    ofc_disk_capacity_mib: disk.cache_disk_capacity_mib as usize,
                    ofc_disk_reserve_mib: reserve_mib,
                    ..Default::default()
                },
                disk.cache_disk_reading_max as usize,
                disk.cache_disk_writing_max as usize,
                volume,
            ),
            index: Mutex::new(Index {
                entries: LruCache::unbounded(),
                used: 0,
                pending: HashMap::new(),
                next: 0,
            }),
            hits: Arc::new(Semaphore::new(64)),
            fills: Arc::new(Semaphore::new(8)),
        }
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
        let key = key.to_compact();
        let record = self
            .index
            .lock()
            .expect("OFC HTTP cache index lock poisoned")
            .entries
            .get_mut(&key)
            .map(|entry| {
                entry.touched = Instant::now();
                entry.clone()
            });
        let Some(record) = record else {
            return Ok(None);
        };
        let Some(blocks) = record
            .blocks
            .iter()
            .map(|key| self.blocks.pin(*key))
            .collect::<Option<Vec<_>>>()
        else {
            return Ok(None);
        };
        let hit = Hit {
            storage: self,
            blocks,
            offset: 0,
            end: record.length,
            length: record.length,
            id: record.id,
            _permit: permit,
        };
        Ok(Some((record.decode()?, Box::new(hit))))
    }

    async fn get_miss_handler(
        &'static self,
        key: &CacheKey,
        meta: &CacheMeta,
        _: &SpanHandle,
    ) -> Result<MissHandler> {
        let key = key.to_compact();
        let admission = if let Ok(permit) = self.fills.clone().try_acquire_owned() {
            let metadata = meta.serialize()?;
            let mut index = self
                .index
                .lock()
                .expect("OFC HTTP cache index lock poisoned");
            index.next += 1;
            let id = CacheEntryId::new(index.next);
            index.pending.insert(key.clone(), id);
            Some(Admission {
                id,
                metadata,
                declared_length: meta
                    .headers()
                    .get(http::header::CONTENT_LENGTH)
                    .and_then(|value| value.to_str().ok()?.parse().ok()),
                _permit: permit,
            })
        } else {
            None
        };
        Ok(Box::new(Miss {
            storage: self,
            key,
            admission,
            blocks: Vec::new(),
            pending: BytesMut::new(),
            length: 0,
        }))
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
    declared_length: Option<usize>,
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
        if let Some(block) = self.storage.blocks.stage(namespace, bytes).await {
            self.blocks.push(block);
        } else {
            self.cancel();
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
    async fn write_body(&mut self, mut data: Bytes, _eof: bool) -> Result<()> {
        if self.admission.is_none() {
            return Ok(());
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
        if index.pending.get(&self.key) != Some(&admission.id) {
            return Err(Error::explain(
                InternalError,
                "OFC HTTP cache admission was superseded",
            ));
        }
        index.pending.remove(&self.key);
        if admission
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
    blocks: Vec<BlockRef>,
    offset: usize,
    end: usize,
    length: usize,
    id: CacheEntryId,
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
        Some(self.id)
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
        let disk: DiskCacheSettings = serde_json::from_str("{}").unwrap();
        let storage = Box::leak(Box::new(HttpStorage::new(1, &disk, 0, Default::default())));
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
}
