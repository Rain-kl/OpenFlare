use super::{
    check_end, open_request, read_marker, read_part, serve_batch, write_part, Kind, RegionalCache,
    Request, Source, PEER_BUDGET,
};
use crate::mesh::{
    route::{now_millis, Path, Signed},
    Mesh,
};
use anyhow::{ensure, Context, Result};
use quinn::{Connection, SendStream};
use serde::{Deserialize, Serialize};
use std::{sync::Arc, time::Duration};
use tokio::time::timeout;

#[derive(Deserialize)]
pub(super) struct Envelope {
    routed: Signed<Intent<Path, Request>>,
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

pub(super) fn encode(
    mesh: &Mesh,
    path: &Path,
    batch: &Request,
    budget: Duration,
) -> Result<Vec<u8>> {
    let intent = Intent {
        purpose: if path.links.len() == 2 {
            Purpose::Batch
        } else {
            Purpose::MultiHop
        },
        path,
        batch,
        expires_ms: now_millis() + budget.as_millis() as u64,
    };
    Ok(serde_json::to_vec(&Outgoing {
        routed: mesh.sign(intent)?,
    })?)
}

impl RegionalCache {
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
        let intent = &signed.intent;
        let request = &intent.batch;
        let path = &intent.path;
        request.validate()?;
        ensure!(
            request.object.kind == Kind::Data && !request.join_origin,
            "OFC routes only carry body blocks"
        );
        let hops = match intent.purpose {
            Purpose::Batch => 2,
            Purpose::MultiHop => 3,
        };
        ensure!(path.links.len() == hops, "invalid OFC batch route length");
        let remaining = Duration::from_millis(intent.expires_ms.saturating_sub(now_millis()));
        ensure!(
            !remaining.is_zero() && remaining <= PEER_BUDGET + Duration::from_millis(20),
            "OFC route deadline is outside the acceptable clock window"
        );
        let outbound = self
            .mesh
            .route_next(peer, connection, path, &signed, |_| true)?;
        let intent = signed.intent;
        let path = intent.path;
        let request = intent.batch;
        let origin = path.nodes[0].as_str();
        let destination = path.nodes.last().expect("validated OFC path").as_str();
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
            tracing::debug!(origin, via = %self.mesh.node_id(), destination, "OFC routed batch forwarded");
            Ok(())
        };
        tokio::select! {
            result = timeout(budget, transfer) => result?,
            _ = canceled => Ok(()),
        }
    }
}
