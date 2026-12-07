//! Opt-in QUIC ingress. Requests re-enter the existing HTTPS Pingora pipeline
//! via a local-only relay so routing, WAF, authentication, rate limiting, and
//! cache policy have one authoritative implementation.
use crate::{
    config::{CertificateKeyRing, SnapshotStore},
    offline_tls::OfflineTls,
};
use anyhow::{anyhow, Context, Result};
use bytes::{Buf, Bytes};
use h3_quinn::Connection as H3Connection;
use http::header::{CONTENT_LENGTH, COOKIE, HOST, TE};
use lru::LruCache;
use openssl::memcmp;
use quinn::{crypto::rustls::QuicServerConfig, Endpoint};
use rustls::{
    pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer},
    server::{ClientHello, ResolvesServerCert},
    sign::CertifiedKey,
};
use std::{
    fmt,
    net::{IpAddr, SocketAddr},
    num::NonZeroUsize,
    sync::{mpsc, Arc, Mutex},
    thread,
    time::Duration,
};
use tokio::{
    sync::{oneshot, watch},
    task::JoinSet,
};

pub(super) const AUTH_HEADER: &str = "x-openflare-internal-h3-auth";
pub(super) const IP_HEADER: &str = "x-openflare-internal-h3-ip";
pub(super) const RAW_TARGET_HEADER: &str = "x-openflare-internal-h3-raw-target";
const MAX_CONNECTIONS: usize = 256;
const MAX_IN_FLIGHT_REQUESTS: usize = 512;
const MAX_REQUEST_BODY: usize = 256 * 1024 * 1024;
const MAX_HEADERS: u64 = 32 * 1024;
const MAX_EAGER_BODY: usize = 64 * 1024;
// Undeclared body lengths cannot be safely forwarded through the existing
// Pingora HTTP/2 -> HTTP/1 origin bridge. Stage them with a global memory cap.
const MAX_UNDECLARED_BODY: usize = 8 * 1024 * 1024;
const STAGING_UNIT: usize = 64 * 1024;
const STAGING_BUDGET: usize = 32 * 1024 * 1024 / STAGING_UNIT;
const BODY_IDLE_TIMEOUT: Duration = Duration::from_secs(30);
const ORIGIN_IDLE_TIMEOUT: Duration = Duration::from_secs(60);
const SHUTDOWN_DRAIN: Duration = Duration::from_secs(8);
const RELAY_CLIENT_CAPACITY: usize = 128;

// A client is isolated by its SNI and the exact installed leaf identity.
// Publishing a rotated certificate allocates a different connection pool,
// so a retired TLS connection cannot be reused for a new snapshot generation.
type ClientKey = (String, String);
struct RelayShared {
    pool: Mutex<LruCache<ClientKey, reqwest::Client>>,
    staged_bytes: Arc<tokio::sync::Semaphore>,
}
type RelayClients = Arc<RelayShared>;

fn clients() -> RelayClients {
    Arc::new(RelayShared {
        pool: Mutex::new(LruCache::new(
            NonZeroUsize::new(RELAY_CLIENT_CAPACITY).unwrap(),
        )),
        staged_bytes: Arc::new(tokio::sync::Semaphore::new(STAGING_BUDGET)),
    })
}

#[derive(Clone)]
struct H3Certificates {
    state: SnapshotStore,
    keys: CertificateKeyRing,
    offline_tls: Option<OfflineTls>,
}

impl fmt::Debug for H3Certificates {
    fn fmt(&self, out: &mut fmt::Formatter<'_>) -> fmt::Result {
        out.write_str("H3Certificates { dynamic: true }")
    }
}

