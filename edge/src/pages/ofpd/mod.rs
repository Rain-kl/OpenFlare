mod format;
mod metadata;
mod origin;

pub(crate) use format::Descriptor;
pub(super) use format::Entry;
use format::{Root, BLOCKS_PER_PAGE, BLOCK_SIZE};
use metadata::Metadata;
use origin::{Origin, RangeReader};

use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use reqwest::Client;
use serde::{Deserialize, Serialize};
use std::{
    collections::HashMap,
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
}

impl Reader {
    pub(crate) fn open(state_dir: &Path, base_url: String, client: Client) -> Self {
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
        }))
    }

    pub(crate) fn authorize(&self, token: &str) {
        self.0.origin.authorize(token);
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

    pub(super) async fn open_release(&self, release: Arc<Release>) -> Result<Lookup<'_>> {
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
            reader: &self.0,
            release,
            root,
            _admission: admission,
        })
    }
}

pub(super) struct Lookup<'a> {
    reader: &'a ReaderState,
    release: Arc<Release>,
    root: Root,
    _admission: OwnedSemaphorePermit,
}

impl Lookup<'_> {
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

    pub(super) fn body(&self, start: u64, end: u64) -> Body<'_> {
        Body {
            lookup: self,
            next: start,
            end,
            batch: None,
        }
    }
}

pub(super) struct Body<'a> {
    lookup: &'a Lookup<'a>,
    next: u64,
    end: u64,
    batch: Option<Batch>,
}

struct Batch {
    blocks: std::vec::IntoIter<format::Block>,
    data: RangeReader,
}

impl Body<'_> {
    pub(super) async fn next(&mut self) -> Result<Option<Bytes>> {
        if self.next == self.end {
            return Ok(None);
        }
        let index = self.next / BLOCK_SIZE;
        if self
            .batch
            .as_ref()
            .is_none_or(|batch| batch.blocks.len() == 0)
        {
            self.batch = Some(self.open_batch(index).await?);
        }
        let batch = self.batch.as_mut().context("OFPD batch missing")?;
        let block = batch.blocks.next().context("OFPD batch ended early")?;
        let encoded = batch.data.take(block.span.size as usize).await?;
        let decoded = block.decode(encoded)?;
        let first = (self.next % BLOCK_SIZE) as usize;
        let limit = (self.end - index * BLOCK_SIZE).min(decoded.len() as u64) as usize;
        let output = decoded.slice(first..limit);
        self.next += output.len() as u64;
        Ok(Some(output))
    }

    async fn open_batch(&self, start: u64) -> Result<Batch> {
        let lookup = self.lookup;
        let end = self
            .end
            .div_ceil(BLOCK_SIZE)
            .min(start + BLOCKS_PER_READ)
            .min((start / BLOCKS_PER_PAGE + 1) * BLOCKS_PER_PAGE);
        let page = lookup.root.block_page(start)?;
        let data = lookup
            .reader
            .metadata
            .read(&lookup.reader.origin, &lookup.release, page)
            .await?;
        let blocks = lookup.root.blocks(&data, start, end)?;
        let first = blocks.first().context("OFPD empty batch")?.span.offset;
        let last = blocks.last().context("OFPD empty batch")?.end();
        let length = u32::try_from(last - first)?;
        let data = lookup
            .reader
            .origin
            .read(&lookup.release, first, length)
            .await?;
        Ok(Batch {
            blocks: blocks.into_iter(),
            data,
        })
    }
}
