use anyhow::{Context, Result};
use openflare_rathole_client::ProbeSchedule;
use openflare_tunnel_common::hardening::http_to_ws_url;
use openflare_tunnel_common::identity::ConnectorIdentity;
use openflare_tunnel_common::node_ip::{NodeIpResolver, UNSPECIFIED_IP};
use openflare_tunnel_common::protocol::{
    ApiResponse, TunnelConnectorConfigResponse, TunnelConnectorHeartbeatPayload,
    TunnelConnectorHeartbeatResponse, TunnelDesiredAttachment, TunnelNegotiateAttachmentsRequest,
    TunnelNegotiateAttachmentsResponse, EDGE_TARGET_BASE, HEADER_CONNECTOR_ID, HEADER_CONNECTOR_REVOKED,
    HEADER_QUARANTINED, HEADER_TUNNEL_TOKEN, PATH_TUNNEL_ATTACHMENTS, PATH_TUNNEL_CONFIG,
    PATH_TUNNEL_HEARTBEAT, PATH_TUNNEL_WS,
};
use openflare_tunnel_common::updater::TunnelUpdatePlan;
use openflare_tunnel_common::ws::{spawn_wake_loop, WakeSignal};
use openflare_tunnel_common::{CONTRACT_VERSION, TUNNEL_VERSION};
use std::collections::{HashMap, HashSet};
use std::sync::Arc;
use std::time::{Duration, Instant};
use tokio::sync::{broadcast, mpsc, watch};

use crate::discovery::{probe_candidates, select_closest_k_with_required, RebalanceTracker};
use crate::ingress::IngressState;
use crate::rathole_pool::RatholeClientPool;

const DEFAULT_HEARTBEAT_INTERVAL: Duration = Duration::from_secs(15);

type CandidateKey = Vec<(u64, String, u16, String, bool, bool)>;

