mod ofc;

use crate::config::{has_path_traversal, MatchedRoute};
use crate::protocol::config::{
    CachePolicy, CacheQueryMode, CacheShareScope, CustomHeader, Route, RouteCache,
    RouteSignedURLConfig,
};
use crate::runtime::performance::{Cache, LivePolicy};
use http::header;
pub(crate) use ofc::{CachePurger, HTTP_CACHE_SERVICE};
use ofc::{HttpStorage, LookupPolicy};
use openflare_mesh::{Mesh, RpcHandler};
use pingora::{
    cache::{
        cache_control::{CacheControl, InterpretCacheControl},
        filters,
        key::{hash_key, HashBinary},
        lock::CacheLock,
        CacheKey, CacheMeta, CacheMetaDefaults, CacheOptionOverrides, CachePhase, NoCacheReason,
        RespCacheable, VarianceBuilder,
    },
    proxy::Session,
    Result,
};
use pingora_http::{RequestHeader, ResponseHeader};
use sha2::{Digest, Sha256};
use std::{
    sync::{Arc, LazyLock, OnceLock},
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use url::Url;

const MIB: usize = 1024 * 1024;
const DEFAULT_MAX_OBJECT_MIB: usize = 16;
static CACHE_LOCK: LazyLock<CacheLock> = LazyLock::new(|| CacheLock::new(Duration::from_secs(60)));

pub(super) struct EdgeCache {
    storage: &'static HttpStorage,
    max_object_bytes: usize,
}

impl EdgeCache {
    pub(super) fn new(
        blocks: Arc<openflare_ofc::Cache>,
        mesh: Arc<OnceLock<Arc<Mesh>>>,
        performance: LivePolicy,
    ) -> Self {
        let settings = blocks.settings();
        Self {
            storage: Box::leak(Box::new(HttpStorage::new(blocks, Some(mesh), Some(performance)))),
            max_object_bytes: HttpStorage::max_object_bytes(
                settings.ofc_memory_capacity_mib,
                settings.ofc_disk_capacity_mib,
            ),
        }
    }

    pub(super) fn rpc_handler(&self) -> Arc<dyn RpcHandler> {
        self.storage.rpc_handler()
    }

    pub(super) fn purger(&self, state: crate::config::SnapshotStore) -> CachePurger {
        self.storage.purger(state)
    }

    pub(super) fn bind_request(
        &self,
        key: &mut CacheKey,
        route: u64,
        host: &str,
        request: &RequestHeader,
        normalized_target: &[u8],
        max_object_bytes: usize,
        distributed_allowed: bool,
    ) {
        let target = std::str::from_utf8(normalized_target).unwrap_or_default();
        self.storage.bind_request_with_target(
            key,
            route,
            resource_id_for_target(route, host, normalized_target),
            target,
            LookupPolicy {
                max_object_bytes,
                distributed_allowed,
                first_block_index: first_range_block(request),
            },
        );
    }

    pub(super) fn invalidate_after_response(
        &self,
        session: &Session,
        response: &ResponseHeader,
        matched: &MatchedRoute,
        host: &str,
        signed_url_verified: bool,
        invalidate_variants: bool,
    ) {
        let route = matched.route();
        let Some(cache) = route.cache.as_ref().filter(|_| !route.is_pages()) else {
            return;
        };
        let request = session.req_header();
        let wrote = !request.method.is_safe()
            && (response.status.is_success() || response.status.is_redirection());
        let extra_vary = route_extra_vary(cache);
        let invalidate_current = invalidate_variants
            || (session.cache.enabled()
                && session.cache.maybe_cache_meta().is_some()
                && (response_rejection(response, extra_vary).is_some()
                    || matches!(response.status.as_u16(), 401 | 403)));
        if !wrote && !invalidate_current {
            return;
        }

        let policy = matched.snapshot().config.cache.as_ref();
        let cacheable = |path: &str| {
            policy.is_some_and(|policy| path_matches(cache, &policy.static_extensions, path))
        };
        let notify = |target: &[u8], eligible| {
            let id = resource_id_for_target(route.id, host, target);
            self.storage.notify_write(route.id, id, eligible);
        };
        let raw_target = raw_request_target(request);
        let normalized = normalized_cache_target(
            request,
            Some(cache),
            route.signed_url.as_ref(),
            signed_url_verified,
        );
        let current_eligible = invalidate_current || cacheable(request.uri.path());
        notify(&normalized, current_eligible);
        if raw_target != normalized.as_slice() {
            notify(raw_target, current_eligible);
        }
        if wrote {
            for target in invalidation_targets(request, response, host) {
                let path = std::str::from_utf8(&target)
                    .ok()
                    .map(|s| s.split('?').next().unwrap_or(s));
                notify(&invalidation_target(route, &target), path.is_some_and(cacheable));
            }
        }
    }

    pub(super) fn enable(
        &self,
        session: &mut Session,
        route: &Route,
        policy: &CachePolicy,
        route_cache: &RouteCache,
        tuning: Option<&Cache>,
    ) -> std::result::Result<bool, &'static str> {
        self.check_request(session.req_header(), route, policy, route_cache, tuning)?;
        if !session.as_downstream_mut().is_body_empty() {
            return Err("bypass");
        }
        let path = session.req_header().uri.path();
        let signed_required = route
            .signed_url
            .as_ref()
            .is_some_and(|cfg| crate::policy::requires_signed_url(cfg, path));
        let strip_cookie_upstream =
            is_explicit_public_path(route_cache, path) && !signed_required;
        let mut timeouts = CacheOptionOverrides::default();
        timeouts.wait_timeout = Some(tuning.map_or_else(
            || Duration::from_secs(5),
            |tuning| Duration::from_secs(tuning.cache_lock_wait_timeout),
        ));
        timeouts.max_lock_retries = tuning.map(|tuning| tuning.cache_max_lock_retries);
        session
            .cache
            .enable(self.storage, None, None, Some(&*CACHE_LOCK), Some(timeouts));
        let max_object =
            tuning.map_or(DEFAULT_MAX_OBJECT_MIB, |tuning| tuning.cache_max_object_mib);
        session
            .cache
            .set_max_file_size_bytes((max_object * MIB).min(self.max_object_bytes));
        Ok(strip_cookie_upstream)
    }

    fn check_request(
        &self,
        req: &RequestHeader,
        route: &Route,
        policy: &CachePolicy,
        route_cache: &RouteCache,
        tuning: Option<&Cache>,
    ) -> std::result::Result<(), &'static str> {
        if is_excluded(route_cache, req.uri.path()) {
            return Err("cache_excluded");
        }
        if self.max_object_bytes == 0 || tuning.is_some_and(|t| !t.cache_enabled) {
            return Err("node_disabled");
        }
        if req.method != http::Method::GET {
            return Err("method");
        }
        let edge_basic_auth =
            route.basic_auth_enabled && route_cache.share_scope == CacheShareScope::EdgeProtected;
        if req.headers.contains_key(header::PROXY_AUTHORIZATION)
            || (req.headers.contains_key(header::AUTHORIZATION) && !edge_basic_auth)
        {
            return Err("authorization");
        }
        if req.headers.contains_key("upgrade") {
            return Err("upgrade");
        }
        if CacheControl::from_req_headers(req).is_some_and(|control| control.no_store()) {
            return Err("request_no_store");
        }
        if !path_matches(route_cache, &policy.static_extensions, req.uri.path()) {
            return Err("path_mismatch");
        }
        if !public_request_headers(
            req,
            &route.custom_headers,
            edge_basic_auth,
            route_extra_vary(route_cache),
        ) {
            return Err("unrecognized_request_header");
        }
        let path = req.uri.path();
        let signed_required = route
            .signed_url
            .as_ref()
            .is_some_and(|cfg| crate::policy::requires_signed_url(cfg, path));
        if has_origin_cookie(req, route)
            && (!is_explicit_public_path(route_cache, path) || signed_required)
            && (route_cache.share_scope == CacheShareScope::EdgeProtected
                || signed_required
                || (route_cache.policy == "static" && web_asset_types(&extension(path)).is_empty()))
        {
            return Err("sensitive_cookie");
        }
        Ok(())
    }
}

fn has_origin_cookie(req: &RequestHeader, _route: &Route) -> bool {
    if !req.headers.contains_key(header::COOKIE) {
        return false;
    }
    match crate::policy::upstream_cookies(&req.headers, false) {
        Some(filtered) => !filtered.is_empty(),
        None => true,
    }
}

fn group_request(request: &RequestHeader) -> bool {
    request.method == http::Method::GET
        && [
            header::COOKIE,
            header::AUTHORIZATION,
            header::PROXY_AUTHORIZATION,
        ]
        .iter()
        .all(|name| !request.headers.contains_key(name))
}

pub(super) fn allows_compute_request(request: &RequestHeader) -> bool {
    group_request(request)
        && !request.headers.contains_key(header::PRAGMA)
        && (!request.headers.contains_key(header::CACHE_CONTROL) || only_if_cached(request))
}

fn vary_values(request: &RequestHeader, name: &str) -> Vec<u8> {
    request
        .headers
        .get_all(name)
        .iter()
        .flat_map(|value| value.as_bytes().iter().copied().chain([0]))
        .collect()
}

fn allows_public_response(response: &ResponseHeader) -> bool {
    ttl(response).is_some()
}

