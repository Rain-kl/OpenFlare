pub(crate) use openflare_compute_call::{PATH_KIND_DIRECT, PATH_KIND_LOCAL_UNIX, PATH_KIND_RELAY};
use serde::Deserialize;
use std::collections::{BTreeMap, HashMap, HashSet, VecDeque};
use std::fmt;
use std::path::Path;
use std::sync::{Arc, RwLock};
use std::time::{SystemTime, UNIX_EPOCH};

// The existing heartbeat path kind for Edge mesh transport.
pub(crate) const PATH_KIND_EDGE_MESH: &str = "ofc";
pub(crate) const PATH_KIND_EDGE_INGRESS: &str = "edge_ingress";

#[derive(Clone, Deserialize)]
pub(crate) struct RemotePath {
    #[serde(default)]
    pub(crate) node_id: u64,
    #[serde(skip)]
    pub(crate) deployment_id: u64,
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
    #[serde(default, rename = "ofc_peer_rtt_ms")]
    pub(crate) mesh_peer_rtt_ms: HashMap<String, u64>,
    #[serde(default, rename = "ofc_key")]
    pub(super) mesh_key: String,
    #[serde(default, rename = "ofc_ready_until")]
    pub(super) mesh_ready_until: u64,
}

impl RemotePath {
    pub(crate) fn path_kind(&self) -> &str {
        match self.kind.trim() {
            PATH_KIND_LOCAL_UNIX
            | PATH_KIND_DIRECT
            | PATH_KIND_RELAY
            | PATH_KIND_EDGE_MESH
            | PATH_KIND_EDGE_INGRESS => self.kind.trim(),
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
            PATH_KIND_EDGE_INGRESS => 3,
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
            PATH_KIND_EDGE_INGRESS => !self.grant.is_empty(),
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
    #[serde(default)]
    pub(crate) region_id: u64,
    #[serde(default)]
    pub(crate) local_deployment_id: u64,
    replicas: Vec<ReplicaPaths>,
    #[serde(skip)]
    pub(crate) paths: Vec<RemotePath>,
}

#[derive(Deserialize)]
struct ReplicaPaths {
    node_id: u64,
    #[serde(default)]
    deployment_id: u64,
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
        if self.replicas.len() > 1024 {
            return None;
        }
        let mut executors = VecDeque::new();
        let mut seen = HashSet::with_capacity(self.replicas.len());
        for replica in std::mem::take(&mut self.replicas) {
            if replica.node_id != 0
                && (1..=6).contains(&replica.paths.len())
                && seen.insert(replica.node_id)
            {
                executors.push_back((
                    replica.node_id,
                    replica.busy_until,
                    if replica.deployment_id == 0 {
                        self.deployment_id
                    } else {
                        replica.deployment_id
                    },
                    replica.paths.into_iter(),
                ));
            }
        }
        // Give each replica an attempt before exhausting paths to one instance.
        while let Some((node_id, busy_until, deployment_id, mut paths)) = executors.pop_front() {
            if let Some(mut path) = paths.next() {
                path.node_id = node_id;
                path.busy_until = busy_until;
                path.deployment_id = deployment_id;
                self.paths.push(path);
                executors.push_back((node_id, busy_until, deployment_id, paths));
            }
        }
        (!self.paths.is_empty() || self.local_deployment_id != 0).then_some(self)
    }
}

#[derive(Clone, Debug, Deserialize)]
pub(crate) struct ActiveRelease {
    pub(crate) project_id: u64,
    pub(crate) deployment_id: u64,
    pub(crate) release_sequence: u64,
    #[serde(default)]
    pub(crate) rolling: bool,
    #[serde(default)]
    region_id: u64,
    #[serde(skip)]
    pub(crate) remote: Option<Arc<RemoteRoute>>,
}

#[derive(Clone, Default)]
pub(crate) struct RemoteRoutes(Arc<RwLock<RoutingView>>);

#[derive(Default)]
struct RoutingView {
    active: BTreeMap<(u64, u64), ActiveRelease>,
    draining: BTreeMap<((u64, u64), u64, u64), RemotePath>,
}

impl RemoteRoutes {
    pub(super) fn probe_next(
        &self,
        quality: &crate::proxy::compute_paths::PathQuality,
        after: &mut ((u64, u64), usize),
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
                    && quality.reserve_probe(relay, interval)
                {
                    *after = (*project, index + 1);
                    return Some((route.clone(), index));
                }
            }
        }
        *after = ((0, 0), 0);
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
            .map(|release| ((release.project_id, release.region_id), release))
            .collect();
        if let Some(routes) = routes {
            for route in routes {
                let Some(release) = next.get_mut(&(route.project_id, route.region_id)) else {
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
                    .get(&(release.project_id, release.region_id))
                    .filter(|previous| {
                        previous.deployment_id == release.deployment_id
                            && previous.release_sequence == release.release_sequence
                    })
                    .and_then(|previous| previous.remote.clone());
            }
        }
        let now = unix_seconds();
        current
            .draining
            .retain(|(key, _, _), path| next.contains_key(key) && live_export(path, now));
        for (key, previous) in std::mem::take(&mut current.active) {
            let Some(next_route) = next.get(&key) else {
                continue;
            };
            let Some(previous_route) = previous.remote else {
                continue;
            };
            if !previous.rolling
                && previous.deployment_id == next_route.deployment_id
                && !next_route.rolling
            {
                continue;
            }
            for path in previous_route
                .paths
                .iter()
                .filter(|path| live_export(path, now))
            {
                if next_route.remote.as_ref().is_some_and(|route| {
                    route.paths.iter().any(|candidate| {
                        candidate.node_id == path.node_id
                            && candidate.deployment_id == path.deployment_id
                            && live_export(candidate, now)
                    })
                }) {
                    continue;
                }
                current
                    .draining
                    .insert((key, path.deployment_id, path.node_id), path.clone());
            }
        }
        current.active = next;
    }

