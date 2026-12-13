use super::{
    ChannelKind, MeshTransport, RelayHandler, RelayStream, RpcHandler, RpcRequest, RpcResponse,
    TransportKind, WirePing, WireRpcRequest, WireRpcResponse,
};
use crate::{
    error::MeshError,
    identity::{NodeIdentity, PeerDescriptor, PeerDirectory, SERVER_NAME},
    quality::QualityTracker,
};
use anyhow::{Context, Result};
use async_trait::async_trait;
use futures_util::FutureExt;
use http::uri::PathAndQuery;
use hyper_util::rt::TokioIo;
use socket2::{Domain, Protocol, Socket, Type};
use std::{
    borrow::Cow,
    collections::HashMap,
    convert::Infallible,
    future::Future,
    io,
    net::{Ipv4Addr, Ipv6Addr, SocketAddr},
    pin::Pin,
    sync::{
        atomic::{AtomicBool, AtomicU64, Ordering},
        Arc, Mutex, RwLock,
    },
    task::{Context as TaskContext, Poll},
    time::{Duration, Instant},
};
use tokio::{
    io::{AsyncRead, AsyncWrite, ReadBuf},
    net::{TcpListener, TcpStream},
    sync::{mpsc, oneshot, Notify, Semaphore},
    time::{timeout, timeout_at},
};
use tokio_rustls::{server::TlsStream, TlsAcceptor, TlsConnector};
use tokio_stream::wrappers::ReceiverStream;
use tonic::{
    body::Body,
    codec::ProstCodec,
    server::NamedService,
    transport::{server::Connected, Channel, Endpoint, Server},
    Request, Response, Status,
};
use tower::Service;
use tower_service::Service as TowerService;

const MAX_INBOUND_HANDSHAKES: usize = 32;
const MAX_CONCURRENT_SERVER_RPCS: usize = 128;
const CONNECT_TIMEOUT: Duration = Duration::from_secs(2);
const PROBE_INTERVAL: Duration = Duration::from_secs(5);
const PROBE_TIMEOUT: Duration = Duration::from_secs(1);
const H2_STREAM_WINDOW: u32 = 2 << 20;
const H2_CONN_WINDOW: u32 = 16 << 20;
const MAX_RPC_MESSAGE_BYTES: usize = 2 << 20;

#[derive(Clone, Debug)]
struct PeerConnectInfo {
    node_id: String,
    cert_sha256: String,
    #[allow(dead_code)]
    remote_addr: SocketAddr,
}

struct InboundConn {
    id: u64,
    cert_sha256: String,
    _cancel_tx: oneshot::Sender<()>,
}

struct InboundConnCleanup {
    inbound_conns: Arc<Mutex<HashMap<String, Vec<InboundConn>>>>,
    node_id: String,
    id: u64,
}

impl Drop for InboundConnCleanup {
    fn drop(&mut self) {
        let mut inbound = self
            .inbound_conns
            .lock()
            .expect("mesh gRPC inbound conns lock poisoned");
        if let Some(list) = inbound.get_mut(&self.node_id) {
            list.retain(|conn| conn.id != self.id);
            if list.is_empty() {
                inbound.remove(&self.node_id);
            }
        }
    }
}

struct AuthorizedTlsStream {
    inner: TlsStream<TcpStream>,
    info: PeerConnectInfo,
    cancel_rx: oneshot::Receiver<()>,
    revoked: bool,
    _cleanup: InboundConnCleanup,
}

impl AuthorizedTlsStream {
    fn check_revoked(&mut self, cx: &mut TaskContext<'_>) -> io::Result<()> {
        if self.revoked {
            return Err(io::Error::new(
                io::ErrorKind::ConnectionReset,
                "mesh peer authorization revoked",
            ));
        }
        if Pin::new(&mut self.cancel_rx).poll(cx).is_ready() {
            self.revoked = true;
            return Err(io::Error::new(
                io::ErrorKind::ConnectionReset,
                "mesh peer authorization revoked",
            ));
        }
        Ok(())
    }
}

impl AsyncRead for AuthorizedTlsStream {
    fn poll_read(
        mut self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        if let Err(err) = self.check_revoked(cx) {
            return Poll::Ready(Err(err));
        }
        Pin::new(&mut self.inner).poll_read(cx, buf)
    }
}

impl AsyncWrite for AuthorizedTlsStream {
    fn poll_write(
        mut self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &[u8],
    ) -> Poll<io::Result<usize>> {
        if let Err(err) = self.check_revoked(cx) {
            return Poll::Ready(Err(err));
        }
        Pin::new(&mut self.inner).poll_write(cx, buf)
    }

