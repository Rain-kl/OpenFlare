pub mod error;
pub mod identity;
pub mod quality;
pub mod relay;
pub mod route_auth;
pub mod routing;
pub mod transport;

pub use error::MeshError;
pub use identity::{NodeIdentity, PeerDescriptor, PeerDirectory, PeerEntry, MAX_CERTIFICATE_BYTES};
pub use quality::{operation_timeout, QualityTracker};
pub use relay::proxy_quic_bidirectional;
pub use route_auth::{random_nonce, verify_and_advance, ReplayGuard, RouteHeader, SignedEnvelope};
pub use routing::{
    Capability, LsdbEdge, LsdbSnapshot, RouteCandidate, RouteFilter, RoutingTable, MAX_LSDB_BYTES,
};
pub use transport::{
    grpc::GrpcTransport, quic::QuicTransport, ChannelKind, IncomingRelay, MeshConfig,
    MeshTransport, NoopRelayHandler, NoopRpcHandler, RelayHandler, RelayStream, RpcHandler,
    RpcRequest, RpcResponse, RpcRouter, TransportKind,
};

use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use prost::Message;
use serde::Serialize;
use std::{
    sync::{Arc, RwLock},
    time::{Duration, Instant},
};
use tokio::io::{AsyncReadExt, AsyncWriteExt};

pub const DIRECTORY_LEASE: Duration = Duration::from_secs(60);
const RELAY_INTENT_LEN: std::ops::RangeInclusive<usize> = 1..=4096;

impl IncomingRelay {
    /// Read under the stream's original deadline. The envelope fields share
    /// storage from the same immutable frame that intermediate hops forward.
    pub async fn read_envelope(&mut self) -> Result<(Bytes, SignedEnvelope)> {
        let message = tokio::time::timeout_at(self.deadline, async {
            let len = usize::from(self.recv.read_u16().await?);
            ensure!(
                RELAY_INTENT_LEN.contains(&len),
                "invalid relay intent length"
            );
            let mut message = vec![0; len];
            self.recv.read_exact(&mut message).await?;
            Ok::<_, anyhow::Error>(Bytes::from(message))
        })
        .await??;
        let envelope = SignedEnvelope::decode(message.clone())?;
        Ok((message, envelope))
    }
}

#[derive(Serialize)]
pub struct Advertisement {
    pub port: u16,
    pub grpc_port: u16,
    pub certificate: String,
    pub spf_supported: bool,
    pub grpc_supported: bool,
    pub quic_v2_supported: bool,
    pub compute_supported: bool,
    pub tunnel_supported: bool,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub links: Vec<LinkObservation>,
}

#[derive(Serialize)]
pub struct LinkObservation {
    pub node_id: String,
    pub rtt_micros: u64,
}

/// Top-level protocol-agnostic Edge mesh facade owning peer directory, link quality tracking,
/// SDN hybrid SPF routing, and strategy transports (gRPC + QUIC).
pub struct Mesh {
    node_id: String,
    identity: Arc<RwLock<Arc<NodeIdentity>>>,
    config: MeshConfig,
    peers: Arc<PeerDirectory>,
    quality: Arc<QualityTracker>,
    routing: Arc<RoutingTable>,
    replay: Arc<ReplayGuard>,
    grpc: Option<Arc<GrpcTransport>>,
    quic: Option<Arc<QuicTransport>>,
    lease_expires: RwLock<Option<Instant>>,
}

impl Mesh {
    pub fn bind(node_id: &str, port: u16, config: MeshConfig) -> Result<Arc<Self>> {
        let identity = Arc::new(RwLock::new(Arc::new(NodeIdentity::generate(node_id)?)));
        let grpc_channels: Vec<ChannelKind> = ChannelKind::all()
            .into_iter()
            .filter(|ch| config.transport_for(*ch) == TransportKind::Grpc)
            .collect();
        let quic_channels: Vec<ChannelKind> = ChannelKind::all()
            .into_iter()
            .filter(|ch| config.transport_for(*ch) == TransportKind::Quic)
            .collect();
        let grpc = if config.bind_grpc {
            Some(Arc::new(GrpcTransport::bind(port, grpc_channels)?))
        } else {
            None
        };
        let quic = if config.bind_quic {
            // In production `port` is shared TCP+UDP; when `port == 0` in tests, bind QUIC on 0 as well.
            Some(Arc::new(QuicTransport::bind(node_id, port, quic_channels)?))
        } else {
            None
        };
        Ok(Arc::new(Self {
            node_id: node_id.to_owned(),
            identity,
            config,
            peers: Arc::new(PeerDirectory::default()),
            quality: Arc::new(QualityTracker::default()),
            routing: Arc::new(RoutingTable::default()),
            replay: Arc::new(ReplayGuard::default()),
            grpc,
            quic,
            lease_expires: RwLock::new(None),
        }))
    }

