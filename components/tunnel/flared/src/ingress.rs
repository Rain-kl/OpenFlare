use anyhow::{bail, Context, Result};
use bytes::Bytes;
use http::{HeaderMap, HeaderName, HeaderValue, Method, Request, Response, StatusCode, Version};
use http_body_util::{combinators::BoxBody, BodyExt, Empty, Full, LengthLimitError, Limited};
use hyper::body::{Body, Incoming};
use hyper::server::conn::http1;
use hyper::service::service_fn;
use hyper_util::rt::{TokioIo, TokioTimer};
use openflare_tunnel_common::cidr::{connect_validated_tcp, CidrPolicy, ConnectTargetError};
use openflare_tunnel_common::protocol::{
    HealthCheckResponse, TunnelConnectorConfigResponse, TunnelHTTPRouteRule,
    HEADER_OPENFLARE_ROUTE_ID, HEADER_OPENFLARE_TUNNEL_ID, PATH_CONNECTOR_HEALTH,
};
use openflare_tunnel_common::TUNNEL_VERSION;
use rustls::client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier};
use rustls::pki_types::{CertificateDer, ServerName, UnixTime};
use rustls::{ClientConfig, DigitallySignedStruct, RootCertStore, SignatureScheme};
use serde::Deserialize;
use std::net::SocketAddr;
use std::sync::Arc;
use std::time::Duration;
use tokio::net::TcpListener;
use tokio::sync::{broadcast, OwnedSemaphorePermit, RwLock, Semaphore};
use tokio_rustls::TlsConnector;

pub type RespBody = BoxBody<Bytes, Box<dyn std::error::Error + Send + Sync>>;

const MAX_INGRESS_CONNECTIONS: usize = 256;
const MAX_REQUEST_BODY_BYTES: usize = 64 * 1024 * 1024;
const HEADER_READ_TIMEOUT: Duration = Duration::from_secs(10);

#[derive(Debug, Default, Deserialize)]
struct RouteOptions {
    #[serde(default)]
    insecure_skip_verify: bool,
    #[serde(default)]
    connect_timeout_ms: u64,
    #[serde(default)]
    request_timeout_ms: u64,
    #[serde(default)]
    path_prefix: String,
}

#[derive(Debug, Clone)]
pub struct CompiledRoute {
    pub rule: TunnelHTTPRouteRule,
    pub path_prefix: String,
    pub insecure_skip_verify: bool,
    pub connect_timeout: Duration,
    pub request_timeout: Duration,
    pub target_tls: bool,
    pub target_host: String,
    pub target_port: u16,
}

pub struct IngressState {
    config: RwLock<Arc<IngressConfig>>,
    tls_verified: TlsConnector,
    tls_insecure: TlsConnector,
}

#[derive(Default)]
struct IngressConfig {
    routes: Vec<CompiledRoute>,
    policy: CidrPolicy,
}

impl IngressState {
    pub fn new() -> Result<Self> {
        let mut roots = RootCertStore::empty();
        roots.extend(webpki_roots::TLS_SERVER_ROOTS.iter().cloned());
        let verified_cfg =
            ClientConfig::builder_with_provider(Arc::new(rustls::crypto::ring::default_provider()))
                .with_safe_default_protocol_versions()?
                .with_root_certificates(roots)
                .with_no_client_auth();

        let insecure_cfg =
            ClientConfig::builder_with_provider(Arc::new(rustls::crypto::ring::default_provider()))
                .with_safe_default_protocol_versions()?
                .dangerous()
                .with_custom_certificate_verifier(Arc::new(NoCertificateVerification))
                .with_no_client_auth();

        Ok(Self {
            config: RwLock::new(Arc::default()),
            tls_verified: TlsConnector::from(Arc::new(verified_cfg)),
            tls_insecure: TlsConnector::from(Arc::new(insecure_cfg)),
        })
    }

