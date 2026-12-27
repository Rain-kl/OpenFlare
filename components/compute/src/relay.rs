use crate::managed::Managed;
use crate::{full_body, reject, serve_connection, CONNECTION_TIMEOUT, MAX_CONNECTIONS, VERSION};
use anyhow::{Context, Result};
use bytes::Bytes;
use http::{header, Method, Request, Response, StatusCode};
use hyper::body::Incoming;
use openflare_compute_call::{has_call_headers, Verifier};
use openflare_rathole_client::{
    format_host_port, probe_noise, AttachmentChallenger, ProbeSchedule, RatholeClientPool,
    RatholeClientServiceSpec, RatholeRelaySpec,
};
use reqwest::Url;
use serde::{Deserialize, Serialize};
use std::collections::{HashMap, HashSet};
use std::net::SocketAddr;
use std::path::PathBuf;
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::net::TcpListener;
use tokio::sync::{Mutex, Semaphore};

const PROBE_TIMEOUT: Duration = Duration::from_millis(2500);
const DEFAULT_MAX_RELAYS: usize = 3;
const PATH_CONNECTOR_HEALTH: &str = "/_openflare/connector/health";
const PATH_NEGOTIATE_RELAYS: &str = "api/v1/agent/compute/relays/negotiate";

#[derive(Debug, Clone, Deserialize)]
pub(crate) struct OnboardingDirective {
    #[serde(default)]
    pub(crate) node_id: u64,
    #[serde(default)]
    pub(crate) relay_required: bool,
    #[serde(default)]
    pub(crate) relay_reason: String,
    #[serde(default)]
    pub(crate) max_relay_paths: usize,
    #[serde(default)]
    pub(crate) candidate_relays: Vec<RelayCandidate>,
    #[serde(default)]
    pub(crate) attachments: Vec<RelayAttachmentGrant>,
}

#[derive(Debug, Clone, Deserialize)]
pub(crate) struct RelayCandidate {
    pub(crate) id: u64,
    #[serde(default)]
    pub(crate) public_addr: String,
    #[serde(default)]
    pub(crate) transport_port: u16,
    #[serde(default)]
    pub(crate) supported_transports: Vec<String>,
    #[serde(default)]
    pub(crate) probe_supported: bool,
    #[serde(default)]
    pub(crate) noise_public_key: String,
    #[serde(default)]
    pub(crate) weight: i32,
    #[serde(default)]
    pub(crate) draining: bool,
}

#[derive(Debug, Clone, Deserialize)]
pub(crate) struct RelayAttachmentGrant {
    pub(crate) relay_id: u64,
    #[serde(default)]
    pub(crate) relay_public_id: String,
    pub(crate) service_name: String,
    #[serde(default)]
    pub(crate) transport: String,
    pub(crate) token: String,
    #[serde(default)]
    pub(crate) noise_public_key: String,
    pub(crate) public_addr: String,
    pub(crate) transport_port: u16,
    #[serde(default)]
    pub(crate) verified: bool,
    #[serde(default)]
    pub(crate) rtt_ms: i64,
}

#[derive(Debug, Serialize)]
pub(crate) struct ConnectedRelayReport {
    pub(crate) relay_id: u64,
    pub(crate) service_name: String,
    pub(crate) transport: String,
    pub(crate) state: String,
    pub(crate) rtt_ms: i64,
    pub(crate) active_streams: i64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub(crate) last_error: Option<String>,
}

#[derive(Serialize)]
struct NegotiateRequest {
    desired: Vec<DesiredRelay>,
}

#[derive(Serialize)]
struct DesiredRelay {
    relay_id: u64,
    transport: &'static str,
    rtt_ms: i64,
}

#[derive(Deserialize)]
struct ApiEnvelope<T> {
    #[serde(default)]
    error_msg: String,
    data: Option<T>,
}

#[derive(Deserialize)]
struct NegotiateResponse {
    #[serde(default)]
    lease_ttl_seconds: i64,
    #[serde(default)]
    attachments: Vec<RelayAttachmentGrant>,
}

#[derive(Serialize)]
struct RelayHealthPayload<'a> {
    status: &'static str,
    version: &'a str,
    role: &'static str,
}

pub(crate) struct RelayAgent {
    base_url: Url,
    client: reqwest::Client,
    token: String,
    managed: Arc<Managed>,
    verifier: Arc<Verifier>,
    pool: RatholeClientPool,
    ingress: Mutex<Option<(SocketAddr, tokio::task::JoinHandle<()>)>>,
    state: Mutex<RelayRuntimeState>,
}

