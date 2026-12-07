pub mod grpc;
pub mod quic;

use crate::{
    error::MeshError,
    identity::{NodeIdentity, PeerDirectory},
    quality::QualityTracker,
};
use async_trait::async_trait;
use bytes::Bytes;
use std::{
    collections::HashMap,
    sync::Arc,
    time::Duration,
};
use tokio::time::Instant;

/// Logical traffic classes mapped onto physically isolated transport connections.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum ChannelKind {
    /// Latency-sensitive cache RPC (`ofc-cache`), isolated from long-lived relays.
    CacheRpc,
    /// Edge-to-Edge Compute HTTP invocation relay.
    ComputeRelay,
    /// Edge-to-Edge Tunnel L4 byte-stream relay.
    TunnelRelay,
}

impl ChannelKind {
    pub const fn all() -> [Self; 3] {
        [Self::CacheRpc, Self::ComputeRelay, Self::TunnelRelay]
    }

    pub const fn alpn(self) -> &'static [u8] {
        match self {
            Self::CacheRpc => b"openflare-mesh-cache-v1",
            Self::ComputeRelay => b"openflare-mesh-compute-v1",
            Self::TunnelRelay => b"openflare-mesh-tunnel-v1",
        }
    }

    pub fn from_alpn(alpn: &[u8]) -> Option<Self> {
        match alpn {
            b"openflare-mesh-cache-v1" => Some(Self::CacheRpc),
            b"openflare-mesh-compute-v1" => Some(Self::ComputeRelay),
            b"openflare-mesh-tunnel-v1" => Some(Self::TunnelRelay),
            _ => None,
        }
    }

    /// Graceful connection drain duration before hard-close on link replacement.
    pub const fn drain_timeout(self) -> Duration {
        match self {
            Self::CacheRpc => Duration::from_secs(2),
            Self::ComputeRelay => Duration::from_secs(15),
            Self::TunnelRelay => Duration::from_secs(30),
        }
    }

    /// Per-(peer, channel) concurrent stream quota preventing noisy-neighbor starvation.
    pub const fn per_peer_limit(self) -> usize {
        match self {
            Self::CacheRpc => 16,
            Self::ComputeRelay => 8,
            Self::TunnelRelay => 32,
        }
    }
}

/// Pluggable transport strategy implementation.
#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
pub enum TransportKind {
    Grpc,
    Quic,
}

/// Strategy mapping defining which underlying transport serves each [`ChannelKind`].
#[derive(Clone, Debug)]
pub struct MeshConfig {
    pub cache_transport: TransportKind,
    pub compute_transport: TransportKind,
    pub tunnel_transport: TransportKind,
    pub bind_grpc: bool,
    pub bind_quic: bool,
}

impl Default for MeshConfig {
    fn default() -> Self {
        Self {
            cache_transport: TransportKind::Grpc,
            compute_transport: TransportKind::Quic,
            tunnel_transport: TransportKind::Quic,
            bind_grpc: true,
            bind_quic: true,
        }
    }
}

impl MeshConfig {
    pub fn transport_for(&self, channel: ChannelKind) -> TransportKind {
        match channel {
            ChannelKind::CacheRpc => self.cache_transport,
            ChannelKind::ComputeRelay => self.compute_transport,
            ChannelKind::TunnelRelay => self.tunnel_transport,
        }
    }
}

/// Protocol-agnostic RPC request modeled on gRPC unary semantics.
#[derive(Clone, Debug)]
pub struct RpcRequest {
    pub service: String,
    pub method: String,
    pub payload: Bytes,
    pub metadata: HashMap<String, String>,
}

/// Protocol-agnostic RPC response.
#[derive(Clone, Debug)]
pub struct RpcResponse {
    pub payload: Bytes,
    pub metadata: HashMap<String, String>,
}

/// Bidirectional stream opened over a relay channel (`ComputeRelay` / `TunnelRelay`).
pub struct RelayStream {
    pub send: ::quinn::SendStream,
    pub recv: ::quinn::RecvStream,
    permit: Option<tokio::sync::OwnedSemaphorePermit>,
}

impl RelayStream {
    pub(crate) fn new(
        send: ::quinn::SendStream,
        recv: ::quinn::RecvStream,
        permit: tokio::sync::OwnedSemaphorePermit,
    ) -> Self {
        Self {
            send,
            recv,
            permit: Some(permit),
        }
    }

    pub fn into_parts(
        self,
    ) -> (
        ::quinn::SendStream,
        ::quinn::RecvStream,
        Option<tokio::sync::OwnedSemaphorePermit>,
    ) {
        (self.send, self.recv, self.permit)
    }
}

/// Server-side incoming relay stream accepted over QUIC.
pub struct IncomingRelay {
    pub peer_id: String,
    pub channel: ChannelKind,
    pub prefix: u8,
    pub send: ::quinn::SendStream,
    pub recv: ::quinn::RecvStream,
    pub deadline: Instant,
}

