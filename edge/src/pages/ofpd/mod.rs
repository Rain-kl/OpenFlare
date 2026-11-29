mod format;
mod metadata;
mod origin;

pub(crate) use format::Descriptor;
pub(super) use format::Entry;
use format::{Root, BLOCKS_PER_PAGE, BLOCK_SIZE};
use metadata::Metadata;
use origin::Origin;

use crate::ofc::{self, BlockKey, Fill, Read};
use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use reqwest::Client;
use serde::{Deserialize, Serialize};
use std::{
    collections::{HashMap, VecDeque},
    path::{Path, PathBuf},
    sync::{Arc, RwLock},
};
use tokio::sync::{OwnedSemaphorePermit, Semaphore};

const CONCURRENT_REQUESTS: usize = 32;
const BLOCKS_PER_READ: u64 = 4;

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub(crate) struct Release {
    pub(crate) project_id: u64,
    pub(crate) deployment_id: u64,
    pub(crate) release_sequence: i64,
    pub(super) modified_unix: u64,
    pub(crate) descriptor: Descriptor,
}

impl Release {
    pub(crate) fn validate(&self) -> Result<()> {
        ensure!(
            self.project_id != 0
                && self.deployment_id != 0
                && self.release_sequence >= 0
                && self.modified_unix <= 253_402_300_799,
            "invalid OFPD release identity"
        );
        self.descriptor.root()?;
        Ok(())
    }
}

#[derive(Clone)]
pub(crate) struct Reader(Arc<ReaderState>);

struct ReaderState {
    state_path: PathBuf,
    releases: RwLock<HashMap<u64, Arc<Release>>>,
    origin: Origin,
    metadata: Metadata,
    admission: Arc<Semaphore>,
    payloads: ofc::Cache,
    origin_reads: Arc<Semaphore>,
}

impl Reader {
    pub(crate) fn open(
        state_dir: &Path,
        base_url: String,
        client: Client,
        cache_settings: ofc::Settings,
    ) -> Self {
        let state_path = state_dir.join("pages").join("ofpd-releases.json");
        let releases = match std::fs::read(&state_path) {
            Ok(data) => match serde_json::from_slice::<HashMap<u64, Arc<Release>>>(&data) {
                Ok(mut releases) => {
                    releases.retain(|project, release| {
                        *project == release.project_id && release.validate().is_ok()
                    });
                    releases
                }
                Err(error) => {
                    tracing::warn!(%error, "could not restore OFPD releases");
                    HashMap::new()
                }
            },
            Err(error) => {
                if error.kind() != std::io::ErrorKind::NotFound {
                    tracing::warn!(%error, "could not read OFPD release state");
                }
                HashMap::new()
            }
        };
        Self(Arc::new(ReaderState {
            state_path,
            releases: RwLock::new(releases),
            origin: Origin::new(base_url, client),
            metadata: Metadata::default(),
            admission: Arc::new(Semaphore::new(CONCURRENT_REQUESTS)),
            payloads: ofc::Cache::new(cache_settings),
            origin_reads: Arc::new(Semaphore::new(CONCURRENT_REQUESTS)),
        }))
    }

    pub(crate) fn authorize(&self, token: &str) {
        self.0.origin.authorize(token);
    }

    pub(crate) async fn initialize_disk(&self, state_dir: &Path) {
        self.0.payloads.initialize_disk(state_dir).await;
    }

    pub(crate) async fn verify_published_root(&self, project: u64) -> Result<()> {
        let release = self.release(project).context("OFPD release is missing")?;
        let span = release.descriptor.root()?;
        let data = self.0.metadata.read(&self.0.origin, &release, span).await?;
        Root::parse(&data, &release.descriptor)?;
        Ok(())
    }

    pub(crate) fn release(&self, project: u64) -> Option<Arc<Release>> {
        self.0
            .releases
            .read()
            .expect("OFPD release lock poisoned")
            .get(&project)
            .cloned()
    }

    // The Pages synchronization loop is the only writer of the release map.
    pub(crate) async fn publish(&self, release: Release) -> Result<()> {
        release.validate()?;
        if let Some(previous) = self.release(release.project_id) {
            ensure!(
                release.release_sequence > previous.release_sequence || release == *previous,
                "out-of-order or conflicting OFPD release"
            );
            if *previous == release {
                return Ok(());
            }
        }
        let mut releases = self
            .0
            .releases
            .read()
            .expect("OFPD release lock poisoned")
            .clone();
        releases.insert(release.project_id, Arc::new(release));
        self.replace(releases).await
    }

    pub(crate) async fn retain_projects(
        &self,
        projects: &std::collections::HashSet<u64>,
    ) -> Result<()> {
        let mut releases = self
            .0
            .releases
            .read()
            .expect("OFPD release lock poisoned")
            .clone();
        let previous = releases.len();
        releases.retain(|project, _| projects.contains(project));
        if previous != releases.len() {
            self.replace(releases).await?;
        }
        Ok(())
    }

    async fn replace(&self, releases: HashMap<u64, Arc<Release>>) -> Result<()> {
        let state = self.0.clone();
        tokio::task::spawn_blocking(move || {
            crate::config::persist_private_json(&state.state_path, &releases)?;
            *state.releases.write().expect("OFPD release lock poisoned") = releases;
            Ok(())
        })
        .await?
    }