fn ttl(response: &ResponseHeader) -> Option<Duration> {
    if response.status != http::StatusCode::OK
        || [
            header::SET_COOKIE,
            header::CONTENT_RANGE,
            header::TRANSFER_ENCODING,
            header::TRAILER,
        ]
        .iter()
        .any(|name| response.headers.contains_key(name))
    {
        return None;
    }
    let controls = CacheControl::from_resp_headers(response)?;
    let explicit_shared = controls.public() || controls.s_maxage().ok().flatten().is_some();
    if !explicit_shared
        || ["private", "no-store", "no-cache"]
            .iter()
            .any(|name| controls.has_key(name))
    {
        return None;
    }
    let lifetime = controls.s_maxage().ok()?.or(controls.max_age().ok()?)?;
    let ttl = Duration::from_secs(lifetime.into());
    (!ttl.is_zero()).then_some(ttl)
}

pub(super) fn allows_distributed_request(request: &RequestHeader, edge_basic_auth: bool) -> bool {
    request.method == http::Method::GET
        && !request.headers.contains_key(header::PROXY_AUTHORIZATION)
        && (!request.headers.contains_key(header::AUTHORIZATION) || edge_basic_auth)
        && !request_prohibits_stale(request)
}

pub(super) fn request_prohibits_stale(request: &RequestHeader) -> bool {
    request_requires_revalidation_static(request)
        || CacheControl::from_req_headers(request).is_some_and(|control| control.no_store())
}

fn route_extra_vary(route_cache: &RouteCache) -> &[String] {
    route_cache
        .cache_key
        .as_ref()
        .map_or(&[], |ck| ck.extra_vary_headers.as_slice())
}

fn vary_rejection(response: &ResponseHeader, extra_vary: &[String]) -> Option<&'static str> {
    for value in response.headers.get_all(header::VARY) {
        let Ok(raw) = value.to_str() else {
            return Some("vary_all");
        };
        for field in raw.split(',').map(str::trim).filter(|f| !f.is_empty()) {
            if field == "*" {
                return Some("vary_all");
            }
            if field.eq_ignore_ascii_case("cookie") {
                return Some("vary_cookie");
            }
            if field.eq_ignore_ascii_case("x-real-ip")
                || field.eq_ignore_ascii_case("x-forwarded-for")
            {
                return Some("vary_client_ip");
            }
            let lower = field.to_ascii_lowercase();
            let allowed_extra = !crate::config::is_forbidden_extra_vary_header(&lower)
                && extra_vary
                    .iter()
                    .any(|allowed| allowed.eq_ignore_ascii_case(&lower));
            if !allowed_extra
                && !matches!(
                    lower.as_str(),
                    "accept-encoding" | "accept" | "accept-language" | "origin" | "referer"
                )
            {
                return Some("vary_unsupported");
            }
        }
    }
    None
}

fn response_rejection(response: &ResponseHeader, extra_vary: &[String]) -> Option<&'static str> {
    if response.headers.contains_key(header::SET_COOKIE) {
        return Some("set_cookie");
    }
    if let Some(reason) = vary_rejection(response, extra_vary) {
        return Some(reason);
    }
    let control = CacheControl::from_resp_headers(response)?;
    if control.has_key("private") {
        return Some("private");
    }
    control.has_key("no-store").then_some("response_no_store")
}

fn vary_rejection_forbidden_only(response: &ResponseHeader) -> Option<&'static str> {
    for value in response.headers.get_all(header::VARY) {
        let Ok(raw) = value.to_str() else {
            return Some("vary_all");
        };
        for field in raw.split(',').map(str::trim).filter(|f| !f.is_empty()) {
            if field == "*" {
                return Some("vary_all");
            }
            if field.eq_ignore_ascii_case("cookie") {
                return Some("vary_cookie");
            }
            if field.eq_ignore_ascii_case("x-real-ip")
                || field.eq_ignore_ascii_case("x-forwarded-for")
                || field.eq_ignore_ascii_case("forwarded")
            {
                return Some("vary_client_ip");
            }
            if crate::config::is_forbidden_extra_vary_header(field) {
                return Some("vary_unsupported");
            }
        }
    }
    None
}

pub(super) fn response_allows_distributed(response: &ResponseHeader) -> bool {
    if response.headers.contains_key(header::SET_COOKIE) {
        return false;
    }
    if vary_rejection_forbidden_only(response).is_some() {
        return false;
    }
    !CacheControl::from_resp_headers(response).is_some_and(|control| {
        control.private() || control.no_store() || control.has_key("no-cache")
    })
}

fn request_requires_revalidation_static(request: &RequestHeader) -> bool {
    let control = CacheControl::from_req_headers(request)
        .or_else(|| CacheControl::from_req_headers_named("pragma", request));
    control.is_some_and(|control| {
        control.no_cache()
            || control
                .max_age()
                .ok()
                .flatten()
                .is_some_and(|seconds| seconds == 0)
    })
}

pub(super) fn only_if_cached(request: &RequestHeader) -> bool {
    CacheControl::from_req_headers(request).is_some_and(|control| control.only_if_cached())
}

fn suffix_matches(path: &str, rules: &[String]) -> bool {
    path.rsplit('/')
        .next()
        .and_then(|name| name.rsplit_once('.'))
        .is_some_and(|(_, extension)| {
            rules
                .iter()
                .any(|rule| extension.eq_ignore_ascii_case(rule.trim_start_matches('.')))
        })
}

pub(crate) fn normalize_match_path(path: &str) -> String {
    let mut segments: Vec<&str> = Vec::new();
    for raw_segment in path.split(['/', '\\']) {
        match raw_segment {
            "" | "." => continue,
            ".." => {
                segments.pop();
            }
            segment => segments.push(segment),
        }
    }
    if segments.is_empty() {
        "/".to_owned()
    } else {
        let mut out = String::with_capacity(path.len().max(1));
        for segment in segments {
            out.push('/');
            out.push_str(segment);
        }
        if path.ends_with('/') {
            out.push('/');
        }
        out
    }
}

pub(crate) fn path_prefix_matches(path: &str, prefix: &str) -> bool {
    if prefix == "/" {
        return path.starts_with('/');
    }
    if prefix.ends_with('/') {
        return path.starts_with(prefix);
    }
    path == prefix
        || (path.starts_with(prefix) && path.as_bytes().get(prefix.len()) == Some(&b'/'))
}

fn is_excluded(route: &RouteCache, path: &str) -> bool {
    if route.exclude_paths.is_empty() {
        return false;
    }
    let decoded = crate::policy::percent_decode(path);
    let normalized_raw = normalize_match_path(path);
    let normalized_decoded = normalize_match_path(&decoded);
    route.exclude_paths.iter().any(|prefix| {
        path_prefix_matches(path, prefix)
            || (decoded != path && path_prefix_matches(&decoded, prefix))
            || path_prefix_matches(&normalized_raw, prefix)
            || path_prefix_matches(&normalized_decoded, prefix)
    })
}

fn is_explicit_public_path(route: &RouteCache, path: &str) -> bool {
    route.share_scope == CacheShareScope::PublicPaths
        && !has_path_traversal(path)
        && route
            .public_paths
            .iter()
            .any(|prefix| path_prefix_matches(path, prefix))
}

fn path_matches(route: &RouteCache, static_extensions: &[String], path: &str) -> bool {
    if has_path_traversal(path) {
        return false;
    }
    match route.policy.as_str() {
        "all" | "url" => true,
        "path_exact" => route.rules.iter().any(|rule| path == rule),
        "path_prefix" => route.rules.iter().any(|rule| path.starts_with(rule)),
        "suffix" => suffix_matches(path, &route.rules),
        _ => suffix_matches(path, static_extensions),
    }
}

fn raw_request_target(request: &RequestHeader) -> &[u8] {
    let raw = request.raw_path();
    if raw.starts_with(b"/") {
        raw
    } else {
        request
            .uri
            .path_and_query()
            .map_or(request.uri.path().as_bytes(), |value| {
                value.as_str().as_bytes()
            })
    }
}

fn first_range_block(request: &RequestHeader) -> usize {
    let Some(raw) = request
        .headers
        .get(header::RANGE)
        .and_then(|value| value.to_str().ok())
    else {
        return 0;
    };
    let Some((unit, spec)) = raw.trim().split_once('=') else {
        return 0;
    };
    if !unit.trim().eq_ignore_ascii_case("bytes") {
        return 0;
    }
    let first = spec.split(',').next().unwrap_or_default().trim();
    let Some((start, _)) = first.split_once('-') else {
        return 0;
    };
    let start = start.trim();
    if start.is_empty() {
        return 0;
    }
    start
        .parse::<u64>()
        .ok()
        .and_then(|offset| usize::try_from(offset / openflare_ofc::BLOCK_SIZE as u64).ok())
        .unwrap_or(0)
}

fn invalidation_targets(
    request: &RequestHeader,
    response: &ResponseHeader,
    host: &str,
) -> Vec<Vec<u8>> {
    let self_target = raw_request_target(request);
    let normalized_host = host.trim_end_matches('.').to_ascii_lowercase();
    let req_port = request
        .uri
        .authority()
        .and_then(|auth| auth.port_u16())
        .or_else(|| {
            request
                .headers
                .get(header::HOST)
                .and_then(|value| value.to_str().ok())
                .and_then(|value| value.trim().parse::<http::uri::Authority>().ok())
                .and_then(|auth| auth.port_u16())
        });
    let mut targets = Vec::new();
    for name in [header::LOCATION, header::CONTENT_LOCATION] {
        for value in response.headers.get_all(&name) {
            let Ok(raw) = value.to_str() else {
                continue;
            };
            let trimmed = raw.trim();
            if trimmed.is_empty() {
                continue;
            }
            let target = if trimmed.starts_with('/') && !trimmed.starts_with("//") {
                trimmed
                    .split('#')
                    .next()
                    .unwrap_or(trimmed)
                    .as_bytes()
                    .to_vec()
            } else {
                let parsed = if trimmed.starts_with("//") {
                    Url::parse(&format!("http:{trimmed}")).ok()
                } else {
                    Url::parse(trimmed).ok()
                };
                let Some(url) = parsed else {
                    continue;
                };
                if !matches!(url.scheme(), "http" | "https") {
                    continue;
                }
                let Some(url_host) = url.host_str() else {
                    continue;
                };
                if !url_host
                    .trim_end_matches('.')
                    .eq_ignore_ascii_case(&normalized_host)
                {
                    continue;
                }
                if let (Some(expected_port), Some(actual_port)) = (req_port, url.port()) {
                    if expected_port != actual_port {
                        continue;
                    }
                }
                let mut target = url.path().as_bytes().to_vec();
                if let Some(query) = url.query() {
                    target.push(b'?');
                    target.extend_from_slice(query.as_bytes());
                }
                target
            };
            if target != self_target && !targets.contains(&target) {
                targets.push(target);
            }
        }
    }
    targets
}

