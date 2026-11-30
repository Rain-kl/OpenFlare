use super::compute_routing::{RemotePath, RemoteRoute, RemoteRoutes};
use crate::proxy::compute_paths::PathQuality;
use openflare_compute_call::{
    DEPLOYMENT_HEADER, GRANT_HEADER, NODE_HEADER, PROBE_PATH, PROBE_REPLY_HEADER, TUNNEL_HEADER,
};
use reqwest::{Client, StatusCode, Url};
use std::time::{Duration, Instant};

const PROBE_INTERVAL: Duration = Duration::from_secs(15);
const PROBE_TIMEOUT: Duration = Duration::from_millis(750);

pub(super) async fn run(routes: &RemoteRoutes, quality: &PathQuality) {
    let client = match Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .retry(reqwest::retry::never())
        .no_proxy()
        .http1_only()
        .pool_max_idle_per_host(0)
        .timeout(PROBE_TIMEOUT)
        .build()
    {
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
        .header(DEPLOYMENT_HEADER, route.deployment_id)
        .header(GRANT_HEADER, &relay.probe_grant);
    let request = if relay.tunnel_id == 0 {
        request.header(NODE_HEADER, relay.node_id)
    } else {
        request
            .header(TUNNEL_HEADER, relay.tunnel_id)
            .header("x-openflare-relay-auth", &relay.relay_secret)
    };
    let reply = request.send().await;
    let Ok(reply) = reply else {
        return Some(false);
    };
    match reply.status() {
        StatusCode::NO_CONTENT
            if reply
                .headers()
                .get(PROBE_REPLY_HEADER)
                .is_some_and(|value| value == "ready") =>
        {
            Some(true)
        }
        StatusCode::BAD_GATEWAY | StatusCode::SERVICE_UNAVAILABLE | StatusCode::GATEWAY_TIMEOUT => {
            Some(false)
        }
        // A response without the readiness marker is not a successful probe.
        _ => None,
    }
}
