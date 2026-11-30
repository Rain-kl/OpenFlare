use super::config_sync::{Manifest, Resource};
use super::{decode_response, Runtime};
use anyhow::{ensure, Context, Result};
use bytes::BytesMut;
use reqwest::{header, Client, StatusCode};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::BTreeMap;
use std::path::PathBuf;
use std::sync::{Arc, RwLock};
use std::time::Duration;
use tokio::sync::watch;
use tokio::task::JoinSet;
use tokio::time::{interval, timeout, Instant, MissedTickBehavior};

const KEY: &str = "compute.v1";
const LOCAL_CONTROL: &str = "http://localhost/v1/deployments";
const MAX_PACKAGE_BYTES: usize = 8 << 20;
const MAX_RESIDENT_VERSIONS: usize = 16;
const CONTROL_TIMEOUT: Duration = Duration::from_secs(3);
const RENEW_INTERVAL: Duration = Duration::from_secs(8);
// Keep routing authorization inside the controller's 30-second lease.
const INVOCATION_LEASE: Duration = Duration::from_secs(25);
const PREPARE_RETRY: Duration = Duration::from_secs(20);

#[derive(Clone)]
pub(super) struct Executor {
    local: Client,
    config: watch::Sender<Option<Resource>>,
    ingress: Option<Ingress>,
}

#[derive(Clone)]
pub(super) struct Controller {
    pub(super) base_url: String,
    pub(super) token: String,
    pub(super) client: Client,
    pub(super) private_node: bool,
}

impl From<&Runtime> for Controller {
    fn from(runtime: &Runtime) -> Self {
        Self {
            base_url: runtime.base_url.clone(),
            token: runtime.token.clone(),
            client: runtime.client.clone(),
            private_node: false,
        }
    }
}

#[derive(Clone)]
pub(crate) struct Ingress {
    pub(crate) socket: Arc<str>,
    targets: Arc<RwLock<BTreeMap<u64, (u64, Instant)>>>,
}

impl Ingress {
    fn new(socket: PathBuf) -> Result<Self> {
        ensure!(
            socket.is_absolute(),
            "compute invocation socket must be absolute"
        );
        let socket = socket
            .to_str()
            .context("compute invocation socket must be UTF-8")?;
        Ok(Self {
            socket: Arc::from(socket),
            targets: Arc::default(),
        })
    }

    pub(crate) fn deployment(&self, project_id: u64) -> Option<u64> {
        let targets = self
            .targets
            .read()
            .expect("compute ingress state lock poisoned");
        let (deployment_id, deadline) = targets.get(&project_id)?;
        (*deadline > Instant::now()).then_some(*deployment_id)
    }
}

#[derive(Clone, Deserialize)]
struct Assignment {
    id: u64,
    project_id: u64,
    package_sha256: String,
    package_size: usize,
    revision: u64,
    attempt: u64,
    active: bool,
}

impl Assignment {
    fn agent_endpoint(&self, runtime: &Controller, path: &str) -> String {
        format!(
            "{}/api/v1/agent/compute/projects/{}/deployments/{}/{}",
            runtime.base_url, self.project_id, self.id, path
        )
    }

    fn local_endpoint(&self) -> String {
        format!("{LOCAL_CONTROL}/{}", self.id)
    }

    fn validate(&self) -> bool {
        self.id != 0
            && self.project_id != 0
            && self.revision != 0
            && (1..=MAX_PACKAGE_BYTES).contains(&self.package_size)
            && self.package_sha256.len() == 64
            && self
                .package_sha256
                .bytes()
                .all(|byte| byte.is_ascii_hexdigit())
    }
}

#[derive(Deserialize)]
struct Claim {
    attempt: u64,
}

#[derive(Serialize)]
struct Readiness {
    revision: u64,
    attempt: u64,
    sequence: u64,
    ready: bool,
}

struct Lease {
    assignment: Assignment,
    attempt: u64,
    sequence: u64,
    renew_at: Instant,
    invoke_until: Option<Instant>,
}

