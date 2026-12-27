use super::{ProxyService, RequestLogContext, compute_paths};
use crate::control::compute_routing::{
    PATH_KIND_EDGE_INGRESS, PATH_KIND_EDGE_MESH, PATH_KIND_LOCAL_UNIX,
};
use crate::runtime::performance::{AppliedPolicy, SitePerformance};
use anyhow::Result as AnyhowResult;
use http::Uri;
use pingora::{Error, Result, protocols::tls::ALPN, proxy::Session, upstreams::peer::HttpPeer};
use pingora_error::ErrorType::{HTTPStatus, InternalError};
use std::{
    net::{IpAddr, SocketAddr},
    path::PathBuf,
    sync::Arc,
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use url::{Position, Url};

const WEBSOCKET_PEER_GROUP_BIT: u64 = 1 << 63;
const COMPUTE_DEPLOYMENT_HEADER: &str = "x-openflare-compute-deployment";
const COMPUTE_GRANT_HEADER: &str = "x-openflare-compute-grant";
const COMPUTE_CONNECT_TIMEOUT: Duration = Duration::from_millis(750);

fn is_websocket_upgrade_header(req: &pingora_http::RequestHeader) -> bool {
    req.version == http::Version::HTTP_11
        && req
            .headers
            .get(http::header::UPGRADE)
            .is_some_and(|value| value.as_bytes().eq_ignore_ascii_case(b"websocket"))
}

fn apply_peer_policy(
    peer: &mut HttpPeer,
    performance: &AppliedPolicy,
    site: Option<&SitePerformance>,
    websocket_upgrade: bool,
) {
    if let Some(settings) = &performance.policy.settings {
        peer.group_key = performance.upstream_generation;
        settings.upstream.configure(peer);
    }
    if let Some(site) = site {
        site.configure_peer(peer);
    }
    if websocket_upgrade {
        peer.group_key |= WEBSOCKET_PEER_GROUP_BIT;
        peer.options.alpn = ALPN::H1;
        peer.options.read_timeout = None;
    }
}

fn failure_reason(error: Option<&Error>) -> &'static str {
    use pingora_error::ErrorType::*;
    let Some(error) = error else {
        return "edge_response";
    };
    match error.etype() {
        ConnectRefused => "origin_refused",
        ConnectNoRoute => "origin_no_route",
        ConnectTimedout => "origin_connect_timeout",
        ConnectError | ConnectProxyFailure | BindError | SocketError => "origin_connect",
        TLSHandshakeTimedout => "origin_tls_timeout",
        TLSHandshakeFailure | HandshakeError | TLSWantX509Lookup => "origin_tls",
        InvalidCert => "origin_certificate",
        HTTPStatus(504) => "origin_read_timeout",
        HTTPStatus(502) => "origin_invalid",
        _ if error.esource() != &pingora::ErrorSource::Upstream => "edge_internal",
        ReadTimedout => "origin_read_timeout",
        WriteTimedout => "origin_write_timeout",
        ReadError => "origin_read",
        WriteError => "origin_write",
        ConnectionClosed => "origin_closed",
        InvalidHTTPHeader | H1Error | H2Error | InvalidH2 => "origin_protocol",
        _ => "origin_failed",
    }
}

impl RequestLogContext {
    // Only record the final outcome. Raw errors can include peers, credentials or URLs.
    pub(super) fn request_failure(
        &self,
        status: u16,
        error: Option<&Error>,
    ) -> Option<Box<crate::telemetry::RequestFailure>> {
        if !(500..600).contains(&status) {
            return None;
        }
        let route = self.matched.as_ref().map(|m| m.route());
        let reason = self.failure_reason.unwrap_or_else(|| {
            if route.is_some_and(|route| route.is_compute()) {
                return if status == 504 {
                    "compute_timeout"
                } else {
                    "compute_unavailable"
                };
            }
            if route.is_some_and(|route| route.is_tunnel()) && status == 503 {
                return "tunnel_unavailable";
            }
            failure_reason(error)
        });
        // Reuse the selected snapshot, including the final pool offset after retries.
        let origin = route
            .filter(|r| !r.is_compute() && !r.is_tunnel() && self.upstream_index > 0)
            .and_then(|route| {
                let target = if let Some(target) = self.pages_api.as_deref() {
                    target
                } else {
                    let upstreams = route.upstreams();
                    let index =
                        self.upstream_start.wrapping_add(self.upstream_index - 1) % upstreams.len();
                    upstreams[index].parsed().ok()?
                };
                Some(format!(
                    "{}:{}",
                    target.host_str()?,
                    target.port_or_known_default()?
                ))
            });
        let attempts = origin
            .as_ref()
            .and_then(|_| u32::try_from(self.upstream_index).ok());
        Some(Box::new(crate::telemetry::RequestFailure {
            reason: reason.into(),
            origin,
            attempts,
        }))
    }

