use super::prebuffer::{self, PrebufferedCustomSession};
use super::responses::{
    respond_policy_decision, respond_waf_block, serve_pow_static, WafBlockContext,
};
use super::{ProxyService, RequestLogContext};
use crate::{
    config::{AppliedConfig, MatchedRoute},
    policy::{self, PolicyDecision, RequestContext, SITE_AUTH_PATH},
};
use bytes::Bytes;
use openflare_security::{
    AdmissionScope, BufferReservation, ExecutionOutcome, InspectionCapability,
    InspectionFailureReason, InspectionPhase, InspectionStatus,
};
use pingora::{proxy::Session, Error, Result};
use pingora_error::ErrorType::{ConnectionClosed, HTTPStatus};
use std::{
    collections::VecDeque,
    sync::Arc,
    time::{Duration, Instant},
};

// Scope a blocked HTTP/2 response writer to its own stream. Pingora 0.9.1
// already honors downstream H2 write timeouts; no core fork is required.
const H2_RESPONSE_WRITE_TIMEOUT: Duration = Duration::from_secs(60);
const H2_PREUPSTREAM_BODY_IDLE_TIMEOUT: Duration = Duration::from_secs(60);

const MAX_INSPECTED_BODY_BYTES: usize = 64 * 1024;
const COMPUTE_REQUEST_BYTES: u64 = 1 << 20;

struct PrebufferedBody {
    chunks: VecDeque<Bytes>,
    total_read: usize,
    truncated: bool,
    reservation: Option<BufferReservation>,
}

enum PrebufferReadOutcome {
    Ready(PrebufferedBody),
    Responded,
}

fn waf_request<'a>(
    context: &'a RequestContext,
    req: &'a pingora_http::RequestHeader,
    https: bool,
    body_truncated: bool,
) -> policy::WafRequest<'a> {
    policy::WafRequest {
        context,
        headers: &req.headers,
        version: req.version,
        https,
        body_truncated,
    }
}

struct OwnedWafSnapshotInput {
    context: RequestContext,
    headers: http::HeaderMap,
    version: http::Version,
    https: bool,
    body_truncated: bool,
}

impl OwnedWafSnapshotInput {
    fn capture(request: &policy::WafRequest<'_>) -> Self {
        Self {
            context: request.context.clone(),
            headers: request.headers.clone(),
            version: request.version,
            https: request.https,
            body_truncated: request.body_truncated,
        }
    }

    fn as_waf_request(&self) -> policy::WafRequest<'_> {
        policy::WafRequest {
            context: &self.context,
            headers: &self.headers,
            version: self.version,
            https: self.https,
            body_truncated: self.body_truncated,
        }
    }
}