    fn poll_flush(mut self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        if let Err(err) = self.check_revoked(cx) {
            return Poll::Ready(Err(err));
        }
        Pin::new(&mut self.inner).poll_flush(cx)
    }

    fn poll_shutdown(mut self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        if let Err(err) = self.check_revoked(cx) {
            return Poll::Ready(Err(err));
        }
        Pin::new(&mut self.inner).poll_shutdown(cx)
    }
}

impl Connected for AuthorizedTlsStream {
    type ConnectInfo = PeerConnectInfo;

    fn connect_info(&self) -> Self::ConnectInfo {
        self.info.clone()
    }
}

#[derive(Clone)]
struct PinnedTlsConnector {
    addr: SocketAddr,
    tls: Arc<rustls::ClientConfig>,
}

impl TowerService<http::Uri> for PinnedTlsConnector {
    type Response = TokioIo<tokio_rustls::client::TlsStream<TcpStream>>;
    type Error = io::Error;
    type Future = Pin<Box<dyn Future<Output = Result<Self::Response, Self::Error>> + Send>>;

    fn poll_ready(&mut self, _cx: &mut TaskContext<'_>) -> Poll<Result<(), Self::Error>> {
        Poll::Ready(Ok(()))
    }

    fn call(&mut self, _uri: http::Uri) -> Self::Future {
        let addr = self.addr;
        let tls = self.tls.clone();
        Box::pin(async move {
            let tcp = timeout(CONNECT_TIMEOUT, TcpStream::connect(addr))
                .await
                .map_err(|_| io::Error::new(io::ErrorKind::TimedOut, "gRPC TCP connect timeout"))??;
            tcp.set_nodelay(true)?;
            let server_name = rustls::pki_types::ServerName::try_from(SERVER_NAME.to_owned())
                .map_err(|err| io::Error::new(io::ErrorKind::InvalidInput, err))?;
            let connector = TlsConnector::from(tls);
            let stream = timeout(CONNECT_TIMEOUT, connector.connect(server_name, tcp))
                .await
                .map_err(|_| io::Error::new(io::ErrorKind::TimedOut, "gRPC TLS handshake timeout"))??;
            Ok(TokioIo::new(stream))
        })
    }
}

struct ClientEntry {
    channel: Channel,
    endpoint: PeerDescriptor,
    identity_sha256: String,
    permits: Arc<Semaphore>,
    warmed: Arc<AtomicBool>,
}

/// gRPC over HTTP/2 + mTLS transport implementing [`MeshTransport`].
pub struct GrpcTransport {
    port: u16,
    active_channels: Vec<ChannelKind>,
    listener: Mutex<Option<TcpListener>>,
    server_tls: RwLock<Option<Arc<rustls::ServerConfig>>>,
    server_active: Arc<AtomicBool>,
    inbound_conns: Arc<Mutex<HashMap<String, Vec<InboundConn>>>>,
    next_inbound_id: Arc<AtomicU64>,
    // Store owned IDs and borrow them for lookup without allocating a temporary String.
    clients: Mutex<HashMap<(Cow<'static, str>, ChannelKind), ClientEntry>>,
    peer_server_limits: Mutex<HashMap<String, Arc<Semaphore>>>,
    probe_notify: Arc<Notify>,
}

impl GrpcTransport {
    pub fn bind(port: u16, active_channels: Vec<ChannelKind>) -> Result<Self> {
        let listener = bind_tcp_dual_stack(port)?;
        let bound_port = listener.local_addr()?.port();
        Ok(Self {
            port: bound_port,
            active_channels,
            listener: Mutex::new(Some(listener)),
            server_tls: RwLock::new(None),
            server_active: Arc::new(AtomicBool::new(false)),
            inbound_conns: Arc::new(Mutex::new(HashMap::new())),
            next_inbound_id: Arc::new(AtomicU64::new(1)),
            clients: Mutex::new(HashMap::new()),
            peer_server_limits: Mutex::new(HashMap::new()),
            probe_notify: Arc::new(Notify::new()),
        })
    }

    fn is_peer_authorized(&self, peers: &PeerDirectory, info: &PeerConnectInfo) -> bool {
        self.server_active.load(Ordering::Acquire)
            && peers
                .get(&info.node_id)
                .is_some_and(|peer| peer.cert_sha256 == info.cert_sha256)
    }

    fn client_channel(&self, peer_id: &str, channel: ChannelKind) -> Option<(Channel, Arc<Semaphore>)> {
        self.clients
            .lock()
            .expect("mesh gRPC clients lock poisoned")
            .get(&(Cow::Borrowed(peer_id), channel))
            .map(|entry| (entry.channel.clone(), entry.permits.clone()))
    }

