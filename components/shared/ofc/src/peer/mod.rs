pub mod fill;

use anyhow::{Result, ensure};
use async_trait::async_trait;
use bytes::{BufMut, Bytes, BytesMut};
use openflare_mesh::{
    Capability, ChannelKind, Mesh, MeshError, RouteFilter, RpcHandler, RpcRequest, RpcResponse,
};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    sync::{Arc, OnceLock},
    time::Duration,
};
use tokio::{
    sync::{Semaphore, mpsc},
    time::timeout,
};

const MAX_PARTS: usize = 4;
const MAX_REQUEST: usize = 8192;
const PEER_BUDGET: Duration = Duration::from_millis(75);
const SERVER_BUDGET: Duration = Duration::from_millis(300);
pub const ORIGIN_JOIN_BUDGET: Duration = Duration::from_millis(25);
pub const OFC_SERVICE: &str = "ofc.v1";
const METHOD_BATCH_READ: &str = "batch_read";
const METHOD_FILL: &str = "fill";

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Kind {
    Index,
    Data,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub struct Object {
    pub project: u64,
    pub deployment: u64,
    pub artifact: [u8; 32],
    pub kind: Kind,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, Serialize, Deserialize)]
pub struct Part {
    pub position: u64,
    pub length: u32,
    pub digest: [u8; 32],
}

#[derive(Serialize, Deserialize)]
struct Request {
    object: Object,
    parts: Vec<Part>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    join_origin: bool,
}

impl Request {
    fn validate(&self) -> Result<()> {
        ensure!(
            self.object.project > 0 && self.object.deployment > 0,
            "invalid OFC object"
        );
        let max_size = match self.object.kind {
            Kind::Index => {
                ensure!(self.parts.len() == 1, "invalid OFC index request");
                1 << 20
            }
            Kind::Data => super::BLOCK_SIZE,
        };
        ensure!(
            (1..=MAX_PARTS).contains(&self.parts.len())
                && self.parts.iter().all(|part| {
                    (1..=max_size as u32).contains(&part.length) && part.position < u64::MAX
                })
                && self
                    .parts
                    .windows(2)
                    .all(|parts| parts[0].position < parts[1].position),
            "invalid OFC batch"
        );
        Ok(())
    }
}

#[async_trait]
pub trait Source: Send + Sync + 'static {
    async fn read_local(
        &self,
        object: Object,
        parts: &[Part],
        join_origin: bool,
        output: mpsc::Sender<Option<Bytes>>,
    );
    async fn fill_missing(
        &self,
        object: Object,
        parts: &[Part],
        output: mpsc::Sender<Option<Bytes>>,
    );
}

pub type CachePeers = Arc<OnceLock<Arc<RegionalCache>>>;

/// Distributed L2/L3 Regional Cache client/server over `openflare-mesh` gRPC RPC (`<20ms` 1-hop).
pub struct RegionalCache {
    mesh: Arc<Mesh>,
    source: Arc<dyn Source>,
    fills: Semaphore,
    origin_joins: Semaphore,
    enabled: Option<Arc<dyn Fn() -> bool + Send + Sync>>,
}

impl RegionalCache {
    pub fn new(mesh: Arc<Mesh>, source: Arc<dyn Source>) -> Self {
        Self {
            mesh,
            source,
            fills: Semaphore::new(4),
            origin_joins: Semaphore::new(4),
            enabled: None,
        }
    }

    pub fn with_enabled_check(mut self, check: Arc<dyn Fn() -> bool + Send + Sync>) -> Self {
        self.enabled = Some(check);
        self
    }

    fn is_enabled(&self) -> bool {
        self.enabled.as_ref().is_none_or(|check| check())
    }