// Only normalize the primary key. Vary: Referer still uses the full header.
fn referer_origin(request: &RequestHeader) -> Option<String> {
    let mut values = request.headers.get_all(header::REFERER).iter();
    let raw = values.next()?.to_str().ok()?;
    let (_, rest) = raw.split_once("://")?;
    if values.next().is_some() || rest.starts_with('/') || raw.contains('\\') {
        return None;
    }
    let url = Url::parse(raw).ok()?;
    if !matches!(url.scheme(), "http" | "https")
        || !url.username().is_empty()
        || url.password().is_some()
    {
        return None;
    }
    Some(url.origin().ascii_serialization())
}

fn query_param_matches(name: &str, pattern: &str) -> bool {
    if let Some(prefix) = pattern.strip_suffix('*') {
        name.starts_with(prefix)
    } else {
        name == pattern
    }
}

pub(super) fn normalized_cache_target(
    request: &RequestHeader,
    route_cache: Option<&RouteCache>,
    signed_url: Option<&RouteSignedURLConfig>,
    signed_url_verified: bool,
) -> Vec<u8> {
    normalize_target(raw_request_target(request), route_cache, signed_url.filter(|_| signed_url_verified))
}

// A trusted invalidation names the target resource. Its signature scope can
// differ from the writing request, and the original link may already be expired.
fn invalidation_target(route: &Route, raw: &[u8]) -> Vec<u8> {
    let path = raw.split(|&b| b == b'?').next().unwrap_or_default();
    let signed = route.signed_url.as_ref().filter(|cfg| {
        std::str::from_utf8(path).is_ok_and(|path| crate::policy::requires_signed_url(cfg, path))
    });
    normalize_target(raw, route.cache.as_ref(), signed)
}

fn normalize_target(
    raw: &[u8],
    route_cache: Option<&RouteCache>,
    signed_url: Option<&RouteSignedURLConfig>,
) -> Vec<u8> {
    let Some(query_pos) = raw.iter().position(|&b| b == b'?') else {
        return raw.to_vec();
    };
    let path = &raw[..query_pos];
    let query = &raw[query_pos + 1..];
    let cache_key_cfg = route_cache.and_then(|c| c.cache_key.as_ref());
    let strip_signed = signed_url.filter(|su| su.enabled);
    if strip_signed.is_none() && cache_key_cfg.is_none() {
        return raw.to_vec();
    }
    let query_mode = cache_key_cfg.map_or(CacheQueryMode::IncludeAll, |ck| ck.query_mode);
    if query_mode == CacheQueryMode::IgnoreAll {
        return path.to_vec();
    }
    let patterns = cache_key_cfg.map_or(&[][..], |ck| ck.query_params.as_slice());
    let mut kept: Vec<&[u8]> = Vec::new();
    for pair in query.split(|&b| b == b'&') {
        if pair.is_empty() {
            continue;
        }
        let name_bytes = pair.split(|&b| b == b'=').next().unwrap_or(pair);
        let decoded = crate::policy::signed_url::query_name(std::str::from_utf8(name_bytes).unwrap_or_default());
        let name = decoded.as_ref();
        if let Some(su) = strip_signed {
            if name == su.effective_sign_param() || name == su.effective_expires_param() {
                continue;
            }
        }
        let keep = match query_mode {
            CacheQueryMode::IncludeAll => true,
            CacheQueryMode::IgnoreAll => false,
            CacheQueryMode::IgnoreList => !patterns.iter().any(|p| query_param_matches(name, p)),
            CacheQueryMode::IncludeList => patterns.iter().any(|p| query_param_matches(name, p)),
        };
        if keep {
            kept.push(pair);
        }
    }
    if kept.is_empty() {
        return path.to_vec();
    }
    let mut out = Vec::with_capacity(raw.len());
    out.extend_from_slice(path);
    out.push(b'?');
    for (idx, pair) in kept.iter().enumerate() {
        if idx > 0 {
            out.push(b'&');
        }
        out.extend_from_slice(pair);
    }
    out
}

pub(super) fn key_for_target(
    request: &RequestHeader,
    scheme: &str,
    host: &str,
    digest: &str,
    signed: bool,
    target: &[u8],
) -> CacheKey {
    let mut raw = Vec::with_capacity(digest.len() + scheme.len() + host.len() + target.len() + 3);
    raw.push(u8::from(signed));
    raw.extend_from_slice(digest.as_bytes());
    raw.push(b'|');
    raw.extend_from_slice(scheme.as_bytes());
    raw.push(b'|');
    raw.extend_from_slice(host.as_bytes());
    raw.push(b'|');
    raw.extend_from_slice(target);
    // Unknown or repeated Referer values retain their exact partitions.
    let source = referer_origin(request)
        .map(String::into_bytes)
        .unwrap_or_else(|| vary_values(request, "referer"));
    for values in [source, vary_values(request, "origin")] {
        raw.extend_from_slice(&values);
        raw.extend_from_slice(&(values.len() as u64).to_be_bytes());
    }
    // Keep URL/query out of storage logs while omitting per-node capacity bounds so
    // heterogeneous edge peers compute identical keys and enforce size caps on admission.
    CacheKey::new(hash_key(raw), "")
}

#[cfg(test)]
pub(super) fn key_for_route(
    request: &RequestHeader,
    scheme: &str,
    host: &str,
    digest: &str,
    route_cache: Option<&RouteCache>,
    signed_url: Option<&RouteSignedURLConfig>,
    signed_url_verified: bool,
) -> CacheKey {
    let target = normalized_cache_target(request, route_cache, signed_url, signed_url_verified);
    key_for_target(request, scheme, host, digest, signed_url_verified, &target)
}

#[cfg(test)]
pub(super) fn key(
    request: &RequestHeader,
    scheme: &str,
    host: &str,
    digest: &str,
) -> CacheKey {
    key_for_route(request, scheme, host, digest, None, None, false)
}

fn resource_id_for_target(route: u64, host: &str, target: &[u8]) -> ofc::ResourceId {
    let mut digest = Sha256::new();
    digest.update(route.to_be_bytes());
    digest.update(host.as_bytes());
    digest.update([0]);
    digest.update(target);
    digest.finalize()[..16]
        .try_into()
        .expect("fixed hash prefix")
}

pub(super) fn validation_changes_vary(
    cached: &ResponseHeader,
    validation: &ResponseHeader,
) -> bool {
    let names = |response: &ResponseHeader| {
        response
            .headers
            .get_all(header::VARY)
            .iter()
            .flat_map(|value| {
                value
                    .to_str()
                    .unwrap_or("*")
                    .split(',')
                    .map(|name| name.trim().to_ascii_lowercase())
            })
            .filter(|name| !name.is_empty())
            .collect::<std::collections::BTreeSet<_>>()
    };
    validation.headers.contains_key(header::VARY) && names(cached) != names(validation)
}

pub(super) fn use_validation_vary(
    response: &mut ResponseHeader,
    validation: &ResponseHeader,
) -> Result<()> {
    response.remove_header(&header::VARY);
    for value in validation.headers.get_all(header::VARY) {
        response.append_header(header::VARY, value)?;
    }
    Ok(())
}

// A nonstandard header may carry credentials even when Authorization is absent.
// Such requests must neither read nor populate a shared representation.
fn public_request_headers(
    req: &RequestHeader,
    custom: &[CustomHeader],
    edge_basic_auth: bool,
    extra_vary: &[String],
) -> bool {
    !custom.iter().any(|h| {
        [
            "cookie",
            "authorization",
            "proxy-authorization",
            "x-api-key",
            "x-auth-token",
            "x-access-token",
        ]
        .iter()
        .any(|name| h.key.eq_ignore_ascii_case(name))
    }) && req.headers.keys().all(|name| {
        let key = name.as_str();
        (edge_basic_auth && key == "authorization")
            || (!crate::config::is_forbidden_extra_vary_header(key)
                && extra_vary
                    .iter()
                    .any(|allowed| allowed.eq_ignore_ascii_case(key)))
            || matches!(
                key,
                "host"
                    | "connection"
                    | "accept"
                    | "accept-encoding"
                    | "accept-language"
                    | "cache-control"
                    | "pragma"
                    | "cookie"
                    | "origin"
                    | "referer"
                    | "user-agent"
                    | "range"
                    | "if-range"
                    | "if-none-match"
                    | "if-modified-since"
                    | "if-match"
                    | "if-unmodified-since"
                    | "priority"
                    | "dnt"
                    | "te"
                    | "content-length"
                    | "upgrade-insecure-requests"
                    | "sec-gpc"
                    | "sec-fetch-dest"
                    | "sec-fetch-site"
                    | "sec-fetch-mode"
                    | "sec-fetch-user"
                    | "sec-ch-ua"
                    | "sec-ch-ua-platform"
                    | "sec-ch-ua-platform-version"
                    | "sec-ch-ua-mobile"
                    | "sec-ch-ua-arch"
                    | "sec-ch-ua-bitness"
                    | "sec-ch-ua-full-version"
                    | "sec-ch-ua-full-version-list"
                    | "sec-ch-ua-model"
                    | "sec-ch-ua-wow64"
                    | "sec-ch-prefers-color-scheme"
                    | "sec-ch-prefers-reduced-motion"
                    | "save-data"
                    | "device-memory"
                    | "viewport-width"
                    | "width"
                    | "dpr"
                    | "traceparent"
                    | "tracestate"
                    | "baggage"
                    | "purpose"
                    | "sec-purpose"
                    | "x-purpose"
                    | "x-moz"
                    | "early-data"
                    | "forwarded"
                    | "x-forwarded-for"
                    | "x-forwarded-proto"
                    | "x-forwarded-host"
                    | "x-forwarded-port"
                    | "x-forwarded-server"
                    | "x-forwarded-scheme"
                    | "x-scheme"
                    | "x-original-forwarded-for"
                    | "x-real-ip"
                    | "x-request-id"
                    | "x-correlation-id"
                    | "cf-connecting-ip"
                    | "cf-ray"
                    | "cf-ipcountry"
                    | "cf-visitor"
                    | "cf-ew-via"
                    | "cf-worker"
                    | "true-client-ip"
                    | "fastly-client-ip"
                    | "cdn-loop"
                    | "via"
            )
    })
}