    fn probe_target(&self, peer_id: &str) -> Option<(Channel, Arc<AtomicBool>)> {
        let channel = self.probe_channel();
        self.clients
            .lock()
            .expect("mesh gRPC clients lock poisoned")
            .get(&(Cow::Borrowed(peer_id), channel))
            .map(|entry| (entry.channel.clone(), entry.warmed.clone()))
    }

    fn probe_channel(&self) -> ChannelKind {
        self.active_channels
            .first()
            .copied()
            .unwrap_or(ChannelKind::CacheRpc)
    }

    fn peer_server_limit(&self, peer_id: &str) -> Arc<Semaphore> {
        self.peer_server_limits
            .lock()
            .expect("mesh gRPC server limits lock poisoned")
            .entry(peer_id.to_owned())
            .or_insert_with(|| Arc::new(Semaphore::new(ChannelKind::CacheRpc.per_peer_limit())))
            .clone()
    }
}

fn build_channel(identity: &NodeIdentity, peer: &PeerDescriptor) -> Result<Channel> {
    let client_tls = Arc::new(identity.grpc_client_config(&peer.certificate_der)?);
    // Use `http://` as the outer URI scheme because `PinnedTlsConnector` owns the TCP+mTLS handshake
    // directly; this avoids `HttpsUriWithoutTlsSupport` if Cargo unifies `tonic`'s TLS feature.
    let endpoint = Endpoint::from_shared(format!("http://{}:{}", SERVER_NAME, peer.grpc_addr.port()))
        .context("build mesh gRPC endpoint URI")?
        .connect_timeout(CONNECT_TIMEOUT)
        .http2_keep_alive_interval(Duration::from_secs(5))
        .keep_alive_timeout(Duration::from_secs(5))
        .keep_alive_while_idle(true)
        .http2_adaptive_window(true)
        .initial_stream_window_size(Some(H2_STREAM_WINDOW))
        .initial_connection_window_size(Some(H2_CONN_WINDOW))
        .tcp_nodelay(true);
    let connector = PinnedTlsConnector {
        addr: peer.grpc_addr,
        tls: client_tls,
    };
    Ok(endpoint.connect_with_connector_lazy(connector))
}

async fn prepare_rpc(
    client: &mut tonic::client::Grpc<Channel>,
    request: RpcRequest,
    deadline: tokio::time::Instant,
) -> Result<Request<WireRpcRequest>, MeshError> {
    timeout_at(deadline, client.ready())
        .await
        .map_err(|_| MeshError::Timeout)?
        .map_err(|err| MeshError::PeerDisconnected(err.to_string()))?;
    // Readiness can win the same poll as expiry. Never send zero: the
    // receiver interprets it as the default five-second budget.
    let remaining = deadline.saturating_duration_since(tokio::time::Instant::now());
    let timeout_ms = remaining.as_millis().min(u32::MAX as u128) as u32;
    if timeout_ms == 0 {
        return Err(MeshError::Timeout);
    }
    let mut req = Request::new(WireRpcRequest {
        service: request.service,
        method: request.method,
        payload: request.payload,
        metadata: request.metadata,
        timeout_ms,
    });
    req.set_timeout(Duration::from_millis(u64::from(timeout_ms)));
    Ok(req)
}

#[async_trait]
impl MeshTransport for GrpcTransport {
    fn kind(&self) -> TransportKind {
        TransportKind::Grpc
    }

    fn local_port(&self) -> u16 {
        self.port
    }

    fn is_connected(&self, peer_id: &str, channel: ChannelKind) -> bool {
        self.clients
            .lock()
            .expect("mesh gRPC clients lock poisoned")
            .contains_key(&(Cow::Borrowed(peer_id), channel))
    }

    fn connected_peers(&self) -> Vec<(String, Duration)> {
        self.clients
            .lock()
            .expect("mesh gRPC clients lock poisoned")
            .keys()
            .map(|(id, _)| (id.to_string(), Duration::ZERO))
            .collect()
    }