    #[cfg(test)]
    pub(crate) fn get(&self, project_id: u64) -> Option<ActiveRelease> {
        self.get_region(project_id, 0)
    }

    pub(crate) fn get_region(&self, project_id: u64, region_id: u64) -> Option<ActiveRelease> {
        self.0
            .read()
            .expect("compute routing lock poisoned")
            .active
            .get(&(project_id, region_id))
            .cloned()
    }

    pub(crate) fn mesh_export(
        &self,
        project: u64,
        deployment: u64,
        node: u64,
    ) -> Option<(Arc<str>, openflare_compute_call::Verifier)> {
        let view = self.0.read().expect("compute routing lock poisoned");
        let now = unix_seconds();
        let lookup = |path: &RemotePath| {
            if path.node_id != node || path.deployment_id != deployment || !live_export(path, now) {
                return None;
            }
            let verifier = openflare_compute_call::Verifier::for_node(node, &path.mesh_key)?;
            Some((path.socket_path.clone(), verifier))
        };
        view.active
            .range((project, 0)..=(project, u64::MAX))
            .filter_map(|(_, release)| release.remote.as_ref())
            .flat_map(|route| route.paths.iter())
            .find_map(lookup)
            .or_else(|| {
                view.draining
                    .iter()
                    .filter(|((key, _, _), _)| key.0 == project)
                    .find_map(|(_, path)| lookup(path))
            })
    }

    pub(crate) fn can_export_attachment(&self, project: u64, deployment: u64, node: u64) -> bool {
        let view = self.0.read().expect("compute routing lock poisoned");
        let matches = |path: &RemotePath| {
            path.node_id == node
                && path.deployment_id == deployment
                && path.path_kind() == PATH_KIND_EDGE_INGRESS
                && path.valid()
        };
        view.active
            .range((project, 0)..=(project, u64::MAX))
            .filter_map(|(_, release)| release.remote.as_ref())
            .flat_map(|route| route.paths.iter())
            .any(matches)
            || view
                .draining
                .iter()
                .any(|((key, _, _), path)| key.0 == project && matches(path))
    }
}

fn unix_seconds() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs()
}

fn live_export(path: &RemotePath, now: u64) -> bool {
    (path.path_kind() == PATH_KIND_EDGE_INGRESS
        || (path.path_kind() == PATH_KIND_LOCAL_UNIX && path.mesh_ready_until > now))
        && path.valid()
}
