use super::compute_routing::{RemotePath, RemoteRoute, RemoteRoutes};
use crate::proxy::compute_paths::PathQuality;
use openflare_compute_call::{
    DEPLOYMENT_HEADER, GRANT_HEADER, NODE_HEADER, PROBE_PATH, PROBE_REPLY_HEADER, TUNNEL_HEADER,
};
use reqwest::{Client, RequestBuilder, StatusCode, Url};
use serde::{Deserialize, Serialize};
use std::time::{Duration, Instant};

const PROBE_INTERVAL: Duration = Duration::from_secs(15);
const PROBE_TIMEOUT: Duration = Duration::from_millis(750);

pub(super) async fn run(routes: &RemoteRoutes, quality: &PathQuality) {
    let client = match probe_client(PROBE_TIMEOUT) {
        Ok(client) => client,
        Err(error) => {
            tracing::warn!(%error, "could not start compute path probes");
            return;
        }
    };
    let mut cursor = (0, 0);
    loop {
        let jitter = u64::from(rand::random::<u16>() % 500);
        tokio::time::sleep(Duration::from_millis(1500 + jitter)).await;
        let Some((route, index)) = routes.probe_next(quality, &mut cursor, PROBE_INTERVAL) else {
            continue;
        };
        let relay = &route.paths[index];
        let started = Instant::now();
        let outcome = probe(&client, &route, relay).await;
        let elapsed = started.elapsed();
        if let Some(ready) = outcome.filter(|_| {
            routes
                .get(route.project_id())
                .and_then(|release| release.remote)
                .is_some_and(|current| {
                    current.deployment_id == route.deployment_id
                        && current.paths.iter().any(|path| {
                            path.node_id == relay.node_id
                                && path.tunnel_id == relay.tunnel_id
                                && path.relay_id == relay.relay_id
                                && path.url == relay.url
                                && path.valid()
                        })
                })
        }) {
            quality.observed_probe(&route, relay, ready.then_some(elapsed));
        }
        tracing::debug!(
            deployment = route.deployment_id,
            node = relay.node_id,
            relay = relay.relay_id,
            elapsed_ms = elapsed.as_millis(),
            ready = ?outcome,
            "observed remote compute probe"
        );
    }
}

async fn probe(client: &Client, route: &RemoteRoute, relay: &RemotePath) -> Option<bool> {
    let reply = request(client, relay, relay.node_id, route.deployment_id)?
        .send()
        .await;
    let Ok(reply) = reply else {
        return Some(false);
    };
    match reply.status() {
        StatusCode::NO_CONTENT if verified_reply(&reply) => Some(true),
        StatusCode::BAD_GATEWAY | StatusCode::SERVICE_UNAVAILABLE | StatusCode::GATEWAY_TIMEOUT => {
            Some(false)
        }
        _ => None,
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

fn request(
    client: &Client,
    relay: &RemotePath,
    node_id: u64,
    deployment_id: u64,
) -> Option<RequestBuilder> {
    let mut endpoint = Url::parse(&relay.url).ok()?;
    if endpoint.scheme() != "https"
        || !endpoint.username().is_empty()
        || endpoint.password().is_some()
    {
        return None;
    }
    endpoint.set_path(PROBE_PATH);
    endpoint.set_query(None);
    endpoint.set_fragment(None);
    let request = client
        .head(endpoint)
        .header(DEPLOYMENT_HEADER, deployment_id)
        .header(GRANT_HEADER, &relay.probe_grant);
    Some(if relay.tunnel_id == 0 {
        request.header(NODE_HEADER, node_id)
    } else {
        request
            .header(TUNNEL_HEADER, relay.tunnel_id)
            .header("x-openflare-relay-auth", &relay.relay_secret)
    })
}

fn verified_reply(reply: &reqwest::Response) -> bool {
    reply.status() == StatusCode::NO_CONTENT
        && reply
            .headers()
            .get(PROBE_REPLY_HEADER)
            .is_some_and(|value| value == "ready")
}

pub(super) const CONNECTIVITY_KIND: &str = "compute_connectivity";

#[derive(Deserialize)]
pub(super) struct ConnectivityTask {
    pub probe_id: String,
    compute: ConnectivityTarget,
}

#[derive(Deserialize)]
struct ConnectivityTarget {
    node_id: u64,
    paths: Vec<RemotePath>,
}

#[derive(Serialize)]
pub(super) struct ConnectivitySample {
    tunnel_id: u64,
    relay_id: u64,
    outcome: &'static str,
    rtt_ms: f64,
    http_code: u16,
}

pub(super) async fn diagnose(
    task: ConnectivityTask,
) -> Result<Vec<ConnectivitySample>, &'static str> {
    let client =
        probe_client(Duration::from_secs(3)).map_err(|_| "computeProbeClientUnavailable")?;
    let target = task.compute;
    Ok(futures_util::future::join_all(
        target
            .paths
            .iter()
            .take(6)
            .map(|path| measure(&client, path, target.node_id)),
    )
    .await)
}

async fn measure(client: &Client, path: &RemotePath, node_id: u64) -> ConnectivitySample {
    let mut sample = ConnectivitySample {
        tunnel_id: path.tunnel_id,
        relay_id: path.relay_id,
        outcome: "invalid_path",
        rtt_ms: 0.0,
        http_code: 0,
    };
    if !path.valid() {
        sample.outcome = "expired";
        return sample;
    }
    let Some(probe) = request(client, path, node_id, 0) else {
        return sample;
    };
    let started = Instant::now();
    match probe.send().await {
        Ok(reply) => {
            sample.http_code = reply.status().as_u16();
            sample.outcome = match reply.status() {
                StatusCode::NO_CONTENT if verified_reply(&reply) => {
                    sample.rtt_ms = started.elapsed().as_secs_f64() * 1000.0;
                    "connected"
                }
                StatusCode::FORBIDDEN | StatusCode::UNAUTHORIZED => "rejected",
                StatusCode::BAD_GATEWAY
                | StatusCode::SERVICE_UNAVAILABLE
                | StatusCode::GATEWAY_TIMEOUT => "upstream_unavailable",
                _ => "unexpected_reply",
            };
        }
        Err(error) => {
            sample.outcome = if error.is_timeout() {
                "timeout"
            } else {
                "unreachable"
            };
        }
    }
    sample
}