    pub fn node_id(&self) -> &str {
        &self.node_id
    }

    pub fn identity(&self) -> Arc<NodeIdentity> {
        self.identity
            .read()
            .expect("mesh identity lock poisoned")
            .clone()
    }

    /// Generates a fresh Ed25519 node identity and refreshes active transport TLS configs.
    pub async fn rotate_identity(&self) -> Result<()> {
        let fresh = Arc::new(NodeIdentity::generate(&self.node_id)?);
        *self
            .identity
            .write()
            .expect("mesh identity lock poisoned") = fresh.clone();
        if !self.peers.is_empty() {
            if let Some(grpc) = &self.grpc {
                grpc.sync_peers(&fresh, &self.peers).await?;
            }
            if let Some(quic) = &self.quic {
                quic.sync_peers(&fresh, &self.peers).await?;
            }
        }
        Ok(())
    }

    pub fn grpc_port(&self) -> u16 {
        self.grpc.as_ref().map_or(0, |t| t.local_port())
    }

    pub fn quic_port(&self) -> u16 {
        self.quic.as_ref().map_or(0, |t| t.local_port())
    }

    pub fn peers(&self) -> Arc<PeerDirectory> {
        self.peers.clone()
    }

    pub fn routing(&self) -> Arc<RoutingTable> {
        self.routing.clone()
    }

    pub fn quality(&self) -> Arc<QualityTracker> {
        self.quality.clone()
    }

    pub fn is_active(&self) -> bool {
        self.lease_expires
            .read()
            .expect("mesh lease lock poisoned")
            .is_some_and(|until| Instant::now() < until)
    }

    pub fn renew_lease(&self) {
        *self
            .lease_expires
            .write()
            .expect("mesh lease lock poisoned") = Some(Instant::now() + DIRECTORY_LEASE);
        self.routing.renew_lsdb(DIRECTORY_LEASE);
    }

    /// Reconciles authorized peer entries and refreshes both configured transports.
    pub async fn reconcile_peers(&self, entries: Vec<PeerEntry>) -> Result<()> {
        let changed = self.peers.replace(self.node_id(), entries)?;
        if changed.is_some() {
            let identity = self.identity();
            if let Some(grpc) = &self.grpc {
                grpc.sync_peers(&identity, &self.peers).await?;
            }
            if let Some(quic) = &self.quic {
                quic.sync_peers(&identity, &self.peers).await?;
            }
        }
        *self
            .lease_expires
            .write()
            .expect("mesh lease lock poisoned") = Some(Instant::now() + DIRECTORY_LEASE);
        Ok(())
    }

    /// Applies an updated quantized LSDB snapshot without discarding prior state on upstream errors.
    pub fn reconcile_lsdb(&self, lsdb: LsdbSnapshot) -> Result<()> {
        self.routing.update_lsdb(lsdb)
    }

    /// Selects loop-free routes matching `filter` via SPF + quality hysteresis.
    pub fn select_routes(&self, filter: &RouteFilter) -> Result<Vec<RouteCandidate>, MeshError> {
        if !self.is_active() {
            return Err(MeshError::NoEligiblePeer);
        }
        let kind = self.config.transport_for(filter.channel);
        let transport = self
            .transport(kind)
            .ok_or_else(|| MeshError::Unsupported(format!("{kind:?} transport disabled")))?;
        self.routing.select_routes(
            self.node_id(),
            kind,
            filter,
            &self.peers,
            &self.quality,
            |peer_id| transport.is_connected(peer_id, filter.channel),
        )
    }

