use super::{open_request, RegionalCache};
use crate::ofc::{BlockRef, Cache};
use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use quinn::{RecvStream, SendStream};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{collections::HashMap, sync::Arc, time::Duration};
use tokio::time::timeout;

pub(crate) const MAX_BODY: usize = 256 << 10;
pub(crate) const MAX_HEADER: usize = 8 << 10;
pub(crate) const LEASE: Duration = super::DIRECTORY_LEASE;
pub(crate) const BUDGET: Duration = Duration::from_millis(50);
const BODY_TIMEOUT: Duration = Duration::from_secs(2);
const FRAME_BYTES: usize = 8 << 10;
const STREAM_FLAG: u32 = 1 << 31;
const SESSION_FENCED_FLAG: u32 = 1 << 30;
pub(crate) const VARY_NAMES: [&str; 3] = ["accept", "accept-encoding", "accept-language"];
pub(crate) type VariantHeaders = [Vec<u8>; VARY_NAMES.len()];
pub(crate) type ResourceId = [u8; 16];
pub(crate) type WriteVersion = [u8; 16];
pub(crate) const INVALIDATION_HOPS: u8 = 8;
const INVALIDATION_BUDGET: Duration = Duration::from_millis(300);

#[derive(Clone, Debug, Deserialize, PartialEq, Eq)]
pub(crate) struct Directory {
    pub(crate) group: String,
    pub(crate) routes: Vec<u64>,
    pub(crate) generation: u64,
}

impl Directory {
    pub(crate) fn valid(&self) -> bool {
        self.generation != 0
            && (1..=64).contains(&self.group.len())
            && (1..=128).contains(&self.routes.len())
            && self.routes[0] != 0
            && self.routes.windows(2).all(|pair| pair[0] < pair[1])
    }
}

#[derive(Clone, Deserialize, Serialize)]
pub(crate) struct Key {
    pub(crate) route: u64,
    pub(crate) scope: [u8; 32],
    pub(crate) primary: [u8; 16],
    pub(crate) variance: Option<[u8; 16]>,
    #[serde(default)]
    pub(crate) write_version: WriteVersion,
}

#[derive(Clone, Deserialize, Serialize)]
pub(crate) struct Invalidation {
    pub(crate) scope: [u8; 32],
    pub(crate) route: u64,
    pub(crate) resource: ResourceId,
    pub(crate) version: WriteVersion,
    pub(crate) remaining_hops: u8,
}

#[derive(Deserialize, Serialize)]
pub(super) struct InvalidateRequest {
    pub(super) http_invalidate: Invalidation,
}

#[derive(Deserialize, Serialize)]
pub(super) struct Request {
    http_cache: Key,
    // Older peers ignore this optional field and reply with their original framing.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    variant: Option<VariantHeaders>,
    #[serde(default)]
    session_fenced: bool,
}

pub(crate) struct Export {
    pub(crate) metadata: Arc<[u8]>,
    pub(crate) length: usize,
    pub(crate) cache: Arc<Cache>,
    pub(crate) blocks: Vec<BlockRef>,
}

pub(crate) struct Response {
    pub(crate) metadata: Vec<u8>,
    pub(crate) length: usize,
    pub(crate) streamed: bool,
    pub(crate) first: Option<Bytes>,
    stream: RecvStream,
    remaining: usize,
}

impl Response {
    pub(crate) fn complete(&self) -> bool {
        self.remaining == 0 && self.first.is_none()
    }

    pub(crate) async fn read_body(&mut self) -> Result<Option<Bytes>> {
        if let Some(first) = self.first.take() {
            return Ok(Some(first));
        }
        if self.complete() {
            return Ok(None);
        }
        Ok(Some(timeout(BODY_TIMEOUT, self.read_frame()).await??))
    }

    async fn read_frame(&mut self) -> Result<Bytes> {
        let size = self.remaining.min(FRAME_BYTES);
        let bytes = read_verified(&mut self.stream, size).await?;
        if self.remaining == size {
            ensure_eof(&mut self.stream).await?;
        }
        self.remaining -= size;
        Ok(bytes)
    }
}

pub(crate) trait Source: Send + Sync {
    fn fresh_http(&self, key: Key, variant: Option<&VariantHeaders>) -> Option<Export>;
    fn set_http_directory(&self, directory: Option<Directory>);
    fn set_http_routes(&self, routes: Option<Arc<HashMap<u64, String>>>);
    fn invalidate_http(&self, invalidation: &Invalidation) -> Option<bool>;
}

pub(super) async fn serve(
    request: Request,
    source: Option<&dyn Source>,
    mut send: SendStream,
) -> Result<()> {
    let streamed = request.variant.is_some();
    let export =
        source.and_then(|source| source.fresh_http(request.http_cache, request.variant.as_ref()));
    timeout(if streamed { BODY_TIMEOUT } else { BUDGET }, async {
        let Some(export) = export else {
            send.write_all(&0u32.to_be_bytes()).await?;
            send.finish()?;
            return Ok(());
        };
        ensure!(
            (1..=MAX_HEADER).contains(&export.metadata.len()) && export.length <= MAX_BODY,
            "invalid OFC HTTP cache response size"
        );
        let mut header = export.metadata.len() as u32;
        if streamed {
            header |= STREAM_FLAG;
        }
        if request.session_fenced {
            header |= SESSION_FENCED_FLAG;
        }
        send.write_all(&header.to_be_bytes()).await?;
        send.write_all(&(export.length as u32).to_be_bytes())
            .await?;
        if streamed {
            send.write_all(&export.metadata).await?;
            for block in &export.blocks {
                let bytes = block
                    .read(&export.cache)
                    .await
                    .context("OFC HTTP cache block is unreadable")?;
                for chunk in bytes.chunks(FRAME_BYTES) {
                    send.write_all(&Sha256::digest(chunk)).await?;
                    send.write_all(chunk).await?;
                }
            }
        } else {
            let mut body = Vec::with_capacity(export.length);
            for block in &export.blocks {
                let bytes = block
                    .read(&export.cache)
                    .await
                    .context("OFC HTTP cache block is unreadable")?;
                body.extend_from_slice(&bytes);
            }
            send.write_all(&Sha256::digest(&body)).await?;
            send.write_all(&export.metadata).await?;
            send.write_all(&body).await?;
        }
        send.finish()?;
        Ok(())
    })
    .await?
}

