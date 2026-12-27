use anyhow::{ensure, Result};
use openflare_relay::{
    attachments::Attachments,
    prober,
    rathole_mgr::{NoiseIngressMetrics, RatholeRelayManager},
};
use openflare_tunnel_common::protocol::{RelayServiceSpec, RelayVerifiedAttachment};
use serde::{Deserialize, Serialize};
use std::{net::SocketAddr, path::PathBuf, sync::Arc, time::Duration};
use tokio::{sync::Mutex, time::Instant};

pub(crate) const KEY: &str = "tunnel-ingress.v1";
const CONFIG_LEASE: Duration = Duration::from_secs(120);
const CHECK_INTERVAL: Duration = Duration::from_secs(5);
const INTERNAL_READY_TIMEOUT: Duration = Duration::from_millis(500);
const METRICS_LOG_INTERVAL: Duration = Duration::from_secs(300);

#[derive(Deserialize)]
pub(crate) struct Config {
    pub(crate) port: u16,
    pub(crate) noise_private_key: String,
    pub(crate) noise_public_key: String,
    #[serde(default)]
    pub(crate) services: Vec<RelayServiceSpec>,
}

#[derive(Default, Serialize)]
pub(crate) struct Report {
    pub(crate) compute_supported: bool,
    pub(crate) probe_supported: bool,
    pub(crate) port: u16,
    pub(crate) digest: String,
    pub(crate) verified_attachments: Vec<RelayVerifiedAttachment>,
}

struct Applied {
    port: u16,
    digest: String,
    renewed: Instant,
    listening: bool,
}

pub(crate) struct TunnelIngress {
    attachments: Arc<Attachments>,
    manager: RatholeRelayManager,
    applied: Mutex<Option<Applied>>,
}

impl TunnelIngress {
    pub(crate) fn new(state_dir: PathBuf) -> Self {
        let attachments = Arc::new(Attachments::default());
        let manager = RatholeRelayManager::new(state_dir, attachments.clone());
        Self {
            attachments,
            manager,
            applied: Mutex::default(),
        }
    }

    pub(crate) async fn renew(&self, digest: &str) -> bool {
        let mut applied = self.applied.lock().await;
        let Some(current) = applied.as_mut().filter(|current| current.digest == digest) else {
            return false;
        };
        if current.renewed.elapsed() >= CONFIG_LEASE {
            return false;
        }
        current.renewed = Instant::now();
        current.listening
    }

    pub(crate) async fn apply(&self, digest: &str, config: Config) -> Result<()> {
        ensure!(
            config.port != 0
                && !config.noise_public_key.is_empty()
                && !config.noise_private_key.is_empty(),
            "invalid Tunnel ingress configuration"
        );
        {
            let mut applied = self.applied.lock().await;
            if let Err(error) = self
                .manager
                .apply_config(config.port, &config.noise_private_key, &config.services)
                .await
            {
                // Preserve the previous healthy listener if binding a different port failed.
                let still_running = match applied.as_ref() {
                    Some(prev) => self.manager.is_listening(prev.port).await,
                    None => false,
                };
                if !still_running {
                    *applied = None;
                }
                return Err(error);
            }
        }
        let listening = wait_internal_ready(&self.manager, config.port).await;
        let mut applied = self.applied.lock().await;
        *applied = Some(Applied {
            port: config.port,
            digest: digest.into(),
            renewed: Instant::now(),
            listening,
        });
        Ok(())
    }

    pub(crate) async fn stop(&self) {
        let mut applied = self.applied.lock().await;
        if applied.take().is_some() {
            self.manager.shutdown().await;
        }
    }

    pub(crate) async fn report(&self) -> Report {
        let applied = self.applied.lock().await;
        let Some(active) = applied
            .as_ref()
            .filter(|active| active.listening && active.renewed.elapsed() < CONFIG_LEASE)
        else {
            return Report {
                compute_supported: true,
                probe_supported: true,
                ..Report::default()
            };
        };
        let mut verified_attachments = self.attachments.verified_attachments().await;
        verified_attachments.sort_unstable_by(|a, b| a.service_name.cmp(&b.service_name));
        Report {
            compute_supported: true,
            probe_supported: true,
            port: active.port,
            digest: active.digest.clone(),
            verified_attachments,
        }
    }

    pub(crate) async fn compute_endpoint(
        &self,
        node_id: u64,
    ) -> Option<(SocketAddr, openflare_compute_call::Verifier)> {
        let applied = self.applied.lock().await;
        applied
            .as_ref()
            .filter(|active| active.listening && active.renewed.elapsed() < CONFIG_LEASE)?;
        self.attachments.compute_endpoint(node_id).await
    }

    pub(crate) async fn addresses(&self, tunnel_id: u64) -> Vec<SocketAddr> {
        let applied = self.applied.lock().await;
        if applied
            .as_ref()
            .is_some_and(|active| active.listening && active.renewed.elapsed() < CONFIG_LEASE)
        {
            return self.attachments.tunnel_addresses(tunnel_id).await;
        }
        Vec::new()
    }

