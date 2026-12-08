mod disk;
mod memory;
pub mod peer;
mod volume;

use anyhow::{Context, Result, ensure};
use bytes::Bytes;
use disk::{Disk, DiskPinBatch};
use memory::Memory;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    collections::HashMap,
    path::Path,
    sync::{
        Arc, Mutex, OnceLock, Weak,
        atomic::{AtomicBool, Ordering},
    },
    time::Duration,
};
use tokio::sync::watch;

pub use volume::{Reservation, VolumeLedger};

pub const BLOCK_SIZE: usize = 64 << 10;
const MAX_PENDING: usize = 512;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Deserialize, Serialize)]
pub struct Settings {
    #[serde(default)]
    pub ofc_memory_capacity_mib: usize,
    #[serde(default = "default_disk_capacity")]
    pub ofc_disk_capacity_mib: usize,
    /// Legacy retired parameter retained only to deserialize historical performance-policy files.
    #[serde(default)]
    pub ofc_archive_capacity_mib: usize,
    #[serde(default = "default_disk_reserve")]
    pub ofc_disk_reserve_mib: u64,
    #[serde(default)]
    pub ofc_peer_port: u16,
}

const fn default_disk_capacity() -> usize {
    500
}

const fn default_disk_reserve() -> u64 {
    128
}

impl Default for Settings {
    fn default() -> Self {
        Self {
            ofc_memory_capacity_mib: 0,
            ofc_disk_capacity_mib: default_disk_capacity(),
            ofc_archive_capacity_mib: 0,
            ofc_disk_reserve_mib: default_disk_reserve(),
            ofc_peer_port: 0,
        }
    }
}

impl Settings {
    pub fn is_valid(&self) -> bool {
        self.ofc_memory_capacity_mib <= 512
            && self.ofc_disk_capacity_mib <= 4096
            && self.ofc_archive_capacity_mib <= 4096
            && self.ofc_disk_reserve_mib <= 1_048_576
    }
}

#[derive(Clone, Copy, Hash, PartialEq, Eq)]
pub struct BlockKey {
    pub namespace: u64,
    pub sha256: [u8; 32],
    pub length: u32,
}

pub struct Cache {
    memory: Option<Memory>,
    disk: OnceLock<Arc<Disk>>,
    settings: Settings,
    volume: VolumeLedger,
    pending: Arc<Mutex<HashMap<BlockKey, Weak<Flight>>>>,
}

pub struct BlockRef {
    key: BlockKey,
    storage: BlockStorage,
}

pub enum PinAllOutcome {
    Pinned(Vec<BlockRef>),
    Missing,
    Busy,
}

enum BlockStorage {
    Memory(Bytes),
    Disk(Arc<Disk>, Arc<disk::Slot>),
}

impl BlockRef {
    pub fn key(&self) -> BlockKey {
        self.key
    }

    pub fn is_memory(&self) -> bool {
        matches!(self.storage, BlockStorage::Memory(_))
    }

    pub async fn read(&self, cache: &Cache) -> Option<Bytes> {
        match &self.storage {
            BlockStorage::Memory(bytes) => Some(bytes.clone()),
            BlockStorage::Disk(disk, slot) => {
                if let Some(bytes) = cache.memory.as_ref().and_then(|layer| layer.get(&self.key)) {
                    return Some(bytes);
                }
                let bytes = disk.read_pinned(self.key, slot.clone()).await?;
                Some(
                    cache
                        .memory
                        .as_ref()
                        .and_then(|layer| layer.insert(self.key, &bytes))
                        .unwrap_or(bytes),
                )
            }
        }
    }
}

type FlightResult = Option<Result<Bytes, Arc<str>>>;

pub struct Flight {
    receiver: watch::Receiver<FlightResult>,
    reading_origin: AtomicBool,
}

pub enum Read {
    Ready(Bytes),
    Pending(Arc<Flight>),
}

