use anyhow::Result;
use openflare_compute_call::{Verifier, SERVICE_TYPE};
use openflare_tunnel_common::hardening::write_file_in_place_0600;
use openflare_tunnel_common::protocol::RelayServiceSpec;
use serde::Serialize;
use std::collections::{BTreeMap, HashMap};
use std::net::{SocketAddr, TcpListener};
use std::path::PathBuf;
use std::sync::Arc;
use tokio::sync::{broadcast, Mutex};

use crate::attachments::{Attachments, ConnectorEntry, ConnectorKey};

pub struct RatholeRelayManager {
    dir: PathBuf,
    attachments: Arc<Attachments>,
    state: Mutex<ManagerState>,
}

struct ManagerState {
    port_allocations: HashMap<String, SocketAddr>,
    instance: Option<RunningServer>,
}

struct RunningServer {
    global_signature: String,
    shutdown_tx: broadcast::Sender<bool>,
    handle: tokio::task::JoinHandle<()>,
}

#[derive(Serialize)]
struct RatholeServerDoc {
    server: RatholeServerConfig,
}

#[derive(Serialize)]
struct RatholeServerConfig {
    bind_addr: String,
    transport: RatholeTransport,
    services: BTreeMap<String, RatholeServerService>,
}

#[derive(Serialize)]
struct RatholeTransport {
    #[serde(rename = "type")]
    transport_type: String,
    noise: RatholeNoise,
}

#[derive(Serialize)]
struct RatholeNoise {
    pattern: &'static str,
    local_private_key: String,
}

#[derive(Serialize)]
struct RatholeServerService {
    #[serde(rename = "type")]
    service_type: String,
    bind_addr: String,
    token: String,
    nodelay: bool,
}

impl RatholeRelayManager {
    pub fn new(dir: PathBuf, attachments: Arc<Attachments>) -> Self {
        Self {
            dir,
            attachments,
            state: Mutex::new(ManagerState {
                port_allocations: HashMap::new(),
                instance: None,
            }),
        }
    }

    pub async fn apply_config(
        &self,
        port: u16,
        noise_private_key: &str,
        specs: &[RelayServiceSpec],
    ) -> Result<()> {
        let mut guard = self.state.lock().await;
        let mut connector_endpoints: HashMap<ConnectorKey, Vec<Arc<ConnectorEntry>>> =
            HashMap::new();
        let mut services = BTreeMap::new();
        guard
            .port_allocations
            .retain(|name, _| specs.iter().any(|spec| &spec.service_name == name));

        for svc in specs {
            if svc.state == "stale" {
                continue;
            }
            let compute = if svc.service_type == SERVICE_TYPE {
                let Some(verifier) = Verifier::for_node(svc.compute_node_id, &svc.compute_call_key)
                else {
                    tracing::warn!(
                        compute_node_id = svc.compute_node_id,
                        "skipping compute service with invalid call key"
                    );
                    continue;
                };
                if svc.transport != "noise" || svc.listen_port != 0 {
                    tracing::warn!(
                        compute_node_id = svc.compute_node_id,
                        "skipping invalid compute attachment"
                    );
                    continue;
                }
                Some(verifier)
            } else {
                None
            };
            let is_l4 = matches!(svc.service_type.as_str(), "tcp" | "udp") && svc.listen_port > 0;
            let bind_addr = if is_l4 {
                SocketAddr::from(([0, 0, 0, 0], svc.listen_port))
            } else {
                let address = match guard.port_allocations.get(&svc.service_name) {
                    Some(address) => *address,
                    None => {
                        let address = allocate_free_loopback_port()?;
                        guard
                            .port_allocations
                            .insert(svc.service_name.clone(), address);
                        address
                    }
                };
                let key = if compute.is_some() {
                    ConnectorKey::Compute(svc.compute_node_id)
                } else {
                    ConnectorKey::Tunnel(svc.tunnel_id)
                };
                let mut entry = ConnectorEntry::new(
                    svc.connector_id.clone(),
                    svc.service_name.clone(),
                    address,
                );
                entry.compute = compute;
                connector_endpoints
                    .entry(key)
                    .or_default()
                    .push(Arc::new(entry));
                address
            };
            let udp = svc.service_type == "udp";
            services.insert(
                svc.service_name.clone(),
                RatholeServerService {
                    service_type: if udp { "udp" } else { "tcp" }.to_owned(),
                    bind_addr: bind_addr.to_string(),
                    token: svc.token.clone(),
                    nodelay: !is_l4 || !udp,
                },
            );
        }

        let doc = build_server_doc(port, noise_private_key, services);
        let signature = format!("{port}:{noise_private_key}");
        let toml_text = toml::to_string_pretty(&doc)?;
        let path = self.dir.join("relay-noise.toml");
        if guard.instance.as_ref().is_some_and(|running| {
            running.global_signature == signature && !running.handle.is_finished()
        }) {
            write_file_in_place_0600(&path, &toml_text)?;
        } else {
            if let Some(mut old) = guard.instance.take() {
                let _ = old.shutdown_tx.send(true);
                if tokio::time::timeout(std::time::Duration::from_secs(2), &mut old.handle)
                    .await
                    .is_err()
                {
                    old.handle.abort();
                    let _ = old.handle.await;
                }
            }
            write_file_in_place_0600(&path, &toml_text)?;
            guard.instance = Some(spawn_rathole_server(path, signature));
        }
        self.attachments
            .replace_connectors(connector_endpoints)
            .await;
        Ok(())
    }