type CandidateKey = Vec<(u64, String, u16, String, bool, bool)>;

fn candidate_key(candidates: &[RelayCandidate]) -> CandidateKey {
    let mut key: CandidateKey = candidates
        .iter()
        .map(|c| {
            (
                c.id,
                c.public_addr.clone(),
                c.transport_port,
                c.noise_public_key.clone(),
                c.probe_supported,
                c.draining,
            )
        })
        .collect();
    key.sort();
    key
}

fn compute_fully_healthy(
    candidates: &[RelayCandidate],
    attachments: &[RelayAttachmentGrant],
    max_relays: usize,
) -> bool {
    let eligible = candidates.iter().filter(|c| !c.draining).count();
    let target = max_relays.min(eligible);
    target > 0 && attachments.iter().filter(|grant| grant.verified).count() >= target
}

fn update_compute_rtts(
    cache: &mut HashMap<u64, i64>,
    all_candidates: &[RelayCandidate],
    probed_ids: &[u64],
    samples: &[(u64, i64)],
) {
    cache.retain(|id, _| all_candidates.iter().any(|c| c.id == *id));
    for id in probed_ids {
        cache.remove(id);
    }
    for (relay_id, rtt) in samples {
        cache.insert(*relay_id, *rtt);
    }
}

struct RelayRuntimeState {
    rtts: HashMap<u64, i64>,
    grants: Vec<RelayAttachmentGrant>,
    lease_ttl_secs: i64,
    last_negotiate_at: Option<Instant>,
    last_reason: String,
    active: bool,
    challenger: AttachmentChallenger,
    probe_schedule: ProbeSchedule,
    last_probe_key: Option<CandidateKey>,
    last_verified_ids: HashSet<u64>,
    probe_cursor: usize,
}

impl RelayAgent {
    pub(crate) fn new(
        base_url: Url,
        client: reqwest::Client,
        token: String,
        managed: Arc<Managed>,
        verifier: Verifier,
        state_dir: PathBuf,
    ) -> Self {
        Self {
            base_url,
            client,
            token,
            managed,
            verifier: Arc::new(verifier),
            pool: RatholeClientPool::new(state_dir),
            ingress: Mutex::new(None),
            state: Mutex::new(RelayRuntimeState {
                rtts: HashMap::new(),
                grants: Vec::new(),
                lease_ttl_secs: 180,
                last_negotiate_at: None,
                last_reason: String::new(),
                active: false,
                challenger: AttachmentChallenger::default(),
                probe_schedule: ProbeSchedule::default(),
                last_probe_key: None,
                last_verified_ids: HashSet::new(),
                probe_cursor: 0,
            }),
        }
    }

    pub(crate) async fn is_active(&self) -> bool {
        self.state.lock().await.active
    }

    pub(crate) async fn connected_reports(&self) -> Vec<ConnectedRelayReport> {
        let statuses = self.pool.statuses().await;
        let rtts = self.state.lock().await.rtts.clone();
        statuses
            .into_iter()
            .map(|status| ConnectedRelayReport {
                relay_id: status.relay_id,
                service_name: status.service_name,
                transport: status.transport,
                state: if status.active {
                    "active".to_owned()
                } else {
                    "connecting".to_owned()
                },
                rtt_ms: rtts.get(&status.relay_id).copied().unwrap_or(0),
                active_streams: 0,
                last_error: None,
            })
            .collect()
    }

