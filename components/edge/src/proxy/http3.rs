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
    client::{
        danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier},
        verify_server_name,
    },
    pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer, ServerName, UnixTime},
    server::{ClientHello, ParsedCertificate, ResolvesServerCert},
    sign::CertifiedKey,
    DigitallySignedStruct, SignatureScheme,
};
use std::{
    fmt,
    io::SeekFrom,
    net::{IpAddr, SocketAddr},
    num::NonZeroUsize,
    path::Path,
    sync::{mpsc, Arc, Mutex},
    thread,
    time::Duration,
};
use tokio::{
    io::{AsyncReadExt, AsyncSeekExt, AsyncWriteExt},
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
const HEADER_TIMEOUT: Duration = Duration::from_secs(5);
const BODY_IDLE_TIMEOUT: Duration = Duration::from_secs(30);
const ORIGIN_IDLE_TIMEOUT: Duration = Duration::from_secs(60);
const SHUTDOWN_DRAIN: Duration = Duration::from_secs(8);
const SHUTDOWN_ADMISSION_ACK: Duration = Duration::from_secs(3);
const RELAY_CLIENT_CAPACITY: usize = 128;
// Only responses received *before* an H3 upload is validated need spooling.
// A bounded, anonymous file avoids a read-window deadlock without buffering
// untrusted response bodies in the QUIC worker's heap.
const EARLY_RESPONSE_SPOOL_LIMIT: usize = 64 * 1024 * 1024;
const MAX_CONCURRENT_EARLY_SPOOLS: usize = 4;

/// Keep the same authenticated H3-to-H2 relay capability across Pingora's
/// overlapping upgrade; otherwise the replacement can accept the old QUIC
/// process's TCP relay with an unrelated token. A fresh boot rotates it.
pub(super) fn relay_secret(state_dir: &Path, upgrade: bool) -> Result<Arc<str>> {
    let path = state_dir.join("http3-relay-capability.json");
    if upgrade && path.exists() {
        let metadata = std::fs::symlink_metadata(&path)?;
        anyhow::ensure!(
            metadata.is_file(),
            "HTTP/3 relay capability is not a regular file"
        );
        #[cfg(unix)]
        {
            use std::os::unix::fs::{MetadataExt, PermissionsExt};
            anyhow::ensure!(
                metadata.permissions().mode() & 0o077 == 0
                    && metadata.uid() == unsafe { libc::geteuid() },
                "HTTP/3 relay capability permissions or ownership are unsafe"
            );
        }
        anyhow::ensure!(
            metadata.len() <= 256,
            "HTTP/3 relay capability file is oversized"
        );
        let secret: String = serde_json::from_slice(&std::fs::read(&path)?)?;
        anyhow::ensure!(
            secret.len() == 64 && secret.bytes().all(|byte| byte.is_ascii_hexdigit()),
            "HTTP/3 relay capability is invalid"
        );
        return Ok(Arc::from(secret));
    }
    let mut bytes = [0u8; 32];
    openssl::rand::rand_bytes(&mut bytes)?;
    let secret = hex::encode(bytes);
    crate::config::persist_private_json(&path, &secret)?;
    Ok(Arc::from(secret))
}

// A client is isolated by its SNI and the exact installed leaf identity.
// Publishing a rotated certificate allocates a different connection pool,
// so a retired TLS connection cannot be reused for a new snapshot generation.
type ClientKey = (String, String);
struct RelayShared {
    pool: Mutex<LruCache<ClientKey, reqwest::Client>>,
    staged_bytes: Arc<tokio::sync::Semaphore>,
    early_response_spools: Arc<tokio::sync::Semaphore>,
}
type RelayClients = Arc<RelayShared>;

fn clients() -> RelayClients {
    Arc::new(RelayShared {
        pool: Mutex::new(LruCache::new(
            NonZeroUsize::new(RELAY_CLIENT_CAPACITY).unwrap(),
        )),
        staged_bytes: Arc::new(tokio::sync::Semaphore::new(STAGING_BUDGET)),
        early_response_spools: Arc::new(tokio::sync::Semaphore::new(MAX_CONCURRENT_EARLY_SPOOLS)),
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
        // keeping the loopback HTTPS relay available to in-flight requests.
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
        // even after Pingora has stopped the local HTTPS relay.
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
                        serve(
                            endpoint,
                            target,
                            secret,
                            state,
                            clients(),
                            stop_rx,
                            admission_tx,
                            ready.clone(),
                        )
                        .await;
                    }
                    Err(error) => {
                        let _ = ready_tx.send(Err(error.into()));
                    }
                }
            });
            let _ = done_tx.send(true);
            // Tokio's default Drop waits indefinitely for started blocking
            // filesystem operations (including tempfile writes). Do not let
            // one stalled disk keep ServerGuard::drop() joining forever.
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
    admission_stopped: watch::Sender<bool>,
    ready: Arc<std::sync::atomic::AtomicBool>,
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
    peer_ip: IpAddr,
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
                tracing::debug!(%peer_ip, "HTTP/3 request admitted");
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