    pub(super) fn origin_attempts_exhausted(&self) -> bool {
        self.request_policy
            .as_deref()
            .or_else(|| {
                self.matched
                    .as_ref()
                    .and_then(|m| m.route().performance.as_deref())
            })
            .and_then(|site| site.max_retries)
            .is_some_and(|limit| self.upstream_index >= limit)
    }
}

impl ProxyService {
    pub(super) async fn select_upstream(
        &self,
        session: &mut Session,
        ctx: &mut RequestLogContext,
    ) -> Result<Box<HttpPeer>> {
        let matched = ctx
            .matched
            .as_ref()
            .ok_or_else(|| Error::explain(HTTPStatus(503), "configuration is not ready"))?;
        let route = matched.route();
        if route.is_compute() {
            return self.select_compute_upstream(session, ctx).await;
        }
        let site = ctx
            .request_policy
            .as_deref()
            .or(route.performance.as_deref());
        let pages_target = ctx.pages_api.as_deref();
        let websocket_upgrade = (matched.snapshot().config.websocket || pages_target.is_some())
            && is_websocket_upgrade_header(session.req_header());
        if let Some(tunnel_id) = route.tunnel_id.filter(|_| route.is_tunnel()) {
            return self
                .select_tunnel_upstream(tunnel_id, websocket_upgrade, ctx)
                .await;
        }
        let performance = ctx
            .node_policy
            .get_or_insert_with(|| self.performance.current());
        let upstreams = route.upstreams();
        let count = if pages_target.is_some() {
            1
        } else {
            upstreams.len()
        };
        let attempts = site
            .and_then(|s| s.max_retries)
            .map_or(count, |limit| count.min(limit));
        let mut last_error = None;
        while ctx.upstream_index < attempts {
            let index = ctx.upstream_start.wrapping_add(ctx.upstream_index) % count;
            ctx.upstream_index += 1;
            let upstream = if let Some(target) = pages_target {
                target
            } else {
                upstreams[index]
                    .parsed()
                    .map_err(|error| Error::because(InternalError, "invalid upstream", error))?
            };
            let (host, port) = upstream_address(upstream)
                .map_err(|error| Error::because(InternalError, "invalid upstream", error))?;
            match tokio::net::lookup_host((host, port)).await {
                Ok(mut addresses) => {
                    if let Some(address) = addresses.next() {
                        let tls = upstream.scheme() == "https";
                        let sni = if route.is_pages() {
                            host
                        } else if !route.origin_host.is_empty() {
                            route
                                .origin_host
                                .split(':')
                                .next()
                                .unwrap_or(&route.origin_host)
                        } else if tls && host.parse::<IpAddr>().is_ok() {
                            ctx.host.as_str()
                        } else {
                            host
                        };
                        return Ok(Self::configure_peer(
                            address,
                            tls,
                            sni.to_owned(),
                            performance,
                            site,
                            websocket_upgrade,
                        ));
                    }
                }
                Err(error) => last_error = Some(error),
            };
        }
        if let Some(error) = last_error {
            ctx.failure_reason = Some("origin_dns");
            return Err(Error::because(
                HTTPStatus(502),
                "failed to resolve upstream",
                error,
            ));
        }
        ctx.failure_reason = Some("origin_unavailable");
        Err(Error::explain(
            HTTPStatus(502),
            "route has no available upstream",
        ))
    }