impl ResolvesServerCert for H3Certificates {
    fn resolve(&self, hello: ClientHello<'_>) -> Option<Arc<CertifiedKey>> {
        let server_name = hello.server_name()?;
        let current = self.state.current()?;
        if !current.allows_http2(server_name) {
            return None;
        }
        let (cert_id, cert) = current.certificate_for_host(server_name)?;
        if self
            .offline_tls
            .as_ref()
            .is_some_and(|offline| !offline.allowed(&current, cert))
        {
            return None;
        }
        let private = self.keys.get(cert_id, &cert.cert_sha256)?;
        let key = PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(
            private.private_key_to_pkcs8().ok()?,
        ));
        let signing_key = rustls::crypto::ring::sign::any_supported_type(&key).ok()?;
        let mut chain = Vec::with_capacity(1 + cert.chain.len());
        chain.push(CertificateDer::from(cert.cert.to_der().ok()?));
        for intermediate in &cert.chain {
            chain.push(CertificateDer::from(intermediate.to_der().ok()?));
        }
        Some(Arc::new(CertifiedKey::new(chain, signing_key)))
    }
}

pub(super) struct ServerGuard {
    stop: Option<oneshot::Sender<()>>,
    thread: Option<thread::JoinHandle<()>>,
}

impl Drop for ServerGuard {
    fn drop(&mut self) {
        if let Some(stop) = self.stop.take() {
            let _ = stop.send(());
        }
        if let Some(handle) = self.thread.take() {
            if handle.join().is_err() {
                tracing::error!("HTTP/3 runtime panicked during shutdown");
            }
        }
    }
}

pub(super) fn start(
    udp: SocketAddr,
    tls: SocketAddr,
    state: SnapshotStore,
    keys: CertificateKeyRing,
    offline_tls: Option<OfflineTls>,
    secret: Arc<str>,
    ready: Arc<std::sync::atomic::AtomicBool>,
) -> Result<ServerGuard> {
    anyhow::ensure!(
        tls.ip().is_unspecified() || tls.ip().is_loopback(),
        "HTTP/3 local relay requires HTTPS/TCP to bind to wildcard or loopback"
    );
    let target = SocketAddr::new(
        match tls.ip() {
            IpAddr::V4(ip) if ip.is_unspecified() => std::net::Ipv4Addr::LOCALHOST.into(),
            IpAddr::V6(ip) if ip.is_unspecified() => std::net::Ipv6Addr::LOCALHOST.into(),
            ip => ip,
        },
        tls.port(),
    );
    let crypto = rustls::ServerConfig::builder()
        .with_no_client_auth()
        .with_cert_resolver(Arc::new(H3Certificates {
            state: state.clone(),
            keys,
            offline_tls,
        }));
    let mut crypto = crypto;
    crypto.alpn_protocols = vec![b"h3".to_vec()];
    crypto.max_early_data_size = 0; // 0-RTT replay could bypass request semantics.
    let mut quic = quinn::ServerConfig::with_crypto(Arc::new(QuicServerConfig::try_from(crypto)?));
    // The WAF and rate limits must retain the real address authenticated at
    // connection acceptance. Disable QUIC address migration until the relay
    // can safely update the identity for every in-flight request.
    quic.migration(false);
    let transport = Arc::get_mut(&mut quic.transport).context("shared HTTP/3 transport")?;
    transport.max_concurrent_bidi_streams(128_u32.into());
    transport.max_concurrent_uni_streams(8_u32.into());
    transport.max_idle_timeout(Some(Duration::from_secs(30).try_into()?));
    let (ready_tx, ready_rx) = mpsc::sync_channel::<Result<()>>(1);
    let (stop_tx, stop_rx) = oneshot::channel();
    let handle = thread::Builder::new()
        .name("openflare-http3".into())
        .spawn(move || {
            let runtime = match tokio::runtime::Builder::new_multi_thread()
                .worker_threads(2)
                .enable_all()
                .build()
            {
                Ok(runtime) => runtime,
                Err(error) => {
                    let _ = ready_tx.send(Err(error.into()));
                    return;
                }
            };
            runtime.block_on(async move {
                match bind_endpoint(quic, udp) {
                    Ok(endpoint) => {
                        // This guard clears health even if the QUIC task exits
                        // unexpectedly after having reported startup success.
                        struct Readiness(Arc<std::sync::atomic::AtomicBool>);
                        impl Drop for Readiness {
                            fn drop(&mut self) {
                                self.0.store(false, std::sync::atomic::Ordering::Release);
                            }
                        }
                        let _guard = Readiness(ready.clone());
                        ready.store(true, std::sync::atomic::Ordering::Release);
                        tracing::info!(%udp, "HTTP/3 UDP listener active");
                        let _ = ready_tx.send(Ok(()));
                        serve(endpoint, target, secret, state, clients(), stop_rx).await;
                    }
                    Err(error) => {
                        let _ = ready_tx.send(Err(error.into()));
                    }
                }
            });
        })?;
    let guard = ServerGuard {
        stop: Some(stop_tx),
        thread: Some(handle),
    };
    ready_rx
        .recv_timeout(Duration::from_secs(10))
        .context("HTTP/3 listener startup")??;
    Ok(guard)
}

