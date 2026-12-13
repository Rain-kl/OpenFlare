use super::{
    ChannelKind, IncomingRelay, MeshTransport, RelayHandler, RelayStream, RpcHandler, RpcRequest,
    RpcResponse, TransportKind, WireRpcRequest, WireRpcResponse,
};
use crate::{
    error::MeshError,
    identity::{NodeIdentity, PeerDescriptor, PeerDirectory, SERVER_NAME},
    quality::QualityTracker,
};
use anyhow::{ensure, Context, Result};
use async_trait::async_trait;
use prost::Message;
use quinn::{Connection, Endpoint, EndpointConfig, RecvStream, SendStream, TokioRuntime};
use rustls::pki_types::CertificateDer;
use socket2::{Domain, Protocol, Socket, Type};
use std::{
    borrow::Cow,
    collections::HashMap,
    io,
    net::{Ipv4Addr, Ipv6Addr, SocketAddr},
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};
use tokio::{
    io::{AsyncReadExt, AsyncWriteExt},
    sync::{Notify, Semaphore},
    time::{timeout, timeout_at},
};

const MAX_INBOUND_HANDSHAKES: usize = 32;
const CONNECT_TIMEOUT: Duration = Duration::from_secs(2);
const HEADER_TIMEOUT: Duration = Duration::from_secs(5);
const RPC_STREAM_PREFIX: u8 = 0x52; // 'R'
const MAX_RPC_WIRE_BYTES: usize = 2 << 20;
const MAX_DIAL_CONCURRENCY: usize = 8;
const BASE_DIAL_BACKOFF: Duration = Duration::from_millis(250);
const MAX_DIAL_BACKOFF: Duration = Duration::from_secs(30);
const UDP_BUFFER_BYTES: usize = 4 << 20;
const PROBE_INTERVAL: Duration = Duration::from_secs(2);

struct QuicConnEntry {
    connection: Connection,
    endpoint: PeerDescriptor,
    #[allow(dead_code)]
    established_at: Instant,
    client_permits: Arc<Semaphore>,
}

struct DialFailure {
    delay: Duration,
    retry_at: Instant,
}

