use super::{config_sync::Resource, Runtime};
use crate::{
    config::AppliedConfig,
    pages::{PagesLatest, PagesSyncer},
};
use serde::Deserialize;
use std::{
    collections::{HashMap, HashSet},
    time::Duration,
};
use tokio::{
    sync::watch,
    time::{timeout, Instant},
};

pub(super) const KEY: &str = "pages-delivery.v1";
#[derive(Clone)]
pub(super) enum Update {
    Legacy,
    Unavailable,
    Catalog(Resource),
}

const MAX_CATALOG_BYTES: usize = 8 * 1024 * 1024;

#[derive(Deserialize)]
struct Catalog {
    site_revision: String,
    projects: Vec<PagesLatest>,
    retiring: Vec<Retiring>,
}

#[derive(Deserialize)]
struct Retiring {
    project_id: u64,
    deployment_id: u64,
    read_until: u64,
}

const LEGACY_DRAIN: Duration = Duration::from_secs(15 * 60);
const LEGACY_RECLAIM_INTERVAL: Duration = Duration::from_secs(5);
const LEGACY_RECLAIM_RETRY: Duration = Duration::from_secs(60);

#[derive(Default)]
struct LegacyReclaim {
    // None means all materialized releases for the project have been reclaimed.
    due: HashMap<u64, Option<Instant>>,
    next: Option<Instant>,
    cleanup_due: HashMap<u64, Instant>,
    next_cleanup: Option<Instant>,
    last_cleanup_project: Option<u64>,
}

enum PreparedPages {
    Legacy(String),
    Ofpd,
    Retained,
}

impl Runtime {
    pub(super) async fn sync_pages(&self, mut updates: watch::Receiver<Update>) {
        let syncer = PagesSyncer::new(
            self.base_url.clone(),
            self.token.clone(),
            self.client.clone(),
            self.state_dir.join("pages"),
            self.block_cache.clone(),
        );
        let mut retry_after = HashMap::new();
        let mut legacy = LegacyReclaim::default();
        let mut catalog: Option<(String, Catalog)> = None;
        loop {
            let update = updates.borrow_and_update().clone();
            if let Some(config) = self.state.current() {
                match update {
                    Update::Catalog(resource) => {
                        if catalog
                            .as_ref()
                            .is_none_or(|(digest, _)| *digest != resource.sha256)
                        {
                            match self.load_pages_catalog(&resource).await {
                                Ok(incoming) => {
                                    retry_after.clear();
                                    catalog = Some((resource.sha256.clone(), incoming));
                                }
                                Err(error) => {
                                    tracing::warn!(%error, "could not load Pages delivery catalog")
                                }
                            }
                        }
                        if let Some((_, active)) = catalog
                            .as_ref()
                            .filter(|(digest, _)| *digest == resource.sha256)
                        {
                            self.pages_ofpd.renew_catalog();
                            if resource.revision == config.version {
                                self.sync_pages_projects(
                                    &syncer,
                                    &config,
                                    Some(active),
                                    &mut retry_after,
                                    &mut legacy,
                                )
                                .await;
                            }
                        }
                    }
                    Update::Legacy => {
                        if catalog.take().is_some() {
                            retry_after.clear();
                        }
                        self.sync_pages_projects(
                            &syncer,
                            &config,
                            None,
                            &mut retry_after,
                            &mut legacy,
                        )
                        .await;
                    }
                    _ => (),
                }
            }
            if updates.changed().await.is_err() {
                return;
            }
        }
    }

    async fn load_pages_catalog(&self, resource: &Resource) -> anyhow::Result<Catalog> {
        let mut catalog: Catalog = resource.read_bounded(self, KEY, MAX_CATALOG_BYTES).await?;
        anyhow::ensure!(
            catalog.site_revision == resource.revision,
            "Pages delivery catalog does not match the site revision"
        );
        catalog
            .projects
            .sort_unstable_by_key(|entry| entry.project_id);
        let current = catalog.projects.iter().filter_map(|latest| {
            latest
                .delivery()
                .ok()
                .flatten()
                .map(|release| (release.project_id, release.deployment_id))
        });
        let retiring = catalog.retiring.iter().map(|release| {
            (
                (release.project_id, release.deployment_id),
                release.read_until,
            )
        });
        self.pages_ofpd
            .update_read_windows(current, retiring)
            .await?;
        Ok(catalog)
    }

