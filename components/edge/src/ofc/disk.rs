use super::{
    volume::{Admission, Reservation, Volume},
    BlockKey, VolumeLedger, BLOCK_SIZE,
};
use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use lru::LruCache;
use sha2::{Digest, Sha256};
use std::{
    collections::{BTreeMap, HashSet},
    fs::{self, DirBuilder, File, OpenOptions},
    io::{self, Write},
    os::unix::fs::{DirBuilderExt, FileExt, OpenOptionsExt},
    path::{Path, PathBuf},
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc, Mutex,
    },
    time::{Duration, Instant},
};
use tokio::sync::{OwnedSemaphorePermit, Semaphore};

const SEGMENT_SLOTS: usize = 1024;
const HEADER_SIZE: usize = 4096;
const READ_BUDGET: Duration = Duration::from_millis(12);
const WRITE_RETRY: Duration = Duration::from_secs(1);
const MAX_ARCHIVES: usize = 128;

pub(super) struct Disk {
    store: Mutex<Store>,
    reads: Arc<Semaphore>,
    writes: Arc<Semaphore>,
    archive_writer: Arc<Semaphore>,
    write_retry: Mutex<Option<Instant>>,
    pressure: AtomicBool,
    // Keep ownership until the last blocking read or write releases this volume.
    _owner: File,
}

struct Store {
    directory: PathBuf,
    volume: Volume,
    segments: BTreeMap<u64, Segment>,
    next_segment: u64,
    probation: LruCache<BlockKey, Arc<Slot>>,
    protected: LruCache<BlockKey, Arc<Slot>>,
    free: Vec<Arc<Slot>>,
    probation_limit: usize,
    protected_limit: usize,
    used: usize,
    capacity: usize,
    reserve: u64,
    archive_capacity: usize,
    archive_used: usize,
    archive_reserved: usize,
    archives: LruCache<[u8; 32], Arc<Archive>>,
}

struct Archive {
    file: File,
    size: u64,
    cost: usize,
}

pub(crate) struct ArchiveReader {
    disk: Arc<Disk>,
    archive: Arc<Archive>,
}

pub(crate) struct ArchiveWriter {
    // Close failed or cancelled staging files before releasing their reservation.
    file: Option<File>,
    disk: Arc<Disk>,
    digest: [u8; 32],
    hash: Sha256,
    size: usize,
    written: usize,
    cost: usize,
    _permit: OwnedSemaphorePermit,
    reservation: Reservation,
}

struct Segment {
    file: Arc<File>,
    slots: usize,
}

pub(super) struct Slot {
    segment: u64,
    file: Arc<File>,
    offset: u64,
}

impl Disk {
    pub(super) fn open(
        state: &Path,
        capacity: usize,
        archive_capacity: usize,
        reserve: u64,
        limits: (usize, usize),
        volumes: &VolumeLedger,
    ) -> Result<Option<Arc<Self>>> {
        let directory = state.join("ofc");
        if capacity == 0 && !directory.try_exists()? {
            return Ok(None);
        }
        DirBuilder::new()
            .recursive(true)
            .mode(0o700)
            .create(&directory)?;
        let owner = OpenOptions::new()
            .write(true)
            .create(true)
            .truncate(false)
            .mode(0o600)
            .open(directory.join("owner.lock"))?;
        rustix::fs::flock(&owner, rustix::fs::FlockOperation::NonBlockingLockExclusive)
            .context("claim OFC disk volume")?;
        // The index is in memory. Clean segments left by previous processes after
        // obtaining exclusive ownership, including when storage has been disabled.
        for entry in fs::read_dir(&directory)? {
            let entry = entry?;
            let path = entry.path();
            if entry.file_type()?.is_file()
                && path.extension().is_some_and(|extension| extension == "ofc")
                && path
                    .file_stem()
                    .and_then(|stem| stem.to_str())
                    .is_some_and(|stem| {
                        stem.len() == 16 && stem.bytes().all(|byte| byte.is_ascii_hexdigit())
                    })
            {
                fs::remove_file(path)?;
            }
        }
        if capacity == 0 {
            return Ok(None);
        }
        let block_capacity = capacity.saturating_sub(archive_capacity);
        let slots = block_capacity.saturating_sub(HEADER_SIZE) / BLOCK_SIZE;
        let probation_limit = (slots / 5).max(1).min(slots);
        Ok(Some(Arc::new(Self {
            store: Mutex::new(Store {
                volume: volumes.volume(&directory)?,
                directory,
                segments: BTreeMap::new(),
                next_segment: 0,
                probation: LruCache::unbounded(),
                protected: LruCache::unbounded(),
                free: Vec::new(),
                probation_limit,
                protected_limit: slots - probation_limit,
                used: 0,
                capacity: block_capacity,
                reserve,
                archive_capacity,
                archive_used: 0,
                archive_reserved: 0,
                archives: LruCache::unbounded(),
            }),
            reads: Arc::new(Semaphore::new(limits.0)),
            writes: Arc::new(Semaphore::new(limits.1)),
            archive_writer: Arc::new(Semaphore::new(1)),
            write_retry: Mutex::new(None),
            pressure: AtomicBool::new(false),
            _owner: owner,
        })))
    }

