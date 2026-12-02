use super::compute_routing::{parse_http_endpoint, RemotePath, RemoteRoutes, PATH_KIND_LOCAL_UNIX};
use crate::proxy::compute_paths::PathQuality;
use openflare_compute_call::{
    DEPLOYMENT_HEADER, GRANT_HEADER, NODE_HEADER, PROBE_NOT_READY, PROBE_PATH, PROBE_READY,
    PROBE_REPLY_HEADER, RELAY_ERROR_HEADER,
};
use reqwest::{Client, RequestBuilder, StatusCode};
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, HashMap};
use std::path::Path;
use std::sync::{Arc, Mutex, RwLock};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::UnixStream;
use tokio::sync::Notify;

const PROBE_INTERVAL: Duration = Duration::from_secs(15);
const PROBE_TIMEOUT: Duration = Duration::from_millis(1200);
const INSTANCE_PROBES_PER_TICK: usize = 8;
const DIAGNOSTIC_TIMEOUT: Duration = Duration::from_secs(3);
const MAX_OBSERVATIONS_PER_BATCH: usize = 64;

#[derive(Clone, Debug, Serialize)]
pub(crate) struct PathObservationReport {
    pub(crate) compute_node_id: u64,
    pub(crate) path_kind: String,
    #[serde(skip_serializing_if = "is_zero")]
    pub(crate) relay_id: u64,
    pub(crate) source: String,
    pub(crate) outcome: String,
    #[serde(skip_serializing_if = "str::is_empty")]
    pub(crate) diagnostic_code: String,
    #[serde(skip_serializing_if = "is_zero")]
    pub(crate) rtt_ms: f64,
    #[serde(skip_serializing_if = "is_zero")]
    pub(crate) http_code: u16,
    #[serde(skip_serializing_if = "str::is_empty")]
    pub(crate) detail: String,
    pub(crate) observed_at_unix: i64,
}

fn is_zero<T: Default + PartialEq>(v: &T) -> bool {
    *v == T::default()
}

type ObservationKey = (u64, String, u64);

#[derive(Clone, Default)]
pub(crate) struct ObservationRecorder {
    pending: Arc<Mutex<BTreeMap<ObservationKey, PathObservationReport>>>,
}

impl ObservationRecorder {
    pub(crate) fn record(&self, report: PathObservationReport) {
        if report.compute_node_id == 0 || report.path_kind.is_empty() {
            return;
        }
        let Ok(mut pending) = self.pending.lock() else {
            return;
        };
        let key = (
            report.compute_node_id,
            report.path_kind.clone(),
            report.relay_id,
        );
        pending.insert(key, report);
    }

    pub(crate) fn take_batch(&self) -> Vec<PathObservationReport> {
        let Ok(mut pending) = self.pending.lock() else {
            return Vec::new();
        };
        if pending.is_empty() {
            return Vec::new();
        }
        let keys: Vec<ObservationKey> = pending
            .keys()
            .take(MAX_OBSERVATIONS_PER_BATCH)
            .cloned()
            .collect();
        let mut out = Vec::with_capacity(keys.len());
        for key in keys {
            if let Some(item) = pending.remove(&key) {
                out.push(item);
            }
        }
        out
    }

    pub(crate) fn restore_batch(&self, batch: Vec<PathObservationReport>) {
        if batch.is_empty() {
            return;
        }
        let Ok(mut pending) = self.pending.lock() else {
            return;
        };
        for item in batch {
            let key = (item.compute_node_id, item.path_kind.clone(), item.relay_id);
            pending.entry(key).or_insert(item);
        }
    }
}

#[derive(Clone, Default)]
pub(crate) struct ProbeTargets {
    paths: Arc<RwLock<Arc<[(u64, RemotePath)]>>>,
    wake: Arc<Notify>,
}

impl ProbeTargets {
    pub(crate) fn replace(&self, next: Vec<ConnectivityTarget>) {
        let next: Arc<[_]> = next
            .into_iter()
            .flat_map(|target| {
                target.paths.into_iter().take(6).map(move |path| {
                    let id = if path.node_id == 0 {
                        target.node_id
                    } else {
                        path.node_id
                    };
                    (id, path)
                })
            })
            .filter(|(id, path)| *id != 0 && !path.probe_grant.is_empty())
            .collect();
        let mut paths = self.paths.write().expect("compute probe targets poisoned");
        let changed = paths.len() != next.len()
            || paths
                .iter()
                .zip(next.iter())
                .any(|((a, left), (b, right))| {
                    a != b
                        || left.path_kind() != right.path_kind()
                        || left.relay_id != right.relay_id
                });
        *paths = next;
        if changed {
            self.wake.notify_one();
        }
    }

