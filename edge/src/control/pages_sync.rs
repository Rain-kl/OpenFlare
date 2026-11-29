use super::Runtime;
use crate::{config::AppliedConfig, pages::PagesSyncer};
use std::{
    collections::{HashMap, HashSet},
    time::Duration,
};
use tokio::{sync::Notify, time::Instant};

impl Runtime {
    pub(super) async fn sync_pages(&self, wake: &Notify) {
        let syncer = PagesSyncer::new(
            self.base_url.clone(),
            self.token.clone(),
            self.client.clone(),
            self.state_dir.join("pages"),
        );
        let mut retry_after = HashMap::new();
        loop {
            if let Some(config) = self.state.current() {
                self.sync_pages_projects(&syncer, &config, &mut retry_after)
                    .await;
            }
            wake.notified().await;
        }
    }

    async fn sync_pages_projects(
        &self,
        syncer: &PagesSyncer,
        config: &AppliedConfig,
        retry_after: &mut HashMap<u64, Instant>,
    ) {
        let mut projects = HashSet::new();
        let deployments = config
            .routes()
            .filter(|route| route.is_pages())
            .filter_map(|route| {
                route
                    .pages
                    .as_ref()
                    .filter(|deployment| projects.insert(deployment.project_id))
            })
            .collect::<Vec<_>>();
        retry_after.retain(|project, _| projects.contains(project));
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
            let result = self
                .prepare_pages_project(syncer, deployment, config.release_sequence)
                .await;
            if self
                .state
                .current()
                .is_none_or(|current| current.release_sequence != config.release_sequence)
            {
                return;
            }
            match result {
                Ok(Some(hash)) => {
                    retry_after.remove(&project_id);
                    if releases.get(&project_id) != Some(&hash) {
                        releases.insert(project_id, hash);
                        dirty = true;
                    }
                    if dirty {
                        dirty = self.publish_pages_releases(&releases).await.is_err();
                    }
                }
                Ok(None) => {
                    retry_after.remove(&project_id);
                }
                Err(error) => {
                    retry_after.insert(project_id, Instant::now() + Duration::from_secs(30));
                    tracing::warn!(project_id, %error, "could not prepare Pages release");
                }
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
        site_sequence: i64,
    ) -> anyhow::Result<Option<String>> {
        let latest = syncer.fetch_latest(deployment.project_id).await?;
        if let Some(delivery) = latest.delivery()? {
            anyhow::ensure!(
                self.state
                    .current()
                    .is_some_and(|config| config.release_sequence == site_sequence),
                "site changed while retrieving OFPD release"
            );
            self.pages_ofpd.publish(delivery).await?;
            return Ok(None);
        }
        if self.pages_ofpd.release(deployment.project_id).is_some() {
            // A new deployment can become active before the controller finishes
            // conversion. Keep the previous readable artifact during that window.
            return Ok(None);
        }
        syncer.ensure_project(deployment, latest).await.map(Some)
    }

    async fn publish_pages_releases(&self, releases: &HashMap<u64, String>) -> anyhow::Result<()> {
        let result = self.pages_releases.replace(releases.clone()).await;
        if let Err(error) = &result {
            tracing::warn!(%error, "could not persist Pages release pointers");
        }
        result
    }
}