fn extension(path: &str) -> String {
    path.rsplit_once('.').map_or_else(String::new, |(_, ext)| ext.to_ascii_lowercase())
}

fn web_asset_types(extension: &str) -> &'static [&'static str] {
    match extension {
        "js" | "mjs" => &[
            "text/javascript",
            "application/javascript",
            "application/x-javascript",
        ],
        "css" => &["text/css"],
        "woff" => &["font/woff", "application/font-woff", "application/x-font-woff"],
        "woff2" => &["font/woff2", "application/font-woff2", "application/x-font-woff2"],
        "otf" => &["font/otf", "application/font-sfnt", "application/x-font-opentype"],
        "eot" => &["application/vnd.ms-fontobject"],
        "ttf" => &["font/ttf", "application/font-sfnt", "application/x-font-ttf"],
        "jpg" | "jpeg" => &["image/jpeg"],
        "png" => &["image/png"],
        "gif" => &["image/gif"],
        "webp" => &["image/webp"],
        "avif" => &["image/avif"],
        "svg" | "svgz" => &["image/svg+xml"],
        "ico" | "cur" => &["image/x-icon", "image/vnd.microsoft.icon"],
        "wasm" => &["application/wasm"],
        _ => &[],
    }
}

// Recognizing a download MIME type does not authorize sharing a personalized download.
fn static_types(path: &str) -> &'static [&'static str] {
    match extension(path).as_str() {
        "map" => &["application/json", "application/octet-stream"],
        "zip" => &["application/zip", "application/x-zip-compressed", "application/octet-stream"],
        "7z" => &["application/x-7z-compressed", "application/octet-stream"],
        "tar" => &["application/x-tar", "application/octet-stream"],
        "gz" => &["application/gzip", "application/x-gzip", "application/octet-stream"],
        "pdf" => &["application/pdf"],
        "mp3" => &["audio/mpeg", "audio/mp3"],
        "mp4" => &["video/mp4", "audio/mp4", "application/mp4"],
        "webm" => &["video/webm", "audio/webm"],
        "ogg" => &["audio/ogg", "video/ogg", "application/ogg"],
        "flac" => &["audio/flac", "audio/x-flac"],
        other => web_asset_types(other),
    }
}

fn media_type(response: &ResponseHeader) -> &str {
    response
        .headers
        .get(header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .and_then(|v| v.split(';').next())
        .unwrap_or_default()
        .trim()
}

fn is_content_hashed_path(path: &str) -> bool {
    let Some(filename) = path.rsplit('/').next() else {
        return false;
    };
    let Some((stem, _)) = filename.rsplit_once('.') else {
        return false;
    };
    if stem.len() >= 12 && stem.bytes().all(|b| b.is_ascii_hexdigit()) {
        return true;
    }
    stem.split(['.', '-', '_']).skip(1).any(|token| {
        if token.len() >= 12 && token.bytes().all(|b| b.is_ascii_hexdigit()) {
            return true;
        }
        token.len() >= 8
            && token.bytes().all(|b| b.is_ascii_alphanumeric())
            && token.bytes().any(|b| b.is_ascii_digit())
            && token.bytes().any(|b| b.is_ascii_alphabetic())
    })
}

fn default_ttl_for_public_path(path: &str) -> fn(http::StatusCode) -> Option<Duration> {
    if is_content_hashed_path(path) {
        return default_ttl_7d;
    }
    if let Some((_, ext)) = path.rsplit_once('.') {
        if matches!(
            ext.to_ascii_lowercase().as_str(),
            "woff" | "woff2" | "otf" | "eot" | "ttf"
        ) {
            return default_ttl_24h;
        }
    }
    default_ttl_2h
}

fn default_ttl_7d(status: http::StatusCode) -> Option<Duration> {
    (status == http::StatusCode::OK).then_some(Duration::from_secs(7 * 24 * 3600))
}

fn default_ttl_24h(status: http::StatusCode) -> Option<Duration> {
    (status == http::StatusCode::OK).then_some(Duration::from_secs(24 * 3600))
}

fn default_ttl_2h(status: http::StatusCode) -> Option<Duration> {
    (status == http::StatusCode::OK).then_some(Duration::from_secs(2 * 3600))
}

pub(super) fn response_for_request(
    req: &RequestHeader,
    response: &ResponseHeader,
    policy: &CachePolicy,
    route_cache: &RouteCache,
    edge_basic_auth: bool,
    signed_url_verified: bool,
    compute: bool,
    validation: Option<&ResponseHeader>,
    response_delay: Duration,
) -> std::result::Result<CacheMeta, &'static str> {
    let extra_vary = route_extra_vary(route_cache);
    if let Some(reason) = response_rejection(response, extra_vary)
        .or_else(|| validation.and_then(|v| response_rejection(v, extra_vary)))
    {
        return Err(reason);
    }
    if response.status == http::StatusCode::PARTIAL_CONTENT
        || response.headers.contains_key(header::CONTENT_RANGE)
    {
        return Err("partial_response");
    }
    if matches!(response.status.as_u16(), 401 | 403)
        || response.headers.contains_key(header::WWW_AUTHENTICATE)
    {
        return Err("origin_auth_required");
    }
    let is_static_policy = route_cache.policy == "static";
    if is_static_policy {
        if response.status != http::StatusCode::OK {
            return Err("response_status");
        }
    } else if !matches!(
        response.status.as_u16(),
        200 | 203 | 204 | 300 | 301 | 302 | 303 | 307 | 308 | 404 | 405 | 410 | 414 | 501
    ) {
        return Err("response_status");
    }
    if compute && !allows_public_response(response) {
        return Err("compute_policy");
    }
    let path = req.uri.path();
    let media = media_type(response);
    let allowed_types = static_types(path);
    let known_static = !allowed_types.is_empty();
    if known_static
        && !allowed_types.iter().any(|expected| media.eq_ignore_ascii_case(expected))
    {
        return Err("content_type_mismatch");
    }
    if is_static_policy
        && !known_static
        && (media.is_empty()
            || media.eq_ignore_ascii_case("text/html")
            || media.eq_ignore_ascii_case("application/xhtml+xml")
            || media.eq_ignore_ascii_case("application/json")
            || media.eq_ignore_ascii_case("application/octet-stream"))
    {
        return Err("content_type_mismatch");
    }

    let mut response = response.clone();
    if let Some(validation) = validation {
        // Pingora merges the policy and validators from a 304. Age and Date
        // must also describe this validation, rather than the previous response.
        for name in [header::AGE, header::DATE] {
            response.remove_header(&name);
            for value in validation.headers.get_all(&name) {
                if response.append_header(name.clone(), value).is_err() {
                    return Err("invalid_metadata");
                }
            }
        }
        if !response.headers.contains_key(header::DATE)
            && response
                .insert_header(header::DATE, httpdate::fmt_http_date(SystemTime::now()))
                .is_err()
        {
            return Err("invalid_metadata");
        }
    }
    let controls = CacheControl::from_resp_headers(&response);
    let explicit_shared = controls
        .as_ref()
        .is_some_and(|c| c.public() || c.s_maxage().ok().flatten().is_some());
    let explicit_public_dir = is_explicit_public_path(route_cache, path) && !signed_url_verified;
    let edge_protected = route_cache.share_scope == CacheShareScope::EdgeProtected;
    if !explicit_public_dir && !explicit_shared {
        return Err("shared_cache_not_declared");
    }

    let zero_max_age = controls.as_ref().is_some_and(|control| {
        let s_maxage = control.s_maxage().ok().flatten();
        s_maxage == Some(0) || (s_maxage.is_none() && control.max_age().ok().flatten() == Some(0))
    });
    let allow_default_ttl = explicit_public_dir
        && suffix_matches(path, &policy.static_extensions)
        && !media.eq_ignore_ascii_case("text/html")
        && !media.eq_ignore_ascii_case("application/xhtml+xml");
    let disable_stale = compute || zero_max_age || edge_protected || signed_url_verified;
    let defaults = CacheMetaDefaults::new(
        if allow_default_ttl {
            default_ttl_for_public_path(path)
        } else {
            |_| None
        },
        if !disable_stale && policy.stale_updating {
            60
        } else {
            0
        },
        if !disable_stale && policy.stale_on_error {
            60
        } else {
            0
        },
    );
    let result = filters::resp_cacheable(
        controls.as_ref(),
        response,
        !edge_basic_auth && req.headers.contains_key("authorization"),
        &defaults,
    );
    let RespCacheable::Cacheable(mut meta) = result else {
        return Err("no_freshness");
    };
    if apply_response_age(&mut meta, controls.as_ref(), response_delay).is_none() {
        return Err("invalid_metadata");
    }
    Ok(meta)
}