impl Executor {
    pub(super) fn open(socket: PathBuf, invoke_socket: Option<PathBuf>) -> Result<Self> {
        ensure!(
            socket.is_absolute(),
            "compute control socket must be absolute"
        );
        ensure!(
            invoke_socket.as_ref() != Some(&socket),
            "compute control and invocation sockets must differ"
        );
        let ingress = invoke_socket.map(Ingress::new).transpose()?;
        let local = Client::builder()
            .unix_socket(socket)
            .no_proxy()
            .redirect(reqwest::redirect::Policy::none())
            .connect_timeout(CONTROL_TIMEOUT)
            .timeout(Duration::from_secs(45))
            .build()?;
        Ok(Self {
            local,
            config: watch::channel(None).0,
            ingress,
        })
    }

    pub(super) fn ingress(&self) -> Option<Ingress> {
        self.ingress.clone()
    }

    pub(super) async fn capacity(&self) -> Option<serde_json::Value> {
        let result = timeout(Duration::from_millis(250), async {
            let response = self
                .local
                .get("http://localhost/v1/capacity")
                .send()
                .await?;
            if matches!(
                response.status(),
                StatusCode::NOT_FOUND | StatusCode::NO_CONTENT
            ) {
                return Ok::<_, anyhow::Error>(None);
            }
            let body = super::read_control_body(response.error_for_status()?, 4096).await?;
            Ok(Some(serde_json::from_slice(&body)?))
        })
        .await;
        match result {
            Ok(Ok(capacity)) => capacity,
            Ok(Err(error)) => {
                tracing::debug!(%error, "could not read local executor capacity");
                None
            }
            Err(_) => None,
        }
    }

    pub(super) fn offer(&self, manifest: &Manifest) {
        let Some(resource) = manifest.resources.get(KEY) else {
            return;
        };
        self.publish(resource);
    }

    pub(super) fn revoke(&self) {
        self.publish(&Resource {
            sha256: hex::encode(Sha256::digest(b"[]")),
            inline_json: "[]".into(),
            metadata: None,
            revision: String::new(),
        });
        if let Some(ingress) = &self.ingress {
            ingress
                .targets
                .write()
                .expect("compute ingress state lock poisoned")
                .clear();
        }
    }

    fn publish(&self, resource: &Resource) {
        self.config.send_if_modified(|previous| {
            if previous
                .as_ref()
                .is_some_and(|previous| previous.sha256 == resource.sha256)
            {
                return false;
            }
            *previous = Some(resource.clone());
            true
        });
    }

    pub(super) async fn run(&self, runtime: &Controller) {
        let mut updates = self.config.subscribe();
        let mut digest = String::new();
        let mut assignments = BTreeMap::<u64, Assignment>::new();
        let mut leases = BTreeMap::<u64, Lease>::new();
        let mut retry_at = BTreeMap::<(u64, u64), Instant>::new();
        let mut preparation = JoinSet::<(u64, u64, Result<Lease>)>::new();
        let mut preparing = None;
        let mut tick = interval(Duration::from_secs(2));
        tick.set_missed_tick_behavior(MissedTickBehavior::Delay);
        loop {
            tokio::select! {
                _ = tick.tick() => {}
                _ = updates.changed() => {}
                Some(prepared) = preparation.join_next(), if !preparation.is_empty() => {
                    preparing = None;
                    match prepared {
                        Ok((_, _, Ok(lease))) => {
                            leases.insert(lease.assignment.id, lease);
                        }
                        Ok((id, revision, Err(error))) => {
                            tracing::warn!(deployment = id, %error, "compute deployment preparation failed");
                            retry_at.insert((id, revision), Instant::now() + PREPARE_RETRY);
                        }
                        Err(error) if error.is_cancelled() => {}
                        Err(error) => tracing::warn!(%error, "compute preparation task stopped"),
                    }
                }
            }
            let resource = updates.borrow_and_update().clone();
            if let Some(resource) = resource.filter(|resource| resource.sha256 != digest) {
                match read_assignments(runtime, &resource).await {
                    Ok(incoming) => {
                        if preparing.is_some_and(|(id, revision)| {
                            !incoming
                                .get(&id)
                                .is_some_and(|current| current.revision == revision)
                        }) {
                            preparation.abort_all();
                        }
                        assignments = incoming;
                        digest = resource.sha256;
                    }
                    Err(error) => tracing::warn!(%error, "could not read compute assignments"),
                }
            }
            leases.retain(|id, lease| {
                assignments.get(id).is_some_and(|assignment| {
                    assignment.revision == lease.assignment.revision
                        && assignment.attempt <= lease.attempt
                })
            });
            self.publish_ready_routes(&digest, &assignments, &leases);
            self.renew_leases(runtime, &mut leases).await;
            self.publish_ready_routes(&digest, &assignments, &leases);
            if digest.is_empty() || !preparation.is_empty() {
                continue;
            }
            retry_at.retain(|_, until| *until > Instant::now());
            if let Err(error) = timeout(CONTROL_TIMEOUT, self.discard_unassigned(&assignments))
                .await
                .context("compute inventory reconciliation deadline exceeded")
                .and_then(|result| result)
            {
                tracing::debug!(%error, "could not reconcile local compute inventory");
                continue;
            }
            if let Some(assignment) = assignments
                .values()
                .filter(|assignment| {
                    !leases.contains_key(&assignment.id)
                        && !retry_at.contains_key(&(assignment.id, assignment.revision))
                })
                .min_by_key(|assignment| (!assignment.active, assignment.id))
                .cloned()
            {
                let runtime = runtime.clone();
                let executor = self.clone();
                preparing = Some((assignment.id, assignment.revision));
                preparation.spawn(async move {
                    let result = executor.prepare(&runtime, &assignment).await;
                    (assignment.id, assignment.revision, result)
                });
            }
        }
    }