    async fn sync_peers(&self, identity: &NodeIdentity, peers: &PeerDirectory) -> Result<()> {
        let certs = peers.certificates();
        let next_tls = if certs.is_empty() {
            None
        } else {
            Some(Arc::new(identity.grpc_server_config(certs.into_iter())?))
        };
        let is_active = next_tls.is_some();
        *self
            .server_tls
            .write()
            .expect("mesh gRPC server TLS lock poisoned") = next_tls;
        self.server_active.store(is_active, Ordering::Release);

        let active_peers = peers.peers();
        let active_map: HashMap<String, PeerDescriptor> = active_peers
            .into_iter()
            .map(|p| (p.node_id.clone(), p))
            .collect();

        // Drop unauthorized or certificate-rotated inbound streams so revoked peers cannot reuse
        // an existing HTTP/2 keepalive connection.
        self.inbound_conns
            .lock()
            .expect("mesh gRPC inbound conns lock poisoned")
            .retain(|id, list| {
                if let Some(peer) = active_map.get(id) {
                    list.retain(|conn| conn.cert_sha256 == peer.cert_sha256);
                    !list.is_empty()
                } else {
                    false
                }
            });

        // Stage replacements, then publish removals and new channels together.
        let identity_sha256 = identity.cert_sha256().to_owned();
        let mut new_channels = Vec::new();
        {
            let clients = self.clients.lock().expect("mesh gRPC clients lock poisoned");
            for (id, peer) in &active_map {
                for &channel in &self.active_channels {
                    let key = (Cow::Borrowed(id.as_str()), channel);
                    let unchanged = clients.get(&key).is_some_and(|existing| {
                        &existing.endpoint == peer && existing.identity_sha256 == identity_sha256
                    });
                    if !unchanged {
                        match build_channel(identity, peer) {
                            Ok(ch) => new_channels.push((id.clone(), channel, peer.clone(), ch)),
                            Err(err) => {
                                tracing::warn!(peer_id = %id, %err, "build mesh gRPC channel failed");
                            }
                        }
                    }
                }
            }
        }

        let mut clients = self.clients.lock().expect("mesh gRPC clients lock poisoned");
        clients.retain(|(id, channel), entry| {
            self.active_channels.contains(channel)
                && entry.identity_sha256 == identity_sha256
                && active_map
                    .get(id.as_ref())
                    .is_some_and(|p| p == &entry.endpoint)
        });
        for (id, kind, peer, channel) in new_channels {
            clients.insert(
                (Cow::Owned(id), kind),
                ClientEntry {
                    channel,
                    endpoint: peer,
                    identity_sha256: identity_sha256.clone(),
                    permits: Arc::new(Semaphore::new(kind.per_peer_limit())),
                    warmed: Arc::new(AtomicBool::new(false)),
                },
            );
        }
        drop(clients);

        self.peer_server_limits
            .lock()
            .expect("mesh gRPC server limits lock poisoned")
            .retain(|id, _| active_map.contains_key(id));
        self.probe_notify.notify_one();
        Ok(())
    }

    async fn revoke(&self) {
        self.server_active.store(false, Ordering::Release);
        *self
            .server_tls
            .write()
            .expect("mesh gRPC server TLS lock poisoned") = None;
        self.inbound_conns
            .lock()
            .expect("mesh gRPC inbound conns lock poisoned")
            .clear();
        self.clients
            .lock()
            .expect("mesh gRPC clients lock poisoned")
            .clear();
        self.peer_server_limits
            .lock()
            .expect("mesh gRPC server limits lock poisoned")
            .clear();
    }