fn candidate_key(candidates: &[openflare_tunnel_common::protocol::TunnelRelayCandidate]) -> CandidateKey {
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

fn is_fully_healthy(cfg: &TunnelConnectorConfigResponse, active_edge_lost: bool) -> bool {
    if active_edge_lost {
        return false;
    }
    let eligible = cfg
        .candidate_relays
        .iter()
        .filter(|c| !c.draining && (!cfg.edge_ingress || c.id >= EDGE_TARGET_BASE))
        .count();
    if eligible == 0 {
        return false;
    }
    let max_k = if cfg.edge_ingress { 10 } else { 5 };
    let target_k = cfg.ha_relay_count.clamp(1, max_k).min(eligible);
    let active_count = cfg
        .attachments
        .iter()
        .filter(|a| a.state == "active" && (!cfg.edge_ingress || a.relay_id >= EDGE_TARGET_BASE))
        .count();
    if active_count < target_k {
        return false;
    }
    cfg.services
        .iter()
        .filter(|svc| svc.relay_id != 0 && (!cfg.edge_ingress || svc.relay_id >= EDGE_TARGET_BASE))
        .all(|svc| {
            cfg.attachments
                .iter()
                .any(|a| a.relay_id == svc.relay_id && a.state == "active")
        })
}

fn update_probe_rtts(
    cache: &mut HashMap<u64, i64>,
    candidates: &[openflare_tunnel_common::protocol::TunnelRelayCandidate],
    probed: &[crate::discovery::ProbedRelay],
) {
    cache.retain(|id, _| candidates.iter().any(|c| c.id == *id));
    for sample in probed {
        match sample.rtt_ms {
            Some(rtt) => {
                cache.insert(sample.relay.id, rtt);
            }
            None => {
                cache.remove(&sample.relay.id);
            }
        }
    }
}

fn cached_desired(
    current_attached: &HashMap<u64, String>,
    rtts: &HashMap<u64, i64>,
) -> Vec<TunnelDesiredAttachment> {
    current_attached
        .iter()
        .map(|(&relay_id, transport)| TunnelDesiredAttachment {
            relay_id,
            transport: transport.clone(),
            rtt_ms: rtts.get(&relay_id).copied().unwrap_or(0),
        })
        .collect()
}

pub fn spawn_wake_client(
    identity: &ConnectorIdentity,
    tx: mpsc::Sender<WakeSignal>,
    shutdown: broadcast::Receiver<bool>,
) {
    let Ok(ws_url) = http_to_ws_url(&identity.server_url, PATH_TUNNEL_WS) else {
        return;
    };
    spawn_wake_loop(
        ws_url,
        vec![
            (HEADER_TUNNEL_TOKEN.to_owned(), identity.tunnel_token.clone()),
            (HEADER_CONNECTOR_ID.to_owned(), identity.connector_id.clone()),
        ],
        tx,
        shutdown,
    );
}

#[allow(clippy::too_many_arguments)]
pub async fn run_control_loop(
    client: reqwest::Client,
    identity: ConnectorIdentity,
    ip_resolver: Arc<NodeIpResolver>,
    ingress_state: Arc<IngressState>,
    rathole_pool: Arc<RatholeClientPool>,
    update_tx: watch::Sender<Option<TunnelUpdatePlan>>,
    mut wake_rx: mpsc::Receiver<WakeSignal>,
    mut shutdown: broadcast::Receiver<bool>,
) -> Result<()> {
    let mut rebalance = RebalanceTracker::default();
    let mut probe_schedule = ProbeSchedule::default();
    let mut last_probe_key: Option<CandidateKey> = None;
    let mut last_cfg: Option<TunnelConnectorConfigResponse> = None;
    let mut applied_revision = 0i64;
    let mut lease_ttl_secs = 90i64;
    let mut last_negotiate_at = Instant::now() - Duration::from_secs(90);
    let mut last_probe_rtts: HashMap<u64, i64> = HashMap::new();
    let mut last_committed_primary: Option<u64> = None;
    let mut last_error = String::new();

    if let Err(err) = sync_and_reconcile(
        &client,
        &identity,
        &ingress_state,
        &rathole_pool,
        &mut rebalance,
        &mut probe_schedule,
        &mut last_probe_key,
        &mut last_cfg,
        &mut applied_revision,
        &mut lease_ttl_secs,
        &mut last_probe_rtts,
        &mut last_negotiate_at,
        &mut last_committed_primary,
        true,
    )
    .await
    {
        if is_terminal_error(&err) {
            return Err(err);
        }
        last_error = err.to_string();
        tracing::warn!(%err, "initial tunnel config sync deferred to retry loop");
    }

    let mut hb_interval = DEFAULT_HEARTBEAT_INTERVAL;

    loop {
        tokio::select! {
            _ = shutdown.recv() => return Ok(()),
            wake = wake_rx.recv() => {
                match wake {
                    Some(WakeSignal::ForceDisconnect) => {
                        anyhow::bail!("connector received remote revoke/quarantine disconnect signal");
                    }
                    Some(WakeSignal::ConfigSync) => {
                        match sync_and_reconcile(
                            &client,
                            &identity,
                            &ingress_state,
                            &rathole_pool,
                            &mut rebalance,
                            &mut probe_schedule,
                            &mut last_probe_key,
                            &mut last_cfg,
                            &mut applied_revision,
                            &mut lease_ttl_secs,
                            &mut last_probe_rtts,
                            &mut last_negotiate_at,
                            &mut last_committed_primary,
                            false,
                        ).await {
                            Ok(()) => last_error.clear(),
                            Err(err) => {
                                if is_terminal_error(&err) {
                                    return Err(err);
                                }
                                last_error = err.to_string();
                                tracing::warn!(%err, "wake config sync failed");
                            }
                        }
                    }
                    None => {}
                }
            }
            _ = tokio::time::sleep(hb_interval) => {
                let ip = ip_resolver.resolve_now().await;
                let connected_relays = rathole_pool.connected_reports(&last_probe_rtts).await;
                let active_edge_lost = last_cfg.as_ref().is_some_and(|cfg| {
                    cfg.edge_ingress && cfg.attachments.iter().any(|att| {
                        att.relay_id >= EDGE_TARGET_BASE
                            && att.state == "active"
                            && !connected_relays
                                .iter()
                                .any(|rep| rep.relay_id == att.relay_id && rep.state == "active")
                    })
                });
                match send_heartbeat(
                    &client,
                    &identity,
                    &ip,
                    applied_revision,
                    &last_error,
                    connected_relays,
                ).await {
                    Ok(hb) => {
                        if hb.revoked {
                            anyhow::bail!("connector has been revoked by control plane");
                        }
                        if hb.quarantined {
                            anyhow::bail!("tunnel is quarantined by control plane: {}", hb.quarantine_reason);
                        }
                        if hb.heartbeat_interval > 0 {
                            let ms = hb.heartbeat_interval.clamp(5_000, 120_000);
                            hb_interval = Duration::from_millis(ms);
                        }
                        if let Some(settings) = hb.update_settings {
                            let next_plan = (settings.auto_update || settings.tag.is_some())
                                .then_some(TunnelUpdatePlan {
                                    repo: settings.repo,
                                    tag: settings.tag,
                                    binary_name: "openflared".to_owned(),
                                });
                            update_tx.send_if_modified(|current| {
                                if *current != next_plan {
                                    *current = next_plan;
                                    true
                                } else {
                                    false
                                }
                            });
                        }
                        if hb.disabled {
                            rathole_pool.shutdown_all().await;
                        }
                        let healthy_attached = last_cfg
                            .as_ref()
                            .is_some_and(|cfg| is_fully_healthy(cfg, active_edge_lost));
                        let lease_renew_due = last_negotiate_at.elapsed().as_secs() >= (lease_ttl_secs.max(20) as u64 / 2);
                        let probe_due = probe_schedule.should_probe(false, false, healthy_attached, Instant::now());
                        let should_sync = hb.force_sync
                            || active_edge_lost
                            || applied_revision != hb.config_revision
                            || probe_due
                            || lease_renew_due;
                        if should_sync {
                            match sync_and_reconcile(
                                &client,
                                &identity,
                                &ingress_state,
                                &rathole_pool,
                                &mut rebalance,
                                &mut probe_schedule,
                                &mut last_probe_key,
                                &mut last_cfg,
                                &mut applied_revision,
                                &mut lease_ttl_secs,
                                &mut last_probe_rtts,
                                &mut last_negotiate_at,
                                &mut last_committed_primary,
                                active_edge_lost,
                            ).await {
                                Ok(()) => last_error.clear(),
                                Err(err) => {
                                    if is_terminal_error(&err) {
                                        return Err(err);
                                    }
                                    last_error = err.to_string();
                                    tracing::warn!(%err, "periodic config reconcile failed");
                                }
                            }
                        }
                    }
                    Err(err) => {
                        if is_terminal_error(&err) {
                            return Err(err);
                        }
                        tracing::warn!(%err, "connector heartbeat failed");
                    }
                }
            }
        }
    }
}

#[allow(clippy::too_many_arguments)]
async fn sync_and_reconcile(
    client: &reqwest::Client,
    identity: &ConnectorIdentity,
    ingress_state: &IngressState,
    rathole_pool: &RatholeClientPool,
    rebalance: &mut RebalanceTracker,
    probe_schedule: &mut ProbeSchedule,
    last_probe_key: &mut Option<CandidateKey>,
    last_cfg: &mut Option<TunnelConnectorConfigResponse>,
    applied_revision: &mut i64,
    lease_ttl_secs: &mut i64,
    last_probe_rtts: &mut HashMap<u64, i64>,
    last_negotiate_at: &mut Instant,
    last_committed_primary: &mut Option<u64>,
    force_probe: bool,
) -> Result<()> {
    let mut cfg = fetch_connector_config(client, identity).await?;
    ingress_state.update_config(&cfg).await?;

    if !cfg.enabled {
        rathole_pool.shutdown_all().await;
        *probe_schedule = ProbeSchedule::default();
        *last_probe_key = None;
        *applied_revision = cfg.config_revision;
        *last_cfg = Some(cfg);
        return Ok(());
    }

    if !cfg.candidate_relays.is_empty() {
        let proxy_opt = (!cfg.client_proxy_url.trim().is_empty()).then_some(cfg.client_proxy_url.as_str());
        let max_k = if cfg.edge_ingress { 10 } else { 5 };
        let target_k = cfg.ha_relay_count.clamp(1, max_k);
        let required_ids: HashSet<u64> = cfg
            .services
            .iter()
            .filter(|svc| svc.relay_id != 0 && (!cfg.edge_ingress || svc.relay_id >= EDGE_TARGET_BASE))
            .map(|svc| svc.relay_id)
            .collect();
        let current_attached: HashMap<u64, String> = cfg
            .attachments
            .iter()
            .filter(|a| a.state != "stale" && (!cfg.edge_ingress || (a.relay_id >= EDGE_TARGET_BASE && a.state != "draining")))
            .map(|a| (a.relay_id, a.transport.clone()))
            .collect();
        let healthy_attached = is_fully_healthy(&cfg, false);
        let missing_required = required_ids
            .iter()
            .any(|id| !current_attached.contains_key(id));
        let key = candidate_key(&cfg.candidate_relays);
        let changed = last_probe_key.as_ref() != Some(&key);
        let should_probe = probe_schedule.should_probe(
            changed,
            force_probe || cfg.attachments.is_empty() || missing_required,
            healthy_attached,
            Instant::now(),
        );
        let lease_renew_due = last_negotiate_at.elapsed().as_secs() >= (*lease_ttl_secs as u64 / 2);

        let mut final_desired = if should_probe {
            let edge_candidates;
            let candidates = if cfg.edge_ingress {
                edge_candidates = rebalance.edge_probe_batch(
                    &cfg.candidate_relays,
                    &current_attached,
                    target_k,
                    &required_ids,
                );
                &edge_candidates
            } else {
                &cfg.candidate_relays
            };
            let probed = probe_candidates(
                client,
                candidates,
                &cfg.preferred_transport,
                &cfg.fallback_transports,
                proxy_opt,
            )
            .await;
            let now = Instant::now();
            probe_schedule.record(probed.iter().any(|p| p.healthy), now);
            *last_probe_key = Some(key);
            update_probe_rtts(last_probe_rtts, &cfg.candidate_relays, &probed);
            let desired_selection = select_closest_k_with_required(&probed, target_k, &required_ids);
            let mut desired = rebalance.decide_with_required(
                &probed,
                &current_attached,
                &desired_selection,
                target_k,
                &required_ids,
            );
            if desired.len() > max_k {
                desired.truncate(max_k);
            }
            desired
        } else {
            cached_desired(&current_attached, last_probe_rtts)
        };
        let primary_changed = cfg.edge_ingress && rebalance.order_primary(
            &mut final_desired,
            |id| cfg.attachments.iter().any(|grant| grant.relay_id == id && grant.state == "active"),
            Instant::now(),
        );
        let desired_primary = final_desired.first().map(|item| item.relay_id);
        let primary_desynced = cfg.edge_ingress && desired_primary.is_some() && desired_primary != *last_committed_primary;

        let set_changed = !same_attachment_set(&current_attached, &final_desired);

        if !final_desired.is_empty()
            && (set_changed || primary_changed || primary_desynced || lease_renew_due || cfg.attachments.is_empty())
        {
            let negotiated = negotiate_attachments(client, identity, final_desired).await?;
            *lease_ttl_secs = negotiated.lease_ttl_seconds.max(20);
            *last_committed_primary = desired_primary;
            if cfg.edge_ingress {
                let kept_legacy: Vec<_> = cfg
                    .attachments
                    .iter()
                    .filter(|previous| previous.relay_id < EDGE_TARGET_BASE)
                    .cloned()
                    .collect();
                if negotiated.attachments.iter().any(|grant| grant.state == "connecting") {
                    cfg.attachments.retain(|previous| {
                        previous.relay_id >= EDGE_TARGET_BASE
                            && !negotiated
                                .attachments
                                .iter()
                                .any(|grant| grant.relay_id == previous.relay_id)
                    });
                } else {
                    cfg.attachments.clear();
                }
                cfg.attachments.extend(negotiated.attachments);
                for legacy in kept_legacy {
                    if !cfg.attachments.iter().any(|grant| grant.relay_id == legacy.relay_id) {
                        cfg.attachments.push(legacy);
                    }
                }
            } else {
                cfg.attachments = negotiated.attachments;
            }
            *last_negotiate_at = Instant::now();
        }
    }

    rathole_pool.reconcile(&cfg).await?;
    *applied_revision = cfg.config_revision;
    *last_cfg = Some(cfg);
    Ok(())
}

fn same_attachment_set(
    current: &HashMap<u64, String>,
    desired: &[TunnelDesiredAttachment],
) -> bool {
    if current.len() != desired.len() {
        return false;
    }
    desired
        .iter()
        .all(|item| current.get(&item.relay_id) == Some(&item.transport))
}

fn check_terminal_status(resp: &reqwest::Response) -> Result<()> {
    if resp.status() == reqwest::StatusCode::FORBIDDEN {
        let headers = resp.headers();
        if headers.get(HEADER_QUARANTINED).and_then(|v| v.to_str().ok()) == Some("true") {
            anyhow::bail!("TERMINAL: tunnel is quarantined");
        }
        if headers
            .get(HEADER_CONNECTOR_REVOKED)
            .and_then(|v| v.to_str().ok())
            == Some("true")
        {
            anyhow::bail!("TERMINAL: connector is revoked");
        }
    }
    Ok(())
}

fn is_terminal_error(err: &anyhow::Error) -> bool {
    err.to_string().contains("TERMINAL:")
}

async fn fetch_connector_config(
    client: &reqwest::Client,
    identity: &ConnectorIdentity,
) -> Result<TunnelConnectorConfigResponse> {
    let url = format!(
        "{}{PATH_TUNNEL_CONFIG}",
        identity.server_url.trim_end_matches('/')
    );
    let resp = client
        .get(url)
        .query(&[("connector_id", identity.connector_id.as_str()), ("edge_ingress", "true")])
        .header(HEADER_TUNNEL_TOKEN, &identity.tunnel_token)
        .header(HEADER_CONNECTOR_ID, &identity.connector_id)
        .send()
        .await?;
    check_terminal_status(&resp)?;
    let resp = resp.error_for_status().context("fetch connector config")?;
    let api_resp: ApiResponse<TunnelConnectorConfigResponse> = resp.json().await?;
    api_resp.into_result()
}

async fn negotiate_attachments(
    client: &reqwest::Client,
    identity: &ConnectorIdentity,
    desired: Vec<TunnelDesiredAttachment>,
) -> Result<TunnelNegotiateAttachmentsResponse> {
    let url = format!(
        "{}{PATH_TUNNEL_ATTACHMENTS}",
        identity.server_url.trim_end_matches('/')
    );
    let hostname = std::env::var("HOSTNAME").ok().filter(|v| !v.trim().is_empty());
    let req_body = TunnelNegotiateAttachmentsRequest {
        connector_id: identity.connector_id.clone(),
        hostname,
        os_arch: Some(format!("{}/{}", std::env::consts::OS, std::env::consts::ARCH)),
        version: Some(TUNNEL_VERSION.to_owned()),
        engine_version: Some("rathole-0.5".to_owned()),
        contract_version: CONTRACT_VERSION,
        capabilities: connector_capabilities(),
        desired,
        ..Default::default()
    };
    let resp = client
        .post(url)
        .header(HEADER_TUNNEL_TOKEN, &identity.tunnel_token)
        .header(HEADER_CONNECTOR_ID, &identity.connector_id)
        .json(&req_body)
        .send()
        .await?;
    check_terminal_status(&resp)?;
    let resp = resp.error_for_status().context("negotiate tunnel attachments")?;
    let api_resp: ApiResponse<TunnelNegotiateAttachmentsResponse> = resp.json().await?;
    api_resp.into_result()
}

async fn send_heartbeat(
    client: &reqwest::Client,
    identity: &ConnectorIdentity,
    ip: &str,
    applied_revision: i64,
    last_error: &str,
    connected_relays: Vec<openflare_tunnel_common::protocol::TunnelConnectedRelayReport>,
) -> Result<TunnelConnectorHeartbeatResponse> {
    let url = format!(
        "{}{PATH_TUNNEL_HEARTBEAT}",
        identity.server_url.trim_end_matches('/')
    );
    let hostname = std::env::var("HOSTNAME").ok().filter(|v| !v.trim().is_empty());
    let req_body = TunnelConnectorHeartbeatPayload {
        connector_id: identity.connector_id.clone(),
        hostname,
        os_arch: Some(format!("{}/{}", std::env::consts::OS, std::env::consts::ARCH)),
        public_ip: (ip != UNSPECIFIED_IP).then(|| ip.to_owned()),
        version: TUNNEL_VERSION.to_owned(),
        engine_version: Some("rathole-0.5".to_owned()),
        contract_version: CONTRACT_VERSION,
        capabilities: connector_capabilities(),
        applied_revision,
        draining: false,
        last_error: (!last_error.is_empty()).then(|| last_error.to_owned()),
        applied_update_tag: Some(TUNNEL_VERSION.to_owned()),
        connected_relays,
    };
    let resp = client
        .post(url)
        .header(HEADER_TUNNEL_TOKEN, &identity.tunnel_token)
        .header(HEADER_CONNECTOR_ID, &identity.connector_id)
        .json(&req_body)
        .send()
        .await?;
    check_terminal_status(&resp)?;
    let resp = resp.error_for_status().context("connector heartbeat")?;
    let api_resp: ApiResponse<TunnelConnectorHeartbeatResponse> = resp.json().await?;
    api_resp.into_result()
}

fn connector_capabilities() -> Vec<String> {
    vec![
        "noise".into(),
        "websocket".into(),
        "tcp".into(),
        "http-ingress".into(),
        "tunnel-ingress-v1".into(),
    ]
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::discovery::ProbedRelay;
    use openflare_tunnel_common::protocol::{
        TunnelConnectorAttachmentGrant, TunnelL4ServiceRule, TunnelRelayCandidate,
    };

    fn mk_candidate(id: u64) -> TunnelRelayCandidate {
        TunnelRelayCandidate {
            id,
            relay_id: format!("edge-{id}"),
            pool_id: 0,
            name: format!("Edge {id}"),
            public_addr: "192.0.2.1".into(),
            transport_port: 19944,
            ws_port: 0,
            gateway_addr: String::new(),
            gateway_port: 0,
            gateway_tls: false,
            health_path: "/_openflare/health".into(),
            supported_transports: vec!["noise".into()],
            probe_supported: true,
            noise_public_key: "pub".into(),
            geo_name: String::new(),
            geo_latitude: None,
            geo_longitude: None,
            zone_tag: String::new(),
            weight: 100,
            draining: false,
        }
    }

    fn mk_grant(relay_id: u64, state: &str) -> TunnelConnectorAttachmentGrant {
        TunnelConnectorAttachmentGrant {
            relay_id,
            relay_public_id: format!("edge-{relay_id}"),
            service_name: format!("svc-{relay_id}"),
            session_token: "tok".into(),
            transport: "noise".into(),
            state: state.into(),
            lease_expires_at_unix: 9999999999,
        }
    }

    #[test]
    fn full_health_requires_target_slots_and_required_l4_edges() {
        let e1 = EDGE_TARGET_BASE + 1;
        let e2 = EDGE_TARGET_BASE + 2;
        let e3 = EDGE_TARGET_BASE + 3;
        let mut cfg = TunnelConnectorConfigResponse {
            edge_ingress: true,
            ha_relay_count: 2,
            candidate_relays: vec![mk_candidate(e1), mk_candidate(e2), mk_candidate(e3)],
            attachments: vec![mk_grant(e1, "active"), mk_grant(e2, "connecting")],
            ..Default::default()
        };
        assert!(!is_fully_healthy(&cfg, false));
        cfg.attachments[1].state = "active".into();
        assert!(is_fully_healthy(&cfg, false));
        assert!(!is_fully_healthy(&cfg, true));

        cfg.services.push(TunnelL4ServiceRule {
            id: 9,
            name: "tcp".into(),
            service_type: "tcp".into(),
            relay_id: e3,
            listen_port: 9000,
            target_addr: "127.0.0.1:9001".into(),
            options_json: "{}".into(),
        });
        assert!(!is_fully_healthy(&cfg, false));
        cfg.attachments.push(mk_grant(e3, "active"));
        assert!(is_fully_healthy(&cfg, false));
    }

    #[test]
    fn prunes_stale_rtts_and_avoids_fake_1ms_on_cache_miss() {
        let mut cache = HashMap::from([(1u64, 15), (2u64, 25), (3u64, 35)]);
        let candidates = vec![mk_candidate(1), mk_candidate(2)];
        let probed = vec![
            ProbedRelay {
                relay: mk_candidate(1),
                healthy: true,
                rtt_ms: Some(18),
                picked_transport: Some("noise".into()),
            },
            ProbedRelay {
                relay: mk_candidate(2),
                healthy: false,
                rtt_ms: None,
                picked_transport: None,
            },
        ];
        update_probe_rtts(&mut cache, &candidates, &probed);
        assert_eq!(cache, HashMap::from([(1u64, 18)]));

        let attached = HashMap::from([(1u64, "noise".to_owned()), (2u64, "noise".to_owned())]);
        let desired = cached_desired(&attached, &cache);
        let by_id: HashMap<u64, i64> = desired.into_iter().map(|d| (d.relay_id, d.rtt_ms)).collect();
        assert_eq!(by_id.get(&1), Some(&18));
        assert_eq!(by_id.get(&2), Some(&0));
    }
}
