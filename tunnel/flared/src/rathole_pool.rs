use anyhow::Result;
use openflare_rathole_client::{
    RatholeClientPool as SharedRatholeClientPool, RatholeClientServiceSpec, RatholeRelaySpec,
};
use openflare_tunnel_common::protocol::{
    derive_l4_service_name, derive_l4_service_token, TunnelConnectedRelayReport,
    TunnelConnectorConfigResponse, TunnelRelayCandidate,
};
use std::collections::HashMap;
use std::net::SocketAddr;
use std::path::PathBuf;

pub struct RatholeClientPool {
    inner: SharedRatholeClientPool,
    ingress_addr: SocketAddr,
    tunnel_token: String,
}

impl RatholeClientPool {
    pub fn new(dir: PathBuf, ingress_addr: SocketAddr, tunnel_token: String) -> Self {
        Self {
            inner: SharedRatholeClientPool::new(dir),
            ingress_addr,
            tunnel_token,
        }
    }

    pub async fn reconcile(&self, cfg: &TunnelConnectorConfigResponse) -> Result<()> {
        let relay_by_id: HashMap<u64, &TunnelRelayCandidate> =
            cfg.candidate_relays.iter().map(|r| (r.id, r)).collect();

        let mut specs = Vec::new();
        for att in &cfg.attachments {
            if att.state == "stale" {
                continue;
            }
            let Some(&relay) = relay_by_id.get(&att.relay_id) else {
                continue;
            };
            let transport = if att.transport.is_empty() {
                "noise".to_owned()
            } else {
                att.transport.to_ascii_lowercase()
            };
            let port = if transport == "websocket" {
                relay.ws_port
            } else {
                relay.transport_port
            };
            if port == 0 || relay.public_addr.trim().is_empty() {
                continue;
            }
            let remote_host =
                if relay.public_addr.contains(':') && !relay.public_addr.starts_with('[') {
                    format!("[{}]", relay.public_addr.trim())
                } else {
                    relay.public_addr.trim().to_owned()
                };
            let remote_addr = format!("{remote_host}:{port}");

            let mut services = vec![RatholeClientServiceSpec {
                service_name: att.service_name.clone(),
                service_type: "tcp".to_owned(),
                local_addr: self.ingress_addr.to_string(),
                token: att.session_token.clone(),
                nodelay: true,
            }];

            for svc in &cfg.services {
                if svc.relay_id != 0 && svc.relay_id != att.relay_id {
                    continue;
                }
                let svc_type = if svc.service_type.eq_ignore_ascii_case("udp") {
                    "udp".to_owned()
                } else {
                    "tcp".to_owned()
                };
                services.push(RatholeClientServiceSpec {
                    service_name: derive_l4_service_name(cfg.tunnel_id, svc.id),
                    service_type: svc_type.clone(),
                    local_addr: svc.target_addr.clone(),
                    token: derive_l4_service_token(&self.tunnel_token, cfg.tunnel_id, svc.id),
                    nodelay: svc_type == "tcp",
                });
            }

            let proxy_url = (!cfg.client_proxy_url.trim().is_empty())
                .then(|| cfg.client_proxy_url.trim().to_owned());
            specs.push(RatholeRelaySpec {
                relay_id: att.relay_id,
                relay_public_id: relay.relay_id.clone(),
                remote_addr,
                transport,
                noise_public_key: relay.noise_public_key.clone(),
                proxy_url,
                primary_service_name: att.service_name.clone(),
                services,
            });
        }

        self.inner.reconcile(specs).await
    }

    pub async fn connected_reports(
        &self,
        rtts: &HashMap<u64, i64>,
    ) -> Vec<TunnelConnectedRelayReport> {
        self.inner
            .statuses()
            .await
            .into_iter()
            .map(|status| TunnelConnectedRelayReport {
                relay_id: status.relay_id,
                relay_public_id: status.relay_public_id,
                service_name: status.service_name,
                transport: status.transport,
                state: if status.active {
                    "active".to_owned()
                } else {
                    "connecting".to_owned()
                },
                rtt_ms: rtts.get(&status.relay_id).copied().unwrap_or(0),
                active_streams: 0,
            })
            .collect()
    }

    pub async fn shutdown_all(&self) {
        self.inner.shutdown_all().await;
    }
}
