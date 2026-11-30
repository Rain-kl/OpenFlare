use super::{ProxyService, RequestLogContext};
use crate::control::compute_routing::{RemotePath, RemoteRoute};
use http::{Method, StatusCode};
use lru::LruCache;
use pingora::{proxy::Session, Error};
use rand::Rng;
use std::{
    collections::VecDeque,
    net::SocketAddr,
    num::NonZeroUsize,
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};

const MAX_PATHS: usize = 1024;
const MAX_FAILED_ADDRESSES: usize = 8;
const SAMPLE_TTL: Duration = Duration::from_secs(120);
const FAILURE_COOLDOWN: Duration = Duration::from_secs(10);
const CONNECT_BUDGET: Duration = Duration::from_secs(2);

type PathKey = (u64, u64, u64, u64, Arc<str>);

#[derive(Clone)]
pub(crate) struct PathQuality(Arc<Mutex<LruCache<PathKey, Health>>>);

impl Default for PathQuality {
    fn default() -> Self {
        Self(Arc::new(Mutex::new(LruCache::new(
            NonZeroUsize::new(MAX_PATHS).unwrap(),
        ))))
    }
}

#[derive(Default)]
struct Health {
    failed_at: Option<Instant>,
    probe_failed_at: Option<Instant>,
    failed_addresses: VecDeque<(SocketAddr, Instant)>,
    last_success: Option<(SocketAddr, Instant)>,
    latency: Option<Latency>,
    probe: Option<Latency>,
    last_probe: Option<Instant>,
    last_demand: Option<Instant>,
}

struct Latency {
    at: Instant,
    average: Duration,
    count: u8,
}

impl Latency {
    fn current(&self, now: Instant) -> bool {
        now.duration_since(self.at) < SAMPLE_TTL
    }

    fn update(previous: Option<&Self>, sample: Duration, now: Instant) -> Self {
        match previous.filter(|previous| previous.current(now)) {
            Some(previous) => Self {
                at: now,
                average: (previous.average * 3 + sample) / 4,
                count: previous.count.saturating_add(1),
            },
            None => Self {
                at: now,
                average: sample,
                count: 1,
            },
        }
    }
}

fn in_cooldown(at: Option<Instant>, now: Instant) -> bool {
    at.is_some_and(|at| now.duration_since(at) < FAILURE_COOLDOWN)
}

fn path_key(route: &RemoteRoute, relay: &RemotePath) -> PathKey {
    (
        route.deployment_id,
        relay.node_id,
        relay.tunnel_id,
        relay.relay_id,
        relay.url.clone(),
    )
}

impl PathQuality {
    pub(super) fn start(&self, route: Arc<RemoteRoute>, explore: bool) -> RemoteRequest {
        let now = Instant::now();
        let mut ready = Vec::with_capacity(route.paths.len());
        let mut cooling = Vec::new();
        let mut busy = Vec::new();
        let mut samples = self.0.try_lock().ok();
        for (index, relay) in route
            .paths
            .iter()
            .enumerate()
            .filter(|(_, relay)| relay.valid())
        {
            let health = samples
                .as_mut()
                .map(|samples| samples.get_or_insert_mut(path_key(&route, relay), Health::default));
            let health = health.map(|health| {
                health.last_demand = Some(now);
                &*health
            });
            if health.is_some_and(|health| {
                in_cooldown(health.failed_at, now)
                    || health
                        .probe_failed_at
                        .is_some_and(|at| now.duration_since(at) < SAMPLE_TTL)
            }) {
                cooling.push(index);
                continue;
            }
            if relay.busy() {
                busy.push(index);
                continue;
            }
            let measured = |latency: Option<&Latency>| {
                latency
                    .filter(|latency| latency.count >= 3 && latency.current(now))
                    .map(|latency| latency.average)
            };
            ready.push((
                index,
                health.and_then(|health| measured(health.latency.as_ref())),
                health.and_then(|health| measured(health.probe.as_ref())),
            ));
        }
        drop(samples);

        let preferred = if ready
            .iter()
            .filter(|(_, latency, _)| latency.is_some())
            .count()
            >= 2
            && ready
                .first()
                .is_some_and(|(_, latency, _)| latency.is_some())
        {
            preferred_path(ready.iter().map(|(_, call, _)| *call))
        } else {
            preferred_path(ready.iter().map(|(_, _, probe)| *probe))
        };
        let mut candidates: VecDeque<_> = ready.into_iter().map(|(index, _, _)| index).collect();
        if let Some(offset) = preferred {
            if let Some(index) = candidates.remove(offset) {
                candidates.push_front(index);
            }
        }
        if explore && candidates.len() > 1 && rand::random::<u8>() < 16 {
            let offset = rand::thread_rng().gen_range(1..candidates.len());
            if let Some(index) = candidates.remove(offset) {
                candidates.push_front(index);
            }
        }
        let has_available_path = !candidates.is_empty();
        candidates.extend(busy);
        candidates.extend(cooling);
        RemoteRequest {
            route,
            candidates,
            has_available_path,
            addresses: VecDeque::new(),
            deferred_addresses: VecDeque::new(),
            active_path: None,
            attempt: None,
            deadline: now + CONNECT_BUDGET,
        }
    }