    fn snapshot(&self) -> Arc<[(u64, RemotePath)]> {
        self.paths
            .read()
            .expect("compute probe targets poisoned")
            .clone()
    }
}

fn unix_now_secs() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_or(0, |d| i64::try_from(d.as_secs()).unwrap_or(0))
}

pub(super) async fn run(
    routes: &RemoteRoutes,
    targets: &ProbeTargets,
    quality: &PathQuality,
    observations: &ObservationRecorder,
) {
    let client = match probe_client(PROBE_TIMEOUT) {
        Ok(client) => client,
        Err(error) => {
            tracing::warn!(%error, "could not start compute path probes");
            return;
        }
    };
    let mut cursor = ((0, 0), 0);
    let mut instance_cursor = 0;
    let mut last_instance_probes: HashMap<(u64, String, u64), Instant> = HashMap::new();
    loop {
        let jitter = u64::from(rand::random::<u16>() % 400);
        tokio::select! {
            () = tokio::time::sleep(Duration::from_millis(1200 + jitter)) => {}
            () = targets.wake.notified() => {}
        }

        // 1. Active probes for deployed routes that are experiencing traffic or cooldown.
        if let Some((route, index)) = routes.probe_next(quality, &mut cursor, PROBE_INTERVAL) {
            let path = &route.paths[index];
            let sample = measure(
                &client,
                path,
                path.node_id,
                path.deployment_id,
                PROBE_TIMEOUT,
            )
            .await;
            let ready = match sample.outcome {
                "connected" => Some(true),
                "upstream_unavailable" | "timeout" | "unreachable" | "executor_not_ready" => {
                    Some(false)
                }
                _ => None,
            };
            if let Some(ready) = ready
                .filter(|_| route_contains_path(routes, route.project_id(), route.region_id, path))
            {
                let elapsed = if ready {
                    Some(Duration::from_secs_f64(
                        (sample.rtt_ms / 1000.0).max(0.0001),
                    ))
                } else {
                    None
                };
                quality.observed_probe(path, elapsed);
            }
            observations.record(sample_to_observation(path.node_id, &sample, "probe"));
        }

        let now = Instant::now();
        last_instance_probes.retain(|_, at| now.duration_since(*at) < PROBE_INTERVAL);
        let paths = targets.snapshot();
        let mut batch = Vec::with_capacity(INSTANCE_PROBES_PER_TICK);
        for _ in 0..paths.len() {
            let index = instance_cursor % paths.len();
            instance_cursor = index + 1;
            let (node_id, path) = &paths[index];
            if !path.valid() {
                continue;
            }
            let key = (*node_id, path.path_kind().to_owned(), path.relay_id);
            if last_instance_probes.contains_key(&key) {
                continue;
            }
            last_instance_probes.insert(key, now);
            batch.push(async {
                let sample = measure(&client, path, *node_id, 0, PROBE_TIMEOUT).await;
                if sample.outcome != "expired" {
                    observations.record(sample_to_observation(*node_id, &sample, "probe"));
                }
            });
            if batch.len() == INSTANCE_PROBES_PER_TICK {
                break;
            }
        }
        futures_util::future::join_all(batch).await;
    }
}

fn route_contains_path(
    routes: &RemoteRoutes,
    project_id: u64,
    region_id: u64,
    path: &RemotePath,
) -> bool {
    routes
        .get_region(project_id, region_id)
        .and_then(|release| release.remote)
        .is_some_and(|current| {
            current.paths.iter().any(|candidate| {
                candidate.node_id == path.node_id
                    && candidate.deployment_id == path.deployment_id
                    && candidate.path_kind() == path.path_kind()
                    && candidate.relay_id == path.relay_id
                    && candidate.url == path.url
                    && candidate.socket_path == path.socket_path
                    && candidate.valid()
            })
        })
}

fn sample_to_observation(
    compute_node_id: u64,
    sample: &ConnectivitySample,
    source: &str,
) -> PathObservationReport {
    PathObservationReport {
        compute_node_id,
        path_kind: sample.path_kind.clone(),
        relay_id: sample.relay_id,
        source: source.to_owned(),
        outcome: sample.outcome.to_owned(),
        diagnostic_code: sample.diagnostic_code.to_owned(),
        rtt_ms: sample.rtt_ms,
        http_code: sample.http_code,
        detail: sample.detail.clone(),
        observed_at_unix: unix_now_secs(),
    }
}