    async fn select_compute_upstream(
        &self,
        session: &Session,
        ctx: &mut RequestLogContext,
    ) -> Result<Box<HttpPeer>> {
        if ctx.compute_deployment.is_none() {
            let release = ctx.compute_release.as_ref().ok_or_else(|| {
                Error::explain(
                    HTTPStatus(503),
                    "Compute application has no active deployment",
                )
            })?;
            ctx.compute_deployment = Some(release.deployment_id);
            if let Some(route) = &release.remote {
                let request = session.req_header();
                let explore = compute_paths::latency_sample(&request.method)
                    && !request
                        .headers
                        .contains_key(http::header::TRANSFER_ENCODING)
                    && request
                        .headers
                        .get(http::header::CONTENT_LENGTH)
                        .is_none_or(|length| length.as_bytes() == b"0");
                ctx.remote_compute = Some(self.compute_paths.start(
                    route.clone(),
                    explore,
                    self.mesh.get().map(Arc::as_ref),
                ));
            }
            let local_deployment = if release.rolling {
                release
                    .remote
                    .as_ref()
                    .map_or(0, |route| route.local_deployment_id)
            } else {
                release.deployment_id
            };
            let has_signed_local_unix = release.remote.as_ref().is_some_and(|r| {
                r.paths
                    .iter()
                    .any(|p| p.valid() && p.path_kind() == PATH_KIND_LOCAL_UNIX)
            });
            if let Some(ingress) = &self.compute_ingress {
                if !has_signed_local_unix
                    && local_deployment != 0
                    && ingress.ready(release.project_id, local_deployment)
                    && !(ingress.busy()
                        && ctx
                            .remote_compute
                            .as_ref()
                            .is_some_and(|remote| remote.has_available_path))
                {
                    let mut peer = HttpPeer::new_uds(&ingress.socket, false, String::new())?;
                    peer.options.alpn = ALPN::H1;
                    peer.options.connection_timeout = Some(Duration::from_millis(250));
                    peer.options.read_timeout = Some(Duration::from_secs(4));
                    peer.options.write_timeout = Some(Duration::from_secs(3));
                    peer.options.idle_timeout = Some(Duration::from_secs(5));
                    ctx.compute_deployment = Some(local_deployment);
                    return Ok(Box::new(peer));
                }
            }
        }
        let Some(remote) = &mut ctx.remote_compute else {
            return Err(Error::explain(
                HTTPStatus(503),
                "compute deployment is unavailable",
            ));
        };
        while !remote.remaining().is_zero() {
            if remote.addresses.is_empty() {
                if let Some(index) = remote.candidates.pop_front() {
                    self.resolve_compute_path(remote, index).await;
                } else if let Some((index, addresses)) = remote.deferred_addresses.pop_front() {
                    remote.active_path = Some(index);
                    remote.addresses = addresses;
                } else {
                    break;
                }
            }
            let Some(address) = remote.addresses.pop_front() else {
                continue;
            };
            let relay = remote
                .active_path
                .map(|index| &remote.route.paths[index])
                .expect("resolved addresses belong to a Compute path");
            if !relay.valid() {
                remote.addresses.clear();
                continue;
            }
            let budget = remote.remaining();
            let (mut peer, max_connect) = match &address {
                compute_paths::ComputeTargetAddr::Unix(socket_path) => {
                    let sock_str = socket_path.to_str().ok_or_else(|| {
                        Error::explain(HTTPStatus(503), "non-UTF-8 compute unix socket path")
                    })?;
                    (
                        HttpPeer::new_uds(sock_str, false, String::new())?,
                        Duration::from_millis(250),
                    )
                }
                compute_paths::ComputeTargetAddr::Socket(sock_addr) => {
                    let mut peer = HttpPeer::new(*sock_addr, false, String::new());
                    peer.group_key = rand::random();
                    (peer, COMPUTE_CONNECT_TIMEOUT)
                }
                compute_paths::ComputeTargetAddr::Mesh(hop) => {
                    let Some(mesh) = self.mesh.get() else {
                        continue;
                    };
                    let connector = match crate::compute::connector(
                        mesh,
                        hop,
                        &remote.route,
                        relay,
                        budget,
                        remote.has_fallback(),
                    ) {
                        Ok(connector) => connector,
                        Err(error) => {
                            tracing::debug!(%error, %hop, "Edge Compute path changed before connection");
                            continue;
                        }
                    };
                    let mut peer =
                        HttpPeer::new(SocketAddr::from(([127, 0, 0, 1], 0)), false, String::new());
                    // A scoped stream must never be reused for another invocation.
                    peer.group_key = rand::random();
                    peer.options.custom_l4 = Some(Arc::new(connector));
                    (peer, COMPUTE_CONNECT_TIMEOUT)
                }
            };
            let timeout = remote.remaining().min(max_connect);
            if timeout.is_zero() {
                break;
            }
            peer.options.alpn = ALPN::H1;
            peer.options.connection_timeout = Some(timeout);
            peer.options.total_connection_timeout = Some(timeout);
            peer.options.read_timeout = Some(Duration::from_secs(9));
            peer.options.write_timeout = Some(Duration::from_secs(3));
            peer.options.idle_timeout = Some(Duration::from_secs(15));
            ctx.compute_deployment = Some(relay.deployment_id);
            remote.attempt = Some(compute_paths::Attempt::new(address));
            return Ok(Box::new(peer));
        }
        Err(Error::explain(
            HTTPStatus(503),
            "no eligible Compute endpoint is reachable",
        ))
    }

    async fn resolve_compute_path(&self, remote: &mut compute_paths::RemoteRequest, index: usize) {
        let relay = &remote.route.paths[index];
        if !relay.valid() {
            return;
        }
        if relay.path_kind() == PATH_KIND_LOCAL_UNIX {
            let socket_path = relay.socket_path.trim();
            if socket_path.is_empty() {
                return;
            }
            remote
                .addresses
                .push_back(compute_paths::ComputeTargetAddr::Unix(PathBuf::from(
                    socket_path,
                )));
            self.compute_paths
                .order_addresses(relay, &mut remote.addresses);
            remote.active_path = Some(index);
            return;
        }
        if relay.path_kind() == PATH_KIND_EDGE_MESH {
            if let Some(addresses) = remote.mesh_addresses.remove(&index) {
                remote.addresses = addresses;
                self.compute_paths
                    .order_addresses(relay, &mut remote.addresses);
                remote.active_path = Some(index);
            }
            return;
        }
        if relay.path_kind() == PATH_KIND_EDGE_INGRESS {
            if let Some((address, _)) = self.tunnel_ingress.compute_endpoint(relay.node_id).await {
                remote
                    .addresses
                    .push_back(compute_paths::ComputeTargetAddr::Socket(address));
                remote.active_path = Some(index);
            }
            return;
        }
    }