    pub async fn update_config(&self, cfg: &TunnelConnectorConfigResponse) -> Result<()> {
        if !cfg.enabled {
            *self.config.write().await = Arc::new(IngressConfig::default());
            return Ok(());
        }

        let policy = CidrPolicy::parse(&cfg.allowed_target_cidrs, &cfg.blocked_target_cidrs)?;
        let mut compiled = Vec::with_capacity(cfg.routes.len());
        for rule in &cfg.routes {
            match compile_route(rule) {
                Ok(c) => compiled.push(c),
                Err(err) => {
                    tracing::warn!(route_id = rule.route_id, target = %rule.target_addr, %err, "skipping invalid tunnel route target");
                }
            }
        }
        *self.config.write().await = Arc::new(IngressConfig {
            routes: compiled,
            policy,
        });
        Ok(())
    }
}

impl IngressConfig {
    fn match_route(&self, headers: &HeaderMap, path: &str) -> Option<&CompiledRoute> {
        if let Some(route_id) = headers
            .get(HEADER_OPENFLARE_ROUTE_ID)
            .and_then(|v| v.to_str().ok())
            .and_then(|s| s.parse::<u64>().ok())
        {
            if let Some(found) = self.routes.iter().find(|r| r.rule.route_id == route_id) {
                return Some(found);
            }
        }

        let host = headers
            .get(http::header::HOST)
            .and_then(|v| v.to_str().ok())
            .map(strip_port)
            .unwrap_or_default();

        self.routes
            .iter()
            .filter(|r| {
                let host_ok = r.rule.domains.is_empty()
                    || (!host.is_empty()
                        && r.rule.domains.iter().any(|d| domain_matches(d, &host)));
                let path_ok = r.path_prefix.is_empty() || path.starts_with(&r.path_prefix);
                host_ok && path_ok
            })
            .max_by_key(|r| r.path_prefix.len())
    }
}

pub async fn spawn_ingress_server(
    mut shutdown: broadcast::Receiver<bool>,
) -> Result<(Arc<IngressState>, SocketAddr)> {
    let state = Arc::new(IngressState::new()?);
    let listener = TcpListener::bind("127.0.0.1:0").await?;
    let addr = listener.local_addr()?;
    let state_clone = state.clone();
    let connections = Arc::new(Semaphore::new(MAX_INGRESS_CONNECTIONS));

    tokio::spawn(async move {
        loop {
            tokio::select! {
                _ = shutdown.recv() => return,
                accepted = listener.accept() => {
                    match accepted {
                        Ok((stream, _)) => {
                            let Ok(permit) = connections.clone().try_acquire_owned() else {
                                continue;
                            };
                            let permit = Arc::new(permit);
                            let _ = stream.set_nodelay(true);
                            let st = state_clone.clone();
                            tokio::spawn(async move {
                                let io = TokioIo::new(stream);
                                let svc = service_fn(move |mut req: Request<Incoming>| {
                                    req.extensions_mut().insert(permit.clone());
                                    let st = st.clone();
                                    async move { Ok::<_, hyper::Error>(handle_request(st, req).await) }
                                });
                                // Edge uses HTTP/1.1 for connector ingress, including WebSocket upgrades.
                                if let Err(err) = http1::Builder::new()
                                    .timer(TokioTimer::new())
                                    .header_read_timeout(HEADER_READ_TIMEOUT)
                                    .max_buf_size(32 * 1024)
                                    .serve_connection(io, svc)
                                    .with_upgrades()
                                    .await
                                {
                                    tracing::debug!(%err, "ingress connection closed");
                                }
                            });
                        }
                        Err(err) => {
                            tracing::warn!(%err, "ingress accept error");
                        }
                    }
                }
            }
        }
    });

    Ok((state, addr))
}

