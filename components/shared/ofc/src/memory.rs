use super::{BlockKey, BLOCK_SIZE};
use bytes::Bytes;
use std::sync::Arc;
use tinyufo::TinyUfo;
use tokio::sync::{OwnedSemaphorePermit, Semaphore};

const UNIT: usize = 4 << 10;

pub(crate) struct Memory {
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
    pub(crate) fn new(capacity: usize) -> Option<Self> {
        let total_units = capacity / UNIT;
        let block_units = BLOCK_SIZE / UNIT;
        if total_units < block_units * 2 {
            return None;
        }
        let headroom = (total_units / 8)
            .clamp(block_units, (16 << 20) / UNIT)
            .min(total_units - block_units);
        let usable = total_units - headroom;
        Some(Self {
            cache: TinyUfo::new_compact(usable, usable),
            capacity: Arc::new(Semaphore::new(total_units)),
        })
    }

    pub(crate) fn get(&self, key: &BlockKey) -> Option<Bytes> {
        let block = self.cache.get(key)?;
        // TinyUFO indexes by a 64-bit hash. Confirm the complete block identity.
        (block.key == *key).then_some(block.bytes)
    }

    pub(crate) fn insert(&self, key: BlockKey, bytes: &Bytes) -> Option<Bytes> {
        if bytes.is_empty() || bytes.len() > BLOCK_SIZE || bytes.len() != key.length as usize {
            return None;
        }
        if let Some(existing) = self.get(&key) {
            return Some(existing);
        }
        let units = bytes.len().div_ceil(UNIT) as u16;
        // Slices retained by in-flight responses keep their slot after eviction.
        let capacity = match self.capacity.clone().try_acquire_many_owned(units.into()) {
            Ok(permit) => permit,
            Err(_) => {
                // Advance epoch reclamation so recently evicted SkipMap nodes release permits.
                for _ in 0..4 {
                    crossbeam_epoch::pin().flush();
                }
                self.capacity
                    .clone()
                    .try_acquire_many_owned(units.into())
                    .ok()?
            }
        };
        let retained = Bytes::from_owner(PinnedBlock {
            bytes: Box::from(bytes.as_ref()),
            _capacity: capacity,
        });
        let retained_ptr = retained.as_ptr();
        let evicted = self.cache.put(
            key,
            CachedBlock {
                key,
                bytes: retained.clone(),
            },
            units,
        );
        let rejected = evicted
            .iter()
            .any(|kv| kv.data.key == key && kv.data.bytes.as_ptr() == retained_ptr);
        if !evicted.is_empty() {
            drop(evicted);
            crossbeam_epoch::pin().flush();
        }
        (!rejected).then_some(retained)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use sha2::{Digest, Sha256};

    fn make_block(namespace: u64, byte: u8, len: usize) -> (BlockKey, Bytes) {
        let bytes = Bytes::from(vec![byte; len]);
        let key = BlockKey {
            namespace,
            sha256: Sha256::digest(&bytes).into(),
            length: len as u32,
        };
        (key, bytes)
    }

    #[test]
    fn preserves_headroom_while_evicted_slices_remain_pinned() {
        let memory = Memory::new(2 << 20).expect("2 MiB memory tier");
        let (k1, b1) = make_block(1, 1, BLOCK_SIZE);
        let (k2, b2) = make_block(1, 2, BLOCK_SIZE);
        let held1 = memory.insert(k1, &b1).expect("admit block 1");
        let held2 = memory.insert(k2, &b2).expect("admit block 2");

        // Drive past usable capacity (1.75 MiB = 28 blocks) and past crossbeam-epoch's local
        // deferral threshold (~64 drops) while two evicted slices (> old 64 KiB headroom) remain held.
        let mut admitted = 0usize;
        for i in 3u16..=180 {
            let mut body = vec![0u8; BLOCK_SIZE];
            body[..2].copy_from_slice(&i.to_le_bytes());
            let bytes = Bytes::from(body);
            let k = BlockKey {
                namespace: 1,
                sha256: Sha256::digest(&bytes).into(),
                length: BLOCK_SIZE as u32,
            };
            if memory.insert(k, &bytes).is_some() {
                admitted += 1;
            }
        }
        assert!(
            admitted >= 60,
            "holding 2 evicted slices must not starve subsequent insertions (admitted={admitted})"
        );
        assert_eq!(held1.len(), BLOCK_SIZE);
        assert_eq!(held2.len(), BLOCK_SIZE);
        drop(held1);
        drop(held2);
        for _ in 0..4 {
            crossbeam_epoch::pin().flush();
        }
        assert!(memory.capacity.available_permits() >= BLOCK_SIZE / UNIT);
    }

    #[test]
    fn rejects_phantom_entry_when_tinylfu_rejects_cold_insertion() {
        let memory = Memory::new(256 << 10).expect("256 KiB memory tier");
        // Build frequency on hot keys so a cold single-access block can lose TinyLFU comparison.
        let mut hot = Vec::new();
        for i in 1u8..=4 {
            let (k, b) = make_block(2, i, BLOCK_SIZE);
            if memory.insert(k, &b).is_some() {
                hot.push(k);
            }
        }
        for _ in 0..8 {
            for k in &hot {
                let _ = memory.get(k);
            }
        }
        let mut saw_rejection = false;
        for i in 10u8..=40 {
            let (k, b) = make_block(2, i, BLOCK_SIZE);
            if memory.insert(k, &b).is_none() {
                assert!(memory.get(&k).is_none());
                saw_rejection = true;
                break;
            }
        }
        assert!(saw_rejection, "expected TinyLFU to reject a cold block under pressure");
    }
}