impl ProxyService {
    pub(super) async fn handle_request(
        &self,
        session: &mut Session,
        ctx: &mut RequestLogContext,
    ) -> Result<bool> {
        // Pingora turns a reusable H1 request's keep-alive unlimited once
        // the header is parsed, and HttpServerOptions has no downstream H1
        // idle timeout, so re-apply the policy here, before any early
        // response or the prebuffer wrapper captures the session settings.
        // A disabled keep-alive (Connection: close, HTTP/1.0 default, H2 or
        // custom sessions) stays disabled; later WAF/PoW paths may still
        // turn reuse off, and upgraded bodies are governed by the read
        // timeout cleared on 101, not by this between-requests limit.
        if session.get_keepalive().is_some() {
            session.set_keepalive(Some(self.performance.h1_idle_timeout()));
        }
        if session.as_downstream().is_http2() {
            session
                .as_downstream_mut()
                .set_write_timeout(Some(H2_RESPONSE_WRITE_TIMEOUT));
        }
        // Drop obsolete private relay headers on all TCP entry points as well;
        // H3 now supplies its identity through the native Custom Session.
        for private in [
            "x-openflare-internal-h3-auth",
            "x-openflare-internal-h3-ip",
            "x-openflare-internal-h3-raw-target",
        ] {
            session.req_header_mut().remove_header(private);
        }
        let host = request_host(session);
        *ctx = RequestLogContext::new(session, host.as_deref());
        let Some(config) = self.state.current() else {
            ctx.failure_reason = Some("edge_config");
            let _ = session.respond_error(503).await;
            return Ok(true);
        };
        // Resolve once, before redirects and local responses. The transport peer
        // remains separate from the address used for policy and forwarding.
        let (forwarded_ip, trusted_https) = forwarded_client(
            session.req_header_mut(),
            &ctx.remote_ip,
            &config.config.trusted_proxy_cidrs,
        );
        if let Some(ip) = forwarded_ip {
            ctx.remote_ip = ip.to_string();
            ctx.forwarded_client_ip = true;
        }
        let Some(host) = host else {
            let _ = session.respond_error(400).await;
            return Ok(true);
        };
        let Some(matched) = config.bind_route(&host) else {
            let status = config.config.default_server_return_status;
            ctx.failure_reason = Some("default_site");
            if status == 444 {
                return Err(Error::new(ConnectionClosed));
            }
            session.respond_error(status).await?;
            return Ok(true);
        };
        // A release can change while the response is in flight or the log is spooled.
        // Use the actual route choice, never the release active at heartbeat time.
        if !session.as_downstream().is_subrequest() {
            ctx.site_match = Some(super::SiteMatch {
                route_id: matched.route().id,
                release_sequence: config.release_sequence,
                payload_checksum: config.payload_checksum.clone(),
            });
        }
        // A resumed TLS session or an existing HTTP/2 connection must not
        // bypass expiry just because no certificate callback runs again.
        let cert_id = matched.certificate_id();
        if ctx.https
            && self.offline_tls.as_ref().is_some_and(|offline| {
                cert_id
                    .and_then(|id| config.certificate_by_id(id))
                    .is_none_or(|cert| !offline.allowed(&config, cert))
            })
        {
            ctx.failure_reason = Some("edge_tls");
            session.respond_error(503).await?;
            return Ok(true);
        }
        let matched = ctx.matched.insert(matched);
        let route = matched.route();
        if !route.is_compute() {
            if let Some(site) = route.performance.as_deref().filter(|site| site.has_rules()) {
                ctx.request_policy = Some(Box::new(site.request_settings(session.req_header())));
            }
        }
        if route.is_compute() {
            ctx.compute_release = route.compute_project_id.and_then(|project| {
                self.compute_routes
                    .get_region(project, route.compute_region_id)
            });
        }
        ctx.upstream_start = config.upstream_start(route.id);
        let pages_target = || {
            route.pages.as_ref().and_then(|deployment| {
                let uri = &session.req_header().uri;
                let target = uri.path_and_query().map_or(uri.path(), |pq| pq.as_str());
                crate::pages::pages_api_target(deployment, target).map(Box::new)
            })
        };
        if session.as_downstream().is_subrequest() {
            ctx.pages_api = pages_target();
            return Ok(false);
        }
        let uri = &session.req_header().uri;
        let auth_path = uri.path() == SITE_AUTH_PATH;
        let callback = auth_path && uri.query().is_some_and(policy::has_site_ticket);
        // A callback may arrive after a mode change. Never relay its ticket to an origin.
        if callback && (!ctx.https || route.site_oidc_url.is_empty()) {
            session.respond_error(403).await?;
            return Ok(true);
        }
        if !ctx.https && cert_id.is_some() && (route.redirect_http || route.site_auth_ttl_hours > 0)
        {
            let location = format!(
                "https://{}{}",
                host,
                session
                    .req_header()
                    .uri
                    .path_and_query()
                    .map_or("/", |path| path.as_str())
            );
            return respond_policy_decision(
                session,
                PolicyDecision::Respond {
                    status: 301,
                    headers: vec![("Location".into(), location)],
                    body: String::new(),
                },
            )
            .await;
        }
        if ctx.https && cert_id.is_none() {
            session.respond_error(404).await?;
            return Ok(true);
        }
        let page = config.pow_page();
        let content_length = request_content_length(&session.req_header().headers);
        let login = auth_path && route.site_auth_ttl_hours != 0;
        let mut max_body = if login {
            8192
        } else {
            config.config.max_request_body
        };
        if route.is_compute() && (max_body == 0 || max_body > COMPUTE_REQUEST_BYTES) {
            max_body = COMPUTE_REQUEST_BYTES;
        }
        ctx.request_limit = max_body;
        if max_body != 0 && content_length.is_some_and(|length| length > max_body) {
            session.respond_error(413).await?;
            return Ok(true);
        }
        let mut context =
            build_request_context(session, &host, &ctx.remote_ip, trusted_https, &self.geo_ip)?;
        // Keep the single-use ticket out of WAF findings, shadow copies and PoW redirects.
        let callback_query = callback.then(|| std::mem::take(&mut context.query));
        let pow_routed = route.pow_enabled || policy::has_waf_pow(&config.config.waf, route);
        if pow_routed && context.path.starts_with(policy::POW_API_PREFIX) {
            return self
                .serve_pow_api(session, route, &context, ctx.https)
                .await;
        }
        if pow_routed && context.path.starts_with(policy::POW_STATIC_PREFIX) {
            return serve_pow_static(session, &context.path).await;
        }
        let pow_session =
            self.pow
                .valid_session(&context.host, &context.cookie, policy::unix_now());
        ctx.pages_api = pages_target();
        let pages_local = route.is_pages() && ctx.pages_api.is_none();
        let is_websocket_upgrade = session.req_header().version == http::Version::HTTP_11
            && session
                .req_header()
                .headers
                .get(http::header::UPGRADE)
                .is_some_and(|v| v.as_bytes().eq_ignore_ascii_case(b"websocket"));
        let restricted =
            session.req_header().method == http::Method::CONNECT || is_websocket_upgrade;
        let has_body = !login && !session.as_downstream_mut().is_body_empty();
        let headers_capability = if restricted {
            InspectionCapability::RestrictedOrUnsupported
        } else {
            InspectionCapability::HeadersOnly
        };
        let initial_phase = if has_body {
            InspectionPhase::HeadersOnly
        } else {
            InspectionPhase::FullRequest
        };
        let mut result = match self
            .eval_waf(
                matched,
                waf_request(&context, session.req_header(), ctx.https, false),
                initial_phase,
                headers_capability,
                pow_session.is_some(),
            )
            .await
        {
            Ok(result) => result,
            Err(error) => {
                ctx.failure_reason = Some("waf_failed");
                return respond_waf_error(session, route, &error).await;
            }
        };
        let inspected_body = has_body && matches!(result, policy::WafPrecheck::NeedsBody);
        let mut body_truncated = false;
        let mut replay = None;
        if inspected_body {
            let h2_body_timeout = session
                .as_downstream()
                .is_http2()
                .then_some(H2_PREUPSTREAM_BODY_IDLE_TIMEOUT);
            let prebuffered = match read_preupstream_waf_body(
                &self.security,
                session,
                &mut context,
                ctx.request_limit,
                pages_local,
                &matched.waf_route().site_name,
                h2_body_timeout,
            )
            .await?
            {
                PrebufferReadOutcome::Ready(body) => body,
                PrebufferReadOutcome::Responded => {
                    ctx.failure_reason = Some("waf_capacity");
                    return Ok(true);
                }
            };
            body_truncated = prebuffered.truncated;
            let capability = if restricted || pages_local {
                headers_capability
            } else {
                InspectionCapability::BufferedFull
            };
            result = match self
                .eval_waf(
                    matched,
                    waf_request(&context, session.req_header(), ctx.https, body_truncated),
                    InspectionPhase::FullRequest,
                    capability,
                    pow_session.is_some(),
                )
                .await
            {
                Ok(result) => result,
                Err(error) => {
                    ctx.failure_reason = Some("waf_failed");
                    return respond_waf_error(session, route, &error).await;
                }
            };
            // Only proxied bodies have a reservation, held through inspection and replay.
            if !pages_local {
                replay = Some(prebuffered);
            }
        }
        let policy::WafPrecheck::Complete(decision, audit) = result else {
            unreachable!("full WAF execution must produce a decision");
        };
        if let Some(audit) = audit {
            if !callback && matches!(audit.action.as_str(), "blocked" | "observed") {
                ctx.detail_state = Some(self.access_logs.details.capture(&ctx.request_id, || {
                    super::request_preview::capture(
                        session.req_header(),
                        &context.body,
                        has_body || login || !context.body.is_empty(),
                        body_truncated,
                    )
                }));
            }
            ctx.waf = Some(*audit);
        }
        match decision {
            policy::WafDecision::Allow => {
                if let Some(prebuffered) = replay {
                    let needs_replay = prebuffered.total_read > MAX_INSPECTED_BODY_BYTES
                        || session.as_ref().retry_buffer_truncated()
                        || !session.as_downstream_mut().is_body_done();
                    if needs_replay {
                        // A complete WAF replay is no longer an open upload. The
                        // wrapper reports pending data until every byte is replayed.
                        if !prebuffered.truncated
                            && content_length.is_none()
                            && session.req_header().version == http::Version::HTTP_3
                        {
                            session.req_header_mut().insert_header(
                                http::header::CONTENT_LENGTH,
                                prebuffered.total_read,
                            )?;
                        }
                        PrebufferedCustomSession::install(
                            session,
                            prebuffered.chunks,
                            prebuffered.reservation,
                        );
                    }
                }
            }
            policy::WafDecision::Block { status, body } => {
                ctx.failure_reason = Some("waf_response");
                let reason = ctx
                    .waf
                    .as_ref()
                    .map(|audit| audit.reason.as_str())
                    .unwrap_or("waf_block");
                respond_waf_block(
                    session,
                    status,
                    body,
                    config.config.waf_block_page.as_ref(),
                    &WafBlockContext {
                        host: &ctx.host,
                        request_id: &ctx.request_id,
                        client_ip: &ctx.remote_ip,
                        reason,
                    },
                )
                .await?;
                return Ok(true);
            }
            policy::WafDecision::Takeover(pow) => {
                ctx.failure_reason = Some("challenge_unavailable");
                return self.issue_pow(session, route, &pow, page, &context).await;
            }
        }
        if config.waf.has_shadow_detector() {
            let shadow_phase = if inspected_body {
                InspectionPhase::FullRequest
            } else {
                InspectionPhase::HeadersOnly
            };
            let shadow_cap = if !inspected_body {
                headers_capability
            } else if restricted {
                InspectionCapability::RestrictedOrUnsupported
            } else {
                InspectionCapability::BufferedFull
            };
            self.spawn_shadow_waf(
                &config,
                waf_request(&context, session.req_header(), ctx.https, body_truncated),
                shadow_phase,
                shadow_cap,
            );
        }
        if let Some(token) = pow_session.as_ref().filter(|_| pow_routed) {
            let ttl = route
                .pow
                .as_ref()
                .filter(|_| route.pow_enabled)
                .map(|config| config.session_ttl);
            if let Some(ttl) =
                self.pow
                    .refresh_session(&context.host, token, ttl, policy::unix_now())
            {
                ctx.pow_cookie = Some(policy::session_cookie(token, ttl, ctx.https));
            }
        }
        let site_auth = policy::site_auth(route, &context, ctx.https, policy::unix_now());
        if !matches!(site_auth, PolicyDecision::Continue) {
            return respond_policy_decision(session, site_auth).await;
        }
        if login {
            if !policy::request_rate_limit_with_burst(
                &self.login_limiter,
                &route.site_name,
                &context.remote_addr,
                "10r/m",
                Some(11),
                Instant::now(),
            ) {
                session.respond_error(429).await?;
                return Ok(true);
            }
            if route.site_oidc_url.is_empty()
                && session.req_header().method == http::Method::POST
                && !session.as_downstream_mut().is_body_empty()
            {
                const MAX_LOGIN_BODY_BYTES: usize = 8192;
                if content_length.is_some_and(|size| size > MAX_LOGIN_BODY_BYTES as u64) {
                    session.respond_error(413).await?;
                    return Ok(true);
                }
                let h2_body_timeout = session
                    .as_downstream()
                    .is_http2()
                    .then_some(H2_PREUPSTREAM_BODY_IDLE_TIMEOUT);
                let mut upload = prebuffer::Upload::new(h2_body_timeout);
                while let Some(chunk) = upload.read(session.as_downstream_mut()).await? {
                    if context.body.len().saturating_add(chunk.len()) > MAX_LOGIN_BODY_BYTES {
                        session.respond_error(413).await?;
                        return Ok(true);
                    }
                    context.body.extend_from_slice(&chunk);
                }
            }
            if let Some(query) = callback_query {
                context.query = query;
            }
            let decision = policy::site_auth_login(
                route,
                &context,
                &config.config.site_auth_html,
                policy::unix_now(),
            )
            .await;
            return respond_policy_decision(session, decision).await;
        }
        if policy::pow_required(route, &context, pow_session.is_some()) {
            if let Some(pow) = route.pow.as_ref() {
                ctx.failure_reason = Some("challenge_unavailable");
                return self.issue_pow(session, route, pow, page, &context).await;
            }
        }
        if let Some(decision) = policy::service_worker(
            config.config.service_worker.as_ref(),
            route,
            &context,
            ctx.https,
        ) {
            return respond_policy_decision(session, decision).await;
        }
        if route.is_compute()
            && (session.req_header().method == http::Method::CONNECT
                || session
                    .req_header()
                    .headers
                    .contains_key(http::header::UPGRADE))
        {
            session.respond_error(400).await?;
            return Ok(true);
        }
        let Some(permit) = self.connections.enter(route, &context.remote_addr) else {
            ctx.failure_reason = Some("connection_limit");
            session.respond_error(503).await?;
            return Ok(true);
        };
        ctx.permit = Some(permit);
        ctx.response_rate = crate::protocol::snapshot::byte_size(&route.limit.rate).unwrap_or(0);
        if !route.limit.req_per_ip.is_empty()
            && !policy::request_rate_limit(
                &self.rate_limiter,
                &route.site_name,
                &context.remote_addr,
                &route.limit.req_per_ip,
                Instant::now(),
            )
        {
            session.respond_error(429).await?;
            return Ok(true);
        }
        let decision = policy::basic_auth(route, &context);
        if !matches!(decision, PolicyDecision::Continue) {
            return respond_policy_decision(session, decision).await;
        }
        if let Some(signed_cfg) = route.signed_url.as_ref() {
            if policy::requires_signed_url(signed_cfg, session.req_header().uri.path()) {
                if let Err(reason) = policy::verify_signed_url(
                    signed_cfg,
                    session.req_header().uri.path(),
                    session.req_header().uri.query(),
                    &context.remote_addr,
                    policy::unix_now(),
                ) {
                    ctx.cache_reason = Some(reason);
                    session.respond_error(403).await?;
                    return Ok(true);
                }
                ctx.signed_url_verified = true;
            }
        }
        if pages_local {
            ctx.failure_reason = Some("pages_unavailable");
            if crate::pages::serve_pages(
                session,
                route,
                &self.pages_releases,
                &self.pages_ofpd,
                ctx.pow_cookie.as_deref(),
                ctx.response_rate,
                &mut ctx.pages_cache_status,
            )
            .await?
            {
                return Ok(true);
            }
            session.respond_error(404).await?;
            return Ok(true);
        }
        Ok(false)
    }