fn bind_endpoint(config: quinn::ServerConfig, address: SocketAddr) -> std::io::Result<Endpoint> {
    // During Pingora's overlapping hot upgrade, both Edge processes must be
    // able to bind the same UDP port. SO_REUSEPORT is not a guarantee of
    // connection continuity when the kernel redistributes packet hashes;
    // established H3 sessions must tolerate reconnects on binary upgrades.
    let socket = socket2::Socket::new(
        socket2::Domain::for_address(address),
        socket2::Type::DGRAM,
        Some(socket2::Protocol::UDP),
    )?;
    socket.set_reuse_address(true)?;
    socket.set_reuse_port(true)?;
    socket.set_nonblocking(true)?;
    socket.bind(&address.into())?;
    Endpoint::new(
        quinn::EndpointConfig::default(),
        Some(config),
        socket.into(),
        Arc::new(quinn::TokioRuntime),
    )
}

struct IngressContext {
    target: SocketAddr,
    secret: Arc<str>,
    state: SnapshotStore,
    requests: Arc<tokio::sync::Semaphore>,
    relay_clients: RelayClients,
}

async fn serve(
    endpoint: Endpoint,
    target: SocketAddr,
    secret: Arc<str>,
    state: SnapshotStore,
    relay_clients: RelayClients,
    mut stop: oneshot::Receiver<()>,
) {
    let permits = Arc::new(tokio::sync::Semaphore::new(MAX_CONNECTIONS));
    let shared = Arc::new(IngressContext {
        target,
        secret,
        state,
        requests: Arc::new(tokio::sync::Semaphore::new(MAX_IN_FLIGHT_REQUESTS)),
        relay_clients,
    });
    let (draining_tx, draining_rx) = watch::channel(false);
    let mut connections = JoinSet::new();
    loop {
        tokio::select! {
            biased;
            _ = &mut stop => break,
            incoming = endpoint.accept() => {
                let Some(incoming) = incoming else { break; };
                let Ok(permit) = permits.clone().try_acquire_owned() else {
                    incoming.refuse();
                    continue;
                };
                if !incoming.remote_address_validated() {
                    if let Err(error) = incoming.retry() {
                        tracing::debug!(%error, "could not issue HTTP/3 retry token");
                    }
                    continue;
                }
                let peer_ip = incoming.remote_address().ip();
                let context = Arc::clone(&shared);
                let draining = draining_rx.clone();
                connections.spawn(async move {
                    let _permit = permit;
                    if let Err(error) = serve_connection(incoming, peer_ip, context, draining).await {
                        tracing::debug!(%error, "HTTP/3 connection finished with an error");
                    }
                });
            },
            Some(outcome) = connections.join_next(), if !connections.is_empty() => {
                if let Err(error) = outcome {
                    tracing::warn!(%error, "HTTP/3 connection task failed");
                }
            }
        }
    }
    // Stop taking new requests but retain existing QUIC connections while
    // their active HTTP streams finish. GOAWAY is sent per H3 connection.
    let _ = draining_tx.send(true);
    if tokio::time::timeout(SHUTDOWN_DRAIN, async {
        while let Some(outcome) = connections.join_next().await {
            if let Err(error) = outcome {
                tracing::warn!(%error, "HTTP/3 draining task failed");
            }
        }
    })
    .await
    .is_err()
    {
        tracing::warn!("HTTP/3 drain deadline elapsed; aborting active connections");
        connections.abort_all();
        while connections.join_next().await.is_some() {}
    }
    endpoint.close(0_u32.into(), b"server shutdown");
    if tokio::time::timeout(Duration::from_secs(2), endpoint.wait_idle())
        .await
        .is_err()
    {
        tracing::debug!("HTTP/3 idle shutdown deadline exceeded");
    }
}

