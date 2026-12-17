//! HTTP/3 ingress integrated through Pingora's native custom HTTP session
//! API, without a loopback HTTPS/HTTP2 proxy or duplicated routing pipeline.
use crate::{
    config::{CertificateKeyRing, SnapshotStore},
    offline_tls::OfflineTls,
    proxy::ProxyService,
};
use anyhow::{anyhow, Context, Result};
use bytes::{Buf, Bytes};
use h3::error::{Code, StreamError};
use h3_quinn::Connection as H3Connection;
use http::header::{CONTENT_LENGTH, COOKIE, HOST, TE};
use pingora::apps::HttpServerApp;
use quinn::{crypto::rustls::QuicServerConfig, Endpoint};
use rustls::{
    server::{ClientHello, ResolvesServerCert},
    sign::CertifiedKey,
};
use std::{
    fmt,
    future::Future,
    net::SocketAddr,
    sync::{mpsc, Arc, Mutex},
    thread,
    time::Duration,
};
use tokio::{
    sync::{oneshot, watch, OwnedSemaphorePermit},
    task::JoinSet,
};
mod session;

const MAX_CONNECTIONS: usize = 256;
const MAX_IN_FLIGHT_REQUESTS: usize = 512;
const MAX_REQUEST_BODY: usize = 256 * 1024 * 1024;
const MAX_UNDECLARED_BODY: usize = 8 * 1024 * 1024;
const STAGING_UNIT: usize = 64 * 1024;
const STAGING_BUDGET: usize = 32 * 1024 * 1024 / STAGING_UNIT;
const MAX_EAGER_BODY: usize = 64 * 1024;
// Stage early successful response DATA until request FIN is validated.
const EARLY_RESPONSE_SPOOL_LIMIT: usize = 64 * 1024 * 1024;
const MAX_CONCURRENT_EARLY_SPOOLS: usize = 4;
const MAX_HEADERS: u64 = 32 * 1024;
const HEADER_TIMEOUT: Duration = Duration::from_secs(5);
const BODY_IDLE_TIMEOUT: Duration = Duration::from_secs(30);
const SHUTDOWN_DRAIN: Duration = Duration::from_secs(8);
const SHUTDOWN_ADMISSION_ACK: Duration = Duration::from_secs(3);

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
        self.keys.http3_key(cert_id, cert)
    }
}

#[derive(Clone)]
pub(super) struct DrainControl {
    stop: Arc<Mutex<Option<oneshot::Sender<()>>>>,
    admission_stopped: watch::Receiver<bool>,
    done: watch::Receiver<bool>,
    fast: Arc<std::sync::atomic::AtomicBool>,
}

impl DrainControl {
    // SIGQUIT must stop admitting new QUIC connections *before* Pingora
    // transfers the TCP listener FDs, without delaying that transfer.
    pub(super) fn begin_drain(&self) {
        if let Ok(mut stop) = self.stop.lock() {
            if let Some(sender) = stop.take() {
                let _ = sender.send(());
            }
        }
    }

    pub(super) async fn stop_admission(mut self) -> Result<()> {
        self.begin_drain();
        // Sending the signal is not enough: the independent QUIC task must
        // leave endpoint.accept() before Pingora hands off TCP descriptors.
        tokio::time::timeout(SHUTDOWN_ADMISSION_ACK, async {
            while !*self.admission_stopped.borrow() {
                self.admission_stopped
                    .changed()
                    .await
                    .context("HTTP/3 admission task stopped without acknowledgement")?;
            }
            Ok::<(), anyhow::Error>(())
        })
        .await
        .context("HTTP/3 admission stop acknowledgement timed out")?
    }

    pub(super) fn fast_shutdown(&self) {
        self.fast.store(true, std::sync::atomic::Ordering::Release);
    }

    pub(super) async fn drain(mut self) {
        // SIGTERM waits for the bounded QUIC drain before stopping Pingora,
        // keeping the authoritative proxy pipeline live for in-flight work.
        self.begin_drain();
        while !*self.done.borrow() {
            if self.done.changed().await.is_err() {
                break;
            }
        }
    }
}

pub(super) struct ServerGuard {
    control: DrainControl,
    thread: Option<thread::JoinHandle<()>>,
}

impl ServerGuard {
    pub(super) fn drainer(&self) -> DrainControl {
        self.control.clone()
    }
}

