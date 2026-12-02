pub(crate) use openflare_compute_call::{PATH_KIND_DIRECT, PATH_KIND_LOCAL_UNIX, PATH_KIND_RELAY};
use serde::Deserialize;
use std::collections::{BTreeMap, VecDeque};
use std::fmt;
use std::path::Path;
use std::sync::{Arc, RwLock};
use std::time::{SystemTime, UNIX_EPOCH};

// The existing heartbeat path kind for Edge mesh transport.
pub(crate) const PATH_KIND_EDGE_MESH: &str = "ofc";

#[derive(Clone, Deserialize)]
pub(crate) struct RemotePath {
    #[serde(default)]
    pub(crate) node_id: u64,
    #[serde(skip)]
    pub(crate) busy_until: u64,
    #[serde(default)]
    pub(crate) kind: String,
    #[serde(default)]
    pub(crate) priority: u8,
    #[serde(default)]
    pub(crate) relay_id: u64,
    #[serde(default)]
    pub(crate) url: Arc<str>,
    #[serde(default)]
    pub(crate) socket_path: Arc<str>,
    #[serde(default)]
    pub(crate) relay_secret: String,
    #[serde(default)]
    pub(crate) grant: String,
    #[serde(default)]
    pub(crate) probe_grant: String,
    pub(crate) expires_at: u64,
    #[serde(default, rename = "ofc_peers")]
    pub(crate) mesh_peers: Vec<String>,
    #[serde(default, rename = "ofc_key")]
    pub(super) mesh_key: String,
    #[serde(default, rename = "ofc_ready_until")]
    pub(super) mesh_ready_until: u64,
}

impl RemotePath {
    pub(crate) fn path_kind(&self) -> &str {
        match self.kind.trim() {
            PATH_KIND_LOCAL_UNIX | PATH_KIND_DIRECT | PATH_KIND_RELAY | PATH_KIND_EDGE_MESH => {
                self.kind.trim()
            }
            _ if !self.socket_path.trim().is_empty() => PATH_KIND_LOCAL_UNIX,
            _ if self.relay_id != 0 => PATH_KIND_RELAY,
            _ => PATH_KIND_DIRECT,
        }
    }

    pub(crate) fn effective_priority(&self) -> u8 {
        if self.priority != 0 {
            return self.priority;
        }
        match self.path_kind() {
            PATH_KIND_LOCAL_UNIX => 1,
            PATH_KIND_DIRECT => 2,
            PATH_KIND_RELAY => 3,
            PATH_KIND_EDGE_MESH => 4,
            _ => 255,
        }
    }

    pub(crate) fn busy(&self) -> bool {
        self.busy_until != 0
            && SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .is_ok_and(|now| now.as_secs() < self.busy_until)
    }

    pub(crate) fn valid(&self) -> bool {
        let valid_transport = match self.path_kind() {
            PATH_KIND_LOCAL_UNIX => {
                let socket = self.socket_path.trim();
                !socket.is_empty()
                    && Path::new(socket).is_absolute()
                    && self.relay_id == 0
                    && self.relay_secret.is_empty()
            }
            PATH_KIND_DIRECT => {
                parse_http_endpoint(&self.url).is_some()
                    && self.relay_id == 0
                    && self.relay_secret.is_empty()
            }
            PATH_KIND_RELAY => {
                parse_http_endpoint(&self.url).is_some()
                    && self.relay_id != 0
                    && !self.relay_secret.is_empty()
            }
            PATH_KIND_EDGE_MESH => !self.mesh_peers.is_empty() && !self.grant.is_empty(),
            _ => false,
        };
        let Ok(now) = SystemTime::now().duration_since(UNIX_EPOCH) else {
            return false;
        };
        valid_transport && self.expires_at.saturating_sub(now.as_secs()) > 1
    }
}

pub(crate) fn parse_http_endpoint(raw: &str) -> Option<reqwest::Url> {
    let parsed = reqwest::Url::parse(raw.trim()).ok()?;
    (matches!(parsed.scheme(), "http" | "https")
        && parsed.has_host()
        && parsed.username().is_empty()
        && parsed.password().is_none())
    .then_some(parsed)
}

#[derive(Deserialize)]
pub(crate) struct RemoteRoute {
    project_id: u64,
    pub(crate) deployment_id: u64,
    release_sequence: u64,
    replicas: Vec<ReplicaPaths>,
    #[serde(skip)]
    pub(crate) paths: Vec<RemotePath>,
}

#[derive(Deserialize)]
struct ReplicaPaths {
    node_id: u64,
    #[serde(default)]
    busy_until: u64,
    paths: Vec<RemotePath>,
}