    pub(super) fn can_prefetch(&self) -> bool {
        !self.pressure.load(Ordering::Relaxed) && self.writes.available_permits() > 0
    }

    pub(super) fn wants_archive(&self, digest: &[u8; 32], size: usize) -> bool {
        self.can_prefetch()
            && self.store.try_lock().is_ok_and(|store| {
                archive_cost(size) <= store.archive_capacity && !store.archives.contains(digest)
            })
    }

    pub(super) async fn begin_archive(
        self: &Arc<Self>,
        digest: [u8; 32],
        size: usize,
    ) -> Result<Option<ArchiveWriter>> {
        let Ok(permit) = self.archive_writer.clone().try_acquire_owned() else {
            return Ok(None);
        };
        let disk = self.clone();
        tokio::task::spawn_blocking(move || {
            let cost = archive_cost(size);
            let (staging, reservation) = {
                let mut store = disk.store.lock().expect("OFC disk index lock poisoned");
                if size == 0 || store.archives.contains(&digest) {
                    return Ok(None);
                }
                let Admission::Reserved(reservation) = store.reserve_space(cost)? else {
                    return Ok(None);
                };
                if !store.reserve_archive(cost) {
                    return Ok(None);
                }
                let file = tempfile::tempfile_in(&store.directory)?;
                store.archive_reserved += cost;
                (file, reservation)
            };
            Ok(Some(ArchiveWriter {
                file: Some(staging),
                disk,
                digest,
                hash: Sha256::new(),
                size,
                written: 0,
                cost,
                _permit: permit,
                reservation,
            }))
        })
        .await?
    }

    pub(super) async fn read_archive(
        self: &Arc<Self>,
        digest: [u8; 32],
        offset: u64,
        size: u32,
    ) -> Option<Bytes> {
        self.archive_reader(&digest)?.read(offset, size).await
    }

    pub(super) fn archive_reader(self: &Arc<Self>, digest: &[u8; 32]) -> Option<ArchiveReader> {
        let archive = self.store.try_lock().ok()?.archives.get(digest)?.clone();
        Some(ArchiveReader {
            disk: self.clone(),
            archive,
        })
    }

    pub(super) fn contains(&self, key: &BlockKey) -> bool {
        self.store
            .try_lock()
            .is_ok_and(|store| store.locate(key).is_some())
    }

    pub(super) async fn read(self: &Arc<Self>, key: BlockKey) -> Option<Bytes> {
        let permit = self.reads.clone().try_acquire_owned().ok()?;
        let slot = self.store.try_lock().ok()?.locate(&key)?.clone();
        let disk = self.clone();
        let read = tokio::task::spawn_blocking(move || {
            let _permit = permit;
            disk.read_slot(key, &slot)
        });
        tokio::time::timeout(READ_BUDGET, read).await.ok()?.ok()?
    }