async fn serve_connection(
    incoming: quinn::Incoming,
    peer_ip: IpAddr,
    context: Arc<IngressContext>,
    mut draining: watch::Receiver<bool>,
) -> Result<()> {
    let conn = incoming.await.context("QUIC handshake")?;
    let sni = conn
        .handshake_data()
        .and_then(|data| data.downcast::<quinn::crypto::rustls::HandshakeData>().ok())
        .and_then(|data| data.server_name)
        .context("HTTP/3 connection has no authenticated SNI")?;
    let sni = Arc::<str>::from(sni);
    let mut h3 = h3::server::builder()
        .max_field_section_size(MAX_HEADERS)
        .build::<_, Bytes>(H3Connection::new(conn))
        .await
        .context("HTTP/3 control streams")?;
    let mut active_requests = JoinSet::new();
    loop {
        tokio::select! {
            biased;
            _ = draining.changed() => {
                let _ = h3.shutdown(0).await;
                break;
            },
            result = h3.accept() => {
                let Some(resolver) = result.context("accept HTTP/3 request")? else { break; };
                let target = context.target;
                let secret = Arc::clone(&context.secret);
                let state = context.state.clone();
                let sni = Arc::clone(&sni);
                let relay_clients = Arc::clone(&context.relay_clients);
                let Ok(permit) = context.requests.clone().try_acquire_owned() else {
                    tracing::warn!("HTTP/3 active request admission limit reached");
                    if let Ok(Ok((_, mut stream))) = tokio::time::timeout(
                        Duration::from_secs(1), resolver.resolve_request()).await {
                        let _ = send_status(&mut stream, http::StatusCode::SERVICE_UNAVAILABLE).await;
                    }
                    continue;
                };
                active_requests.spawn(async move {
                    let _permit = permit;
                    if let Err(error) = forward(resolver, peer_ip, target, secret, state, sni, relay_clients).await {
                        tracing::debug!(%peer_ip, %error, "HTTP/3 request failed");
                    }
                });
            },
            Some(outcome) = active_requests.join_next(), if !active_requests.is_empty() => {
                if let Err(error) = outcome {
                    tracing::warn!(%error, "HTTP/3 request task failed");
                }
            },
        }
    }
    while let Some(outcome) = active_requests.join_next().await {
        if let Err(error) = outcome {
            tracing::warn!(%error, "HTTP/3 draining request failed");
        }
    }
    Ok(())
}

fn hop_by_hop(name: &http::header::HeaderName) -> bool {
    matches!(
        name.as_str(),
        "connection"
            | "keep-alive"
            | "proxy-connection"
            | "upgrade"
            | "transfer-encoding"
            | "trailer"
            | "te"
            | AUTH_HEADER
            | IP_HEADER
            | RAW_TARGET_HEADER
            | "cf-connecting-ip"
            | "x-forwarded-for"
            | "x-real-ip"
            | "host"
    )
}