pub struct Fill {
    key: BlockKey,
    pending: Arc<Mutex<HashMap<BlockKey, Weak<Flight>>>>,
    result: watch::Sender<FlightResult>,
    // The pending lookup must stay joinable even if the first client disconnects.
    flight: Arc<Flight>,
    published: bool,
}

impl Drop for Fill {
    fn drop(&mut self) {
        if self.published {
            return;
        }
        let mut pending = self.pending.lock().expect("OFC pending lock poisoned");
        if pending
            .get(&self.key)
            .is_some_and(|weak| weak.as_ptr() == Arc::as_ptr(&self.flight))
        {
            pending.remove(&self.key);
        }
    }
}

enum DiskOpen {
    Done,
    Retry,
}

impl Cache {
    pub fn new(settings: Settings, volume: VolumeLedger) -> Self {
        Self {
            memory: Memory::new(settings.ofc_memory_capacity_mib << 20),
            disk: OnceLock::new(),
            settings,
            volume,
            pending: Arc::new(Mutex::new(HashMap::new())),
        }
    }

    pub fn settings(&self) -> Settings {
        self.settings
    }

    /// Hold a device-wide disk reservation for legacy Pages package and
    /// extracted contents while both are temporarily present.
    pub fn reserve_materialization(&self, directory: &Path, cost: usize) -> Result<Reservation> {
        let volume = self.volume.volume(directory)?;
        let floor = self.settings.ofc_disk_reserve_mib << 20;
        match volume.reserve(directory, floor, cost)? {
            volume::Admission::Reserved(reservation) => Ok(reservation),
            volume::Admission::Busy => anyhow::bail!("Pages disk budget is reserved by other writes"),
            volume::Admission::LowSpace => anyhow::bail!("insufficient disk space for Pages materialization"),
        }
    }

    pub async fn initialize_disk(self: &Arc<Self>, state_dir: &Path) {
        let capacity = self.settings.ofc_disk_capacity_mib << 20;
        let reserve = self.settings.ofc_disk_reserve_mib << 20;
        for attempt in 0..8 {
            match self.try_open_disk(state_dir, capacity, reserve).await {
                DiskOpen::Done => return,
                DiskOpen::Retry if attempt < 7 => {
                    tokio::time::sleep(Duration::from_millis(250)).await;
                }
                DiskOpen::Retry => break,
            }
        }
        if let Ok(handle) = tokio::runtime::Handle::try_current() {
            let cache = self.clone();
            let state_dir = state_dir.to_owned();
            handle.spawn(async move {
                for _ in 0..240 {
                    tokio::time::sleep(Duration::from_millis(500)).await;
                    if matches!(cache.try_open_disk(&state_dir, capacity, reserve).await, DiskOpen::Done) {
                        return;
                    }
                }
                tracing::warn!("OFC disk remained locked after graceful reload drain; continuing without disk cache");
            });
        }
    }

    async fn try_open_disk(&self, state_dir: &Path, capacity: usize, reserve: u64) -> DiskOpen {
        let state_dir = state_dir.to_owned();
        let volume = self.volume.clone();
        let opened = tokio::task::spawn_blocking(move || {
            Disk::open(&state_dir, capacity, reserve, (16, 16), &volume)
        })
        .await
        .context("join OFC disk initialization")
        .and_then(|result| result);
        match opened {
            Ok(Some(disk)) => {
                if self.disk.set(disk).is_err() {
                    tracing::warn!("OFC disk was already initialized");
                }
                DiskOpen::Done
            }
            Ok(None) => DiskOpen::Done,
            Err(error) if error.downcast_ref() == Some(&rustix::io::Errno::WOULDBLOCK) => {
                DiskOpen::Retry
            }
            Err(error) => {
                tracing::warn!(%error, "OFC disk unavailable; continuing without disk cache");
                DiskOpen::Done
            }
        }
    }

    pub fn can_prefetch(&self) -> bool {
        self.memory.is_some() || self.block_disk().is_some_and(|disk| disk.can_prefetch())
    }

    fn block_disk(&self) -> Option<&Arc<Disk>> {
        self.disk.get()
    }

