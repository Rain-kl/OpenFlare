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
    sync::Semaphore,
    time::{Instant, timeout, timeout_at},
};

const MAX_PARTS: usize = 4;
const MAX_REQUEST: usize = 8192;
const PEER_BUDGET: Duration = Duration::from_millis(75);
const SERVER_BUDGET: Duration = Duration::from_millis(300);
pub const ORIGIN_JOIN_BUDGET: Duration = Duration::from_millis(25);
pub const OFC_SERVICE: &str = "ofc.v1";
const METHOD_BATCH_READ: &str = "batch_read";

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
    /// One initially empty slot per part, in request order. Leave misses untouched.
    async fn read_local(
        &self,
        object: Object,
        parts: &[Part],
        join_origin: bool,
        output: &mut [Option<Bytes>],
    );
}

pub type CachePeers = Arc<OnceLock<Arc<RegionalCache>>>;

/// Distributed L2/L3 Regional Cache client/server over `openflare-mesh` gRPC RPC (`<20ms` 1-hop).
pub struct RegionalCache {
    mesh: Arc<Mesh>,
    source: Arc<dyn Source>,
    origin_joins: Semaphore,
    enabled: Option<Arc<dyn Fn() -> bool + Send + Sync>>,
}

impl RegionalCache {
    pub fn new(mesh: Arc<Mesh>, source: Arc<dyn Source>) -> Self {
        Self {
            mesh,
            source,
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
        // Both candidates share one read deadline; invoke_rpc otherwise grants each a
        // fresh operation budget plus RTT headroom. Preserve hits already delivered.
        let deadline = Instant::now() + PEER_BUDGET;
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

        let targets = fill::select_targets(object, routes);
        let mut resolved = vec![false; parts.len()];
        let required_count = required.min(parts.len());

        for candidate in targets.into_iter().flatten() {
            if Instant::now() >= deadline {
                break;
            }
            let pending_indices: Vec<usize> = resolved
                .iter()
                .enumerate()
                .filter_map(|(i, done)| (!done).then_some(i))
                .collect();
            if pending_indices.is_empty()
                || resolved[..required_count].iter().all(|&done| done)
            {
                break;
            }
            let req = Request {
                object,
                parts: pending_indices.iter().map(|&i| parts[i]).collect(),
                join_origin: object.kind == Kind::Data,
            };
            if req.validate().is_err() {
                break;
            }
            let Ok(payload) = serde_json::to_vec(&req) else {
                break;
            };
            let rpc = self.mesh.invoke_rpc(
                &candidate,
                ChannelKind::CacheRpc,
                RpcRequest {
                    service: OFC_SERVICE.to_owned(),
                    method: METHOD_BATCH_READ.to_owned(),
                    payload: Bytes::from(payload),
                    metadata: Default::default(),
                },
                deadline.saturating_duration_since(Instant::now()),
            );
            let resp = match timeout_at(deadline, rpc).await {
                Err(_) => break,
                Ok(Ok(resp)) => resp,
                Ok(Err(error)) => {
                    tracing::debug!(peer = %candidate.destination, %error, "OFC peer RPC failed");
                    continue;
                }
            };
            match decode_parts(resp.payload, &req.parts) {
                Ok(decoded) => {
                    for (slot, data) in decoded.into_iter().enumerate() {
                        if let Some(bytes) = data {
                            let original_idx = pending_indices[slot];
                            if !resolved[original_idx] {
                                resolved[original_idx] = true;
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
        if request.method != METHOD_BATCH_READ {
            return Err(MeshError::Unsupported(format!(
                "unknown OFC method {}",
                request.method
            )));
        }
        if request.payload.len() > MAX_REQUEST {
            return Err(MeshError::InvalidRoute("OFC RPC payload too large".into()));
        }
        let req: Request = serde_json::from_slice(&request.payload)
            .map_err(|err| MeshError::InvalidRoute(err.to_string()))?;
        req.validate()
            .map_err(|err| MeshError::InvalidRoute(err.to_string()))?;

        let join_permit = req
            .join_origin
            .then(|| self.origin_joins.try_acquire().ok())
            .flatten();
        let payload = timeout(SERVER_BUDGET, async {
            let mut slots = [const { None }; MAX_PARTS];
            let slots = &mut slots[..req.parts.len()];
            self.source
                .read_local(req.object, &req.parts, join_permit.is_some(), slots)
                .await;
            for (slot, part) in slots.iter_mut().zip(&req.parts) {
                *slot = slot.take().filter(|data| data.len() == part.length as usize);
            }
            encode_parts(slots)
        })
        .await
        .map_err(|_| MeshError::Timeout)?;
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

// Drop our frame reference before publishing blocks. Each hit may outlive its siblings.
fn decode_parts(payload: Bytes, expected: &[Part]) -> Result<Vec<Option<Bytes>>> {
    let mut buf = payload.as_ref();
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
        let frame: Arc<[u8]> = Arc::from(encoded.as_ref());
        let owner = Arc::downgrade(&frame);
        let decoded = decode_parts(Bytes::from_owner(frame), &parts).unwrap();
        assert!(owner.upgrade().is_none());
        assert_eq!(decoded[0].as_ref(), Some(&data_a));
        assert!(decoded[1].is_none());
        assert_eq!(decoded[2].as_ref(), Some(&data_b));

        let mut bad_parts = parts;
        bad_parts[0].digest[0] ^= 0xff;
        assert!(decode_parts(encoded, &bad_parts).is_err());
    }

    #[tokio::test]
    async fn fetch_continues_to_backup_peer_when_only_prefetch_block_hits_first_peer() {
        exercise_two_peer_read(Duration::ZERO, true).await;
    }

    #[tokio::test]
    async fn slow_backup_does_not_renew_the_shared_peer_read_budget() {
        // Both peer reads individually fit the 75 ms window. Together they do not.
        exercise_two_peer_read(Duration::from_millis(45), false).await;
    }

    async fn exercise_two_peer_read(delay: Duration, expect_required: bool) {
        use openflare_mesh::{peer_entry_for_test, MeshConfig, NoopRelayHandler, RpcRouter, TransportKind};
        use std::collections::HashMap;
        use std::sync::Mutex;

        struct MapSource {
            delay: Duration,
            blocks: HashMap<u64, Bytes>,
            calls: Mutex<Vec<Vec<u64>>>,
        }

        #[async_trait]
        impl Source for MapSource {
            async fn read_local(
                &self,
                _object: Object,
                parts: &[Part],
                _join_origin: bool,
                output: &mut [Option<Bytes>],
            ) {
                self.calls
                    .lock()
                    .unwrap()
                    .push(parts.iter().map(|p| p.position).collect());
                if !self.delay.is_zero() {
                    tokio::time::sleep(self.delay).await;
                }
                for (part, slot) in parts.iter().zip(output) {
                    if let Some(bytes) = self.blocks.get(&part.position) {
                        *slot = Some(bytes.clone());
                    }
                }
            }
        }

        let cfg = MeshConfig {
            cache_transport: TransportKind::Grpc,
            compute_transport: TransportKind::Quic,
            tunnel_transport: TransportKind::Quic,
            bind_grpc: true,
            bind_quic: false,
        };
        let req_mesh = Mesh::bind("node-req", 0, cfg.clone()).unwrap();
        let peer_a_mesh = Mesh::bind("node-a", 0, cfg.clone()).unwrap();
        let peer_b_mesh = Mesh::bind("node-b", 0, cfg).unwrap();

        let b0 = Bytes::from_static(b"required-block-0");
        let b1 = Bytes::from_static(b"prefetch-block-1");
        let p0 = Part {
            position: 0,
            length: b0.len() as u32,
            digest: Sha256::digest(&b0).into(),
        };
        let p1 = Part {
            position: 1,
            length: b1.len() as u32,
            digest: Sha256::digest(&b1).into(),
        };
        let object = Object {
            project: 101,
            deployment: 202,
            artifact: [7u8; 32],
            kind: Kind::Data,
        };

        let routes_hint = vec![
            openflare_mesh::RouteCandidate {
                destination: "node-a".into(),
                first_hop: "node-a".into(),
                path: vec!["node-req".into(), "node-a".into()],
                estimated_rtt: Duration::from_millis(1),
                hops: 1,
                transport: TransportKind::Grpc,
            },
            openflare_mesh::RouteCandidate {
                destination: "node-b".into(),
                first_hop: "node-b".into(),
                path: vec!["node-req".into(), "node-b".into()],
                estimated_rtt: Duration::from_millis(1),
                hops: 1,
                transport: TransportKind::Grpc,
            },
        ];
        let [Some(first), Some(second)] = fill::select_targets(object, routes_hint) else {
            panic!("both distinct peer routes must be selected");
        };

        // A wrong-length block is a miss, not a reason to lose a valid sibling.
        let p2 = Part { position: 2, ..p1 };
        let first_blocks = HashMap::from([(1, b1.clone()), (2, Bytes::from_static(b"short"))]);
        let backup_blocks = HashMap::from([(0, b0.clone())]);
        let (a_blocks, b_blocks) = if first.destination == "node-a" {
            (first_blocks, backup_blocks)
        } else {
            (backup_blocks, first_blocks)
        };
        let src_a = Arc::new(MapSource {
            delay,
            blocks: a_blocks,
            calls: Mutex::new(Vec::new()),
        });
        let src_b = Arc::new(MapSource {
            delay,
            blocks: b_blocks,
            calls: Mutex::new(Vec::new()),
        });

        let rc_req = Arc::new(RegionalCache::new(
            req_mesh.clone(),
            Arc::new(MapSource {
                delay: Duration::ZERO,
                blocks: HashMap::new(),
                calls: Mutex::new(Vec::new()),
            }),
        ));
        let rc_a = Arc::new(RegionalCache::new(peer_a_mesh.clone(), src_a.clone()));
        let rc_b = Arc::new(RegionalCache::new(peer_b_mesh.clone(), src_b.clone()));

        tokio::spawn(req_mesh.clone().run(
            Arc::new(RpcRouter::new().register(OFC_SERVICE, rc_req.clone())),
            Arc::new(NoopRelayHandler),
        ));
        tokio::spawn(peer_a_mesh.clone().run(
            Arc::new(RpcRouter::new().register(OFC_SERVICE, rc_a)),
            Arc::new(NoopRelayHandler),
        ));
        tokio::spawn(peer_b_mesh.clone().run(
            Arc::new(RpcRouter::new().register(OFC_SERVICE, rc_b)),
            Arc::new(NoopRelayHandler),
        ));

        let ent_req = peer_entry_for_test(&req_mesh).unwrap();
        let ent_a = peer_entry_for_test(&peer_a_mesh).unwrap();
        let ent_b = peer_entry_for_test(&peer_b_mesh).unwrap();
        req_mesh.reconcile_peers(vec![ent_a, ent_b]).await.unwrap();
        peer_a_mesh.reconcile_peers(vec![ent_req.clone()]).await.unwrap();
        peer_b_mesh.reconcile_peers(vec![ent_req]).await.unwrap();

        tokio::time::timeout(Duration::from_secs(6), async {
            loop {
                if let Ok(routes) = req_mesh.select_routes(&RouteFilter {
                    channel: ChannelKind::CacheRpc,
                    targets: None,
                    max_rtt: Some(Duration::from_millis(20)),
                    max_hops: 1,
                    required_capability: Some(Capability::Cache),
                }) {
                    if routes.len() == 2 {
                        break;
                    }
                }
                tokio::time::sleep(Duration::from_millis(30)).await;
            }
        })
        .await
        .expect("both OFC peers ready under 20ms");

        let mut received = HashMap::new();
        rc_req
            .fetch(object, &[p0, p1, p2], 1, |idx, bytes| {
                received.insert(idx, bytes);
            })
            .await;

        assert_eq!(received.get(&0), expect_required.then_some(&b0));
        assert_eq!(received.get(&1), Some(&b1));
        assert!(!received.contains_key(&2));
        let backup_calls = if second.destination == "node-a" {
            src_a.calls.lock().unwrap().clone()
        } else {
            src_b.calls.lock().unwrap().clone()
        };
        assert_eq!(backup_calls, vec![vec![0, 2]]);

        req_mesh.revoke();
        peer_a_mesh.revoke();
        peer_b_mesh.revoke();
    }
}