    /// Queries `<20ms` 1-hop neighbors ordered by HRW affinity, invoking `on_part(index, bytes)`
    /// for every SHA-256 verified hit until `required` initial parts or all `parts` are resolved.
    pub async fn fetch(
        &self,
        object: Object,
        parts: &[Part],
        required: usize,
        mut on_part: impl FnMut(usize, Bytes),
    ) {
        if !self.is_enabled() || parts.is_empty() || required == 0 || !self.mesh.is_active() {
            return;
        }
        let routes = match self.mesh.select_routes(&RouteFilter {
            channel: ChannelKind::CacheRpc,
            targets: None,
            max_rtt: Some(Duration::from_millis(20)),
            max_hops: 1,
            required_capability: Some(Capability::Cache),
        }) {
            Ok(routes) => routes,
            Err(_) => return,
        };

        let targets = fill::select_targets(self.mesh.node_id(), object, &routes);
        let mut resolved = vec![false; parts.len()];
        let mut resolved_count = 0usize;

        for (candidate, allow_fill) in targets {
            let pending_indices: Vec<usize> = resolved
                .iter()
                .enumerate()
                .filter_map(|(i, done)| (!done).then_some(i))
                .collect();
            if pending_indices.is_empty() || resolved_count >= required.min(parts.len()) {
                break;
            }
            let pending_parts: Vec<Part> = pending_indices.iter().map(|&i| parts[i]).collect();
            let req = Request {
                object,
                parts: pending_parts.clone(),
                join_origin: !allow_fill && object.kind == Kind::Data,
            };
            if req.validate().is_err() {
                break;
            }
            let Ok(payload) = serde_json::to_vec(&req) else {
                break;
            };
            let (method, op_budget) = if allow_fill {
                (METHOD_FILL, fill::FILL_ATTEMPT_BUDGET)
            } else {
                (METHOD_BATCH_READ, PEER_BUDGET)
            };
            let resp = match self
                .mesh
                .invoke_rpc(
                    &candidate,
                    ChannelKind::CacheRpc,
                    RpcRequest {
                        service: OFC_SERVICE.to_owned(),
                        method: method.to_owned(),
                        payload: Bytes::from(payload),
                        metadata: Default::default(),
                    },
                    op_budget,
                )
                .await
            {
                Ok(resp) => resp,
                Err(error) => {
                    tracing::debug!(peer = %candidate.destination, %error, "OFC peer RPC failed");
                    continue;
                }
            };
            match decode_parts(&resp.payload, &pending_parts) {
                Ok(decoded) => {
                    for (slot, data) in decoded.into_iter().enumerate() {
                        if let Some(bytes) = data {
                            let original_idx = pending_indices[slot];
                            if !resolved[original_idx] {
                                resolved[original_idx] = true;
                                resolved_count += 1;
                                on_part(original_idx, bytes);
                            }
                        }
                    }
                }
                Err(error) => {
                    tracing::warn!(peer = %candidate.destination, %error, "invalid OFC peer response");
                }
            }
        }
    }
}

#[async_trait]
impl RpcHandler for RegionalCache {
    async fn handle_rpc(
        &self,
        _peer_id: &str,
        request: RpcRequest,
    ) -> Result<RpcResponse, MeshError> {
        if request.service != OFC_SERVICE {
            return Err(MeshError::Unsupported(format!(
                "unknown service {}",
                request.service
            )));
        }
        if !self.is_enabled() {
            return Err(MeshError::Unsupported("distributed cache disabled".into()));
        }
        if request.payload.len() > MAX_REQUEST {
            return Err(MeshError::InvalidRoute("OFC RPC payload too large".into()));
        }
        let mut req: Request = serde_json::from_slice(&request.payload)
            .map_err(|err| MeshError::InvalidRoute(err.to_string()))?;
        req.validate()
            .map_err(|err| MeshError::InvalidRoute(err.to_string()))?;

        let (fill, budget, _fill_permit, _join_permit) = match request.method.as_str() {
            METHOD_FILL => {
                if req.object.kind != Kind::Data || req.join_origin {
                    return Err(MeshError::InvalidRoute(
                        "OFC fill only supports Kind::Data without join_origin".into(),
                    ));
                }
                let permit = self
                    .fills
                    .try_acquire()
                    .map_err(|_| MeshError::CapacityExhausted("OFC fill capacity exhausted".into()))?;
                (true, fill::FILL_SERVER_BUDGET, Some(permit), None)
            }
            METHOD_BATCH_READ => {
                let joining = req
                    .join_origin
                    .then(|| self.origin_joins.try_acquire().ok())
                    .flatten();
                req.join_origin = joining.is_some();
                (false, SERVER_BUDGET, None, joining)
            }
            other => {
                return Err(MeshError::Unsupported(format!(
                    "unknown OFC method {other}"
                )));
            }
        };

        let parts = req.parts.clone();
        let (output, mut blocks) = mpsc::channel(parts.len().max(1));
        let source = self.source.clone();
        let fut = async move {
            let read_fut = async {
                if fill {
                    source.fill_missing(req.object, &req.parts, output).await;
                } else {
                    source
                        .read_local(req.object, &req.parts, req.join_origin, output)
                        .await;
                }
            };
            let collect_fut = async {
                let mut collected = Vec::with_capacity(parts.len());
                for part in &parts {
                    let bytes = blocks
                        .recv()
                        .await
                        .flatten()
                        .filter(|data| data.len() == part.length as usize);
                    collected.push(bytes);
                }
                collected
            };
            let (_, collected) = tokio::join!(read_fut, collect_fut);
            encode_parts(&collected)
        };
        let payload = timeout(budget, fut).await.map_err(|_| MeshError::Timeout)?;
        Ok(RpcResponse {
            payload,
            metadata: Default::default(),
        })
    }
}