// Only the Controller-authorized snapshot leaf may terminate the loopback
// TLS hop. A leaf is not a CA trust anchor: CA-issued certificates must still
// work, and unrelated certificates in the system trust store must not.
#[derive(Debug)]
struct SnapshotLeafVerifier {
    leaf_der: Vec<u8>,
}

impl ServerCertVerifier for SnapshotLeafVerifier {
    fn verify_server_cert(
        &self,
        end_entity: &CertificateDer<'_>,
        _intermediates: &[CertificateDer<'_>],
        server_name: &ServerName<'_>,
        _ocsp_response: &[u8],
        now: UnixTime,
    ) -> std::result::Result<ServerCertVerified, rustls::Error> {
        if end_entity.as_ref() != self.leaf_der.as_slice() {
            return Err(rustls::Error::General(
                "HTTP/3 relay TLS identity mismatch".into(),
            ));
        }
        let parsed = ParsedCertificate::try_from(end_entity)?;
        verify_server_name(&parsed, server_name)?;
        let cert = openssl::x509::X509::from_der(end_entity.as_ref())
            .map_err(|error| rustls::Error::General(format!("invalid pinned TLS leaf: {error}")))?;
        let now = openssl::asn1::Asn1Time::from_unix(
            now.as_secs()
                .try_into()
                .map_err(|_| rustls::Error::General("invalid TLS verification time".into()))?,
        )
        .map_err(|error| {
            rustls::Error::General(format!("invalid TLS verification time: {error}"))
        })?;
        if cert
            .not_before()
            .compare(&now)
            .map_or(true, |order| order.is_gt())
            || cert
                .not_after()
                .compare(&now)
                .map_or(true, |order| order.is_lt())
        {
            return Err(rustls::Error::General(
                "HTTP/3 relay TLS leaf expired or not yet valid".into(),
            ));
        }
        Ok(ServerCertVerified::assertion())
    }

    fn verify_tls12_signature(
        &self,
        message: &[u8],
        cert: &CertificateDer<'_>,
        signature: &DigitallySignedStruct,
    ) -> std::result::Result<HandshakeSignatureValid, rustls::Error> {
        rustls::crypto::verify_tls12_signature(
            message,
            cert,
            signature,
            &rustls::crypto::ring::default_provider().signature_verification_algorithms,
        )
    }

    fn verify_tls13_signature(
        &self,
        message: &[u8],
        cert: &CertificateDer<'_>,
        signature: &DigitallySignedStruct,
    ) -> std::result::Result<HandshakeSignatureValid, rustls::Error> {
        rustls::crypto::verify_tls13_signature(
            message,
            cert,
            signature,
            &rustls::crypto::ring::default_provider().signature_verification_algorithms,
        )
    }

    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        rustls::crypto::ring::default_provider()
            .signature_verification_algorithms
            .supported_schemes()
    }
}

