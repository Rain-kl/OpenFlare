use super::{BlockKey, BLOCK_SIZE};
use bytes::Bytes;
use std::sync::Arc;
use tinyufo::TinyUfo;
use tokio::sync::{OwnedSemaphorePermit, Semaphore};

const UNIT: usize = 4 << 10;

pub(super) struct Memory {
    cache: TinyUfo<BlockKey, CachedBlock>,
    capacity: Arc<Semaphore>,
}

#[derive(Clone)]
struct CachedBlock {
    key: BlockKey,
    bytes: Bytes,
}

struct PinnedBlock {
    bytes: Box<[u8]>,
    _capacity: OwnedSemaphorePermit,
}

impl AsRef<[u8]> for PinnedBlock {
    fn as_ref(&self) -> &[u8] {
        &self.bytes
    }
}

impl Memory {
    pub(super) fn new(capacity: usize) -> Option<Self> {
        let capacity = capacity / UNIT;
        let usable = capacity.checked_sub(BLOCK_SIZE / UNIT)?;
        Some(Self {
            cache: TinyUfo::new_compact(usable, usable),
            capacity: Arc::new(Semaphore::new(capacity)),
        })
    }

    pub(super) fn get(&self, key: &BlockKey) -> Option<Bytes> {
        let block = self.cache.get(key)?;
        // TinyUFO indexes by a 64-bit hash. Confirm the complete block identity.
        (block.key == *key).then_some(block.bytes)
    }

    pub(super) fn insert(&self, key: BlockKey, bytes: &Bytes) -> Option<Bytes> {
        if bytes.is_empty() || bytes.len() > BLOCK_SIZE || bytes.len() != key.length as usize {
            return None;
        }
        let units = bytes.len().div_ceil(UNIT) as u16;
        // Slices retained by in-flight responses keep their slot after eviction.
        let capacity = self
            .capacity
            .clone()
            .try_acquire_many_owned(units.into())
            .ok()?;
        let retained = Bytes::from_owner(PinnedBlock {
            bytes: Box::from(bytes.as_ref()),
            _capacity: capacity,
        });
        self.cache.put(
            key,
            CachedBlock {
                key,
                bytes: retained.clone(),
            },
            units,
        );
        Some(retained)
    }
}