    pub async fn shutdown(&self) {
        let mut guard = self.state.lock().await;
        if let Some(old) = guard.instance.take() {
            let _ = old.shutdown_tx.send(true);
            old.handle.abort();
            let _ = old.handle.await;
        }
        self.attachments.replace_connectors(HashMap::new()).await;
    }
}

fn spawn_rathole_server(toml_path: PathBuf, global_signature: String) -> RunningServer {
    let (shutdown_tx, shutdown_rx) = broadcast::channel(1);
    let cli_path = toml_path.clone();
    let cli = rathole::Cli {
        config_path: Some(cli_path.clone()),
        server: true,
        client: false,
        genkey: None,
    };
    let handle = tokio::spawn(async move {
        if let Err(err) = rathole::run(cli, shutdown_rx).await {
            tracing::error!(%err, path = %cli_path.display(), "rathole relay task exited");
        }
    });
    RunningServer {
        global_signature,
        shutdown_tx,
        handle,
    }
}

fn build_server_doc(
    port: u16,
    noise_private_key: &str,
    services: BTreeMap<String, RatholeServerService>,
) -> RatholeServerDoc {
    RatholeServerDoc {
        server: RatholeServerConfig {
            bind_addr: format!("0.0.0.0:{port}"),
            transport: RatholeTransport {
                transport_type: "noise".to_owned(),
                noise: RatholeNoise {
                    pattern: "Noise_NK_25519_ChaChaPoly_BLAKE2s",
                    local_private_key: noise_private_key.to_owned(),
                },
            },
            services,
        },
    }
}

fn allocate_free_loopback_port() -> Result<SocketAddr> {
    let listener = TcpListener::bind("127.0.0.1:0")?;
    Ok(listener.local_addr()?)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn generates_valid_rathole_server_toml_with_empty_and_active_services() {
        let mut services = BTreeMap::new();
        services.insert(
            "tun_1_c1".to_owned(),
            RatholeServerService {
                service_type: "tcp".to_owned(),
                bind_addr: "127.0.0.1:19001".to_owned(),
                token: "tok-123".to_owned(),
                nodelay: true,
            },
        );
        let doc = build_server_doc(2333, "privkey==", services);
        let rendered = toml::to_string_pretty(&doc).expect("serialize toml");
        assert!(rendered.contains("type = \"noise\""));
        assert!(rendered.contains("tun_1_c1"));
    }
}