// HTTP/3 forbids HTTP/1.x connection controls; do not silently drop malformed
// fields. A Host field, if present, must equal the :authority pseudo-header.
fn validate_fields(
    headers: &http::HeaderMap,
    authority: &http::uri::Authority,
) -> std::result::Result<Option<u64>, http::StatusCode> {
    for forbidden in [
        "connection",
        "keep-alive",
        "proxy-connection",
        "transfer-encoding",
        "upgrade",
    ] {
        if headers.contains_key(forbidden) {
            return Err(http::StatusCode::BAD_REQUEST);
        }
    }
    let mut hosts = headers.get_all(HOST).iter();
    if let Some(host) = hosts.next() {
        if hosts.next().is_some()
            || !host
                .to_str()
                .is_ok_and(|value| value.eq_ignore_ascii_case(authority.as_str()))
        {
            return Err(http::StatusCode::BAD_REQUEST);
        }
    }
    if headers.get_all(TE).iter().any(|value| value != "trailers") {
        return Err(http::StatusCode::BAD_REQUEST);
    }
    let mut length = None;
    for header in headers.get_all(CONTENT_LENGTH) {
        let raw = header.to_str().map_err(|_| http::StatusCode::BAD_REQUEST)?;
        for part in raw.split(',') {
            let digits = part.trim();
            if digits.is_empty() || !digits.bytes().all(|byte| byte.is_ascii_digit()) {
                return Err(http::StatusCode::BAD_REQUEST);
            }
            let current = digits
                .parse::<u64>()
                .map_err(|_| http::StatusCode::BAD_REQUEST)?;
            if length.is_some_and(|prior| prior != current) {
                return Err(http::StatusCode::BAD_REQUEST);
            }
            length = Some(current);
        }
    }
    Ok(length)
}

fn relay_client(
    cache: &RelayClients,
    host: &str,
    tls: SocketAddr,
    cert: &crate::config::LoadedCertificate,
) -> Result<reqwest::Client> {
    let key = (host.to_ascii_lowercase(), cert.cert_sha256.clone());
    if let Some(client) = cache
        .pool
        .lock()
        .map_err(|_| anyhow!("HTTP/3 relay cache poisoned"))?
        .get(&key)
        .cloned()
    {
        return Ok(client);
    }
    let root = reqwest::Certificate::from_der(&cert.cert.to_der()?)?;
    let builder = reqwest::Client::builder()
        .add_root_certificate(root)
        .resolve(host, tls)
        .no_proxy()
        .redirect(reqwest::redirect::Policy::none())
        .connect_timeout(Duration::from_secs(3))
        .pool_idle_timeout(Duration::from_secs(30))
        .pool_max_idle_per_host(8);
    // All H3-enabled sites use the existing Pingora H2 listener, preserving
    // streaming semantics without HTTP/1.1 chunked translation.
    let client = builder.http2_prior_knowledge().build()?;
    cache
        .pool
        .lock()
        .map_err(|_| anyhow!("HTTP/3 relay cache poisoned"))?
        .put(key, client.clone());
    Ok(client)
}