    /// Invokes a gRPC-style unary RPC over the strategy transport chosen in `route`.
    pub async fn invoke_rpc(
        &self,
        route: &RouteCandidate,
        channel: ChannelKind,
        request: RpcRequest,
        op_budget: Duration,
    ) -> Result<RpcResponse, MeshError> {
        let transport = self
            .transport(route.transport)
            .ok_or_else(|| MeshError::Unsupported("transport unavailable".to_owned()))?;
        let timeout = route.operation_timeout(
            op_budget,
            Duration::from_millis(25),
            Duration::from_millis(500),
        );
        let res = transport
            .invoke_rpc(&route.first_hop, channel, request, timeout)
            .await;
        if let Err(MeshError::PeerDisconnected(_) | MeshError::Timeout) = &res {
            self.quality.record_failure(&route.first_hop, route.transport);
        }
        res
    }

    /// Opens the next hop's QUIC stream and forwards the exact signed intent.
    pub async fn open_relay(
        &self,
        first_hop: &str,
        channel: ChannelKind,
        prefix: u8,
        message: &[u8],
        timeout: Duration,
    ) -> Result<RelayStream, MeshError> {
        if !RELAY_INTENT_LEN.contains(&message.len()) {
            return Err(MeshError::InvalidRoute(
                "invalid relay intent length".into(),
            ));
        }
        let kind = self.config.transport_for(channel);
        let transport = self
            .transport(kind)
            .ok_or_else(|| MeshError::Unsupported("relay transport unavailable".to_owned()))?;
        let res = transport
            .open_relay(first_hop, channel, prefix, timeout)
            .await;
        if let Err(MeshError::PeerDisconnected(_) | MeshError::Timeout) = &res {
            self.quality.record_failure(first_hop, kind);
        }
        let mut relay = res?;
        relay
            .send
            .write_u16(message.len() as u16)
            .await
            .context("write relay intent length")?;
        relay
            .send
            .write_all(message)
            .await
            .context("write relay intent")?;
        Ok(relay)
    }

    pub fn sign_envelope<T: Serialize>(&self, payload: &T) -> Result<Vec<u8>> {
        Ok(SignedEnvelope::sign(&self.identity(), payload)?.encode_to_vec())
    }

    pub fn verify_and_advance(
        &self,
        incoming_peer: &str,
        header: &RouteHeader,
        envelope: &SignedEnvelope,
        expected_purpose: &str,
        required_cap: Capability,
        max_ttl: Duration,
    ) -> Result<(Option<String>, Duration)> {
        verify_and_advance(
            self.node_id(),
            incoming_peer,
            header,
            envelope,
            expected_purpose,
            required_cap,
            max_ttl,
            &self.peers,
            &self.routing,
            &self.replay,
        )
    }

    pub fn record_probe_rtt(&self, peer_id: &str, transport: TransportKind, rtt: Duration) {
        self.quality.record_rtt(peer_id, transport, rtt);
    }

    pub fn advertisement(&self) -> Option<Advertisement> {
        let port = if self.quic_port() != 0 {
            self.quic_port()
        } else {
            self.grpc_port()
        };
        if port == 0 {
            return None;
        }
        let mut links = Vec::new();
        if self.is_active() {
            for peer in self.peers.snapshot().iter() {
                let rtt = self
                    .quality
                    .quantized_rtt_micros(&peer.node_id, self.config.cache_transport)
                    .or_else(|| {
                        self.quality
                            .quantized_rtt_micros(&peer.node_id, TransportKind::Quic)
                    });
                if let Some(rtt_micros) = rtt {
                    links.push(LinkObservation {
                        node_id: peer.node_id.clone(),
                        rtt_micros,
                    });
                }
            }
        }
        Some(Advertisement {
            port,
            grpc_port: self.grpc_port(),
            certificate: self.identity().cert_base64().to_owned(),
            spf_supported: true,
            grpc_supported: self.grpc.is_some(),
            quic_v2_supported: self.quic.is_some(),
            compute_supported: true,
            tunnel_supported: true,
            links,
        })
    }