    pub(crate) async fn reconcile(&self, directive: OnboardingDirective) -> Result<bool> {
        if !directive.relay_required {
            self.pool.shutdown_all().await;
            self.stop_ingress().await;
            let mut state = self.state.lock().await;
            if state.active || state.last_reason != directive.relay_reason {
                tracing::info!(
                    node_id = directive.node_id,
                    reason = %directive.relay_reason,
                    "Compute tunnel attachments inactive"
                );
            }
            state.active = false;
            state.challenger = AttachmentChallenger::default();
            state.probe_schedule = ProbeSchedule::default();
            state.last_probe_key = None;
            state.last_verified_ids.clear();
            state.grants.clear();
            state.last_negotiate_at = None;
            state.last_reason = directive.relay_reason;
            return Ok(false);
        }

        let ingress_addr = self.ensure_ingress().await?;
        let max_relays = directive.max_relay_paths.clamp(1, DEFAULT_MAX_RELAYS);
        let edge_ingress = directive.relay_reason == "edge_ingress";
        let key = candidate_key(&directive.candidate_relays);
        let current_verified: HashSet<u64> = directive
            .attachments
            .iter()
            .filter(|grant| grant.verified)
            .map(|grant| grant.relay_id)
            .collect();
        let fully_healthy =
            compute_fully_healthy(&directive.candidate_relays, &directive.attachments, max_relays);
        let should_probe = {
            let mut state = self.state.lock().await;
            let changed = state.last_probe_key.as_ref() != Some(&key)
                || state.last_reason != directive.relay_reason;
            let lost_verified = state
                .last_verified_ids
                .iter()
                .any(|id| !current_verified.contains(id));
            state.last_verified_ids = current_verified;
            state.probe_schedule.should_probe(
                changed,
                !state.active || lost_verified,
                fully_healthy,
                Instant::now(),
            )
        };

        let probed = if should_probe {
            let all_candidates = directive.candidate_relays.clone();
            let candidates = if edge_ingress {
                let (mut attached, pending): (Vec<_>, Vec<_>) = directive
                    .candidate_relays
                    .into_iter()
                    .partition(|candidate| {
                        directive
                            .attachments
                            .iter()
                            .any(|grant| grant.relay_id == candidate.id)
                    });
                if !pending.is_empty() {
                    let mut state = self.state.lock().await;
                    let count = (max_relays.saturating_sub(attached.len()) + 1).min(pending.len());
                    let challenger = state.challenger.pending();
                    if let Some(next) = pending
                        .iter()
                        .find(|candidate| count == 1 && Some(candidate.id) == challenger)
                    {
                        attached.push(next.clone());
                    } else {
                        let start = state.probe_cursor % pending.len();
                        attached.extend(pending.iter().cycle().skip(start).take(count).cloned());
                        state.probe_cursor = (start + count) % pending.len();
                    }
                }
                attached
            } else {
                directive.candidate_relays
            };
            let probed_ids: Vec<u64> = candidates.iter().map(|c| c.id).collect();
            let samples = probe_relays(&candidates).await;
            let mut state = self.state.lock().await;
            state.probe_schedule.record(!samples.is_empty(), Instant::now());
            state.last_probe_key = Some(key);
            if !state.active || state.last_reason != directive.relay_reason {
                tracing::info!(
                    node_id = directive.node_id,
                    reason = %directive.relay_reason,
                    candidates = candidates.len(),
                    "Discovering Compute tunnel attachments"
                );
            }
            state.last_reason = directive.relay_reason.clone();
            state.active = true;
            update_compute_rtts(&mut state.rtts, &all_candidates, &probed_ids, &samples);
            samples
        } else {
            let state = self.state.lock().await;
            directive
                .attachments
                .iter()
                .filter(|grant| !edge_ingress || grant.verified)
                .map(|grant| {
                    let rtt = state
                        .rtts
                        .get(&grant.relay_id)
                        .copied()
                        .unwrap_or_else(|| grant.rtt_ms.max(0));
                    (grant.relay_id, rtt)
                })
                .collect()
        };

        let mut ranked = probed;
        if edge_ingress {
            for grant in directive.attachments.iter().filter(|grant| grant.verified) {
                if !ranked.iter().any(|(id, _)| *id == grant.relay_id) {
                    ranked.push((grant.relay_id, grant.rtt_ms.max(1)));
                }
            }
            let verified = |id| {
                directive
                    .attachments
                    .iter()
                    .any(|grant| grant.relay_id == id && grant.verified)
            };
            ranked.sort_by_key(|&(id, rtt)| (!verified(id), rtt, id));
            if should_probe {
                let mut state = self.state.lock().await;
                if let (Some(&worst), Some(&candidate)) =
                    (ranked.get(max_relays - 1), ranked.get(max_relays))
                {
                    if verified(worst.0)
                        && !verified(candidate.0)
                        && state.challenger.observe(candidate, worst)
                    {
                        ranked.swap(max_relays - 1, max_relays);
                    }
                } else {
                    state.challenger = AttachmentChallenger::default();
                }
            }
        }
        let desired_relays: Vec<DesiredRelay> = ranked
            .iter()
            .take(max_relays)
            .map(|(relay_id, rtt_ms)| DesiredRelay {
                relay_id: *relay_id,
                transport: "noise",
                rtt_ms: *rtt_ms,
            })
            .collect();

        let grants = self
            .refresh_grants(directive.attachments, desired_relays)
            .await?;

        let specs: Vec<RatholeRelaySpec> = grants
            .iter()
            .filter_map(|grant| {
                let remote_addr = format_host_port(&grant.public_addr, grant.transport_port)?;
                Some(RatholeRelaySpec {
                    relay_id: grant.relay_id,
                    relay_public_id: grant.relay_public_id.clone(),
                    remote_addr,
                    transport: if grant.transport.is_empty() {
                        "noise".to_owned()
                    } else {
                        grant.transport.clone()
                    },
                    noise_public_key: grant.noise_public_key.clone(),
                    proxy_url: None,
                    primary_service_name: grant.service_name.clone(),
                    services: vec![RatholeClientServiceSpec {
                        service_name: grant.service_name.clone(),
                        service_type: "tcp".to_owned(),
                        local_addr: ingress_addr.to_string(),
                        token: grant.token.clone(),
                        nodelay: true,
                    }],
                })
            })
            .collect();

        let connected_any = !specs.is_empty();
        self.pool.reconcile(specs).await?;
        Ok(connected_any)
    }