    pub fn disk_contains(&self, key: &BlockKey) -> bool {
        self.disk.get().is_some_and(|disk| disk.contains(key))
    }

    pub fn pin(&self, key: BlockKey) -> Option<BlockRef> {
        if let Some(bytes) = self.memory.as_ref().and_then(|memory| memory.get(&key)) {
            return Some(BlockRef {
                key,
                storage: BlockStorage::Memory(bytes),
            });
        }
        let disk = self.block_disk()?;
        if let Some(bytes) = disk.inflight_read(&key) {
            return Some(BlockRef {
                key,
                storage: BlockStorage::Memory(bytes),
            });
        }
        let slot = disk.pin(key)?;
        Some(BlockRef {
            key,
            storage: BlockStorage::Disk(disk.clone(), slot),
        })
    }

    pub fn pin_all(&self, keys: &[BlockKey]) -> PinAllOutcome {
        let mut resolved: Vec<Option<BlockRef>> = Vec::with_capacity(keys.len());
        let mut disk_indices = Vec::new();
        let mut disk_keys = Vec::new();
        let disk = self.block_disk();

        for (index, &key) in keys.iter().enumerate() {
            if let Some(bytes) = self.memory.as_ref().and_then(|memory| memory.get(&key)) {
                resolved.push(Some(BlockRef {
                    key,
                    storage: BlockStorage::Memory(bytes),
                }));
            } else if let Some(bytes) = disk.and_then(|d| d.inflight_read(&key)) {
                resolved.push(Some(BlockRef {
                    key,
                    storage: BlockStorage::Memory(bytes),
                }));
            } else {
                resolved.push(None);
                disk_indices.push(index);
                disk_keys.push(key);
            }
        }

        if !disk_keys.is_empty() {
            let Some(disk) = disk else {
                return PinAllOutcome::Missing;
            };
            let slots = match disk.pin_many(&disk_keys) {
                DiskPinBatch::Pinned(slots) => slots,
                DiskPinBatch::Missing => return PinAllOutcome::Missing,
                DiskPinBatch::Busy => return PinAllOutcome::Busy,
            };
            for ((index, key), slot) in disk_indices.into_iter().zip(disk_keys).zip(slots) {
                resolved[index] = Some(BlockRef {
                    key,
                    storage: BlockStorage::Disk(disk.clone(), slot),
                });
            }
        }

        PinAllOutcome::Pinned(
            resolved
                .into_iter()
                .map(|entry| entry.expect("resolved OFC block reference"))
                .collect(),
        )
    }

    pub async fn stage(&self, namespace: u64, bytes: Bytes) -> Option<BlockRef> {
        if bytes.is_empty() || bytes.len() > BLOCK_SIZE {
            return None;
        }
        let sha256: [u8; 32] = if bytes.len() >= 16 << 10 {
            let chunk = bytes.clone();
            tokio::task::spawn_blocking(move || -> [u8; 32] { Sha256::digest(&chunk).into() })
                .await
                .ok()?
        } else {
            Sha256::digest(&bytes).into()
        };
        let key = BlockKey {
            namespace,
            sha256,
            length: bytes.len() as u32,
        };
        if let Some(existing) = self.pin(key) {
            return Some(existing);
        }
        if let Some(disk) = self.block_disk() {
            if let Some(slot) = disk.stage(key, bytes.clone()).await {
                return Some(BlockRef {
                    key,
                    storage: BlockStorage::Disk(disk.clone(), slot),
                });
            }
        }
        let memory = self.memory.as_ref()?.insert(key, &bytes)?;
        Some(BlockRef {
            key,
            storage: BlockStorage::Memory(memory),
        })
    }

    pub async fn read_local(&self, key: BlockKey) -> Option<Bytes> {
        if let Some(bytes) = self.memory.as_ref().and_then(|memory| memory.get(&key)) {
            return Some(bytes);
        }
        self.disk.get()?.read(key).await
    }