    pub(super) fn pin(&self, key: BlockKey) -> Option<Arc<Slot>> {
        self.store.try_lock().ok()?.locate(&key).cloned()
    }

    pub(super) async fn read_pinned(
        self: &Arc<Self>,
        key: BlockKey,
        slot: Arc<Slot>,
    ) -> Option<Bytes> {
        let disk = self.clone();
        let read = async {
            let permit = disk.reads.clone().acquire_owned().await.ok()?;
            tokio::task::spawn_blocking(move || {
                let _permit = permit;
                disk.read_slot(key, &slot)
            })
            .await
            .ok()?
        };
        tokio::time::timeout(Duration::from_secs(5), read)
            .await
            .ok()?
    }

    pub(super) async fn stage(self: &Arc<Self>, key: BlockKey, bytes: Bytes) -> Option<Arc<Slot>> {
        if let Some(slot) = self.pin(key) {
            return Some(slot);
        }
        let permit = self.writes.clone().try_acquire_owned().ok()?;
        let disk = self.clone();
        let write = tokio::task::spawn_blocking(move || {
            let _permit = permit;
            let mut retry = disk.write_retry.try_lock().ok()?;
            if retry.is_some_and(|deadline| Instant::now() < deadline) {
                return None;
            }
            match disk.write_block(key, &bytes) {
                Ok(slot) => slot,
                Err(error) => {
                    tracing::warn!(%error, "OFC object block write skipped");
                    *retry = Some(Instant::now() + WRITE_RETRY);
                    None
                }
            }
        });
        tokio::time::timeout(Duration::from_millis(20), write)
            .await
            .ok()?
            .ok()?
    }

    fn read_slot(&self, key: BlockKey, slot: &Arc<Slot>) -> Option<Bytes> {
        let mut data = vec![0; key.length as usize];
        let result = slot
            .file
            .read_exact_at(&mut data, slot.offset)
            .map_err(anyhow::Error::from)
            .and_then(|()| {
                let actual: [u8; 32] = Sha256::digest(&data).into();
                ensure!(key.sha256 == actual, "OFC disk block digest mismatch");
                Ok(())
            });
        if let Err(error) = result {
            tracing::warn!(%error, segment = slot.segment, "OFC disk block dropped");
            let mut store = self.store.lock().expect("OFC disk index lock poisoned");
            store.invalidate(&key, slot);
            return None;
        }
        if let Ok(mut store) = self.store.try_lock() {
            store.touch(&key, slot);
        }
        Some(Bytes::from(data))
    }

    pub(super) fn offer(self: &Arc<Self>, key: BlockKey, bytes: Bytes) {
        let Ok(permit) = self.writes.clone().try_acquire_owned() else {
            return;
        };
        if bytes.is_empty() || bytes.len() > BLOCK_SIZE || bytes.len() != key.length as usize {
            return;
        }
        let disk = self.clone();
        tokio::task::spawn_blocking(move || {
            let _permit = permit;
            // Serialize writers without holding the lookup lock during positional I/O.
            let mut retry = disk
                .write_retry
                .lock()
                .expect("OFC disk writer lock poisoned");
            if retry.is_some_and(|deadline| Instant::now() < deadline) {
                return;
            }
            if let Err(error) = disk.write_block(key, &bytes) {
                tracing::warn!(%error, "OFC disk write skipped");
                *retry = Some(Instant::now() + WRITE_RETRY);
            }
        });
    }