    async fn eval_waf(
        &self,
        binding: &MatchedRoute,
        request: policy::WafRequest<'_>,
        phase: InspectionPhase,
        capability: InspectionCapability,
        pow_valid: bool,
    ) -> std::result::Result<policy::WafPrecheck, String> {
        let config = binding.snapshot();
        let route = binding.waf_route();
        let evaluate = move |site: &MatchedRoute, input: policy::WafRequest<'_>| {
            let cfg = site.snapshot();
            cfg.waf.evaluate(
                &cfg.config.waf,
                site.waf_route(),
                input,
                pow_valid,
                phase,
                capability,
            )
        };
        if !config.waf.has_attack_nodes(&config.config.waf, route) {
            return evaluate(binding, request);
        }

        // Only offloaded work needs an owned snapshot. The caller keeps its
        // borrowed view for failure policy even if the worker outlives the deadline.
        let owned = OwnedWafSnapshotInput::capture(&request);
        let worker_site = binding.clone();
        let scope = AdmissionScope::production(route.site_name.as_str());
        let outcome = self
            .security
            .execute(scope, None, move |_cancel| {
                evaluate(&worker_site, owned.as_waf_request())
            })
            .await;
        let full = phase == InspectionPhase::FullRequest;
        let (status, reason) = match outcome {
            ExecutionOutcome::Completed(res) => return res,
            ExecutionOutcome::TimedOut => {
                if full {
                    tracing::warn!(site = %route.site_name, "WAF full inspection timed out");
                }
                (
                    InspectionStatus::Timeout,
                    InspectionFailureReason::Cancelled,
                )
            }
            ExecutionOutcome::Cancelled => {
                if full {
                    tracing::warn!(site = %route.site_name, "WAF full inspection cancelled");
                }
                (InspectionStatus::Failed, InspectionFailureReason::Cancelled)
            }
            ExecutionOutcome::Rejected(rejection) => {
                if full {
                    tracing::warn!(site = %route.site_name, ?rejection, "WAF full inspection admission rejected");
                }
                rejection.to_status_and_reason()
            }
        };
        let (decision, audit) = config.waf.failure_decision(
            &config.config.waf,
            route,
            &request,
            capability,
            status,
            reason,
        )?;
        Ok(policy::WafPrecheck::Complete(decision, audit.map(Box::new)))
    }

    fn spawn_shadow_waf(
        &self,
        config: &Arc<AppliedConfig>,
        request: policy::WafRequest<'_>,
        phase: InspectionPhase,
        capability: InspectionCapability,
    ) {
        let context = request.context;
        let shadow_scope = AdmissionScope::shadow(context.host.as_str());
        let Ok(reservation) = self
            .security
            .admission()
            .reserve_buffer(&shadow_scope, context.body.len())
        else {
            // Isolated shadow budget exhausted: drop silently without affecting production traffic.
            return;
        };
        let cfg = Arc::clone(config);
        let runtime = self.security.clone();
        let owned = OwnedWafSnapshotInput::capture(&request);
        let site = context.host.clone();
        tokio::spawn(async move {
            let outcome = runtime
                .execute(shadow_scope, Some(reservation), move |_cancel| {
                    cfg.waf
                        .evaluate_shadow(&owned.as_waf_request(), phase, capability)
                })
                .await;
            if let ExecutionOutcome::Completed(Ok(Some((res, candidate_action)))) = outcome {
                tracing::debug!(
                    site = %site,
                    shadow_snapshot_id = %res.audit.snapshot_id,
                    shadow_raw_units = res.raw_units,
                    shadow_candidate_action = %candidate_action,
                    "shadow policy evaluation completed"
                );
            }
        });
    }
}