    pub fn join_origin(&self, key: BlockKey) -> Option<Read> {
        let flight = self
            .pending
            .lock()
            .expect("OFC pending lock poisoned")
            .get(&key)?
            .upgrade()?;
        flight
            .reading_origin
            .load(Ordering::Acquire)
            .then_some(Read::Pending(flight))
    }

    pub fn reserve(&self, key: BlockKey) -> Result<(Read, Option<Fill>)> {
        if let Some(bytes) = self.memory.as_ref().and_then(|memory| memory.get(&key)) {
            return Ok((Read::Ready(bytes), None));
        }
        let mut pending = self.pending.lock().expect("OFC pending lock poisoned");
        if let Some(receiver) = pending.get(&key).and_then(Weak::upgrade) {
            return Ok((Read::Pending(receiver), None));
        }
        if let Some(bytes) = self.memory.as_ref().and_then(|memory| memory.get(&key)) {
            return Ok((Read::Ready(bytes), None));
        }
        if pending.len() >= MAX_PENDING {
            pending.retain(|_, receiver| receiver.strong_count() != 0);
        }
        ensure!(
            pending.len() < MAX_PENDING,
            "OFC block read capacity exhausted"
        );
        let (result, receiver) = watch::channel(None);
        let flight = Arc::new(Flight {
            receiver,
            reading_origin: AtomicBool::new(false),
        });
        pending.insert(key, Arc::downgrade(&flight));
        let fill = Fill {
            key,
            pending: self.pending.clone(),
            result,
            flight: flight.clone(),
            published: false,
        };
        Ok((Read::Pending(flight), Some(fill)))
    }
}

impl Read {
    pub async fn bytes(self) -> Result<Bytes> {
        match self {
            Self::Ready(bytes) => Ok(bytes),
            Self::Pending(flight) => {
                let mut receiver = flight.receiver.clone();
                let result = receiver
                    .wait_for(Option::is_some)
                    .await
                    .context("OFC block read was interrupted")?;
                match result.as_ref().expect("nonempty OFC block result") {
                    Ok(bytes) => Ok(bytes.clone()),
                    Err(error) => Err(anyhow::anyhow!("{error}")),
                }
            }
        }
    }
}

impl Fill {
    pub fn mark_origin(&self) {
        self.flight.reading_origin.store(true, Ordering::Release);
    }

    pub async fn read_disk(&self, cache: &Cache) -> Option<Bytes> {
        cache.disk.get()?.read(self.key).await
    }

    pub fn publish_from_disk(self, cache: &Cache, bytes: Bytes) {
        self.publish(cache, bytes, false);
    }

    /// The source must verify this block against its trusted descriptor before publishing.
    pub fn publish_verified(self, cache: &Cache, bytes: Bytes) {
        self.publish(cache, bytes, true);
    }

    fn publish(mut self, cache: &Cache, bytes: Bytes, store_on_disk: bool) {
        let disk = cache.block_disk().filter(|_| store_on_disk);
        // A disk hit shows a repeat access. Cold data only enters the memory
        // cache if there is no disk tier or the disk cannot take more work.
        let retained = if disk.is_none_or(|disk| !disk.can_prefetch()) {
            cache
                .memory
                .as_ref()
                .and_then(|memory| memory.insert(self.key, &bytes))
                .unwrap_or(bytes)
        } else {
            bytes
        };
        self.published = true;
        self.result.send_replace(Some(Ok(retained.clone())));
        if let Some(disk) = disk {
            disk.offer(self.key, retained);
        }
    }