    pub async fn run(
        self: Arc<Self>,
        rpc_handler: Arc<dyn RpcHandler>,
        relay_handler: Arc<dyn RelayHandler>,
    ) {
        let grpc_rpc = rpc_handler.clone();
        let grpc_relay = relay_handler.clone();
        let grpc_fut = async {
            if let Some(grpc) = self.grpc.clone() {
                grpc.run(
                    self.identity.clone(),
                    self.peers.clone(),
                    self.quality.clone(),
                    grpc_rpc,
                    grpc_relay,
                )
                .await;
            }
        };
        let quic_fut = async {
            if let Some(quic) = self.quic.clone() {
                quic.run(
                    self.identity.clone(),
                    self.peers.clone(),
                    self.quality.clone(),
                    rpc_handler,
                    relay_handler,
                )
                .await;
            }
        };
        let expire_fut = async {
            loop {
                tokio::time::sleep(Duration::from_secs(1)).await;
                if !self.is_active() && !self.peers.is_empty() {
                    self.revoke_inner().await;
                }
            }
        };
        let rotate_fut = async {
            let mut ticker = tokio::time::interval(Duration::from_secs(3600));
            ticker.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Skip);
            ticker.tick().await;
            loop {
                ticker.tick().await;
                if self.identity().needs_rotation() {
                    if let Err(error) = self.rotate_identity().await {
                        tracing::warn!(%error, "could not rotate Mesh node identity certificate");
                    }
                }
            }
        };
        tokio::join!(grpc_fut, quic_fut, expire_fut, rotate_fut);
    }

    pub fn revoke(&self) {
        *self
            .lease_expires
            .write()
            .expect("mesh lease lock poisoned") = None;
        self.peers.clear();
        self.routing.clear();
        let grpc = self.grpc.clone();
        let quic = self.quic.clone();
        if let Ok(handle) = tokio::runtime::Handle::try_current() {
            handle.spawn(async move {
                if let Some(grpc) = grpc {
                    grpc.revoke().await;
                }
                if let Some(quic) = quic {
                    quic.revoke().await;
                }
            });
        }
    }

    async fn revoke_inner(&self) {
        *self
            .lease_expires
            .write()
            .expect("mesh lease lock poisoned") = None;
        self.peers.clear();
        self.routing.clear();
        if let Some(grpc) = &self.grpc {
            grpc.revoke().await;
        }
        if let Some(quic) = &self.quic {
            quic.revoke().await;
        }
    }

    fn transport(&self, kind: TransportKind) -> Option<&dyn MeshTransport> {
        match kind {
            TransportKind::Grpc => self.grpc.as_deref().map(|t| t as &dyn MeshTransport),
            TransportKind::Quic => self.quic.as_deref().map(|t| t as &dyn MeshTransport),
        }
    }
}

