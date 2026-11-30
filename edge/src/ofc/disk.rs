use super::{BlockKey, BLOCK_SIZE};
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
use tokio::sync::Semaphore;

const SEGMENT_SLOTS: usize = 1024;
const HEADER_SIZE: usize = 4096;
const READ_BUDGET: Duration = Duration::from_millis(12);
const WRITE_RETRY: Duration = Duration::from_secs(1);
const MAX_ARCHIVES: usize = 128;

pub(super) struct Disk {
    store: Mutex<Store>,
    reads: Arc<Semaphore>,
    writes: Arc<Semaphore>,
    write_retry: Mutex<Option<Instant>>,
    pressure: AtomicBool,
    // Keep ownership until the last blocking read or write releases this volume.
    _owner: File,
}

struct Store {
    directory: PathBuf,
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
    archives: LruCache<[u8; 32], Arc<Archive>>,
}

struct Archive {
    file: File,
    size: u64,
    cost: usize,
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
                archives: LruCache::unbounded(),
            }),
            reads: Arc::new(Semaphore::new(limits.0)),
            writes: Arc::new(Semaphore::new(limits.1)),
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

    pub(super) async fn archive_has_space(self: &Arc<Self>, size: usize) -> bool {
        let disk = self.clone();
        tokio::task::spawn_blocking(move || {
            let store = disk.store.lock().expect("OFC disk index lock poisoned");
            store.can_admit_archive(archive_cost(size))
        })
        .await
        .is_ok_and(|space| space.unwrap_or(false))
    }

    pub(super) async fn read_archive(
        self: &Arc<Self>,
        digest: [u8; 32],
        offset: u64,
        size: u32,
    ) -> Option<Bytes> {
        let permit = self.reads.clone().try_acquire_owned().ok()?;
        let archive = self.store.try_lock().ok()?.archives.get(&digest)?.clone();
        if offset.checked_add(u64::from(size))? > archive.size {
            return None;
        }
        let disk = self.clone();
        let read = tokio::task::spawn_blocking(move || {
            let _disk = disk;
            let _permit = permit;
            let mut bytes = vec![0; size as usize];
            archive.file.read_exact_at(&mut bytes, offset).ok()?;
            Some(Bytes::from(bytes))
        });
        tokio::time::timeout(READ_BUDGET, read).await.ok()?.ok()?
    }

    pub(super) async fn store_archive(self: &Arc<Self>, digest: [u8; 32], bytes: Bytes) -> bool {
        let disk = self.clone();
        let result = tokio::task::spawn_blocking(move || disk.write_archive(digest, &bytes)).await;
        match result {
            Ok(Ok(stored)) => return stored,
            Ok(Err(error)) => tracing::warn!(%error, "OFC archive write skipped"),
            Err(error) => tracing::warn!(%error, "OFC archive writer interrupted"),
        }
        false
    }

    fn write_archive(&self, digest: [u8; 32], bytes: &[u8]) -> Result<bool> {
        // Page writes and archive writes share the same physical disk waterline.
        let Ok(_writer) = self.write_retry.try_lock() else {
            return Ok(false);
        };
        let actual: [u8; 32] = Sha256::digest(bytes).into();
        ensure!(actual == digest, "OFC archive digest mismatch");
        let cost = archive_cost(bytes.len());
        let directory = {
            let mut store = self.store.lock().expect("OFC disk index lock poisoned");
            if store.archives.contains(&digest) || !store.reserve_archive(cost)? {
                return Ok(false);
            }
            store.directory.clone()
        };
        // Anonymous files stay available to readers until their last reference
        // is dropped and are reclaimed by the OS if Edge exits.
        let mut file = tempfile::tempfile_in(directory)?;
        file.write_all(bytes)?;
        let archive = Arc::new(Archive {
            file,
            size: bytes.len() as u64,
            cost,
        });
        let mut store = self.store.lock().expect("OFC disk index lock poisoned");
        store.archive_used += cost;
        store.archives.put(digest, archive);
        Ok(true)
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
        let slot = {
            let mut store = self.store.lock().expect("OFC disk index lock poisoned");
            if let Some(slot) = store.locate(&key) {
                return Ok(Some(slot.clone()));
            }
            if !store.has_space()? {
                store.trim()?;
                if !store.has_space()? {
                    self.pressure.store(true, Ordering::Relaxed);
                    return Ok(None);
                }
            }
            self.pressure.store(false, Ordering::Relaxed);
            store.reserve_slot()?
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
    fn can_admit_archive(&self, cost: usize) -> Result<bool> {
        if cost > self.archive_capacity || !self.has_space_for(cost)? {
            return Ok(false);
        }
        let mut pinned_bytes = 0;
        let mut pinned_count = 0;
        for (_, archive) in self.archives.iter() {
            if Arc::strong_count(archive) > 1 {
                pinned_bytes += archive.cost;
                pinned_count += 1;
            }
        }
        Ok(pinned_bytes + cost <= self.archive_capacity && pinned_count < MAX_ARCHIVES)
    }

    fn reserve_archive(&mut self, cost: usize) -> Result<bool> {
        if cost > self.archive_capacity {
            return Ok(false);
        }
        // Avoid evicting the block tier to admit background archive traffic.
        while self.archive_used + cost > self.archive_capacity
            || self.archives.len() >= MAX_ARCHIVES
            || !self.has_space_for(cost)?
        {
            if !self.evict_archive() {
                return Ok(false);
            }
        }
        Ok(true)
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

    fn has_space(&self) -> Result<bool> {
        self.has_space_for(BLOCK_SIZE + HEADER_SIZE)
    }

    fn has_space_for(&self, cost: usize) -> Result<bool> {
        let stats = rustix::fs::statvfs(&self.directory)?;
        let available = stats.f_bavail.saturating_mul(stats.f_frsize);
        Ok(available >= self.reserve.saturating_add(cost as u64))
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

    fn trim(&mut self) -> Result<()> {
        while self.evict_archive() {
            if self.has_space()? {
                return Ok(());
            }
        }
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

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn protects_readers_and_reuses_slots_under_the_disk_quota() {
        let state = tempfile::tempdir().unwrap();
        let quota = HEADER_SIZE + BLOCK_SIZE * 5;
        let disk = Disk::open(state.path(), quota, 0, 0, (8, 4))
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
        assert!(Disk::open(state.path(), quota, 0, 0, (8, 4)).is_err());
        assert!(segment.is_file());
        drop(disk);
        assert!(Disk::open(state.path(), 0, 0, 0, (8, 4)).unwrap().is_none());
        assert!(!segment.exists());
    }
}
