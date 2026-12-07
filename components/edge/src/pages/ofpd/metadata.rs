use super::{
    format::{Digest, Span},
    origin::Origin,
    ReadSource, Release,
};
use openflare_ofc::peer::{Kind, Part, RegionalCache};
use anyhow::Result;
use bytes::Bytes;
use lru::LruCache;
use std::{
    collections::HashMap,
    num::NonZeroUsize,
    sync::{Arc, Mutex, Weak},
};
use tokio::sync::OnceCell;

const MEMORY_BYTES: usize = 8 << 20;
const MAX_ENTRIES: usize = 512;
const MAX_PENDING: usize = 64;

#[derive(Clone, Copy, Hash, PartialEq, Eq)]
struct Key(u64, Digest, u64, u32);

#[derive(Clone, Copy)]
enum FetchSource {
    Local,
    Peer,
    Origin,
}

type Fetch = OnceCell<Result<(Bytes, FetchSource), Arc<str>>>;

pub(super) struct Metadata {
    cache: Mutex<Cache>,
    pending: Mutex<HashMap<Key, Weak<Fetch>>>,
}

struct Cache {
    entries: LruCache<Key, Bytes>,
    bytes: usize,
}

impl Default for Metadata {
    fn default() -> Self {
        Self {
            cache: Mutex::new(Cache {
                entries: LruCache::new(NonZeroUsize::new(MAX_ENTRIES).unwrap()),
                bytes: 0,
            }),
            pending: Mutex::new(HashMap::new()),
        }
    }
}

impl Metadata {
    pub(super) async fn read(
        &self,
        origin: &Origin,
        release: &Release,
        span: Span,
        regional: Option<&RegionalCache>,
        source: Option<&ReadSource>,
    ) -> Result<Bytes> {
        let key = Key(release.project_id, span.digest, span.offset, span.size);
        if let Some(bytes) = self.get(&key) {
            return Ok(bytes);
        }
        let fetch = self.join_fetch(key)?;
        let result = fetch
            .get_or_init(|| async {
                if let Some(bytes) = self.get(&key) {
                    return Ok((bytes, FetchSource::Local));
                }
                let object = release.peer_object(Kind::Index).ok();
                let mut cached = None;
                if let Some((regional, object)) = regional.zip(object) {
                    let part = Part {
                        position: span.offset,
                        length: span.size,
                        digest: span.digest,
                    };
                    regional
                        .fetch(object, &[part], 1, |_, bytes| cached = Some(bytes))
                        .await;
                }
                let (bytes, fetched_from) = match cached {
                    Some(bytes) => (bytes, FetchSource::Peer),
                    None => (
                        origin
                            .metadata(release, span)
                            .await
                            .map_err(|error| Arc::<str>::from(error.to_string()))?,
                        FetchSource::Origin,
                    ),
                };
                self.insert(key, bytes.clone());
                Ok((bytes, fetched_from))
            })
            .await;
        self.clear_pending(&key, &fetch);
        match result {
            Ok((bytes, fetched_from)) => {
                if let Some(tracker) = source {
                    match fetched_from {
                        FetchSource::Local => {}
                        FetchSource::Peer => tracker.mark_peer(),
                        FetchSource::Origin => tracker.mark_origin(),
                    }
                }
                Ok(bytes.clone())
            }
            Err(error) => Err(anyhow::anyhow!("{error}")),
        }
    }

    pub(super) fn local(&self, project: u64, span: Span) -> Option<Bytes> {
        self.get(&Key(project, span.digest, span.offset, span.size))
    }

    fn join_fetch(&self, key: Key) -> Result<Arc<Fetch>> {
        let mut pending = self
            .pending
            .lock()
            .expect("OFPD metadata pending lock poisoned");
        if let Some(fetch) = pending.get(&key).and_then(Weak::upgrade) {
            return Ok(fetch);
        }
        if pending.len() >= MAX_PENDING {
            pending.retain(|_, fetch| fetch.strong_count() > 0);
        }
        anyhow::ensure!(
            pending.len() < MAX_PENDING,
            "too many concurrent OFPD index reads"
        );
        let fetch = Arc::new(OnceCell::new());
        pending.insert(key, Arc::downgrade(&fetch));
        Ok(fetch)
    }

    fn clear_pending(&self, key: &Key, fetch: &Arc<Fetch>) {
        let mut pending = self
            .pending
            .lock()
            .expect("OFPD metadata pending lock poisoned");
        if pending
            .get(key)
            .is_some_and(|weak| weak.as_ptr() == Arc::as_ptr(fetch))
        {
            pending.remove(key);
        }
    }

    fn get(&self, key: &Key) -> Option<Bytes> {
        self.cache
            .lock()
            .expect("OFPD metadata cache lock poisoned")
            .entries
            .get(key)
            .cloned()
    }

    fn insert(&self, key: Key, bytes: Bytes) {
        if bytes.len() > MEMORY_BYTES {
            return;
        }
        let mut cache = self
            .cache
            .lock()
            .expect("OFPD metadata cache lock poisoned");
        if let Some(existing) = cache.entries.pop(&key) {
            cache.bytes -= existing.len();
        }
        while cache.bytes + bytes.len() > MEMORY_BYTES || cache.entries.len() == MAX_ENTRIES {
            if let Some((_, evicted)) = cache.entries.pop_lru() {
                cache.bytes -= evicted.len();
            } else {
                return;
            }
        }
        cache.bytes += bytes.len();
        cache.entries.put(key, bytes);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn failed_metadata_fetch_is_removed_from_pending_so_retries_recover() {
        let meta = Metadata::default();
        let key = Key(7, [3u8; 32], 100, 64);

        let first = meta.join_fetch(key).unwrap();
        let first_res = first
            .get_or_init(|| async { Err::<(Bytes, FetchSource), Arc<str>>(Arc::from("transient error")) })
            .await;
        assert!(first_res.is_err());

        meta.clear_pending(&key, &first);
        // Keep `first` alive intentionally to prove cleanup doesn't rely on Weak refcount dropping.
        let second = meta.join_fetch(key).unwrap();
        assert!(!Arc::ptr_eq(&first, &second));
        let second_res = second
            .get_or_init(|| async {
                Ok::<(Bytes, FetchSource), Arc<str>>((
                    Bytes::from_static(b"recovered"),
                    FetchSource::Origin,
                ))
            })
            .await;
        assert_eq!(second_res.as_ref().unwrap().0.as_ref(), b"recovered");
        drop(first);
    }
}