pub async fn handle_request(
    state: Arc<IngressState>,
    mut req: Request<Incoming>,
) -> Response<RespBody> {
    if req.uri().path() == PATH_CONNECTOR_HEALTH && req.method() == Method::GET {
        let payload = HealthCheckResponse {
            status: "ok".to_owned(),
            version: TUNNEL_VERSION.to_owned(),
            role: "connector".to_owned(),
            relay_id: None,
            draining: None,
        };
        let bytes = serde_json::to_vec(&payload).unwrap_or_else(|_| b"{}".to_vec());
        return Response::builder()
            .status(StatusCode::OK)
            .header(http::header::CONTENT_TYPE, "application/json")
            .body(full_body(bytes))
            .unwrap();
    }

    let config = state.config.read().await.clone();
    let Some(route) = config.match_route(req.headers(), req.uri().path()) else {
        return text_response(StatusCode::NOT_FOUND, "tunnel route not found");
    };

    if req.body().size_hint().lower() > MAX_REQUEST_BODY_BYTES as u64 {
        return text_response(
            StatusCode::PAYLOAD_TOO_LARGE,
            "request body exceeds the ingress limit",
        );
    }

    let (stream, _) = match connect_validated_tcp(
        &route.target_host,
        route.target_port,
        &config.policy,
        route.connect_timeout,
    )
    .await
    {
        Ok(conn) => conn,
        Err(ConnectTargetError::Blocked(msg)) => {
            tracing::warn!(route_id = route.rule.route_id, target = %route.rule.target_addr, reason = %msg, "blocked tunnel target by CIDR policy");
            return text_response(StatusCode::FORBIDDEN, &msg);
        }
        Err(ConnectTargetError::Io(err)) => {
            tracing::debug!(route_id = route.rule.route_id, target = %route.rule.target_addr, %err, "failed connecting to private origin");
            return text_response(StatusCode::BAD_GATEWAY, "origin unreachable");
        }
    };

    // Strip internal routing metadata before reaching the user's private service.
    req.headers_mut().remove(HEADER_OPENFLARE_TUNNEL_ID);
    req.headers_mut().remove(HEADER_OPENFLARE_ROUTE_ID);

    if !route.rule.origin_host.trim().is_empty() {
        if let Ok(val) = HeaderValue::from_str(route.rule.origin_host.trim()) {
            req.headers_mut().insert(http::header::HOST, val);
        }
    }

    if route.target_tls {
        let connector = if route.insecure_skip_verify {
            &state.tls_insecure
        } else {
            &state.tls_verified
        };
        let sni_host = if !route.rule.origin_host.trim().is_empty() {
            strip_port(route.rule.origin_host.trim())
        } else {
            route.target_host.clone()
        };
        let Ok(server_name) = ServerName::try_from(sni_host) else {
            return text_response(StatusCode::BAD_GATEWAY, "invalid origin SNI");
        };
        let tls_stream = match tokio::time::timeout(
            route.connect_timeout,
            connector.connect(server_name, stream),
        )
        .await
        {
            Ok(Ok(s)) => s,
            Ok(Err(err)) => {
                tracing::debug!(%err, "TLS handshake to private origin failed");
                return text_response(StatusCode::BAD_GATEWAY, "origin TLS handshake failed");
            }
            Err(_) => {
                return text_response(
                    StatusCode::GATEWAY_TIMEOUT,
                    "origin TLS handshake timed out",
                );
            }
        };
        forward_http_stream(TokioIo::new(tls_stream), req, route.request_timeout).await
    } else {
        forward_http_stream(TokioIo::new(stream), req, route.request_timeout).await
    }
}