async fn read_preupstream_waf_body(
    security: &prebuffer::SecurityRuntime,
    session: &mut Session,
    context: &mut RequestContext,
    request_limit: u64,
    pages_local: bool,
    tenant: &str,
    upload_timeout: Option<Duration>,
) -> Result<PrebufferReadOutcome> {
    let mut reservation = if pages_local {
        None
    } else {
        match security
            .admission()
            .reserve_buffer(&AdmissionScope::production(tenant), 0)
        {
            Ok(res) => Some(res),
            Err(_) => {
                session.respond_error(503).await?;
                return Ok(PrebufferReadOutcome::Responded);
            }
        }
    };
    if !pages_local {
        // Pingora replays <=64 KiB bodies directly from its bounded retry buffer on proxying.
        session.as_downstream_mut().enable_retry_buffering();
    }
    let mut chunks = VecDeque::new();
    let mut total_read = 0_usize;
    let mut truncated = false;
    let mut upload = prebuffer::Upload::new(upload_timeout);
    while let Some(chunk) = upload.read(session.as_downstream_mut()).await? {
        total_read = total_read.saturating_add(chunk.len());
        if request_limit != 0 && (total_read as u64) > request_limit {
            session.respond_error(413).await?;
            return Ok(PrebufferReadOutcome::Responded);
        }
        if let Some(res) = reservation.as_mut() {
            if res.try_grow(chunk.len()).is_err() {
                session.respond_error(503).await?;
                return Ok(PrebufferReadOutcome::Responded);
            }
        }
        let remaining = MAX_INSPECTED_BODY_BYTES.saturating_sub(context.body.len());
        if remaining > 0 {
            let copy_len = chunk.len().min(remaining);
            context.body.extend_from_slice(&chunk[..copy_len]);
        }
        if !pages_local {
            chunks.push_back(chunk);
        }
        if total_read > MAX_INSPECTED_BODY_BYTES {
            truncated = true;
            break;
        }
    }
    Ok(PrebufferReadOutcome::Ready(PrebufferedBody {
        chunks,
        total_read,
        truncated,
        reservation,
    }))
}