/// Helper to build a loopback test [`PeerEntry`] targeting another bound [`Mesh`] instance.
pub fn peer_entry_for_test(target: &Mesh) -> Result<PeerEntry> {
    let quic_port = target.quic_port();
    let grpc_port = target.grpc_port();
    let primary_port = if quic_port != 0 { quic_port } else { grpc_port };
    let grpc_addr = if grpc_port != 0 && grpc_port != primary_port {
        Some(
            format!("127.0.0.1:{grpc_port}")
                .parse()
                .context("parse gRPC addr")?,
        )
    } else {
        None
    };
    Ok(PeerEntry {
        node_id: target.node_id().to_owned(),
        address: format!("127.0.0.1:{primary_port}")
            .parse()
            .context("parse primary addr")?,
        certificate: target.identity().cert_base64().to_owned(),
        grpc_address: grpc_addr,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn binary_relay_versions_are_distinct_from_json_and_cache() {
        for channel in ChannelKind::all() {
            assert_eq!(ChannelKind::from_alpn(channel.alpn()), Some(channel));
        }
        assert_eq!(ChannelKind::CacheRpc.alpn(), b"openflare-mesh-cache-v1");
        assert_eq!(ChannelKind::from_alpn(b"openflare-mesh-compute-v1"), None);
        assert_eq!(ChannelKind::from_alpn(b"openflare-mesh-tunnel-v1"), None);
    }

    struct EchoRpc;

    #[async_trait::async_trait]
    impl RpcHandler for EchoRpc {
        async fn handle_rpc(
            &self,
            peer_id: &str,
            request: RpcRequest,
        ) -> Result<RpcResponse, MeshError> {
            let mut metadata = request.metadata;
            metadata.insert("peer".into(), peer_id.into());
            Ok(RpcResponse {
                payload: request.payload,
                metadata,
            })
        }
    }

    #[tokio::test]
    async fn advertisement_keeps_order_and_only_reports_authorized_sampled_links() {
        let mesh = Mesh::bind("local", 0, MeshConfig::default()).unwrap();
        let peers = ["c", "b", "a"].map(|id| Mesh::bind(id, 0, MeshConfig::default()).unwrap());
        let entries = peers
            .iter()
            .map(|p| peer_entry_for_test(p).unwrap())
            .collect();
        mesh.reconcile_peers(entries).await.unwrap();

        mesh.record_probe_rtt("a", TransportKind::Quic, Duration::from_millis(17));
        mesh.record_probe_rtt("c", TransportKind::Quic, Duration::from_millis(22));
        mesh.record_probe_rtt("c", TransportKind::Grpc, Duration::from_millis(9));
        mesh.record_probe_rtt("d", TransportKind::Grpc, Duration::from_millis(4));
        let prior = Arc::downgrade(&mesh.peers.snapshot());
        let ad = mesh.advertisement().unwrap();
        let samples: Vec<_> = ad
            .links
            .iter()
            .map(|link| (link.node_id.as_str(), link.rtt_micros))
            .collect();
        assert_eq!(samples, [("a", 20_000), ("c", 10_000)]);

        mesh.revoke_inner().await;
        assert!(prior.upgrade().is_none());
        assert!(mesh.advertisement().unwrap().links.is_empty());
    }

    #[tokio::test]
    async fn grpc_and_quic_strategy_both_invoke_mtls_rpc_over_loopback() {
        for transport in [TransportKind::Grpc, TransportKind::Quic] {
            let cfg = MeshConfig {
                cache_transport: transport,
                compute_transport: TransportKind::Quic,
                tunnel_transport: TransportKind::Quic,
                bind_grpc: true,
                bind_quic: true,
            };
            let a = Mesh::bind("node-a", 0, cfg.clone()).unwrap();
            let b = Mesh::bind("node-b", 0, cfg).unwrap();

            let router_a = Arc::new(RpcRouter::new().register("ofc.v1", Arc::new(EchoRpc)));
            let router_b = Arc::new(RpcRouter::new().register("ofc.v1", Arc::new(EchoRpc)));
            tokio::spawn(a.clone().run(router_a, Arc::new(NoopRelayHandler)));
            tokio::spawn(b.clone().run(router_b, Arc::new(NoopRelayHandler)));

            let entry_b = peer_entry_for_test(&b).unwrap();
            let entry_a = peer_entry_for_test(&a).unwrap();
            a.reconcile_peers(vec![entry_b]).await.unwrap();
            b.reconcile_peers(vec![entry_a]).await.unwrap();

            // Wait until probe / handshake populates link quality and admits node-b.
            let candidate = tokio::time::timeout(Duration::from_secs(6), async {
                loop {
                    if let Ok(routes) = a.select_routes(&RouteFilter {
                        channel: ChannelKind::CacheRpc,
                        targets: None,
                        max_rtt: Some(Duration::from_millis(20)),
                        max_hops: 1,
                        required_capability: Some(Capability::Cache),
                    }) {
                        return routes.into_iter().next().unwrap();
                    }
                    tokio::time::sleep(Duration::from_millis(50)).await;
                }
            })
            .await
            .expect("node-b should become eligible under 20ms");

            let resp = a
                .invoke_rpc(
                    &candidate,
                    ChannelKind::CacheRpc,
                    RpcRequest {
                        service: "ofc.v1".into(),
                        method: "echo".into(),
                        payload: Bytes::from_static(b"hello-mesh"),
                        metadata: Default::default(),
                    },
                    Duration::from_millis(50),
                )
                .await
                .unwrap();
            assert_eq!(resp.payload.as_ref(), b"hello-mesh");
            assert_eq!(resp.metadata.get("peer").map(String::as_str), Some("node-a"));

            let missing = a
                .invoke_rpc(
                    &candidate,
                    ChannelKind::CacheRpc,
                    RpcRequest {
                        service: "unknown.v1".into(),
                        method: "ping".into(),
                        payload: Bytes::new(),
                        metadata: Default::default(),
                    },
                    Duration::from_millis(50),
                )
                .await;
            assert!(matches!(
                missing,
                Err(MeshError::Remote(ref msg)) if msg.contains("unknown service unknown.v1")
            ));

            a.revoke();
            b.revoke();
        }
    }

    #[tokio::test]
    async fn rotate_identity_refreshes_grpc_and_quic_mtls_channels() {
        for transport in [TransportKind::Grpc, TransportKind::Quic] {
            let cfg = MeshConfig {
                cache_transport: transport,
                compute_transport: TransportKind::Quic,
                tunnel_transport: TransportKind::Quic,
                bind_grpc: true,
                bind_quic: true,
            };
            let a = Mesh::bind("node-a", 0, cfg.clone()).unwrap();
            let b = Mesh::bind("node-b", 0, cfg).unwrap();

            let router_a = Arc::new(RpcRouter::new().register("ofc.v1", Arc::new(EchoRpc)));
            let router_b = Arc::new(RpcRouter::new().register("ofc.v1", Arc::new(EchoRpc)));
            tokio::spawn(a.clone().run(router_a, Arc::new(NoopRelayHandler)));
            tokio::spawn(b.clone().run(router_b, Arc::new(NoopRelayHandler)));

            a.reconcile_peers(vec![peer_entry_for_test(&b).unwrap()])
                .await
                .unwrap();
            b.reconcile_peers(vec![peer_entry_for_test(&a).unwrap()])
                .await
                .unwrap();

            let wait_route = || async {
                tokio::time::timeout(Duration::from_secs(6), async {
                    loop {
                        if let Ok(routes) = a.select_routes(&RouteFilter {
                            channel: ChannelKind::CacheRpc,
                            targets: None,
                            max_rtt: Some(Duration::from_millis(50)),
                            max_hops: 1,
                            required_capability: Some(Capability::Cache),
                        }) {
                            return routes.into_iter().next().unwrap();
                        }
                        tokio::time::sleep(Duration::from_millis(40)).await;
                    }
                })
                .await
                .unwrap()
            };

            let candidate = wait_route().await;
            let resp = a
                .invoke_rpc(
                    &candidate,
                    ChannelKind::CacheRpc,
                    RpcRequest {
                        service: "ofc.v1".into(),
                        method: "echo".into(),
                        payload: Bytes::from_static(b"before-rotate"),
                        metadata: Default::default(),
                    },
                    Duration::from_millis(100),
                )
                .await
                .unwrap();
            assert_eq!(resp.payload.as_ref(), b"before-rotate");

            let old_sha = a.identity().cert_sha256().to_owned();
            let old_cert = a.advertisement().unwrap().certificate;
            assert!(!a.identity().needs_rotation());
            a.rotate_identity().await.unwrap();
            assert_ne!(a.identity().cert_sha256(), old_sha);
            assert_ne!(a.advertisement().unwrap().certificate, old_cert);
            assert!(!a.identity().needs_rotation());

            b.reconcile_peers(vec![peer_entry_for_test(&a).unwrap()])
                .await
                .unwrap();

            tokio::time::timeout(Duration::from_secs(6), async {
                loop {
                    let candidate = wait_route().await;
                    if let Ok(resp) = a
                        .invoke_rpc(
                            &candidate,
                            ChannelKind::CacheRpc,
                            RpcRequest {
                                service: "ofc.v1".into(),
                                method: "echo".into(),
                                payload: Bytes::from_static(b"after-rotate"),
                                metadata: Default::default(),
                            },
                            Duration::from_millis(100),
                        )
                        .await
                    {
                        assert_eq!(resp.payload.as_ref(), b"after-rotate");
                        break;
                    }
                    tokio::time::sleep(Duration::from_millis(40)).await;
                }
            })
            .await
            .expect("post-rotation mTLS RPC must succeed");

            a.revoke();
            b.revoke();
        }
    }

    #[tokio::test]
    async fn revoked_or_removed_grpc_peer_cannot_reuse_established_connection() {
        let cfg = MeshConfig {
            cache_transport: TransportKind::Grpc,
            compute_transport: TransportKind::Quic,
            tunnel_transport: TransportKind::Quic,
            bind_grpc: true,
            bind_quic: false,
        };
        let a = Mesh::bind("node-a", 0, cfg.clone()).unwrap();
        let b = Mesh::bind("node-b", 0, cfg).unwrap();

        let router_a = Arc::new(RpcRouter::new().register("ofc.v1", Arc::new(EchoRpc)));
        let router_b = Arc::new(RpcRouter::new().register("ofc.v1", Arc::new(EchoRpc)));
        tokio::spawn(a.clone().run(router_a, Arc::new(NoopRelayHandler)));
        tokio::spawn(b.clone().run(router_b, Arc::new(NoopRelayHandler)));

        let entry_b = peer_entry_for_test(&b).unwrap();
        let entry_a = peer_entry_for_test(&a).unwrap();
        a.reconcile_peers(vec![entry_b.clone()]).await.unwrap();
        b.reconcile_peers(vec![entry_a.clone()]).await.unwrap();

        let candidate = tokio::time::timeout(Duration::from_secs(6), async {
            loop {
                if let Ok(routes) = a.select_routes(&RouteFilter {
                    channel: ChannelKind::CacheRpc,
                    targets: None,
                    max_rtt: Some(Duration::from_millis(50)),
                    max_hops: 1,
                    required_capability: Some(Capability::Cache),
                }) {
                    return routes.into_iter().next().unwrap();
                }
                tokio::time::sleep(Duration::from_millis(30)).await;
            }
        })
        .await
        .expect("node-b should become eligible");

        let ok = a
            .invoke_rpc(
                &candidate,
                ChannelKind::CacheRpc,
                RpcRequest {
                    service: "ofc.v1".into(),
                    method: "echo".into(),
                    payload: Bytes::from_static(b"ok"),
                    metadata: Default::default(),
                },
                Duration::from_millis(100),
            )
            .await
            .unwrap();
        assert_eq!(ok.payload.as_ref(), b"ok");

        // Remove node-a from node-b while node-a keeps its established HTTP/2 channel.
        b.reconcile_peers(Vec::new()).await.unwrap();
        let removed_err = a
            .invoke_rpc(
                &candidate,
                ChannelKind::CacheRpc,
                RpcRequest {
                    service: "ofc.v1".into(),
                    method: "echo".into(),
                    payload: Bytes::from_static(b"after-remove"),
                    metadata: Default::default(),
                },
                Duration::from_millis(200),
            )
            .await;
        assert!(
            removed_err.is_err(),
            "removed peer must not reuse established gRPC HTTP/2 connection"
        );

        // Restore bidirectional membership, confirm RPC works again, then revoke node-b.
        b.reconcile_peers(vec![entry_a]).await.unwrap();
        tokio::time::timeout(Duration::from_secs(6), async {
            loop {
                if a.invoke_rpc(
                    &candidate,
                    ChannelKind::CacheRpc,
                    RpcRequest {
                        service: "ofc.v1".into(),
                        method: "echo".into(),
                        payload: Bytes::from_static(b"restored"),
                        metadata: Default::default(),
                    },
                    Duration::from_millis(100),
                )
                .await
                .is_ok()
                {
                    break;
                }
                tokio::time::sleep(Duration::from_millis(40)).await;
            }
        })
        .await
        .expect("restored membership should allow RPC again");

        b.revoke();
        tokio::time::sleep(Duration::from_millis(30)).await;
        let revoked_err = a
            .invoke_rpc(
                &candidate,
                ChannelKind::CacheRpc,
                RpcRequest {
                    service: "ofc.v1".into(),
                    method: "echo".into(),
                    payload: Bytes::from_static(b"after-revoke"),
                    metadata: Default::default(),
                },
                Duration::from_millis(200),
            )
            .await;
        assert!(
            revoked_err.is_err(),
            "revoked node must reject RPCs on existing HTTP/2 connections"
        );

        a.revoke();
    }
}