    fn write_block(&self, key: BlockKey, data: &[u8]) -> Result<Option<Arc<Slot>>> {
        let (slot, _reservation) = {
            let mut store = self.store.lock().expect("OFC disk index lock poisoned");
            if let Some(slot) = store.locate(&key) {
                return Ok(Some(slot.clone()));
            }
            let Some(reservation) = store.reserve_block()? else {
                self.pressure.store(true, Ordering::Relaxed);
                return Ok(None);
            };
            self.pressure.store(false, Ordering::Relaxed);
            (store.reserve_slot()?, reservation)
        };
        let Some(slot) = slot else {
            return Ok(None);
        };
        let result = slot.file.write_all_at(data, slot.offset);
        let mut store = self.store.lock().expect("OFC disk index lock poisoned");
        if let Err(error) = result {
            store.free.push(slot);
            return Err(error.into());
        }
        store.probation.put(key, slot.clone());
        Ok(Some(slot))
    }
}

impl Store {
    fn reserve_archive(&mut self, cost: usize) -> bool {
        if cost > self.archive_capacity {
            return false;
        }
        // Avoid evicting the block tier to admit background archive traffic.
        while self.archive_used + self.archive_reserved + cost > self.archive_capacity
            || self.archives.len() >= MAX_ARCHIVES
        {
            if !self.evict_archive() {
                return false;
            }
        }
        true
    }

    fn evict_archive(&mut self) -> bool {
        let candidate = self
            .archives
            .iter()
            .rev()
            .find_map(|(digest, archive)| (Arc::strong_count(archive) == 1).then_some(*digest));
        let Some(digest) = candidate else {
            return false;
        };
        let old = self.archives.pop(&digest).expect("OFC archive exists");
        self.archive_used -= old.cost;
        true
    }

    fn locate(&self, key: &BlockKey) -> Option<&Arc<Slot>> {
        self.protected
            .peek(key)
            .or_else(|| self.probation.peek(key))
    }

    fn touch(&mut self, key: &BlockKey, slot: &Arc<Slot>) {
        if !self
            .locate(key)
            .is_some_and(|current| Arc::ptr_eq(current, slot))
        {
            return;
        }
        if self.protected.get(key).is_some() {
            return;
        }
        let slot = self.probation.pop(key).expect("OFC probation slot exists");
        self.protected.put(*key, slot);
        if self.protected.len() > self.protected_limit {
            let (key, slot) = self.protected.pop_lru().expect("OFC protected slot exists");
            self.probation.put(key, slot);
        }
    }

    fn invalidate(&mut self, key: &BlockKey, slot: &Arc<Slot>) {
        if !self
            .locate(key)
            .is_some_and(|current| Arc::ptr_eq(current, slot))
        {
            return;
        }
        let slot = self.probation.pop(key).or_else(|| self.protected.pop(key));
        self.free.push(slot.expect("OFC invalidated slot exists"));
    }

    fn reserve_block(&mut self) -> Result<Option<Reservation>> {
        let cost = BLOCK_SIZE + HEADER_SIZE;
        loop {
            match self.reserve_space(cost)? {
                Admission::Reserved(reservation) => return Ok(Some(reservation)),
                Admission::Busy => return Ok(None),
                Admission::LowSpace => (),
            }
            if !self.evict_archive() {
                break;
            }
        }
        self.trim_segment()?;
        Ok(match self.reserve_space(cost)? {
            Admission::Reserved(reservation) => Some(reservation),
            _ => None,
        })
    }

    fn reserve_space(&self, cost: usize) -> Result<Admission> {
        Ok(self.volume.reserve(&self.directory, self.reserve, cost)?)
    }

    fn reserve_slot(&mut self) -> Result<Option<Arc<Slot>>> {
        if self.probation.len() >= self.probation_limit {
            return Ok(self.evict_probation());
        }
        if let Some(index) = self
            .free
            .iter()
            .rposition(|slot| Arc::strong_count(slot) == 1)
        {
            return Ok(Some(self.free.swap_remove(index)));
        }
        let existing = self
            .segments
            .iter()
            .find(|(_, segment)| segment.slots < SEGMENT_SLOTS);
        let cost = if existing.is_some() {
            BLOCK_SIZE
        } else {
            BLOCK_SIZE + HEADER_SIZE
        };
        if self.used + cost > self.capacity {
            return Ok(self.evict_probation());
        }
        let id = match existing {
            Some((&id, _)) => id,
            None => self.create_segment()?,
        };
        let segment = self.segments.get_mut(&id).expect("OFC segment exists");
        let slot = Arc::new(Slot {
            segment: id,
            file: segment.file.clone(),
            offset: (HEADER_SIZE + segment.slots * BLOCK_SIZE) as u64,
        });
        segment.slots += 1;
        self.used += cost;
        Ok(Some(slot))
    }

