//! Best-effort HTTP invalidations. Only the dispatcher touches peer backlogs;
//! the response path never waits for a network slot or a slow neighbor.
use super::{ResourceId, ResourceKey, HTTP_CACHE_SERVICE, METHOD_INVALIDATE};
use bytes::{Buf, BufMut, Bytes, BytesMut};
use futures_util::{stream::FuturesUnordered, StreamExt};
use openflare_mesh::{Capability, ChannelKind, Mesh, MeshError, RouteFilter, RpcRequest};
use std::{
    collections::{HashMap, HashSet},
    mem::size_of,
    sync::Arc,
    time::Duration,
};
use tokio::sync::mpsc;

const KEY_BYTES: usize = size_of::<u64>() + size_of::<ResourceId>();
const BATCH: usize = 512;
const QUEUE: usize = 1024;
// Reserve most of the shared CacheRpc capacity for HTTP and Pages reads.
const PER_PEER: usize = 4;
// Allow one whole directory replacement while old RPCs finish (maxMeshPeers
// in internal/apps/openflare/agent/ofc.go), not an unbounded series of them.
const MAX_ACTIVE_PEERS: usize = 2 * 24;
const BUDGET: Duration = Duration::from_millis(250);

#[derive(Default)]
pub(super) struct Queue {
    tx: Option<mpsc::Sender<ResourceKey>>,
    dropped: u64,
}

impl Queue {
    pub(super) fn enqueue(&mut self, mesh: &Arc<Mesh>, id: ResourceKey) {
        let Ok(handle) = tokio::runtime::Handle::try_current() else {
            return;
        };
        self.tx.take_if(|tx| tx.is_closed());
        let tx = self.tx.get_or_insert_with(|| {
            let (tx, rx) = mpsc::channel(QUEUE);
            handle.spawn(dispatch(mesh.clone(), rx));
            tx
        });
        if tx.try_send(id).is_err() {
            self.dropped += 1;
            if self.dropped.is_power_of_two() {
                tracing::warn!(
                    dropped = self.dropped,
                    "HTTP cache invalidation queue exhausted"
                );
            }
        }
    }
}

#[derive(Default)]
struct Peer {
    in_flight: usize,
    pending: HashSet<ResourceKey>,
    skipped: usize,
}

#[derive(Default)]
struct Fanout {
    peers: HashMap<String, Peer>,
}

impl Fanout {
    // Never deduplicate against an RPC already in flight: a fresh fill may
    // have started after the previous invalidation reached the other node.
    fn reserve(&mut self, peer: &str, batch: &[ResourceKey]) -> bool {
        if self.peers.len() >= MAX_ACTIVE_PEERS && !self.peers.contains_key(peer) {
            tracing::warn!(
                peer,
                skipped = batch.len(),
                "HTTP cache invalidation peer limit reached"
            );
            return false;
        }
        let state = self.peers.entry(peer.to_owned()).or_default();
        if state.in_flight < PER_PEER {
            state.in_flight += 1;
            return true;
        }
        for &id in batch {
            if state.pending.len() < BATCH {
                state.pending.insert(id);
            } else if !state.pending.contains(&id) {
                state.skipped += 1;
            }
        }
        false
    }

    fn complete(&mut self, peer: &str, batch: &mut Vec<ResourceKey>) {
        let state = self.peers.get_mut(peer).expect("in-flight HTTP cache peer");
        state.in_flight -= 1;
        if state.skipped != 0 {
            tracing::warn!(
                peer,
                skipped = state.skipped,
                "HTTP cache peer invalidation backlog exhausted"
            );
            state.skipped = 0;
        }
        batch.extend(state.pending.drain());
        if state.in_flight == 0 {
            self.peers.remove(peer);
        }
    }
}

async fn dispatch(mesh: Arc<Mesh>, mut rx: mpsc::Receiver<ResourceKey>) {
    let mut fanout = Fanout::default();
    let mut calls = FuturesUnordered::new();
    let mut batch = Vec::new();
    loop {
        batch.clear();
        let targets = tokio::select! {
            biased;
            Some(peer) = calls.next(), if !calls.is_empty() => {
                let peer: String = peer;
                fanout.complete(&peer, &mut batch);
                if batch.is_empty() {
                    continue;
                }
                Some(vec![peer])
            }
            count = rx.recv_many(&mut batch, BATCH) => {
                if count == 0 {
                    return;
                }
                batch.sort_unstable();
                batch.dedup();
                None
            }
        };
        // Check the current lease, capability and one-hop membership even
        // when draining a deferred batch. Unlike reads, never filter by RTT.
        let filter = RouteFilter {
            channel: ChannelKind::CacheRpc,
            targets,
            max_rtt: None,
            max_hops: 1,
            required_capability: Some(Capability::Cache),
        };
        let Ok(routes) = mesh.select_routes(&filter) else {
            if let Some(peers) = filter.targets {
                tracing::warn!(
                    ?peers,
                    skipped = batch.len(),
                    "HTTP cache peer no longer available"
                );
            }
            continue;
        };
        let payload = encode(&batch);
        for route in routes {
            if !fanout.reserve(&route.destination, &batch) {
                continue;
            }
            let count = batch.len();
            let request = RpcRequest {
                service: HTTP_CACHE_SERVICE.to_owned(),
                method: METHOD_INVALIDATE.to_owned(),
                payload: payload.clone(),
                metadata: Default::default(),
            };
            let mesh = &mesh;
            calls.push(async move {
                if let Err(error) = mesh.invoke_rpc(&route, ChannelKind::CacheRpc, request, BUDGET).await {
                    tracing::warn!(peer = %route.destination, skipped = count, %error, "HTTP cache peer invalidation failed");
                }
                route.destination
            });
        }
    }
}