fn probe_client(timeout: Duration) -> Result<Client, reqwest::Error> {
    Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .retry(reqwest::retry::never())
        .no_proxy()
        .http1_only()
        .pool_max_idle_per_host(0)
        .timeout(timeout)
        .build()
}

fn http_request(
    client: &Client,
    path: &RemotePath,
    node_id: u64,
    deployment_id: u64,
) -> Option<RequestBuilder> {
    let mut endpoint = parse_http_endpoint(&path.url)?;
    endpoint.set_path(PROBE_PATH);
    endpoint.set_query(None);
    endpoint.set_fragment(None);
    let mut request = client
        .head(endpoint)
        .header(DEPLOYMENT_HEADER, deployment_id)
        .header(GRANT_HEADER, &path.probe_grant)
        .header(NODE_HEADER, node_id);
    if path.path_kind() == super::compute_routing::PATH_KIND_RELAY {
        request = request.header("x-openflare-relay-auth", &path.relay_secret);
    }
    Some(request)
}

pub(crate) const CONNECTIVITY_KIND: &str = "compute_connectivity";

#[derive(Deserialize)]
pub(super) struct ConnectivityTask {
    pub probe_id: String,
    compute: ConnectivityTarget,
}

#[derive(Clone, Deserialize)]
pub(crate) struct ConnectivityTarget {
    pub(crate) node_id: u64,
    #[serde(default)]
    pub(crate) paths: Vec<RemotePath>,
}

#[derive(Serialize)]
pub(super) struct ConnectivitySample {
    path_kind: String,
    relay_id: u64,
    outcome: &'static str,
    #[serde(skip_serializing_if = "str::is_empty")]
    diagnostic_code: &'static str,
    #[serde(skip_serializing_if = "str::is_empty")]
    detail: String,
    rtt_ms: f64,
    http_code: u16,
}

pub(super) async fn diagnose(
    task: ConnectivityTask,
) -> Result<Vec<ConnectivitySample>, &'static str> {
    let client = probe_client(DIAGNOSTIC_TIMEOUT).map_err(|_| "computeProbeClientUnavailable")?;
    let target = task.compute;
    Ok(futures_util::future::join_all(
        target
            .paths
            .iter()
            .take(6)
            .map(|path| measure(&client, path, target.node_id, 0, DIAGNOSTIC_TIMEOUT)),
    )
    .await)
}

async fn measure(
    client: &Client,
    path: &RemotePath,
    node_id: u64,
    deployment_id: u64,
    timeout: Duration,
) -> ConnectivitySample {
    let path_kind = path.path_kind().to_owned();
    let mut sample = ConnectivitySample {
        path_kind,
        relay_id: path.relay_id,
        outcome: "invalid_path",
        diagnostic_code: "connection_failed",
        detail: String::new(),
        rtt_ms: 0.0,
        http_code: 0,
    };
    if !path.valid() || path.probe_grant.is_empty() {
        sample.outcome = "expired";
        sample.diagnostic_code = "auth_failed";
        sample.detail = "compute path grant is expired or invalid".to_owned();
        return sample;
    }

    if path.path_kind() == PATH_KIND_LOCAL_UNIX {
        let started = Instant::now();
        return match probe_unix(
            Path::new(path.socket_path.trim()),
            node_id,
            deployment_id,
            &path.probe_grant,
            timeout,
        )
        .await
        {
            Ok((status, probe_reply, relay_error)) => {
                apply_http_reply(
                    &mut sample,
                    status,
                    probe_reply.as_deref(),
                    relay_error.as_deref(),
                    started.elapsed(),
                );
                sample
            }
            Err(UnixProbeError::Timeout) => {
                sample.outcome = "timeout";
                sample.diagnostic_code = "connection_failed";
                sample.detail = format!("timed out dialing unix socket {}", path.socket_path);
                sample
            }
            Err(UnixProbeError::Io(err)) => {
                sample.outcome = "unreachable";
                sample.diagnostic_code = "connection_failed";
                sample.detail = format!("unix socket {}: {err}", path.socket_path);
                sample
            }
        };
    }

    let Some(probe) = http_request(client, path, node_id, deployment_id) else {
        sample.detail = "invalid HTTP/HTTPS compute endpoint URL".to_owned();
        return sample;
    };
    let started = Instant::now();
    match probe.send().await {
        Ok(reply) => {
            let probe_reply = reply
                .headers()
                .get(PROBE_REPLY_HEADER)
                .and_then(|v| v.to_str().ok())
                .map(str::to_owned);
            let relay_error = reply
                .headers()
                .get(RELAY_ERROR_HEADER)
                .and_then(|v| v.to_str().ok())
                .map(str::to_owned);
            apply_http_reply(
                &mut sample,
                reply.status().as_u16(),
                probe_reply.as_deref(),
                relay_error.as_deref(),
                started.elapsed(),
            );
        }
        Err(error) => {
            sample.outcome = if error.is_timeout() {
                "timeout"
            } else {
                "unreachable"
            };
            sample.diagnostic_code = "connection_failed";
            sample.detail = error.to_string();
        }
    }
    sample
}