    pub fn fail(self, error: Arc<str>) {
        self.result.send_replace(Some(Err(error)));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn dropped_and_failed_fills_remove_pending_entries_and_notify_waiters() {
        let cache = Cache::new(
            Settings {
                ofc_memory_capacity_mib: 1,
                ofc_disk_capacity_mib: 0,
                ..Default::default()
            },
            VolumeLedger::default(),
        );
        let key = BlockKey {
            namespace: 1,
            sha256: Sha256::digest(b"hello").into(),
            length: 5,
        };

        let (waiter, fill) = cache.reserve(key).unwrap();
        let fill = fill.unwrap();
        assert_eq!(cache.pending.lock().unwrap().len(), 1);
        drop(fill);
        assert!(cache.pending.lock().unwrap().is_empty());
        assert!(waiter.bytes().await.is_err());

        let (waiter, fill) = cache.reserve(key).unwrap();
        fill.unwrap().fail("origin failed".into());
        assert!(cache.pending.lock().unwrap().is_empty());
        assert!(waiter.bytes().await.is_err());

        let (waiter, fill) = cache.reserve(key).unwrap();
        fill.unwrap()
            .publish_verified(&cache, Bytes::from_static(b"hello"));
        assert_eq!(waiter.bytes().await.unwrap(), Bytes::from_static(b"hello"));
    }

    #[tokio::test]
    async fn initialize_disk_recovers_in_background_after_lock_release() {
        let dir = tempfile::tempdir().unwrap();
        let ofc_dir = dir.path().join("ofc");
        std::fs::create_dir_all(&ofc_dir).unwrap();
        let owner = std::fs::OpenOptions::new()
            .write(true)
            .create(true)
            .truncate(false)
            .open(ofc_dir.join("owner.lock"))
            .unwrap();
        rustix::fs::flock(&owner, rustix::fs::FlockOperation::LockExclusive).unwrap();

        let cache = Arc::new(Cache::new(
            Settings {
                ofc_memory_capacity_mib: 1,
                ofc_disk_capacity_mib: 2,
                ofc_disk_reserve_mib: 0,
                ..Default::default()
            },
            VolumeLedger::default(),
        ));
        cache.initialize_disk(dir.path()).await;
        assert!(cache.block_disk().is_none());

        drop(owner);
        tokio::time::timeout(Duration::from_secs(3), async {
            while cache.block_disk().is_none() {
                tokio::time::sleep(Duration::from_millis(50)).await;
            }
        })
        .await
        .expect("background retry mounts OFC disk once old owner exits");
    }

    #[tokio::test]
    async fn stage_large_block_uses_memory_before_disk_on_read() {
        let dir = tempfile::tempdir().unwrap();
        let cache = Arc::new(Cache::new(
            Settings {
                ofc_memory_capacity_mib: 2,
                ofc_disk_capacity_mib: 4,
                ofc_disk_reserve_mib: 0,
                ..Default::default()
            },
            VolumeLedger::default(),
        ));
        cache.initialize_disk(dir.path()).await;
        assert!(cache.block_disk().is_some());

        let payload = Bytes::from(vec![b'k'; 24 << 10]);
        let staged = cache.stage(7, payload.clone()).await.unwrap();
        assert_eq!(staged.read(&cache).await.unwrap(), payload);
        assert!(cache.memory.as_ref().unwrap().get(&staged.key()).is_some());
        assert_eq!(staged.read(&cache).await.unwrap(), payload);
    }

    #[tokio::test]
    async fn stage_falls_back_to_memory_when_disk_is_busy_or_unmounted() {
        let dir = tempfile::tempdir().unwrap();
        let cache = Arc::new(Cache::new(
            Settings {
                ofc_memory_capacity_mib: 2,
                ofc_disk_capacity_mib: 4,
                ofc_disk_reserve_mib: 0,
                ..Default::default()
            },
            VolumeLedger::default(),
        ));

        let unmounted = Bytes::from(vec![b'u'; 4096]);
        let mem_ref = cache.stage(3, unmounted.clone()).await.unwrap();
        assert!(mem_ref.is_memory());
        assert_eq!(mem_ref.read(&cache).await.unwrap(), unmounted);

        cache.initialize_disk(dir.path()).await;
        let disk = cache.block_disk().expect("disk mounted");
        let _exhausted = disk.writes.acquire_many(16).await.unwrap();

        let busy_payload = Bytes::from(vec![b'b'; 8192]);
        let fallback_ref = cache.stage(3, busy_payload.clone()).await.unwrap();
        assert!(fallback_ref.is_memory());
        assert_eq!(fallback_ref.read(&cache).await.unwrap(), busy_payload);
    }
}