    async fn invoke_rpc(
        &self,
        peer_id: &str,
        channel: ChannelKind,
        request: RpcRequest,
        op_timeout: Duration,
    ) -> Result<RpcResponse, MeshError> {
        let (chan, permits) = self
            .client_channel(peer_id, channel)
            .ok_or_else(|| MeshError::PeerDisconnected(peer_id.to_owned()))?;
        let _permit = permits
            .try_acquire_owned()
            .map_err(|_| MeshError::CapacityExhausted(format!("gRPC client limit on {peer_id}")))?;
        let mut client = tonic::client::Grpc::new(chan)
            .max_decoding_message_size(MAX_RPC_MESSAGE_BYTES)
            .max_encoding_message_size(MAX_RPC_MESSAGE_BYTES);
        // Acquiring a slot in Tonic's send buffer consumes the same RPC budget.
        let deadline = tokio::time::Instant::now() + op_timeout;
        let req = prepare_rpc(&mut client, request, deadline).await?;
        let path = PathAndQuery::from_static("/openflare.mesh.v1.MeshService/Invoke");
        let codec = ProstCodec::<WireRpcRequest, WireRpcResponse>::default();
        let resp = match timeout_at(deadline, client.unary(req, path, codec)).await {
            Ok(Ok(resp)) => resp.into_inner(),
            Ok(Err(status)) => {
                return Err(match status.code() {
                    tonic::Code::DeadlineExceeded => MeshError::Timeout,
                    tonic::Code::ResourceExhausted => {
                        MeshError::CapacityExhausted(status.message().to_owned())
                    }
                    tonic::Code::Unavailable => {
                        MeshError::PeerDisconnected(status.message().to_owned())
                    }
                    _ => MeshError::Remote(status.message().to_owned()),
                });
            }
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
        _peer_id: &str,
        _channel: ChannelKind,
        _prefix: u8,
        _timeout: Duration,
    ) -> Result<RelayStream, MeshError> {
        Err(MeshError::Unsupported(
            "L4 relay streams use QuicTransport".to_owned(),
        ))
    }

    async fn probe_rtt(&self, peer_id: &str, op_timeout: Duration) -> Option<Duration> {
        let (chan, warmed) = self.probe_target(peer_id)?;
        let path = PathAndQuery::from_static("/openflare.mesh.v1.MeshService/Ping");
        let codec = ProstCodec::<WirePing, WirePing>::default();
        let fut = async {
            let mut client = tonic::client::Grpc::new(chan);
            client.ready().await.ok()?;
            // On an un-warmed channel, run an un-timed Ping first so TCP + mTLS + HTTP/2 preface
            // CPU latency does not contaminate the pure network RTT measurement.
            if !warmed.load(Ordering::Relaxed) {
                let mut warm_req = Request::new(WirePing { seq: 0 });
                warm_req.set_timeout(op_timeout);
                client.unary(warm_req, path.clone(), codec.clone()).await.ok()?;
                warmed.store(true, Ordering::Relaxed);
                client.ready().await.ok()?;
            }
            let started = Instant::now();
            let mut req = Request::new(WirePing { seq: 1 });
            req.set_timeout(op_timeout);
            client.unary(req, path, codec).await.ok()?;
            Some(started.elapsed())
        };
        match timeout(op_timeout, fut).await {
            Ok(Some(rtt)) => Some(rtt),
            _ => {
                warmed.store(false, Ordering::Relaxed);
                None
            }
        }
    }

    async fn run(
        self: Arc<Self>,
        _identity: Arc<RwLock<Arc<NodeIdentity>>>,
        peers: Arc<PeerDirectory>,
        quality: Arc<QualityTracker>,
        rpc_handler: Arc<dyn RpcHandler>,
        _relay_handler: Arc<dyn RelayHandler>,
    ) {
        let listener = self
            .listener
            .lock()
            .expect("mesh gRPC listener lock poisoned")
            .take();
        let Some(listener) = listener else {
            return;
        };

        let (tx, rx) = mpsc::channel::<io::Result<AuthorizedTlsStream>>(64);
        let accept_self = self.clone();
        let accept_peers = peers.clone();
        let accept_task = tokio::spawn(async move {
            let handshakes = Arc::new(Semaphore::new(MAX_INBOUND_HANDSHAKES));
            loop {
                let (tcp, addr) = match listener.accept().await {
                    Ok(accepted) => accepted,
                    Err(error) => {
                        tracing::warn!(%error, "mesh gRPC accept error; retrying");
                        tokio::time::sleep(Duration::from_millis(50)).await;
                        continue;
                    }
                };
                if !accept_peers.is_allowed_ip(addr.ip()) {
                    continue;
                }
                let tls_cfg = accept_self
                    .server_tls
                    .read()
                    .expect("mesh gRPC server TLS lock poisoned")
                    .clone();
                let Some(tls_cfg) = tls_cfg else {
                    continue;
                };
                let Ok(permit) = handshakes.clone().try_acquire_owned() else {
                    continue;
                };
                let transport = accept_self.clone();
                let peers = accept_peers.clone();
                let tx = tx.clone();
                tokio::spawn(async move {
                    let _permit = permit;
                    if tcp.set_nodelay(true).is_err() {
                        return;
                    }
                    let Ok(Ok(tls)) =
                        timeout(CONNECT_TIMEOUT, TlsAcceptor::from(tls_cfg).accept(tcp)).await
                    else {
                        return;
                    };
                    let peer = tls
                        .get_ref()
                        .1
                        .peer_certificates()
                        .and_then(|certs| certs.first())
                        .and_then(|cert| peers.peer_by_cert(cert.as_ref()));
                    let Some(peer) = peer else {
                        return;
                    };
                    let info = PeerConnectInfo {
                        node_id: peer.node_id,
                        cert_sha256: peer.cert_sha256,
                        remote_addr: addr,
                    };
                    let stream = {
                        let mut inbound = transport
                            .inbound_conns
                            .lock()
                            .expect("mesh gRPC inbound conns lock poisoned");
                        if !transport.is_peer_authorized(&peers, &info) {
                            return;
                        }
                        let id = transport.next_inbound_id.fetch_add(1, Ordering::Relaxed);
                        let (cancel_tx, cancel_rx) = oneshot::channel();
                        inbound
                            .entry(info.node_id.clone())
                            .or_default()
                            .push(InboundConn {
                                id,
                                cert_sha256: info.cert_sha256.clone(),
                                _cancel_tx: cancel_tx,
                            });
                        AuthorizedTlsStream {
                            inner: tls,
                            cancel_rx,
                            revoked: false,
                            _cleanup: InboundConnCleanup {
                                inbound_conns: transport.inbound_conns.clone(),
                                node_id: info.node_id.clone(),
                                id,
                            },
                            info,
                        }
                    };
                    let _ = tx.send(Ok(stream)).await;
                });
            }
        });

        let svc = MeshGrpcService {
            transport: self.clone(),
            peers: peers.clone(),
            handler: rpc_handler,
        };
        let server_task = Server::builder()
            .concurrency_limit_per_connection(MAX_CONCURRENT_SERVER_RPCS)
            .http2_keepalive_interval(Some(Duration::from_secs(5)))
            .http2_keepalive_timeout(Some(Duration::from_secs(5)))
            .http2_adaptive_window(Some(true))
            .initial_stream_window_size(Some(H2_STREAM_WINDOW))
            .initial_connection_window_size(Some(H2_CONN_WINDOW))
            .max_concurrent_streams(Some(64))
            .add_service(svc)
            .serve_with_incoming(ReceiverStream::new(rx));

        let probe_self = self.clone();
        let probe_peers = peers.clone();
        let probe_quality = quality.clone();
        let probe_task = tokio::spawn(async move {
            let probe_channel = probe_self.probe_channel();
            loop {
                // Keep only IDs across the await. The full list also schedules peers in cooldown.
                let all_ids: Vec<String> = probe_peers
                    .snapshot()
                    .iter()
                    .filter(|peer| probe_self.is_connected(&peer.node_id, probe_channel))
                    .map(|peer| peer.node_id.clone())
                    .collect();
                let mut tasks = Vec::with_capacity(all_ids.len());
                for id in &all_ids {
                    if probe_quality.in_cooldown(id, TransportKind::Grpc) {
                        continue;
                    }
                    let transport = &probe_self;
                    let quality = &probe_quality;
                    tasks.push(async move {
                        if let Some(rtt) = transport.probe_rtt(id, PROBE_TIMEOUT).await {
                            quality.record_rtt(id, TransportKind::Grpc, rtt);
                        } else if transport.is_connected(id, probe_channel) {
                            quality.record_failure(id, TransportKind::Grpc);
                        }
                    });
                }
                futures_util::future::join_all(tasks).await;
                let sleep_dur =
                    probe_quality.next_probe_delay(&all_ids, TransportKind::Grpc, PROBE_INTERVAL);
                tokio::select! {
                    _ = tokio::time::sleep(sleep_dur) => {}
                    _ = probe_self.probe_notify.notified() => {}
                }
            }
        });

        let _ = tokio::join!(accept_task, server_task, probe_task);
    }
}

#[derive(Clone)]
struct MeshGrpcService {
    transport: Arc<GrpcTransport>,
    peers: Arc<PeerDirectory>,
    handler: Arc<dyn RpcHandler>,
}

impl NamedService for MeshGrpcService {
    const NAME: &'static str = "openflare.mesh.v1.MeshService";
}

impl Service<http::Request<Body>> for MeshGrpcService {
    type Response = http::Response<Body>;
    type Error = Infallible;
    type Future = Pin<Box<dyn Future<Output = Result<Self::Response, Self::Error>> + Send>>;