pub(super) fn filter_request_body(
    _session: &Session,
    body: &mut Option<bytes::Bytes>,
    _end: bool,
    ctx: &mut RequestLogContext,
) -> Result<()> {
    ctx.request_bytes = ctx
        .request_bytes
        .saturating_add(body.as_ref().map_or(0, |chunk| chunk.len() as u64));
    if ctx.request_limit != 0 && ctx.request_bytes > ctx.request_limit {
        return Err(
            Error::explain(HTTPStatus(413), "request body exceeds the configured limit")
                .into_down(),
        );
    }
    Ok(())
}

async fn respond_waf_error(
    session: &mut Session,
    route: &crate::protocol::config::Route,
    error: &str,
) -> Result<bool> {
    tracing::error!(site = %route.site_name, error, "WAF graph execution failed");
    session.respond_error(500).await?;
    Ok(true)
}

fn request_content_length(headers: &http::HeaderMap) -> Option<u64> {
    let mut parsed = None;
    for value in headers.get_all(http::header::CONTENT_LENGTH) {
        let text = value.to_str().ok()?;
        for part in text.split(',') {
            let len = part.trim().parse::<u64>().ok()?;
            if let Some(prev) = parsed {
                if prev != len {
                    return None;
                }
            } else {
                parsed = Some(len);
            }
        }
    }
    parsed
}

fn forwarded_proto_is_https(headers: &http::HeaderMap) -> bool {
    headers
        .get_all("x-forwarded-proto")
        .iter()
        .filter_map(|value| value.to_str().ok())
        .flat_map(|value| value.split(','))
        .map(str::trim)
        .find(|token| !token.is_empty())
        .is_some_and(|proto| proto.eq_ignore_ascii_case("https"))
}

fn forwarded_client(
    request: &mut pingora_http::RequestHeader,
    peer_ip: &str,
    trusted_proxy_cidrs: &[String],
) -> (Option<std::net::IpAddr>, bool) {
    let trusted = trusted_proxy_cidrs
        .iter()
        .any(|cidr| policy::ip_in_cidr(peer_ip, cidr));
    let client = if trusted {
        request
            .headers
            .get("cf-connecting-ip")
            .and_then(|value| value.to_str().ok())
            .and_then(policy::parse_normalized_ip)
    } else {
        None
    };
    if request.version == http::Version::HTTP_3 && client.is_none() {
        // Preserve H3's guarantee that an unverified claim never reaches the origin.
        request.remove_header("cf-connecting-ip");
    }
    (
        client,
        trusted && forwarded_proto_is_https(&request.headers),
    )
}