async fn forward(
    resolver: h3::server::RequestResolver<H3Connection, Bytes>,
    peer_ip: IpAddr,
    tls: SocketAddr,
    secret: Arc<str>,
    state: SnapshotStore,
    sni: Arc<str>,
    relay_clients: RelayClients,
) -> Result<()> {
    let (request, stream) = resolver.resolve_request().await?;
    let (mut send, mut recv) = stream.split();
    if request.method() == http::Method::CONNECT {
        // Extended CONNECT/WebTransport is not handled by the HTTP/1 relay.
        return send_status(&mut send, http::StatusCode::NOT_IMPLEMENTED).await;
    }
    let uri = request.uri();
    let Some(authority) = uri.authority() else {
        return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
    };
    if uri.scheme_str() != Some("https") {
        return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
    }
    let host = authority.host();
    if host.is_empty() || host.bytes().any(|b| b.is_ascii_control() || b == b'/') {
        return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
    }
    // Do not allow cross-origin coalescing without validating the target
    // against the authenticated TLS certificate. A strict SNI match is the
    // safe default for independent hosted sites and dynamic certificates.
    if !host.eq_ignore_ascii_case(&sni) {
        return send_status(&mut send, http::StatusCode::MISDIRECTED_REQUEST).await;
    }
    let declared_size = match validate_fields(request.headers(), authority) {
        Ok(size) => size,
        Err(status) => return send_status(&mut send, status).await,
    };
    if declared_size.is_some_and(|size| size > MAX_REQUEST_BODY as u64) {
        return send_status(&mut send, http::StatusCode::PAYLOAD_TOO_LARGE).await;
    }
    let bodyless = matches!(*request.method(), http::Method::GET | http::Method::HEAD);
    if bodyless && declared_size.is_some_and(|size| size != 0) {
        return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
    }
    // Read small, declared-length requests before any side effects. HTTP/3
    // requires the declared length to equal the sum of DATA frame sizes.
    // Larger and unbounded bodies remain streamed with per-chunk validation.
    let mut staged_permits = Vec::new();
    let buffer_limit = if declared_size.is_none() && !bodyless {
        MAX_UNDECLARED_BODY
    } else {
        MAX_EAGER_BODY
    };
    let buffered = if bodyless
        || declared_size.is_none()
        || declared_size.is_some_and(|size| size <= MAX_EAGER_BODY as u64)
    {
        let mut body = Vec::new();
        let mut reserved_units = 0;
        loop {
            let chunk = match tokio::time::timeout(BODY_IDLE_TIMEOUT, recv.recv_data()).await {
                Ok(Ok(chunk)) => chunk,
                Ok(Err(_)) => return send_status(&mut send, http::StatusCode::BAD_REQUEST).await,
                Err(_) => return send_status(&mut send, http::StatusCode::REQUEST_TIMEOUT).await,
            };
            let Some(mut chunk) = chunk else { break };
            let len = chunk.remaining();
            let new_size = body.len().saturating_add(len);
            if bodyless {
                return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
            }
            if new_size > buffer_limit {
                return send_status(&mut send, http::StatusCode::PAYLOAD_TOO_LARGE).await;
            }
            let needed = new_size.div_ceil(STAGING_UNIT);
            if needed > reserved_units {
                let reserve = tokio::time::timeout(
                    BODY_IDLE_TIMEOUT,
                    relay_clients
                        .staged_bytes
                        .clone()
                        .acquire_many_owned((needed - reserved_units) as u32),
                )
                .await;
                let Ok(Ok(reserve)) = reserve else {
                    return send_status(&mut send, http::StatusCode::SERVICE_UNAVAILABLE).await;
                };
                staged_permits.push(reserve);
                reserved_units = needed;
            }
            body.extend_from_slice(&chunk.copy_to_bytes(len));
        }
        if declared_size.is_some_and(|size| size != body.len() as u64) {
            return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
        }
        match tokio::time::timeout(BODY_IDLE_TIMEOUT, recv.recv_trailers()).await {
            Ok(Ok(None)) => (),
            Ok(Ok(Some(_))) | Ok(Err(_)) => {
                // The current HTTP/2 relay cannot preserve H3 request trailers. Reject
                // rather than silently discard policy-relevant metadata.
                return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
            }
            Err(_) => return send_status(&mut send, http::StatusCode::REQUEST_TIMEOUT).await,
        }
        Some(Bytes::from(body))
    } else {
        None
    };
    let mut target_url = url::Url::parse("https://localhost/")?;
    if target_url.set_host(Some(host)).is_err() {
        return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
    }
    // Keep the public HTTPS authority instead of leaking the local loopback
    // port into HTTP/2 :authority. The custom DNS resolver retains its
    // explicit SocketAddr port when the URL omits an explicit port.
    target_url.set_path(uri.path());
    target_url.set_query(uri.query());
    // Do not disable TLS validation for the local HTTPS hop: verify the
    // exact current certificate from the authoritative Edge snapshot.
    let snapshot = state.current().context("missing HTTP/3 routing snapshot")?;
    if !snapshot.allows_http2(host) {
        return send_status(&mut send, http::StatusCode::MISDIRECTED_REQUEST).await;
    }
    let (_, certificate) = snapshot
        .certificate_for_host(host)
        .context("no authorized HTTPS certificate for HTTP/3 host")?;
    let client = relay_client(&relay_clients, host, tls, certificate)?;
    let mut proxy = client
        .request(request.method().clone(), target_url)
        .header(AUTH_HEADER, secret.as_ref())
        .header(IP_HEADER, peer_ip.to_string())
        .header(
            RAW_TARGET_HEADER,
            uri.path_and_query().map_or("/", |part| part.as_str()),
        )
        .header("cf-connecting-ip", peer_ip.to_string());
    // Multiple H3 Cookie fields must be joined for downstream HTTP routing;
    // never silently retain only the first value.
    let cookies: Vec<_> = request.headers().get_all(COOKIE).iter().collect();
    if !cookies.is_empty() {
        let joined = cookies
            .iter()
            .map(|value| {
                value
                    .to_str()
                    .map_err(|_| anyhow!("non-text Cookie header"))
            })
            .collect::<Result<Vec<_>>>()?
            .join("; ");
        proxy = proxy.header(COOKIE, joined);
    }
    if let Some(size) = declared_size {
        proxy = proxy.header(CONTENT_LENGTH, size.to_string());
    }
    for (name, value) in request.headers() {
        // The H2 relay computes its own frame/body length. Validate inbound
        // H3 Content-Length but don't forward conflicting framing metadata.
        if !hop_by_hop(name) && *name != CONTENT_LENGTH && *name != COOKIE {
            proxy = proxy.header(name, value);
        }
    }
    if let Some(body) = buffered.filter(|_| !bodyless) {
        proxy = proxy.body(body);
    } else if !bodyless {
        let body =
            futures_util::stream::try_unfold((recv, 0usize), move |(mut recv, seen)| async move {
                let chunk = tokio::time::timeout(BODY_IDLE_TIMEOUT, recv.recv_data())
                    .await
                    .map_err(|_| std::io::Error::other("H3 request stream idle timeout"))?
                    .map_err(std::io::Error::other)?;
                let Some(mut chunk) = chunk else {
                    if declared_size.is_some_and(|expected| expected != seen as u64) {
                        return Err(std::io::Error::other("H3 Content-Length mismatch"));
                    }
                    let trailers = tokio::time::timeout(BODY_IDLE_TIMEOUT, recv.recv_trailers())
                        .await
                        .map_err(|_| std::io::Error::other("H3 request trailers timeout"))?
                        .map_err(std::io::Error::other)?;
                    if trailers.is_some() {
                        return Err(std::io::Error::other(
                            "H3 trailers unsupported by local H2 relay",
                        ));
                    }
                    return Ok::<_, std::io::Error>(None);
                };
                let len = chunk.remaining();
                let total = seen
                    .checked_add(len)
                    .filter(|sum| *sum <= MAX_REQUEST_BODY)
                    .ok_or_else(|| std::io::Error::other("H3 request too large"))?;
                if declared_size.is_some_and(|size| total as u64 > size) {
                    return Err(std::io::Error::other("H3 request exceeds Content-Length"));
                }
                Ok(Some((chunk.copy_to_bytes(len), (recv, total))))
            });
        proxy = proxy.body(reqwest::Body::wrap_stream(body));
    }
    let result = match tokio::time::timeout(ORIGIN_IDLE_TIMEOUT, proxy.send()).await {
        Ok(result) => result,
        Err(_) => return send_status(&mut send, http::StatusCode::GATEWAY_TIMEOUT).await,
    };
    drop(staged_permits);
    let mut response = match result {
        Ok(response) => response,
        Err(error) => {
            tracing::warn!(%error, "HTTP/3 local HTTPS relay failed");
            return send_status(&mut send, http::StatusCode::BAD_GATEWAY).await;
        }
    };
    let mut header = http::Response::builder().status(response.status());
    for (name, value) in response.headers() {
        if !hop_by_hop(name) {
            header = header.header(name, value);
        }
    }
    send.send_response(header.body(())?).await?;
    loop {
        let chunk = tokio::time::timeout(ORIGIN_IDLE_TIMEOUT, response.chunk())
            .await
            .map_err(|_| anyhow!("HTTP/3 origin response stream stalled"))??;
        let Some(chunk) = chunk else { break };
        tokio::time::timeout(ORIGIN_IDLE_TIMEOUT, send.send_data(chunk))
            .await
            .map_err(|_| anyhow!("HTTP/3 client stopped reading response"))??;
    }
    send.finish().await?;
    Ok(())
}