    async fn check_listener(&self) -> bool {
        let port = {
            let mut applied = self.applied.lock().await;
            let Some(active) = applied.as_ref() else {
                return false;
            };
            if active.renewed.elapsed() >= CONFIG_LEASE {
                self.manager.shutdown().await;
                *applied = None;
                return false;
            }
            active.port
        };
        let listening = match self.manager.internal_port(port).await {
            Some(internal_port) => internal_listener_bound(internal_port),
            None => false,
        };
        let mut applied = self.applied.lock().await;
        if let Some(active) = applied.as_mut().filter(|active| active.port == port) {
            active.listening = listening;
        }
        listening
    }

    pub(crate) async fn run(&self) {
        tokio::join!(
            async {
                loop {
                    self.check_listener().await;
                    tokio::time::sleep(CHECK_INTERVAL).await;
                }
            },
            async {
                loop {
                    prober::probe_connectors(&self.attachments).await;
                    tokio::time::sleep(CHECK_INTERVAL).await;
                }
            },
            async {
                let mut previous = self.manager.metrics();
                loop {
                    tokio::time::sleep(METRICS_LOG_INTERVAL).await;
                    let current = self.manager.metrics();
                    log_metrics_delta(previous, current);
                    previous = current;
                }
            },
        );
    }
}

async fn wait_internal_ready(manager: &RatholeRelayManager, port: u16) -> bool {
    let Some(internal_port) = manager.internal_port(port).await else {
        return false;
    };
    if !cfg!(target_os = "linux") {
        return true;
    }
    let deadline = Instant::now() + INTERNAL_READY_TIMEOUT;
    loop {
        if internal_listener_bound(internal_port) {
            return true;
        }
        if Instant::now() >= deadline || manager.internal_port(port).await.is_none() {
            return false;
        }
        tokio::time::sleep(Duration::from_millis(20)).await;
    }
}

fn internal_listener_bound(internal_port: u16) -> bool {
    if !cfg!(target_os = "linux") {
        return true;
    }
    crate::telemetry::tcp_sockets().into_iter().any(|socket| {
        socket.listening && socket.address.ip().is_loopback() && socket.address.port() == internal_port
    })
}

fn log_metrics_delta(prev: NoiseIngressMetrics, curr: NoiseIngressMetrics) {
    let explicit_probes = curr.explicit_probes.saturating_sub(prev.explicit_probes);
    let legacy_probes = curr.legacy_probes.saturating_sub(prev.legacy_probes);
    let handshake_failures = curr.handshake_failures.saturating_sub(prev.handshake_failures);
    let invalid_frames = curr.invalid_frames.saturating_sub(prev.invalid_frames);
    let rejected_overloaded = curr.rejected_overloaded.saturating_sub(prev.rejected_overloaded);
    let tunnel_connections = curr.tunnel_connections.saturating_sub(prev.tunnel_connections);
    if (explicit_probes
        | legacy_probes
        | handshake_failures
        | invalid_frames
        | rejected_overloaded
        | tunnel_connections)
        == 0
    {
        return;
    }
    tracing::info!(
        explicit_probes,
        legacy_probes,
        handshake_failures,
        invalid_frames,
        rejected_overloaded,
        tunnel_connections,
        "tunnel noise ingress metrics summary"
    );
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::TcpListener;

    const TEST_PRIV: &str = "dwdtCnMYpX08FsFyUbJmRd9ML4frwJkqsXf7pR25LCo=";
    const TEST_PUB: &str = "hSDwCYkwp1R0i33ctD73Wg2/Og0mOBr066SpjqqbTmo=";

    fn free_port() -> u16 {
        TcpListener::bind("127.0.0.1:0")
            .unwrap()
            .local_addr()
            .unwrap()
            .port()
    }

    #[tokio::test]
    async fn reports_probe_capability_and_keeps_previous_listener_on_failed_port_switch() {
        let dir = tempfile::tempdir().unwrap();
        let ingress = TunnelIngress::new(dir.path().to_path_buf());
        let port = free_port();
        ingress
            .apply(
                "d1",
                Config {
                    port,
                    noise_private_key: TEST_PRIV.into(),
                    noise_public_key: TEST_PUB.into(),
                    services: Vec::new(),
                },
            )
            .await
            .unwrap();
        let report = ingress.report().await;
        assert!(report.probe_supported);
        assert!(report.compute_supported);
        assert_eq!(report.port, port);
        assert!(ingress.check_listener().await);

        let occupied = TcpListener::bind("0.0.0.0:0").unwrap();
        let occupied_port = occupied.local_addr().unwrap().port();
        assert!(ingress
            .apply(
                "d2",
                Config {
                    port: occupied_port,
                    noise_private_key: TEST_PRIV.into(),
                    noise_public_key: TEST_PUB.into(),
                    services: Vec::new(),
                },
            )
            .await
            .is_err());
        let preserved = ingress.report().await;
        assert_eq!(preserved.port, port);
        assert_eq!(preserved.digest, "d1");
        drop(occupied);

        ingress.stop().await;
        assert_eq!(ingress.report().await.port, 0);
        assert!(!ingress.check_listener().await);
    }
}