pub(crate) fn classify_http_reply(
    status_u16: u16,
    probe_reply: Option<&str>,
    relay_error: Option<&str>,
) -> (&'static str, &'static str, String) {
    match StatusCode::from_u16(status_u16) {
        Ok(StatusCode::NO_CONTENT) if probe_reply == Some(PROBE_READY) => {
            ("connected", "", String::new())
        }
        Ok(StatusCode::UNAUTHORIZED) | Ok(StatusCode::FORBIDDEN) => (
            "rejected",
            "auth_failed",
            format!("HTTP {status_u16} authorization rejected"),
        ),
        Ok(StatusCode::SERVICE_UNAVAILABLE) if probe_reply == Some(PROBE_NOT_READY) => (
            "executor_not_ready",
            "executor_not_ready",
            "compute executor is not ready for deployment".to_owned(),
        ),
        Ok(StatusCode::BAD_GATEWAY)
        | Ok(StatusCode::GATEWAY_TIMEOUT)
        | Ok(StatusCode::SERVICE_UNAVAILABLE) => {
            if let Some(relay_err) = relay_error.filter(|s| !s.is_empty()) {
                (
                    "upstream_unavailable",
                    "connection_failed",
                    format!("HTTP {status_u16} ({relay_err})"),
                )
            } else if status_u16 == 503 {
                (
                    "upstream_unavailable",
                    "executor_not_ready",
                    "HTTP 503 compute executor unavailable".to_owned(),
                )
            } else {
                (
                    "upstream_unavailable",
                    "connection_failed",
                    format!("HTTP {status_u16} relay or compute unreachable"),
                )
            }
        }
        _ => (
            "unexpected_reply",
            "connection_failed",
            format!("unexpected HTTP {status_u16} probe response"),
        ),
    }
}

fn apply_http_reply(
    sample: &mut ConnectivitySample,
    status_u16: u16,
    probe_reply: Option<&str>,
    relay_error: Option<&str>,
    elapsed: Duration,
) {
    sample.http_code = status_u16;
    let (outcome, diagnostic_code, detail) =
        classify_http_reply(status_u16, probe_reply, relay_error);
    sample.outcome = outcome;
    sample.diagnostic_code = diagnostic_code;
    sample.detail = detail;
    if outcome == "connected" {
        sample.rtt_ms = elapsed.as_secs_f64() * 1000.0;
    }
}

enum UnixProbeError {
    Timeout,
    Io(anyhow::Error),
}

async fn probe_unix(
    socket_path: &Path,
    node_id: u64,
    deployment_id: u64,
    probe_grant: &str,
    timeout: Duration,
) -> Result<(u16, Option<String>, Option<String>), UnixProbeError> {
    match tokio::time::timeout(timeout, async move {
        let mut stream = UnixStream::connect(socket_path).await?;
        let request = format!(
            "HEAD {PROBE_PATH} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n{NODE_HEADER}: {node_id}\r\n{DEPLOYMENT_HEADER}: {deployment_id}\r\n{GRANT_HEADER}: {probe_grant}\r\n\r\n"
        );
        stream.write_all(request.as_bytes()).await?;
        stream.flush().await?;

        let mut buf = Vec::with_capacity(1024);
        let mut chunk = [0u8; 1024];
        loop {
            let n = stream.read(&mut chunk).await?;
            if n == 0 {
                break;
            }
            buf.extend_from_slice(&chunk[..n]);
            if buf.windows(4).any(|w| w == b"\r\n\r\n") || buf.len() >= 8192 {
                break;
            }
        }
        parse_http_head_reply(&buf)
    })
    .await
    {
        Ok(Ok(parsed)) => Ok(parsed),
        Ok(Err(err)) => Err(UnixProbeError::Io(err)),
        Err(_) => Err(UnixProbeError::Timeout),
    }
}

