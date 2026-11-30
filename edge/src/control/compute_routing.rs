use serde::Deserialize;
use std::collections::BTreeMap;
use std::fmt;
use std::sync::{Arc, RwLock};
use std::time::{SystemTime, UNIX_EPOCH};

#[derive(Deserialize)]
pub(crate) struct RelayPath {
    pub(crate) relay_id: u64,
    pub(crate) gateway_url: Arc<str>,
    pub(crate) gateway_secret: String,
    pub(crate) grant: String,
    expires_at: u64,
}

impl RelayPath {
    pub(crate) fn valid(&self) -> bool {
        let Ok(now) = SystemTime::now().duration_since(UNIX_EPOCH) else {
            return false;
        };
        self.expires_at.saturating_sub(now.as_secs()) > 1
    }
}

#[derive(Deserialize)]
pub(crate) struct RemoteRoute {
    project_id: u64,
    pub(crate) deployment_id: u64,
    release_sequence: u64,
    pub(crate) tunnel_id: u64,
    pub(crate) relays: Vec<RelayPath>,
}

impl fmt::Debug for RemoteRoute {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("RemoteRoute")
            .field("project_id", &self.project_id)
            .field("deployment_id", &self.deployment_id)
            .field("tunnel_id", &self.tunnel_id)
            .finish_non_exhaustive()
    }
}

#[derive(Clone, Default)]
pub(crate) struct RemoteRoutes(Arc<RwLock<BTreeMap<u64, Arc<RemoteRoute>>>>);

impl RemoteRoutes {
    pub(super) fn replace(&self, routes: Vec<RemoteRoute>) {
        let mut current = self.0.write().expect("compute routing lock poisoned");
        let next = routes
            .into_iter()
            .filter(|route| {
                route.project_id != 0
                    && route.deployment_id != 0
                    && route.release_sequence != 0
                    && route.tunnel_id != 0
                    && (1..=5).contains(&route.relays.len())
            })
            .filter(|route| {
                current
                    .get(&route.project_id)
                    .is_none_or(|previous| previous.release_sequence <= route.release_sequence)
            })
            .map(|route| (route.project_id, Arc::new(route)))
            .collect();
        *current = next;
    }

    pub(crate) fn get(&self, project_id: u64) -> Option<Arc<RemoteRoute>> {
        self.0
            .read()
            .expect("compute routing lock poisoned")
            .get(&project_id)
            .cloned()
    }
}
