mod disk;
mod memory;
pub(crate) mod peer;
mod volume;

use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use disk::Disk;
use memory::Memory;
use serde::{Deserialize, Serialize};
use std::{
    collections::HashMap,
    path::Path,
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc, Mutex, OnceLock, Weak,
    },
    time::Duration,
};
use tokio::sync::watch;

pub(crate) use disk::{ArchiveReader, ArchiveWriter};
pub(crate) use volume::VolumeLedger;

pub(crate) const BLOCK_SIZE: usize = 64 << 10;
const MAX_PENDING: usize = 512;

#[derive(Clone, Copy, Debug, PartialEq, Eq, Deserialize, Serialize)]
pub(crate) struct Settings {
    #[serde(default)]
    pub(crate) ofc_memory_capacity_mib: usize,
    #[serde(default)]
    pub(crate) ofc_disk_capacity_mib: usize,
    #[serde(default)]
    pub(crate) ofc_archive_capacity_mib: usize,
    #[serde(default = "default_disk_reserve")]
    pub(crate) ofc_disk_reserve_mib: u64,
    #[serde(default)]
    pub(crate) ofc_peer_port: u16,
}

const fn default_disk_reserve() -> u64 {
    128
}

impl Default for Settings {
    fn default() -> Self {
        Self {
            ofc_memory_capacity_mib: 0,
            ofc_disk_capacity_mib: 0,
            ofc_archive_capacity_mib: 0,
            ofc_disk_reserve_mib: default_disk_reserve(),
            ofc_peer_port: 0,
        }
    }
}

impl Settings {
    pub(crate) fn is_valid(&self) -> bool {
        self.ofc_memory_capacity_mib <= 512
            && self.ofc_disk_capacity_mib <= 4096
            && self.ofc_archive_capacity_mib <= self.ofc_disk_capacity_mib
            && self.ofc_disk_reserve_mib <= 1_048_576
    }
}

#[derive(Clone, Copy, Hash, PartialEq, Eq)]
pub(crate) struct BlockKey {
    pub(crate) namespace: u64,
    pub(crate) sha256: [u8; 32],
    pub(crate) length: u32,
}

pub(crate) struct Cache {
    memory: Option<Memory>,
    disk: OnceLock<Arc<Disk>>,
    settings: Settings,
    disk_limits: (usize, usize),
    volume: VolumeLedger,
    pending: Mutex<HashMap<BlockKey, Weak<Flight>>>,
}

pub(crate) struct BlockRef {
    key: BlockKey,
    storage: BlockStorage,
}

enum BlockStorage {
    Memory(Bytes),
    Disk(Arc<Disk>, Arc<disk::Slot>),
}

impl BlockRef {
    pub(crate) fn key(&self) -> BlockKey {
        self.key
    }