    async fn refresh_grants(
        &self,
        from_directive: Vec<RelayAttachmentGrant>,
        desired: Vec<DesiredRelay>,
    ) -> Result<Vec<RelayAttachmentGrant>> {
        if desired.is_empty() {
            return Ok(from_directive);
        }

        let need_negotiate = {
            let state = self.state.lock().await;
            let existing = if from_directive.is_empty() {
                &state.grants
            } else {
                &from_directive
            };
            let mut current_ids: Vec<u64> = existing.iter().map(|g| g.relay_id).collect();
            let mut desired_ids: Vec<u64> = desired.iter().map(|d| d.relay_id).collect();
            current_ids.sort_unstable();
            desired_ids.sort_unstable();
            let set_changed = current_ids != desired_ids;
            let due = state.last_negotiate_at.is_none_or(|at| {
                at.elapsed().as_secs() >= (state.lease_ttl_secs.max(20) as u64 / 2)
            });
            existing.is_empty() || set_changed || due
        };

        if !need_negotiate {
            if !from_directive.is_empty() {
                self.state.lock().await.grants = from_directive.clone();
                return Ok(from_directive);
            }
            return Ok(self.state.lock().await.grants.clone());
        }

        let url = self
            .base_url
            .join(PATH_NEGOTIATE_RELAYS)
            .context("resolve negotiate compute relays URL")?;
        let response = self
            .client
            .post(url)
            .header("X-Agent-Token", &self.token)
            .json(&NegotiateRequest { desired })
            .send()
            .await
            .context("negotiate compute relays")?
            .error_for_status()
            .context("negotiate compute relays HTTP status")?;
        let envelope: ApiEnvelope<NegotiateResponse> = response.json().await?;
        if !envelope.error_msg.is_empty() {
            anyhow::bail!("negotiate compute relays failed: {}", envelope.error_msg);
        }
        let payload = envelope.data.unwrap_or(NegotiateResponse {
            lease_ttl_seconds: 180,
            attachments: Vec::new(),
        });

        let mut state = self.state.lock().await;
        state.lease_ttl_secs = payload.lease_ttl_seconds.max(20);
        state.grants = payload.attachments.clone();
        state.last_negotiate_at = Some(Instant::now());
        Ok(payload.attachments)
    }

    async fn ensure_ingress(&self) -> Result<SocketAddr> {
        let mut guard = self.ingress.lock().await;
        if let Some((addr, handle)) = guard.as_ref() {
            if !handle.is_finished() {
                return Ok(*addr);
            }
        }
        let listener = TcpListener::bind("127.0.0.1:0")
            .await
            .context("bind loopback Relay ingress listener")?;
        let addr = listener.local_addr()?;
        let managed = self.managed.clone();
        let verifier = self.verifier.clone();
        let handle = tokio::spawn(async move {
            let connections = Arc::new(Semaphore::new(MAX_CONNECTIONS));
            loop {
                let Ok((stream, _)) = listener.accept().await else {
                    break;
                };
                let _ = stream.set_nodelay(true);
                let Ok(permit) = connections.clone().try_acquire_owned() else {
                    continue;
                };
                let managed = managed.clone();
                let verifier = verifier.clone();
                tokio::spawn(async move {
                    let _permit = permit;
                    serve_connection(stream, CONNECTION_TIMEOUT, move |req| {
                        let managed = managed.clone();
                        let verifier = verifier.clone();
                        async move { handle_relay_request(req, managed, verifier).await }
                    })
                    .await;
                });
            }
        });
        tracing::info!(%addr, "Compute loopback tunnel ingress listening");
        *guard = Some((addr, handle));
        Ok(addr)
    }