    fn evict_probation(&mut self) -> Option<Arc<Slot>> {
        let key = self
            .probation
            .iter()
            .rev()
            .take(16)
            .find_map(|(key, slot)| (Arc::strong_count(slot) == 1).then_some(*key))?;
        self.probation.pop(&key)
    }

    fn create_segment(&mut self) -> Result<u64> {
        let id = self.next_segment;
        self.next_segment += 1;
        let path = self.segment_path(id);
        let mut file = OpenOptions::new()
            .read(true)
            .write(true)
            .create_new(true)
            .mode(0o600)
            .open(&path)?;
        let mut header = [0; HEADER_SIZE];
        header[..4].copy_from_slice(b"OFC\0");
        header[4..6].copy_from_slice(&1u16.to_le_bytes());
        header[6..8].copy_from_slice(&(HEADER_SIZE as u16).to_le_bytes());
        header[8..12].copy_from_slice(&(BLOCK_SIZE as u32).to_le_bytes());
        header[12..20].copy_from_slice(&id.to_le_bytes());
        if let Err(error) = file.write_all(&header) {
            // A partial header has no index entries, so cleanup is best effort.
            if let Err(cleanup) = fs::remove_file(&path) {
                tracing::warn!(%cleanup, "could not remove incomplete OFC segment");
            }
            return Err(error.into());
        }
        self.segments.insert(
            id,
            Segment {
                file: Arc::new(file),
                slots: 0,
            },
        );
        Ok(id)
    }

    fn trim_segment(&mut self) -> Result<()> {
        let in_use: HashSet<_> = self
            .probation
            .iter()
            .chain(self.protected.iter())
            .map(|(_, slot)| slot)
            .chain(&self.free)
            .filter(|slot| Arc::strong_count(slot) > 1)
            .map(|slot| slot.segment)
            .collect();
        let protected: HashSet<_> = self
            .protected
            .iter()
            .map(|(_, slot)| slot.segment)
            .collect();
        let candidate = self
            .segments
            .keys()
            .copied()
            .filter(|id| !in_use.contains(id))
            .min_by_key(|id| (protected.contains(id), *id));
        if let Some(id) = candidate {
            match fs::remove_file(self.segment_path(id)) {
                Ok(()) => (),
                Err(error) if error.kind() == io::ErrorKind::NotFound => (),
                Err(error) => return Err(error.into()),
            }
            for queue in [&mut self.probation, &mut self.protected] {
                let keys: Vec<_> = queue
                    .iter()
                    .filter_map(|(key, slot)| (slot.segment == id).then_some(*key))
                    .collect();
                for key in keys {
                    queue.pop(&key);
                }
            }
            self.free.retain(|slot| slot.segment != id);
            let segment = self
                .segments
                .remove(&id)
                .expect("OFC trimmed segment exists");
            self.used -= HEADER_SIZE + segment.slots * BLOCK_SIZE;
        }
        Ok(())
    }

    fn segment_path(&self, id: u64) -> PathBuf {
        self.directory.join(format!("{id:016x}.ofc"))
    }
}

fn archive_cost(size: usize) -> usize {
    size.div_ceil(HEADER_SIZE) * HEADER_SIZE + HEADER_SIZE
}

impl ArchiveReader {
    pub(crate) fn size(&self) -> u64 {
        self.archive.size
    }