fn parse_http_head_reply(raw: &[u8]) -> anyhow::Result<(u16, Option<String>, Option<String>)> {
    let head_end = raw
        .windows(4)
        .position(|w| w == b"\r\n\r\n")
        .unwrap_or(raw.len());
    let text = std::str::from_utf8(&raw[..head_end])?;
    let mut lines = text.split("\r\n");
    let status_line = lines
        .next()
        .ok_or_else(|| anyhow::anyhow!("empty HTTP probe response"))?;
    let status = status_line
        .split_whitespace()
        .nth(1)
        .and_then(|code| code.parse::<u16>().ok())
        .ok_or_else(|| anyhow::anyhow!("malformed HTTP status line: {status_line}"))?;
    let mut probe_reply = None;
    let mut relay_error = None;
    for line in lines {
        let Some((name, value)) = line.split_once(':') else {
            continue;
        };
        if name.trim().eq_ignore_ascii_case(PROBE_REPLY_HEADER) {
            probe_reply = Some(value.trim().to_owned());
        } else if name.trim().eq_ignore_ascii_case(RELAY_ERROR_HEADER) {
            relay_error = Some(value.trim().to_owned());
        }
    }
    Ok((status, probe_reply, relay_error))
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::net::UnixListener;

    fn test_expiry() -> u64 {
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_secs()
            + 60
    }

    #[test]
    fn classifies_canonical_diagnostic_codes() {
        assert_eq!(
            classify_http_reply(204, Some(PROBE_READY), None),
            ("connected", "", String::new())
        );
        assert_eq!(classify_http_reply(403, None, None).1, "auth_failed");
        assert_eq!(
            classify_http_reply(503, Some(PROBE_NOT_READY), None),
            (
                "executor_not_ready",
                "executor_not_ready",
                "compute executor is not ready for deployment".to_owned()
            )
        );
        assert_eq!(
            classify_http_reply(502, None, Some("upstream_connect_failed")).1,
            "connection_failed"
        );
    }

    #[tokio::test]
    async fn probes_unix_socket_and_reports_ready_or_not_ready() {
        let dir = tempfile::tempdir().unwrap();
        let sock_path = dir.path().join("compute-invoke.sock");
        let listener = UnixListener::bind(&sock_path).unwrap();

        let server = tokio::spawn(async move {
            for reply in [
                "HTTP/1.1 204 No Content\r\nx-openflare-compute-probe: ready\r\nContent-Length: 0\r\n\r\n",
                "HTTP/1.1 503 Service Unavailable\r\nx-openflare-compute-probe: not-ready\r\nContent-Length: 0\r\n\r\n",
            ] {
                let (mut stream, _) = listener.accept().await.unwrap();
                let mut req = [0u8; 512];
                let _ = stream.read(&mut req).await;
                stream.write_all(reply.as_bytes()).await.unwrap();
                stream.flush().await.unwrap();
            }
        });

        let client = probe_client(Duration::from_secs(2)).unwrap();
        let path = RemotePath {
            mesh_peers: Vec::new(),
            mesh_peer_rtt_ms: Default::default(),
            mesh_key: String::new(),
            mesh_ready_until: 0,
            node_id: 9,
            deployment_id: 0,
            busy_until: 0,
            kind: "local_unix".to_owned(),
            priority: 1,
            relay_id: 0,
            url: Arc::from(""),
            socket_path: Arc::from(sock_path.to_str().unwrap()),
            relay_secret: String::new(),
            grant: String::new(),
            probe_grant: "of-compute-direct-probe-v1:test".to_owned(),
            expires_at: test_expiry(),
        };

        let ok_sample = measure(&client, &path, 9, 0, Duration::from_secs(2)).await;
        assert_eq!(ok_sample.path_kind, "local_unix");
        assert_eq!(ok_sample.outcome, "connected");
        assert_eq!(ok_sample.diagnostic_code, "");
        assert_eq!(ok_sample.http_code, 204);

        let not_ready = measure(&client, &path, 9, 55, Duration::from_secs(2)).await;
        assert_eq!(not_ready.outcome, "executor_not_ready");
        assert_eq!(not_ready.diagnostic_code, "executor_not_ready");
        assert_eq!(not_ready.http_code, 503);

        server.await.unwrap();

        let missing = RemotePath {
            socket_path: Arc::from(dir.path().join("missing.sock").to_str().unwrap()),
            ..path
        };
        let unreachable = measure(&client, &missing, 9, 0, Duration::from_secs(1)).await;
        assert_eq!(unreachable.outcome, "unreachable");
        assert_eq!(unreachable.diagnostic_code, "connection_failed");
    }
}
