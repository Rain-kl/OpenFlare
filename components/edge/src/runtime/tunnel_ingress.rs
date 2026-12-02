use anyhow::{ensure, Result};
use openflare_rathole_client::probe_noise;
use openflare_relay::{gateway::RelayGatewayState, prober, rathole_mgr::RatholeRelayManager};
use openflare_tunnel_common::protocol::{
    RelayRuntimeConfigResponse, RelayServiceSpec, RelayVerifiedAttachment,
};
use serde::{Deserialize, Serialize};
use std::{
    net::SocketAddr,
    path::PathBuf,
    sync::{atomic::Ordering, Arc},
    time::Duration,
};
use tokio::{sync::Mutex, time::Instant};

pub(crate) const KEY: &str = "tunnel-ingress.v1";
const CONFIG_LEASE: Duration = Duration::from_secs(120);
const CHECK_INTERVAL: Duration = Duration::from_secs(5);
const LISTEN_CHECK: Duration = Duration::from_millis(400);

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
    pub(crate) port: u16,
    pub(crate) digest: String,
    pub(crate) verified_attachments: Vec<RelayVerifiedAttachment>,
}

struct Applied {
    port: u16,
    public_key: String,
    digest: String,
    renewed: Instant,
    listening: bool,
}

pub(crate) struct TunnelIngress {
    gateway: Arc<RelayGatewayState>,
    manager: RatholeRelayManager,
    applied: Mutex<Option<Applied>>,
}

impl TunnelIngress {
    pub(crate) fn new(state_dir: PathBuf) -> Self {
        let gateway = Arc::new(RelayGatewayState::new(String::new(), String::new()));
        let manager = RatholeRelayManager::new(state_dir, gateway.clone());
        Self {
            gateway,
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
        let mut applied = self.applied.lock().await;
        let config = RelayRuntimeConfigResponse {
            transport_port: config.port,
            supported_transports: vec!["noise".into()],
            noise_public_key: config.noise_public_key,
            noise_private_key: config.noise_private_key,
            services: config.services,
            ..Default::default()
        };
        if let Err(error) = self.manager.apply_config(&config).await {
            self.manager.shutdown().await;
            *applied = None;
            return Err(error);
        }
        let listening = probe_noise(
            "127.0.0.1",
            config.transport_port,
            &config.noise_public_key,
            None,
            LISTEN_CHECK,
        )
        .await
        .is_some();
        *applied = Some(Applied {
            port: config.transport_port,
            public_key: config.noise_public_key,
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
            self.gateway.replace_connectors(Default::default()).await;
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
                ..Report::default()
            };
        };
        let mut verified_attachments = self.gateway.verified_attachments().await;
        verified_attachments.sort_unstable_by(|a, b| a.service_name.cmp(&b.service_name));
        Report {
            compute_supported: true,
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
        for entry in self.gateway.select_compute_connectors(node_id).await {
            if entry.healthy.load(Ordering::Acquire) {
                if let (Some(address), Some(verifier)) =
                    (*entry.active_addr.read().await, &entry.compute)
                {
                    return Some((address, verifier.clone()));
                }
            }
        }
        None
    }

    pub(crate) async fn addresses(&self, tunnel_id: u64) -> Vec<SocketAddr> {
        let applied = self.applied.lock().await;
        if applied
            .as_ref()
            .is_some_and(|active| active.listening && active.renewed.elapsed() < CONFIG_LEASE)
        {
            return self.gateway.tunnel_addresses(tunnel_id).await;
        }
        Vec::new()
    }

    async fn check_listener(&self) -> bool {
        let mut applied = self.applied.lock().await;
        let Some(active) = applied.as_mut() else {
            return false;
        };
        if active.renewed.elapsed() >= CONFIG_LEASE {
            self.manager.shutdown().await;
            self.gateway.replace_connectors(Default::default()).await;
            *applied = None;
            return false;
        }
        active.listening = probe_noise(
            "127.0.0.1",
            active.port,
            &active.public_key,
            None,
            LISTEN_CHECK,
        )
        .await
        .is_some();
        active.listening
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
                    prober::probe_connectors(&self.gateway).await;
                    tokio::time::sleep(CHECK_INTERVAL).await;
                }
            },
        );
    }
}
