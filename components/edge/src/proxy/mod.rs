pub(crate) mod cache;
pub(crate) mod compute_paths;
mod h2_preface;
mod http3;
mod listener;
mod prebuffer;
mod request;
mod request_preview;
mod responses;
mod upstream;

pub use listener::run_server;
pub(crate) use prebuffer::PrebufferedHttpProxy;
pub(crate) use responses::write_local_body;

use crate::{
    config::{MatchedRoute, SnapshotStore},
    policy::{self, RateLimiter},
    protocol::config::TunnelEdgeRelayEndpoint,
    runtime::{
        performance::{AppliedPolicy, LivePolicy, SitePerformance},
        tunnel_routing::LiveTunnelRouting,
    },
    telemetry::{AccessLogBuffer, NodeAccessLog, SiteMatch},
};
use async_trait::async_trait;
use cache::StaticFetch;
use pingora::{
    cache::{storage::HitHandler, CacheMeta, ForcedFreshness},
    proxy::{ProxyHttp, Session},
    upstreams::peer::HttpPeer,
    Error, Result,
};
use pingora_error::ErrorType::{HTTPStatus, InternalError};
use pingora_http::ResponseHeader;
use std::{
    path::PathBuf,
    sync::Arc,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

const RETRY_WITH_SESSION: pingora_error::ErrorType =
    pingora_error::ErrorType::new("StaticAssetNeedsSession");

#[derive(Debug)]
pub struct RequestLogContext {
    request_id: String,
    http_method: &'static str,
    site_match: Option<SiteMatch>,
    started_at: Instant,
    started_at_unix_us: Option<i64>,
    host: String,
    path: String,
    peer_addr: Option<std::net::IpAddr>,
    forwarded_client_ip: bool,
    user_agent: String,
    matched: Option<MatchedRoute>,
    // Pin one policy across cache admission, origin retries and response compression.
    node_policy: Option<Arc<AppliedPolicy>>,
    request_policy: Option<Box<SitePerformance>>,
    transfer_installed: bool,
    transfer: Option<Arc<prebuffer::Transfer>>,
    upstream_index: usize,
    upstream_start: usize,
    tunnel_relays: Vec<TunnelEdgeRelayEndpoint>,
    using_tunnel_attachment: bool,
    using_mesh_tunnel: bool,
    compute_release: Option<crate::control::compute_routing::ActiveRelease>,
    compute_deployment: Option<u64>,
    remote_compute: Option<compute_paths::RemoteRequest>,
    remote_ip: String,
    https: bool,
    request_header_bytes: usize,
    request_limit: u64,
    request_bytes: u64,
    response_rate: u64,
    next_response_write: Option<Instant>,
    static_fetch: StaticFetch,
    cache_request_sent_at: Option<Instant>,
    cache_validation: Option<ResponseHeader>,
    cache_validation_changed_vary: bool,
    pages_api: Option<Box<url::Url>>,
    cache_reason: Option<&'static str>,
    pages_cache_status: Option<&'static str>,
    origin_error_body: Option<bytes::Bytes>,
    origin_error_replaced: bool,
    permit: Option<policy::RequestPermit>,
    pow_cookie: Option<String>,
    waf: Option<policy::WafAudit>,
    detail_state: Option<crate::telemetry::detail::DetailState>,
    failure_reason: Option<&'static str>,
    origin_tcp_rtt_us: Option<u32>,
    waf_responded: bool,
}

impl Default for RequestLogContext {
    fn default() -> Self {
        Self {
            request_id: String::new(),
            http_method: "",
            site_match: None,
            started_at: Instant::now(),
            started_at_unix_us: None,
            host: String::new(),
            path: String::new(),
            peer_addr: None,
            forwarded_client_ip: false,
            user_agent: String::new(),
            matched: None,
            node_policy: None,
            request_policy: None,
            transfer_installed: false,
            transfer: None,
            upstream_index: 0,
            upstream_start: 0,
            tunnel_relays: Vec::new(),
            using_tunnel_attachment: false,
            using_mesh_tunnel: false,
            compute_release: None,
            compute_deployment: None,
            remote_compute: None,
            remote_ip: String::new(),
            https: false,
            request_header_bytes: 0,
            request_limit: 0,
            request_bytes: 0,
            response_rate: 0,
            next_response_write: None,
            static_fetch: StaticFetch::Off,
            cache_request_sent_at: None,
            cache_validation: None,
            cache_validation_changed_vary: false,
            pages_api: None,
            cache_reason: None,
            pages_cache_status: None,
            origin_error_body: None,
            origin_error_replaced: false,
            permit: None,
            pow_cookie: None,
            waf: None,
            detail_state: None,
            failure_reason: None,
            origin_tcp_rtt_us: None,
            waf_responded: false,
        }
    }
}

fn unix_micros_now() -> Option<i64> {
    let elapsed = SystemTime::now().duration_since(UNIX_EPOCH).ok()?;
    i64::try_from(elapsed.as_micros()).ok()
}

impl RequestLogContext {
    fn new(session: &Session, host: Option<&str>) -> Self {
        // Only the external request owns a log record. Never adopt a client header
        // as its identity, including one copied into a cache revalidation request.
        let peer_addr = session
            .as_downstream()
            .client_addr()
            .and_then(|addr| addr.as_inet())
            .map(|addr| policy::normalize_ip(addr.ip()));
        let initial = Self {
            started_at_unix_us: unix_micros_now(),
            // Observe the original verb before any upstream rewrite. Never
            // persist arbitrary extension tokens as long-lived metadata.
            http_method: match session.req_header().method {
                http::Method::GET => "GET",
                http::Method::HEAD => "HEAD",
                http::Method::POST => "POST",
                http::Method::PUT => "PUT",
                http::Method::PATCH => "PATCH",
                http::Method::DELETE => "DELETE",
                http::Method::CONNECT => "CONNECT",
                http::Method::OPTIONS => "OPTIONS",
                http::Method::TRACE => "TRACE",
                _ => "OTHER",
            },
            peer_addr,
            remote_ip: peer_addr.map(|ip| ip.to_string()).unwrap_or_default(),
            request_id: if session.as_downstream().is_subrequest() {
                String::new()
            } else {
                crate::telemetry::new_log_id()
            },
            ..Self::default()
        };
        let Some(host) = host else {
            return initial;
        };
        let req = session.req_header();
        let path = req.uri.path_and_query().map_or("", |value| value.as_str());
        let header_bytes = req
            .headers
            .iter()
            .map(|(name, value)| name.as_str().len() + value.len() + 4)
            .sum::<usize>();
        Self {
            host: host.to_owned(),
            path: req.uri.path().to_owned(),
            request_header_bytes: header_bytes + req.method.as_str().len() + path.len() + 14,
            https: session
                .as_downstream()
                .digest()
                .is_some_and(|digest| digest.ssl_digest.is_some()),
            user_agent: req
                .headers
                .get("user-agent")
                .and_then(|value| value.to_str().ok())
                .unwrap_or_default()
                .to_owned(),
            ..initial
        }
    }
}

pub struct DataPlaneState {
    pub shared: SnapshotStore,
    pub keys: crate::config::CertificateKeyRing,
    pub state_dir: PathBuf,
    pub listeners: crate::runtime::Listeners,
    pub access_logs: AccessLogBuffer,
}

pub struct ProxyService {
    cache: cache::EdgeCache,
    state: SnapshotStore,
    rate_limiter: RateLimiter,
    login_limiter: RateLimiter,
    connections: policy::ConcurrencyLimiter,
    pages_releases: crate::pages::PagesReleases,
    pages_ofpd: crate::pages::ofpd::Reader,
    mesh: Arc<std::sync::OnceLock<Arc<openflare_mesh::Mesh>>>,
    geo_ip: crate::geoip::GeoIpStore,
    pow: policy::PowState,
    access_logs: AccessLogBuffer,
    offline_tls: Option<crate::offline_tls::OfflineTls>,
    http3_port: Option<u16>,
    http3_ready: Option<Arc<std::sync::atomic::AtomicBool>>,
    performance: LivePolicy,
    tunnel_routing: LiveTunnelRouting,
    tunnel_ingress: Arc<crate::runtime::tunnel_ingress::TunnelIngress>,
    compute_ingress: Option<crate::control::compute::Ingress>,
    compute_routes: crate::control::compute_routing::RemoteRoutes,
    compute_paths: compute_paths::PathQuality,
    compute_observations: crate::control::compute_probe::ObservationRecorder,
    security: prebuffer::SecurityRuntime,
}

#[async_trait]
impl ProxyHttp for ProxyService {
    type CTX = RequestLogContext;

    fn new_ctx(&self) -> Self::CTX {
        RequestLogContext::default()
    }

    async fn upstream_peer(
        &self,
        session: &mut Session,
        ctx: &mut Self::CTX,
    ) -> Result<Box<HttpPeer>> {
        let mut peer = self.select_upstream(session, ctx).await?;
        if !session.is_upgrade_req() && !session.as_downstream().is_subrequest() {
            if let Some((header, body)) = ctx
                .request_policy
                .as_ref()
                .and_then(|site| site.transfer_timeouts(&mut peer, session.req_header()))
            {
                if ctx.transfer.is_none() {
                    ctx.transfer = Some(prebuffer::Transfer::new(header, body));
                }
            }
        }
        Ok(peer)
    }

    fn fail_to_connect(
        &self,
        session: &mut Session,
        peer: &HttpPeer,
        ctx: &mut Self::CTX,
        error: Box<Error>,
    ) -> Box<Error> {
        self.retry_upstream(session, peer, ctx, error)
    }

    fn error_while_proxy(
        &self,
        peer: &HttpPeer,
        session: &mut Session,
        error: Box<Error>,
        ctx: &mut Self::CTX,
        client_reused: bool,
    ) -> Box<Error> {
        if error.etype() == &RETRY_WITH_SESSION {
            return error;
        }
        let mut error = error.more_context(format!("Peer: {peer}"));
        if matches!(error.etype(), HTTPStatus(_)) {
            error.set_retry(false);
            return error;
        }
        if ctx.compute_deployment.is_some() {
            if let Some(attempt) = ctx
                .remote_compute
                .as_mut()
                .and_then(|remote| remote.attempt.as_mut())
            {
                attempt.transport_error = error.esource() == &pingora_error::ErrorSource::Upstream;
            }
            if crate::compute::admission_failed(&error) {
                error = Error::because(HTTPStatus(503), "compute executor is unreachable", error);
            } else if matches!(
                error.etype(),
                pingora_error::ErrorType::ReadTimedout | pingora_error::ErrorType::WriteTimedout
            ) {
                error = Error::because(HTTPStatus(504), "compute invocation timed out", error);
            }
            error.set_retry(false);
        } else if ctx.using_tunnel_attachment
            || ctx.origin_attempts_exhausted()
            || !session.req_header().method.is_idempotent()
            || session.as_ref().retry_buffer_truncated()
        {
            error.set_retry(false);
        } else {
            error.retry.decide_reuse(client_reused);
        }
        error
    }

    fn suppress_proxy_warn_log(
        &self,
        _: &Session,
        _: &Self::CTX,
        error: &Error,
        _: pingora::proxy::ProxyWarnLogContext,
    ) -> bool {
        error.etype() == &RETRY_WITH_SESSION
    }

    async fn connected_to_upstream(
        &self,
        _: &mut Session,
        reused: bool,
        _: &HttpPeer,
        #[cfg(unix)] _: std::os::unix::io::RawFd,
        #[cfg(windows)] _: std::os::windows::io::RawSocket,
        digest: Option<&pingora::protocols::Digest>,
        ctx: &mut Self::CTX,
    ) -> Result<()> {
        // Capture kernel TCP RTT for the active upstream socket (fresh or reused) so
        // origin network latency stays decoupled from application/LLM/stream duration.
        ctx.origin_tcp_rtt_us = extract_tcp_rtt_us(digest);
        if let Some(attempt) = ctx
            .remote_compute
            .as_mut()
            .and_then(|remote| remote.attempt.as_mut())
        {
            attempt.connected = Some(attempt.started.elapsed());
            attempt.reused = reused;
        }
        Ok(())
    }

    async fn upstream_response_filter(
        &self,
        session: &mut Session,
        response: &mut ResponseHeader,
        ctx: &mut Self::CTX,
    ) -> Result<()> {
        responses::strip_upstream_site_cookies(response)?;
        let retry_with_session = ctx.static_fetch == StaticFetch::Anonymous
            && session
                .req_header()
                .headers
                .contains_key(http::header::COOKIE)
            && cache::needs_session(session.req_header().uri.path(), response);
        if session.cache.enabled() && response.status == http::StatusCode::NOT_MODIFIED {
            ctx.cache_validation_changed_vary =
                session.cache.maybe_cache_meta().is_some_and(|meta| {
                    cache::validation_changes_vary(meta.response_header(), response)
                });
            ctx.cache_validation = Some(response.clone());
        }
        if let Some(matched) = &ctx.matched {
            self.cache.invalidate_after_response(
                session,
                response,
                matched,
                &ctx.host,
                ctx.cache_validation_changed_vary
                    || (retry_with_session && session.cache.maybe_cache_meta().is_some()),
            );
        }
        // Retry this GET against the same origin before exposing the anonymous
        // response to the client or admitting it to the cache.
        if retry_with_session {
            ctx.static_fetch = StaticFetch::Session;
            ctx.upstream_index -= 1;
            let mut retry = Error::new(RETRY_WITH_SESSION);
            retry.set_retry(true);
            return Err(retry);
        }
        if response.status.is_server_error() {
            ctx.failure_reason = Some(if ctx.compute_deployment.is_some() {
                "compute_response"
            } else {
                "origin_response"
            });
        }
        if let Some(attempt) = ctx
            .remote_compute
            .as_mut()
            .and_then(|remote| remote.attempt.as_mut())
        {
            if !response.status.is_informational() {
                attempt
                    .first_response
                    .get_or_insert_with(|| (attempt.started.elapsed(), response.status));
                attempt.probe_reply = response
                    .headers
                    .get(openflare_compute_call::PROBE_REPLY_HEADER)
                    .and_then(|value| value.to_str().ok())
                    .map(str::to_owned);
                attempt.relay_error = response
                    .headers
                    .get(openflare_compute_call::RELAY_ERROR_HEADER)
                    .and_then(|value| value.to_str().ok())
                    .map(str::to_owned);
            }
        }
        Ok(())
    }

    async fn request_filter(&self, session: &mut Session, ctx: &mut Self::CTX) -> Result<bool> {
        self.handle_request(session, ctx).await
    }

    async fn request_body_filter(
        &self,
        session: &mut Session,
        body: &mut Option<bytes::Bytes>,
        end: bool,
        ctx: &mut Self::CTX,
    ) -> Result<()> {
        if session.was_upgraded() {
            return Ok(());
        }
        request::filter_request_body(session, body, end, ctx)
    }

    async fn response_filter(
        &self,
        session: &mut Session,
        response: &mut ResponseHeader,
        ctx: &mut Self::CTX,
    ) -> Result<()> {
        if let Some(validation) = ctx.cache_validation.as_ref() {
            if ctx.cache_validation_changed_vary {
                cache::use_validation_vary(response, validation)?;
            }
            for value in validation.headers.get_all(http::header::SET_COOKIE) {
                if !response
                    .headers
                    .get_all(http::header::SET_COOKIE)
                    .iter()
                    .any(|existing| existing == value)
                {
                    response.append_header(http::header::SET_COOKIE, value)?;
                }
            }
        }
        self.filter_response(session, response, ctx).await
    }

    fn response_body_filter(
        &self,
        session: &mut Session,
        body: &mut Option<bytes::Bytes>,
        end: bool,
        ctx: &mut Self::CTX,
    ) -> Result<Option<Duration>> {
        self.filter_response_body(session, body, end, ctx)
    }

    async fn fail_to_proxy(
        &self,
        session: &mut Session,
        error: &Error,
        ctx: &mut Self::CTX,
    ) -> pingora::proxy::FailToProxy {
        self.respond_to_failure(session, error, ctx).await
    }

    fn suppress_error_log(&self, _session: &Session, ctx: &Self::CTX, _error: &Error) -> bool {
        ctx.waf_responded
    }

    fn request_cache_filter(&self, session: &mut Session, ctx: &mut Self::CTX) -> Result<()> {
        let Some(matched) = &ctx.matched else {
            return Ok(());
        };
        let route = matched.route();
        if route.is_pages() {
            return Ok(());
        }
        let (Some(policy), Some(route_cache)) = (&matched.snapshot().config.cache, &route.cache)
        else {
            ctx.cache_reason = Some("site_disabled");
            return Ok(());
        };
        if route.site_auth_ttl_hours != 0 || route.basic_auth_enabled {
            ctx.cache_reason = Some("site_auth");
            return Ok(());
        }
        if route.is_compute()
            && (ctx
                .compute_release
                .as_ref()
                .is_none_or(|release| release.rolling)
                || !cache::allows_compute_request(session.req_header()))
        {
            ctx.cache_reason = Some("compute_policy");
            return Ok(());
        }
        let performance = ctx
            .node_policy
            .get_or_insert_with(|| self.performance.current());
        let node = performance.policy.settings.as_ref().map(|s| &s.cache);
        let site = ctx
            .request_policy
            .as_deref()
            .or(route.performance.as_deref());
        if site.is_some_and(|s| s.cache_bypass == Some(true)) {
            ctx.cache_reason = Some("site_bypass");
            return Ok(());
        }
        let tuning = site.map(|site| site.cache(node));
        let standard_headers = route
            .uses_standard_cache()
            .then_some(route.custom_headers.as_slice());
        match self.cache.enable(
            session,
            policy,
            route_cache,
            tuning.as_ref().or(node),
            standard_headers,
        ) {
            Ok(fetch) => ctx.static_fetch = fetch,
            Err(reason) => ctx.cache_reason = Some(reason),
        }
        Ok(())
    }

    fn cache_key_callback(
        &self,
        session: &Session,
        ctx: &mut Self::CTX,
    ) -> Result<pingora::cache::CacheKey> {
        let matched = ctx
            .matched
            .as_ref()
            .ok_or_else(|| Error::explain(InternalError, "cache snapshot disappeared"))?;
        let max_object = session.cache.max_file_size_bytes().unwrap_or_default();
        let route = matched.route();
        let route_revision = matched
            .snapshot()
            .cache_routes
            .get(&route.id)
            .ok_or_else(|| Error::explain(InternalError, "cache route revision disappeared"))?;
        let release_namespace = ctx.compute_release.as_ref().map(|release| {
            format!(
                "{}/compute/{}/{}",
                route_revision, release.deployment_id, release.release_sequence
            )
        });
        let mut key = cache::key(
            session.req_header(),
            if ctx.https { "https" } else { "http" },
            &ctx.host,
            release_namespace.as_deref().unwrap_or(route_revision),
            route.uses_standard_cache(),
        );
        let local_only = ctx
            .request_policy
            .as_deref()
            .or(route.performance.as_deref())
            .is_some_and(|s| s.cache_distributed_enabled == Some(false));
        if local_only {
            // Peer GETs only address untagged objects, including Vary fallbacks.
            key.user_tag = "local".into();
        }
        // Storage checks the live node switch before contacting a peer.
        let distributed_allowed =
            !local_only && cache::allows_distributed_request(session.req_header());
        self.cache.bind_request(
            &mut key,
            route.id,
            &ctx.host,
            session.req_header(),
            max_object,
            distributed_allowed,
        );
        Ok(key)
    }

    async fn proxy_upstream_filter(
        &self,
        session: &mut Session,
        ctx: &mut Self::CTX,
    ) -> Result<bool> {
        if cache::only_if_cached(session.req_header()) {
            ctx.failure_reason = Some("cache_miss");
            return Err(Error::explain(
                HTTPStatus(504),
                "only-if-cached request has no usable cached response",
            ));
        }
        Ok(true)
    }

    fn cache_vary_filter(
        &self,
        meta: &pingora::cache::CacheMeta,
        ctx: &mut Self::CTX,
        request: &pingora_http::RequestHeader,
    ) -> Option<pingora::cache::key::HashBinary> {
        if ctx.static_fetch == StaticFetch::Anonymous
            && request.headers.contains_key(http::header::COOKIE)
            && cache::varies_on(meta.response_header(), "cookie")
        {
            ctx.static_fetch = StaticFetch::Session;
        }
        let custom_headers = ctx
            .matched
            .as_ref()
            .map_or(&[][..], |matched| matched.route().custom_headers.as_slice());
        cache::variance(meta, request, custom_headers)
    }

    async fn cache_hit_filter(
        &self,
        session: &mut Session,
        meta: &CacheMeta,
        _: &mut HitHandler,
        _: bool,
        _: &mut Self::CTX,
    ) -> Result<Option<ForcedFreshness>> {
        Ok(
            cache::request_requires_revalidation(session.req_header(), meta)
                .then_some(ForcedFreshness::ForceExpired),
        )
    }

    fn should_serve_stale(
        &self,
        session: &mut Session,
        _: &mut Self::CTX,
        error: Option<&Error>,
    ) -> bool {
        // Pingora checks the response's stale window before calling this hook.
        !cache::only_if_cached(session.req_header())
            && !cache::request_prohibits_stale(session.req_header())
            && error.is_none_or(|error| error.esource() == &pingora_error::ErrorSource::Upstream)
    }

    fn response_cache_filter(
        &self,
        session: &Session,
        response: &ResponseHeader,
        ctx: &mut Self::CTX,
    ) -> Result<pingora::cache::RespCacheable> {
        let Some((policy, route)) = ctx
            .matched
            .as_ref()
            .and_then(|matched| Some((matched.snapshot().config.cache.as_ref()?, matched.route())))
        else {
            return Err(Error::explain(InternalError, "cache policy disappeared"));
        };
        // Revalidation passes merged cached headers, which can differ from the
        // upstream 304. Decide storage against the actual representation.
        let result = if ctx.request_policy.as_ref().is_some_and(|p| {
            p.response_settings(session.req_header(), response)
                .cache_no_store
                == Some(true)
        }) {
            Err("site_no_store")
        } else if route.uses_standard_cache()
            && (cache::varies_on_client_ip(response)
                || ctx
                    .cache_validation
                    .as_ref()
                    .is_some_and(cache::varies_on_client_ip))
        {
            Err("response_policy")
        } else {
            cache::response_for_request(
                session.req_header(),
                response,
                policy,
                ctx.static_fetch,
                ctx.compute_release.is_some(),
                ctx.cache_validation.as_ref(),
                ctx.cache_request_sent_at
                    .map_or(Duration::ZERO, |sent| sent.elapsed()),
            )
        };
        Ok(match result {
            Ok(meta) => pingora::cache::RespCacheable::Cacheable(meta),
            Err(reason) => {
                ctx.cache_reason = Some(reason);
                pingora::cache::RespCacheable::Uncacheable(
                    pingora::cache::NoCacheReason::OriginNotCache,
                )
            }
        })
    }

    async fn upstream_request_filter(
        &self,
        session: &mut Session,
        request: &mut pingora_http::RequestHeader,
        ctx: &mut Self::CTX,
    ) -> Result<()> {
        self.prepare_upstream_request(session, request, ctx).await?;
        if !session.cache.enabled() {
            ctx.static_fetch = StaticFetch::Off;
        }
        if ctx.static_fetch == StaticFetch::Anonymous {
            // Reserve one attempt for an origin that requires the original session.
            let has_budget = !ctx.origin_attempts_exhausted()
                && ctx
                    .node_policy
                    .as_ref()
                    .and_then(|p| p.policy.settings.as_ref())
                    .is_none_or(|s| ctx.upstream_index < s.startup.max_retries);
            if !has_budget && request.headers.contains_key(http::header::COOKIE) {
                ctx.static_fetch = StaticFetch::Session;
            } else {
                request.remove_header(&http::header::COOKIE);
            }
        }
        if ctx.static_fetch == StaticFetch::Session
            && session
                .cache
                .maybe_cache_meta()
                .is_some_and(|meta| !cache::varies_on(meta.response_header(), "cookie"))
        {
            request.remove_header(&http::header::IF_NONE_MATCH);
            request.remove_header(&http::header::IF_MODIFIED_SINCE);
        }
        // Preserve Pingora's standard authority validation and protocol
        // selection until the request is prepared. Reuse the adapter on retry.
        if !ctx.transfer_installed {
            if let Some(transfer) = &ctx.transfer {
                prebuffer::PrebufferedCustomSession::with_transfer(session, transfer.clone());
                ctx.transfer_installed = true;
            }
        }
        if ctx
            .request_policy
            .as_ref()
            .is_some_and(|s| s.upstream_identity == Some(true))
        {
            request.insert_header(http::header::ACCEPT_ENCODING, "identity")?;
        }
        ctx.request_bytes = 0;
        ctx.cache_validation = None;
        ctx.cache_validation_changed_vary = false;
        ctx.cache_request_sent_at = session.cache.enabled().then(Instant::now);
        Ok(())
    }

    async fn logging(&self, session: &mut Session, error: Option<&Error>, ctx: &mut Self::CTX)
    where
        Self::CTX: Send + Sync,
    {
        if session.as_downstream().is_subrequest() {
            return;
        }
        // Pingora logs a locally handled request before it calls the Custom
        // Session's finish(). Flush an early H3 response only after its upload
        // is validated, so the recorded status is the 200 or 400 actually sent.
        if error.is_none()
            && session.req_header().version == http::Version::HTTP_3
            && session.as_downstream().response_written().is_none()
        {
            if let Err(err) = session.as_downstream_mut().finish_body().await {
                tracing::debug!(%err, "could not finalize HTTP/3 response before logging");
            }
        }
        self.observe_compute_call(session, error, ctx);
        let status = session
            .as_downstream()
            .response_written()
            .map(|response| response.status.as_u16())
            .unwrap_or_default();
        let downstream = session.as_downstream();
        let mut waf = ctx.waf.take();
        let (
            tcp_rtt_us,
            tcp_min_rtt_us,
            tcp_rtt_var_us,
            tcp_retrans,
            tcp_segs_out,
            tls_handshake_ms,
        ) = if self.access_logs.has_capacity() {
            collect_downstream_metrics(downstream.digest(), ctx.https)
        } else {
            (None, None, None, None, None, None)
        };
        // Derive legacy seconds and precise UTC time from the same clock read.
        // Keep using the monotonic clock for elapsed request time.
        let logged_at_unix_us = unix_micros_now();
        let (cache_status, cache_reason) = match ctx.pages_cache_status {
            Some(status) => (status, None),
            None => cache::outcome(session, ctx.cache_reason),
        };
        let log = NodeAccessLog {
            failure: ctx.request_failure(status, error),
            request_id: std::mem::take(&mut ctx.request_id),
            http_method: ctx.http_method.to_owned(),
            site_match: ctx.site_match.take(),
            logged_at_unix: logged_at_unix_us.unwrap_or_default() / 1_000_000,
            logged_at_unix_us,
            started_at_unix_us: ctx.started_at_unix_us,
            remote_addr: std::mem::take(&mut ctx.remote_ip),
            peer_addr: ctx.peer_addr,
            forwarded_client_ip: ctx.forwarded_client_ip,
            host: std::mem::take(&mut ctx.host),
            path: std::mem::take(&mut ctx.path),
            detail_state: Some(
                ctx.detail_state
                    .unwrap_or_else(|| self.access_logs.details.inactive_state()),
            ),
            user_agent: std::mem::take(&mut ctx.user_agent),
            cache_status: cache_status.to_owned(),
            cache_reason: cache_reason.map(std::borrow::Cow::Borrowed),
            status_code: i32::from(status),
            bytes_sent: downstream.body_bytes_sent() as i64,
            request_length: (downstream.body_bytes_read() + ctx.request_header_bytes) as i64,
            request_time_ms: ctx.started_at.elapsed().as_millis() as i64,
            tcp_rtt_us,
            origin_tcp_rtt_us: ctx.origin_tcp_rtt_us,
            tcp_min_rtt_us,
            tcp_rtt_var_us,
            tcp_retrans,
            tcp_segs_out,
            tls_handshake_ms,
            detections: waf.as_mut().map(policy::WafAudit::take_detections),
            waf,
        };
        self.access_logs.push(log);
        if error.is_none() {
            if let Some(custom) = session.as_downstream_mut().as_custom_mut() {
                if let Err(err) = custom.finish_custom().await {
                    tracing::debug!(%err, "could not finish prebuffered session for keepalive");
                }
            }
        }
    }
}

#[cfg(target_os = "linux")]
fn extract_tcp_rtt_us(digest: Option<&pingora::protocols::Digest>) -> Option<u32> {
    digest?
        .socket_digest
        .as_ref()?
        .tcp_info()
        .and_then(|info| (info.tcpi_rtt > 0).then_some(info.tcpi_rtt))
}

#[cfg(not(target_os = "linux"))]
fn extract_tcp_rtt_us(_digest: Option<&pingora::protocols::Digest>) -> Option<u32> {
    None
}

fn collect_downstream_metrics(
    digest: Option<&pingora::protocols::Digest>,
    https: bool,
) -> (
    Option<u32>,
    Option<u32>,
    Option<u32>,
    Option<u32>,
    Option<u32>,
    Option<u32>,
) {
    let Some(digest) = digest else {
        return (None, None, None, None, None, None);
    };

    #[cfg(target_os = "linux")]
    let (tcp_rtt_us, tcp_min_rtt_us, tcp_rtt_var_us, tcp_retrans, tcp_segs_out) =
        match digest.socket_digest.as_ref().and_then(|s| s.tcp_info()) {
            Some(info) => (
                (info.tcpi_rtt > 0).then_some(info.tcpi_rtt),
                (info.tcpi_min_rtt > 0).then_some(info.tcpi_min_rtt),
                (info.tcpi_rttvar > 0).then_some(info.tcpi_rttvar),
                (info.tcpi_total_retrans > 0).then_some(info.tcpi_total_retrans),
                (info.tcpi_segs_out > 0).then_some(info.tcpi_segs_out),
            ),
            None => (None, None, None, None, None),
        };

    #[cfg(not(target_os = "linux"))]
    let (tcp_rtt_us, tcp_min_rtt_us, tcp_rtt_var_us, tcp_retrans, tcp_segs_out) =
        (None, None, None, None, None);

    let tls_handshake_ms = if https {
        digest
            .timing_digest
            .iter()
            .rev()
            .flatten()
            .next()
            .and_then(|timing| timing.establishment_duration)
            .map(|dur| u32::try_from(dur.as_millis()).unwrap_or(u32::MAX))
    } else {
        None
    };

    (
        tcp_rtt_us,
        tcp_min_rtt_us,
        tcp_rtt_var_us,
        tcp_retrans,
        tcp_segs_out,
        tls_handshake_ms,
    )
}
