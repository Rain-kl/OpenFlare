use super::{
    volume::{Admission, Reservation, Volume},
    BlockKey, VolumeLedger, BLOCK_SIZE,
};
use anyhow::{Context, Result, ensure};
use bytes::Bytes;
use lru::LruCache;
use sha2::{Digest, Sha256};
use std::{
    collections::{BTreeMap, HashMap, HashSet},
    fs::{self, DirBuilder, File, OpenOptions},
    io::{self, Write},
    os::unix::fs::{DirBuilderExt, FileExt, OpenOptionsExt},
    path::{Path, PathBuf},
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, Ordering},
    },
    time::{Duration, Instant},
};
use tokio::sync::Semaphore;

const SEGMENT_SLOTS: usize = 1024;
const HEADER_SIZE: usize = 4096;
const READ_BUDGET: Duration = Duration::from_millis(12);
const WRITE_RETRY: Duration = Duration::from_secs(1);

pub(crate) struct Disk {
    store: Mutex<Store>,
    reads: Arc<Semaphore>,
    pub(crate) writes: Arc<Semaphore>,
    write_retry: Mutex<Option<Instant>>,
    inflight_writes: Mutex<HashMap<BlockKey, Bytes>>,
    pressure: AtomicBool,
    // Keep ownership until the last blocking read or write releases this volume.
    _owner: File,
}

pub(crate) enum DiskPin {
    Pinned(Arc<Slot>),
    Missing,
    Busy,
}

pub(crate) enum DiskPinBatch {
    Pinned(Vec<Arc<Slot>>),
    Missing,
    Busy,
}

struct Store {
    directory: PathBuf,
    volume: Volume,
    segments: BTreeMap<u64, Segment>,
    next_segment: u64,
    probation: LruCache<BlockKey, Arc<Slot>>,
    protected: LruCache<BlockKey, Arc<Slot>>,
    free: Vec<Arc<Slot>>,
    /// Segment IDs currently targeted by in-flight `write_all_at` I/O outside `store` lock.
    inflight_segments: HashMap<u64, usize>,
    protected_limit: usize,
    used: usize,
    capacity: usize,
    reserve: u64,
}

struct Segment {
    file: Arc<File>,
    slots: usize,
}

pub(crate) struct Slot {
    segment: u64,
    file: Arc<File>,
    offset: u64,
}