    async fn sync_pages_projects(
        &self,
        syncer: &PagesSyncer,
        config: &AppliedConfig,
        catalog: Option<&Catalog>,
        retry_after: &mut HashMap<u64, Instant>,
        legacy: &mut LegacyReclaim,
    ) {
        let mut projects = HashSet::new();
        let mut deployments = config
            .routes()
            .filter(|route| route.is_pages())
            .filter_map(|route| {
                route
                    .pages
                    .as_ref()
                    .filter(|deployment| projects.insert(deployment.project_id))
            })
            .collect::<Vec<_>>();
        // Rotate the serial traversal after the last cleaned project. A fixed
        // order would always give the first project the global cleanup slot.
        if let Some(last) = legacy.last_cleanup_project {
            if let Some(index) = deployments.iter().position(|item| item.project_id == last) {
                let size = deployments.len();
                deployments.rotate_left((index + 1) % size);
            }
        }
        retry_after.retain(|project, _| projects.contains(project));
        legacy.due.retain(|project, _| projects.contains(project));
        legacy
            .cleanup_due
            .retain(|project, _| projects.contains(project));
        if let Err(error) = self.pages_ofpd.retain_projects(&projects).await {
            tracing::warn!(%error, "could not prune OFPD release pointers");
        }
        let mut releases = self.pages_releases.entries();
        let previous_len = releases.len();
        releases.retain(|project, _| projects.contains(project));
        let mut dirty = releases.len() != previous_len;

        // Legacy ZIP materialization stays serial to bound temporary space on small nodes.
        for deployment in deployments {
            let project_id = deployment.project_id;
            if retry_after
                .get(&project_id)
                .is_some_and(|until| *until > Instant::now())
            {
                continue;
            }
            let latest = match catalog {
                Some(catalog) => match catalog
                    .projects
                    .binary_search_by_key(&project_id, |entry| entry.project_id)
                {
                    Ok(index) => Ok(catalog.projects[index].clone()),
                    Err(_) => continue,
                },
                None => syncer.fetch_latest(project_id).await,
            };
            let result = match latest {
                Ok(latest) => {
                    self.prepare_pages_project(
                        syncer,
                        deployment,
                        latest,
                        catalog.is_none(),
                        config.release_sequence,
                    )
                    .await
                }
                Err(error) => Err(error),
            };
            if self
                .state
                .current()
                .is_none_or(|current| current.release_sequence != config.release_sequence)
            {
                return;
            }
            let prepared = match result {
                Ok(prepared) => {
                    retry_after.remove(&project_id);
                    prepared
                }
                Err(error) => {
                    retry_after.insert(project_id, Instant::now() + Duration::from_secs(30));
                    tracing::warn!(project_id, %error, "could not prepare Pages release");
                    // A low-space admission failure must not prevent reclaiming
                    // retired releases that would free space for the retry.
                    if let Some(published) = releases.get(&project_id) {
                        if legacy.cleanup_ready(project_id, Instant::now()) {
                            if let Err(cleanup_error) = syncer
                                .reclaim_obsolete_release(
                                    project_id,
                                    published,
                                    config.pages_releases.get(&project_id).map(String::as_str),
                                )
                                .await
                            {
                                tracing::warn!(project_id, %cleanup_error, "could not retire Pages release after failed preparation");
                            }
                        }
                    }
                    continue;
                }
            };
            match prepared {
                PreparedPages::Legacy(hash) => {
                    legacy.due.remove(&project_id);
                    if releases.get(&project_id) != Some(&hash) {
                        releases.insert(project_id, hash.clone());
                        dirty = true;
                    }
                    if dirty {
                        dirty = self.publish_pages_releases(&releases).await.is_err();
                    }
                    if !dirty && legacy.cleanup_ready(project_id, Instant::now()) {
                        if let Err(error) = syncer
                            .reclaim_obsolete_release(
                                project_id,
                                releases.get(&project_id).map_or("", String::as_str),
                                config.pages_releases.get(&project_id).map(String::as_str),
                            )
                            .await
                        {
                            tracing::warn!(project_id, %error, "could not retire obsolete Pages release");
                        }
                    }
                }
                PreparedPages::Ofpd if legacy.ready(project_id, Instant::now()) => {
                    if releases.contains_key(&project_id) {
                        let verified = timeout(
                            Duration::from_secs(1),
                            self.pages_ofpd.verify_published_root(project_id),
                        )
                        .await
                        .map_err(anyhow::Error::from)
                        .and_then(|result| result);
                        if let Err(error) = verified {
                            tracing::warn!(project_id, %error, "Pages legacy cache retained until OFPD index is readable");
                            legacy.defer(project_id, Instant::now(), LEGACY_RECLAIM_RETRY);
                            continue;
                        }
                    }
                    let removed = releases.remove(&project_id);
                    if removed.is_some() && self.publish_pages_releases(&releases).await.is_err() {
                        releases.extend(removed.map(|hash| (project_id, hash)));
                        legacy.defer(project_id, Instant::now(), LEGACY_RECLAIM_RETRY);
                        continue;
                    }
                    if removed.is_some() {
                        dirty = false;
                    }
                    match syncer.reclaim_legacy_release(project_id).await {
                        Ok(false) => {
                            legacy.due.insert(project_id, None);
                        }
                        Ok(true) => {
                            legacy.defer(project_id, Instant::now(), LEGACY_RECLAIM_INTERVAL * 2)
                        }
                        Err(error) => {
                            legacy.defer(project_id, Instant::now(), LEGACY_RECLAIM_RETRY);
                            tracing::warn!(project_id, %error, "could not reclaim a Pages legacy release");
                        }
                    }
                }
                PreparedPages::Ofpd | PreparedPages::Retained => (),
            }
        }
        if dirty {
            let _ = self.publish_pages_releases(&releases).await;
        }
    }