fn build_request_context(
    session: &Session,
    host: &str,
    remote_addr: &str,
    trusted_https: bool,
    geo_ip: &crate::geoip::GeoIpStore,
) -> Result<RequestContext> {
    let path_and_query = session
        .req_header()
        .uri
        .path_and_query()
        .ok_or_else(|| Error::explain(HTTPStatus(400), "request URI has no path"))?;
    let path = path_and_query.path().to_owned();
    let query = path_and_query.query().unwrap_or_default().to_owned();
    let user_agent = session
        .req_header()
        .headers
        .get("User-Agent")
        .and_then(|value| value.to_str().ok())
        .map(str::to_owned);
    let cookie = request_cookie_header(&session.req_header().headers);
    let authorization = session
        .req_header()
        .headers
        .get("Authorization")
        .and_then(|value| value.to_str().ok())
        .map(str::to_owned);
    let content_type = session
        .req_header()
        .headers
        .get("Content-Type")
        .and_then(|value| value.to_str().ok())
        .map(str::to_owned);
    let origin_header = session
        .req_header()
        .headers
        .get("Origin")
        .and_then(|value| value.to_str().ok())
        .map(str::to_owned);
    let accept_language = session
        .req_header()
        .headers
        .get("Accept-Language")
        .and_then(|value| value.to_str().ok())
        .map(str::to_owned)
        .unwrap_or_default();
    let headers = &session.req_header().headers;
    let geo = geo_ip.lookup(remote_addr);
    let authority = session
        .req_header()
        .uri
        .authority()
        .map(|value| value.as_str())
        .or_else(|| headers.get("host").and_then(|value| value.to_str().ok()))
        .unwrap_or(host)
        .to_owned();
    Ok(RequestContext {
        method: session.req_header().method.as_str().to_owned(),
        host: host.to_owned(),
        path,
        query,
        remote_addr: remote_addr.to_owned(),
        user_agent: user_agent.unwrap_or_default(),
        cookie,
        authorization: authorization.unwrap_or_default(),
        content_type: content_type.unwrap_or_default(),
        body: Vec::new(),
        origin_header,
        authority,
        accept_language,
        geo,
        trusted_https,
    })
}

fn request_host(session: &Session) -> Option<String> {
    let req = session.req_header();
    if let Some(authority) = req.uri.authority() {
        return Some(authority.host().trim_end_matches('.').to_ascii_lowercase());
    }
    let authority: http::uri::Authority = req
        .headers
        .get("Host")?
        .to_str()
        .ok()?
        .trim()
        .parse()
        .ok()?;
    Some(authority.host().trim_end_matches('.').to_ascii_lowercase())
}

pub(super) fn request_cookie_header(headers: &http::HeaderMap) -> String {
    headers
        .get_all(http::header::COOKIE)
        .iter()
        .filter_map(|value| value.to_str().ok())
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .collect::<Vec<_>>()
        .join("; ")
}

#[cfg(test)]
mod tests {
    use super::{
        request_content_length, request_cookie_header, AppliedConfig, HTTPStatus, RequestContext,
        Session,
    };
    use http::{
        header::{CONTENT_LENGTH, COOKIE},
        HeaderMap, HeaderValue,
    };
    use std::sync::Arc;

    #[test]
    fn worker_snapshot_owns_all_header_values_and_the_inspected_body() {
        let snapshot = {
            let context = RequestContext {
                body: b"example".to_vec(),
                ..Default::default()
            };
            let mut req = pingora_http::RequestHeader::build("POST", b"/notes", None).unwrap();
            req.set_version(http::Version::HTTP_2);
            req.append_header("x-label", "a").unwrap();
            req.append_header("x-label", "b").unwrap();
            let input = super::waf_request(&context, &req, true, true);
            assert!(std::ptr::eq(input.context, &context));
            assert!(std::ptr::eq(input.headers, &req.headers));
            super::OwnedWafSnapshotInput::capture(&input)
        };
        let view = snapshot.as_waf_request();
        assert_eq!(view.context.body, b"example");
        assert_eq!(view.version, http::Version::HTTP_2);
        assert!(view.https && view.body_truncated);
        let labels: Vec<_> = view
            .headers
            .get_all("x-label")
            .iter()
            .map(|x| x.to_str().unwrap())
            .collect();
        assert_eq!(labels, ["a", "b"]);
    }

    #[test]
    fn request_content_length_parses_single_and_rejects_conflicting_headers() {
        let headers = HeaderMap::new();
        assert_eq!(request_content_length(&headers), None);

        let mut single = HeaderMap::new();
        single.insert(CONTENT_LENGTH, HeaderValue::from_static("128"));
        assert_eq!(request_content_length(&single), Some(128));

        let mut identical = HeaderMap::new();
        identical.append(CONTENT_LENGTH, HeaderValue::from_static("64"));
        identical.append(CONTENT_LENGTH, HeaderValue::from_static(" 64 "));
        assert_eq!(request_content_length(&identical), Some(64));

        let mut conflicting = HeaderMap::new();
        conflicting.append(CONTENT_LENGTH, HeaderValue::from_static("10"));
        conflicting.append(CONTENT_LENGTH, HeaderValue::from_static("100"));
        assert_eq!(request_content_length(&conflicting), None);

        let mut comma_same = HeaderMap::new();
        comma_same.insert(CONTENT_LENGTH, HeaderValue::from_static("32, 32"));
        assert_eq!(request_content_length(&comma_same), Some(32));

        let mut comma_conflict = HeaderMap::new();
        comma_conflict.insert(CONTENT_LENGTH, HeaderValue::from_static("10, 20"));
        assert_eq!(request_content_length(&comma_conflict), None);

        let mut invalid = HeaderMap::new();
        invalid.insert(CONTENT_LENGTH, HeaderValue::from_static("-1"));
        assert_eq!(request_content_length(&invalid), None);
    }

    #[test]
    fn request_cookie_header_joins_single_and_split_http2_cookie_headers() {
        let mut single = HeaderMap::new();
        single.insert(COOKIE, HeaderValue::from_static("a=1; __openflare_pow=tok"));
        assert_eq!(request_cookie_header(&single), "a=1; __openflare_pow=tok");

        let mut split = HeaderMap::new();
        split.append(COOKIE, HeaderValue::from_static("older=1"));
        split.append(COOKIE, HeaderValue::from_static("  "));
        split.append(COOKIE, HeaderValue::from_static("session=abc"));
        split.append(COOKIE, HeaderValue::from_static("__openflare_pow=tok2"));
        assert_eq!(
            request_cookie_header(&split),
            "older=1; session=abc; __openflare_pow=tok2"
        );
    }

