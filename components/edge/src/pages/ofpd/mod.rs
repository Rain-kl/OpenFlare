mod format;
mod metadata;
mod origin;

pub(crate) use format::Descriptor;
pub(super) use format::Entry;
use format::{Root, BLOCKS_PER_PAGE, BLOCK_SIZE};
use metadata::Metadata;
use origin::Origin;

use openflare_ofc::peer::{self, CachePeers, Kind, Object, Part};
use openflare_ofc::{self as ofc, BlockKey, Fill, Read};
use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use reqwest::Client;
use serde::{Deserialize, Serialize};
use std::{
    collections::{HashMap, VecDeque},
    path::{Path, PathBuf},
    sync::{atomic::{AtomicU64, AtomicU8, Ordering}, Arc, RwLock},
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::sync::{mpsc, Semaphore};

const CONCURRENT_REQUESTS: usize = 32;
const BLOCKS_PER_READ: u64 = 4;
const SOURCE_PEER: u8 = 1;
const SOURCE_ORIGIN: u8 = 2;

#[derive(Clone, Default)]
pub(super) struct ReadSource(Arc<AtomicU8>);

impl ReadSource {
    pub(super) fn mark_peer(&self) {
        self.0.fetch_or(SOURCE_PEER, Ordering::Relaxed);
    }

    pub(super) fn mark_origin(&self) {
        self.0.fetch_or(SOURCE_ORIGIN, Ordering::Relaxed);
    }

    pub(super) fn cache_status(&self) -> &'static str {
        let flags = self.0.load(Ordering::Relaxed);
        if flags & SOURCE_ORIGIN != 0 {
            "PAGES_MISS"
        } else if flags & SOURCE_PEER != 0 {
            "PAGES_MESH"
        } else {
            "PAGES_HIT"
        }
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub(crate) struct Release {
    pub(crate) project_id: u64,
    pub(crate) deployment_id: u64,
    pub(crate) release_sequence: i64,
    pub(super) modified_unix: u64,
    pub(crate) descriptor: Descriptor,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(super) content: Option<crate::protocol::config::PagesDeployment>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(super) read_until: Option<u64>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub(super) catalog_managed: bool,
}

impl Release {
    pub(crate) fn has_content(&self) -> bool {
        self.content.is_some()
    }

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

    fn peer_object(&self, kind: Kind) -> Result<Object> {
        Ok(Object {
            project: self.project_id,
            deployment: self.deployment_id,
            artifact: self.descriptor.digest()?,
            kind,
        })
    }
}

#[derive(Clone)]
pub(crate) struct Reader(Arc<ReaderState>);

struct ReaderState {
    state_path: PathBuf,
    releases: RwLock<HashMap<u64, Arc<Release>>>,
    origin: Origin,
    catalog_until: AtomicU64,
    metadata: Metadata,
    admission: Arc<Semaphore>,
    payloads: Arc<ofc::Cache>,
    origin_reads: Arc<Semaphore>,
    cache_peers: CachePeers,
}

impl Reader {
    pub(crate) fn open(
        state_dir: &Path,
        base_url: String,
        client: Client,
        payloads: Arc<ofc::Cache>,
        cache_peers: CachePeers,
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
        let catalog_until = if releases.is_empty() {
            0
        } else {
            unix_seconds() + 60
        };
        Self(Arc::new(ReaderState {
            state_path,
            releases: RwLock::new(releases),
            origin: Origin::new(base_url, client),
            catalog_until: AtomicU64::new(catalog_until),
            metadata: Metadata::default(),
            admission: Arc::new(Semaphore::new(CONCURRENT_REQUESTS)),
            payloads,
            origin_reads: Arc::new(Semaphore::new(CONCURRENT_REQUESTS)),
            cache_peers,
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
        let lookup = self.open_release_internal(release, false).await?;
        let _ = lookup;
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

    pub(crate) fn renew_catalog(&self) {
        const CATALOG_TTL: u64 = 15 * 60;
        self.0.catalog_until.store(unix_seconds() + CATALOG_TTL, Ordering::Relaxed);
        self.0.origin.enable_direct();
    }

    pub(super) fn readable(&self, release: &Release) -> bool {
        self.0.readable(release)
    }

    pub(crate) async fn update_read_windows(
        &self,
        current: impl Iterator<Item = (u64, u64)>,
        retiring: impl Iterator<Item = ((u64, u64), u64)>,
    ) -> Result<()> {
        let current = current.collect::<HashMap<_, _>>();
        let retiring = retiring.collect::<HashMap<_, _>>();
        let mut releases = self
            .0
            .releases
            .read()
            .expect("OFPD release lock poisoned")
            .clone();
        let mut dirty = false;
        for release in releases.values_mut() {
            let project = release.project_id;
            let deployment = release.deployment_id;
            let until = if current.get(&project) == Some(&deployment) {
                None
            } else {
                Some(retiring.get(&(project, deployment)).copied().unwrap_or(0))
            };
            if release.read_until != until || !release.catalog_managed {
                let release = Arc::make_mut(release);
                release.read_until = until;
                release.catalog_managed = true;
                dirty = true;
            }
        }
        if dirty {
            self.replace(releases).await?;
        }
        Ok(())
    }

    // The Pages synchronization loop is the only writer of the release map.
    pub(crate) async fn publish(
        &self,
        mut release: Release,
        deployment: &crate::protocol::config::PagesDeployment,
        site_is_current: impl FnOnce() -> bool,
        catalog_managed: bool,
    ) -> Result<()> {
        release.validate()?;
        release.content = Some(crate::protocol::config::PagesDeployment {
            project_id: deployment.project_id,
            local_root: deployment.local_root.clone(),
            entry_file: deployment.entry_file.clone(),
            spa_fallback_enabled: deployment.spa_fallback_enabled,
            spa_fallback_path: deployment.spa_fallback_path.clone(),
            ..Default::default()
        });
        release.catalog_managed = catalog_managed;
        if let Some(previous) = self.release(release.project_id) {
            let same_artifact = release.release_sequence == previous.release_sequence
                && release.deployment_id == previous.deployment_id
                && release.descriptor == previous.descriptor;
            ensure!(
                release.release_sequence > previous.release_sequence || same_artifact,
                "out-of-order or conflicting OFPD release"
            );
            if *previous == release {
                return Ok(());
            }
        }
        let release = Arc::new(release);
        let entry = super::content_entry(deployment);
        let entry = entry.to_str().context("Pages entry must be UTF-8")?;
        tokio::time::timeout(Duration::from_secs(5), async {
            let lookup = self.open_release_internal(release.clone(), false).await?;
            let Some(Entry::File { offset, size, .. }) = lookup.find_internal(entry, false).await?
            else {
                anyhow::bail!("OFPD entry file is missing: {entry}");
            };
            if size != 0 {
                ensure!(
                    lookup
                        .body_internal(offset, offset + 1, offset + size, false)
                        .next()
                        .await?
                        .is_some(),
                    "OFPD entry body is missing"
                );
            }
            Ok::<_, anyhow::Error>(())
        })
        .await??;
        ensure!(site_is_current(), "site changed while verifying OFPD release");

        let mut releases = self
            .0
            .releases
            .read()
            .expect("OFPD release lock poisoned")
            .clone();
        releases.insert(release.project_id, release);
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
        self.open_release_internal(release, true).await
    }

    async fn open_release_internal(&self, release: Arc<Release>, admit: bool) -> Result<Lookup> {
        let _admission = if admit {
            Some(
                self.0
                    .admission
                    .try_acquire()
                    .context("OFPD request capacity exhausted")?,
            )
        } else {
            None
        };
        let span = release.descriptor.root()?;
        let source = ReadSource::default();
        let data = self.0.read_metadata(&release, span, Some(&source)).await?;
        let root = Root::parse(&data, &release.descriptor)?;
        Ok(Lookup {
            reader: self.0.clone(),
            release,
            root,
            source,
        })
    }
}

pub(super) struct Lookup {
    reader: Arc<ReaderState>,
    release: Arc<Release>,
    root: Root,
    source: ReadSource,
}

impl Lookup {
    pub(super) fn cache_status(&self) -> &'static str {
        self.source.cache_status()
    }

    pub(super) async fn find(&self, path: &str) -> Result<Option<Entry>> {
        self.find_internal(path, true).await
    }

    async fn find_internal(&self, path: &str, admit: bool) -> Result<Option<Entry>> {
        let _admission = if admit {
            Some(
                self.reader
                    .admission
                    .try_acquire()
                    .context("OFPD request capacity exhausted")?,
            )
        } else {
            None
        };
        let Some((index, span)) = self.root.path_page(path) else {
            return Ok(None);
        };
        let data = self
            .reader
            .read_metadata(&self.release, span, Some(&self.source))
            .await?;
        self.root.find(&data, index, path)
    }

    pub(super) fn body(&self, start: u64, end: u64, file_end: u64) -> Body<'_> {
        self.body_internal(start, end, file_end, true)
    }

    fn body_internal(&self, start: u64, end: u64, file_end: u64, admit: bool) -> Body<'_> {
        Body {
            lookup: self,
            next: start,
            end,
            file_end,
            admit,
            batch: VecDeque::with_capacity(BLOCKS_PER_READ as usize),
        }
    }
}

pub(super) struct Body<'a> {
    lookup: &'a Lookup,
    next: u64,
    end: u64,
    file_end: u64,
    admit: bool,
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
        let _admission = if self.admit {
            Some(
                lookup
                    .reader
                    .admission
                    .try_acquire()
                    .context("OFPD request capacity exhausted")?,
            )
        } else {
            None
        };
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
            .read_metadata(&lookup.release, page, Some(&lookup.source))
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
        let source = lookup.source.clone();
        tokio::spawn(async move {
            reader
                .fill_batch(&release, start, required_end, fills, Some(&source))
                .await;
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
    fn readable(&self, release: &Release) -> bool {
        let now = unix_seconds();
        (!release.catalog_managed || self.catalog_until.load(Ordering::Relaxed) > now)
            && release.read_until.is_none_or(|deadline| deadline > now)
    }

    async fn read_metadata(
        &self,
        release: &Release,
        span: format::Span,
        source: Option<&ReadSource>,
    ) -> Result<Bytes> {
        self.metadata
            .read(
                &self.origin,
                release,
                span,
                self.cache_peers.get().map(Arc::as_ref),
                source,
            )
            .await
    }

    async fn local_index(&self, object: &Object, span: format::Span) -> Option<Bytes> {
        self.metadata.local(object.project, span)
    }

    async fn fill_batch(
        &self,
        release: &Release,
        mut start: u64,
        required_end: u64,
        mut fills: VecDeque<(format::Block, Fill)>,
        source: Option<&ReadSource>,
    ) {
        while let Some((_, fill)) = fills.front() {
            let Some(bytes) = fill.read_disk(&self.payloads).await else {
                break;
            };
            let (_, fill) = fills.pop_front().expect("OFPD disk fill exists");
            fill.publish_from_disk(&self.payloads, bytes);
            start += 1;
        }
        if fills.is_empty() {
            return;
        }
        if let Some((regional, object)) = self
            .cache_peers
            .get()
            .zip(release.peer_object(Kind::Data).ok())
        {
            let parts = fills
                .iter()
                .enumerate()
                .map(|(index, (block, _))| Part {
                    position: start + index as u64,
                    length: block.decoded,
                    digest: block.span.digest,
                })
                .collect::<Vec<_>>();
            let required = required_end.saturating_sub(start).min(parts.len() as u64) as usize;
            let mut pending = fills.into_iter().map(Some).collect::<Vec<_>>();
            regional
                .fetch(object, &parts, required, |index, bytes| {
                    if let Some((_, fill)) = pending[index].take() {
                        if let Some(src) = source {
                            src.mark_peer();
                        }
                        fill.publish_verified(&self.payloads, bytes);
                    }
                })
                .await;
            fills = pending.into_iter().flatten().collect();
        }
        if fills.is_empty() {
            return;
        }
        if let Some(src) = source {
            src.mark_origin();
        }
        let Ok(_permit) = self.origin_reads.try_acquire() else {
            fail_fills(fills, "OFPD origin read capacity exhausted");
            return;
        };
        for (_, fill) in &fills {
            fill.mark_origin();
        }
        if let Err(error) = self.fill_origin(release, &mut fills).await {
            fail_fills(fills, error.to_string());
        }
    }

    async fn cached_peer_block(
        &self,
        _object: Object,
        _block: &format::Block,
        key: BlockKey,
    ) -> Option<Bytes> {
        self.payloads.read_local(key).await
    }

    async fn fill_origin(
        &self,
        release: &Release,
        fills: &mut VecDeque<(format::Block, Fill)>,
    ) -> Result<()> {
        while let Some((first, _)) = fills.front() {
            let mut end = first.span.offset;
            let mut count = 0;
            for (block, _) in fills.iter() {
                if block.span.offset != end {
                    break;
                }
                end = block.end();
                count += 1;
            }
            let mut data = self
                .origin
                .read(release, first.span.offset, (end - first.span.offset) as u32)
                .await?;
            for _ in 0..count {
                let (block, _) = fills.front().context("missing OFPD part")?;
                let block = *block;
                let raw = data.take(block.span.size as usize).await?;
                let decoded = tokio::task::spawn_blocking(move || block.decode(raw)).await??;
                let (_, fill) = fills.pop_front().context("missing OFPD fill")?;
                fill.publish_verified(&self.payloads, decoded);
            }
        }
        Ok(())
    }
}

#[async_trait::async_trait]
impl peer::Source for Reader {
    async fn read_local(
        &self,
        object: Object,
        parts: &[Part],
        join_origin: bool,
        output: mpsc::Sender<Option<Bytes>>,
    ) {
        let Some(release) = self.peer_release(object) else {
            return;
        };
        let Ok(root_span) = release.descriptor.root() else {
            return;
        };
        let root_bytes = self.0.local_index(&object, root_span).await;
        let root = root_bytes
            .as_ref()
            .and_then(|bytes| Root::parse(bytes, &release.descriptor).ok());
        let mut block_page = None;
        let deadline = tokio::time::Instant::now() + peer::ORIGIN_JOIN_BUDGET;
        for part in parts {
            let bytes = match object.kind {
                Kind::Index => {
                    let span = format::Span {
                        offset: part.position,
                        size: part.length,
                        digest: part.digest,
                    };
                    if span == root_span {
                        root_bytes.clone()
                    } else if root.as_ref().is_some_and(|root| root.contains_index(span)) {
                        self.0.local_index(&object, span).await
                    } else {
                        None
                    }
                }
                Kind::Data => {
                    let block = if let Some((root, span)) = root.as_ref().and_then(|root| {
                        root.block_page(part.position).ok().map(|span| (root, span))
                    }) {
                        if !block_page
                            .as_ref()
                            .is_some_and(|(cached, _)| *cached == span)
                        {
                            block_page = self
                                .0
                                .local_index(&object, span)
                                .await
                                .map(|bytes| (span, bytes));
                        }
                        block_page
                            .as_ref()
                            .and_then(|(_, bytes)| {
                                root.blocks(bytes, part.position, part.position + 1)
                                    .ok()?
                                    .pop()
                            })
                            .filter(|block| {
                                block.span.digest == part.digest && block.decoded == part.length
                            })
                    } else {
                        None
                    };
                    match block {
                        Some(block) => {
                            let key = BlockKey {
                                namespace: object.project,
                                sha256: part.digest,
                                length: part.length,
                            };
                            let cached = self.0.cached_peer_block(object, &block, key).await;
                            if cached.is_none() && join_origin {
                                match self.0.payloads.join_origin(key) {
                                    Some(read) => {
                                        let result =
                                            tokio::time::timeout_at(deadline, read.bytes())
                                                .await
                                                .ok()
                                                .and_then(Result::ok);
                                        if result.is_some() {
                                            tracing::debug!(
                                                "OFPD joined in-flight OFC origin block"
                                            );
                                        }
                                        result
                                    }
                                    None => None,
                                }
                            } else {
                                cached
                            }
                        }
                        None => None,
                    }
                }
            };
            if output.send(bytes).await.is_err() {
                break;
            }
        }
    }
}

impl Reader {
    fn peer_release(&self, object: Object) -> Option<Arc<Release>> {
        self.release(object.project).filter(|release| {
            if !self.readable(release) {
                return false;
            }
            release.deployment_id == object.deployment
                && release
                    .descriptor
                    .digest()
                    .is_ok_and(|digest| digest == object.artifact)
        })
    }
}

fn fail_fills(fills: VecDeque<(format::Block, Fill)>, error: impl Into<Arc<str>>) {
    let error = error.into();
    for (_, fill) in fills {
        fill.fail(error.clone());
    }
}

fn unix_seconds() -> u64 {
    SystemTime::now().duration_since(UNIX_EPOCH).unwrap_or_default().as_secs()
}
