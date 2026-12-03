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

pub const ASSIGNMENTS_KEY: &str = "compute.v1";
pub const RUNTIME_GENERATION_HEADER: &str = "x-openflare-runtime-generation";
pub const RUNTIME_LOGS_PATH: &str = "/v1/runtime-logs";
pub const RUNTIME_LOG_BATCH_BYTES: usize = 128 << 10;
const LOCAL_CONTROL: &str = "http://localhost/v1/deployments";
const MAX_PACKAGE_BYTES: usize = 8 << 20;
const MAX_RESIDENT_VERSIONS: usize = 16;
const CONTROL_TIMEOUT: Duration = Duration::from_secs(3);
const RENEW_INTERVAL: Duration = Duration::from_secs(8);
// Keep routing authorization inside the controller's 30-second lease.
const INVOCATION_LEASE: Duration = Duration::from_secs(25);
const PREPARE_RETRY: Duration = Duration::from_secs(20);

#[derive(Clone)]
pub struct Executor {
    local: Client,
    config: watch::Sender<Option<AssignmentOffer>>,
    ingress: Option<Ingress>,
}

#[derive(Clone)]
pub struct Controller {
    base_url: String,
    token: String,
    client: Client,
    private_node: bool,
}

impl Controller {
    pub fn new(base_url: String, client: Client, token: String, private_node: bool) -> Self {
        Self {
            base_url,
            token,
            client,
            private_node,
        }
    }

    pub async fn heartbeat<T: for<'de> Deserialize<'de>>(
        &self,
        payload: serde_json::Value,
    ) -> Result<Option<T>> {
        let response = self
            .client
            .post(format!("{}/api/v1/agent/compute/heartbeat", self.base_url))
            .header("X-Agent-Token", &self.token)
            .json(&payload)
            .send()
            .await?;
        if matches!(
            response.status(),
            StatusCode::UNAUTHORIZED | StatusCode::FORBIDDEN
        ) {
            return Ok(None);
        }
        decode_bounded_response(response, 64 << 10).await.map(Some)
    }
}

#[derive(Clone, Deserialize)]
pub struct AssignmentOffer {
    pub sha256: String,
    #[serde(default)]
    pub inline_json: String,
}