    #[test]
    fn request_cookie_header_ignores_empty_or_whitespace_only_headers() {
        let mut empty = HeaderMap::new();
        assert_eq!(request_cookie_header(&empty), "");

        empty.append(COOKIE, HeaderValue::from_static(""));
        empty.append(COOKIE, HeaderValue::from_static("   \t "));
        assert_eq!(request_cookie_header(&empty), "");
    }

    async fn test_h1_session(raw_request: &[u8]) -> (Session, tokio::io::DuplexStream) {
        use tokio::io::AsyncWriteExt;
        let (mut client, server) = tokio::io::duplex(4096);
        client.write_all(raw_request).await.unwrap();
        let mut session = Session::new_h1(Box::new(server));
        assert!(session.read_request().await.unwrap());
        (session, client)
    }

    #[tokio::test]
    async fn request_id_belongs_to_the_external_request_not_the_headers() {
        use pingora::protocols::http::{
            server::Session as Downstream, subrequest::server::HttpSession,
        };
        let supplied = "0123456789abcdef0123456789abcdef";
        let raw =
            format!("GET / HTTP/1.1\r\nHost: example.test\r\nX-Request-ID: {supplied}\r\n\r\n");
        let (mut session, _client) = test_h1_session(raw.as_bytes()).await;
        let first = super::RequestLogContext::new(&session, Some("example.test"));
        assert_eq!(first.request_id.len(), 32);
        assert_eq!(first.http_method, "GET");
        let (custom, _client) =
            test_h1_session(b"REPORT / HTTP/1.1\r\nHost: example.test\r\n\r\n").await;
        assert_eq!(
            super::RequestLogContext::new(&custom, None).http_method,
            "OTHER"
        );
        assert_ne!(u128::from_str_radix(&first.request_id, 16).unwrap(), 0);
        assert_ne!(first.request_id, supplied);
        assert_eq!(session.req_header().headers["x-request-id"], supplied);
        let (another, _other_client) = test_h1_session(raw.as_bytes()).await;
        let second = super::RequestLogContext::new(&another, Some("example.test"));
        assert_ne!(first.request_id, second.request_id);
        let (child, _handle) = HttpSession::new_from_session(session.as_downstream());
        *session.as_downstream_mut() = Downstream::new_subrequest(child);
        assert!(session.read_request().await.unwrap());
        let background = super::RequestLogContext::new(&session, Some("example.test"));
        assert!(background.request_id.is_empty());
    }

    fn test_waf_snapshot(rule_groups: Vec<serde_json::Value>) -> Arc<AppliedConfig> {
        let payload = serde_json::json!({
            "schema_version": 1,
            "contract_version": crate::config::CONTRACT_VERSION,
            "required_capabilities": [
                "tls-sni-h2-v1",
                "policy-runtime-v1",
                "shared-snapshot-v1",
                "tls-memory-keys-v1",
            ],
            "snapshot": {
                "routes": [{
                    "id": 1,
                    "site_name": "ai.example.test",
                    "domains": ["ai.example.test"],
                    "domain_cert_ids": [0],
                    "origin_url": "http://127.0.0.1:9080",
                    "enabled": true,
                    "enable_https": false,
                    "enable_http2": false,
                    "redirect_http": false
                }],
                "edge_config": {},
                "waf": {
                    "rule_groups": rule_groups,
                    "bindings": [{"route_id": 1, "rule_group_ids": [1]}]
                }
            },
            "assets": {"certificates": {}}
        })
        .to_string();
        use sha2::{Digest, Sha256};
        let digest = format!("{:x}", Sha256::digest(payload.as_bytes()));
        Arc::new(crate::config::decode("v1", "chk", 1, &digest, &payload).unwrap())
    }

    #[test]
    fn forwarded_client_uses_the_transport_peer_for_h1_h2_and_h3() {
        let trusted = ["192.0.2.0/24".to_owned()];
        for version in [
            http::Version::HTTP_11,
            http::Version::HTTP_2,
            http::Version::HTTP_3,
        ] {
            let mut request = pingora_http::RequestHeader::build("GET", b"/", None).unwrap();
            request.set_version(version);
            request
                .insert_header("cf-connecting-ip", "::ffff:198.51.100.9")
                .unwrap();
            request.insert_header("x-forwarded-proto", "https").unwrap();
            assert_eq!(
                super::forwarded_client(&mut request, "192.0.2.8", &trusted),
                (Some("198.51.100.9".parse().unwrap()), true)
            );
            assert!(request.headers.contains_key("cf-connecting-ip"));
            assert_eq!(
                super::forwarded_client(&mut request, "203.0.113.7", &trusted),
                (None, false)
            );
            assert_eq!(
                request.headers.contains_key("cf-connecting-ip"),
                version != http::Version::HTTP_3
            );
        }
    }

    #[test]
    fn trusted_forwarded_proto_is_independent_of_address_parsing() {
        let mut request = pingora_http::RequestHeader::build("GET", b"/", None).unwrap();
        request
            .insert_header("cf-connecting-ip", "invalid")
            .unwrap();
        request.insert_header("x-forwarded-proto", "https").unwrap();
        assert_eq!(
            super::forwarded_client(&mut request, "192.0.2.8", &["192.0.2.0/24".to_owned()]),
            (None, true)
        );
    }