/// Hardened `quinn` QUIC mTLS transport implementing [`MeshTransport`] with strict per-(peer, channel)
/// connection isolation, 16 MiB connection windows, pre-TLS IP filtering, and graceful duplicate drain.
pub struct QuicTransport {
    node_id: String,
    port: u16,
    active_channels: Vec<ChannelKind>,
    endpoint: Endpoint,
    conns: Mutex<HashMap<(Cow<'static, str>, ChannelKind), QuicConnEntry>>,
    dial_failures: Mutex<HashMap<(Cow<'static, str>, ChannelKind), DialFailure>>,
    dial_notify: Arc<Notify>,
    last_identity_sha256: Mutex<String>,
}

impl QuicTransport {
    pub fn bind(node_id: &str, port: u16, active_channels: Vec<ChannelKind>) -> Result<Self> {
        let socket = bind_udp_dual_stack(port)?;
        let bound_port = socket.local_addr()?.as_socket().context("non-inet UDP socket")?.port();
        let endpoint = Endpoint::new(
            EndpointConfig::default(),
            None,
            socket.into(),
            Arc::new(TokioRuntime),
        )?;
        Ok(Self {
            node_id: node_id.to_owned(),
            port: bound_port,
            active_channels,
            endpoint,
            conns: Mutex::new(HashMap::new()),
            dial_failures: Mutex::new(HashMap::new()),
            dial_notify: Arc::new(Notify::new()),
            last_identity_sha256: Mutex::new(String::new()),
        })
    }

    fn with_live_connection<T>(
        &self,
        peer_id: &str,
        channel: ChannelKind,
        select: impl FnOnce(&QuicConnEntry) -> T,
    ) -> Option<T> {
        self.conns
            .lock()
            .expect("mesh QUIC conns lock poisoned")
            .get(&(Cow::Borrowed(peer_id), channel))
            .filter(|entry| entry.connection.close_reason().is_none())
            .map(select)
    }

    fn connection(
        &self,
        peer_id: &str,
        channel: ChannelKind,
    ) -> Option<(Connection, Arc<Semaphore>)> {
        self.with_live_connection(peer_id, channel, |entry| {
            (entry.connection.clone(), entry.client_permits.clone())
        })
    }

    // The directory can change while handshakes are running. Keep only queued
    // IDs between polls; never duplicate an in-flight (peer, channel) on refresh.
    fn pending_dials(
        &self,
        peers: &PeerDirectory,
        active: &HashMap<tokio::task::Id, (String, ChannelKind)>,
    ) -> Vec<(Option<Instant>, String, ChannelKind)> {
        let mut conns = self.conns.lock().expect("mesh QUIC conns lock poisoned");
        conns.retain(|_, entry| entry.connection.close_reason().is_none());
        let failures = self
            .dial_failures
            .lock()
            .expect("mesh QUIC dial failures lock poisoned");
        let now = Instant::now();
        let mut list = Vec::new();
        for peer in peers.snapshot().iter() {
            if self.node_id >= peer.node_id {
                continue;
            }
            for &channel in &self.active_channels {
                let key = (Cow::Borrowed(peer.node_id.as_str()), channel);
                let due = failures.get(&key).map(|f| f.retry_at);
                if conns.contains_key(&key)
                    || due.is_some_and(|at| at > now)
                    || active
                        .values()
                        .any(|(id, ch)| id == &peer.node_id && *ch == channel)
                {
                    continue;
                }
                list.push((due, peer.node_id.clone(), channel));
            }
        }
        drop(failures);
        drop(conns);
        // New channels precede retries; older retries get the next free slots.
        list.sort_by_key(|(due, _, _)| *due);
        list
    }

    fn record_dial_failure(&self, peer_id: &str, channel: ChannelKind) {
        let mut failures = self
            .dial_failures
            .lock()
            .expect("mesh QUIC dial failures lock poisoned");
        let key = (Cow::Owned(peer_id.to_owned()), channel);
        let delay = failures
            .get(&key)
            .map_or(BASE_DIAL_BACKOFF, |f| f.delay.saturating_mul(2))
            .min(MAX_DIAL_BACKOFF);
        let jitter = Duration::from_millis(rand::random::<u64>() % 200);
        failures.insert(
            key,
            DialFailure {
                delay,
                retry_at: Instant::now() + delay + jitter,
            },
        );
    }

    fn establish(
        self: &Arc<Self>,
        connection: Connection,
        expected: Option<(&PeerDescriptor, ChannelKind)>,
        peers: &PeerDirectory,
        quality: &QualityTracker,
        rpc_handler: &Arc<dyn RpcHandler>,
        relay_handler: &Arc<dyn RelayHandler>,
    ) {
        let cert_der = connection
            .peer_identity()
            .and_then(|id| id.downcast::<Vec<CertificateDer<'static>>>().ok())
            .and_then(|certs| certs.first().map(|c| c.as_ref().to_vec()));
        let channel = negotiated_channel(&connection);
        let Some((cert_der, channel)) = cert_der.zip(channel) else {
            connection.close(0u32.into(), b"missing mesh QUIC identity or ALPN");
            return;
        };
        let Some(peer) = peers.peer_by_cert(&cert_der) else {
            connection.close(0u32.into(), b"unauthorized mesh QUIC peer");
            return;
        };
        if let Some((exp_peer, exp_channel)) = expected {
            if exp_peer.node_id != peer.node_id || exp_channel != channel {
                connection.close(0u32.into(), b"mismatched mesh QUIC target");
                return;
            }
        }
        // Only reject cross-sided duplicate if NEITHER side matches initiator direction while an active conn exists;
        // on reconnection, allow replacing an old connection gracefully so half-open zombies never blackhole links!
        if expected.is_none()
            && self.node_id < peer.node_id
            && self.is_connected(&peer.node_id, channel)
        {
            connection.close(
                0u32.into(),
                b"mesh QUIC preferred initiator direction active",
            );
            return;
        }

        quality.record_rtt(&peer.node_id, TransportKind::Quic, connection.rtt());

        let old = {
            let mut conns = self.conns.lock().expect("mesh QUIC conns lock poisoned");
            conns.insert(
                (Cow::Owned(peer.node_id.clone()), channel),
                QuicConnEntry {
                    connection: connection.clone(),
                    endpoint: peer.clone(),
                    established_at: Instant::now(),
                    client_permits: Arc::new(Semaphore::new(channel.per_peer_limit())),
                },
            )
        };
        if let Some(old_entry) = old {
            if old_entry.connection.stable_id() != connection.stable_id()
                && old_entry.connection.close_reason().is_none()
            {
                let old_conn = old_entry.connection;
                let drain = channel.drain_timeout();
                tokio::spawn(async move {
                    tokio::time::sleep(drain).await;
                    old_conn.close(0u32.into(), b"mesh QUIC link gracefully replaced");
                });
            }
        }

        // Only clear backoff once connection has survived past initial close race (e.g., 500ms).
        let this = self.clone();
        let backoff_peer = peer.node_id.clone();
        let backoff_conn = connection.clone();
        tokio::spawn(async move {
            tokio::time::sleep(Duration::from_millis(500)).await;
            if backoff_conn.close_reason().is_none() {
                this.dial_failures
                    .lock()
                    .expect("mesh QUIC dial failures lock poisoned")
                    .remove(&(Cow::Owned(backoff_peer), channel));
            }
        });

        let serve_self = self.clone();
        let serve_peer = peer.node_id;
        let rpc_handler = rpc_handler.clone();
        let relay_handler = relay_handler.clone();
        tokio::spawn(async move {
            serve_self
                .serve_connection(serve_peer, channel, connection, rpc_handler, relay_handler)
                .await;
        });
    }

    async fn serve_connection(
        self: Arc<Self>,
        peer_id: String,
        channel: ChannelKind,
        connection: Connection,
        rpc_handler: Arc<dyn RpcHandler>,
        relay_handler: Arc<dyn RelayHandler>,
    ) {
        let peer_limit = Arc::new(Semaphore::new(channel.per_peer_limit()));
        while let Ok((send, mut recv)) = connection.accept_bi().await {
            let Ok(permit) = peer_limit.clone().try_acquire_owned() else {
                drop((send, recv));
                continue;
            };
            let peer_id = peer_id.clone();
            let rpc_handler = rpc_handler.clone();
            let relay_handler = relay_handler.clone();
            tokio::spawn(async move {
                let _permit = permit;
                let deadline = tokio::time::Instant::now() + HEADER_TIMEOUT;
                let Ok(Ok(prefix)) = timeout_at(deadline, recv.read_u8()).await else {
                    return;
                };
                if channel == ChannelKind::CacheRpc && prefix == RPC_STREAM_PREFIX {
                    if let Err(error) = handle_quic_rpc(peer_id, send, recv, rpc_handler).await {
                        tracing::debug!(%error, "mesh QUIC RPC failed");
                    }
                    return;
                }
                if let Err(error) = relay_handler
                    .handle_relay(IncomingRelay {
                        peer_id,
                        channel,
                        prefix,
                        send,
                        recv,
                        deadline,
                    })
                    .await
                {
                    tracing::debug!(%error, "mesh QUIC relay failed");
                }
            });
        }
    }
}

async fn handle_quic_rpc(
    peer_id: String,
    mut send: SendStream,
    mut recv: RecvStream,
    handler: Arc<dyn RpcHandler>,
) -> Result<()> {
    let len = usize::try_from(timeout(HEADER_TIMEOUT, recv.read_u32()).await??)?;
    ensure!(
        (1..=MAX_RPC_WIRE_BYTES).contains(&len),
        "invalid mesh QUIC RPC payload length"
    );
    let mut buf = vec![0u8; len];
    timeout(HEADER_TIMEOUT, recv.read_exact(&mut buf)).await??;
    let wire = WireRpcRequest::decode(buf.as_slice())?;
    let op_timeout = if wire.timeout_ms == 0 {
        Duration::from_secs(5)
    } else {
        Duration::from_millis(u64::from(wire.timeout_ms)).min(Duration::from_secs(30))
    };
    let req = RpcRequest {
        service: wire.service,
        method: wire.method,
        payload: wire.payload,
        metadata: wire.metadata,
    };
    let wire_resp = match timeout(op_timeout, handler.handle_rpc(&peer_id, req)).await {
        Ok(Ok(resp)) => WireRpcResponse {
            payload: resp.payload,
            metadata: resp.metadata,
            error: String::new(),
        },
        Ok(Err(err)) => WireRpcResponse {
            payload: Default::default(),
            metadata: Default::default(),
            error: err.to_string(),
        },
        Err(_) => WireRpcResponse {
            payload: Default::default(),
            metadata: Default::default(),
            error: "RPC handler timed out".to_owned(),
        },
    };
    let encoded = wire_resp.encode_to_vec();
    send.write_u32(u32::try_from(encoded.len())?).await?;
    send.write_all(&encoded).await?;
    send.finish()?;
    Ok(())
}

#[async_trait]
impl MeshTransport for QuicTransport {
    fn kind(&self) -> TransportKind {
        TransportKind::Quic
    }

    fn local_port(&self) -> u16 {
        self.port
    }

    fn is_connected(&self, peer_id: &str, channel: ChannelKind) -> bool {
        self.with_live_connection(peer_id, channel, |_| ())
            .is_some()
    }

    fn connected_peers(&self) -> Vec<(String, Duration)> {
        self.conns
            .lock()
            .expect("mesh QUIC conns lock poisoned")
            .iter()
            .filter(|((_, _), entry)| entry.connection.close_reason().is_none())
            .map(|((id, _), entry)| (id.to_string(), entry.connection.rtt()))
            .collect()
    }

    async fn sync_peers(&self, identity: &NodeIdentity, peers: &PeerDirectory) -> Result<()> {
        let certs = peers.certificates();
        let config = if certs.is_empty() {
            None
        } else {
            Some(identity.quic_server_config(certs.into_iter())?)
        };
        self.endpoint.set_server_config(config);

        let identity_changed = {
            let mut last = self
                .last_identity_sha256
                .lock()
                .expect("mesh QUIC identity lock poisoned");
            let changed = !last.is_empty() && *last != identity.cert_sha256();
            if *last != identity.cert_sha256() {
                *last = identity.cert_sha256().to_owned();
            }
            changed
        };

        let active_peers: HashMap<String, PeerDescriptor> = peers
            .peers()
            .into_iter()
            .map(|p| (p.node_id.clone(), p))
            .collect();

        let mut to_drain = Vec::new();
        let mut to_close_now = Vec::new();
        {
            let mut conns = self.conns.lock().expect("mesh QUIC conns lock poisoned");
            conns.retain(|(id, channel), entry| {
                let peer_still_member = active_peers.contains_key(id.as_ref());
                let keep = !identity_changed
                    && self.active_channels.contains(channel)
                    && active_peers
                        .get(id.as_ref())
                        .is_some_and(|p| p == &entry.endpoint)
                    && entry.connection.close_reason().is_none();
                if !keep {
                    if !peer_still_member {
                        to_close_now.push(entry.connection.clone());
                    } else {
                        to_drain.push((*channel, entry.connection.clone()));
                    }
                }
                keep
            });
        }
        for conn in to_close_now {
            if conn.close_reason().is_none() {
                conn.close(0u32.into(), b"mesh peer removed");
            }
        }
        for (channel, conn) in to_drain {
            if conn.close_reason().is_none() {
                let drain = channel.drain_timeout();
                tokio::spawn(async move {
                    tokio::time::sleep(drain).await;
                    conn.close(0u32.into(), b"mesh QUIC membership changed");
                });
            }
        }
        self.dial_failures
            .lock()
            .expect("mesh QUIC dial failures lock poisoned")
            .retain(|(id, channel), _| {
                self.active_channels.contains(channel) && active_peers.contains_key(id.as_ref())
            });
        self.dial_notify.notify_one();
        Ok(())
    }

    async fn revoke(&self) {
        self.endpoint.set_server_config(None);
        let mut conns = self.conns.lock().expect("mesh QUIC conns lock poisoned");
        for (_, entry) in conns.drain() {
            entry
                .connection
                .close(0u32.into(), b"mesh membership revoked");
        }
        self.dial_failures
            .lock()
            .expect("mesh QUIC dial failures lock poisoned")
            .clear();
    }

    async fn invoke_rpc(
        &self,
        peer_id: &str,
        channel: ChannelKind,
        request: RpcRequest,
        op_timeout: Duration,
    ) -> Result<RpcResponse, MeshError> {
        let (conn, permits) = self
            .connection(peer_id, channel)
            .ok_or_else(|| MeshError::PeerDisconnected(peer_id.to_owned()))?;
        let _permit = permits
            .try_acquire_owned()
            .map_err(|_| MeshError::CapacityExhausted(format!("QUIC client limit on {peer_id}")))?;
        let wire = WireRpcRequest {
            service: request.service,
            method: request.method,
            payload: request.payload,
            metadata: request.metadata,
            timeout_ms: op_timeout.as_millis().min(u32::MAX as u128) as u32,
        };
        let encoded = wire.encode_to_vec();
        if encoded.len() > MAX_RPC_WIRE_BYTES {
            return Err(MeshError::InvalidRoute("RPC request exceeds limit".to_owned()));
        }
        let len_u32 = u32::try_from(encoded.len()).context("RPC length overflow")?;
        let fut = async {
            let (mut send, mut recv) = conn.open_bi().await?;
            send.write_u8(RPC_STREAM_PREFIX).await?;
            send.write_u32(len_u32).await?;
            send.write_all(&encoded).await?;
            send.finish()?;
            let resp_len = usize::try_from(recv.read_u32().await?)?;
            ensure!(
                resp_len <= MAX_RPC_WIRE_BYTES,
                "RPC response exceeds limit"
            );
            let mut resp_buf = vec![0u8; resp_len];
            recv.read_exact(&mut resp_buf).await?;
            let resp = WireRpcResponse::decode(resp_buf.as_slice())?;
            Ok::<_, anyhow::Error>(resp)
        };
        let resp = match timeout(op_timeout, fut).await {
            Ok(Ok(resp)) => resp,
            Ok(Err(err)) => return Err(MeshError::Internal(err)),
            Err(_) => return Err(MeshError::Timeout),
        };
        if !resp.error.is_empty() {
            return Err(MeshError::Remote(resp.error));
        }
        Ok(RpcResponse {
            payload: resp.payload,
            metadata: resp.metadata,
        })
    }

    async fn open_relay(
        &self,
        peer_id: &str,
        channel: ChannelKind,
        prefix: u8,
        op_timeout: Duration,
    ) -> Result<RelayStream, MeshError> {
        let (conn, permits) = self
            .connection(peer_id, channel)
            .ok_or_else(|| MeshError::PeerDisconnected(peer_id.to_owned()))?;
        let permit = permits
            .try_acquire_owned()
            .map_err(|_| MeshError::CapacityExhausted(format!("QUIC relay limit on {peer_id}")))?;
        let fut = async {
            let (mut send, recv) = conn.open_bi().await?;
            send.write_u8(prefix).await?;
            Ok::<_, anyhow::Error>(RelayStream::new(send, recv, permit))
        };
        match timeout(op_timeout, fut).await {
            Ok(Ok(stream)) => Ok(stream),
            Ok(Err(err)) => Err(MeshError::Internal(err)),
            Err(_) => Err(MeshError::Timeout),
        }
    }

    async fn probe_rtt(&self, peer_id: &str, _timeout: Duration) -> Option<Duration> {
        for &channel in &self.active_channels {
            if let Some((conn, _)) = self.connection(peer_id, channel) {
                return Some(conn.rtt());
            }
        }
        None
    }

    async fn run(
        self: Arc<Self>,
        identity: Arc<std::sync::RwLock<Arc<NodeIdentity>>>,
        peers: Arc<PeerDirectory>,
        quality: Arc<QualityTracker>,
        rpc_handler: Arc<dyn RpcHandler>,
        relay_handler: Arc<dyn RelayHandler>,
    ) {
        let accept_self = self.clone();
        let accept_peers = peers.clone();
        let accept_quality = quality.clone();
        let accept_rpc = rpc_handler.clone();
        let accept_relay = relay_handler.clone();
        let accept_task = tokio::spawn(async move {
            let handshakes = Arc::new(Semaphore::new(MAX_INBOUND_HANDSHAKES));
            while let Some(incoming) = accept_self.endpoint.accept().await {
                if !accept_peers.is_allowed_ip(incoming.remote_address().ip()) {
                    incoming.refuse();
                    continue;
                }
                if !incoming.remote_address_validated() {
                    if let Err(error) = incoming.retry() {
                        tracing::debug!(%error, "could not send QUIC Retry");
                    }
                    continue;
                }
                let Ok(permit) = handshakes.clone().try_acquire_owned() else {
                    incoming.refuse();
                    continue;
                };
                let transport = accept_self.clone();
                let peers = accept_peers.clone();
                let quality = accept_quality.clone();
                let rpc = accept_rpc.clone();
                let relay = accept_relay.clone();
                tokio::spawn(async move {
                    let _permit = permit;
                    if let Ok(Ok(conn)) = timeout(CONNECT_TIMEOUT, incoming).await {
                        transport.establish(conn, None, &peers, &quality, &rpc, &relay);
                    }
                });
            }
        });

        let dial_self = self.clone();
        let dial_identity = identity.clone();
        let dial_peers = peers.clone();
        let dial_quality = quality.clone();
        let dial_rpc = rpc_handler.clone();
        let dial_relay = relay_handler.clone();
        let dial_task = tokio::spawn(async move {
            let dial = |peer: PeerDescriptor, channel| {
                let transport = dial_self.clone();
                let dial_id = dial_identity.clone();
                let peers = dial_peers.clone();
                let quality = dial_quality.clone();
                let rpc = dial_rpc.clone();
                let relay = dial_relay.clone();
                async move {
                    let identity = dial_id
                        .read()
                        .expect("mesh QUIC identity lock poisoned")
                        .clone();
                    let Ok(cfg) = identity.quic_client_config(&peer.certificate_der, channel)
                    else {
                        return;
                    };
                    let Ok(connecting) =
                        transport
                            .endpoint
                            .connect_with(cfg, peer.quic_addr, SERVER_NAME)
                    else {
                        transport.record_dial_failure(&peer.node_id, channel);
                        return;
                    };
                    match timeout(CONNECT_TIMEOUT, connecting).await {
                        Ok(Ok(conn)) => {
                            transport.establish(
                                conn,
                                Some((&peer, channel)),
                                &peers,
                                &quality,
                                &rpc,
                                &relay,
                            );
                        }
                        _ => {
                            transport.record_dial_failure(&peer.node_id, channel);
                        }
                    }
                }
            };

            let mut tasks = tokio::task::JoinSet::new();
            let mut active = HashMap::new();
            loop {
                let mut pending = dial_self.pending_dials(&dial_peers, &active).into_iter();
                let jitter_ms = rand::random::<u64>() % 150 + 200;
                let refresh = tokio::time::Instant::now() + Duration::from_millis(jitter_ms);
                loop {
                    // Refill the first free slot, even if another handshake stalls.
                    while tasks.len() < MAX_DIAL_CONCURRENCY {
                        let Some((_, peer_id, channel)) = pending.next() else {
                            break;
                        };
                        let Some(peer) = dial_peers.get(&peer_id) else {
                            continue;
                        };
                        if dial_self.is_connected(&peer_id, channel) {
                            continue;
                        }
                        let job = tasks.spawn(dial(peer, channel));
                        active.insert(job.id(), (peer_id, channel));
                    }
                    tokio::select! {
                        _ = tokio::time::sleep_until(refresh) => break,
                        _ = dial_self.dial_notify.notified() => break,
                        Some(result) = tasks.join_next_with_id(), if !tasks.is_empty() => {
                            let id = result.map(|(id, ())| id).unwrap_or_else(|e| e.id());
                            active.remove(&id);
                        }
                    }
                }
            }
        });

        let rtt_self = self.clone();
        let rtt_quality = quality.clone();
        let rtt_task = tokio::spawn(async move {
            loop {
                for (peer_id, rtt) in rtt_self.connected_peers() {
                    rtt_quality.record_rtt(&peer_id, TransportKind::Quic, rtt);
                }
                tokio::time::sleep(PROBE_INTERVAL).await;
            }
        });

        let _ = tokio::join!(accept_task, dial_task, rtt_task);
    }
}

impl Drop for QuicTransport {
    fn drop(&mut self) {
        self.endpoint.close(0u32.into(), b"mesh QUIC endpoint closed");
    }
}

fn negotiated_channel(connection: &Connection) -> Option<ChannelKind> {
    let handshake = connection
        .handshake_data()?
        .downcast::<quinn::crypto::rustls::HandshakeData>()
        .ok()?;
    ChannelKind::from_alpn(handshake.protocol.as_deref()?)
}

fn bind_udp_dual_stack(port: u16) -> io::Result<Socket> {
    if let Ok(socket) = try_bind_udp(SocketAddr::from((Ipv6Addr::UNSPECIFIED, port)), true) {
        return Ok(socket);
    }
    try_bind_udp(SocketAddr::from((Ipv4Addr::UNSPECIFIED, port)), false)
}

fn try_bind_udp(address: SocketAddr, dual_stack: bool) -> io::Result<Socket> {
    let socket = Socket::new(
        Domain::for_address(address),
        Type::DGRAM,
        Some(Protocol::UDP),
    )?;
    if dual_stack {
        socket.set_only_v6(false)?;
    }
    let _ = socket.set_recv_buffer_size(UDP_BUFFER_BYTES);
    let _ = socket.set_send_buffer_size(UDP_BUFFER_BYTES);
    socket.bind(&address.into())?;
    Ok(socket)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{peer_entry_for_test, Mesh, MeshConfig, NoopRelayHandler, NoopRpcHandler};

    #[tokio::test]
    async fn directory_update_dials_a_new_peer_before_a_slow_handshake_times_out() -> Result<()> {
        let cfg = MeshConfig {
            bind_grpc: false,
            ..MeshConfig::default()
        };
        let a = Mesh::bind("a", 0, cfg.clone())?;
        let b = Mesh::bind("b", 0, cfg.clone())?;
        let c = Mesh::bind("c", 0, cfg)?;
        let silent = tokio::net::UdpSocket::bind("127.0.0.1:0").await?;
        let mut stalled = peer_entry_for_test(&b)?;
        stalled.address = silent.local_addr()?;
        a.reconcile_peers(vec![stalled.clone()]).await?;
        c.reconcile_peers(vec![peer_entry_for_test(&a)?]).await?;
        for node in [&a, &c] {
            tokio::spawn(
                node.clone()
                    .run(Arc::new(NoopRpcHandler), Arc::new(NoopRelayHandler)),
            );
        }

        // Add C only once a handshake to B is actually in flight.
        timeout(CONNECT_TIMEOUT, silent.recv(&mut [0; 2048])).await??;
        a.reconcile_peers(vec![stalled, peer_entry_for_test(&c)?])
            .await?;
        let quic = a.quic.as_ref().unwrap();
        timeout(CONNECT_TIMEOUT / 2, async {
            while !quic.is_connected("c", ChannelKind::ComputeRelay)
                || !quic.is_connected("c", ChannelKind::TunnelRelay)
            {
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
        })
        .await?;
        Ok(())
    }

    #[tokio::test]
    async fn closed_channel_is_ineligible_before_cleanup_and_rejoins_with_new_permits() {
        let cfg = MeshConfig {
            cache_transport: TransportKind::Quic,
            bind_grpc: false,
            ..MeshConfig::default()
        };
        let a = Mesh::bind("a", 0, cfg.clone()).unwrap();
        let b = Mesh::bind("b", 0, cfg).unwrap();
        for (node, peer) in [(&a, &b), (&b, &a)] {
            node.reconcile_peers(vec![peer_entry_for_test(peer).unwrap()])
                .await
                .unwrap();
            tokio::spawn(
                node.clone()
                    .run(Arc::new(NoopRpcHandler), Arc::new(NoopRelayHandler)),
            );
        }
        let transport = a.quic.as_ref().unwrap();
        let channel = ChannelKind::ComputeRelay;
        let wait_live = || async {
            timeout(Duration::from_secs(6), async {
                while !transport.is_connected("b", channel)
                    || !transport.is_connected("b", ChannelKind::TunnelRelay)
                {
                    tokio::time::sleep(Duration::from_millis(10)).await;
                }
                transport.connection("b", channel).unwrap()
            })
            .await
            .unwrap()
        };
        let (old, permits) = wait_live().await;
        // On this single-threaded runtime the dialer has not yet pruned the closed entry.
        old.close(0u32.into(), b"test");
        assert!(!transport.is_connected("b", channel));
        assert!(transport.connection("b", channel).is_none());
        assert!(transport.is_connected("b", ChannelKind::TunnelRelay));

        let (new, fresh) = wait_live().await;
        assert_ne!(old.stable_id(), new.stable_id());
        assert!(!Arc::ptr_eq(&permits, &fresh));
    }
}