    pub(crate) async fn read(&self, offset: u64, size: u32) -> Option<Bytes> {
        if offset.checked_add(u64::from(size))? > self.archive.size {
            return None;
        }
        let permit = self.disk.reads.clone().try_acquire_owned().ok()?;
        let archive = self.archive.clone();
        let disk = self.disk.clone();
        let read = tokio::task::spawn_blocking(move || {
            let _disk = disk;
            let _permit = permit;
            let mut bytes = vec![0; size as usize];
            archive.file.read_exact_at(&mut bytes, offset).ok()?;
            Some(Bytes::from(bytes))
        });
        tokio::time::timeout(READ_BUDGET, read).await.ok()?.ok()?
    }
}

impl ArchiveWriter {
    pub(crate) async fn append(self, bytes: Bytes) -> Result<Self> {
        ensure!(
            !bytes.is_empty()
                && bytes.len() <= BLOCK_SIZE
                && bytes.len() <= self.size - self.written,
            "invalid OFC archive chunk"
        );
        tokio::task::spawn_blocking(move || {
            let mut writer = self;
            let file = writer.file.as_mut().context("missing OFC staging file")?;
            let reserve = writer
                .disk
                .store
                .lock()
                .expect("OFC disk index lock poisoned")
                .reserve;
            let available = rustix::fs::fstatvfs(&*file)?;
            ensure!(
                available.f_bavail.saturating_mul(available.f_frsize)
                    >= reserve.saturating_add(bytes.len() as u64),
                "OFC volume below archive reserve"
            );
            file.write_all(&bytes)?;
            writer.hash.update(&bytes);
            writer.written += bytes.len();
            writer.reservation.consume(bytes.len() as u64);
            Ok(writer)
        })
        .await?
    }

    pub(crate) fn publish(mut self) -> Result<()> {
        ensure!(self.written == self.size, "incomplete OFC archive");
        let digest: [u8; 32] = std::mem::take(&mut self.hash).finalize().into();
        ensure!(digest == self.digest, "OFC archive digest mismatch");
        let archive = Arc::new(Archive {
            file: self.file.take().context("missing OFC staging file")?,
            size: self.size as u64,
            cost: self.cost,
        });
        let mut store = self
            .disk
            .store
            .lock()
            .expect("OFC disk index lock poisoned");
        store.archive_used += self.cost;
        store.archives.put(digest, archive);
        store.archive_reserved -= self.cost;
        Ok(())
    }
}