    fn poll_ready(&mut self, _cx: &mut TaskContext<'_>) -> Poll<Result<(), Self::Error>> {
        Poll::Ready(Ok(()))
    }

    fn call(&mut self, req: http::Request<Body>) -> Self::Future {
        let transport = self.transport.clone();
        let peers = self.peers.clone();
        let handler = self.handler.clone();
        Box::pin(async move {
            let path = req.uri().path().to_owned();
            let connect_info = req.extensions().get::<PeerConnectInfo>().cloned();
            match path.as_str() {
                "/openflare.mesh.v1.MeshService/Ping" => {
                    let codec = ProstCodec::<WirePing, WirePing>::default();
                    let mut grpc = tonic::server::Grpc::new(codec);
                    let svc = PingService {
                        connect_info,
                        transport,
                        peers,
                    };
                    Ok(grpc.unary(svc, req).await)
                }
                "/openflare.mesh.v1.MeshService/Invoke" => {
                    let codec = ProstCodec::<WireRpcResponse, WireRpcRequest>::default();
                    let mut grpc = tonic::server::Grpc::new(codec)
                        .max_decoding_message_size(MAX_RPC_MESSAGE_BYTES)
                        .max_encoding_message_size(MAX_RPC_MESSAGE_BYTES);
                    let svc = InvokeService {
                        connect_info,
                        transport,
                        peers,
                        handler,
                    };
                    Ok(grpc.unary(svc, req).await)
                }
                _ => {
                    let mut resp = http::Response::new(Body::empty());
                    *resp.status_mut() = http::StatusCode::NOT_FOUND;
                    Ok(resp)
                }
            }
        })
    }
}

struct PingService {
    connect_info: Option<PeerConnectInfo>,
    transport: Arc<GrpcTransport>,
    peers: Arc<PeerDirectory>,
}

impl tonic::server::UnaryService<WirePing> for PingService {
    type Response = WirePing;
    type Future = futures_util::future::Ready<Result<Response<Self::Response>, Status>>;