    async fn stop_ingress(&self) {
        if let Some((_, handle)) = self.ingress.lock().await.take() {
            handle.abort();
        }
    }
}

async fn handle_relay_request(
    mut request: Request<Incoming>,
    managed: Arc<Managed>,
    verifier: Arc<Verifier>,
) -> crate::Reply {
    if request.uri().path() == PATH_CONNECTOR_HEALTH
        && request.method() == Method::GET
        && !has_call_headers(request.headers())
    {
        let payload = RelayHealthPayload {
            status: "ok",
            version: VERSION,
            role: "compute",
        };
        let bytes = serde_json::to_vec(&payload).unwrap_or_else(|_| b"{}".to_vec());
        return Response::builder()
            .status(StatusCode::OK)
            .header(header::CONTENT_TYPE, "application/json")
            .body(full_body(Bytes::from(bytes)))
            .expect("valid static response");
    }

    if let Some(host) = request.headers_mut().remove("x-forwarded-host") {
        let valid = host
            .to_str()
            .ok()
            .and_then(|value| value.parse::<http::uri::Authority>().ok())
            .is_some();
        if !valid {
            return reject(StatusCode::BAD_REQUEST);
        }
        request.headers_mut().insert(header::HOST, host);
    }

    managed.dispatch(request, Some(&verifier)).await
}

async fn probe_relays(candidates: &[RelayCandidate]) -> Vec<(u64, i64)> {
    let mut set = tokio::task::JoinSet::new();
    for relay in candidates.iter().cloned() {
        set.spawn(async move {
            if relay.draining
                || relay.transport_port == 0
                || relay.public_addr.trim().is_empty()
                || relay.noise_public_key.trim().is_empty()
            {
                return None;
            }
            if !relay.supported_transports.is_empty()
                && !relay
                    .supported_transports
                    .iter()
                    .any(|t| t.eq_ignore_ascii_case("noise"))
            {
                return None;
            }
            let rtt = probe_noise(
                &relay.public_addr,
                relay.transport_port,
                &relay.noise_public_key,
                None,
                relay.probe_supported,
                PROBE_TIMEOUT,
            )
            .await?;
            Some((relay.id, relay.weight, rtt))
        });
    }

    let mut healthy = Vec::new();
    while let Some(res) = set.join_next().await {
        if let Ok(Some(item)) = res {
            healthy.push(item);
        }
    }
    healthy.sort_by(|a, b| {
        a.2.cmp(&b.2)
            .then_with(|| b.1.cmp(&a.1))
            .then_with(|| a.0.cmp(&b.0))
    });
    healthy.into_iter().map(|(id, _, rtt)| (id, rtt)).collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn mk_candidate(id: u64, draining: bool) -> RelayCandidate {
        RelayCandidate {
            id,
            public_addr: "192.0.2.1".into(),
            transport_port: 19944,
            supported_transports: vec!["noise".into()],
            probe_supported: true,
            noise_public_key: "pub".into(),
            weight: 100,
            draining,
        }
    }

    fn mk_grant(relay_id: u64, verified: bool) -> RelayAttachmentGrant {
        RelayAttachmentGrant {
            relay_id,
            relay_public_id: format!("edge-{relay_id}"),
            service_name: format!("svc-{relay_id}"),
            transport: "noise".into(),
            token: "tok".into(),
            noise_public_key: "pub".into(),
            public_addr: "192.0.2.1".into(),
            transport_port: 19944,
            verified,
            rtt_ms: 15,
        }
    }

    #[test]
    fn compute_health_requires_full_target_capacity() {
        let candidates = vec![mk_candidate(1, false), mk_candidate(2, false), mk_candidate(3, true)];
        assert!(!compute_fully_healthy(&candidates, &[mk_grant(1, true)], 2));
        assert!(!compute_fully_healthy(
            &candidates,
            &[mk_grant(1, true), mk_grant(2, false)],
            2
        ));
        assert!(compute_fully_healthy(
            &candidates,
            &[mk_grant(1, true), mk_grant(2, true)],
            2
        ));
    }

    #[test]
    fn update_compute_rtts_removes_failed_and_dropped_candidates() {
        let mut rtts = HashMap::from([(1u64, 10), (2u64, 20), (3u64, 30)]);
        let all = vec![mk_candidate(1, false), mk_candidate(2, false)];
        update_compute_rtts(&mut rtts, &all, &[1, 2], &[(1, 12)]);
        assert_eq!(rtts, HashMap::from([(1u64, 12)]));
    }
}