fn apply_response_age(
    meta: &mut CacheMeta,
    controls: Option<&CacheControl>,
    response_delay: Duration,
) -> Option<()> {
    let receipt = meta.updated();
    let response = meta.response_header();
    let mut ages = response.headers.get_all(header::AGE).iter();
    let upstream_age = match ages.next() {
        Some(value) => Duration::from_secs(value.to_str().ok()?.parse().ok()?),
        None => Duration::ZERO,
    };
    if ages.next().is_some() {
        return None;
    }
    let date = response
        .headers
        .get(header::DATE)
        .and_then(|value| httpdate::parse_http_date(value.to_str().ok()?).ok());
    let apparent_age = date
        .and_then(|date| receipt.duration_since(date).ok())
        .unwrap_or_default();
    let age = apparent_age.max(upstream_age.saturating_add(response_delay));
    let epoch = receipt
        .checked_sub(age)
        .unwrap_or(UNIX_EPOCH)
        .max(UNIX_EPOCH);
    let lifetime_start = if controls
        .and_then(InterpretCacheControl::fresh_duration)
        .is_none()
        && filters::calculate_expires_header_time(response).is_some()
    {
        date.unwrap_or(receipt)
    } else {
        receipt
    };
    let lifetime = meta
        .fresh_until()
        .duration_since(lifetime_start)
        .unwrap_or_default();
    meta.expire_at(epoch.checked_add(lifetime)?);
    meta.set_epoch_override(epoch);
    if controls.is_some_and(|control| {
        control.no_cache()
            || control.has_key("must-revalidate")
            || control.has_key("proxy-revalidate")
    }) {
        meta.disable_serve_stale();
    }
    Some(())
}

pub(super) fn request_requires_revalidation(request: &RequestHeader, meta: &CacheMeta) -> bool {
    let control = CacheControl::from_req_headers(request)
        .or_else(|| CacheControl::from_req_headers_named("pragma", request));
    control.is_some_and(|control| {
        control.no_cache()
            || control.max_age().ok().flatten().is_some_and(|seconds| {
                seconds == 0 || meta.age() > Duration::from_secs(seconds.into())
            })
    })
}

pub(super) fn variance(
    meta: &CacheMeta,
    request: &RequestHeader,
    custom_headers: &[CustomHeader],
) -> Option<HashBinary> {
    variance_with(meta, |name| {
        if let Some(custom) = custom_headers
            .iter()
            .rev()
            .find(|header| header.key.eq_ignore_ascii_case(name))
        {
            return custom
                .value
                .as_bytes()
                .iter()
                .copied()
                .chain([0])
                .collect();
        }
        vary_values(request, name)
    })
}

fn variance_with(meta: &CacheMeta, values: impl Fn(&str) -> Vec<u8>) -> Option<HashBinary> {
    let mut builder = VarianceBuilder::new();
    for value in meta
        .response_header()
        .headers
        .get_all("vary")
        .iter()
        .filter_map(|value| value.to_str().ok())
    {
        for name in value
            .split(',')
            .map(str::trim)
            .filter(|name| !name.is_empty())
        {
            builder.add_owned_name_value(name.to_ascii_lowercase(), values(name));
        }
    }
    builder.finalize()
}

pub(super) fn outcome(
    session: &Session,
    decision: Option<&'static str>,
) -> (&'static str, Option<&'static str>) {
    use NoCacheReason::*;
    let status = match session.cache.phase() {
        CachePhase::Hit => {
            if session
                .cache
                .maybe_cache_meta()
                .is_some_and(|meta| meta.extensions().get::<ofc::RemoteMeshHit>().is_some())
            {
                "HIT_MESH"
            } else {
                "HIT"
            }
        }
        CachePhase::Miss => "MISS",
        CachePhase::Stale => "STALE",
        CachePhase::StaleUpdating => "UPDATING",
        CachePhase::Expired => "EXPIRED",
        CachePhase::Revalidated => "REVALIDATED",
        CachePhase::Disabled(reason) | CachePhase::RevalidatedNoCache(reason) => {
            let code = match reason {
                NeverEnabled => decision.unwrap_or("local_response"),
                OriginNotCache => decision.unwrap_or("response_policy"),
                ResponseTooLarge | PredictedResponseTooLarge => "too_large",
                StorageError => "storage_error",
                CacheLockTimeout | CacheLockRetryLimit | CacheLockGiveUp => "cache_lock",
                UpstreamError => "origin_error",
                DeclinedToUpstream => "only_if_cached",
                Deferred => "deferred",
                InternalError | Custom(_) => "cache_error",
            };
            return ("-", Some(code));
        }
        CachePhase::Bypass => return ("BYPASS", Some("bypass")),
        CachePhase::Uninit | CachePhase::CacheKey => return ("-", Some("incomplete")),
    };
    (status, None)
}

#[cfg(test)]
mod tests {
    use super::*;
    use pingora::cache::key::CacheHashKey;

    #[test]
    fn cache_keys_isolate_host_query_snapshot_across_heterogeneous_nodes() {
        let request = RequestHeader::build("GET", b"/route?ticket=secret", None).unwrap();
        let other = RequestHeader::build("GET", b"/route?ticket=other", None).unwrap();
        let base = key(&request, "https", "one.example", "snapshot-a");
        for changed in [
            key(&request, "http", "one.example", "snapshot-a"),
            key(&request, "https", "two.example", "snapshot-a"),
            key(&other, "https", "one.example", "snapshot-a"),
            key(&request, "https", "one.example", "snapshot-b"),
        ] {
            assert_ne!(base.combined(), changed.combined());
        }
        assert_eq!(
            base.combined(),
            key(&request, "https", "one.example", "snapshot-a").combined()
        );
        assert_eq!(base.primary_key().len(), 16);

        // Same-origin Referer pages share the primary key; different origin or Origin header isolate.
        let mut r_page1 = RequestHeader::build("GET", b"/assets/app.js", None).unwrap();
        r_page1
            .insert_header("Referer", "https://static.example/a?x=1")
            .unwrap();
        let mut r_page2 = RequestHeader::build("GET", b"/assets/app.js", None).unwrap();
        r_page2
            .insert_header("Referer", "https://STATIC.example:443/b?y=2")
            .unwrap();
        assert_eq!(
            key(&r_page1, "https", "static.example", "d").combined(),
            key(&r_page2, "https", "static.example", "d").combined()
        );
        let mut r_other = RequestHeader::build("GET", b"/assets/app.js", None).unwrap();
        r_other
            .insert_header("Referer", "https://other.example/a")
            .unwrap();
        assert_ne!(
            key(&r_page1, "https", "static.example", "d").combined(),
            key(&r_other, "https", "static.example", "d").combined()
        );
        let mut r_origin = r_page1.clone();
        r_origin
            .insert_header("Origin", "https://app.example")
            .unwrap();
        assert_ne!(
            key(&r_page1, "https", "static.example", "d").combined(),
            key(&r_origin, "https", "static.example", "d").combined()
        );
    }

    #[test]
    fn stale_serving_respects_revalidation_and_must_revalidate_directives() {
        let mut req = RequestHeader::build("GET", b"/asset.js", None).unwrap();
        assert!(allows_distributed_request(&req, false));
        assert!(!request_prohibits_stale(&req));

        // Cookies no longer block distributed lookup for shareable objects because
        // Cookie variants are never cached and access policies are version-bound.
        req.insert_header("Cookie", "sid=secret").unwrap();
        assert!(allows_distributed_request(&req, false));

        req.insert_header("Authorization", "Basic abc").unwrap();
        assert!(!allows_distributed_request(&req, false));
        assert!(allows_distributed_request(&req, true));

        let mut reval = RequestHeader::build("GET", b"/asset.js", None).unwrap();
        reval.insert_header("Cache-Control", "max-age=0").unwrap();
        assert!(request_prohibits_stale(&reval));
        assert!(!allows_distributed_request(&reval, false));

        let mut header = ResponseHeader::build(200, None).unwrap();
        header
            .insert_header("Cache-Control", "public, max-age=10, must-revalidate")
            .unwrap();
        let controls = CacheControl::from_resp_headers(&header);
        let now = SystemTime::now();
        let mut meta = CacheMeta::new(now + Duration::from_secs(10), now, 60, 60, header);
        apply_response_age(&mut meta, controls.as_ref(), Duration::ZERO).unwrap();
        assert_eq!(meta.stale_while_revalidate_sec(), 0);
        assert_eq!(meta.stale_if_error_sec(), 0);
    }

    #[test]
    fn ofc_cache_uses_the_shared_budget_and_leaves_legacy_directory_untouched() {
        let state = tempfile::tempdir().unwrap();
        let path = state.path().join("http-cache");
        std::fs::write(&path, b"legacy").unwrap();
        let settings = openflare_ofc::Settings::default();
        let blocks = Arc::new(openflare_ofc::Cache::new(settings, Default::default()));
        let cache = EdgeCache::new(
            blocks,
            Arc::default(),
            LivePolicy::new(crate::runtime::performance::NodePolicy::default()),
        );
        assert!(cache.max_object_bytes > DEFAULT_MAX_OBJECT_MIB * MIB);
        assert_eq!(std::fs::read(path).unwrap(), b"legacy");
    }