    pub(super) async fn open_release(&self, release: Arc<Release>) -> Result<Lookup> {
        let admission = self
            .0
            .admission
            .clone()
            .try_acquire_owned()
            .context("OFPD request capacity exhausted")?;
        let span = release.descriptor.root()?;
        let data = self.0.metadata.read(&self.0.origin, &release, span).await?;
        let root = Root::parse(&data, &release.descriptor)?;
        Ok(Lookup {
            reader: self.0.clone(),
            release,
            root,
            _admission: admission,
        })
    }
}

pub(super) struct Lookup {
    reader: Arc<ReaderState>,
    release: Arc<Release>,
    root: Root,
    _admission: OwnedSemaphorePermit,
}

impl Lookup {
    pub(super) async fn find(&self, path: &str) -> Result<Option<Entry>> {
        let Some((index, span)) = self.root.path_page(path) else {
            return Ok(None);
        };
        let data = self
            .reader
            .metadata
            .read(&self.reader.origin, &self.release, span)
            .await?;
        self.root.find(&data, index, path)
    }

    pub(super) fn body(&self, start: u64, end: u64, file_end: u64) -> Body<'_> {
        Body {
            lookup: self,
            next: start,
            end,
            file_end,
            batch: VecDeque::with_capacity(BLOCKS_PER_READ as usize),
        }
    }
}

pub(super) struct Body<'a> {
    lookup: &'a Lookup,
    next: u64,
    end: u64,
    file_end: u64,
    batch: VecDeque<Read>,
}

impl Body<'_> {
    pub(super) async fn next(&mut self) -> Result<Option<Bytes>> {
        if self.next == self.end {
            return Ok(None);
        }
        let index = self.next / BLOCK_SIZE;
        if self.batch.is_empty() {
            self.open_batch(index).await?;
        }
        let block = self.batch.pop_front().context("OFPD batch ended early")?;
        let decoded = block.bytes().await?;
        let first = (self.next % BLOCK_SIZE) as usize;
        let limit = (self.end - index * BLOCK_SIZE).min(decoded.len() as u64) as usize;
        let output = decoded.slice(first..limit);
        self.next += output.len() as u64;
        Ok(Some(output))
    }

    async fn open_batch(&mut self, start: u64) -> Result<()> {
        let lookup = self.lookup;
        let required_end = self.end.div_ceil(BLOCK_SIZE);
        let cache = &lookup.reader.payloads;
        let prefetch_end = if cache.can_prefetch() {
            self.file_end.div_ceil(BLOCK_SIZE)
        } else {
            required_end
        };
        let end = prefetch_end
            .min(start + BLOCKS_PER_READ)
            .min((start / BLOCKS_PER_PAGE + 1) * BLOCKS_PER_PAGE);
        let page = lookup.root.block_page(start)?;
        let data = lookup
            .reader
            .metadata
            .read(&lookup.reader.origin, &lookup.release, page)
            .await?;
        let mut blocks = lookup.root.blocks(&data, start, end)?.into_iter();
        let first = blocks.next().context("OFPD empty batch")?;
        let first_key = lookup.block_key(&first);
        let (read, fill) = cache.reserve(first_key)?;
        self.batch.push_back(read);
        let Some(fill) = fill else {
            return Ok(());
        };
        let mut fills = VecDeque::with_capacity(BLOCKS_PER_READ as usize);
        fills.push_back((first, fill));
        if !cache.disk_contains(&first_key) {
            for (index, block) in (start + 1..).zip(blocks) {
                let key = lookup.block_key(&block);
                if cache.disk_contains(&key) {
                    break;
                }
                let Ok((read, Some(fill))) = cache.reserve(key) else {
                    break;
                };
                if index < required_end {
                    self.batch.push_back(read);
                }
                fills.push_back((block, fill));
            }
        }
        let reader = lookup.reader.clone();
        let release = lookup.release.clone();
        tokio::spawn(async move {
            reader.fill_batch(&release, fills).await;
        });
        Ok(())
    }
}

impl Lookup {
    fn block_key(&self, block: &format::Block) -> BlockKey {
        BlockKey {
            namespace: self.release.project_id,
            sha256: block.span.digest,
            length: block.decoded,
        }
    }
}

impl ReaderState {
    async fn fill_batch(&self, release: &Release, mut fills: VecDeque<(format::Block, Fill)>) {
        while let Some((_, fill)) = fills.front() {
            let Some(bytes) = fill.read_disk(&self.payloads).await else {
                break;
            };
            let (_, fill) = fills.pop_front().expect("OFPD disk fill exists");
            fill.publish_from_disk(&self.payloads, bytes);
        }
        let Some((first, _)) = fills.front() else {
            return;
        };
        let Ok(_permit) = self.origin_reads.try_acquire() else {
            fail_fills(fills, "OFPD origin read capacity exhausted");
            return;
        };
        let first = first.span.offset;
        let last = fills.back().expect("OFPD fill contains a block").0.end();
        // A verified extent page bounds a contiguous batch to four blocks.
        let mut data = match self
            .origin
            .read(release, first, (last - first) as u32)
            .await
        {
            Ok(data) => data,
            Err(error) => {
                fail_fills(fills, error.to_string());
                return;
            }
        };
        while let Some((block, fill)) = fills.pop_front() {
            let result = data
                .take(block.span.size as usize)
                .await
                .and_then(|encoded| block.decode(encoded));
            match result {
                Ok(bytes) => fill.publish_verified(&self.payloads, bytes),
                Err(error) => {
                    fills.push_front((block, fill));
                    fail_fills(fills, error.to_string());
                    return;
                }
            }
        }
    }
}

fn fail_fills(fills: VecDeque<(format::Block, Fill)>, error: impl Into<Arc<str>>) {
    let error = error.into();
    for (_, fill) in fills {
        fill.fail(error.clone());
    }
}
