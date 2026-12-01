use super::{identity::Identity, Mesh, MAX_CERTIFICATE_BYTES};
use anyhow::{ensure, Context, Result};
use base64::{engine::general_purpose::STANDARD, Engine};
use quinn::Connection;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    collections::HashSet,
    time::{SystemTime, UNIX_EPOCH},
};

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
pub(crate) struct Path {
    pub(crate) nodes: Vec<String>,
    pub(crate) links: Vec<String>,
}

#[derive(Deserialize, Serialize)]
pub(crate) struct Signed<T> {
    pub(crate) intent: T,
    certificate: String,
    signature: String,
}

impl<T: Serialize> Signed<T> {
    pub(super) fn new(identity: &Identity, intent: T) -> Result<Self> {
        let signature = identity.sign_route(&serde_json::to_vec(&intent)?)?;
        Ok(Self {
            intent,
            certificate: STANDARD.encode(identity.certificate.as_ref()),
            signature: STANDARD.encode(signature),
        })
    }

    fn certificate_hash(&self) -> Result<String> {
        ensure!(
            self.certificate.len() <= MAX_CERTIFICATE_BYTES.div_ceil(3) * 4,
            "oversized Edge route certificate"
        );
        Ok(hex::encode(Sha256::digest(self.certificate.as_bytes())))
    }

    fn verify(&self) -> Result<()> {
        ensure!(
            Identity::verify_route(
                &STANDARD.decode(&self.certificate)?,
                &serde_json::to_vec(&self.intent)?,
                &STANDARD.decode(&self.signature)?,
            )?,
            "Edge route signature is invalid"
        );
        Ok(())
    }
}

impl Path {
    pub(crate) fn is_three_hop(&self) -> bool {
        self.links.len() == 3
    }

    pub(crate) fn new(
        origin: &str,
        via: &str,
        destination: &str,
        first: &str,
        second: &str,
    ) -> Self {
        Self {
            nodes: vec![origin.into(), via.into(), destination.into()],
            links: vec![first.into(), second.into()],
        }
    }
}

impl Path {
    fn position(&self, node: &str, peer: &str) -> Result<usize> {
        ensure!(
            (1..=3).contains(&self.links.len()) && self.nodes.len() == self.links.len() + 1,
            "invalid Edge route length"
        );
        ensure!(
            self.nodes.iter().collect::<HashSet<_>>().len() == self.nodes.len(),
            "Edge route repeats a node"
        );
        self.nodes
            .windows(2)
            .position(|pair| pair[0] == peer && pair[1] == node)
            .map(|previous| previous + 1)
            .context("Edge route does not match its incoming peer")
    }
}

impl Mesh {
    pub(crate) fn route_next<T: Serialize>(
        &self,
        peer: &str,
        connection: &Connection,
        path: &Path,
        signed: &Signed<T>,
        allow: impl Fn(&super::graph::Edge) -> bool,
    ) -> Result<Option<Connection>> {
        let position = path.position(&self.node_id, peer)?;
        let certificate_hash = signed.certificate_hash()?;
        let outbound = {
            let state = self.state.lock().expect("Edge mesh lock poisoned");
            ensure!(
                state.active() && state.graph.two_hop,
                "Edge forwarding is disabled"
            );
            let edges = state.graph.authorized_path(path)?;
            ensure!(
                edges.iter().copied().all(allow),
                "Edge route does not authorize this stream"
            );
            ensure!(
                edges[0].certificate(&path.nodes[0]) == certificate_hash,
                "Edge route certificate is not authorized"
            );
            let incoming = state
                .connection(peer)
                .context("Edge incoming connection is unavailable")?;
            ensure!(
                incoming.connection.stable_id() == connection.stable_id()
                    && incoming.connection_id == path.links[position - 1]
                    && incoming.backbone == edges[position - 1].backbone,
                "Edge route has a stale incoming connection"
            );
            if let Some(next) = path.nodes.get(position + 1) {
                let outgoing = state
                    .connection(next)
                    .context("Edge outgoing connection is unavailable")?;
                ensure!(
                    outgoing.connection_id == path.links[position]
                        && outgoing.backbone == edges[position].backbone,
                    "Edge route has a stale outgoing connection"
                );
                Some(outgoing.connection.clone())
            } else {
                None
            }
        };
        signed.verify()?;
        Ok(outbound)
    }
}

pub(crate) fn now_millis() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64
}