    fn call(&mut self, req: Request<WirePing>) -> Self::Future {
        let authorized = self
            .connect_info
            .as_ref()
            .is_some_and(|info| self.transport.is_peer_authorized(&self.peers, info));
        if !authorized {
            return futures_util::future::ready(Err(Status::permission_denied(
                "mesh peer authorization revoked",
            )));
        }
        futures_util::future::ready(Ok(Response::new(req.into_inner())))
    }
}

struct InvokeService {
    connect_info: Option<PeerConnectInfo>,
    transport: Arc<GrpcTransport>,
    peers: Arc<PeerDirectory>,
    handler: Arc<dyn RpcHandler>,
}

impl tonic::server::UnaryService<WireRpcRequest> for InvokeService {
    type Response = WireRpcResponse;
    type Future = Pin<Box<dyn Future<Output = Result<Response<Self::Response>, Status>> + Send>>;

    fn call(&mut self, req: Request<WireRpcRequest>) -> Self::Future {
        let connect_info = self.connect_info.clone();
        let transport = self.transport.clone();
        let peers = self.peers.clone();
        let handler = self.handler.clone();
        async move {
            let Some(info) = connect_info.filter(|info| !info.node_id.is_empty()) else {
                return Err(Status::unauthenticated("missing mesh peer certificate"));
            };
            if !transport.is_peer_authorized(&peers, &info) {
                return Err(Status::permission_denied(
                    "mesh peer authorization revoked",
                ));
            }
            let peer_id = info.node_id;
            let permit = transport
                .peer_server_limit(&peer_id)
                .try_acquire_owned()
                .map_err(|_| Status::resource_exhausted("peer RPC limit exceeded"))?;
            let wire = req.into_inner();
            let timeout_budget = if wire.timeout_ms == 0 {
                Duration::from_secs(5)
            } else {
                Duration::from_millis(u64::from(wire.timeout_ms)).min(Duration::from_secs(30))
            };
            let rpc_req = RpcRequest {
                service: wire.service,
                method: wire.method,
                payload: wire.payload,
                metadata: wire.metadata,
            };
            let _permit = permit;
            match timeout(timeout_budget, handler.handle_rpc(&peer_id, rpc_req)).await {
                Ok(Ok(resp)) => Ok(Response::new(WireRpcResponse {
                    payload: resp.payload,
                    metadata: resp.metadata,
                    error: String::new(),
                })),
                Ok(Err(MeshError::CapacityExhausted(msg))) => Err(Status::resource_exhausted(msg)),
                Ok(Err(MeshError::Timeout)) => Err(Status::deadline_exceeded("RPC timed out")),
                Ok(Err(err)) => Ok(Response::new(WireRpcResponse {
                    payload: Default::default(),
                    metadata: Default::default(),
                    error: err.to_string(),
                })),
                Err(_) => Err(Status::deadline_exceeded("RPC handler budget exceeded")),
            }
        }
        .boxed()
    }
}

fn bind_tcp_dual_stack(port: u16) -> io::Result<TcpListener> {
    if let Ok(listener) = try_bind_tcp(SocketAddr::from((Ipv6Addr::UNSPECIFIED, port)), true) {
        return Ok(listener);
    }
    try_bind_tcp(SocketAddr::from((Ipv4Addr::UNSPECIFIED, port)), false)
}

fn try_bind_tcp(address: SocketAddr, dual_stack: bool) -> io::Result<TcpListener> {
    let socket = Socket::new(
        Domain::for_address(address),
        Type::STREAM,
        Some(Protocol::TCP),
    )?;
    socket.set_reuse_address(true)?;
    socket.set_nonblocking(true)?;
    if dual_stack {
        socket.set_only_v6(false)?;
    }
    socket.bind(&address.into())?;
    socket.listen(1024)?;
    let std_listener: std::net::TcpListener = socket.into();
    TcpListener::from_std(std_listener)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{peer_entry_for_test, Mesh, MeshConfig};

    fn request() -> RpcRequest {
        RpcRequest {
            service: "test".into(),
            method: "test".into(),
            payload: Default::default(),
            metadata: Default::default(),
        }
    }

    #[tokio::test]
    async fn late_readiness_only_forwards_whole_milliseconds_still_available() {
        let channel = Endpoint::from_static("http://127.0.0.1:0")
            .buffer_size(1)
            .connect_lazy();
        let mut held = tonic::client::Grpc::new(channel.clone());
        held.ready().await.unwrap();
        let mut client = tonic::client::Grpc::new(channel);
        let deadline = tokio::time::Instant::now() + Duration::from_secs(2);
        let req = {
            let mut queued = Box::pin(prepare_rpc(&mut client, request(), deadline));
            assert!(futures_util::poll!(&mut queued).is_pending());
            tokio::time::sleep(Duration::from_millis(20)).await;
            drop(held);
            queued.await.unwrap()
        };
        let ms = req.get_ref().timeout_ms;
        assert!((1..=1980).contains(&ms));
        let mut expected = Request::new(());
        expected.set_timeout(Duration::from_millis(u64::from(ms)));
        assert_eq!(
            req.metadata().get("grpc-timeout"),
            expected.metadata().get("grpc-timeout")
        );
        for micros in [0, 999] {
            let deadline = tokio::time::Instant::now() + Duration::from_micros(micros);
            assert!(matches!(
                prepare_rpc(&mut client, request(), deadline).await,
                Err(MeshError::Timeout)
            ));
        }
    }

    #[tokio::test]
    async fn grpc_channels_remain_distinct_across_peer_rejoins() {
        let cfg = MeshConfig {
            bind_quic: false,
            compute_transport: TransportKind::Grpc,
            ..MeshConfig::default()
        };
        let a = Mesh::bind("a", 0, cfg.clone()).unwrap();
        let b = Mesh::bind("b", 0, cfg).unwrap();
        let entry = peer_entry_for_test(&b).unwrap();
        a.reconcile_peers(vec![entry.clone()]).await.unwrap();
        let transport = a.grpc.as_ref().unwrap();
        let channel = |kind| transport.client_channel(b.node_id(), kind);
        let (_, cache) = channel(ChannelKind::CacheRpc).unwrap();
        let (_, compute) = channel(ChannelKind::ComputeRelay).unwrap();
        assert!(!Arc::ptr_eq(&cache, &compute));
        assert!(channel(ChannelKind::TunnelRelay).is_none());

        a.reconcile_peers(vec![]).await.unwrap();
        assert!(channel(ChannelKind::CacheRpc).is_none());
        assert!(transport.probe_target(b.node_id()).is_none());
        a.reconcile_peers(vec![entry]).await.unwrap();
        let (_, fresh) = channel(ChannelKind::CacheRpc).unwrap();
        assert!(!Arc::ptr_eq(&cache, &fresh));
        assert!(transport.is_connected(b.node_id(), ChannelKind::CacheRpc));
    }

    #[tokio::test]
    async fn rpc_deadline_covers_waiting_for_channel_capacity() {
        let config = MeshConfig {
            bind_quic: false,
            ..MeshConfig::default()
        };
        let a = Mesh::bind("a", 0, config.clone()).unwrap();
        let b = Mesh::bind("b", 0, config).unwrap();
        a.reconcile_peers(vec![peer_entry_for_test(&b).unwrap()])
            .await
            .unwrap();
        let transport = a.grpc.as_ref().unwrap();
        let kind = ChannelKind::CacheRpc;
        // Hold the only buffer slot without opening a connection.
        let channel = Endpoint::from_shared(format!("http://127.0.0.1:{}", b.grpc_port()))
            .unwrap()
            .buffer_size(1)
            .connect_lazy();
        let mut held = tonic::client::Grpc::new(channel.clone());
        held.ready().await.unwrap();
        let permits = {
            let mut clients = transport.clients.lock().unwrap();
            let entry = clients.get_mut(&(Cow::Borrowed("b"), kind)).unwrap();
            entry.channel = channel;
            entry.permits.clone()
        };
        let result = timeout(
            Duration::from_millis(500),
            transport.invoke_rpc("b", kind, request(), Duration::from_millis(15)),
        )
        .await
        .expect("channel readiness exceeded RPC deadline");
        assert!(matches!(result, Err(MeshError::Timeout)));
        assert_eq!(permits.available_permits(), kind.per_peer_limit());
    }
}
