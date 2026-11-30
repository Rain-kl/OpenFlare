use super::{ProxyService, RequestLogContext};
use crate::control::compute_routing::{RelayPath, RemoteRoute};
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

type PathKey = (u64, u64, u64, Arc<str>);

pub(super) struct PathQuality(Mutex<LruCache<PathKey, Health>>);

impl Default for PathQuality {
    fn default() -> Self {
        Self(Mutex::new(LruCache::new(
            NonZeroUsize::new(MAX_PATHS).unwrap(),
        )))
    }
}

#[derive(Default)]
struct Health {
    failed_at: Option<Instant>,
    failed_addresses: VecDeque<(SocketAddr, Instant)>,
    last_success: Option<(SocketAddr, Instant)>,
    latency: Option<Latency>,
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
}

fn in_cooldown(at: Option<Instant>, now: Instant) -> bool {
    at.is_some_and(|at| now.duration_since(at) < FAILURE_COOLDOWN)
}

fn path_key(route: &RemoteRoute, relay: &RelayPath) -> PathKey {
    (
        route.deployment_id,
        route.tunnel_id,
        relay.relay_id,
        relay.gateway_url.clone(),
    )
}

impl PathQuality {
    pub(super) fn start(&self, route: Arc<RemoteRoute>, explore: bool) -> RemoteRequest {
        let now = Instant::now();
        let mut ready = Vec::with_capacity(route.relays.len());
        let mut cooling = Vec::new();
        let mut samples = self.0.try_lock().ok();
        for (index, relay) in route
            .relays
            .iter()
            .enumerate()
            .filter(|(_, relay)| relay.valid())
        {
            let health = samples
                .as_mut()
                .and_then(|samples| samples.get(&path_key(&route, relay)));
            if health.is_some_and(|health| in_cooldown(health.failed_at, now)) {
                cooling.push(index);
                continue;
            }
            let latency = health
                .and_then(|health| health.latency.as_ref())
                .filter(|latency| latency.count >= 3 && latency.current(now))
                .map(|latency| latency.average);
            ready.push((index, latency));
        }
        drop(samples);

        let preferred = preferred_path(&ready);
        let mut candidates: VecDeque<_> = ready.into_iter().map(|(index, _)| index).collect();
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
        candidates.extend(cooling);
        RemoteRequest {
            route,
            candidates,
            addresses: VecDeque::new(),
            active_relay: None,
            attempt: None,
            deadline: now + CONNECT_BUDGET,
        }
    }

    pub(super) fn order_addresses(
        &self,
        route: &RemoteRoute,
        relay: &RelayPath,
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
        relay: &RelayPath,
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
        relay: &RelayPath,
        address: SocketAddr,
        latency: Option<Duration>,
    ) {
        let Ok(mut samples) = self.0.try_lock() else {
            return;
        };
        let health = samples.get_or_insert_mut(path_key(route, relay), Health::default);
        let now = Instant::now();
        health.failed_at = None;
        health.last_success = Some((address, now));
        health
            .failed_addresses
            .retain(|(known, _)| *known != address);
        if let Some(observed) = latency {
            health.latency = Some(
                match health.latency.as_ref().filter(|sample| sample.current(now)) {
                    Some(sample) => Latency {
                        at: now,
                        average: (sample.average * 3 + observed) / 4,
                        count: sample.count.saturating_add(1),
                    },
                    None => Latency {
                        at: now,
                        average: observed,
                        count: 1,
                    },
                },
            );
        }
    }
}

fn preferred_path(ready: &[(usize, Option<Duration>)]) -> Option<usize> {
    let baseline = ready.first()?.1?;
    let threshold = (baseline / 8).max(Duration::from_millis(10));
    ready
        .iter()
        .enumerate()
        .skip(1)
        .filter_map(|(offset, (_, latency))| {
            let latency = (*latency)?;
            (latency + threshold < baseline).then_some((offset, latency))
        })
        .min_by_key(|(_, latency)| *latency)
        .map(|(offset, _)| offset)
}

#[derive(Debug)]
pub(super) struct RemoteRequest {
    pub(super) route: Arc<RemoteRoute>,
    pub(super) candidates: VecDeque<usize>,
    pub(super) addresses: VecDeque<SocketAddr>,
    pub(super) active_relay: Option<usize>,
    pub(super) attempt: Option<Attempt>,
    deadline: Instant,
}

impl RemoteRequest {
    pub(super) fn relay(&self) -> Option<&RelayPath> {
        self.active_relay.map(|index| &self.route.relays[index])
    }

    pub(super) fn remaining(&self) -> Duration {
        self.deadline.saturating_duration_since(Instant::now())
    }

    pub(super) fn has_fallback(&self) -> bool {
        !self.remaining().is_zero()
            && ((!self.addresses.is_empty() && self.relay().is_some_and(RelayPath::valid))
                || self
                    .candidates
                    .iter()
                    .any(|&index| self.route.relays[index].valid()))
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
        let Some((relay, attempt)) = remote.relay().zip(remote.attempt.as_ref()) else {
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
