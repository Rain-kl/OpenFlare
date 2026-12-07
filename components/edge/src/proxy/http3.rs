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
    sync::{mpsc, Arc},
    thread,
    time::Duration,
};
use tokio::sync::oneshot;

pub(super) const AUTH_HEADER: &str = "x-openflare-internal-h3-auth";
pub(super) const IP_HEADER: &str = "x-openflare-internal-h3-ip";
const MAX_CONNECTIONS: usize = 256;
const MAX_IN_FLIGHT_REQUESTS: usize = 512;
const MAX_REQUEST_BODY: usize = 256 * 1024 * 1024;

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
        if !current.route_for_host(server_name)?.enable_https {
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
                        tracing::info!(%udp, "HTTP/3 UDP listener active");
                        let _ = ready_tx.send(Ok(()));
                        serve(endpoint, target, secret, state, stop_rx).await;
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

async fn serve(
    endpoint: Endpoint,
    target: SocketAddr,
    secret: Arc<str>,
    state: SnapshotStore,
    mut stop: oneshot::Receiver<()>,
) {
    let permits = Arc::new(tokio::sync::Semaphore::new(MAX_CONNECTIONS));
    let requests = Arc::new(tokio::sync::Semaphore::new(MAX_IN_FLIGHT_REQUESTS));
    loop {
        tokio::select! {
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
                let secret = Arc::clone(&secret);
                let state = state.clone();
                let requests = Arc::clone(&requests);
                tokio::spawn(async move {
                    let _permit = permit;
                    if let Err(error) = serve_connection(incoming, peer_ip, target, secret, state, requests).await {
                        tracing::debug!(%error, "HTTP/3 connection finished with an error");
                    }
                });
            }
        }
    }
    endpoint.close(0_u32.into(), b"server shutdown");
    if tokio::time::timeout(Duration::from_secs(3), endpoint.wait_idle())
        .await
        .is_err()
    {
        tracing::debug!("HTTP/3 connections exceeded shutdown drain deadline");
    }
}

async fn serve_connection(
    incoming: quinn::Incoming,
    peer_ip: IpAddr,
    target: SocketAddr,
    secret: Arc<str>,
    state: SnapshotStore,
    requests: Arc<tokio::sync::Semaphore>,
) -> Result<()> {
    let conn = incoming.await.context("QUIC handshake")?;
    let sni = conn
        .handshake_data()
        .and_then(|data| data.downcast::<quinn::crypto::rustls::HandshakeData>().ok())
        .and_then(|data| data.server_name)
        .context("HTTP/3 connection has no authenticated SNI")?;
    let sni = Arc::<str>::from(sni);
    let mut h3 = h3::server::builder()
        .build::<_, Bytes>(H3Connection::new(conn))
        .await
        .context("HTTP/3 control streams")?;
    while let Some(resolver) = h3.accept().await.context("accept HTTP/3 request")? {
        let secret = Arc::clone(&secret);
        let state = state.clone();
        let sni = Arc::clone(&sni);
        let Ok(permit) = requests.clone().try_acquire_owned() else {
            tracing::warn!("HTTP/3 active request admission limit reached");
            // Dropping the resolver rejects the stream without admitting any
            // additional local HTTPS request while the system is saturated.
            continue;
        };
        tokio::spawn(async move {
            let _permit = permit;
            if let Err(error) = forward(resolver, peer_ip, target, secret, state, sni).await {
                tracing::debug!(%peer_ip, %error, "HTTP/3 request failed");
            }
        });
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
            | "cf-connecting-ip"
            | "x-forwarded-for"
            | "x-real-ip"
            | "host"
    )
}