impl Drop for ArchiveWriter {
    fn drop(&mut self) {
        if let Some(file) = self.file.take() {
            drop(file);
            let mut store = self
                .disk
                .store
                .lock()
                .expect("OFC disk index lock poisoned");
            store.archive_reserved -= self.cost;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn archive_staging_releases_space_and_only_publishes_verified_bytes() {
        let state = tempfile::tempdir().unwrap();
        let good = Bytes::from(vec![7; BLOCK_SIZE]);
        let digest = Sha256::digest(&good).into();
        let capacity = archive_cost(good.len());
        let disk = Disk::open(
            state.path(),
            capacity,
            capacity,
            0,
            (8, 4),
            &VolumeLedger::default(),
        )
        .unwrap()
        .unwrap();
        let begin = || disk.begin_archive(digest, good.len());
        let writer = begin().await.unwrap().unwrap();
        let partial = writer.append(good.slice(..BLOCK_SIZE / 2)).await.unwrap();
        assert!(begin().await.unwrap().is_none());
        assert!(disk.archive_reader(&digest).is_none());
        drop(partial);
        let wrong = begin()
            .await
            .unwrap()
            .unwrap()
            .append(Bytes::from(vec![8; good.len()]))
            .await
            .unwrap();
        assert!(wrong.publish().is_err());
        assert!(disk.archive_reader(&digest).is_none());
        let writer = begin().await.unwrap().unwrap().append(good).await.unwrap();
        writer.publish().unwrap();
        let reader = disk.archive_reader(&digest).unwrap();
        assert!(disk
            .begin_archive([0; 32], BLOCK_SIZE)
            .await
            .unwrap()
            .is_none());
        assert_eq!(reader.size(), BLOCK_SIZE as u64);
        drop(reader);
        assert!(disk
            .begin_archive([0; 32], BLOCK_SIZE)
            .await
            .unwrap()
            .is_some());
    }

    #[tokio::test]
    async fn archive_reservation_counts_against_other_ofc_stores_on_the_volume() {
        let state = tempfile::tempdir().unwrap();
        let http = state.path().join("http");
        let stats = rustix::fs::statvfs(state.path()).unwrap();
        let available = stats.f_bavail * stats.f_frsize;
        let limit = available - (128 << 20);
        let archive_capacity = 64 << 20;
        let ledger = VolumeLedger::default();
        let pages = Disk::open(
            state.path(),
            archive_capacity,
            archive_capacity,
            limit,
            (2, 1),
            &ledger,
        )
        .unwrap()
        .unwrap();
        let http = Disk::open(&http, 8 << 20, 0, limit, (2, 1), &ledger)
            .unwrap()
            .unwrap();
        let volume = pages.store.lock().unwrap().volume.clone();
        let stats = rustix::fs::statvfs(state.path()).unwrap();
        let available = stats.f_bavail * stats.f_frsize;
        // Constrain available allocation deterministically without filling the filesystem.
        let Admission::Reserved(previous) = volume
            .reserve(
                state.path(),
                limit,
                (available - limit - (64 << 20)) as usize,
            )
            .unwrap()
        else {
            panic!("initial volume reservation failed");
        };
        let writer = pages
            .begin_archive([1; 32], 48 << 20)
            .await
            .unwrap()
            .unwrap();
        let store = http.store.lock().unwrap();
        assert!(matches!(
            store.reserve_space(32 << 20).unwrap(),
            Admission::Busy
        ));
        drop(writer);
        assert!(matches!(
            store.reserve_space(32 << 20).unwrap(),
            Admission::Reserved(_)
        ));
        drop(previous);
    }

    #[tokio::test]
    async fn protects_readers_and_reuses_slots_under_the_disk_quota() {
        let state = tempfile::tempdir().unwrap();
        let quota = HEADER_SIZE + BLOCK_SIZE * 5;
        let volumes = VolumeLedger::default();
        let disk = Disk::open(state.path(), quota, 0, 0, (8, 4), &volumes)
            .unwrap()
            .unwrap();
        let block = |number| {
            let body = vec![number; BLOCK_SIZE];
            let key = BlockKey {
                namespace: 1,
                sha256: Sha256::digest(&body).into(),
                length: body.len() as u32,
            };
            (key, body)
        };
        for number in 0..4 {
            let (key, body) = block(number);
            disk.write_block(key, &body).unwrap();
            let slot = disk
                .pin(key)
                .expect("written block can be pinned and promoted");
            assert_eq!(disk.read_pinned(key, slot).await.unwrap().as_ref(), &body);
        }
        let (cold, body) = block(4);
        disk.write_block(cold, &body).unwrap();
        let reader = disk.store.lock().unwrap().locate(&cold).unwrap().clone();
        let (next, body) = block(5);
        disk.write_block(next, &body).unwrap();
        assert!(!disk.contains(&next));
        assert_eq!(disk.read_slot(cold, &reader).unwrap()[0], 4);
        drop(reader);

        let (tail, body) = block(6);
        disk.write_block(tail, &body).unwrap();
        let slot = disk.pin(tail).expect("new block reuses the freed slot");
        assert_eq!(disk.read_pinned(tail, slot).await.unwrap()[0], 6);
        assert!(disk.contains(&block(3).0));
        assert!(!disk.contains(&block(0).0));

        let segment = state.path().join("ofc/0000000000000000.ofc");
        assert_eq!(segment.metadata().unwrap().len(), quota as u64);
        assert!(Disk::open(state.path(), quota, 0, 0, (8, 4), &volumes).is_err());
        assert!(segment.is_file());
        drop(disk);
        assert!(Disk::open(state.path(), 0, 0, 0, (8, 4), &volumes)
            .unwrap()
            .is_none());
        assert!(!segment.exists());
    }
}