fn encode_parts(parts: &[Option<Bytes>]) -> Bytes {
    let total_bytes: usize = parts
        .iter()
        .map(|entry| entry.as_ref().map_or(1, |b| 5 + b.len()))
        .sum();
    let mut out = BytesMut::with_capacity(total_bytes);
    for entry in parts {
        match entry {
            Some(bytes) => {
                out.put_u8(1);
                out.put_u32(bytes.len() as u32);
                out.put_slice(bytes);
            }
            None => out.put_u8(0),
        }
    }
    out.freeze()
}

fn decode_parts(mut buf: &[u8], expected: &[Part]) -> Result<Vec<Option<Bytes>>> {
    let mut out = Vec::with_capacity(expected.len());
    for part in expected {
        ensure!(!buf.is_empty(), "truncated OFC part marker");
        let marker = buf[0];
        buf = &buf[1..];
        ensure!(marker <= 1, "invalid OFC part marker");
        if marker == 0 {
            out.push(None);
            continue;
        }
        ensure!(buf.len() >= 4, "truncated OFC part length");
        let len = u32::from_be_bytes([buf[0], buf[1], buf[2], buf[3]]) as usize;
        buf = &buf[4..];
        ensure!(
            len == part.length as usize && buf.len() >= len,
            "OFC part length mismatch"
        );
        let data = &buf[..len];
        buf = &buf[len..];
        let digest: [u8; 32] = Sha256::digest(data).into();
        ensure!(digest == part.digest, "OFC peer digest mismatch");
        out.push(Some(Bytes::copy_from_slice(data)));
    }
    ensure!(buf.is_empty(), "trailing bytes in OFC peer response");
    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn encodes_decodes_and_verifies_part_digests() {
        let data_a = Bytes::from_static(b"alpha-block");
        let digest_a: [u8; 32] = Sha256::digest(&data_a).into();
        let data_b = Bytes::from_static(b"gamma-block");
        let digest_b: [u8; 32] = Sha256::digest(&data_b).into();

        let encoded = encode_parts(&[Some(data_a.clone()), None, Some(data_b.clone())]);
        let parts = vec![
            Part {
                position: 0,
                length: data_a.len() as u32,
                digest: digest_a,
            },
            Part {
                position: 1,
                length: 4,
                digest: [0; 32],
            },
            Part {
                position: 2,
                length: data_b.len() as u32,
                digest: digest_b,
            },
        ];
        let decoded = decode_parts(&encoded, &parts).unwrap();
        assert_eq!(decoded[0].as_ref(), Some(&data_a));
        assert!(decoded[1].is_none());
        assert_eq!(decoded[2].as_ref(), Some(&data_b));

        let mut bad_parts = parts;
        bad_parts[0].digest[0] ^= 0xff;
        assert!(decode_parts(&encoded, &bad_parts).is_err());
    }
}