async fn forward_http_stream<S>(
    io: S,
    mut req: Request<Incoming>,
    request_timeout: Duration,
) -> Response<RespBody>
where
    S: hyper::rt::Read + hyper::rt::Write + Unpin + Send + 'static,
{
    let is_upgrade = req
        .headers()
        .get(http::header::CONNECTION)
        .and_then(|v| v.to_str().ok())
        .is_some_and(|v| v.to_ascii_lowercase().contains("upgrade"))
        && req.headers().contains_key(http::header::UPGRADE);

    let (mut sender, conn) = match hyper::client::conn::http1::handshake(io).await {
        Ok(pair) => pair,
        Err(err) => {
            tracing::debug!(%err, "origin HTTP handshake failed");
            return text_response(StatusCode::BAD_GATEWAY, "origin handshake failed");
        }
    };

    if is_upgrade {
        if !req.body().is_end_stream() {
            return text_response(
                StatusCode::BAD_REQUEST,
                "upgrade request cannot have a body",
            );
        }
        let permit = req.extensions().get::<Arc<OwnedSemaphorePermit>>().cloned();
        tokio::spawn(async move {
            let _ = conn.with_upgrades().await;
        });
        let client_upgrade = hyper::upgrade::on(&mut req);
        let mut upstream_req = Request::builder()
            .method(req.method().clone())
            .uri(req.uri().clone())
            .version(Version::HTTP_11);
        if let Some(h) = upstream_req.headers_mut() {
            *h = req.headers().clone();
        }
        let Ok(upstream_req) = upstream_req.body(empty_body()) else {
            return text_response(StatusCode::INTERNAL_SERVER_ERROR, "build request failed");
        };
        let mut upstream_resp =
            match tokio::time::timeout(request_timeout, sender.send_request(upstream_req)).await {
                Ok(Ok(response)) => response,
                Ok(Err(err)) => {
                    tracing::debug!(%err, "origin upgrade request failed");
                    return text_response(StatusCode::BAD_GATEWAY, "origin upgrade failed");
                }
                Err(_) => {
                    return text_response(StatusCode::GATEWAY_TIMEOUT, "origin upgrade timed out")
                }
            };
        if upstream_resp.status() == StatusCode::SWITCHING_PROTOCOLS {
            let status = upstream_resp.status();
            let headers = upstream_resp.headers().clone();
            let server_upgrade = hyper::upgrade::on(&mut upstream_resp);
            tokio::spawn(async move {
                let _permit = permit;
                if let (Ok(c), Ok(s)) = (client_upgrade.await, server_upgrade.await) {
                    let mut c_io = TokioIo::new(c);
                    let mut s_io = TokioIo::new(s);
                    let _ = tokio::io::copy_bidirectional(&mut c_io, &mut s_io).await;
                }
            });
            let mut resp = Response::builder()
                .status(status)
                .body(empty_body())
                .unwrap();
            *resp.headers_mut() = headers;
            return resp;
        }
        let (parts, body) = upstream_resp.into_parts();
        return Response::from_parts(parts, body.map_err(Into::into).boxed());
    }

    tokio::spawn(async move {
        let _ = conn.await;
    });

    let (parts, body) = req.into_parts();
    let body = Limited::new(body, MAX_REQUEST_BODY_BYTES).boxed();
    let mut upstream_req = Request::builder()
        .method(parts.method)
        .uri(parts.uri)
        .version(Version::HTTP_11);
    if let Some(headers) = upstream_req.headers_mut() {
        for (k, v) in &parts.headers {
            if !is_hop_by_hop(k) {
                if let (Ok(kn), Ok(vn)) = (
                    HeaderName::from_bytes(k.as_str().as_bytes()),
                    HeaderValue::from_bytes(v.as_bytes()),
                ) {
                    headers.append(kn, vn);
                }
            }
        }
    }
    let Ok(upstream_req) = upstream_req.body(body) else {
        return text_response(
            StatusCode::INTERNAL_SERVER_ERROR,
            "build origin request failed",
        );
    };

    match tokio::time::timeout(request_timeout, sender.send_request(upstream_req)).await {
        Ok(Ok(resp)) => {
            let (resp_parts, resp_body) = resp.into_parts();
            Response::from_parts(resp_parts, resp_body.map_err(Into::into).boxed())
        }
        Ok(Err(err)) => {
            if std::error::Error::source(&err).is_some_and(|cause| cause.is::<LengthLimitError>()) {
                return text_response(
                    StatusCode::PAYLOAD_TOO_LARGE,
                    "request body exceeds the ingress limit",
                );
            }
            tracing::debug!(%err, "origin request failed");
            text_response(StatusCode::BAD_GATEWAY, "origin request failed")
        }
        Err(_) => text_response(StatusCode::GATEWAY_TIMEOUT, "origin request timed out"),
    }
}