    #[test]
    fn enforces_shared_cache_model_vary_allowlist_scopes_and_default_ttls() {
        let policy = CachePolicy {
            stale_on_error: true,
            stale_updating: true,
            static_extensions: vec!["js".into(), "css".into(), "woff2".into(), "png".into(), "zip".into()],
        };
        let static_explicit = RouteCache {
            policy: "static".into(),
            rules: vec![],
            share_scope: CacheShareScope::OriginExplicit,
            public_paths: vec![],
            exclude_paths: vec!["/private/".into()],
            cache_key: None,
        };
        let public_dir_route = RouteCache {
            policy: "static".into(),
            rules: vec![],
            share_scope: CacheShareScope::PublicPaths,
            public_paths: vec!["/assets/".into(), "/fonts".into()],
            exclude_paths: vec!["/assets/secret".into()],
            cache_key: None,
        };
        let protected_route = RouteCache {
            policy: "static".into(),
            rules: vec![],
            share_scope: CacheShareScope::EdgeProtected,
            public_paths: vec![],
            exclude_paths: vec![],
            cache_key: None,
        };
        let route_model = crate::protocol::config::Route::default();
        let blocks = Arc::new(openflare_ofc::Cache::new(
            openflare_ofc::Settings::default(),
            Default::default(),
        ));
        let edge_cache = EdgeCache::new(
            blocks,
            Arc::default(),
            LivePolicy::new(crate::runtime::performance::NodePolicy::default()),
        );

        // Excluded paths override everything.
        let excluded_req = RequestHeader::build("GET", b"/assets/secret/a.js", None).unwrap();
        assert_eq!(
            edge_cache.check_request(
                &excluded_req,
                &route_model,
                &policy,
                &public_dir_route,
                None
            ),
            Err("cache_excluded")
        );
        let encoded_excluded = RequestHeader::build("GET", b"/private%2fa.js", None).unwrap();
        assert_eq!(
            edge_cache.check_request(
                &encoded_excluded,
                &route_model,
                &policy,
                &static_explicit,
                None
            ),
            Err("cache_excluded")
        );

        // Proxy-Authorization and Authorization bypass when not Edge Basic Auth.
        let mut proxy_auth_req = RequestHeader::build("GET", b"/app.js", None).unwrap();
        assert!(edge_cache
            .check_request(
                &proxy_auth_req,
                &route_model,
                &policy,
                &static_explicit,
                None
            )
            .is_ok());
        proxy_auth_req
            .insert_header("Proxy-Authorization", "Basic abc")
            .unwrap();
        assert_eq!(
            edge_cache.check_request(
                &proxy_auth_req,
                &route_model,
                &policy,
                &static_explicit,
                None
            ),
            Err("authorization")
        );
        let mut basic_route = route_model.clone();
        basic_route.basic_auth_enabled = true;
        let mut basic_req = RequestHeader::build("GET", b"/app.js", None).unwrap();
        basic_req
            .insert_header("Authorization", "Basic abc")
            .unwrap();
        assert_eq!(
            edge_cache.check_request(&basic_req, &basic_route, &policy, &static_explicit, None),
            Err("authorization")
        );
        assert!(edge_cache
            .check_request(&basic_req, &basic_route, &policy, &protected_route, None)
            .is_ok());

        let mut unexpected = RequestHeader::build("GET", b"/app.js", None).unwrap();
        unexpected.insert_header("X-Requested-With", "XMLHttpRequest").unwrap();
        assert_eq!(
            edge_cache.check_request(&unexpected, &route_model, &policy, &static_explicit, None),
            Err("unrecognized_request_header")
        );
        let mut download = RequestHeader::build("GET", b"/assets/export.zip", None).unwrap();
        assert!(edge_cache.check_request(&download, &route_model, &policy, &static_explicit, None).is_ok());
        download.insert_header("Cookie", "visitor=a").unwrap();
        assert_eq!(
            edge_cache.check_request(&download, &route_model, &policy, &static_explicit, None),
            Err("sensitive_cookie")
        );
        assert!(edge_cache.check_request(&download, &route_model, &policy, &public_dir_route, None).is_ok());
        // Generic binary and JSON types are accepted only for matching static extensions.
        for (path, mime, allowed) in [
            ("/app.js.map", "application/json", true),
            ("/archive.ZIP", "application/octet-stream", true),
            ("/font.woff", "application/x-font-woff", true),
            ("/font.ttf", "application/font-sfnt", true),
            ("/archive.zip", "text/html", false),
            ("/app.js", "application/octet-stream", false),
        ] {
            let request = RequestHeader::build("GET", path.as_bytes(), None).unwrap();
            let mut response = ResponseHeader::build(200, None).unwrap();
            response.insert_header("Content-Type", mime).unwrap();
            response.insert_header("Cache-Control", "public, max-age=60").unwrap();
            let admission = response_for_request(
                &request, &response, &policy, &static_explicit, false, false, false, None, Duration::ZERO,
            );
            assert_eq!(admission.is_ok(), allowed, "{path} {mime}");
        }

        // Conservative origin_explicit: bare max-age, Expires, or no header are rejected.
        let req = RequestHeader::build("GET", b"/app.js", None).unwrap();
        let mut cookie_req = req.clone();
        cookie_req.insert_header("Cookie", "visitor=a").unwrap();
        let mut js = ResponseHeader::build(200, None).unwrap();
        js.insert_header("Content-Type", "text/javascript; charset=utf-8")
            .unwrap();
        assert_eq!(
            response_for_request(
                &cookie_req,
                &js,
                &policy,
                &static_explicit,
                false,
                false,
                false,
                None,
                Duration::ZERO
            )
            .err(),
            Some("shared_cache_not_declared")
        );
        let mut bare_max_age = js.clone();
        bare_max_age
            .insert_header("Cache-Control", "max-age=3600")
            .unwrap();
        assert_eq!(
            response_for_request(
                &cookie_req,
                &bare_max_age,
                &policy,
                &static_explicit,
                false,
                false,
                false,
                None,
                Duration::ZERO
            )
            .err(),
            Some("shared_cache_not_declared")
        );

        // Explicit public or s-maxage succeeds even when request carries Cookie.
        for cc in ["public, max-age=3600", "s-maxage=3600"] {
            let mut pub_js = js.clone();
            pub_js.insert_header("Cache-Control", cc).unwrap();
            let meta = response_for_request(
                &cookie_req,
                &pub_js,
                &policy,
                &static_explicit,
                false,
                false,
                false,
                None,
                Duration::ZERO,
            )
            .unwrap();
            assert!(meta.fresh_until() > SystemTime::now());
        }
        // Compute eligibility uses the same explicit shared declaration rules.
        for (cc, allowed) in [
            ("public, max-age=60", true),
            ("s-maxage=60", true),
            ("max-age=60", false),
        ] {
            let mut compute_resp = js.clone();
            compute_resp.insert_header("Cache-Control", cc).unwrap();
            assert_eq!(allows_public_response(&compute_resp), allowed, "{cc}");
        }

        // Status 401/403 and WWW-Authenticate report origin_auth_required.
        for status in [401, 403] {
            let mut resp = ResponseHeader::build(status, None).unwrap();
            resp.insert_header("Cache-Control", "public, max-age=60")
                .unwrap();
            assert_eq!(
                response_for_request(
                    &cookie_req,
                    &resp,
                    &policy,
                    &static_explicit,
                    false,
                    false,
                    false,
                    None,
                    Duration::ZERO
                )
                .err(),
                Some("origin_auth_required")
            );
        }

        // MIME mismatch & Vary allowlist rejections.
        let mut pub_js = js.clone();
        pub_js
            .insert_header("Cache-Control", "public, max-age=60")
            .unwrap();
        for (key, value, reason) in [
            ("Content-Type", "application/json", "content_type_mismatch"),
            ("Content-Type", "text/html", "content_type_mismatch"),
            ("Set-Cookie", "test=1", "set_cookie"),
            ("Cache-Control", "private", "private"),
            ("Cache-Control", "no-store", "response_no_store"),
            ("Vary", "*", "vary_all"),
            ("Vary", "Cookie", "vary_cookie"),
            ("Vary", "X-Real-IP", "vary_client_ip"),
            ("Vary", "X-Forwarded-For", "vary_client_ip"),
            ("Vary", "User-Agent", "vary_unsupported"),
            ("Vary", "X-Custom", "vary_unsupported"),
        ] {
            let mut restricted = pub_js.clone();
            restricted.insert_header(key, value).unwrap();
            assert_eq!(
                response_for_request(
                    &cookie_req,
                    &restricted,
                    &policy,
                    &public_dir_route,
                    false,
                    false,
                    false,
                    None,
                    Duration::ZERO
                )
                .err(),
                Some(reason),
                "{key}: {value}"
            );
        }

        // Public paths apply category default TTLs without Cache-Control.
        let now = SystemTime::now();
        let plain_req = RequestHeader::build("GET", b"/assets/app.js", None).unwrap();
        let plain_meta = response_for_request(
            &plain_req,
            &js,
            &policy,
            &public_dir_route,
            false,
            false,
            false,
            None,
            Duration::ZERO,
        )
        .unwrap();
        let plain_ttl = plain_meta.fresh_until().duration_since(now).unwrap();
        assert!(plain_ttl >= Duration::from_secs(7100) && plain_ttl <= Duration::from_secs(7205));

        let font_req = RequestHeader::build("GET", b"/fonts/inter.woff2", None).unwrap();
        let mut font_resp = ResponseHeader::build(200, None).unwrap();
        font_resp.insert_header("Content-Type", "font/woff2").unwrap();
        let font_meta = response_for_request(
            &font_req,
            &font_resp,
            &policy,
            &public_dir_route,
            false,
            false,
            false,
            None,
            Duration::ZERO,
        )
        .unwrap();
        let font_ttl = font_meta.fresh_until().duration_since(now).unwrap();
        assert!(font_ttl >= Duration::from_secs(86300) && font_ttl <= Duration::from_secs(86405));

        let hashed_req =
            RequestHeader::build("GET", b"/assets/app-a1b2c3d4.js", None).unwrap();
        let hashed_meta = response_for_request(
            &hashed_req,
            &js,
            &policy,
            &public_dir_route,
            false,
            false,
            false,
            None,
            Duration::ZERO,
        )
        .unwrap();
        let hashed_ttl = hashed_meta.fresh_until().duration_since(now).unwrap();
        assert!(
            hashed_ttl >= Duration::from_secs(7 * 86400 - 100)
                && hashed_ttl <= Duration::from_secs(7 * 86400 + 5)
        );

        // Edge-protected scope disables stale serving completely.
        let protected_meta = response_for_request(
            &req,
            &pub_js,
            &policy,
            &protected_route,
            false,
            false,
            false,
            None,
            Duration::ZERO,
        )
        .unwrap();
        assert_eq!(protected_meta.stale_while_revalidate_sec(), 0);
        assert_eq!(protected_meta.stale_if_error_sec(), 0);

        // Passing Basic Auth neither grants shared storage nor partitions business sessions.
        let mut session = basic_req.clone();
        session.insert_header("Cookie", "visitor=a").unwrap();
        assert_eq!(
            edge_cache.check_request(&session, &basic_route, &policy, &protected_route, None),
            Err("sensitive_cookie")
        );
        assert_eq!(
            response_for_request(
                &basic_req, &js, &policy, &protected_route, true, false, false, None, Duration::ZERO,
            ).err(),
            Some("shared_cache_not_declared")
        );
        let protected_basic_meta = response_for_request(
            &basic_req,
            &pub_js,
            &policy,
            &protected_route,
            true,
            false,
            false,
            None,
            Duration::ZERO,
        )
        .unwrap();
        assert!(protected_basic_meta.fresh_until() > SystemTime::now());
        assert_eq!(protected_basic_meta.stale_while_revalidate_sec(), 0);
        assert_eq!(protected_basic_meta.stale_if_error_sec(), 0);

        // Revalidation response carrying Set-Cookie turns uncacheable.
        let mut reval_set_cookie = ResponseHeader::build(304, None).unwrap();
        reval_set_cookie
            .insert_header("Set-Cookie", "sid=new")
            .unwrap();
        assert_eq!(response_rejection(&reval_set_cookie, &[]), Some("set_cookie"));
        assert!(response_for_request(
            &req,
            &pub_js,
            &policy,
            &public_dir_route,
            false,
            false,
            false,
            Some(&reval_set_cookie),
            Duration::ZERO
        )
        .is_err());

        // Vary incorporates route.custom_headers overrides over client-supplied headers.
        let mut vary_resp = ResponseHeader::build(200, None).unwrap();
        vary_resp.insert_header("Vary", "Accept-Language").unwrap();
        let meta = CacheMeta::new(
            SystemTime::now() + Duration::from_secs(60),
            SystemTime::now(),
            0,
            0,
            vary_resp,
        );
        let mut r1 = RequestHeader::build("GET", b"/x", None).unwrap();
        r1.insert_header("Accept-Language", "en").unwrap();
        let mut r2 = RequestHeader::build("GET", b"/x", None).unwrap();
        r2.insert_header("Accept-Language", "zh").unwrap();
        assert_ne!(variance(&meta, &r1, &[]), variance(&meta, &r2, &[]));
        let custom = [CustomHeader {
            key: "accept-language".into(),
            value: "fr".into(),
        }];
        assert_eq!(variance(&meta, &r1, &custom), variance(&meta, &r2, &custom));
    }