fn encode(batch: &[ResourceKey]) -> Bytes {
    let mut payload = BytesMut::with_capacity(batch.len() * KEY_BYTES);
    for id in batch {
        payload.put_u64(id.route);
        payload.put_slice(&id.target);
    }
    payload.freeze()
}

pub(super) fn decode(payload: &[u8]) -> Result<impl Iterator<Item = ResourceKey> + '_, MeshError> {
    // Reject an incomplete tail before applying even the first key.
    if payload.is_empty()
        || payload.len() > BATCH * KEY_BYTES
        || !payload.len().is_multiple_of(KEY_BYTES)
    {
        return Err(MeshError::InvalidRoute(
            "invalid HTTP cache invalidation batch".into(),
        ));
    }
    Ok(payload.chunks_exact(KEY_BYTES).map(|mut chunk| {
        let route = chunk.get_u64();
        let mut target = ResourceId::default();
        chunk.copy_to_slice(&mut target);
        ResourceKey { route, target }
    }))
}

#[cfg(test)]
mod tests {
    use super::*;
    use openflare_mesh::MeshConfig;

    fn key(route: u64) -> ResourceKey {
        ResourceKey {
            route,
            target: [7; 16],
        }
    }

    #[test]
    fn batch_preserves_route_and_target_and_rejects_partial_or_excess_keys() {
        let keys = [
            key(u64::MAX),
            ResourceKey {
                route: 1,
                target: [42; 16],
            },
        ];
        let payload = encode(&keys);
        assert!(decode(&payload).unwrap().eq(keys));
        assert!(decode(&[]).is_err());
        assert!(decode(&payload[..payload.len() - 1]).is_err());
        assert!(decode(&encode(&vec![key(0); BATCH + 1])).is_err());
    }

    #[test]
    fn busy_peer_preserves_the_next_write_and_bounds_distinct_pending_keys() {
        let mut fanout = Fanout::default();
        for _ in 0..PER_PEER {
            assert!(fanout.reserve("slow", &[key(0)]));
        }
        let keys: Vec<_> = (0..BATCH as u64).map(key).collect();
        assert!(!fanout.reserve("slow", &keys));
        assert!(!fanout.reserve("slow", &[key(0), key(u64::MAX)]));
        let peer = &fanout.peers["slow"];
        assert_eq!(peer.in_flight, PER_PEER);
        assert_eq!(peer.skipped, 1);
        assert_eq!(peer.pending.len(), BATCH);
        assert!(peer.pending.contains(&key(0)));
        assert!(!peer.pending.contains(&key(u64::MAX)));
    }

    #[test]
    fn directory_churn_bounds_old_calls_without_blocking_existing_peers() {
        let mut fanout = Fanout::default();
        let generation = MAX_ACTIVE_PEERS / 2;
        let batch = [key(7)];
        for id in 0..2 * generation {
            assert!(fanout.reserve(&id.to_string(), &batch));
        }
        for id in 2 * generation..3 * generation {
            assert!(!fanout.reserve(&id.to_string(), &batch));
        }
        assert_eq!(fanout.peers.len(), MAX_ACTIVE_PEERS);
        assert!(fanout.reserve("0", &batch));
        let mut pending = Vec::new();
        fanout.complete("0", &mut pending);
        for id in 0..generation {
            fanout.complete(&id.to_string(), &mut pending);
            assert!(fanout.reserve(&(2 * generation + id).to_string(), &batch));
        }
        assert!(pending.is_empty());
        assert_eq!(fanout.peers.len(), MAX_ACTIVE_PEERS);
    }

    #[tokio::test]
    async fn full_ingress_counts_rejections_and_closed_dispatcher_can_restart() {
        let mesh = Mesh::bind(
            "sender",
            0,
            MeshConfig {
                bind_quic: false,
                ..Default::default()
            },
        )
        .unwrap();
        let (tx, mut rx) = mpsc::channel(1);
        let mut queue = Queue {
            tx: Some(tx),
            dropped: 0,
        };
        queue.enqueue(&mesh, key(1));
        queue.enqueue(&mesh, key(2));
        assert_eq!(queue.dropped, 1);
        assert!(rx.try_recv().unwrap() == key(1));
        drop(rx);
        queue.enqueue(&mesh, key(3));
        assert_eq!(queue.dropped, 1);
        assert!(!queue.tx.unwrap().is_closed());
    }
}