fn compile_route(rule: &TunnelHTTPRouteRule) -> Result<CompiledRoute> {
    let opts: RouteOptions = if rule.options_json.trim().is_empty() {
        RouteOptions::default()
    } else {
        serde_json::from_str(&rule.options_json).unwrap_or_default()
    };

    let raw = rule.target_addr.trim();
    if raw.is_empty() {
        bail!("empty target_addr");
    }
    let proto_lower = rule.target_protocol.trim().to_ascii_lowercase();
    let explicit_url = raw.starts_with("http://") || raw.starts_with("https://");
    let target_tls = if explicit_url {
        raw.starts_with("https://")
    } else {
        proto_lower == "https"
    };

    let (target_host, target_port) = if explicit_url {
        let parsed = url::Url::parse(raw).context("parse URL target_addr")?;
        let host = parsed
            .host_str()
            .context("target_addr URL missing host")?
            .to_owned();
        let port = parsed
            .port_or_known_default()
            .unwrap_or(if target_tls { 443 } else { 80 });
        (host, port)
    } else if let Ok(sock) = raw.parse::<SocketAddr>() {
        (sock.ip().to_string(), sock.port())
    } else if let Some((h, p)) = raw.rsplit_once(':') {
        let trimmed_host = h.trim_start_matches('[').trim_end_matches(']').to_owned();
        let port = p.parse::<u16>().context("invalid port in target_addr")?;
        (trimmed_host, port)
    } else {
        (
            raw.trim_start_matches('[').trim_end_matches(']').to_owned(),
            if target_tls { 443 } else { 80 },
        )
    };

    let connect_ms = if opts.connect_timeout_ms > 0 {
        opts.connect_timeout_ms
    } else {
        5000
    };
    let request_ms = if opts.request_timeout_ms > 0 {
        opts.request_timeout_ms
    } else {
        30000
    };

    Ok(CompiledRoute {
        rule: rule.clone(),
        path_prefix: opts.path_prefix.trim().to_owned(),
        insecure_skip_verify: opts.insecure_skip_verify,
        connect_timeout: Duration::from_millis(connect_ms),
        request_timeout: Duration::from_millis(request_ms),
        target_tls,
        target_host,
        target_port,
    })
}

fn strip_port(host: &str) -> String {
    if let Some(rest) = host.strip_prefix('[') {
        if let Some((inner, _)) = rest.split_once(']') {
            return inner.to_ascii_lowercase();
        }
    }
    match host.rsplit_once(':') {
        Some((h, p)) if p.chars().all(|c| c.is_ascii_digit()) => h.to_ascii_lowercase(),
        _ => host.to_ascii_lowercase(),
    }
}

fn domain_matches(pattern: &str, host: &str) -> bool {
    let p = pattern.trim().to_ascii_lowercase();
    if p == host {
        return true;
    }
    if let Some(suffix) = p.strip_prefix("*.") {
        if let Some(prefix) = host.strip_suffix(suffix) {
            return prefix.ends_with('.') && !prefix[..prefix.len() - 1].contains('.');
        }
    }
    false
}

fn is_hop_by_hop(name: &HeaderName) -> bool {
    matches!(
        name.as_str(),
        "connection"
            | "keep-alive"
            | "proxy-authenticate"
            | "proxy-authorization"
            | "te"
            | "trailer"
            | "transfer-encoding"
            | "upgrade"
    )
}

fn full_body(bytes: Vec<u8>) -> RespBody {
    Full::new(Bytes::from(bytes))
        .map_err(|never| match never {})
        .boxed()
}

fn empty_body() -> RespBody {
    Empty::<Bytes>::new()
        .map_err(|never| match never {})
        .boxed()
}

fn text_response(status: StatusCode, msg: &str) -> Response<RespBody> {
    Response::builder()
        .status(status)
        .header(http::header::CONTENT_TYPE, "text/plain; charset=utf-8")
        .body(full_body(msg.as_bytes().to_vec()))
        .unwrap()
}