    #[test]
    fn allows_range_requests_rejects_traversal_and_computes_rfc9111_invalidation_targets() {
        let policy = CachePolicy {
            stale_on_error: false,
            stale_updating: false,
            static_extensions: vec!["bin".into()],
        };
        let route = RouteCache {
            policy: "path_prefix".into(),
            rules: vec!["/assets".into()],
            share_scope: CacheShareScope::OriginExplicit,
            public_paths: vec![],
            exclude_paths: vec![],
            cache_key: None,
        };
        let route_model = crate::protocol::config::Route::default();
        let blocks = Arc::new(openflare_ofc::Cache::new(
            openflare_ofc::Settings::default(),
            Default::default(),
        ));
        let edge_cache = EdgeCache::new(
            blocks,
            Arc::default(),
            LivePolicy::new(crate::runtime::performance::NodePolicy::default()),
        );

        let mut range_req = RequestHeader::build("GET", b"/assets/video.bin", None).unwrap();
        range_req
            .insert_header("Range", "bytes=131072-196607")
            .unwrap();
        assert!(edge_cache
            .check_request(&range_req, &route_model, &policy, &route, None)
            .is_ok());
        assert_eq!(first_range_block(&range_req), 2);

        let mut suffix_req = RequestHeader::build("GET", b"/assets/video.bin", None).unwrap();
        suffix_req.insert_header("Range", "bytes=-512").unwrap();
        assert_eq!(first_range_block(&suffix_req), 0);

        let encoded = RequestHeader::build("GET", b"/assets/a%2Fb", None).unwrap();
        let plain = RequestHeader::build("GET", b"/assets/a/b", None).unwrap();
        assert_ne!(
            key(&encoded, "https", "example.com", "r1").combined(),
            key(&plain, "https", "example.com", "r1").combined()
        );

        assert!(!path_matches(&route, &policy.static_extensions, "/assets/../secret"));
        assert!(!path_matches(&route, &policy.static_extensions, "/assets/%2e%2e/secret"));
        assert!(path_matches(&route, &policy.static_extensions, "/assets/app.js"));

        // Traversal is rejected across all/url/suffix policies too.
        let all_policy = RouteCache {
            policy: "all".into(),
            rules: vec![],
            share_scope: CacheShareScope::OriginExplicit,
            public_paths: vec![],
            exclude_paths: vec!["/private/".into()],
            cache_key: None,
        };
        assert!(!path_matches(&all_policy, &policy.static_extensions, "/a/../private/x"));
        assert!(is_excluded(&all_policy, "//private/x"));
        assert!(is_excluded(&all_policy, "/a/../private/x"));
        assert!(is_excluded(&all_policy, "/a/%2e%2e/private/x"));
        assert!(is_excluded(&all_policy, "/\\private/x"));

        // Non-static edge_protected routes MUST still require explicit shared Cache-Control.
        let protected_all = RouteCache {
            policy: "all".into(),
            rules: vec![],
            share_scope: CacheShareScope::EdgeProtected,
            public_paths: vec![],
            exclude_paths: vec![],
            cache_key: None,
        };
        let html_req = RequestHeader::build("GET", b"/dashboard", None).unwrap();
        let mut html_resp = ResponseHeader::build(200, None).unwrap();
        html_resp.insert_header("Content-Type", "text/html").unwrap();
        html_resp
            .insert_header("Cache-Control", "max-age=60")
            .unwrap();
        assert_eq!(
            response_for_request(
                &html_req,
                &html_resp,
                &policy,
                &protected_all,
                false,
                false,
                false,
                None,
                Duration::ZERO
            )
            .err(),
            Some("shared_cache_not_declared")
        );

        // Standard Client Hints, W3C tracing, and CDN metadata headers remain eligible;
        // custom credential headers remain rejected.
        let mut browser_req = RequestHeader::build("GET", b"/app.js", None).unwrap();
        browser_req
            .insert_header("sec-ch-ua-full-version-list", "\"Chromium\";v=\"130\"")
            .unwrap();
        browser_req
            .insert_header("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
            .unwrap();
        browser_req
            .insert_header("cf-connecting-ip", "203.0.113.10")
            .unwrap();
        browser_req
            .insert_header("x-forwarded-host", "cdn.example.com")
            .unwrap();
        assert!(public_request_headers(&browser_req, &[], false, &[]));
        let mut cred_req = browser_req.clone();
        cred_req.insert_header("x-api-key", "secret").unwrap();
        assert!(!public_request_headers(&cred_req, &[], false, &[]));

        // strip_cookie_upstream is enabled only for explicit public_paths matches.
        let pub_path_route = RouteCache {
            policy: "static".into(),
            rules: vec![],
            share_scope: CacheShareScope::PublicPaths,
            public_paths: vec!["/assets/".into()],
            exclude_paths: vec![],
            cache_key: None,
        };
        assert!(is_explicit_public_path(&pub_path_route, "/assets/app.js"));
        assert!(!is_explicit_public_path(&pub_path_route, "/other/app.js"));
        assert!(!is_explicit_public_path(&all_policy, "/assets/app.js"));

        // site_auth cookie alone does not trigger sensitive_cookie, and content-hash covers _ and pure hex.
        let mut site_auth_route = route_model.clone();
        site_auth_route.site_auth_ttl_hours = 24;
        let mut site_auth_req = RequestHeader::build("GET", b"/assets/a1b2c3d4e5f6.js", None).unwrap();
        site_auth_req
            .insert_header("Cookie", "__Host-openflare_site_auth=token123")
            .unwrap();
        assert!(!has_origin_cookie(&site_auth_req, &site_auth_route));
        assert!(is_content_hashed_path("/assets/a1b2c3d4e5f6.js"));
        assert!(is_content_hashed_path("/assets/chunk_a1b2c3d4.js"));
        assert!(!is_content_hashed_path("/assets/app.js"));

        // 401/403 responses trigger rejection for invalidation.
        let mut forbidden = ResponseHeader::build(403, None).unwrap();
        forbidden
            .insert_header("Cache-Control", "public, max-age=60")
            .unwrap();
        assert_eq!(
            response_for_request(
                &html_req,
                &forbidden,
                &policy,
                &pub_path_route,
                false,
                false,
                false,
                None,
                Duration::ZERO
            )
            .err(),
            Some("origin_auth_required")
        );

        let mut post = RequestHeader::build("POST", b"/items?page=1", None).unwrap();
        post.insert_header("Host", "api.example.com").unwrap();
        let mut resp = ResponseHeader::build(201, None).unwrap();
        resp.insert_header("Location", "https://api.example.com/items/42?v=1#frag")
            .unwrap();
        resp.insert_header("Content-Location", "/items/summary").unwrap();
        resp.append_header("Location", "https://other.example.net/items/99")
            .unwrap();
        resp.append_header("Content-Location", "/items?page=1")
            .unwrap();
        assert_eq!(
            invalidation_targets(&post, &resp, "api.example.com"),
            vec![b"/items/42?v=1".to_vec(), b"/items/summary".to_vec()]
        );
    }

    #[test]
    fn normalizes_flexible_cache_key_strips_verified_signature_and_allows_extra_vary() {
        let signed = RouteSignedURLConfig {
            enabled: true,
            secret: "0123456789abcdef0123456789abcdef".into(),
            paths: vec!["/dl/".into()],
            sign_param: "sign".into(),
            expires_param: "expires".into(),
            bind_client_ip: false,
            clock_skew_sec: 0,
        };
        let r1 = RequestHeader::build("GET", b"/dl/a.js?expires=100&sign=aaa&utm_source=x&v=2", None).unwrap();
        let r2 = RequestHeader::build("GET", b"/dl/a.js?expires=200&sign=bbb&utm_medium=y&v=2", None).unwrap();

        let ignore_list = RouteCache {
            policy: "static".into(),
            rules: vec![],
            share_scope: CacheShareScope::EdgeProtected,
            public_paths: vec![],
            exclude_paths: vec![],
            cache_key: Some(crate::protocol::config::RouteCacheKeyConfig {
                query_mode: CacheQueryMode::IgnoreList,
                query_params: vec!["utm_*".into()],
                extra_vary_headers: vec!["x-device-class".into()],
            }),
        };
        assert_ne!(
            key_for_target(&r1, "https", "example.com", "d1", true, b"/dl/a.js").combined(),
            key_for_target(&r1, "https", "example.com", "d1", false, b"/dl/a.js").combined()
        );
        // Only strip sign/expires when verified.
        assert_eq!(
            key_for_route(&r1, "https", "example.com", "d1", Some(&ignore_list), Some(&signed), true).combined(),
            key_for_route(&r2, "https", "example.com", "d1", Some(&ignore_list), Some(&signed), true).combined()
        );
        assert_ne!(
            key_for_route(&r1, "https", "example.com", "d1", Some(&ignore_list), Some(&signed), false).combined(),
            key_for_route(&r2, "https", "example.com", "d1", Some(&ignore_list), Some(&signed), false).combined()
        );

        let ignore_all = RouteCache {
            cache_key: Some(crate::protocol::config::RouteCacheKeyConfig {
                query_mode: CacheQueryMode::IgnoreAll,
                query_params: vec![],
                extra_vary_headers: vec![],
            }),
            ..ignore_list.clone()
        };
        assert_eq!(
            normalized_cache_target(&r1, Some(&ignore_all), Some(&signed), true),
            b"/dl/a.js".to_vec()
        );

        let include_list = RouteCache {
            cache_key: Some(crate::protocol::config::RouteCacheKeyConfig {
                query_mode: CacheQueryMode::IncludeList,
                query_params: vec!["v".into()],
                extra_vary_headers: vec![],
            }),
            ..ignore_list.clone()
        };
        assert_eq!(
            normalized_cache_target(&r1, Some(&include_list), Some(&signed), true),
            b"/dl/a.js?v=2".to_vec()
        );

        // Configured extra Vary header passes both request and response checks;
        // forbidden headers remain rejected even if listed.
        let mut req_extra = RequestHeader::build("GET", b"/dl/a.js", None).unwrap();
        req_extra.insert_header("x-device-class", "mobile").unwrap();
        assert!(public_request_headers(&req_extra, &[], false, &["x-device-class".into()]));

        let mut resp_extra = ResponseHeader::build(200, None).unwrap();
        resp_extra.insert_header("Vary", "X-Device-Class").unwrap();
        assert_eq!(vary_rejection(&resp_extra, &[]), Some("vary_unsupported"));
        assert_eq!(vary_rejection(&resp_extra, &["x-device-class".into()]), None);

        let mut resp_cookie = ResponseHeader::build(200, None).unwrap();
        resp_cookie.insert_header("Vary", "Cookie").unwrap();
        assert_eq!(vary_rejection(&resp_cookie, &["cookie".into()]), Some("vary_cookie"));

        // Normalized target & resource_id match across verified signed URLs and ignored query params.
        let t1 = normalized_cache_target(&r1, Some(&ignore_list), Some(&signed), true);
        let t2 = normalized_cache_target(&r2, Some(&ignore_list), Some(&signed), true);
        assert_eq!(t1, b"/dl/a.js?v=2".to_vec());
        assert_eq!(t1, t2);
        let route = Route {
            cache: Some(ignore_list.clone()),
            signed_url: Some(signed.clone()),
            ..Default::default()
        };
        assert_eq!(invalidation_target(&route, b"/dl/a.js?%73ign=x&expires=20&v=2&utm_id=y"), t1);
        assert_eq!(invalidation_target(&route, b"/a.js?sign=x&utm_id=y"), b"/a.js?sign=x");
        assert_eq!(
            resource_id_for_target(7, "example.com", &t1),
            resource_id_for_target(7, "example.com", &t2)
        );

        // Distributed cache permits safe configured extra Vary headers while rejecting forbidden ones.
        assert!(response_allows_distributed(&resp_extra));
        assert!(!response_allows_distributed(&resp_cookie));
        for forbidden in ["*", "X-Forwarded-For", "User-Agent", "Authorization"] {
            let mut resp = ResponseHeader::build(200, None).unwrap();
            resp.insert_header("Vary", forbidden).unwrap();
            assert!(!response_allows_distributed(&resp), "Vary: {forbidden}");
        }
        let mut resp_sc = ResponseHeader::build(200, None).unwrap();
        resp_sc.insert_header("Set-Cookie", "sid=1").unwrap();
        assert!(!response_allows_distributed(&resp_sc));

        // Overlapping public_paths and signed_url must neither bypass cookie checks nor allow default TTL.
        let blocks = Arc::new(openflare_ofc::Cache::new(
            openflare_ofc::Settings::default(),
            Default::default(),
        ));
        let edge_cache = EdgeCache::new(
            blocks,
            Arc::default(),
            LivePolicy::new(crate::runtime::performance::NodePolicy::default()),
        );
        let overlap_cache = RouteCache {
            policy: "static".into(),
            rules: vec![],
            share_scope: CacheShareScope::PublicPaths,
            public_paths: vec!["/dl/".into()],
            exclude_paths: vec![],
            cache_key: None,
        };
        let overlap_route = Route {
            cache: Some(overlap_cache.clone()),
            signed_url: Some(signed.clone()),
            ..Default::default()
        };
        let policy = CachePolicy {
            stale_on_error: true,
            stale_updating: true,
            static_extensions: vec!["js".into(), "zip".into()],
        };
        let mut cookie_signed = RequestHeader::build("GET", b"/dl/a.js", None).unwrap();
        cookie_signed.insert_header("Cookie", "sid=user-1").unwrap();
        assert_eq!(
            edge_cache.check_request(&cookie_signed, &overlap_route, &policy, &overlap_cache, None),
            Err("sensitive_cookie")
        );
        let mut bare_max_age = ResponseHeader::build(200, None).unwrap();
        bare_max_age.insert_header("Content-Type", "application/javascript").unwrap();
        bare_max_age.insert_header("Cache-Control", "max-age=60").unwrap();
        assert_eq!(
            response_for_request(
                &r1, &bare_max_age, &policy, &overlap_cache, false, true, false, None, Duration::ZERO,
            )
            .err(),
            Some("shared_cache_not_declared")
        );
        let mut pub_js = ResponseHeader::build(200, None).unwrap();
        pub_js.insert_header("Content-Type", "application/javascript").unwrap();
        pub_js.insert_header("Cache-Control", "public, max-age=60").unwrap();
        assert!(response_for_request(
            &r1, &pub_js, &policy, &overlap_cache, false, true, false, None, Duration::ZERO,
        )
        .is_ok());

        // Unrecognized headers report their dedicated reason rather than origin_auth_required.
        for header_name in ["X-Requested-With", "Sentry-Trace"] {
            let mut req = RequestHeader::build("GET", b"/dl/a.js", None).unwrap();
            req.insert_header(header_name, "1").unwrap();
            assert_eq!(
                edge_cache.check_request(&req, &overlap_route, &policy, &overlap_cache, None),
                Err("unrecognized_request_header"),
                "{header_name}"
            );
        }

        // Every built-in static extension from DefaultStaticCacheExtensions has MIME mappings.
        for ext in [
            "css", "js", "mjs", "map", "ico", "cur", "gif", "jpg", "jpeg", "png", "webp", "avif",
            "svg", "svgz", "ttf", "otf", "woff", "woff2", "eot", "mp3", "mp4", "webm", "ogg",
            "flac", "wasm", "pdf", "zip", "7z", "gz", "tar",
        ] {
            assert!(
                !static_types(&format!("/asset.{ext}")).is_empty(),
                "missing MIME mapping for .{ext}"
            );
        }
    }
}