impl Drop for ServerGuard {
    fn drop(&mut self) {
        if let Ok(mut stop) = self.control.stop.lock() {
            if let Some(sender) = stop.take() {
                let _ = sender.send(());
            }
        }
        // SIGINT is an intentionally fast process exit. Joining the QUIC
        // thread here would wait for its normal eight-second graceful drain
        // after the process has requested an immediate exit.
        if !self.control.fast.load(std::sync::atomic::Ordering::Acquire) {
            if let Some(handle) = self.thread.take() {
                if handle.join().is_err() {
                    tracing::error!("HTTP/3 runtime panicked during shutdown");
                }
            }
        }
    }
}

pub(super) fn start(
    udp: SocketAddr,
    state: SnapshotStore,
    keys: CertificateKeyRing,
    offline_tls: Option<OfflineTls>,
    proxy: Arc<pingora::proxy::HttpProxy<ProxyService>>,
    ready: Arc<std::sync::atomic::AtomicBool>,
) -> Result<ServerGuard> {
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
    // The WAF and rate limits use the authenticated QUIC peer directly.
    // Disable address migration until active-session IP updates are supported.
    quic.migration(false);
    let transport = Arc::get_mut(&mut quic.transport).context("shared HTTP/3 transport")?;
    transport.max_concurrent_bidi_streams(128_u32.into());
    transport.max_concurrent_uni_streams(8_u32.into());
    transport.max_idle_timeout(Some(Duration::from_secs(30).try_into()?));
    let (ready_tx, ready_rx) = mpsc::sync_channel::<Result<()>>(1);
    let (stop_tx, stop_rx) = oneshot::channel();
    let (admission_tx, admission_rx) = watch::channel(false);
    let (done_tx, done_rx) = watch::channel(false);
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
                        serve(endpoint, state, proxy, stop_rx, admission_tx, ready.clone()).await;
                    }
                    Err(error) => {
                        let _ = ready_tx.send(Err(error.into()));
                    }
                }
            });
            let _ = done_tx.send(true);
            // Do not wait forever for a task already using the blocking pool.
            runtime.shutdown_timeout(Duration::from_secs(2));
        })?;
    let guard = ServerGuard {
        control: DrainControl {
            stop: Arc::new(Mutex::new(Some(stop_tx))),
            admission_stopped: admission_rx,
            done: done_rx,
            fast: Arc::new(std::sync::atomic::AtomicBool::new(false)),
        },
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
    state: SnapshotStore,
    proxy: Arc<pingora::proxy::HttpProxy<ProxyService>>,
    requests: Arc<tokio::sync::Semaphore>,
    staged_bytes: Arc<tokio::sync::Semaphore>,
    spool_slots: Arc<tokio::sync::Semaphore>,
}