#[derive(Clone)]
pub struct Ingress {
    pub socket: Arc<str>,
    targets: Arc<RwLock<BTreeMap<(u64, u64), Instant>>>,
    busy_until: Arc<RwLock<Option<Instant>>>,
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
            busy_until: Arc::default(),
        })
    }

    pub fn busy(&self) -> bool {
        self.busy_until
            .read()
            .expect("compute capacity lock")
            .is_some_and(|until| Instant::now() < until)
    }

    pub fn ready(&self, project_id: u64, deployment_id: u64) -> bool {
        let targets = self
            .targets
            .read()
            .expect("compute ingress state lock poisoned");
        targets
            .get(&(project_id, deployment_id))
            .is_some_and(|deadline| *deadline > Instant::now())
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
    #[serde(default)]
    runtime_generation: u64,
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
    pub fn open(socket: PathBuf, invoke_socket: Option<PathBuf>) -> Result<Self> {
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

    pub fn ingress(&self) -> Option<Ingress> {
        self.ingress.clone()
    }

    pub async fn capacity(&self) -> Option<serde_json::Value> {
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
            let body = read_control_body(response.error_for_status()?, 4096).await?;
            Ok(Some(serde_json::from_slice(&body)?))
        })
        .await;
        let capacity = match result {
            Ok(Ok(capacity)) => capacity,
            Ok(Err(error)) => {
                tracing::debug!(%error, "could not read local executor capacity");
                None
            }
            Err(_) => None,
        };
        if let Some(ingress) = &self.ingress {
            let slots = capacity
                .as_ref()
                .and_then(|value: &serde_json::Value| value.get("free_invocation_slots"))
                .and_then(serde_json::Value::as_u64);
            *ingress.busy_until.write().expect("compute capacity lock") =
                (slots == Some(0)).then(|| Instant::now() + Duration::from_secs(10));
        }
        capacity
    }

    pub async fn take_metrics(&self) -> Vec<serde_json::Value> {
        let result = timeout(Duration::from_millis(250), async {
            let response = self
                .local
                .post("http://localhost/v1/metrics")
                .send()
                .await?;
            let body = read_control_body(response.error_for_status()?, 16 << 10).await?;
            Ok::<_, anyhow::Error>(serde_json::from_slice(&body)?)
        })
        .await;
        match result {
            Ok(Ok(metrics)) => metrics,
            Ok(Err(error)) => {
                tracing::debug!(%error, "could not read executor metrics");
                Vec::new()
            }
            Err(_) => Vec::new(),
        }
    }

    pub fn offer(&self, sha256: &str, inline_json: &str) {
        self.config.send_if_modified(|previous| {
            if previous
                .as_ref()
                .is_some_and(|previous| previous.sha256 == sha256)
            {
                return false;
            }
            *previous = Some(AssignmentOffer {
                sha256: sha256.to_owned(),
                inline_json: inline_json.to_owned(),
            });
            true
        });
    }

    pub fn revoke(&self) {
        self.offer(&format!("{:x}", Sha256::digest(b"[]")), "[]");
        if let Some(ingress) = &self.ingress {
            ingress
                .targets
                .write()
                .expect("compute ingress state lock poisoned")
                .clear();
        }
    }

    pub async fn run(&self, runtime: &Controller) {
        tokio::join!(self.reconcile(runtime), self.forward_runtime_logs(runtime));
    }

    async fn forward_runtime_logs(&self, runtime: &Controller) {
        let mut tick = interval(Duration::from_secs(2));
        tick.set_missed_tick_behavior(MissedTickBehavior::Delay);
        loop {
            tick.tick().await;
            if let Err(error) = self.send_runtime_logs(runtime).await {
                tracing::debug!(%error, "could not forward compute runtime logs");
            }
        }
    }

    async fn send_runtime_logs(&self, runtime: &Controller) -> Result<()> {
        let response = self
            .local
            .post(format!("http://localhost{RUNTIME_LOGS_PATH}"))
            .timeout(CONTROL_TIMEOUT)
            .send()
            .await?;
        if matches!(
            response.status(),
            StatusCode::NO_CONTENT | StatusCode::NOT_FOUND
        ) {
            return Ok(());
        }
        let body = read_control_body(response.error_for_status()?, RUNTIME_LOG_BATCH_BYTES).await?;
        runtime
            .client
            .post(format!(
                "{}/api/v1/agent/compute/runtime-logs",
                runtime.base_url
            ))
            .header("X-Agent-Token", &runtime.token)
            .header(header::CONTENT_TYPE, "application/json")
            .timeout(CONTROL_TIMEOUT)
            .body(body)
            .send()
            .await?
            .error_for_status()?;
        Ok(())
    }

    async fn reconcile(&self, runtime: &Controller) {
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
            // The Edge checks the published pointer before choosing any loaded local version.
            .filter_map(|assignment| {
                let expiry = leases.get(&assignment.id)?.invoke_until?;
                Some(((assignment.project_id, assignment.id), expiry))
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
        let claim: Claim = decode_bounded_response(response, 4096).await?;
        ensure!(
            claim.attempt > assignment.attempt,
            "invalid compute preparation attempt"
        );
        if !self.loaded(assignment, true).await? {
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
                .header(RUNTIME_GENERATION_HEADER, assignment.runtime_generation)
                .body(package.freeze())
                .send()
                .await?
                .error_for_status()?;
            ensure!(
                self.loaded(assignment, false).await?,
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

    async fn loaded(&self, assignment: &Assignment, reload_legacy: bool) -> Result<bool> {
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
        let matches_package = response.status() == StatusCode::NO_CONTENT
            && response.headers().get(header::ETAG).is_some_and(|value| {
                value.as_bytes() == format!("\"{}\"", assignment.package_sha256).as_bytes()
            });
        if !matches_package {
            return Ok(false);
        }
        if let Some(value) = response.headers().get(RUNTIME_GENERATION_HEADER) {
            return Ok(value.to_str()?.parse::<u64>()? == assignment.runtime_generation);
        }
        if reload_legacy && assignment.runtime_generation != 0 {
            self.local
                .delete(assignment.local_endpoint())
                .timeout(CONTROL_TIMEOUT)
                .send()
                .await?
                .error_for_status()?;
            return Ok(false);
        }
        Ok(true)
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
        let ready = self.loaded(&lease.assignment, false).await?;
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
    resource: &AssignmentOffer,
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
        .query(&[
            ("key", ASSIGNMENTS_KEY),
            ("sha256", resource.sha256.as_str()),
        ]);
    let contents = if resource.inline_json.is_empty() {
        let response = request
            .timeout(CONTROL_TIMEOUT)
            .send()
            .await?
            .error_for_status()?;
        read_control_body(response, 1 << 20).await?
    } else {
        ensure!(
            resource.inline_json.len() <= 1 << 20,
            "compute assignment resource exceeds the size limit"
        );
        resource.inline_json.as_bytes().to_vec()
    };
    ensure!(
        format!("{:x}", Sha256::digest(&contents)) == resource.sha256,
        "compute assignment checksum mismatch"
    );
    let incoming: Vec<Assignment> = serde_json::from_slice(&contents)?;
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

#[derive(Debug, Deserialize)]
pub struct ApiResponse<T> {
    #[serde(default)]
    pub error_msg: String,
    pub data: Option<T>,
}

pub fn controller_client(server_url: &str, user_agent: &str) -> Result<(String, Client)> {
    let url = url::Url::parse(server_url).context("invalid control plane URL")?;
    anyhow::ensure!(
        matches!(url.scheme(), "http" | "https"),
        "control plane URL requires HTTP or HTTPS"
    );
    anyhow::ensure!(
        url.username().is_empty()
            && url.password().is_none()
            && url.query().is_none()
            && url.fragment().is_none()
            && url.host().is_some(),
        "invalid control plane URL components"
    );
    let base_url = url.as_str().trim_end_matches('/').to_owned();
    let client = Client::builder()
        .timeout(Duration::from_secs(15))
        .redirect(reqwest::redirect::Policy::none())
        .user_agent(user_agent)
        .build()?;
    Ok((base_url, client))
}

#[cfg(test)]
mod tests {
    use super::controller_client;

    #[test]
    fn controller_client_accepts_http_and_https_urls() {
        for server_url in [
            "http://control.example.test",
            "https://control.example.test",
        ] {
            let (base_url, _) = controller_client(server_url, "openflare-test/0.1.0").unwrap();
            assert_eq!(base_url, server_url);
        }
    }

    #[test]
    fn controller_client_rejects_non_http_schemes() {
        assert!(controller_client("ftp://control.example.test", "openflare-test/0.1.0").is_err());
    }
}

pub async fn read_control_body(mut response: reqwest::Response, limit: usize) -> Result<Vec<u8>> {
    if response
        .content_length()
        .is_some_and(|length| length > limit as u64)
    {
        anyhow::bail!("controller response exceeds the size limit");
    }
    let mut body = Vec::new();
    while let Some(chunk) = response.chunk().await? {
        anyhow::ensure!(
            body.len().saturating_add(chunk.len()) <= limit,
            "controller response exceeds the size limit"
        );
        body.extend_from_slice(&chunk);
    }
    Ok(body)
}

pub async fn decode_bounded_response<T: for<'de> Deserialize<'de>>(
    response: reqwest::Response,
    limit: usize,
) -> Result<T> {
    let body = read_control_body(response.error_for_status()?, limit).await?;
    let decoded: ApiResponse<T> = serde_json::from_slice(&body)?;
    if !decoded.error_msg.is_empty() {
        anyhow::bail!("server returned error: {}", decoded.error_msg);
    }
    decoded
        .data
        .ok_or_else(|| anyhow::anyhow!("server response has no data"))
}

#[derive(Default)]
pub struct RetryDelay {
    attempts: u32,
}

impl RetryDelay {
    pub async fn wait(&mut self) {
        let seconds = 1_u64 << self.attempts.min(6);
        let millis = rand::random::<u64>() % (seconds * 500);
        self.attempts = self.attempts.saturating_add(1);
        tokio::time::sleep(Duration::from_millis(seconds * 500 + millis)).await;
    }
}