    pub(crate) fn reserve_probe(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        interval: Duration,
    ) -> bool {
        let Ok(mut samples) = self.0.try_lock() else {
            return false;
        };
        let Some(health) = samples.get_mut(&path_key(route, relay)) else {
            return false;
        };
        let now = Instant::now();
        if !health
            .last_demand
            .is_some_and(|demand| now.duration_since(demand) < SAMPLE_TTL)
            || health
                .last_probe
                .is_some_and(|last| now.duration_since(last) < interval)
        {
            return false;
        }
        health.last_probe = Some(now);
        true
    }

    pub(crate) fn observed_probe(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        observed: Option<Duration>,
    ) {
        let Ok(mut samples) = self.0.try_lock() else {
            return;
        };
        let Some(health) = samples.get_mut(&path_key(route, relay)) else {
            return;
        };
        let now = Instant::now();
        if let Some(elapsed) = observed {
            health.probe = Some(Latency::update(health.probe.as_ref(), elapsed, now));
            health.probe_failed_at = None;
            health.failed_at = None;
        } else {
            health.probe = None;
            health.probe_failed_at = Some(now);
        }
    }

    pub(super) fn order_addresses(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        addresses: &mut VecDeque<SocketAddr>,
    ) {
        let Ok(samples) = self.0.try_lock() else {
            return;
        };
        let now = Instant::now();
        if let Some(health) = samples.peek(&path_key(route, relay)) {
            addresses.make_contiguous().sort_by_key(|address| {
                let failed = health
                    .failed_addresses
                    .iter()
                    .any(|(failed, at)| failed == address && in_cooldown(Some(*at), now));
                let succeeded = health.last_success.is_some_and(|(known, at)| {
                    known == *address && now.duration_since(at) < SAMPLE_TTL
                });
                (failed, !succeeded)
            });
        }
    }

    pub(super) fn failed(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        address: Option<SocketAddr>,
        path_exhausted: bool,
    ) {
        let Ok(mut samples) = self.0.try_lock() else {
            return;
        };
        let health = samples.get_or_insert_mut(path_key(route, relay), Health::default);
        let now = Instant::now();
        if path_exhausted {
            health.failed_at = Some(now);
            health.latency = None;
            health.probe = None;
        }
        if let Some(address) = address {
            health
                .failed_addresses
                .retain(|(known, _)| *known != address);
            if health.failed_addresses.len() == MAX_FAILED_ADDRESSES {
                health.failed_addresses.pop_front();
            }
            health.failed_addresses.push_back((address, now));
        }
    }