async fn serve(
    endpoint: Endpoint,
    state: SnapshotStore,
    proxy: Arc<pingora::proxy::HttpProxy<ProxyService>>,
    mut stop: oneshot::Receiver<()>,
    admission_stopped: watch::Sender<bool>,
    ready: Arc<std::sync::atomic::AtomicBool>,
) {
    let udp_local = endpoint
        .local_addr()
        .unwrap_or_else(|_| SocketAddr::from(([0, 0, 0, 0], 0)));
    let permits = Arc::new(tokio::sync::Semaphore::new(MAX_CONNECTIONS));
    let shared = Arc::new(IngressContext {
        state,
        proxy,
        requests: Arc::new(tokio::sync::Semaphore::new(MAX_IN_FLIGHT_REQUESTS)),
        staged_bytes: Arc::new(tokio::sync::Semaphore::new(STAGING_BUDGET)),
        spool_slots: Arc::new(tokio::sync::Semaphore::new(MAX_CONCURRENT_EARLY_SPOOLS)),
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
                let peer = incoming.remote_address();
                let context = Arc::clone(&shared);
                let draining = draining_rx.clone();
                connections.spawn(async move {
                    let _permit = permit;
                    if let Err(error) = serve_connection(incoming, peer, udp_local, context, draining).await {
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
    // Stop Alt-Svc before acknowledging admission shutdown; Pingora can still
    // respond to TCP requests while old QUIC sessions drain.
    ready.store(false, std::sync::atomic::Ordering::Release);
    // Stop taking new requests but retain existing QUIC connections while
    // their active HTTP streams finish. GOAWAY is sent per H3 connection.
    let _ = draining_tx.send(true);
    // The accept loop is stopped and existing H3 sessions have received
    // their drain signal. Log this transition before the acknowledgement,
    // so Pingora's SIGQUIT handoff cannot overtake the stop-admission event.
    tracing::info!("HTTP/3 draining active connections");
    let _ = admission_stopped.send(true);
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
    peer_addr: SocketAddr,
    local_addr: SocketAddr,
    context: Arc<IngressContext>,
    mut draining: watch::Receiver<bool>,
) -> Result<()> {
    let conn = incoming.await.context("QUIC handshake")?;
    // The h3::server::Connection destructor sends H3_NO_ERROR. Keep the
    // underlying QUIC connection alive during a drain until the peer closes
    // after receiving its response, or until serve()'s global drain deadline.
    let peer = conn.clone();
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
    let mut graceful_drain = false;
    loop {
        tokio::select! {
            biased;
            _ = draining.changed() => {
                let _ = h3.shutdown(0).await;
                graceful_drain = true;
                break;
            },
            result = h3.accept() => {
                let Some(resolver) = result.context("accept HTTP/3 request")? else { break; };
                let sni = Arc::clone(&sni);
                let context = Arc::clone(&context);
                let local = local_addr;
                let Ok(permit) = context.requests.clone().try_acquire_owned() else {
                    tracing::warn!("HTTP/3 active request admission limit reached");
                    if let Ok(Ok((_, mut stream))) = tokio::time::timeout(
                        Duration::from_secs(1), resolver.resolve_request()).await {
                        let _ = send_status(&mut stream, http::StatusCode::SERVICE_UNAVAILABLE).await;
                    }
                    continue;
                };
                tracing::debug!(%peer_addr, "HTTP/3 request admitted");
                active_requests.spawn(async move {
                    let _permit = permit;
                    if let Err(error) = forward(resolver, peer_addr, local, context, sni).await {
                        tracing::debug!(%peer_addr, %error, "HTTP/3 request failed");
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
    if graceful_drain {
        // RequestStream::finish() queues QUIC response bytes, but does not
        // guarantee the remote client has received them. Dropping h3 here
        // would send H3_NO_ERROR and can discard an in-flight response.
        // The parent serve() aborts this task at SHUTDOWN_DRAIN if the peer
        // keeps the connection open instead of closing after its response.
        let _ = peer.closed().await;
    }
    tracing::debug!("HTTP/3 connection drain completed");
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
            | "cf-connecting-ip"
            | "x-forwarded-for"
            | "x-real-ip"
            | "host"
    )
}

fn has_connection_fields(fields: &http::HeaderMap) -> bool {
    [
        "connection",
        "keep-alive",
        "proxy-connection",
        "transfer-encoding",
        "upgrade",
    ]
    .iter()
    .any(|&name| fields.contains_key(name))
}

// HTTP/3 forbids HTTP/1.x connection controls; do not silently drop malformed
// fields. A Host field, if present, must equal the :authority pseudo-header.
fn validate_fields(
    headers: &http::HeaderMap,
    authority: &http::uri::Authority,
) -> std::result::Result<Option<u64>, http::StatusCode> {
    if has_connection_fields(headers) {
        return Err(http::StatusCode::BAD_REQUEST);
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
    if headers
        .get_all(TE)
        .iter()
        .any(|value| !value.as_bytes().eq_ignore_ascii_case(b"trailers"))
    {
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

enum BodyFailure {
    Malformed(&'static str),
    Reject(http::StatusCode),
    Transport(StreamError),
}

async fn read_frame<T>(
    timeout: Option<Duration>,
    operation: impl Future<Output = Result<T, StreamError>>,
) -> Result<T, BodyFailure> {
    let result = match timeout {
        Some(duration) => tokio::time::timeout(duration, operation)
            .await
            .map_err(|_| BodyFailure::Reject(http::StatusCode::REQUEST_TIMEOUT))?,
        None => operation.await,
    };
    result.map_err(|error| match error {
        StreamError::StreamError {
            code: Code::H3_MESSAGE_ERROR,
            ..
        } => BodyFailure::Malformed("malformed HTTP/3 request"),
        StreamError::HeaderTooBig { .. } => {
            BodyFailure::Reject(http::StatusCode::REQUEST_HEADER_FIELDS_TOO_LARGE)
        }
        _ => BodyFailure::Transport(error),
    })
}

// Both staged and streamed requests must validate the same DATA and trailer
// sequence. A declared length is already bounded at header admission.
async fn read_body_chunk(
    recv: &mut h3::server::RequestStream<h3_quinn::RecvStream, Bytes>,
    timeout: Option<Duration>,
    received: usize,
    declared: Option<usize>,
) -> Result<Option<Bytes>, BodyFailure> {
    const MISMATCH: &str = "HTTP/3 Content-Length mismatch";
    if let Some(mut data) = read_frame(timeout, recv.recv_data()).await? {
        let size = data.remaining();
        let total = received.saturating_add(size);
        if let Some(length) = declared {
            if total > length {
                return Err(BodyFailure::Malformed(MISMATCH));
            }
        } else if total > MAX_UNDECLARED_BODY {
            return Err(BodyFailure::Reject(http::StatusCode::PAYLOAD_TOO_LARGE));
        }
        return Ok(Some(data.copy_to_bytes(size)));
    }
    if declared.is_some_and(|length| received != length) {
        return Err(BodyFailure::Malformed(MISMATCH));
    }
    if let Some(fields) = read_frame(timeout, recv.recv_trailers()).await? {
        // TE is permitted only in request headers. Trailers cannot redefine
        // framing or routing, even though Pingora has no sink for them.
        if has_connection_fields(&fields)
            || fields.contains_key(TE)
            || fields.contains_key(CONTENT_LENGTH)
            || fields.contains_key(HOST)
        {
            return Err(BodyFailure::Malformed("invalid HTTP/3 request trailers"));
        }
        tracing::debug!(fields = fields.len(), "HTTP/3 request trailers discarded");
    }
    Ok(None)
}

// Pingora can retain a slice after H3Session hands off its last chunk. Tie
// the staging budget to the shared allocation, not to the response lifetime.
struct StagedBody {
    data: Vec<u8>,
    _permit: OwnedSemaphorePermit,
}

impl AsRef<[u8]> for StagedBody {
    fn as_ref(&self) -> &[u8] {
        &self.data
    }
}

fn finish_staging(data: Vec<u8>, permit: Option<OwnedSemaphorePermit>) -> Bytes {
    match permit {
        Some(permit) if !data.is_empty() => Bytes::from_owner(StagedBody {
            data,
            _permit: permit,
        }),
        _ => Bytes::from(data),
    }
}

/// Admit exactly one QUIC request into the authoritative Pingora HttpProxy.
/// No intermediate sockets, HTTP/2 framing, reqwest client or TLS decryption
/// are involved once the QUIC handshake has authenticated the SNI.
async fn forward(
    resolver: h3::server::RequestResolver<H3Connection, Bytes>,
    peer: SocketAddr,
    local: SocketAddr,
    context: Arc<IngressContext>,
    sni: Arc<str>,
) -> Result<()> {
    let (mut request, stream) = tokio::time::timeout(HEADER_TIMEOUT, resolver.resolve_request())
        .await
        .context("HTTP/3 request headers timed out")??;
    let (mut send, mut recv) = stream.split();
    if request.method() == http::Method::CONNECT {
        return send_status(&mut send, http::StatusCode::NOT_IMPLEMENTED).await;
    }
    let Some(authority) = request.uri().authority() else {
        reset_malformed_request(&mut send, &mut recv);
        return Ok(());
    };
    if request.uri().scheme_str() != Some("https") {
        return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
    }
    let host = authority.host();
    if host.is_empty() || host.bytes().any(|b| b.is_ascii_control() || b == b'/') {
        reset_malformed_request(&mut send, &mut recv);
        return Ok(());
    }
    if !host.eq_ignore_ascii_case(&sni)
        || !context
            .state
            .current()
            .is_some_and(|snapshot| snapshot.allows_http2(host))
    {
        return send_status(&mut send, http::StatusCode::MISDIRECTED_REQUEST).await;
    }
    let declared_size = match validate_fields(request.headers(), authority) {
        Ok(size) => size,
        Err(_) => {
            reset_malformed_request(&mut send, &mut recv);
            return Ok(());
        }
    };
    if declared_size.is_some_and(|size| size > MAX_REQUEST_BODY as u64) {
        return send_status(&mut send, http::StatusCode::PAYLOAD_TOO_LARGE).await;
    }
    // Canonicalize acceptable duplicate/comma-combined content lengths before
    // handing the request to Pingora's H1/H2 origin connection builders.
    if let Some(size) = declared_size {
        request.headers_mut().remove(CONTENT_LENGTH);
        request.headers_mut().insert(
            CONTENT_LENGTH,
            http::HeaderValue::from_str(&size.to_string())?,
        );
    }

    let bodyless = request.method() == http::Method::GET || request.method() == http::Method::HEAD;
    if bodyless && declared_size.is_some_and(|size| size != 0) {
        return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
    }
    // The QUIC peer is carried by the session. The shared request filter uses
    // that peer, not a header, to decide whether to accept a client IP claim.
    // Also strip hop-by-hop TE and Trailer declarations: valid H3 trailers are
    // discarded at this boundary rather than forwarded to origins.
    for private in [
        "x-forwarded-for",
        "x-real-ip",
        "x-openflare-internal-h3-auth",
        "x-openflare-internal-h3-ip",
        "x-openflare-internal-h3-raw-target",
        "te",
        "trailer",
    ] {
        request.headers_mut().remove(private);
    }
    // H3 allows multiple Cookie fields. Pingora and most upstream H1 origin
    // servers require the semicolon-joined field.
    let cookies: Vec<_> = request.headers().get_all(COOKIE).iter().cloned().collect();
    if !cookies.is_empty() {
        let mut combined = String::new();
        for (index, cookie) in cookies.iter().enumerate() {
            if index != 0 {
                combined.push_str("; ");
            }
            combined.push_str(
                cookie
                    .to_str()
                    .map_err(|_| anyhow!("non-text Cookie header"))?,
            );
        }
        request.headers_mut().remove(COOKIE);
        request
            .headers_mut()
            .insert(COOKIE, http::HeaderValue::from_str(&combined)?);
    }
    // Eager validation is safe for small declared bodies. A request without
    // Content-Length must reach the origin before FIN for duplex responses.
    let declared_size = declared_size.map(|size| size as usize);
    let mut buffer = None;
    if bodyless || declared_size.is_some_and(|n| n <= MAX_EAGER_BODY) {
        let limit = declared_size.unwrap_or_default();
        let units = limit.div_ceil(STAGING_UNIT);
        let permit = if units == 0 {
            None
        } else {
            match context
                .staged_bytes
                .clone()
                .try_acquire_many_owned(units as u32)
            {
                Ok(permit) => Some(permit),
                Err(_) => {
                    return send_status(&mut send, http::StatusCode::SERVICE_UNAVAILABLE).await
                }
            }
        };
        let mut data = Vec::with_capacity(limit);
        loop {
            match read_body_chunk(
                &mut recv,
                Some(BODY_IDLE_TIMEOUT),
                data.len(),
                declared_size,
            )
            .await
            {
                Ok(Some(chunk)) if bodyless && !chunk.is_empty() => {
                    // A body on GET/HEAD without a declared length violates local policy.
                    return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
                }
                Ok(Some(chunk)) => data.extend_from_slice(&chunk),
                Ok(None) => break,
                Err(BodyFailure::Malformed(_)) => {
                    reset_malformed_request(&mut send, &mut recv);
                    return Ok(());
                }
                Err(BodyFailure::Reject(status)) => return send_status(&mut send, status).await,
                Err(BodyFailure::Transport(error)) => return Err(error.into()),
            }
        }
        buffer = Some(finish_staging(data, permit));
    }
    let session = session::H3Session::new(
        request,
        (send, recv),
        peer,
        local,
        declared_size,
        buffer,
        Arc::clone(&context.spool_slots),
    );
    // The native proxy consumes the H3 CustomSession using the same routing,
    // WAF, pages, cache, audit and upstream connectors as TCP listeners.
    let _flush_guard = session.deferred_flush_guard();
    let mut flush_progress = session.deferred_flush_progress();
    let (_shutdown_tx, shutdown_rx) = watch::channel(false);
    let _ = context
        .proxy
        .process_new_http(
            pingora::protocols::http::ServerSession::new_custom(Box::new(session)),
            &shutdown_rx,
        )
        .await;
    // A canceled Pingora duplex read must not release its request admission
    // permit (or SIGTERM drain barrier) before a spawned response writer ends.
    if matches!(*flush_progress.borrow(), Some(false)) {
        tokio::time::timeout(Duration::from_secs(60), async {
            while matches!(*flush_progress.borrow(), Some(false)) {
                flush_progress
                    .changed()
                    .await
                    .context("HTTP/3 deferred writer exited unexpectedly")?;
            }
            Ok::<(), anyhow::Error>(())
        })
        .await
        .context("HTTP/3 deferred response writer timed out")??;
    }
    Ok(())
}

// RFC 9114 §4.1.2 requires H3_MESSAGE_ERROR on the request stream when
// HTTP message framing is malformed; an HTTP 400 response is not a substitute.
fn reset_malformed_request<S, R>(
    send: &mut h3::server::RequestStream<S, Bytes>,
    recv: &mut h3::server::RequestStream<R, Bytes>,
) where
    S: h3::quic::SendStream<Bytes>,
    R: h3::quic::RecvStream,
{
    recv.stop_sending(Code::H3_MESSAGE_ERROR);
    send.stop_stream(Code::H3_MESSAGE_ERROR);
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

#[cfg(test)]
mod tests;