async fn read_verified(stream: &mut RecvStream, length: usize) -> Result<Bytes> {
    let mut digest = [0; 32];
    stream.read_exact(&mut digest).await?;
    let mut bytes = vec![0; length];
    stream.read_exact(&mut bytes).await?;
    ensure!(
        Sha256::digest(&bytes)[..] == digest,
        "invalid OFC HTTP cache digest"
    );
    Ok(bytes.into())
}

async fn ensure_eof(stream: &mut RecvStream) -> Result<()> {
    ensure!(
        stream.read(&mut [0]).await?.is_none(),
        "unexpected OFC HTTP cache data"
    );
    Ok(())
}

impl RegionalCache {
    pub(crate) fn http_sessions(&self) -> Option<(u64, u64)> {
        self.mesh.topology(crate::mesh::Topology::regional_sessions)
    }

    pub(crate) async fn notify_http_write(&self, invalidation: Invalidation, sender: Option<&str>) {
        if invalidation.remaining_hops == 0 {
            return;
        }
        let connections = self
            .mesh
            .topology(|topology| {
                topology
                    .peers()
                    .filter(|(id, peer)| !peer.backbone && sender != Some(id.as_str()))
                    .map(|(id, peer)| (id.clone(), peer.connection.clone()))
                    .collect::<Vec<_>>()
            })
            .unwrap_or_default();
        let mut message = invalidation;
        message.remaining_hops -= 1;
        let Ok(message) = serde_json::to_vec(&InvalidateRequest {
            http_invalidate: message,
        }) else {
            return;
        };
        let message: Arc<[u8]> = message.into();
        let mut deliveries = tokio::task::JoinSet::new();
        for (node, connection) in connections {
            let message = message.clone();
            deliveries.spawn(async move {
                let result = timeout(INVALIDATION_BUDGET, async {
                    let mut response = open_request(&connection, &message).await?;
                    let mut ack = [0];
                    response.read_exact(&mut ack).await?;
                    ensure!(ack == [1], "OFC HTTP invalidation was rejected");
                    Ok::<_, anyhow::Error>(())
                })
                .await;
                if !matches!(result, Ok(Ok(()))) {
                    tracing::debug!(%node, "OFC HTTP invalidation was not confirmed");
                }
            });
        }
        while let Some(result) = deliveries.join_next().await {
            if let Err(error) = result {
                tracing::debug!(%error, "OFC HTTP invalidation delivery failed");
            }
        }
    }

    pub(crate) async fn fetch_http(
        &self,
        key: Key,
        variant: VariantHeaders,
        budget: Duration,
    ) -> Option<Response> {
        let peer = self
            .mesh
            .topology(|topology| {
                topology
                    .peers()
                    .map(|(_, peer)| peer)
                    .filter(|peer| !peer.backbone && peer.connection.rtt() < BUDGET / 2)
                    .min_by_key(|peer| peer.connection.rtt())
                    .map(|peer| peer.connection.clone())
            })
            .flatten()?;
        let response = timeout(budget, async {
            let message = serde_json::to_vec(&Request {
                http_cache: key,
                variant: Some(variant),
                session_fenced: true,
            })?;
            let mut stream = open_request(&peer, &message).await?;
            let mut len = [0; 4];
            stream.read_exact(&mut len).await?;
            let header = u32::from_be_bytes(len);
            if header == 0 || header & SESSION_FENCED_FLAG == 0 {
                return Ok(None);
            }
            let streamed = header & STREAM_FLAG != 0;
            let header = (header & !(STREAM_FLAG | SESSION_FENCED_FLAG)) as usize;
            stream.read_exact(&mut len).await?;
            let length = u32::from_be_bytes(len) as usize;
            ensure!(
                (1..=MAX_HEADER).contains(&header) && length <= MAX_BODY,
                "oversized OFC HTTP cache reply"
            );
            let mut legacy_digest = [0; 32];
            if !streamed {
                stream.read_exact(&mut legacy_digest).await?;
            }
            let mut metadata = vec![0; header];
            stream.read_exact(&mut metadata).await?;
            let mut response = Response {
                metadata,
                length,
                streamed,
                first: None,
                stream,
                remaining: length,
            };
            if streamed && length != 0 {
                response.first = Some(response.read_frame().await?);
            } else {
                if !streamed {
                    let mut bytes = vec![0; length];
                    response.stream.read_exact(&mut bytes).await?;
                    ensure!(
                        Sha256::digest(&bytes)[..] == legacy_digest,
                        "invalid OFC HTTP cache digest"
                    );
                    response.first = (!bytes.is_empty()).then(|| bytes.into());
                    response.remaining = 0;
                }
                ensure_eof(&mut response.stream).await?;
            }
            Ok::<_, anyhow::Error>(Some(response))
        })
        .await;
        match response
            .context("OFC HTTP cache read exceeded its budget")
            .and_then(|result| result)
        {
            Ok(result) => result,
            Err(error) => {
                tracing::debug!(%error, "OFC HTTP cache read failed");
                None
            }
        }
    }
}
