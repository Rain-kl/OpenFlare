use serde::Deserialize;
use std::collections::{BTreeMap, VecDeque};
use std::fmt;
use std::sync::{Arc, RwLock};
use std::time::{SystemTime, UNIX_EPOCH};

#[derive(Deserialize)]
pub(crate) struct RelayPath {
    #[serde(skip)]
    pub(crate) tunnel_id: u64,
    pub(crate) relay_id: u64,
    pub(crate) gateway_url: Arc<str>,
    pub(crate) gateway_secret: String,
    pub(crate) grant: String,
    #[serde(default)]
    pub(crate) probe_grant: String,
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
    tunnel_id: u64,
    pub(crate) relays: Vec<RelayPath>,
    #[serde(default)]
    alternates: Vec<ReplicaPaths>,
}

#[derive(Deserialize)]
struct ReplicaPaths {
    tunnel_id: u64,
    relays: Vec<RelayPath>,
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

impl RemoteRoute {
    pub(super) fn project_id(&self) -> u64 {
        self.project_id
    }

    fn distribute_paths(mut self) -> Self {
        let primary = ReplicaPaths {
            tunnel_id: self.tunnel_id,
            relays: std::mem::take(&mut self.relays),
        };
        let mut executors = VecDeque::from([(primary.tunnel_id, primary.relays.into_iter())]);
        for paths in std::mem::take(&mut self.alternates).into_iter().take(3) {
            if paths.tunnel_id != 0
                && (1..=5).contains(&paths.relays.len())
                && !executors.iter().any(|(id, _)| *id == paths.tunnel_id)
            {
                executors.push_back((paths.tunnel_id, paths.relays.into_iter()));
            }
        }
        // Give each replica a connection attempt before exhausting one executor's Relays.
        while let Some((tunnel_id, mut paths)) = executors.pop_front() {
            if let Some(mut path) = paths.next() {
                path.tunnel_id = tunnel_id;
                self.relays.push(path);
                executors.push_back((tunnel_id, paths));
            }
        }
        self
    }
}

#[derive(Clone, Debug, Deserialize)]
pub(crate) struct ActiveRelease {
    pub(crate) project_id: u64,
    pub(crate) deployment_id: u64,
    pub(crate) release_sequence: u64,
    #[serde(skip)]
    pub(crate) remote: Option<Arc<RemoteRoute>>,
}

#[derive(Clone, Default)]
pub(crate) struct RemoteRoutes(Arc<RwLock<BTreeMap<u64, ActiveRelease>>>);

impl RemoteRoutes {
    pub(super) fn probe_next(
        &self,
        quality: &crate::proxy::compute_paths::PathQuality,
        after: &mut (u64, usize),
        interval: std::time::Duration,
    ) -> Option<(Arc<RemoteRoute>, usize)> {
        let routes = self.0.read().expect("compute routing lock poisoned");
        for (project, release) in routes.range(after.0..) {
            let Some(route) = &release.remote else {
                continue;
            };
            let start = if *project == after.0 { after.1 } else { 0 };
            for (index, relay) in route.relays.iter().enumerate().skip(start) {
                if relay.valid()
                    && !relay.probe_grant.is_empty()
                    && quality.reserve_probe(route, relay, interval)
                {
                    *after = (*project, index + 1);
                    return Some((route.clone(), index));
                }
            }
        }
        *after = (0, 0);
        None
    }

    pub(crate) fn replace(&self, releases: Vec<ActiveRelease>, routes: Option<Vec<RemoteRoute>>) {
        let mut current = self.0.write().expect("compute routing lock poisoned");
        let mut next: BTreeMap<_, _> = releases
            .into_iter()
            .filter(|release| {
                release.project_id != 0
                    && release.deployment_id != 0
                    && release.release_sequence != 0
            })
            .map(|release| (release.project_id, release))
            .collect();
        if let Some(routes) = routes {
            for route in routes {
                let Some(release) = next.get_mut(&route.project_id) else {
                    continue;
                };
                if release.deployment_id == route.deployment_id
                    && release.release_sequence == route.release_sequence
                    && route.tunnel_id != 0
                    && (1..=5).contains(&route.relays.len())
                {
                    release.remote = Some(Arc::new(route.distribute_paths()));
                }
            }
        } else {
            for release in next.values_mut() {
                release.remote = current
                    .get(&release.project_id)
                    .filter(|previous| {
                        previous.deployment_id == release.deployment_id
                            && previous.release_sequence == release.release_sequence
                    })
                    .and_then(|previous| previous.remote.clone());
            }
        }
        *current = next;
    }

    pub(crate) fn get(&self, project_id: u64) -> Option<ActiveRelease> {
        self.0
            .read()
            .expect("compute routing lock poisoned")
            .get(&project_id)
            .cloned()
    }
}