    fn publish_ready_routes(
        &self,
        digest: &str,
        assignments: &BTreeMap<u64, Assignment>,
        leases: &BTreeMap<u64, Lease>,
    ) {
        let Some(ingress) = &self.ingress else {
            return;
        };
        // Hold the resource guard through the swap so a revoke cannot race with an
        // older set of readiness results.
        let current = self.config.borrow();
        if current
            .as_ref()
            .is_none_or(|resource| resource.sha256 != digest)
        {
            return;
        }
        let targets = assignments
            .values()
            .filter(|assignment| assignment.active)
            .filter_map(|assignment| {
                let expiry = leases.get(&assignment.id)?.invoke_until?;
                Some((assignment.project_id, (assignment.id, expiry)))
            })
            .collect();
        *ingress
            .targets
            .write()
            .expect("compute ingress state lock poisoned") = targets;
    }

    async fn prepare(&self, runtime: &Controller, assignment: &Assignment) -> Result<Lease> {
        let response = runtime.client
            .post(assignment.agent_endpoint(runtime, "claim"))
            .header("X-Agent-Token", &runtime.token)
            .timeout(CONTROL_TIMEOUT)
            .json(&serde_json::json!({"revision": assignment.revision, "previous_attempt": assignment.attempt}))
            .send().await?;
        let claim: Claim = decode_response(response).await?;
        ensure!(
            claim.attempt > assignment.attempt,
            "invalid compute preparation attempt"
        );
        if !self.loaded(assignment).await? {
            let mut response = runtime
                .client
                .get(assignment.agent_endpoint(runtime, "package"))
                .header("X-Agent-Token", &runtime.token)
                .query(&[("revision", assignment.revision)])
                .send()
                .await?
                .error_for_status()?;
            let mut package = BytesMut::new();
            while let Some(chunk) = response.chunk().await? {
                ensure!(
                    package.len() + chunk.len() <= assignment.package_size,
                    "oversized compute deployment body"
                );
                package.extend_from_slice(&chunk);
            }
            ensure!(
                package.len() == assignment.package_size,
                "incomplete compute deployment body"
            );
            self.local
                .put(assignment.local_endpoint())
                .header("X-OpenFlare-Package-SHA256", &assignment.package_sha256)
                .body(package.freeze())
                .send()
                .await?
                .error_for_status()?;
            ensure!(
                self.loaded(assignment).await?,
                "wrong or unloaded compute deployment"
            );
        }
        Ok(Lease {
            assignment: assignment.clone(),
            attempt: claim.attempt,
            sequence: 0,
            renew_at: Instant::now(),
            invoke_until: None,
        })
    }

    async fn loaded(&self, assignment: &Assignment) -> Result<bool> {
        let response = self
            .local
            .get(assignment.local_endpoint())
            .timeout(CONTROL_TIMEOUT)
            .send()
            .await?;
        if response.status() == StatusCode::NOT_FOUND {
            return Ok(false);
        }
        let response = response.error_for_status()?;
        Ok(response.status() == StatusCode::NO_CONTENT
            && response.headers().get(header::ETAG).is_some_and(|value| {
                value.as_bytes() == format!("\"{}\"", assignment.package_sha256).as_bytes()
            }))
    }