impl Disk {
    pub(crate) fn open(
        state: &Path,
        capacity: usize,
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
        let slots = capacity.saturating_sub(HEADER_SIZE) / BLOCK_SIZE;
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
                inflight_segments: HashMap::new(),
                protected_limit: slots - probation_limit,
                used: 0,
                capacity,
                reserve,
            }),
            reads: Arc::new(Semaphore::new(limits.0)),
            writes: Arc::new(Semaphore::new(limits.1)),
            write_retry: Mutex::new(None),
            inflight_writes: Mutex::new(HashMap::new()),
            pressure: AtomicBool::new(false),
            _owner: owner,
        })))
    }

    pub(crate) fn can_prefetch(&self) -> bool {
        !self.pressure.load(Ordering::Relaxed) && self.writes.available_permits() > 0
    }

    pub(crate) fn inflight_read(&self, key: &BlockKey) -> Option<Bytes> {
        self.inflight_writes
            .lock()
            .expect("OFC disk inflight writes lock poisoned")
            .get(key)
            .cloned()
    }

    pub(crate) fn contains(&self, key: &BlockKey) -> bool {
        self.inflight_read(key).is_some()
            || self
                .store
                .try_lock()
                .is_ok_and(|store| store.locate(key).is_some())
    }

    pub(crate) async fn read(self: &Arc<Self>, key: BlockKey) -> Option<Bytes> {
        if let Some(bytes) = self.inflight_read(&key) {
            return Some(bytes);
        }
        let permit = self.reads.clone().try_acquire_owned().ok()?;
        let slot = self.store.try_lock().ok()?.locate(&key)?.clone();
        let disk = self.clone();
        let read = tokio::task::spawn_blocking(move || {
            let _permit = permit;
            disk.read_slot(key, &slot)
        });
        tokio::time::timeout(READ_BUDGET, read).await.ok()?.ok()?
    }

    pub(crate) fn pin_status(&self, key: BlockKey) -> DiskPin {
        match self.store.try_lock() {
            Ok(store) => match store.locate(&key) {
                Some(slot) => DiskPin::Pinned(slot.clone()),
                None => DiskPin::Missing,
            },
            Err(std::sync::TryLockError::WouldBlock) => DiskPin::Busy,
            Err(std::sync::TryLockError::Poisoned(_)) => panic!("OFC disk index lock poisoned"),
        }
    }

    pub(crate) fn pin(&self, key: BlockKey) -> Option<Arc<Slot>> {
        match self.pin_status(key) {
            DiskPin::Pinned(slot) => Some(slot),
            DiskPin::Missing | DiskPin::Busy => None,
        }
    }

    pub(crate) fn pin_many(&self, keys: &[BlockKey]) -> DiskPinBatch {
        if keys.is_empty() {
            return DiskPinBatch::Pinned(Vec::new());
        }
        let store = match self.store.try_lock() {
            Ok(store) => store,
            Err(std::sync::TryLockError::WouldBlock) => return DiskPinBatch::Busy,
            Err(std::sync::TryLockError::Poisoned(_)) => panic!("OFC disk index lock poisoned"),
        };
        let mut slots = Vec::with_capacity(keys.len());
        for key in keys {
            let Some(slot) = store.locate(key) else {
                return DiskPinBatch::Missing;
            };
            slots.push(slot.clone());
        }
        DiskPinBatch::Pinned(slots)
    }

    pub(crate) async fn read_pinned(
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

    fn write_backoff_active(&self) -> bool {
        self.write_retry
            .lock()
            .expect("OFC disk retry lock poisoned")
            .is_some_and(|deadline| Instant::now() < deadline)
    }

    fn record_write_failure(&self) {
        *self
            .write_retry
            .lock()
            .expect("OFC disk retry lock poisoned") = Some(Instant::now() + WRITE_RETRY);
    }

    pub(crate) async fn stage(self: &Arc<Self>, key: BlockKey, bytes: Bytes) -> Option<Arc<Slot>> {
        if let Some(slot) = self.pin(key) {
            return Some(slot);
        }
        if self.write_backoff_active() {
            return None;
        }
        let permit = self.writes.clone().try_acquire_owned().ok()?;
        let disk = self.clone();
        let write = tokio::task::spawn_blocking(move || {
            let _permit = permit;
            if disk.write_backoff_active() {
                return None;
            }
            match disk.write_block(key, &bytes) {
                Ok(slot) => slot,
                Err(error) => {
                    tracing::warn!(%error, "OFC object block write skipped");
                    disk.record_write_failure();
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

    pub(crate) fn offer(self: &Arc<Self>, key: BlockKey, bytes: Bytes) {
        if self.write_backoff_active()
            || bytes.is_empty()
            || bytes.len() > BLOCK_SIZE
            || bytes.len() != key.length as usize
        {
            return;
        }
        let Ok(permit) = self.writes.clone().try_acquire_owned() else {
            return;
        };
        {
            let mut inflight = self
                .inflight_writes
                .lock()
                .expect("OFC disk inflight writes lock poisoned");
            inflight.insert(key, bytes.clone());
        }
        let disk = self.clone();
        tokio::task::spawn_blocking(move || {
            struct Cleanup<'a>(&'a Disk, BlockKey);
            impl Drop for Cleanup<'_> {
                fn drop(&mut self) {
                    self.0
                        .inflight_writes
                        .lock()
                        .expect("OFC disk inflight writes lock poisoned")
                        .remove(&self.1);
                }
            }
            let _permit = permit;
            let _cleanup = Cleanup(&disk, key);
            if disk.write_backoff_active() {
                return;
            }
            if let Err(error) = disk.write_block(key, &bytes) {
                tracing::warn!(%error, "OFC disk write skipped");
                disk.record_write_failure();
            }
        });
    }

    fn write_block(&self, key: BlockKey, data: &[u8]) -> Result<Option<Arc<Slot>>> {
        let mut slot = None;
        let mut _reservation = None;

        for _attempt in 0..2 {
            enum Plan {
                Existing(Arc<Slot>),
                Ready(Arc<Slot>),
                Grow {
                    directory: PathBuf,
                    volume: Volume,
                    reserve: u64,
                    new_segment_id: Option<u64>,
                    cost: usize,
                },
                Full,
            }

            let plan = {
                let mut store = self.store.lock().expect("OFC disk index lock poisoned");
                if let Some(existing) = store.locate(&key) {
                    Plan::Existing(existing.clone())
                } else if let Some(reused) = store.try_reuse_slot() {
                    *store.inflight_segments.entry(reused.segment).or_insert(0) += 1;
                    Plan::Ready(reused)
                } else {
                    let existing_seg = store.open_segment_id();
                    let cost = if existing_seg.is_some() {
                        BLOCK_SIZE
                    } else {
                        BLOCK_SIZE + HEADER_SIZE
                    };
                    if store.used + cost > store.capacity {
                        Plan::Full
                    } else {
                        let new_segment_id = if existing_seg.is_none() {
                            Some(store.allocate_segment_id())
                        } else {
                            None
                        };
                        Plan::Grow {
                            directory: store.directory.clone(),
                            volume: store.volume.clone(),
                            reserve: store.reserve,
                            new_segment_id,
                            cost,
                        }
                    }
                }
            };

            let (directory, volume, reserve, new_segment_id, cost) = match plan {
                Plan::Existing(existing) => return Ok(Some(existing)),
                Plan::Ready(ready) => {
                    slot = Some(ready);
                    break;
                }
                Plan::Full => {
                    self.pressure.store(true, Ordering::Relaxed);
                    return Ok(None);
                }
                Plan::Grow {
                    directory,
                    volume,
                    reserve,
                    new_segment_id,
                    cost,
                } => (directory, volume, reserve, new_segment_id, cost),
            };

            let reservation =
                match self.reserve_volume_unlocked(&directory, &volume, reserve, cost)? {
                    Some(res) => res,
                    None => {
                        self.pressure.store(true, Ordering::Relaxed);
                        return Ok(None);
                    }
                };
            self.pressure.store(false, Ordering::Relaxed);

            let created = if let Some(id) = new_segment_id {
                Some((id, create_segment_file(&directory, id)?))
            } else {
                None
            };

            enum Commit {
                Existing(Arc<Slot>),
                Acquired(Arc<Slot>),
                Retry,
                Full,
            }

            let mut orphan_segment: Option<(Arc<File>, PathBuf)> = None;
            let commit = {
                let mut store = self.store.lock().expect("OFC disk index lock poisoned");
                if let Some(existing) = store.locate(&key).cloned() {
                    if let Some((id, file)) = created {
                        orphan_segment = Some((file, store.segment_path(id)));
                    }
                    Commit::Existing(existing)
                } else if let Some((id, file)) = created {
                    if store.used + BLOCK_SIZE + HEADER_SIZE <= store.capacity {
                        store.segments.insert(
                            id,
                            Segment {
                                file: file.clone(),
                                slots: 1,
                            },
                        );
                        store.used += BLOCK_SIZE + HEADER_SIZE;
                        let new_slot = Arc::new(Slot {
                            segment: id,
                            file,
                            offset: HEADER_SIZE as u64,
                        });
                        *store.inflight_segments.entry(id).or_insert(0) += 1;
                        Commit::Acquired(new_slot)
                    } else {
                        orphan_segment = Some((file, store.segment_path(id)));
                        if let Some(reused) = store.try_reuse_slot() {
                            *store.inflight_segments.entry(reused.segment).or_insert(0) += 1;
                            Commit::Acquired(reused)
                        } else {
                            Commit::Full
                        }
                    }
                } else if let Some(new_slot) = store
                    .try_allocate_in_open_segment()
                    .or_else(|| store.try_reuse_slot())
                {
                    *store.inflight_segments.entry(new_slot.segment).or_insert(0) += 1;
                    Commit::Acquired(new_slot)
                } else if store.used + BLOCK_SIZE + HEADER_SIZE <= store.capacity {
                    Commit::Retry
                } else {
                    Commit::Full
                }
            };

            if let Some((file, path)) = orphan_segment {
                drop(file);
                if let Err(error) = fs::remove_file(&path) {
                    if error.kind() != io::ErrorKind::NotFound {
                        tracing::warn!(%error, "could not remove unused OFC segment");
                    }
                }
            }

            match commit {
                Commit::Existing(existing) => return Ok(Some(existing)),
                Commit::Acquired(acquired) => {
                    _reservation = Some(reservation);
                    slot = Some(acquired);
                    break;
                }
                Commit::Full => {
                    self.pressure.store(true, Ordering::Relaxed);
                    return Ok(None);
                }
                Commit::Retry => continue,
            }
        }

        let Some(slot) = slot else {
            return Ok(None);
        };
        let result = slot.file.write_all_at(data, slot.offset);
        let mut store = self.store.lock().expect("OFC disk index lock poisoned");
        store.finish_inflight_segment(slot.segment);
        if let Err(error) = result {
            store.free.push(slot);
            return Err(error.into());
        }
        if let Some(existing) = store.locate(&key).cloned() {
            store.free.push(slot);
            return Ok(Some(existing));
        }
        store.probation.put(key, slot.clone());
        Ok(Some(slot))
    }

    fn reserve_volume_unlocked(
        &self,
        directory: &Path,
        volume: &Volume,
        reserve: u64,
        cost: usize,
    ) -> Result<Option<Reservation>> {
        match volume.reserve(directory, reserve, cost)? {
            Admission::Reserved(reservation) => return Ok(Some(reservation)),
            Admission::Busy => return Ok(None),
            Admission::LowSpace => (),
        }
        let trim_path = {
            let mut store = self.store.lock().expect("OFC disk index lock poisoned");
            store.detach_trimmable_segment()
        };
        if let Some(path) = trim_path {
            match fs::remove_file(path) {
                Ok(()) => (),
                Err(error) if error.kind() == io::ErrorKind::NotFound => (),
                Err(error) => return Err(error.into()),
            }
        }
        Ok(match volume.reserve(directory, reserve, cost)? {
            Admission::Reserved(reservation) => Some(reservation),
            _ => None,
        })
    }
}

fn create_segment_file(directory: &Path, id: u64) -> Result<Arc<File>> {
    let path = directory.join(format!("{id:016x}.ofc"));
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
    Ok(Arc::new(file))
}

impl Store {
    fn finish_inflight_segment(&mut self, segment: u64) {
        if let Some(count) = self.inflight_segments.get_mut(&segment) {
            *count -= 1;
            if *count == 0 {
                self.inflight_segments.remove(&segment);
            }
        }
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

    fn open_segment_id(&self) -> Option<u64> {
        self.segments
            .iter()
            .find(|(_, segment)| segment.slots < SEGMENT_SLOTS)
            .map(|(&id, _)| id)
    }

    fn allocate_segment_id(&mut self) -> u64 {
        let id = self.next_segment;
        self.next_segment += 1;
        id
    }

    fn try_reuse_slot(&mut self) -> Option<Arc<Slot>> {
        if let Some(index) = self
            .free
            .iter()
            .rposition(|slot| Arc::strong_count(slot) == 1)
        {
            return Some(self.free.swap_remove(index));
        }
        let existing = self.open_segment_id();
        let cost = if existing.is_some() {
            BLOCK_SIZE
        } else {
            BLOCK_SIZE + HEADER_SIZE
        };
        if self.used + cost > self.capacity {
            return self.evict_probation();
        }
        None
    }

    fn try_allocate_in_open_segment(&mut self) -> Option<Arc<Slot>> {
        if self.used + BLOCK_SIZE > self.capacity {
            return None;
        }
        let id = self.open_segment_id()?;
        let segment = self.segments.get_mut(&id).expect("OFC segment exists");
        let slot = Arc::new(Slot {
            segment: id,
            file: segment.file.clone(),
            offset: (HEADER_SIZE + segment.slots * BLOCK_SIZE) as u64,
        });
        segment.slots += 1;
        self.used += BLOCK_SIZE;
        Some(slot)
    }

    fn evict_probation(&mut self) -> Option<Arc<Slot>> {
        let key = self
            .probation
            .iter()
            .rev()
            .find_map(|(key, slot)| (Arc::strong_count(slot) == 1).then_some(*key))?;
        self.probation.pop(&key)
    }

    fn detach_trimmable_segment(&mut self) -> Option<PathBuf> {
        let mut in_use: HashSet<u64> = self
            .probation
            .iter()
            .chain(self.protected.iter())
            .map(|(_, slot)| slot)
            .chain(&self.free)
            .filter(|slot| Arc::strong_count(slot) > 1)
            .map(|slot| slot.segment)
            .collect();
        in_use.extend(self.inflight_segments.keys().copied());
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
            .min_by_key(|id| (protected.contains(id), *id))?;
        for queue in [&mut self.probation, &mut self.protected] {
            let keys: Vec<_> = queue
                .iter()
                .filter_map(|(key, slot)| (slot.segment == candidate).then_some(*key))
                .collect();
            for key in keys {
                queue.pop(&key);
            }
        }
        self.free.retain(|slot| slot.segment != candidate);
        let segment = self
            .segments
            .remove(&candidate)
            .expect("OFC trimmed segment exists");
        self.used -= HEADER_SIZE + segment.slots * BLOCK_SIZE;
        Some(self.segment_path(candidate))
    }

    fn segment_path(&self, id: u64) -> PathBuf {
        self.directory.join(format!("{id:016x}.ofc"))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn protects_readers_and_reuses_slots_under_the_disk_quota() {
        let state = tempfile::tempdir().unwrap();
        let quota = HEADER_SIZE + BLOCK_SIZE * 5;
        let volumes = VolumeLedger::default();
        let disk = Disk::open(state.path(), quota, 0, (8, 4), &volumes)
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
        assert!(Disk::open(state.path(), quota, 0, (8, 4), &volumes).is_err());
        assert!(segment.is_file());
        drop(disk);
        assert!(Disk::open(state.path(), 0, 0, (8, 4), &volumes)
            .unwrap()
            .is_none());
        assert!(!segment.exists());
    }

    #[tokio::test]
    async fn concurrent_stage_writes_succeed_in_parallel_without_silent_drops() {
        let state = tempfile::tempdir().unwrap();
        let quota = HEADER_SIZE + BLOCK_SIZE * 16;
        let volumes = VolumeLedger::default();
        let disk = Disk::open(state.path(), quota, 0, (8, 4), &volumes)
            .unwrap()
            .unwrap();
        let _ = tokio::task::spawn_blocking(|| ()).await;
        let items: Vec<_> = (0u8..4)
            .map(|n| {
                let body = Bytes::from(vec![n + 10; BLOCK_SIZE]);
                let key = BlockKey {
                    namespace: 7,
                    sha256: Sha256::digest(&body).into(),
                    length: body.len() as u32,
                };
                (key, body)
            })
            .collect();

        let results = tokio::join!(
            disk.stage(items[0].0, items[0].1.clone()),
            disk.stage(items[1].0, items[1].1.clone()),
            disk.stage(items[2].0, items[2].1.clone()),
            disk.stage(items[3].0, items[3].1.clone()),
        );
        let slots = [results.0, results.1, results.2, results.3];
        for ((key, body), slot) in items.iter().zip(slots) {
            let slot = slot.expect("concurrent stage write must not silently drop");
            let read_back = disk.read_pinned(*key, slot).await.unwrap();
            assert_eq!(read_back.as_ref(), body.as_ref());
        }
        assert!(disk.store.lock().unwrap().inflight_segments.is_empty());
    }

    #[tokio::test]
    async fn pin_many_distinguishes_busy_and_eviction_scans_past_16_pinned_tail_blocks() {
        let state = tempfile::tempdir().unwrap();
        let quota = HEADER_SIZE + BLOCK_SIZE * 20;
        let volumes = VolumeLedger::default();
        let disk = Disk::open(state.path(), quota, 0, (16, 16), &volumes)
            .unwrap()
            .unwrap();
        let block = |n: u8| {
            let body = vec![n; BLOCK_SIZE];
            let key = BlockKey {
                namespace: 3,
                sha256: Sha256::digest(&body).into(),
                length: body.len() as u32,
            };
            (key, body)
        };
        let mut pinned = Vec::new();
        for n in 0..20 {
            let (key, body) = block(n);
            disk.write_block(key, &body).unwrap().expect("initial fill fits");
            if n < 17 {
                pinned.push(disk.pin(key).expect("tail block pinned"));
            }
        }
        // First 17 blocks in probation are pinned (strong_count > 1). New write must scan past
        // the first 16 entries and evict the 18th block (index 17).
        let (extra_k, extra_b) = block(99);
        assert!(disk.write_block(extra_k, &extra_b).unwrap().is_some());
        assert!(!disk.contains(&block(17).0));
        assert!(disk.contains(&extra_k));
        drop(pinned);

        let guard = disk.store.lock().unwrap();
        assert!(matches!(disk.pin_status(extra_k), DiskPin::Busy));
        assert!(matches!(disk.pin_many(&[extra_k]), DiskPinBatch::Busy));
        drop(guard);
        assert!(matches!(disk.pin_many(&[extra_k]), DiskPinBatch::Pinned(_)));
    }

    #[tokio::test]
    async fn offer_serves_inflight_reads_while_write_lock_is_contended() {
        let state = tempfile::tempdir().unwrap();
        let quota = HEADER_SIZE + BLOCK_SIZE * 4;
        let volumes = VolumeLedger::default();
        let disk = Disk::open(state.path(), quota, 0, (16, 16), &volumes)
            .unwrap()
            .unwrap();
        let body = Bytes::from(vec![42u8; BLOCK_SIZE]);
        let key = BlockKey {
            namespace: 9,
            sha256: Sha256::digest(&body).into(),
            length: body.len() as u32,
        };

        let (locked_tx, locked_rx) = std::sync::mpsc::channel();
        let (release_tx, release_rx) = std::sync::mpsc::channel();
        let holder_disk = disk.clone();
        let holder = std::thread::spawn(move || {
            let _guard = holder_disk.store.lock().unwrap();
            locked_tx.send(()).unwrap();
            let _ = release_rx.recv();
        });
        locked_rx.recv().unwrap();

        disk.offer(key, body.clone());
        assert!(disk.contains(&key));
        assert_eq!(disk.read(key).await.as_ref(), Some(&body));

        release_tx.send(()).unwrap();
        holder.join().unwrap();

        tokio::time::timeout(Duration::from_secs(2), async {
            while disk.pin(key).is_none() {
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
        })
        .await
        .expect("inflight write finishes onto disk");
    }

    #[tokio::test]
    async fn disk_uses_full_capacity_before_evicting_probation() {
        let state = tempfile::tempdir().unwrap();
        let quota = HEADER_SIZE + BLOCK_SIZE * 20;
        let volumes = VolumeLedger::default();
        let disk = Disk::open(state.path(), quota, 0, (16, 16), &volumes)
            .unwrap()
            .unwrap();
        let block = |n: u8| {
            let body = vec![n; BLOCK_SIZE];
            let key = BlockKey {
                namespace: 11,
                sha256: Sha256::digest(&body).into(),
                length: body.len() as u32,
            };
            (key, body)
        };

        // Write 20 cold blocks without promotion: full 100% disk capacity must be utilized
        // instead of prematurely churning inside the 20% probation limit (4 blocks).
        for n in 0u8..20 {
            let (key, body) = block(n);
            assert!(disk.write_block(key, &body).unwrap().is_some());
        }
        for n in 0u8..20 {
            assert!(
                disk.contains(&block(n).0),
                "cold block {n} should still fit in 20-slot disk"
            );
        }

        // Writing block 20 once full evicts the oldest probation block (0).
        let (k20, b20) = block(20);
        assert!(disk.write_block(k20, &b20).unwrap().is_some());
        assert!(!disk.contains(&block(0).0));
        assert!(disk.contains(&k20));

        // Promote 16 blocks (80% protected limit) and scan 10 cold blocks: protected blocks stay resident.
        for n in 1u8..=16 {
            let (key, _) = block(n);
            let slot = disk.pin(key).expect("block in probation");
            assert!(disk.read_pinned(key, slot).await.is_some());
        }
        for n in 30u8..40 {
            let (key, body) = block(n);
            assert!(disk.write_block(key, &body).unwrap().is_some());
        }
        for n in 1u8..=16 {
            assert!(
                disk.contains(&block(n).0),
                "protected block {n} must survive cold scan"
            );
        }
    }
}