    fn strict_block_group(status_code: u16, response_body: &str) -> serde_json::Value {
        serde_json::json!({
            "id": 1,
            "name": "strict-body",
            "enabled": true,
            "is_global": false,
            "graph": {
                "entry": "attack",
                "nodes": {
                    "attack": {
                        "type": "attack_protection",
                        "config": {
                            "id": 11,
                            "name": "strict",
                            "levels": {"sql_injection": "strict"},
                            "rule_overrides": {"934180": "enabled"}
                        },
                        "next": {"true": "allow", "false": "block"}
                    },
                    "allow": {"type": "allow"},
                    "block": {
                        "type": "block",
                        "config": {"status_code": status_code, "response_body": response_body}
                    }
                }
            }
        })
    }

    #[tokio::test]
    async fn preupstream_waf_and_prebuffered_replay_handle_chunks_blocks_and_limits() {
        let runtime_ctx =
            |snapshot: Arc<AppliedConfig>, request_limit: u64| super::RequestLogContext {
                host: "ai.example.test".into(),
                path: "/v1/chat/completions".into(),
                https: true,
                request_limit,
                matched: snapshot.bind_route("ai.example.test"),
                ..Default::default()
            };

        let snapshot = test_waf_snapshot(vec![strict_block_group(403, "blocked")]);
        let security = super::super::prebuffer::SecurityRuntime::new();

        // 1. Prebuffered chunks crossing 64 KiB replay verbatim via PrebufferedCustomSession before tail.
        let chunk_a = vec![b'a'; 40 * 1024];
        let chunk_b = vec![b'b'; 30 * 1024];
        let tail = b"tail-bytes".to_vec();
        let cl = chunk_a.len() + chunk_b.len() + tail.len();
        let raw_hdr = format!(
            "POST /v1/chat/completions HTTP/1.1\r\nHost: ai.example.test\r\nContent-Type: application/json\r\nContent-Length: {cl}\r\n\r\n"
        );
        let (mut client, server) = tokio::io::duplex(128 * 1024);
        use tokio::io::AsyncWriteExt;
        client.write_all(raw_hdr.as_bytes()).await.unwrap();
        client.write_all(&chunk_a).await.unwrap();
        client.write_all(&chunk_b).await.unwrap();
        client.write_all(&tail).await.unwrap();
        client.shutdown().await.unwrap();

        let mut session = Session::new_h1(Box::new(server));
        assert!(session.read_request().await.unwrap());
        let mut pre_ctx = RequestContext::default();
        let outcome = super::read_preupstream_waf_body(
            &security,
            &mut session,
            &mut pre_ctx,
            128 * 1024,
            false,
            "ai.example.test",
            None,
        )
        .await
        .unwrap();
        let pre = match outcome {
            super::PrebufferReadOutcome::Ready(pre) => pre,
            super::PrebufferReadOutcome::Responded => panic!("expected Ready"),
        };
        assert!(pre.truncated);
        assert_eq!(pre_ctx.body.len(), super::MAX_INSPECTED_BODY_BYTES);
        super::PrebufferedCustomSession::install(&mut session, pre.chunks, pre.reservation);
        let active_after_install = security.admission().metrics().prod_buffer_bytes;
        assert!(active_after_install >= super::MAX_INSPECTED_BODY_BYTES);
        let mut replayed = Vec::new();
        while !session.as_downstream_mut().is_body_done() {
            if let Some(bytes) = session
                .as_downstream_mut()
                .read_body_or_idle(false)
                .await
                .unwrap()
            {
                replayed.extend_from_slice(&bytes);
            } else {
                break;
            }
        }
        assert_eq!(security.admission().metrics().prod_buffer_bytes, 0);
        let custom = session
            .as_downstream_mut()
            .as_custom_mut()
            .expect("custom prebuffered session");
        custom.finish_custom().await.unwrap();
        let finished_downstream = session.as_downstream();
        assert_eq!(
            finished_downstream.req_header().uri.path(),
            "/v1/chat/completions"
        );
        assert!(finished_downstream.response_written().is_none());
        let _ = finished_downstream.body_bytes_sent();
        let _ = finished_downstream.body_bytes_read();
        let _ = finished_downstream.digest();
        let _ = finished_downstream.client_addr();
        let _ = finished_downstream.server_addr();
        let _ = finished_downstream.request_summary();
        let _ = finished_downstream.is_upgrade_req();
        let _ = finished_downstream.was_upgraded();
        let mut expected = chunk_a;
        expected.extend_from_slice(&chunk_b);
        expected.extend_from_slice(&tail);
        assert_eq!(replayed, expected);

        // 2. Streaming request_limit allows exact limit and rejects limit + 1 with Downstream 413.
        let raw_req = b"POST /v1/chat/completions HTTP/1.1\r\nHost: ai.example.test\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n";
        let (session2, _guard2) = test_h1_session(raw_req).await;
        let mut limit_ok = runtime_ctx(snapshot.clone(), 1024);
        let mut c1 = Some(bytes::Bytes::from(vec![b'{'; 512]));
        super::filter_request_body(&session2, &mut c1, false, &mut limit_ok).unwrap();
        let mut c2 = Some(bytes::Bytes::from(vec![b' '; 512]));
        super::filter_request_body(&session2, &mut c2, true, &mut limit_ok).unwrap();
        assert_eq!(limit_ok.request_bytes, 1024);

        let mut limit_exceeded = runtime_ctx(snapshot, 1024);
        let mut e1 = Some(bytes::Bytes::from(vec![b'a'; 512]));
        super::filter_request_body(&session2, &mut e1, false, &mut limit_exceeded).unwrap();
        let mut e2 = Some(bytes::Bytes::from(vec![b'a'; 513]));
        let err =
            super::filter_request_body(&session2, &mut e2, true, &mut limit_exceeded).unwrap_err();
        assert_eq!(err.etype(), &HTTPStatus(413));
        assert_eq!(err.esource(), &pingora_error::ErrorSource::Downstream);
    }
}