async fn forward(
    resolver: h3::server::RequestResolver<H3Connection, Bytes>,
    peer_ip: IpAddr,
    tls: SocketAddr,
    secret: Arc<str>,
    state: SnapshotStore,
    sni: Arc<str>,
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
    // HTTP/3 has no Transfer-Encoding header. Reject declared bodies beyond
    // admission before touching the local HTTPS listener.
    let declared_size = request
        .headers()
        .get(http::header::CONTENT_LENGTH)
        .and_then(|value| value.to_str().ok())
        .and_then(|value| value.parse::<u64>().ok());
    if declared_size.is_some_and(|size| size > MAX_REQUEST_BODY as u64) {
        return send_status(&mut send, http::StatusCode::PAYLOAD_TOO_LARGE).await;
    }
    if matches!(*request.method(), http::Method::GET | http::Method::HEAD) {
        if declared_size.is_some_and(|size| size > 0) {
            return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
        }
        // H3 allows DATA on a GET without Content-Length. Pingora's normal
        // GET path is treated as bodyless, so reject unexpected DATA instead
        // of silently discarding it and bypassing body-sensitive policies.
        match tokio::time::timeout(Duration::from_secs(5), recv.recv_data()).await {
            Ok(Ok(None)) => (),
            Ok(Ok(Some(_))) | Ok(Err(_)) => {
                return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
            }
            Err(_) => return send_status(&mut send, http::StatusCode::REQUEST_TIMEOUT).await,
        }
    }
    let mut target_url = url::Url::parse("https://localhost/")?;
    if target_url.set_host(Some(host)).is_err() {
        return send_status(&mut send, http::StatusCode::BAD_REQUEST).await;
    }
    target_url
        .set_port(Some(tls.port()))
        .map_err(|_| anyhow!("invalid H3 port"))?;
    target_url.set_path(uri.path());
    target_url.set_query(uri.query());
    // Do not disable TLS validation for the local HTTPS hop: verify the
    // exact current certificate from the authoritative Edge snapshot.
    let snapshot = state.current().context("missing HTTP/3 routing snapshot")?;
    let (_, certificate) = snapshot
        .certificate_for_host(host)
        .context("no authorized HTTPS certificate for HTTP/3 host")?;
    let root = reqwest::Certificate::from_der(&certificate.cert.to_der()?)?;
    let client = reqwest::Client::builder()
        .add_root_certificate(root)
        .resolve(host, tls)
        .no_proxy()
        .http1_only()
        .redirect(reqwest::redirect::Policy::none())
        .connect_timeout(Duration::from_secs(3))
        .build()?;
    let mut proxy = client
        .request(request.method().clone(), target_url)
        .header(http::header::HOST, host)
        .header(AUTH_HEADER, secret.as_ref())
        .header(IP_HEADER, peer_ip.to_string())
        .header("cf-connecting-ip", peer_ip.to_string());
    for (name, value) in request.headers() {
        // Request bodies are re-framed as HTTP/1.1 chunked transfer encoding;
        // forwarding the H3 Content-Length would create conflicting framing.
        if !hop_by_hop(name) && name != http::header::CONTENT_LENGTH {
            proxy = proxy.header(name, value);
        }
    }
    let should_stream_body = !matches!(*request.method(), http::Method::GET | http::Method::HEAD);
    if should_stream_body {
        let body =
            futures_util::stream::try_unfold((recv, 0usize), |(mut recv, seen)| async move {
                let Some(mut chunk) = recv.recv_data().await.map_err(std::io::Error::other)? else {
                    return Ok::<_, std::io::Error>(None);
                };
                let len = chunk.remaining();
                let total = seen
                    .checked_add(len)
                    .filter(|sum| *sum <= MAX_REQUEST_BODY)
                    .ok_or_else(|| {
                        std::io::Error::other("HTTP/3 request body exceeds ingress limit")
                    })?;
                Ok(Some((chunk.copy_to_bytes(len), (recv, total))))
            });
        proxy = proxy.body(reqwest::Body::wrap_stream(body));
    }
    let result = proxy.send().await;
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
    while let Some(chunk) = response.chunk().await? {
        send.send_data(chunk).await?;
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
) -> Option<String> {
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
    // Never let these private headers pass through to application origins.
    session.req_header_mut().remove_header(AUTH_HEADER);
    session.req_header_mut().remove_header(IP_HEADER);
    authenticated_client_ip(secret, remote, token.as_deref(), ip.as_deref())
}

#[cfg(test)]
mod tests;