#[derive(Debug)]
struct NoCertificateVerification;

impl ServerCertVerifier for NoCertificateVerification {
    fn verify_server_cert(
        &self,
        _end_entity: &CertificateDer<'_>,
        _intermediates: &[CertificateDer<'_>],
        _server_name: &ServerName<'_>,
        _ocsp_response: &[u8],
        _now: UnixTime,
    ) -> Result<ServerCertVerified, rustls::Error> {
        Ok(ServerCertVerified::assertion())
    }

    fn verify_tls12_signature(
        &self,
        _message: &[u8],
        _cert: &CertificateDer<'_>,
        _dss: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, rustls::Error> {
        Ok(HandshakeSignatureValid::assertion())
    }

    fn verify_tls13_signature(
        &self,
        _message: &[u8],
        _cert: &CertificateDer<'_>,
        _dss: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, rustls::Error> {
        Ok(HandshakeSignatureValid::assertion())
    }

    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        rustls::crypto::ring::default_provider()
            .signature_verification_algorithms
            .supported_schemes()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn blocks_forbidden_cidr_targets_with_403() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let target_addr = listener.local_addr().unwrap();

        let state = Arc::new(IngressState::new().unwrap());
        let rules = vec![TunnelHTTPRouteRule {
            route_id: 9,
            site_name: "app".into(),
            domains: vec!["app.example.com".into()],
            target_addr: target_addr.to_string(),
            target_protocol: "http".into(),
            origin_host: String::new(),
            options_json: "{}".into(),
        }];
        state
            .update_config(&TunnelConnectorConfigResponse {
                enabled: true,
                routes: rules,
                blocked_target_cidrs: vec!["127.0.0.0/8".into()],
                ..Default::default()
            })
            .await
            .unwrap();

        let gw_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let gw_addr = gw_listener.local_addr().unwrap();
        let st = state.clone();
        tokio::spawn(async move {
            loop {
                if let Ok((stream, _)) = gw_listener.accept().await {
                    let st = st.clone();
                    tokio::spawn(async move {
                        let io = TokioIo::new(stream);
                        let _ =
                            http1::Builder::new()
                                .timer(TokioTimer::new())
                                .serve_connection(
                                    io,
                                    service_fn(move |req| {
                                        let st = st.clone();
                                        async move {
                                            Ok::<_, hyper::Error>(handle_request(st, req).await)
                                        }
                                    }),
                                )
                                .await;
                    });
                }
            }
        });

        let resp = reqwest::Client::new()
            .get(format!("http://{gw_addr}/hello"))
            .header(HEADER_OPENFLARE_ROUTE_ID, "9")
            .send()
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::FORBIDDEN);
    }

    #[tokio::test]
    async fn enforces_max_request_body_limit_with_413_for_oversized_and_streaming_bodies() {
        use http_body_util::BodyExt;
        use hyper::server::conn::http1 as server_http1;

        let origin_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let origin_addr = origin_listener.local_addr().unwrap();
        let origin_hits = Arc::new(std::sync::atomic::AtomicUsize::new(0));
        let origin_hits_srv = origin_hits.clone();
        tokio::spawn(async move {
            loop {
                if let Ok((stream, _)) = origin_listener.accept().await {
                    let hits = origin_hits_srv.clone();
                    tokio::spawn(async move {
                        let io = TokioIo::new(stream);
                        let _ = server_http1::Builder::new()
                            .serve_connection(
                                io,
                                service_fn(move |req: Request<Incoming>| {
                                    let hits = hits.clone();
                                    async move {
                                        hits.fetch_add(1, std::sync::atomic::Ordering::SeqCst);
                                        let body = req.collect().await?.to_bytes();
                                        Ok::<_, hyper::Error>(
                                            Response::builder()
                                                .status(StatusCode::OK)
                                                .body(full_body(body.to_vec()))
                                                .unwrap(),
                                        )
                                    }
                                }),
                            )
                            .await;
                    });
                }
            }
        });

        let state = Arc::new(IngressState::new().unwrap());
        state
            .update_config(&TunnelConnectorConfigResponse {
                enabled: true,
                routes: vec![TunnelHTTPRouteRule {
                    route_id: 11,
                    site_name: "app".into(),
                    domains: vec!["app.example.com".into()],
                    target_addr: origin_addr.to_string(),
                    target_protocol: "http".into(),
                    origin_host: String::new(),
                    options_json: "{}".into(),
                }],
                allowed_target_cidrs: vec!["127.0.0.0/8".into()],
                ..Default::default()
            })
            .await
            .unwrap();

        let gw_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let gw_addr = gw_listener.local_addr().unwrap();
        let st = state.clone();
        tokio::spawn(async move {
            loop {
                if let Ok((stream, _)) = gw_listener.accept().await {
                    let st = st.clone();
                    tokio::spawn(async move {
                        let io = TokioIo::new(stream);
                        let _ = http1::Builder::new()
                            .timer(TokioTimer::new())
                            .serve_connection(
                                io,
                                service_fn(move |req| {
                                    let st = st.clone();
                                    async move {
                                        Ok::<_, hyper::Error>(handle_request(st, req).await)
                                    }
                                }),
                            )
                            .await;
                    });
                }
            }
        });

        let client = reqwest::Client::new();
        // 1. Body above 64 KiB (128 KiB) passes through intact.
        let payload_128k = vec![b'x'; 128 * 1024];
        let resp = client
            .post(format!("http://{gw_addr}/echo"))
            .header(HEADER_OPENFLARE_ROUTE_ID, "11")
            .body(payload_128k.clone())
            .send()
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::OK);
        assert_eq!(resp.bytes().await.unwrap().len(), payload_128k.len());
        assert_eq!(origin_hits.load(std::sync::atomic::Ordering::SeqCst), 1);

        // 2. Declared Content-Length above MAX_REQUEST_BODY_BYTES returns 413 immediately.
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        let mut raw = tokio::net::TcpStream::connect(gw_addr).await.unwrap();
        let req_head = format!(
            "POST /too-big HTTP/1.1\r\nHost: app.example.com\r\nX-OpenFlare-Route-Id: 11\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
            MAX_REQUEST_BODY_BYTES + 1
        );
        raw.write_all(req_head.as_bytes()).await.unwrap();
        let mut head_buf = vec![0u8; 512];
        let n = raw.read(&mut head_buf).await.unwrap();
        let head_text = String::from_utf8_lossy(&head_buf[..n]);
        assert!(head_text.starts_with("HTTP/1.1 413 "), "{head_text}");
        assert_eq!(origin_hits.load(std::sync::atomic::Ordering::SeqCst), 1);

        // 3. Chunked stream exceeding MAX_REQUEST_BODY_BYTES triggers Limited -> 413.
        let mut chunked_stream = tokio::net::TcpStream::connect(gw_addr).await.unwrap();
        let chunked_head = "POST /chunked-too-big HTTP/1.1\r\nHost: app.example.com\r\nX-OpenFlare-Route-Id: 11\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n";
        chunked_stream.write_all(chunked_head.as_bytes()).await.unwrap();
        let chunk_16m = vec![b'z'; 16 * 1024 * 1024];
        let chunk_hdr = format!("{:x}\r\n", chunk_16m.len());
        for _ in 0..4 {
            if chunked_stream.write_all(chunk_hdr.as_bytes()).await.is_err()
                || chunked_stream.write_all(&chunk_16m).await.is_err()
                || chunked_stream.write_all(b"\r\n").await.is_err()
            {
                break;
            }
        }
        let _ = chunked_stream.write_all(b"1\r\n!\r\n0\r\n\r\n").await;
        let mut chunked_resp = vec![0u8; 512];
        let n = chunked_stream.read(&mut chunked_resp).await.unwrap();
        let chunked_text = String::from_utf8_lossy(&chunked_resp[..n]);
        assert!(chunked_text.starts_with("HTTP/1.1 413 "), "{chunked_text}");
    }
}
