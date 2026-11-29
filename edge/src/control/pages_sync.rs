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
            let result = syncer.ensure_project(deployment).await;
            if self
                .state
                .current()
                .is_none_or(|current| current.release_sequence != config.release_sequence)
            {
                return;
            }
            match result {
                Ok(hash) => {
                    retry_after.remove(&project_id);
                    if releases.get(&project_id) != Some(&hash) {
                        releases.insert(project_id, hash);
                        dirty = true;
                    }
                    if dirty {
                        dirty = self.publish_pages_releases(&releases).await.is_err();
                    }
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

    async fn publish_pages_releases(&self, releases: &HashMap<u64, String>) -> anyhow::Result<()> {
        let result = self.pages_releases.replace(releases.clone()).await;
        if let Err(error) = &result {
            tracing::warn!(%error, "could not persist Pages release pointers");
        }
        result
    }
}