    async fn prepare_pages_project(
        &self,
        syncer: &PagesSyncer,
        deployment: &crate::protocol::config::PagesDeployment,
        latest: PagesLatest,
        verify_latest: bool,
        site_sequence: i64,
    ) -> anyhow::Result<PreparedPages> {
        latest.validate(deployment.project_id)?;
        if let Some(delivery) = latest.delivery()? {
            if delivery.deployment_id != latest.deployment_id
                && self
                    .pages_ofpd
                    .release(deployment.project_id)
                    .is_some_and(|release| release.has_content())
            {
                // A change of static root belongs to the new content, even
                // while the controller still offers its previous artifact.
                return Ok(PreparedPages::Retained);
            }
            self.pages_ofpd
                .publish(
                    delivery,
                    deployment,
                    || {
                        self.state
                            .current()
                            .is_some_and(|config| config.release_sequence == site_sequence)
                    },
                    !verify_latest,
                )
                .await?;
            return Ok(PreparedPages::Ofpd);
        }
        if self.pages_ofpd.release(deployment.project_id).is_some() {
            // A new deployment can become active before the controller finishes
            // conversion. Keep the previous readable artifact during that window.
            return Ok(PreparedPages::Retained);
        }
        syncer
            .ensure_project(deployment, latest, verify_latest)
            .await
            .map(PreparedPages::Legacy)
    }

    async fn publish_pages_releases(&self, releases: &HashMap<u64, String>) -> anyhow::Result<()> {
        let result = self.pages_releases.replace(releases.clone()).await;
        if let Err(error) = &result {
            tracing::warn!(%error, "could not persist Pages release pointers");
        }
        result
    }
}

impl LegacyReclaim {
    fn cleanup_ready(&mut self, project: u64, now: Instant) -> bool {
        if self.next_cleanup.is_some_and(|due| now < due)
            || self.cleanup_due.get(&project).is_some_and(|due| now < *due)
        {
            return false;
        }
        self.cleanup_due
            .insert(project, now + Duration::from_secs(60));
        self.next_cleanup = Some(now + LEGACY_RECLAIM_INTERVAL);
        self.last_cleanup_project = Some(project);
        true
    }

    fn defer(&mut self, project: u64, now: Instant, delay: Duration) {
        self.due.insert(project, Some(now + delay));
    }

    fn ready(&mut self, project: u64, now: Instant) -> bool {
        let due = self.due.entry(project).or_insert(Some(now + LEGACY_DRAIN));
        if due.is_some_and(|due| due <= now) && self.next.is_none_or(|next| next <= now) {
            self.next = Some(now + LEGACY_RECLAIM_INTERVAL);
            return true;
        }
        false
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn legacy_cleanup_rate_limits_scans_and_rotates_projects() {
        let start = Instant::now();
        let mut schedule = LegacyReclaim::default();
        assert!(schedule.cleanup_ready(1, start));
        assert!(!schedule.cleanup_ready(2, start));
        assert!(!schedule.cleanup_ready(1, start + Duration::from_secs(6)));
        assert!(schedule.cleanup_ready(2, start + Duration::from_secs(6)));
        assert!(!schedule.cleanup_ready(1, start + Duration::from_secs(59)));
        assert!(schedule.cleanup_ready(1, start + Duration::from_secs(61)));
    }

    #[test]
    fn cleanup_rotates_project_order_across_heartbeat_cycles() {
        let now = Instant::now();
        let mut legacy = LegacyReclaim::default();
        let mut projects = vec![1u64, 2, 3];
        for (elapsed, expected) in [(0, 1), (60, 2), (120, 3), (180, 1)] {
            if let Some(last) = legacy.last_cleanup_project {
                let index = projects.iter().position(|id| *id == last).unwrap();
                let len = projects.len();
                projects.rotate_left((index + 1) % len);
            }
            let current = now + Duration::from_secs(elapsed);
            let cleaned = projects
                .iter()
                .copied()
                .find(|id| legacy.cleanup_ready(*id, current));
            assert_eq!(cleaned, Some(expected));
        }
    }

    #[test]
    fn legacy_reclamation_waits_for_drain_and_limits_removal_rate() {
        let first = Instant::now();
        let mut legacy = LegacyReclaim::default();
        assert!(!legacy.ready(11, first));
        assert!(!legacy.ready(12, first));
        assert!(!legacy.ready(11, first + LEGACY_DRAIN - Duration::from_secs(1)));
        assert!(legacy.ready(11, first + LEGACY_DRAIN));
        legacy.defer(11, first + LEGACY_DRAIN, LEGACY_RECLAIM_RETRY);
        assert!(!legacy.ready(12, first + LEGACY_DRAIN));
        assert!(!legacy.ready(11, first + LEGACY_DRAIN + LEGACY_RECLAIM_INTERVAL));
        assert!(legacy.ready(12, first + LEGACY_DRAIN + LEGACY_RECLAIM_INTERVAL));
        legacy.due.insert(12, None);
        assert!(!legacy.ready(12, first + LEGACY_DRAIN + LEGACY_RECLAIM_INTERVAL * 2));
    }
}