    async fn select_tunnel_upstream(
        &self,
        tunnel_id: u64,
        websocket_upgrade: bool,
        ctx: &mut RequestLogContext,
    ) -> Result<Box<HttpPeer>> {
        if ctx.upstream_index == 0 {
            ctx.tunnel_relays = self.tunnel_routing.endpoints_for_tunnel(tunnel_id);
        }
        let now_unix = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs();
        let site = ctx.request_policy.as_deref().or_else(|| {
            ctx.matched
                .as_ref()
                .and_then(|m| m.route().performance.as_deref())
        });
        let performance = ctx
            .node_policy
            .get_or_insert_with(|| self.performance.current());
        let attempts = site.and_then(|s| s.max_retries).unwrap_or(usize::MAX);
        while ctx.upstream_index < ctx.tunnel_relays.len().min(attempts) {
            let endpoint = &ctx.tunnel_relays[ctx.upstream_index];
            ctx.upstream_index += 1;
            if endpoint.mesh_target.is_empty() || endpoint.valid_until_unix <= now_unix {
                continue;
            }
            ctx.using_mesh_tunnel = false;
            let mut peer = if endpoint.is_colocated {
                let Some(address) = self
                    .tunnel_ingress
                    .addresses(tunnel_id)
                    .await
                    .into_iter()
                    .next()
                else {
                    continue;
                };
                Self::configure_peer(
                    address,
                    false,
                    String::new(),
                    performance,
                    site,
                    websocket_upgrade,
                )
            } else {
                let Some(connector) = self.mesh.get().and_then(|mesh| {
                    crate::tunnel::connector(mesh, &endpoint.mesh_target, tunnel_id)
                }) else {
                    continue;
                };
                let mut peer = Self::configure_peer(
                    SocketAddr::from(([127, 0, 0, 1], 0)),
                    false,
                    String::new(),
                    performance,
                    site,
                    websocket_upgrade,
                );
                peer.group_key = rand::random();
                peer.options.idle_timeout = Some(Duration::ZERO);
                peer.options.custom_l4 = Some(Arc::new(connector));
                ctx.using_mesh_tunnel = true;
                peer
            };
            peer.options.alpn = ALPN::H1;
            ctx.using_tunnel_attachment = true;
            return Ok(peer);
        }
        Err(Error::explain(
            HTTPStatus(503),
            "tunnel has no healthy Edge attachment",
        ))
    }

    fn configure_peer(
        address: SocketAddr,
        tls: bool,
        sni: String,
        performance: &AppliedPolicy,
        site: Option<&SitePerformance>,
        websocket_upgrade: bool,
    ) -> Box<HttpPeer> {
        let mut peer = HttpPeer::new(address, tls, sni);
        apply_peer_policy(&mut peer, performance, site, websocket_upgrade);
        Box::new(peer)
    }

    pub(super) fn retry_upstream(
        &self,
        _session: &mut Session,
        _peer: &HttpPeer,
        ctx: &mut RequestLogContext,
        mut error: Box<Error>,
    ) -> Box<Error> {
        if ctx.compute_deployment.is_some() {
            let can_try_another_path = ctx.remote_compute.as_mut().is_some_and(|remote| {
                if let Some(attempt) = remote.attempt.take() {
                    if let Some(relay) = remote.path() {
                        self.compute_paths.failed(
                            relay,
                            Some(attempt.address.clone()),
                            remote.addresses.is_empty(),
                        );
                        self.record_compute_connect_failure(relay, error.to_string());
                        tracing::debug!(
                            deployment = relay.deployment_id,
                            node = relay.node_id,
                            path_kind = relay.path_kind(),
                            address = %attempt.address,
                            elapsed_ms = attempt.started.elapsed().as_millis(),
                            "Compute endpoint connection failed"
                        );
                    }
                }
                remote.defer_address_fallback();
                remote.has_fallback()
            });
            let mut failure =
                Error::because(HTTPStatus(503), "compute executor is unreachable", error);
            failure.set_retry(can_try_another_path);
            return failure;
        }
        let has_fallback = ctx.matched.as_ref().is_some_and(|matched| {
            let route = matched.route();
            if ctx.origin_attempts_exhausted() {
                return false;
            }
            if route.is_tunnel() {
                ctx.upstream_index < ctx.tunnel_relays.len()
            } else {
                !route.is_pages() && ctx.upstream_index < route.upstreams.len()
            }
        });
        if ctx.using_tunnel_attachment {
            error = Error::because(HTTPStatus(503), "Tunnel attachment is unreachable", error);
        }
        error.set_retry(has_fallback);
        error
    }