impl fmt::Debug for RemoteRoute {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("RemoteRoute")
            .field("project_id", &self.project_id)
            .field("deployment_id", &self.deployment_id)
            .finish_non_exhaustive()
    }
}

impl RemoteRoute {
    pub(crate) fn project_id(&self) -> u64 {
        self.project_id
    }

    fn distribute_paths(mut self) -> Option<Self> {
        if !(1..=4).contains(&self.replicas.len()) {
            return None;
        }
        let mut executors = VecDeque::new();
        for replica in std::mem::take(&mut self.replicas) {
            if replica.node_id != 0
                && (1..=6).contains(&replica.paths.len())
                && !executors.iter().any(|(id, _, _)| *id == replica.node_id)
            {
                executors.push_back((
                    replica.node_id,
                    replica.busy_until,
                    replica.paths.into_iter(),
                ));
            }
        }
        // Give each replica an attempt before exhausting paths to one instance.
        while let Some((node_id, busy_until, mut paths)) = executors.pop_front() {
            if let Some(mut path) = paths.next() {
                path.node_id = node_id;
                path.busy_until = busy_until;
                self.paths.push(path);
                executors.push_back((node_id, busy_until, paths));
            }
        }
        (!self.paths.is_empty()).then_some(self)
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
pub(crate) struct RemoteRoutes(Arc<RwLock<RoutingView>>);

#[derive(Default)]
struct RoutingView {
    active: BTreeMap<u64, ActiveRelease>,
    draining: BTreeMap<(u64, u64), Arc<RemoteRoute>>,
}

impl RemoteRoutes {
    pub(super) fn probe_next(
        &self,
        quality: &crate::proxy::compute_paths::PathQuality,
        after: &mut (u64, usize),
        interval: std::time::Duration,
    ) -> Option<(Arc<RemoteRoute>, usize)> {
        let routes = self.0.read().expect("compute routing lock poisoned");
        for (project, release) in routes.active.range(after.0..) {
            let Some(route) = &release.remote else {
                continue;
            };
            let start = if *project == after.0 { after.1 } else { 0 };
            for (index, relay) in route.paths.iter().enumerate().skip(start) {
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
                {
                    release.remote = route.distribute_paths().map(Arc::new);
                }
            }
        } else {
            for release in next.values_mut() {
                release.remote = current
                    .active
                    .get(&release.project_id)
                    .filter(|previous| {
                        previous.deployment_id == release.deployment_id
                            && previous.release_sequence == release.release_sequence
                    })
                    .and_then(|previous| previous.remote.clone());
            }
        }
        let now = unix_seconds();
        current.draining.retain(|(project, deployment), route| {
            next.get(project)
                .is_some_and(|release| release.deployment_id != *deployment)
                && has_live_exports(route, now)
        });
        for (project, previous) in std::mem::take(&mut current.active) {
            if next
                .get(&project)
                .is_some_and(|release| release.deployment_id != previous.deployment_id)
            {
                if let Some(route) = previous.remote.filter(|route| has_live_exports(route, now)) {
                    current
                        .draining
                        .insert((project, previous.deployment_id), route);
                }
            }
        }
        current.active = next;
    }

    pub(crate) fn get(&self, project_id: u64) -> Option<ActiveRelease> {
        self.0
            .read()
            .expect("compute routing lock poisoned")
            .active
            .get(&project_id)
            .cloned()
    }

    pub(crate) fn mesh_export(
        &self,
        project: u64,
        deployment: u64,
        node: u64,
    ) -> Option<(Arc<str>, openflare_compute_call::Verifier)> {
        let view = self.0.read().expect("compute routing lock poisoned");
        let active = view.active.get(&project)?;
        let route = if active.deployment_id == deployment {
            active.remote.as_ref()?
        } else {
            view.draining.get(&(project, deployment))?
        };
        let now = unix_seconds();
        route.paths.iter().find_map(|path| {
            if path.node_id != node
                || path.path_kind() != PATH_KIND_LOCAL_UNIX
                || path.mesh_ready_until <= now
                || !path.valid()
            {
                return None;
            }
            let verifier = openflare_compute_call::Verifier::for_node(node, &path.mesh_key)?;
            Some((path.socket_path.clone(), verifier))
        })
    }
}

fn unix_seconds() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs()
}

fn has_live_exports(route: &RemoteRoute, now: u64) -> bool {
    route
        .paths
        .iter()
        .any(|path| path.mesh_ready_until > now && path.valid())
}
