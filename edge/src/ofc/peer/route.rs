use super::{
    check_end, identity::Identity, open_request, read_marker, read_part, serve_batch, write_part,
    Kind, Regional, Request, Source, MAX_CERTIFICATE_BYTES, PEER_BUDGET,
};
use anyhow::{ensure, Context, Result};
use base64::{engine::general_purpose::STANDARD, Engine};
use quinn::{Connection, SendStream};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    collections::HashSet,
    sync::Arc,
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::time::timeout;

#[derive(Clone, Deserialize, Serialize)]
pub(super) struct Path {
    pub(super) nodes: Vec<String>,
    pub(super) links: Vec<String>,
}

#[derive(Deserialize)]
pub(super) struct Envelope {
    routed: Signed<Intent<Path, Request>>,
}

#[derive(Deserialize, Serialize)]
struct Signed<T> {
    intent: T,
    certificate: String,
    signature: String,
}

#[derive(Deserialize, Serialize)]
struct Intent<P, B> {
    purpose: Purpose,
    path: P,
    batch: B,
    expires_ms: u64,
}

#[derive(Clone, Copy, Deserialize, Serialize)]
enum Purpose {
    #[serde(rename = "openflare-ofc-batch-route-v1")]
    Batch,
    #[serde(rename = "openflare-ofc-batch-route-v2")]
    MultiHop,
}

#[derive(Serialize)]
struct Outgoing<T> {
    routed: Signed<T>,
}

impl Path {
    pub(super) fn is_three_hop(&self) -> bool {
        self.links.len() == 3
    }

    pub(super) fn new(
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

    pub(super) fn encode(
        &self,
        identity: &Identity,
        batch: &Request,
        budget: Duration,
    ) -> Result<Vec<u8>> {
        let intent = Intent {
            purpose: if self.links.len() == 2 {
                Purpose::Batch
            } else {
                Purpose::MultiHop
            },
            path: self,
            batch,
            expires_ms: now_millis() + budget.as_millis() as u64,
        };
        let signature = identity.sign_route(&serde_json::to_vec(&intent)?)?;
        Ok(serde_json::to_vec(&Outgoing {
            routed: Signed {
                intent,
                certificate: STANDARD.encode(identity.certificate.as_ref()),
                signature: STANDARD.encode(signature),
            },
        })?)
    }
}

impl Path {
    fn position(&self, purpose: Purpose, node: &str, peer: &str) -> Result<usize> {
        let hops = match purpose {
            Purpose::Batch => 2,
            Purpose::MultiHop => 3,
        };
        ensure!(
            self.nodes.len() == hops + 1 && self.links.len() == hops,
            "invalid OFC route length"
        );
        ensure!(
            self.nodes.iter().collect::<HashSet<_>>().len() == self.nodes.len(),
            "OFC route repeats a node"
        );
        self.nodes
            .windows(2)
            .position(|pair| pair[0] == peer && pair[1] == node)
            .map(|previous| previous + 1)
            .context("OFC route does not match its incoming peer")
    }
}

impl Regional {
    pub(super) async fn serve_route(
        &self,
        peer: &str,
        connection: &Connection,
        source: Arc<dyn Source>,
        mut send: SendStream,
        message: &[u8],
        envelope: Envelope,
    ) -> Result<()> {
        let signed = envelope.routed;
        let intent = signed.intent;
        let request = intent.batch;
        let path = intent.path;
        request.validate()?;
        ensure!(
            request.object.kind == Kind::Data && !request.join_origin,
            "OFC routes only carry body blocks"
        );
        let position = path.position(intent.purpose, &self.node_id, peer)?;
        let origin = path.nodes[0].as_str();
        let destination = path.nodes.last().expect("validated OFC path").as_str();
        let remaining = Duration::from_millis(intent.expires_ms.saturating_sub(now_millis()));
        ensure!(
            !remaining.is_zero() && remaining <= PEER_BUDGET + Duration::from_millis(20),
            "OFC route deadline is outside the acceptable clock window"
        );
        ensure!(
            signed.certificate.len() <= MAX_CERTIFICATE_BYTES.div_ceil(3) * 4,
            "oversized OFC route certificate"
        );
        let certificate_hash = hex::encode(Sha256::digest(signed.certificate.as_bytes()));
        let outbound = {
            let state = self.state.lock().expect("OFC regional state lock poisoned");
            ensure!(
                state.active() && state.graph.two_hop,
                "OFC forwarding is disabled"
            );
            let edges = state.graph.authorized_path(&path)?;
            ensure!(
                edges[0].certificate(origin) == certificate_hash,
                "OFC route certificate is not authorized"
            );
            let incoming = state
                .connection(peer)
                .context("OFC incoming connection is unavailable")?;
            ensure!(
                incoming.connection.stable_id() == connection.stable_id()
                    && incoming.connection_id == path.links[position - 1]
                    && incoming.backbone == edges[position - 1].backbone,
                "OFC route has a stale incoming connection"
            );
            if let Some(next) = path.nodes.get(position + 1) {
                let outgoing = state
                    .connection(next)
                    .context("OFC outgoing connection is unavailable")?;
                ensure!(
                    outgoing.connection_id == path.links[position]
                        && outgoing.backbone == edges[position].backbone,
                    "OFC route has a stale outgoing connection"
                );
                Some(outgoing.connection.clone())
            } else {
                None
            }
        };
        ensure!(
            Identity::verify_route(
                &STANDARD.decode(signed.certificate)?,
                &serde_json::to_vec(&Intent {
                    purpose: intent.purpose,
                    path: &path,
                    batch: &request,
                    expires_ms: intent.expires_ms,
                })?,
                &STANDARD.decode(signed.signature)?,
            )?,
            "OFC route signature is invalid"
        );
        let budget =
            Duration::from_millis(intent.expires_ms.saturating_sub(now_millis())).min(PEER_BUDGET);
        let canceled = send.stopped();
        let transfer = async {
            let Some(outbound) = outbound else {
                return serve_batch(source, send, request, false).await;
            };
            let _permit = self
                .forwards
                .try_acquire()
                .context("OFC forwarding capacity exhausted")?;
            let mut receive = open_request(&outbound, message).await?;
            for part in &request.parts {
                let marker = read_marker(&mut receive).await?;
                let data = read_part(&mut receive, part, marker).await?;
                write_part(&mut send, data).await?;
            }
            check_end(&mut receive).await?;
            send.finish()?;
            tracing::debug!(origin, via = %self.node_id, destination, "OFC routed batch forwarded");
            Ok(())
        };
        tokio::select! {
            result = timeout(budget, transfer) => result?,
            _ = canceled => Ok(()),
        }
    }
}

fn now_millis() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64
}
