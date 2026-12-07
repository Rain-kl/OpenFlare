use super::responses::{respond_policy_decision, respond_waf_block, serve_pow_static};
use super::{ProxyService, RequestLogContext};
use crate::{
    config::AppliedConfig,
    policy::{self, PolicyDecision, RequestContext, SITE_AUTH_PATH},
};
use pingora::{Error, Result, proxy::Session};
use pingora_error::ErrorType::{ConnectionClosed, HTTPStatus};
use std::{sync::Arc, time::Instant};

const MAX_INSPECTED_BODY_BYTES: usize = 64 * 1024;
const COMPUTE_REQUEST_BYTES: u64 = 1 << 20;

#[derive(Debug)]
pub(super) struct DeferredWaf {
    context: RequestContext,
    pow_valid: bool,
    buffer: Vec<u8>,
}

#[derive(Debug)]
pub(super) enum DeferredWafResponse {
    Block {
        status: u16,
        body: String,
    },
    Takeover {
        pow: Box<crate::protocol::config::PoWConfig>,
        context: Box<RequestContext>,
    },
}

impl ProxyService {
    pub(super) async fn handle_request(
        &self,
        session: &mut Session,
        ctx: &mut RequestLogContext,
    ) -> Result<bool> {
        if let Some(host) = request_host(session) {
            *ctx = RequestLogContext::new(session, &host);
        }
        let Some(config) = self.state.current() else {
            let _ = session.respond_error(503).await;
            return Ok(true);
        };
        let Some(host) = request_host(session) else {
            let _ = session.respond_error(400).await;
            return Ok(true);
        };
        let Some(route) = config.route_for_host(&host) else {
            let status = config.config.default_server_return_status;
            if status == 444 {
                return Err(Error::new(ConnectionClosed));
            }
            session.respond_error(status).await?;
            return Ok(true);
        };
        // A resumed TLS session or an existing HTTP/2 connection must not
        // bypass expiry just because no certificate callback runs again.
        if ctx.https && self.offline_tls.as_ref().is_some_and(|offline| {
            config.certificate_for_host(&host)
                .is_none_or(|(_, cert)| !offline.allowed(&config, cert))
        }) {
            session.respond_error(503).await?;
            return Ok(true);
        }
        ctx.snapshot = Some(Arc::clone(&config));
        if route.is_compute() {
            ctx.compute_release = route.compute_project_id.and_then(|project| {
                self.compute_routes
                    .get_region(project, route.compute_region_id)
            });
        }
        ctx.upstream_start = config.upstream_start(route.id);
        if session.as_downstream().is_subrequest() {
            ctx.remote_addr = resolve_remote_addr(session, &ctx.remote_addr, &config);
            ctx.remote_ip = ctx.remote_addr.clone();
            return Ok(false);
        }
        let has_tls = route.enable_https && route.certificate_id_for_host(&host).is_some();
        if !ctx.https && has_tls && (route.redirect_http || route.site_auth_ttl_hours > 0) {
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
        if ctx.https && !has_tls {
            session.respond_error(404).await?;
            return Ok(true);
        }
        let page = config.pow_page();
        let content_length = request_content_length(&session.req_header().headers);
        let login =
            route.site_auth_ttl_hours != 0 && session.req_header().uri.path() == SITE_AUTH_PATH;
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
            build_request_context(session, &host, &ctx.remote_addr, &config, &self.geo_ip)?;
        ctx.remote_addr = context.remote_addr.clone();
        ctx.remote_ip = context.remote_addr.clone();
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
        let pages_api = route.pages.as_ref().is_some_and(|deployment| {
            crate::pages::pages_api_target(deployment, &context.path).is_some()
        });
        let has_body = !login && !session.as_downstream_mut().is_body_empty();
        let mut defer_waf = false;
        let mut body_truncated = false;
        let precheck_done = if has_body {
            match config.waf.precheck(
                &config.config.waf,
                route,
                waf_request(session, &context, ctx.https),
                pow_session.is_some(),
            ) {
                Ok(policy::WafPrecheck::Complete(decision, audit)) => {
                    Some((decision, audit.map(|b| *b), true))
                }
                Ok(policy::WafPrecheck::NeedsBody) => {
                    let pages_local = route.is_pages() && !pages_api;
                    let fits_retry_buffer = !session
                        .req_header()
                        .headers
                        .contains_key(http::header::TRANSFER_ENCODING)
                        && content_length
                            .is_some_and(|size| size <= MAX_INSPECTED_BODY_BYTES as u64);
                    if fits_retry_buffer || pages_local {
                        body_truncated =
                            read_sync_waf_body(session, &mut context, pages_local).await?;
                        None
                    } else {
                        defer_waf = true;
                        None
                    }
                }
                Err(error) => return respond_waf_error(session, route, &error).await,
            }
        } else {
            None
        };
        let waf_result = match precheck_done {
            Some(done) => Some(done),
            None if defer_waf => None,
            None => match config.waf.execute(
                &config.config.waf,
                route,
                waf_request(session, &context, ctx.https),
                pow_session.is_some(),
            ) {
                Ok((decision, audit)) => {
                    Some((decision, audit, has_body || !context.body.is_empty()))
                }
                Err(error) => return respond_waf_error(session, route, &error).await,
            },
        };
        if let Some((decision, audit, preview_has_body)) = waf_result {
            if let Some(audit) = audit {
                ctx.waf = Some(attach_waf_audit(
                    audit,
                    session.req_header(),
                    &context.body,
                    preview_has_body,
                    body_truncated,
                ));
            }
            match decision {
                policy::WafDecision::Allow => {}
                policy::WafDecision::Block { status, body } => {
                    let _ = respond_waf_block(session, status, body).await;
                    return Ok(true);
                }
                policy::WafDecision::Takeover(pow) => {
                    return self.issue_pow(session, route, &pow, page, &context).await;
                }
            }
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
            if session.req_header().method == http::Method::POST
                && !session.as_downstream_mut().is_body_empty()
            {
                const MAX_LOGIN_BODY_BYTES: usize = 8192;
                if content_length.is_some_and(|size| size > MAX_LOGIN_BODY_BYTES as u64) {
                    session.respond_error(413).await?;
                    return Ok(true);
                }
                while let Some(chunk) = session.as_downstream_mut().read_request_body().await? {
                    if context.body.len().saturating_add(chunk.len()) > MAX_LOGIN_BODY_BYTES {
                        session.respond_error(413).await?;
                        return Ok(true);
                    }
                    context.body.extend_from_slice(&chunk);
                }
            }
            let decision = policy::site_auth_login(
                route,
                &context,
                &config.config.site_auth_html,
                policy::unix_now(),
            );
            return respond_policy_decision(session, decision).await;
        }
        if policy::pow_required(route, &context, pow_session.is_some()) {
            if let Some(pow) = route.pow.as_ref() {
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
            session.respond_error(503).await?;
            return Ok(true);
        };
        ctx.permit = Some(permit);
        ctx.response_rate =
            crate::protocol::snapshot::byte_size(&route.limit.rate).unwrap_or(0);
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
        if route.is_pages() && !pages_api {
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
        if defer_waf {
            ctx.deferred_waf = Some(DeferredWaf {
                context,
                pow_valid: pow_session.is_some(),
                buffer: Vec::new(),
            });
        }
        Ok(false)
    }

    pub(super) fn filter_request_body_waf(
        &self,
        session: &mut Session,
        body: &mut Option<bytes::Bytes>,
        end: bool,
        ctx: &mut RequestLogContext,
    ) -> Result<()> {
        let Some(pending) = ctx.deferred_waf.as_mut() else {
            return Ok(());
        };
        let incoming = body.as_deref().unwrap_or(&[]);
        let total_len = pending.buffer.len().saturating_add(incoming.len());
        if !end && total_len < MAX_INSPECTED_BODY_BYTES {
            pending.buffer.extend_from_slice(incoming);
            *body = Some(bytes::Bytes::new());
            return Ok(());
        }
        let mut pending = ctx.deferred_waf.take().expect("checked deferred_waf");
        let mut buffered = std::mem::take(&mut pending.buffer);
        let truncated = total_len > MAX_INSPECTED_BODY_BYTES || !end;
        let from_buffered = buffered.len().min(MAX_INSPECTED_BODY_BYTES);
        pending
            .context
            .body
            .extend_from_slice(&buffered[..from_buffered]);
        let remaining = MAX_INSPECTED_BODY_BYTES - from_buffered;
        let from_incoming = incoming.len().min(remaining);
        pending
            .context
            .body
            .extend_from_slice(&incoming[..from_incoming]);
        if let Err(err) = finish_deferred_waf(session, pending, truncated, ctx) {
            *body = None;
            return Err(err);
        }
        if !buffered.is_empty() {
            if !incoming.is_empty() {
                buffered.extend_from_slice(incoming);
            }
            *body = Some(bytes::Bytes::from(buffered));
        }
        Ok(())
    }
}

fn waf_request<'a>(
    session: &'a Session,
    context: &'a RequestContext,
    https: bool,
) -> policy::WafRequest<'a> {
    policy::WafRequest {
        context,
        headers: &session.req_header().headers,
        version: session.req_header().version,
        https,
    }
}

async fn read_sync_waf_body(
    session: &mut Session,
    context: &mut RequestContext,
    pages_local: bool,
) -> Result<bool> {
    if !pages_local {
        // Pingora replays the inspected body from its bounded retry buffer on proxying.
        session.as_downstream_mut().enable_retry_buffering();
    }
    while let Some(chunk) = session.as_downstream_mut().read_request_body().await? {
        let remaining = MAX_INSPECTED_BODY_BYTES.saturating_sub(context.body.len());
        if chunk.len() > remaining {
            if pages_local {
                context.body.extend_from_slice(&chunk[..remaining]);
                return Ok(true);
            }
            return Err(Error::explain(HTTPStatus(413), "request body is too large"));
        }
        context.body.extend_from_slice(&chunk);
    }
    Ok(false)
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

fn attach_waf_audit(
    mut audit: policy::WafAudit,
    req: &pingora_http::RequestHeader,
    body: &[u8],
    has_body: bool,
    body_truncated: bool,
) -> policy::WafAudit {
    let mut preview = super::request_preview::capture(req, body, has_body);
    preview.truncated |= body_truncated;
    audit.request = Some(preview);
    audit
}

fn finish_deferred_waf(
    session: &Session,
    mut pending: DeferredWaf,
    truncated: bool,
    ctx: &mut RequestLogContext,
) -> Result<()> {
    let Some(snapshot) = ctx.snapshot.as_ref() else {
        return Err(Error::explain(HTTPStatus(503), "configuration is not ready").into_down());
    };
    let Some(route) = snapshot.route_for_host(&ctx.host) else {
        return Err(Error::explain(HTTPStatus(503), "configuration is not ready").into_down());
    };
    let request = waf_request(session, &pending.context, ctx.https);
    let (decision, audit) = match snapshot.waf.execute(
        &snapshot.config.waf,
        route,
        request,
        pending.pow_valid,
    ) {
        Ok(result) => result,
        Err(error) => {
            tracing::error!(site = %route.site_name, error, "WAF graph execution failed");
            return Err(Error::explain(HTTPStatus(500), "WAF graph execution failed").into_down());
        }
    };
    if let Some(audit) = audit {
        ctx.waf = Some(attach_waf_audit(
            audit,
            session.req_header(),
            &pending.context.body,
            true,
            truncated,
        ));
    }
    match decision {
        policy::WafDecision::Allow => Ok(()),
        policy::WafDecision::Block { status, body } => {
            ctx.deferred_waf_response = Some(DeferredWafResponse::Block { status, body });
            Err(Error::explain(HTTPStatus(status), "request blocked by WAF").into_down())
        }
        policy::WafDecision::Takeover(pow) => {
            pending.context.body.clear();
            ctx.deferred_waf_response = Some(DeferredWafResponse::Takeover {
                pow,
                context: Box::new(pending.context),
            });
            Err(Error::explain(HTTPStatus(200), "WAF PoW challenge").into_down())
        }
    }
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

fn resolve_remote_addr(session: &Session, peer_ip: &str, config: &AppliedConfig) -> String {
    let headers = &session.req_header().headers;
    let is_trusted = config
        .config
        .trusted_proxy_cidrs
        .iter()
        .any(|cidr| policy::ip_in_cidr(peer_ip, cidr));
    if is_trusted {
        headers
            .get("cf-connecting-ip")
            .and_then(|value| value.to_str().ok())
            .and_then(policy::parse_normalized_ip)
            .map_or_else(|| peer_ip.to_owned(), |ip| ip.to_string())
    } else {
        peer_ip.to_owned()
    }
}

fn build_request_context(
    session: &Session,
    host: &str,
    peer_ip: &str,
    config: &AppliedConfig,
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
    let remote_addr = resolve_remote_addr(session, peer_ip, config);
    let geo = geo_ip.lookup(&remote_addr);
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
        remote_addr,
        user_agent: user_agent.unwrap_or_default(),
        cookie,
        authorization: authorization.unwrap_or_default(),
        content_type: content_type.unwrap_or_default(),
        body: Vec::new(),
        origin_header,
        authority,
        accept_language,
        geo,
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
    use super::{request_content_length, request_cookie_header};
    use http::{
        header::{CONTENT_LENGTH, COOKIE},
        HeaderMap, HeaderValue,
    };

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
}