async fn send_status<S: h3::quic::SendStream<Bytes>>(
    stream: &mut h3::server::RequestStream<S, Bytes>,
    status: http::StatusCode,
) -> Result<()> {
    stream
        .send_response(http::Response::builder().status(status).body(())?)
        .await?;
    stream.finish().await?;
    Ok(())
}

fn authenticated_client_ip(
    secret: Option<&str>,
    remote: &str,
    token: Option<&str>,
    ip: Option<&str>,
) -> Option<String> {
    let is_loopback = remote.parse::<IpAddr>().is_ok_and(|ip| ip.is_loopback());
    match (secret, token, ip) {
        (Some(expected), Some(actual), Some(address))
            if is_loopback
                && actual.len() == expected.len()
                && memcmp::eq(actual.as_bytes(), expected.as_bytes()) =>
        {
            address.parse::<IpAddr>().ok().map(|ip| ip.to_string())
        }
        _ => None,
    }
}

pub(super) fn validated_client_ip(
    session: &mut pingora::proxy::Session,
    secret: Option<&str>,
    remote: &str,
) -> std::result::Result<Option<String>, ()> {
    let token = session
        .req_header()
        .headers
        .get(AUTH_HEADER)
        .and_then(|value| value.to_str().ok())
        .map(str::to_owned);
    let ip = session
        .req_header()
        .headers
        .get(IP_HEADER)
        .and_then(|value| value.to_str().ok())
        .map(str::to_owned);
    let raw = session
        .req_header()
        .headers
        .get(RAW_TARGET_HEADER)
        .and_then(|value| value.to_str().ok())
        .map(str::to_owned);
    // Never allow internal identity / raw path headers to reach origins,
    // even when an untrusted source attempts to send forged values.
    session.req_header_mut().remove_header(AUTH_HEADER);
    session.req_header_mut().remove_header(IP_HEADER);
    session.req_header_mut().remove_header(RAW_TARGET_HEADER);
    let source = authenticated_client_ip(secret, remote, token.as_deref(), ip.as_deref());
    if source.is_some() {
        // Missing or malformed H3 raw paths must not silently fall back to
        // reqwest URL normalization before routing and WAF processing.
        let raw = raw.ok_or(())?;
        if !raw.starts_with('/') || raw.contains(['#', '\r', '\n']) {
            return Err(());
        }
        let path = raw.parse::<http::uri::PathAndQuery>().map_err(|_| ())?;
        let uri = session.req_header().uri.clone();
        let authority = uri.authority().ok_or(())?.clone();
        let scheme = uri.scheme().ok_or(())?.clone();
        let restored = http::Uri::builder()
            .scheme(scheme)
            .authority(authority)
            .path_and_query(path)
            .build()
            .map_err(|_| ())?;
        session.req_header_mut().set_uri(restored);
    }
    Ok(source)
}

#[cfg(test)]
mod tests;