    pub(crate) async fn read(&self, cache: &Cache) -> Option<Bytes> {
        match &self.storage {
            BlockStorage::Memory(bytes) => Some(bytes.clone()),
            BlockStorage::Disk(disk, slot) => {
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

pub(crate) struct Flight {
    receiver: watch::Receiver<FlightResult>,
    reading_origin: AtomicBool,
}

pub(crate) enum Read {
    Ready(Bytes),
    Pending(Arc<Flight>),
}

pub(crate) struct Fill {
    key: BlockKey,
    result: watch::Sender<FlightResult>,
    // The pending lookup must stay joinable even if the first client disconnects.
    flight: Arc<Flight>,
}

impl Cache {
    pub(crate) fn new(settings: Settings, volume: VolumeLedger) -> Self {
        Self::with_disk_limits(settings, 8, 4, volume)
    }

    pub(crate) fn with_disk_limits(
        settings: Settings,
        reads: usize,
        writes: usize,
        volume: VolumeLedger,
    ) -> Self {
        Self {
            memory: Memory::new(settings.ofc_memory_capacity_mib << 20),
            disk: OnceLock::new(),
            settings,
            disk_limits: (reads, writes),
            volume,
            pending: Mutex::new(HashMap::new()),
        }
    }

    pub(crate) async fn initialize_disk(&self, state_dir: &Path) {
        let capacity = self.settings.ofc_disk_capacity_mib << 20;
        let archive_capacity = self.settings.ofc_archive_capacity_mib << 20;
        let reserve = self.settings.ofc_disk_reserve_mib << 20;
        let limits = self.disk_limits;
        for attempt in 0..16 {
            let state_dir = state_dir.to_owned();
            let volume = self.volume.clone();
            let opened = tokio::task::spawn_blocking(move || {
                Disk::open(
                    &state_dir,
                    capacity,
                    archive_capacity,
                    reserve,
                    limits,
                    &volume,
                )
            })
            .await
            .context("join OFC disk initialization")
            .and_then(|result| result);
            match opened {
                Ok(Some(disk)) => {
                    if self.disk.set(disk).is_err() {
                        tracing::warn!("OFC disk was already initialized");
                    }
                    return;
                }
                Ok(None) => return,
                Err(error)
                    if attempt < 15
                        && error.downcast_ref() == Some(&rustix::io::Errno::WOULDBLOCK) =>
                {
                    tokio::time::sleep(Duration::from_millis(250)).await;
                }
                Err(error) => {
                    tracing::warn!(%error, "OFC disk unavailable; continuing without disk cache");
                    return;
                }
            }
        }
    }

    pub(crate) fn can_prefetch(&self) -> bool {
        self.memory.is_some() || self.block_disk().is_some_and(|disk| disk.can_prefetch())
    }

    fn block_disk(&self) -> Option<&Arc<Disk>> {
        (self.settings.ofc_disk_capacity_mib > self.settings.ofc_archive_capacity_mib)
            .then(|| self.disk.get())
            .flatten()
    }

    pub(crate) fn disk_contains(&self, key: &BlockKey) -> bool {
        self.disk.get().is_some_and(|disk| disk.contains(key))
    }

    pub(crate) fn pin(&self, key: BlockKey) -> Option<BlockRef> {
        if let Some(bytes) = self.memory.as_ref().and_then(|memory| memory.get(&key)) {
            return Some(BlockRef {
                key,
                storage: BlockStorage::Memory(bytes),
            });
        }
        let disk = self.block_disk()?;
        let slot = disk.pin(key)?;
        Some(BlockRef {
            key,
            storage: BlockStorage::Disk(disk.clone(), slot),
        })
    }

    pub(crate) async fn stage(&self, namespace: u64, bytes: Bytes) -> Option<BlockRef> {
        use sha2::{Digest, Sha256};
        if bytes.is_empty() || bytes.len() > BLOCK_SIZE {
            return None;
        }
        let key = BlockKey {
            namespace,
            sha256: Sha256::digest(&bytes).into(),
            length: bytes.len() as u32,
        };
        if let Some(existing) = self.pin(key) {
            return Some(existing);
        }
        if let Some(disk) = self.block_disk() {
            let slot = disk.stage(key, bytes).await?;
            return Some(BlockRef {
                key,
                storage: BlockStorage::Disk(disk.clone(), slot),
            });
        }
        let memory = self.memory.as_ref()?.insert(key, &bytes)?;
        Some(BlockRef {
            key,
            storage: BlockStorage::Memory(memory),
        })
    }

    pub(crate) async fn read_local(&self, key: BlockKey) -> Option<Bytes> {
        if let Some(bytes) = self.memory.as_ref().and_then(|memory| memory.get(&key)) {
            return Some(bytes);
        }
        self.disk.get()?.read(key).await
    }

    pub(crate) fn join_origin(&self, key: BlockKey) -> Option<Read> {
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

    pub(crate) fn wants_archive(&self, digest: &[u8; 32], size: usize) -> bool {
        self.settings.ofc_archive_capacity_mib > 0
            && self
                .disk
                .get()
                .is_some_and(|disk| disk.wants_archive(digest, size))
    }

    pub(crate) async fn begin_archive(&self, digest: [u8; 32], size: usize) -> Result<Option<ArchiveWriter>> {
        match self.disk.get() {
            Some(disk) => disk.begin_archive(digest, size).await,
            None => Ok(None),
        }
    }

    pub(crate) fn archive_reader(&self, digest: &[u8; 32]) -> Option<ArchiveReader> {
        self.disk.get()?.archive_reader(digest)
    }

    pub(crate) async fn read_archive(
        &self,
        digest: [u8; 32],
        offset: u64,
        size: u32,
    ) -> Option<Bytes> {
        self.disk.get()?.read_archive(digest, offset, size).await
    }

    pub(crate) fn reserve(&self, key: BlockKey) -> Result<(Read, Option<Fill>)> {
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
            result,
            flight: flight.clone(),
        };
        Ok((Read::Pending(flight), Some(fill)))
    }
}

impl Read {
    pub(crate) async fn bytes(self) -> Result<Bytes> {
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
    pub(crate) fn mark_origin(&self) {
        self.flight.reading_origin.store(true, Ordering::Release);
    }

    pub(crate) async fn read_disk(&self, cache: &Cache) -> Option<Bytes> {
        cache.disk.get()?.read(self.key).await
    }

    pub(crate) fn publish_from_disk(self, cache: &Cache, bytes: Bytes) {
        self.publish(cache, bytes, false);
    }

    /// The source must verify this block against its trusted descriptor before publishing.
    pub(crate) fn publish_verified(self, cache: &Cache, bytes: Bytes) {
        self.publish(cache, bytes, true);
    }

    fn publish(self, cache: &Cache, bytes: Bytes, store_on_disk: bool) {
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
        self.result.send_replace(Some(Ok(retained.clone())));
        if let Some(disk) = disk {
            disk.offer(self.key, retained);
        }
    }

    pub(crate) fn fail(self, error: Arc<str>) {
        self.result.send_replace(Some(Err(error)));
    }
}