fn relay_tls_config(cert: &openssl::x509::X509Ref) -> Result<rustls::ClientConfig> {
    let mut tls = rustls::ClientConfig::builder()
        .dangerous()
        .with_custom_certificate_verifier(Arc::new(SnapshotLeafVerifier {
            leaf_der: cert.to_der()?,
        }))
        .with_no_client_auth();
    // The local Pingora listener negotiates h2 only when ALPN offers it.
    // reqwest does not configure ALPN for a user-provided TLS configuration.
    tls.alpn_protocols = vec![b"h2".to_vec()];
    Ok(tls)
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
    let builder = reqwest::Client::builder()
        .use_preconfigured_tls(relay_tls_config(&cert.cert)?)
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
    // A peer can open a bidirectional stream without sending HEADERS.
    // Cap that wait separately from the connection idle timer: other streams
    // may keep the QUIC connection alive indefinitely.
    let (request, stream) = tokio::time::timeout(HEADER_TIMEOUT, resolver.resolve_request())
        .await
        .context("HTTP/3 request headers timed out")??;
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
    let buffer_limit = if declared_size.is_none() && !bodyless {
        MAX_UNDECLARED_BODY
    } else {
        MAX_EAGER_BODY
    };
    let buffering = bodyless
        || declared_size.is_none()
        || declared_size.is_some_and(|size| size <= MAX_EAGER_BODY as u64);
    // Reserve the entire potential staging allocation before reading DATA.
    // Incremental waits while holding earlier permits can deadlock multiple
    // unknown-length uploads against the shared memory budget.
    let staged_permit = if buffering && !bodyless {
        let max_bytes = declared_size.map_or(MAX_UNDECLARED_BODY, |size| size as usize);
        let units = max_bytes.div_ceil(STAGING_UNIT);
        if units == 0 {
            None
        } else {
            match relay_clients
                .staged_bytes
                .clone()
                .try_acquire_many_owned(units as u32)
            {
                Ok(permit) => Some(permit),
                Err(_) => {
                    return send_status(&mut send, http::StatusCode::SERVICE_UNAVAILABLE).await;
                }
            }
        }
    } else {
        None
    };
    let buffered = if buffering {
        let mut body = Vec::new();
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
            if declared_size.is_some_and(|size| new_size as u64 > size) {
                // Reject the first excess DATA frame before staging any of it,
                // including Content-Length: 0 where no semaphore was reserved.
                return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
            }
            if new_size > buffer_limit {
                return send_status(&mut send, http::StatusCode::PAYLOAD_TOO_LARGE).await;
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
    // A streaming origin may respond as soon as Content-Length DATA is
    // consumed, before the H3 peer finishes its stream. Keep a separate
    // receiver task and require its final trailers check before committing
    // any response to the client. A bounded channel keeps relay backpressure.
    // JoinSet aborts its children if the parent H3 request is cancelled.
    let mut body_validation = JoinSet::new();
    if let Some(body) = buffered.filter(|_| !bodyless) {
        proxy = proxy.body(body);
    } else if !bodyless {
        let (body_tx, body_rx) = tokio::sync::mpsc::channel::<Bytes>(2);
        body_validation.spawn(async move {
            let mut seen = 0usize;
            let mut forwarding = true;
            let mut body_tx = Some(body_tx);
            loop {
                let chunk = match tokio::time::timeout(BODY_IDLE_TIMEOUT, recv.recv_data()).await {
                    Ok(Ok(chunk)) => chunk,
                    Ok(Err(_)) => return Err(http::StatusCode::BAD_REQUEST),
                    Err(_) => return Err(http::StatusCode::REQUEST_TIMEOUT),
                };
                let Some(mut chunk) = chunk else { break };
                let len = chunk.remaining();
                seen = seen
                    .checked_add(len)
                    .filter(|sum| *sum <= MAX_REQUEST_BODY)
                    .ok_or(http::StatusCode::PAYLOAD_TOO_LARGE)?;
                if declared_size.is_some_and(|size| seen as u64 > size) {
                    return Err(http::StatusCode::BAD_REQUEST);
                }
                while chunk.has_remaining() && forwarding {
                    let piece = chunk.copy_to_bytes(chunk.remaining().min(STAGING_UNIT));
                    let sender = body_tx.as_ref().expect("forwarding channel exists");
                    // An early H2 response does not imply the origin is
                    // finished reading upload DATA. Only stop forwarding
                    // when its request-body receiver actually closes.
                    if sender.send(piece).await.is_err() {
                        forwarding = false;
                    }
                }
                if !forwarding {
                    body_tx.take();
                }
            }
            if declared_size.is_some_and(|expected| expected != seen as u64) {
                return Err(http::StatusCode::BAD_REQUEST);
            }
            let trailers = match tokio::time::timeout(BODY_IDLE_TIMEOUT, recv.recv_trailers()).await
            {
                Ok(Ok(value)) => value,
                Ok(Err(_)) => return Err(http::StatusCode::BAD_REQUEST),
                Err(_) => return Err(http::StatusCode::REQUEST_TIMEOUT),
            };
            if trailers.is_some() {
                return Err(http::StatusCode::BAD_REQUEST);
            }
            Ok(())
        });
        let body = futures_util::stream::unfold(body_rx, |mut rx| async move {
            rx.recv()
                .await
                .map(|chunk| (Ok::<Bytes, std::io::Error>(chunk), rx))
        });
        proxy = proxy.body(reqwest::Body::wrap_stream(body));
    }
    let mut response = match tokio::time::timeout(ORIGIN_IDLE_TIMEOUT, proxy.send()).await {
        Ok(Ok(response)) => response,
        Ok(Err(error)) => {
            tracing::warn!(%error, "HTTP/3 local HTTPS relay failed");
            // A completed stream validator has a more specific client-error
            // result than a secondary local H2 relay failure. Never wait for
            // a still-uploading *valid* body when the relay has already failed.
            if let Some(Ok(Err(status))) = body_validation.try_join_next() {
                return send_status(&mut send, status).await;
            }
            return send_status(&mut send, http::StatusCode::BAD_GATEWAY).await;
        }
        Err(_) => return send_status(&mut send, http::StatusCode::GATEWAY_TIMEOUT).await,
    };
    tracing::debug!("HTTP/3 local relay response headers received");
    let mut early_body = None;
    let mut early_body_len = 0usize;
    let mut response_complete = false;
    let mut spool_slot = None;
    if !body_validation.is_empty() {
        // HTTP/2 flow control must continue advancing while the H3 upload is
        // being checked. Otherwise an origin that writes a large early body
        // can block Pingora's request-body reader, and H3 FIN is never seen.
        // Do not expose response HEADERS or DATA to the client before FIN and
        // trailers validation. Buffer early DATA in a bounded anonymous file.
        let validation = tokio::time::timeout(BODY_IDLE_TIMEOUT, body_validation.join_next());
        tokio::pin!(validation);
        loop {
            tokio::select! {
                biased;
                outcome = &mut validation => {
                    match outcome {
                        Ok(Some(Ok(Ok(())))) => break,
                        Ok(Some(Ok(Err(status)))) => return send_status(&mut send, status).await,
                        Ok(Some(Err(error))) => {
                            tracing::warn!(%error, "HTTP/3 stream validator failed");
                            return send_status(&mut send, http::StatusCode::BAD_GATEWAY).await;
                        }
                        Ok(None) => return send_status(&mut send, http::StatusCode::BAD_GATEWAY).await,
                        Err(_) => return send_status(&mut send, http::StatusCode::REQUEST_TIMEOUT).await,
                    }
                }
                next = response.chunk(), if !response_complete => {
                    let chunk = match next {
                        Ok(value) => value,
                        Err(error) => {
                            tracing::warn!(%error, "HTTP/3 early relay response failed");
                            return send_status(&mut send, http::StatusCode::BAD_GATEWAY).await;
                        }
                    };
                    let Some(chunk) = chunk else {
                        response_complete = true;
                        continue;
                    };
                    let Some(size) = early_body_len.checked_add(chunk.len()).filter(|size| *size <= EARLY_RESPONSE_SPOOL_LIMIT) else {
                        tracing::warn!("HTTP/3 early response exceeded bounded spool capacity");
                        return send_status(&mut send, http::StatusCode::SERVICE_UNAVAILABLE).await;
                    };
                    if early_body.is_none() {
                        spool_slot = match relay_clients.early_response_spools.clone().try_acquire_owned() {
                            Ok(slot) => Some(slot),
                            Err(_) => return send_status(&mut send, http::StatusCode::SERVICE_UNAVAILABLE).await,
                        };
                        let file = match tempfile::tempfile() {
                            Ok(file) => file,
                            Err(error) => {
                                tracing::warn!(%error, "HTTP/3 early response temporary file unavailable");
                                return send_status(&mut send, http::StatusCode::SERVICE_UNAVAILABLE).await;
                            }
                        };
                        early_body = Some(tokio::fs::File::from_std(file));
                    }
                    if let Err(error) = early_body.as_mut().expect("spool file is initialized").write_all(&chunk).await {
                        tracing::warn!(%error, "HTTP/3 early response spool write failed");
                        return send_status(&mut send, http::StatusCode::SERVICE_UNAVAILABLE).await;
                    }
                    early_body_len = size;
                }
            }
        }
        if let Some(file) = early_body.as_mut() {
            if let Err(error) = file.flush().await {
                tracing::warn!(%error, "HTTP/3 early response spool flush failed");
                return send_status(&mut send, http::StatusCode::SERVICE_UNAVAILABLE).await;
            }
            if let Err(error) = file.seek(SeekFrom::Start(0)).await {
                tracing::warn!(%error, "HTTP/3 early response spool rewind failed");
                return send_status(&mut send, http::StatusCode::SERVICE_UNAVAILABLE).await;
            }
        }
    }
    drop(staged_permit);
    let mut header = http::Response::builder().status(response.status());
    for (name, value) in response.headers() {
        if !hop_by_hop(name) {
            header = header.header(name, value);
        }
    }
    send.send_response(header.body(())?).await?;
    if let Some(mut file) = early_body {
        let mut buffer = vec![0u8; STAGING_UNIT];
        while early_body_len > 0 {
            let read = file
                .read(&mut buffer[..early_body_len.min(STAGING_UNIT)])
                .await?;
            anyhow::ensure!(read != 0, "HTTP/3 early response spool truncated");
            early_body_len -= read;
            tokio::time::timeout(
                ORIGIN_IDLE_TIMEOUT,
                send.send_data(Bytes::copy_from_slice(&buffer[..read])),
            )
            .await
            .map_err(|_| anyhow!("HTTP/3 client stopped reading staged response"))??;
        }
    }
    drop(spool_slot);
    if !response_complete {
        loop {
            let chunk = tokio::time::timeout(ORIGIN_IDLE_TIMEOUT, response.chunk())
                .await
                .map_err(|_| anyhow!("HTTP/3 origin response stream stalled"))??;
            let Some(chunk) = chunk else { break };
            tokio::time::timeout(ORIGIN_IDLE_TIMEOUT, send.send_data(chunk))
                .await
                .map_err(|_| anyhow!("HTTP/3 client stopped reading response"))??;
        }
    }
    send.finish().await?;
    tracing::debug!("HTTP/3 response stream finished");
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
    // A loopback request claiming internal relay identity but carrying the
    // wrong capability must never silently become an ordinary TCP request.
    // Public, untrusted clients' spoofed identity headers remain stripped.
    if source.is_none()
        && token.is_some()
        && remote
            .parse::<IpAddr>()
            .is_ok_and(|address| address.is_loopback())
    {
        return Err(());
    }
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