    async fn discard_unassigned(&self, assignments: &BTreeMap<u64, Assignment>) -> Result<()> {
        let ids: Vec<u64> = self
            .local
            .get(LOCAL_CONTROL)
            .timeout(CONTROL_TIMEOUT)
            .send()
            .await?
            .error_for_status()?
            .json()
            .await?;
        ensure!(
            ids.len() <= MAX_RESIDENT_VERSIONS,
            "unexpected compute executor inventory size"
        );
        for id in ids.into_iter().filter(|id| !assignments.contains_key(id)) {
            self.local
                .delete(format!("{LOCAL_CONTROL}/{id}"))
                .timeout(CONTROL_TIMEOUT)
                .send()
                .await?
                .error_for_status()?;
        }
        Ok(())
    }

    async fn renew_leases(&self, runtime: &Controller, leases: &mut BTreeMap<u64, Lease>) {
        let now = Instant::now();
        let due: Vec<_> = leases
            .iter()
            .filter(|(_, lease)| lease.renew_at <= now)
            .map(|(id, _)| *id)
            .take(MAX_RESIDENT_VERSIONS)
            .collect();
        let mut renewals = JoinSet::new();
        for id in due {
            let Some(mut lease) = leases.remove(&id) else {
                continue;
            };
            let runtime = runtime.clone();
            let executor = self.clone();
            renewals.spawn(async move {
                let result = executor.renew(&runtime, &mut lease).await;
                (id, lease, result)
            });
        }
        while let Some(result) = renewals.join_next().await {
            match result {
                Ok((id, lease, Ok(true))) => {
                    leases.insert(id, lease);
                }
                Ok((_, _, Ok(false))) => {}
                Ok((id, lease, Err(error))) => {
                    tracing::debug!(deployment = id, %error, "could not renew compute readiness");
                    leases.insert(id, lease);
                }
                Err(error) => tracing::warn!(%error, "compute lease renewal task stopped"),
            }
        }
    }

    async fn renew(&self, runtime: &Controller, lease: &mut Lease) -> Result<bool> {
        let ready = self.loaded(&lease.assignment).await?;
        lease.sequence += 1;
        let started = Instant::now();
        let response = runtime
            .client
            .post(lease.assignment.agent_endpoint(runtime, "readiness"))
            .header("X-Agent-Token", &runtime.token)
            .timeout(CONTROL_TIMEOUT)
            .json(&Readiness {
                revision: lease.assignment.revision,
                attempt: lease.attempt,
                sequence: lease.sequence,
                ready,
            })
            .send()
            .await?;
        match response.status() {
            StatusCode::NOT_FOUND | StatusCode::CONFLICT => Ok(false),
            _ => {
                response.error_for_status()?;
                lease.renew_at = Instant::now() + RENEW_INTERVAL;
                lease.invoke_until = ready.then_some(started + INVOCATION_LEASE);
                Ok(ready)
            }
        }
    }
}

async fn read_assignments(
    runtime: &Controller,
    resource: &Resource,
) -> Result<BTreeMap<u64, Assignment>> {
    let path = if runtime.private_node {
        "compute/assignments"
    } else {
        "config/pull"
    };
    let request = runtime
        .client
        .get(format!("{}/api/v1/agent/{path}", runtime.base_url))
        .header("X-Agent-Token", &runtime.token)
        .query(&[("key", KEY), ("sha256", resource.sha256.as_str())]);
    let contents = timeout(CONTROL_TIMEOUT, resource.body_from(request, KEY, 1 << 20))
        .await
        .context("compute assignment read deadline exceeded")??;
    let incoming: Vec<Assignment> = serde_json::from_str(&contents)?;
    let mut assignments = BTreeMap::new();
    for assignment in incoming {
        ensure!(
            assignment.validate(),
            "invalid compute deployment assignment"
        );
        ensure!(
            assignments.insert(assignment.id, assignment).is_none(),
            "duplicate compute deployment assignment"
        );
    }
    Ok(assignments)
}