    pub(super) async fn prepare_upstream_request(
        &self,
        session: &mut Session,
        upstream_request: &mut pingora_http::RequestHeader,
        ctx: &mut RequestLogContext,
    ) -> Result<()> {
        let Some(matched) = &ctx.matched else {
            return Ok(());
        };
        let route = matched.route();
        let pages_api = ctx.pages_api.as_deref();
        if !matched.snapshot().config.websocket
            && pages_api.is_none()
            && upstream_request.headers.contains_key(http::header::UPGRADE)
        {
            upstream_request.remove_header(&http::header::UPGRADE);
            upstream_request.remove_header(&http::header::CONNECTION);
        }
        let mut set_header = |name: &'static str, value: &str| {
            upstream_request
                .insert_header(name, value)
                .map_err(|error| {
                    Error::because(InternalError, "set upstream request header", error)
                })
        };
        let host = if route.is_pages() {
            session
                .req_header()
                .uri
                .authority()
                .map(|value| value.as_str())
                .or_else(|| {
                    session
                        .req_header()
                        .headers
                        .get("host")
                        .and_then(|value| value.to_str().ok())
                })
                .unwrap_or(&ctx.host)
        } else if route.origin_host.is_empty() || route.is_compute() {
            &ctx.host
        } else {
            &route.origin_host
        };
        set_header("host", host)?;
        set_header("x-real-ip", &ctx.remote_ip)?;
        let forwarded = session
            .req_header()
            .headers
            .get("x-forwarded-for")
            .and_then(|value| value.to_str().ok())
            .map_or_else(
                || ctx.remote_ip.clone(),
                |value| format!("{value}, {}", ctx.remote_ip),
            );
        set_header("x-forwarded-for", &forwarded)?;
        set_header(
            "x-forwarded-proto",
            if ctx.https { "https" } else { "http" },
        )?;
        let request = session.req_header();
        let from_h3 = request.version == http::Version::HTTP_3;
        for header in &route.custom_headers {
            let name =
                http::header::HeaderName::from_bytes(header.key.as_bytes()).map_err(|error| {
                    Error::because(InternalError, "invalid configured header name", error)
                })?;
            // Keep the validated length/framing, and avoid advertising trailers
            // that the HTTP/3 boundary already discarded.
            if from_h3
                && (name == http::header::CONTENT_LENGTH
                    || name == http::header::TRANSFER_ENCODING
                    || name == http::header::TRAILER
                    || name == http::header::TE)
            {
                continue;
            }
            upstream_request.insert_header(name, header.value.as_str())?;
        }
        // Pingora chooses H1/H2 before this callback and sets the upstream
        // header version accordingly. Do not override ALPN (H2H1) based on
        // an absent Content-Length: even bodyless OPTIONS/DELETE use pooling.
        let streaming_h3_body = from_h3
            && !request.headers.contains_key(http::header::CONTENT_LENGTH)
            && [http::Method::POST, http::Method::PUT, http::Method::PATCH]
                .contains(&request.method);
        if streaming_h3_body
            && upstream_request.version == http::Version::HTTP_11
            && !session.as_downstream_mut().is_body_done()
        {
            // An open upload can outlive an early origin response. Only the
            // actually negotiated HTTP/1.1 origin connection is single-use;
            // negotiated HTTP/2 keeps its multiplexing and reuse behavior.
            upstream_request.insert_header(http::header::CONNECTION, "close")?;
        }
        if route.site_auth_ttl_hours != 0
            && !route
                .custom_headers
                .iter()
                .any(|header| header.key.eq_ignore_ascii_case("cookie"))
            && upstream_request.headers.contains_key(http::header::COOKIE)
        {
            let cookie = super::request::request_cookie_header(&upstream_request.headers);
            let filtered_cookie = crate::policy::strip_site_auth_cookie(&cookie);
            upstream_request.remove_header(&http::header::COOKIE);
            if !filtered_cookie.is_empty() {
                upstream_request.insert_header(http::header::COOKIE, filtered_cookie)?;
            }
        }
        if let Some(tunnel_id) = route.tunnel_id.filter(|_| route.is_tunnel()) {
            upstream_request.insert_header("x-openflare-tunnel-id", tunnel_id.to_string())?;
            upstream_request.insert_header("x-openflare-route-id", route.id.to_string())?;
            upstream_request.remove_header("x-openflare-relay-auth");
        }
        if ctx.using_mesh_tunnel && !is_websocket_upgrade_header(session.req_header()) {
            // Custom L4 virtual sockets have fd = -1 and must never be returned to Pingora's keepalive pool.
            upstream_request.insert_header(http::header::CONNECTION, "close")?;
        }
        if let Some(deployment) = ctx.compute_deployment {
            for name in [
                "x-agent-token",
                "x-openflare-tunnel-id",
                "x-openflare-route-id",
                "x-openflare-relay-auth",
                "x-openflare-package-sha256",
                openflare_compute_call::NODE_HEADER,
                "x-forwarded-host",
                COMPUTE_GRANT_HEADER,
            ] {
                upstream_request.remove_header(name);
            }
            if route.basic_auth_enabled {
                upstream_request.remove_header(&http::header::AUTHORIZATION);
            }
            if upstream_request.headers.contains_key(http::header::COOKIE) {
                let cookies = upstream_request.headers.get_all(http::header::COOKIE);
                let filtered = crate::policy::strip_compute_credentials(
                    cookies.iter().filter_map(|value| value.to_str().ok()),
                );
                upstream_request.remove_header(&http::header::COOKIE);
                if !filtered.is_empty() {
                    upstream_request.insert_header(http::header::COOKIE, filtered)?;
                }
            }
            upstream_request.insert_header("x-forwarded-for", ctx.remote_ip.as_str())?;
            upstream_request.insert_header(
                "x-forwarded-proto",
                if ctx.https { "https" } else { "http" },
            )?;
            upstream_request.insert_header(COMPUTE_DEPLOYMENT_HEADER, deployment.to_string())?;
            if let Some(relay) = ctx
                .remote_compute
                .as_ref()
                .and_then(compute_paths::RemoteRequest::path)
            {
                if !relay.valid() {
                    return Err(Error::explain(
                        HTTPStatus(503),
                        "compute authorization expired",
                    ));
                }
                upstream_request.insert_header("x-forwarded-host", ctx.host.as_str())?;
                upstream_request.insert_header(
                    openflare_compute_call::NODE_HEADER,
                    relay.node_id.to_string(),
                )?;
                if matches!(
                    relay.path_kind(),
                    PATH_KIND_EDGE_MESH | PATH_KIND_EDGE_INGRESS
                ) {
                    // Each Compute stream carries a single authorized invocation.
                    upstream_request.insert_header(http::header::CONNECTION, "close")?;
                }
                upstream_request.insert_header(COMPUTE_GRANT_HEADER, relay.grant.as_str())?;
            }
            return Ok(());
        }
        let request_uri = &session.req_header().uri;
        let Some(path_and_query) = rewrite_upstream_uri(route, request_uri, pages_api)? else {
            return Ok(());
        };
        if pages_api.is_some()
            && route.basic_auth_enabled
            && !route
                .custom_headers
                .iter()
                .any(|header| header.key.eq_ignore_ascii_case("authorization"))
        {
            upstream_request.remove_header(&http::header::AUTHORIZATION);
        }
        let uri = Uri::builder()
            .path_and_query(path_and_query)
            .build()
            .map_err(|error| Error::because(InternalError, "rewrite Pages API path", error))?;
        upstream_request.set_uri(uri);
        Ok(())
    }
}