    pub(super) fn completed(
        &self,
        route: &RemoteRoute,
        relay: &RemotePath,
        address: SocketAddr,
        latency: Option<Duration>,
    ) {
        let Ok(mut samples) = self.0.try_lock() else {
            return;
        };
        let health = samples.get_or_insert_mut(path_key(route, relay), Health::default);
        let now = Instant::now();
        health.failed_at = None;
        health.probe_failed_at = None;
        health.last_success = Some((address, now));
        health
            .failed_addresses
            .retain(|(known, _)| *known != address);
        if let Some(observed) = latency {
            health.latency = Some(Latency::update(health.latency.as_ref(), observed, now));
        }
    }
}

fn preferred_path(mut ready: impl Iterator<Item = Option<Duration>>) -> Option<usize> {
    let baseline = ready.next()??;
    let threshold = (baseline / 8).max(Duration::from_millis(10));
    ready
        .enumerate()
        .filter_map(|(offset, latency)| {
            let latency = latency?;
            (latency + threshold < baseline).then_some((offset + 1, latency))
        })
        .min_by_key(|(_, latency)| *latency)
        .map(|(offset, _)| offset)
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn active_probes_select_a_faster_path_without_mixing_call_latency() {
        let expiry = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_secs()
            + 60;
        let relay = |tunnel, id| {
            json!({"tunnel_id": tunnel, "relay_id": id, "url": format!("https://relay-{id}.example"),
            "relay_secret": "fixture", "grant": "call", "probe_grant": "probe", "expires_at": expiry})
        };
        let routes = crate::control::compute_routing::RemoteRoutes::default();
        let release = serde_json::from_value(
            json!({"project_id": 1, "deployment_id": 2, "release_sequence": 1}),
        )
        .unwrap();
        let path = serde_json::from_value(
            json!({"project_id": 1, "deployment_id": 2, "release_sequence": 1,
            "replicas": [
                {"node_id": 3, "paths": [relay(3, 1), relay(3, 2)]},
                {"node_id": 4, "paths": [relay(4, 1)]}
            ]}),
        )
        .unwrap();
        routes.replace(vec![release], Some(vec![path]));
        let route = routes.get(1).unwrap().remote.unwrap();
        assert_eq!(
            route
                .paths
                .iter()
                .map(|path| (path.node_id, path.relay_id))
                .collect::<Vec<_>>(),
            vec![(3, 1), (4, 1), (3, 2)]
        );
        let quality = PathQuality::default();
        let interval = Duration::from_secs(15);
        assert!(!quality.reserve_probe(&route, &route.paths[0], interval));
        assert_eq!(
            quality.start(route.clone(), false).candidates.front(),
            Some(&0)
        );
        assert!(quality.reserve_probe(&route, &route.paths[0], interval));
        assert!(!quality.reserve_probe(&route, &route.paths[0], interval));
        for _ in 0..3 {
            quality.observed_probe(&route, &route.paths[0], Some(Duration::from_millis(90)));
            quality.observed_probe(&route, &route.paths[1], Some(Duration::from_millis(15)));
        }
        assert_eq!(
            quality.start(route.clone(), false).candidates.front(),
            Some(&1)
        );
        let local = "127.0.0.1:443".parse().unwrap();
        for _ in 0..3 {
            quality.completed(
                &route,
                &route.paths[0],
                local,
                Some(Duration::from_millis(25)),
            );
            quality.completed(
                &route,
                &route.paths[1],
                local,
                Some(Duration::from_millis(40)),
            );
        }
        assert_eq!(
            quality.start(route.clone(), false).candidates.front(),
            Some(&0)
        );
        let saturated = serde_json::from_value(
            json!({"project_id": 1, "deployment_id": 2, "release_sequence": 1,
            "replicas": [
                {"node_id": 3, "busy_until": expiry, "paths": [relay(3, 1), relay(3, 2)]},
                {"node_id": 4, "paths": [relay(4, 1)]}
            ]}),
        )
        .unwrap();
        let release = serde_json::from_value(
            json!({"project_id": 1, "deployment_id": 2, "release_sequence": 1}),
        )
        .unwrap();
        routes.replace(vec![release], Some(vec![saturated]));
        let busy_route = routes.get(1).unwrap().remote.unwrap();
        assert_eq!(
            quality.start(busy_route, false).candidates.front(),
            Some(&1)
        );
        quality.observed_probe(&route, &route.paths[0], None);
        assert_eq!(quality.start(route, false).candidates.front(), Some(&1));
    }
}

