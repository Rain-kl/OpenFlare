use openflare_compute_call::Verifier;
use openflare_tunnel_common::protocol::RelayVerifiedAttachment;
use std::collections::HashMap;
use std::net::SocketAddr;
use std::sync::atomic::{AtomicBool, AtomicI64, AtomicUsize, Ordering};
use std::sync::Arc;
use tokio::sync::RwLock;

pub struct ConnectorEntry {
    pub connector_id: String,
    pub service_name: String,
    pub address: SocketAddr,
    pub healthy: AtomicBool,
    pub rtt_ms: AtomicI64,
    pub compute: Option<Verifier>,
}

impl ConnectorEntry {
    pub fn new(connector_id: String, service_name: String, address: SocketAddr) -> Self {
        Self {
            connector_id,
            service_name,
            address,
            healthy: AtomicBool::new(false),
            rtt_ms: AtomicI64::new(-1),
            compute: None,
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum ConnectorKey {
    Tunnel(u64),
    Compute(u64),
}

#[derive(Default)]
pub struct Attachments {
    rr_cursor: AtomicUsize,
    connectors: RwLock<HashMap<ConnectorKey, Vec<Arc<ConnectorEntry>>>>,
}

impl Attachments {
    pub async fn replace_connectors(&self, next: HashMap<ConnectorKey, Vec<Arc<ConnectorEntry>>>) {
        let mut guard = self.connectors.write().await;
        // Preserve probe status across service reloads where service_name is unchanged.
        let mut prev_by_name: HashMap<(ConnectorKey, String), Arc<ConnectorEntry>> = HashMap::new();
        for (key, entries) in guard.iter() {
            for e in entries {
                prev_by_name.insert((*key, e.service_name.clone()), e.clone());
            }
        }
        let mut merged = HashMap::with_capacity(next.len());
        for (key, entries) in next {
            let mut updated = Vec::with_capacity(entries.len());
            for entry in entries {
                if let Some(old) = prev_by_name.get(&(key, entry.service_name.clone())) {
                    if old.address == entry.address && old.compute == entry.compute {
                        updated.push(old.clone());
                        continue;
                    }
                }
                updated.push(entry);
            }
            merged.insert(key, updated);
        }
        *guard = merged;
    }

    pub async fn all_connectors(&self) -> Vec<Arc<ConnectorEntry>> {
        let guard = self.connectors.read().await;
        guard.values().flatten().cloned().collect()
    }

    pub async fn verified_attachments(&self) -> Vec<RelayVerifiedAttachment> {
        let guard = self.connectors.read().await;
        let mut out = Vec::new();
        for entry in guard.values().flatten() {
            if entry.healthy.load(Ordering::Acquire) {
                let rtt = entry.rtt_ms.load(Ordering::Acquire);
                out.push(RelayVerifiedAttachment {
                    connector_id: entry.connector_id.clone(),
                    service_name: entry.service_name.clone(),
                    rtt_ms: rtt.max(0),
                    active_streams: 0,
                });
            }
        }
        out
    }

    pub async fn tunnel_addresses(&self, tunnel_id: u64) -> Vec<SocketAddr> {
        self.active(ConnectorKey::Tunnel(tunnel_id))
            .await
            .iter()
            .map(|entry| entry.address)
            .collect()
    }

    pub async fn compute_endpoint(&self, node_id: u64) -> Option<(SocketAddr, Verifier)> {
        self.active(ConnectorKey::Compute(node_id))
            .await
            .into_iter()
            .find_map(|entry| Some((entry.address, entry.compute.clone()?)))
    }

    async fn active(&self, key: ConnectorKey) -> Vec<Arc<ConnectorEntry>> {
        let guard = self.connectors.read().await;
        let Some(list) = guard.get(&key) else {
            return Vec::new();
        };
        let mut healthy: Vec<_> = list
            .iter()
            .filter(|entry| entry.healthy.load(Ordering::Acquire))
            .cloned()
            .collect();
        if !healthy.is_empty() {
            let cursor = self.rr_cursor.fetch_add(1, Ordering::Relaxed) % healthy.len();
            healthy.rotate_left(cursor);
        }
        healthy
    }
}