fn rewrite_upstream_uri(
    route: &crate::protocol::config::Route,
    request: &Uri,
    pages_api: Option<&Url>,
) -> Result<Option<String>> {
    if route.is_tunnel() {
        return Ok(None);
    }
    if route.pages.is_some() {
        return Ok(pages_api.map(|url| url[Position::BeforePath..Position::AfterQuery].to_owned()));
    }
    let origin = route
        .origin_url
        .parsed()
        .map_err(|error| Error::because(HTTPStatus(502), "invalid origin URI", error))?;
    if origin.path() == "/" && origin.query().is_none() {
        return Ok(None);
    }
    let mut path = format!(
        "{}{}",
        origin.path(),
        request.path().trim_start_matches('/')
    );
    if let Some(query) = origin.query().or_else(|| request.query()) {
        path.push('?');
        path.push_str(query);
    }
    Ok(Some(path))
}

fn upstream_address(parsed: &Url) -> AnyhowResult<(&str, u16)> {
    if !matches!(parsed.scheme(), "http" | "https") {
        anyhow::bail!("unsupported upstream scheme: {}", parsed.scheme());
    }
    let host = parsed
        .host_str()
        .ok_or_else(|| anyhow::anyhow!("upstream has no host"))?
        .trim_start_matches('[')
        .trim_end_matches(']');
    let port = parsed
        .port_or_known_default()
        .ok_or_else(|| anyhow::anyhow!("upstream has no port"))?;
    Ok((host, port))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::runtime::performance::{NodePolicy, Settings};
    use pingora::upstreams::peer::Peer;
    use pingora_http::RequestHeader;
    use std::time::Duration;

    fn test_addr() -> SocketAddr {
        "127.0.0.1:443".parse().unwrap()
    }

    fn policy_with(upstream_alpn: &str) -> AppliedPolicy {
        let mut settings: Settings =
            serde_json::from_str(include_str!("../../tests/performance_policy.json")).unwrap();
        let mut value = serde_json::to_value(&settings).unwrap();
        value["verify_cert"] = serde_json::json!(false);
        value["verify_hostname"] = serde_json::json!(false);
        value["read_timeout"] = serde_json::json!(30);
        value["write_timeout"] = serde_json::json!(30);
        value["upstream_alpn"] = serde_json::json!(upstream_alpn);
        settings = serde_json::from_value(value).unwrap();
        AppliedPolicy {
            policy: NodePolicy {
                settings: Some(settings),
            },
            upstream_generation: 7,
        }
    }

    #[test]
    fn pooled_origin_rewrites_from_the_primary_url_only() {
        let mut route = crate::protocol::config::Route {
            origin_url: serde_json::from_value("https://origin.test/prefix/?fixed=1".into())
                .unwrap(),
            upstreams: serde_json::from_value(serde_json::json!(["https://other.test/node/"]))
                .unwrap(),
            ..Default::default()
        };
        let request = "/orders?item=3".parse().unwrap();
        let path = rewrite_upstream_uri(&route, &request, None).unwrap();
        assert_eq!(path.as_deref(), Some("/prefix/orders?fixed=1"));

        route.origin_url = Default::default();
        let error = rewrite_upstream_uri(&route, &request, None).unwrap_err();
        assert_eq!(error.etype(), &HTTPStatus(502));
    }

    #[test]
    fn pages_peer_and_path_share_one_target_without_fragment() {
        use crate::protocol::config::{PagesDeployment, Route};
        let deployment = PagesDeployment {
            api_proxy_enabled: true,
            api_proxy_path: "/api".into(),
            api_proxy_pass: "https://[2001:db8::1]:8443/base/?lang=en#local".into(),
            ..Default::default()
        };
        let route = Route {
            upstream_type: "pages".into(),
            pages: Some(deployment.clone()),
            ..Default::default()
        };
        for (raw, expected) in [
            ("/api/list", "/base/list?lang=en"),
            ("/api/list?", "/base/list?"),
            ("/api/a+b?q=a%20b&x=2", "/base/a+b?q=a%20b&x=2"),
        ] {
            let target = crate::pages::pages_api_target(&deployment, raw).unwrap();
            assert_eq!(upstream_address(&target).unwrap(), ("2001:db8::1", 8443));
            let request = raw.parse().unwrap();
            let path = rewrite_upstream_uri(&route, &request, Some(&target)).unwrap();
            assert_eq!(path.as_deref(), Some(expected));
        }
        assert!(crate::pages::pages_api_target(&deployment, "/api-extra").is_none());
    }

    #[test]
    fn detects_http11_websocket_upgrade_headers() {
        let mut ws = RequestHeader::build("GET", b"/ws", None).unwrap();
        ws.insert_header("Upgrade", "websocket").unwrap();
        assert!(is_websocket_upgrade_header(&ws));

        let mut ws_case = RequestHeader::build("GET", b"/ws", None).unwrap();
        ws_case.insert_header("Upgrade", "WebSocket").unwrap();
        assert!(is_websocket_upgrade_header(&ws_case));

        let mut h2_ws = RequestHeader::build("GET", b"/ws", None).unwrap();
        h2_ws.set_version(http::Version::HTTP_2);
        h2_ws.insert_header("Upgrade", "websocket").unwrap();
        assert!(!is_websocket_upgrade_header(&h2_ws));

        let mut h2c = RequestHeader::build("GET", b"/ws", None).unwrap();
        h2c.insert_header("Upgrade", "h2c").unwrap();
        assert!(!is_websocket_upgrade_header(&h2c));

        let plain = RequestHeader::build("GET", b"/", None).unwrap();
        assert!(!is_websocket_upgrade_header(&plain));
    }

    #[test]
    fn forces_h1_clears_read_timeout_and_isolates_pool_for_websocket_upgrades() {
        for (alpn_name, expected_alpn) in [("h2h1", ALPN::H2H1), ("h2", ALPN::H2)] {
            let applied = policy_with(alpn_name);

            let mut normal = HttpPeer::new(test_addr(), true, "origin.test".into());
            apply_peer_policy(&mut normal, &applied, None, false);
            assert_eq!(normal.options.alpn.to_string(), expected_alpn.to_string());
            assert_eq!(normal.options.read_timeout, Some(Duration::from_secs(30)));
            assert!(!normal.options.verify_cert);
            assert!(!normal.options.verify_hostname);
            assert_eq!(normal.group_key, 7);

            let mut ws = HttpPeer::new(test_addr(), true, "origin.test".into());
            apply_peer_policy(&mut ws, &applied, None, true);
            assert_eq!(ws.options.alpn.to_string(), ALPN::H1.to_string());
            assert_eq!(ws.options.read_timeout, None);
            assert_eq!(ws.options.write_timeout, Some(Duration::from_secs(30)));
            assert!(!ws.options.verify_cert);
            assert!(!ws.options.verify_hostname);
            assert_eq!(ws.group_key, 7 | WEBSOCKET_PEER_GROUP_BIT);
            assert_ne!(normal.reuse_hash(), ws.reuse_hash());
        }
    }

    #[test]
    fn websocket_peer_without_policy_verifies_tls_and_isolates_pool() {
        let applied = AppliedPolicy {
            policy: NodePolicy::default(),
            upstream_generation: 0,
        };
        let mut normal = HttpPeer::new(test_addr(), true, "origin.test".into());
        apply_peer_policy(&mut normal, &applied, None, false);
        let mut ws = HttpPeer::new(test_addr(), true, "origin.test".into());
        apply_peer_policy(&mut ws, &applied, None, true);

        assert_eq!(ws.options.alpn.to_string(), ALPN::H1.to_string());
        assert_eq!(ws.options.read_timeout, None);
        assert!(ws.options.verify_cert);
        assert!(ws.options.verify_hostname);
        assert_eq!(ws.group_key, WEBSOCKET_PEER_GROUP_BIT);
        assert_ne!(normal.reuse_hash(), ws.reuse_hash());
    }

    #[test]
    fn site_performance_inherits_per_field_isolates_pool_and_keeps_websocket_behavior() {
        let mut applied = policy_with("h1");
        let site_a: SitePerformance = serde_json::from_value(serde_json::json!({
            "read_timeout": 0,
            "idle_timeout": 0,
            "verify_hostname": true,
            "upstream_alpn": "h2h1",
            "write_timeout": 45
        }))
        .unwrap();
        let site_b: SitePerformance = serde_json::from_value(serde_json::json!({
            "connection_timeout": 12
        }))
        .unwrap();

        let mut base = HttpPeer::new(test_addr(), true, "origin.test".into());
        apply_peer_policy(&mut base, &applied, None, false);

        let mut peer_a = HttpPeer::new(test_addr(), true, "origin.test".into());
        apply_peer_policy(&mut peer_a, &applied, Some(&site_a), false);
        assert_eq!(peer_a.options.connection_timeout, Some(Duration::from_secs(3)));
        assert_eq!(
            peer_a.options.total_connection_timeout,
            Some(Duration::from_secs(8))
        );
        assert_eq!(peer_a.options.read_timeout, None);
        assert_eq!(peer_a.options.idle_timeout, None);
        assert_eq!(peer_a.options.write_timeout, Some(Duration::from_secs(45)));
        assert_eq!(peer_a.options.alpn.to_string(), ALPN::H2H1.to_string());
        // Enabling verify_hostname always forces certificate verification.
        assert!(peer_a.options.verify_hostname);
        assert!(peer_a.options.verify_cert);
        assert_eq!(peer_a.group_key & WEBSOCKET_PEER_GROUP_BIT, 0);
        assert_ne!(base.reuse_hash(), peer_a.reuse_hash());

        // Overriding connection_timeout alone leaves total_connection_timeout inherited from the node.
        let mut peer_b = HttpPeer::new(test_addr(), true, "origin.test".into());
        apply_peer_policy(&mut peer_b, &applied, Some(&site_b), false);
        assert_eq!(peer_b.options.connection_timeout, Some(Duration::from_secs(12)));
        assert_eq!(
            peer_b.options.total_connection_timeout,
            Some(Duration::from_secs(8))
        );
        assert_ne!(peer_a.reuse_hash(), peer_b.reuse_hash());

        // Hot-reloading the node policy updates generation and inherited fields for site_a.
        applied.upstream_generation += 1;
        let mut peer_a_reloaded = HttpPeer::new(test_addr(), true, "origin.test".into());
        apply_peer_policy(&mut peer_a_reloaded, &applied, Some(&site_a), false);
        assert_ne!(peer_a.group_key, peer_a_reloaded.group_key);
        assert_ne!(peer_a.reuse_hash(), peer_a_reloaded.reuse_hash());

        // WebSocket upgrades keep ALPN::H1, unlimited read timeout, and bit-63 pool isolation even with site overrides.
        let site_h2: SitePerformance = serde_json::from_value(serde_json::json!({
            "upstream_alpn": "h2",
            "read_timeout": 5,
            "write_timeout": 12,
            "verify_hostname": true
        }))
        .unwrap();
        let mut ws_site = HttpPeer::new(test_addr(), true, "origin.test".into());
        apply_peer_policy(&mut ws_site, &applied, Some(&site_h2), true);
        assert_eq!(ws_site.options.alpn.to_string(), ALPN::H1.to_string());
        assert_eq!(ws_site.options.read_timeout, None);
        assert_eq!(ws_site.options.write_timeout, Some(Duration::from_secs(12)));
        assert!(ws_site.options.verify_cert);
        assert!(ws_site.options.verify_hostname);
        assert_ne!(ws_site.group_key & WEBSOCKET_PEER_GROUP_BIT, 0);
        assert_ne!(peer_a_reloaded.reuse_hash(), ws_site.reuse_hash());
    }
}