/// Server-side handler for gRPC-style mesh RPC calls.
#[async_trait]
pub trait RpcHandler: Send + Sync + 'static {
    async fn handle_rpc(
        &self,
        peer_id: &str,
        request: RpcRequest,
    ) -> Result<RpcResponse, MeshError>;
}

/// Server-side handler for bidirectional relay streams (`Compute` / `Tunnel`).
#[async_trait]
pub trait RelayHandler: Send + Sync + 'static {
    async fn handle_relay(&self, relay: IncomingRelay) -> anyhow::Result<()>;
}

/// No-op fallback handler when no relay handler is registered.
pub struct NoopRelayHandler;

#[async_trait]
impl RelayHandler for NoopRelayHandler {
    async fn handle_relay(&self, _relay: IncomingRelay) -> anyhow::Result<()> {
        anyhow::bail!("no relay handler registered")
    }
}

/// No-op fallback handler when no RPC handler is registered.
pub struct NoopRpcHandler;

#[async_trait]
impl RpcHandler for NoopRpcHandler {
    async fn handle_rpc(
        &self,
        _peer_id: &str,
        _request: RpcRequest,
    ) -> Result<RpcResponse, MeshError> {
        Err(MeshError::Unsupported("no RPC handler registered".into()))
    }
}

/// Multiplexes incoming unary mesh RPC requests by service name across registered handlers.
#[derive(Default)]
pub struct RpcRouter {
    services: HashMap<String, Arc<dyn RpcHandler>>,
}

impl RpcRouter {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn register(mut self, service: impl Into<String>, handler: Arc<dyn RpcHandler>) -> Self {
        self.services.insert(service.into(), handler);
        self
    }
}

#[async_trait]
impl RpcHandler for RpcRouter {
    async fn handle_rpc(
        &self,
        peer_id: &str,
        request: RpcRequest,
    ) -> Result<RpcResponse, MeshError> {
        let Some(handler) = self.services.get(&request.service) else {
            return Err(MeshError::Unsupported(format!(
                "unknown service {}",
                request.service
            )));
        };
        handler.handle_rpc(peer_id, request).await
    }
}

/// Transport strategy trait shared by `GrpcTransport` and `QuicTransport`.
#[async_trait]
pub trait MeshTransport: Send + Sync + 'static {
    fn kind(&self) -> TransportKind;

    fn local_port(&self) -> u16;

    fn is_connected(&self, peer_id: &str, channel: ChannelKind) -> bool;

    fn connected_peers(&self) -> Vec<(String, Duration)>;

    async fn sync_peers(&self, identity: &NodeIdentity, peers: &PeerDirectory) -> anyhow::Result<()>;

    async fn revoke(&self);

    async fn invoke_rpc(
        &self,
        peer_id: &str,
        channel: ChannelKind,
        request: RpcRequest,
        timeout: Duration,
    ) -> Result<RpcResponse, MeshError>;

    async fn open_relay(
        &self,
        peer_id: &str,
        channel: ChannelKind,
        prefix: u8,
        timeout: Duration,
    ) -> Result<RelayStream, MeshError>;

    async fn probe_rtt(&self, peer_id: &str, timeout: Duration) -> Option<Duration>;

    async fn run(
        self: Arc<Self>,
        identity: Arc<std::sync::RwLock<Arc<NodeIdentity>>>,
        peers: Arc<PeerDirectory>,
        quality: Arc<QualityTracker>,
        rpc_handler: Arc<dyn RpcHandler>,
        relay_handler: Arc<dyn RelayHandler>,
    );
}

/// Protobuf wire message for uniform unary mesh RPC (zero `protoc` dependency via `prost::Message`).
#[derive(Clone, PartialEq, prost::Message)]
pub struct WireRpcRequest {
    #[prost(string, tag = "1")]
    pub service: String,
    #[prost(string, tag = "2")]
    pub method: String,
    #[prost(bytes = "bytes", tag = "3")]
    pub payload: Bytes,
    #[prost(map = "string, string", tag = "4")]
    pub metadata: HashMap<String, String>,
    #[prost(uint32, tag = "5")]
    pub timeout_ms: u32,
}

/// Protobuf wire response for uniform unary mesh RPC.
#[derive(Clone, PartialEq, prost::Message)]
pub struct WireRpcResponse {
    #[prost(bytes = "bytes", tag = "1")]
    pub payload: Bytes,
    #[prost(map = "string, string", tag = "2")]
    pub metadata: HashMap<String, String>,
    #[prost(string, tag = "3")]
    pub error: String,
}

/// Protobuf wire ping used for pure-network RTT probing over gRPC HTTP/2.
#[derive(Clone, PartialEq, prost::Message)]
pub struct WirePing {
    #[prost(uint64, tag = "1")]
    pub seq: u64,
}