#[derive(Debug)]
pub(super) struct RemoteRequest {
    pub(super) route: Arc<RemoteRoute>,
    pub(super) candidates: VecDeque<usize>,
    pub(super) has_available_path: bool,
    pub(super) addresses: VecDeque<SocketAddr>,
    pub(super) deferred_addresses: VecDeque<(usize, VecDeque<SocketAddr>)>,
    pub(super) active_path: Option<usize>,
    pub(super) attempt: Option<Attempt>,
    deadline: Instant,
}

impl RemoteRequest {
    pub(super) fn path(&self) -> Option<&RemotePath> {
        self.active_path.map(|index| &self.route.paths[index])
    }

    pub(super) fn remaining(&self) -> Duration {
        self.deadline.saturating_duration_since(Instant::now())
    }

    pub(super) fn has_fallback(&self) -> bool {
        !self.remaining().is_zero()
            && ((!self.addresses.is_empty() && self.path().is_some_and(RemotePath::valid))
                || self
                    .candidates
                    .iter()
                    .any(|&index| self.route.paths[index].valid())
                || self
                    .deferred_addresses
                    .iter()
                    .any(|(index, _)| self.route.paths[*index].valid()))
    }

    pub(super) fn defer_address_fallback(&mut self) {
        if self.addresses.is_empty()
            || !self
                .candidates
                .iter()
                .any(|&index| self.route.paths[index].valid())
        {
            return;
        }
        if let Some(index) = self.active_path.take() {
            self.deferred_addresses
                .push_back((index, std::mem::take(&mut self.addresses)));
        }
    }
}

#[derive(Debug)]
pub(super) struct Attempt {
    pub(super) address: SocketAddr,
    pub(super) started: Instant,
    pub(super) connected: Option<Duration>,
    pub(super) reused: bool,
    pub(super) first_response: Option<(Duration, StatusCode)>,
    pub(super) transport_error: bool,
}

impl Attempt {
    pub(super) fn new(address: SocketAddr) -> Self {
        Self {
            address,
            started: Instant::now(),
            connected: None,
            reused: false,
            first_response: None,
            transport_error: false,
        }
    }
}

pub(super) fn latency_sample(method: &Method) -> bool {
    matches!(*method, Method::GET | Method::HEAD)
}

impl ProxyService {
    pub(super) fn observe_compute_call(
        &self,
        session: &Session,
        error: Option<&Error>,
        ctx: &RequestLogContext,
    ) {
        let Some(remote) = &ctx.remote_compute else {
            return;
        };
        let Some((relay, attempt)) = remote.path().zip(remote.attempt.as_ref()) else {
            return;
        };
        let total = attempt.started.elapsed();
        if let Some((first, status)) = attempt.first_response {
            if error.is_none() && (status.is_success() || status.is_redirection()) {
                let sample = (latency_sample(&session.req_header().method)
                    && session.upstream_body_bytes_sent() == Some(0)
                    && total < SAMPLE_TTL)
                    .then_some(first);
                self.compute_paths
                    .completed(&remote.route, relay, attempt.address, sample);
            }
        } else if attempt.transport_error {
            // This only affects future calls. Pingora must never replay this invocation.
            self.compute_paths
                .failed(&remote.route, relay, Some(attempt.address), true);
        }
        tracing::debug!(
            deployment = remote.route.deployment_id,
            node = relay.node_id,
            relay = relay.relay_id,
            address = %attempt.address,
            connect_ms = ?attempt.connected.map(|elapsed| elapsed.as_millis()),
            reused = attempt.reused,
            first_response_ms = ?attempt.first_response.map(|(elapsed, _)| elapsed.as_millis()),
            status = ?attempt.first_response.map(|(_, status)| status.as_u16()),
            complete_ms = total.as_millis(),
            response_bytes = session.upstream_body_bytes_received(),
            transport_error = attempt.transport_error,
            "observed remote compute invocation"
        );
    }
}
