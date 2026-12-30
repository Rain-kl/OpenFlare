mod ofc;

use crate::config::MatchedRoute;
use crate::protocol::config::{CachePolicy, CustomHeader, RouteCache};
use crate::runtime::performance::{Cache, LivePolicy};
use http::header;
pub(crate) use ofc::HTTP_CACHE_SERVICE;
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

    pub(super) fn bind_request(
        &self,
        key: &mut CacheKey,
        route: u64,
        host: &str,
        request: &RequestHeader,
        max_object_bytes: usize,
        distributed_allowed: bool,
    ) {
        self.storage.bind_request(
            key,
            route,
            resource_id(route, host, request),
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
        invalidate_variants: bool,
    ) {
        let route = matched.route();
        let Some(cache) = route.cache.as_ref().filter(|_| !route.is_pages()) else {
            return;
        };
        let request = session.req_header();
        let wrote = !request.method.is_safe()
            && (response.status.is_success() || response.status.is_redirection());
        let invalidate_current = invalidate_variants
            || (session.cache.enabled()
                && session.cache.maybe_cache_meta().is_some()
                && response_rejection(response).is_some());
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
        notify(
            raw_request_target(request),
            invalidate_current || cacheable(request.uri.path()),
        );
        if wrote {
            for target in invalidation_targets(request, response, host) {
                let path = std::str::from_utf8(&target)
                    .ok()
                    .map(|s| s.split('?').next().unwrap_or(s));
                notify(&target, path.is_some_and(cacheable));
            }
        }
    }

    pub(super) fn enable(
        &self,
        session: &mut Session,
        policy: &CachePolicy,
        route: &RouteCache,
        tuning: Option<&Cache>,
        standard_headers: Option<&[CustomHeader]>,
    ) -> std::result::Result<StaticFetch, &'static str> {
        self.check_request(session.req_header(), policy, route, tuning)?;
        let mut fetch = StaticFetch::Off;
        if let Some(headers) = standard_headers {
            let req = session.req_header();
            if !public_request(req, headers) {
                return Err("bypass");
            }
            if !static_types(req.uri.path()).is_empty() {
                fetch = StaticFetch::Anonymous;
            } else if req.headers.contains_key(header::COOKIE) {
                return Err("bypass");
            }
            if !session.as_downstream_mut().is_body_empty() {
                return Err("bypass");
            }
        }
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
        Ok(fetch)
    }

    fn check_request(
        &self,
        req: &RequestHeader,
        policy: &CachePolicy,
        route: &RouteCache,
        tuning: Option<&Cache>,
    ) -> std::result::Result<(), &'static str> {
        if self.max_object_bytes == 0 || tuning.is_some_and(|t| !t.cache_enabled) {
            return Err("node_disabled");
        }
        if req.method != http::Method::GET {
            return Err("method");
        }
        if req.headers.contains_key("authorization")
            || req.headers.contains_key("proxy-authorization")
        {
            return Err("authorization");
        }
        if req.headers.contains_key("upgrade") {
            return Err("upgrade");
        }
        if CacheControl::from_req_headers(req).is_some_and(|control| control.no_store()) {
            return Err("request_no_store");
        }
        if !path_matches(route, &policy.static_extensions, req.uri.path()) {
            return Err("path_mismatch");
        }
        Ok(())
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
    if !controls.public()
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

pub(super) fn allows_distributed_request(request: &RequestHeader) -> bool {
    group_request(request) && !request_prohibits_stale(request)
}

pub(super) fn request_prohibits_stale(request: &RequestHeader) -> bool {
    request_requires_revalidation_static(request)
        || CacheControl::from_req_headers(request).is_some_and(|control| control.no_store())
}

pub(super) fn varies_on(response: &ResponseHeader, name: &str) -> bool {
    response.headers.get_all(header::VARY).iter().any(|value| {
        value.to_str().map_or(true, |value| {
            value
                .split(',')
                .any(|field| field.trim().eq_ignore_ascii_case(name))
        })
    })
}

// The proxy sets these after lookup, so the incoming header values cannot
// identify the IP variant seen by the origin.
pub(super) fn varies_on_client_ip(response: &ResponseHeader) -> bool {
    varies_on(response, "x-real-ip") || varies_on(response, "x-forwarded-for")
}

fn response_rejection(response: &ResponseHeader) -> Option<&'static str> {
    if response.headers.contains_key(header::SET_COOKIE) {
        return Some("set_cookie");
    }
    if varies_on(response, "*") {
        return Some("vary_all");
    }
    let control = CacheControl::from_resp_headers(response)?;
    if control.has_key("private") {
        return Some("private");
    }
    control.has_key("no-store").then_some("response_no_store")
}

pub(super) fn response_allows_distributed(response: &ResponseHeader) -> bool {
    response_rejection(response).is_none()
        && !CacheControl::from_resp_headers(response)
            .is_some_and(|control| control.has_key("no-cache"))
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

fn has_dot_dot_segment(path: &str) -> bool {
    let contains_traversal = |candidate: &str| {
        candidate.contains('\\')
            || candidate
                .split('/')
                .any(|segment| segment == ".." || segment == ".")
    };
    if contains_traversal(path) {
        return true;
    }
    let decoded = crate::policy::percent_decode(path);
    decoded != path && contains_traversal(&decoded)
}

fn path_matches(route: &RouteCache, static_extensions: &[String], path: &str) -> bool {
    match route.policy.as_str() {
        "all" | "url" => true,
        "path_exact" => !has_dot_dot_segment(path) && route.rules.iter().any(|rule| path == rule),
        "path_prefix" => {
            !has_dot_dot_segment(path) && route.rules.iter().any(|rule| path.starts_with(rule))
        }
        "suffix" => suffix_matches(path, &route.rules),
        _ => suffix_matches(path, static_extensions) && !has_dot_dot_segment(path),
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

pub(super) fn key(
    request: &RequestHeader,
    scheme: &str,
    host: &str,
    digest: &str,
    standard: bool,
) -> CacheKey {
    let target = raw_request_target(request);
    let mut raw = Vec::with_capacity(digest.len() + scheme.len() + host.len() + target.len() + 3);
    raw.extend_from_slice(digest.as_bytes());
    raw.push(b'|');
    raw.extend_from_slice(scheme.as_bytes());
    raw.push(b'|');
    raw.extend_from_slice(host.as_bytes());
    raw.push(b'|');
    raw.extend_from_slice(target);
    if standard {
        // Unknown or repeated Referer values retain their exact partitions.
        let source = referer_origin(request)
            .map(String::into_bytes)
            .unwrap_or_else(|| vary_values(request, "referer"));
        for values in [source, vary_values(request, "origin")] {
            raw.extend_from_slice(&values);
            raw.extend_from_slice(&(values.len() as u64).to_be_bytes());
        }
    }
    // Keep URL/query out of storage logs while omitting per-node capacity bounds so
    // heterogeneous edge peers compute identical keys and enforce size caps on admission.
    CacheKey::new(hash_key(raw), "")
}

fn resource_id(route: u64, host: &str, request: &RequestHeader) -> ofc::ResourceId {
    resource_id_for_target(route, host, raw_request_target(request))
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

#[derive(Debug, Default, Clone, Copy, PartialEq, Eq)]
pub(super) enum StaticFetch {
    #[default]
    Off,
    Anonymous,
    Session,
}

// A nonstandard header may carry credentials even when Authorization is absent.
// Such requests must neither read nor populate the public representation.
fn public_request(req: &RequestHeader, custom: &[CustomHeader]) -> bool {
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
        matches!(
            name.as_str(),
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
                | "sec-ch-ua-mobile"
                | "x-forwarded-for"
                | "x-forwarded-proto"
                | "x-real-ip"
        )
    })
}

fn static_types(path: &str) -> &'static [&'static str] {
    let Some((_, ext)) = path.rsplit_once('.') else {
        return &[];
    };
    match ext.to_ascii_lowercase().as_str() {
        "js" | "mjs" => &[
            "text/javascript",
            "application/javascript",
            "application/x-javascript",
        ],
        "css" => &["text/css"],
        "woff" => &["font/woff", "application/font-woff"],
        "woff2" => &["font/woff2"],
        "otf" => &["font/otf"],
        "eot" => &["application/vnd.ms-fontobject"],
        "ttf" => &["font/ttf"],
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

fn media_type(response: &ResponseHeader) -> &str {
    response
        .headers
        .get(header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .and_then(|v| v.split(';').next())
        .unwrap_or_default()
        .trim()
}

fn static_media(path: &str, media: &str) -> bool {
    static_types(path)
        .iter()
        .any(|expected| media.eq_ignore_ascii_case(expected))
}

pub(super) fn needs_session(path: &str, response: &ResponseHeader) -> bool {
    !response.status.is_informational()
        && response.status != http::StatusCode::NOT_MODIFIED
        && (response.status != http::StatusCode::OK
            || response_rejection(response).is_some()
            || varies_on(response, "cookie")
            || !static_media(path, media_type(response)))
}

pub(super) fn response_for_request(
    req: &RequestHeader,
    response: &ResponseHeader,
    policy: &CachePolicy,
    fetch: StaticFetch,
    compute: bool,
    validation: Option<&ResponseHeader>,
    response_delay: Duration,
) -> std::result::Result<CacheMeta, &'static str> {
    if let Some(reason) =
        response_rejection(response).or_else(|| validation.and_then(response_rejection))
    {
        return Err(reason);
    }
    if response.status == http::StatusCode::PARTIAL_CONTENT
        || response.headers.contains_key(header::CONTENT_RANGE)
    {
        return Err("partial_response");
    }
    if !matches!(
        response.status.as_u16(),
        200 | 203 | 204 | 300 | 301 | 302 | 303 | 307 | 308 | 404 | 405 | 410 | 414 | 501
    ) {
        return Err("response_status");
    }
    if compute && !allows_public_response(response) {
        return Err("compute_policy");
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
    let path = req.uri.path();
    let media = media_type(&response);
    let cookie = req.headers.contains_key(header::COOKIE);
    if fetch != StaticFetch::Off {
        if response.status != http::StatusCode::OK {
            return Err("response_status");
        }
        if !static_media(path, media) {
            return Err("response_policy");
        }
    }
    // A response obtained with the original cookie must never become the
    // public variant, even if the second response omits the original Vary.
    if fetch == StaticFetch::Session && !varies_on(&response, "cookie") {
        return Err("response_policy");
    }
    let static_response = suffix_matches(path, &policy.static_extensions)
        && !media.eq_ignore_ascii_case("text/html")
        && !media.eq_ignore_ascii_case("application/xhtml+xml")
        && (!cookie || fetch != StaticFetch::Off);
    let zero_max_age = controls.as_ref().is_some_and(|control| {
        let s_maxage = control.s_maxage().ok().flatten();
        s_maxage == Some(0) || (s_maxage.is_none() && control.max_age().ok().flatten() == Some(0))
    });
    let defaults = CacheMetaDefaults::new(
        if static_response {
            static_ttl
        } else {
            |_| None
        },
        if !compute && !zero_max_age && policy.stale_updating {
            60
        } else {
            0
        },
        if !compute && !zero_max_age && policy.stale_on_error {
            60
        } else {
            0
        },
    );
    let result = filters::resp_cacheable(
        controls.as_ref(),
        response,
        req.headers.contains_key("authorization"),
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

fn static_ttl(status: http::StatusCode) -> Option<Duration> {
    let seconds = match status.as_u16() {
        200 | 301 => 7200,
        404 | 410 => 30,
        _ => return None,
    };
    Some(Duration::from_secs(seconds))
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
        let base = key(&request, "https", "one.example", "snapshot-a", true);
        for changed in [
            key(&request, "http", "one.example", "snapshot-a", true),
            key(&request, "https", "two.example", "snapshot-a", true),
            key(&other, "https", "one.example", "snapshot-a", true),
            key(&request, "https", "one.example", "snapshot-b", true),
        ] {
            assert_ne!(base.combined(), changed.combined());
        }
        assert_eq!(
            base.combined(),
            key(&request, "https", "one.example", "snapshot-a", true).combined()
        );
        assert_eq!(base.primary_key().len(), 16);
    }

    #[test]
    fn stale_serving_respects_revalidation_and_must_revalidate_directives() {
        let mut req = RequestHeader::build("GET", b"/asset.js", None).unwrap();
        assert!(allows_distributed_request(&req));
        assert!(!request_prohibits_stale(&req));

        req.insert_header("Cookie", "sid=secret").unwrap();
        assert!(!allows_distributed_request(&req));

        let mut reval = RequestHeader::build("GET", b"/asset.js", None).unwrap();
        reval.insert_header("Cache-Control", "max-age=0").unwrap();
        assert!(request_prohibits_stale(&reval));
        assert!(!allows_distributed_request(&reval));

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
    fn enforces_status_whitelist_zero_max_age_cookie_and_custom_header_vary() {
        let policy = CachePolicy {
            stale_on_error: true,
            stale_updating: true,
            static_extensions: vec!["js".into(), "css".into()],
        };
        let route = RouteCache {
            policy: "all".into(),
            rules: vec![],
        };
        let blocks = Arc::new(openflare_ofc::Cache::new(
            openflare_ofc::Settings::default(),
            Default::default(),
        ));
        let edge_cache = EdgeCache::new(
            blocks,
            Arc::default(),
            LivePolicy::new(crate::runtime::performance::NodePolicy::default()),
        );

        let mut proxy_auth_req = RequestHeader::build("GET", b"/app.js", None).unwrap();
        assert!(edge_cache
            .check_request(&proxy_auth_req, &policy, &route, None)
            .is_ok());
        proxy_auth_req
            .insert_header("Proxy-Authorization", "Basic abc")
            .unwrap();
        assert_eq!(
            edge_cache.check_request(&proxy_auth_req, &policy, &route, None),
            Err("authorization")
        );

        let req = RequestHeader::build("GET", b"/app.js", None).unwrap();
        let mut cookie_req = req.clone();
        cookie_req.insert_header("Cookie", "visitor=a").unwrap();
        let check = |resp: &ResponseHeader, fetch| {
            response_for_request(
                &cookie_req,
                resp,
                &policy,
                fetch,
                false,
                None,
                Duration::ZERO,
            )
        };
        for status in [401, 403, 429, 500, 502, 503] {
            let mut resp = ResponseHeader::build(status, None).unwrap();
            resp.insert_header("Cache-Control", "public, max-age=60")
                .unwrap();
            assert_eq!(
                check(&resp, StaticFetch::Anonymous).err(),
                Some("response_status")
            );
        }

        let mut js = ResponseHeader::build(200, None).unwrap();
        js.insert_header("Content-Type", "text/javascript; charset=utf-8")
            .unwrap();
        js.insert_header("Vary", "Accept-Encoding").unwrap();
        let meta = check(&js, StaticFetch::Anonymous).unwrap();
        assert!(meta.fresh_until() > SystemTime::now());
        assert!(varies_on(meta.response_header(), "accept-encoding"));
        assert_eq!(
            variance(&meta, &cookie_req, &[]),
            variance(&meta, &req, &[])
        );
        assert!(check(&js, StaticFetch::Off).is_err());
        assert!(check(&js, StaticFetch::Session).is_err());
        let mut varied = js.clone();
        varied.append_header("Vary", "Cookie").unwrap();
        let meta = check(&varied, StaticFetch::Session).unwrap();
        assert_ne!(
            variance(&meta, &cookie_req, &[]),
            variance(&meta, &req, &[])
        );
        for (key, value, reason) in [
            ("Content-Type", "application/json", "response_policy"),
            ("Content-Type", "text/html", "response_policy"),
            ("Set-Cookie", "test=1", "set_cookie"),
            ("Cache-Control", "private", "private"),
            ("Cache-Control", "no-store", "response_no_store"),
            ("Vary", "*", "vary_all"),
        ] {
            let mut restricted = js.clone();
            restricted.insert_header(key, value).unwrap();
            assert_eq!(
                check(&restricted, StaticFetch::Anonymous).err(),
                Some(reason)
            );
        }
        js.insert_header("Cache-Control", "public, max-age=60")
            .unwrap();
        assert!(check(&js, StaticFetch::Session).is_err());
        assert!(!varies_on(
            check(&js, StaticFetch::Anonymous)
                .unwrap()
                .response_header(),
            "cookie"
        ));
        js.insert_header("Cache-Control", "public, max-age=0")
            .unwrap();
        let meta = check(&js, StaticFetch::Anonymous).unwrap();
        assert_eq!(meta.stale_while_revalidate_sec(), 0);
        assert_eq!(meta.stale_if_error_sec(), 0);

        // Revalidation response carrying Set-Cookie / private / no-store / Vary: * turns uncacheable.
        let mut reval_set_cookie = ResponseHeader::build(304, None).unwrap();
        reval_set_cookie
            .insert_header("Set-Cookie", "sid=new")
            .unwrap();
        assert_eq!(response_rejection(&reval_set_cookie), Some("set_cookie"));
        let mut ok_public = js.clone();
        ok_public
            .insert_header("Cache-Control", "public, max-age=60")
            .unwrap();
        assert!(response_for_request(
            &req,
            &ok_public,
            &policy,
            StaticFetch::Anonymous,
            false,
            Some(&reval_set_cookie),
            Duration::ZERO
        )
        .is_err());

        // Vary incorporates route.custom_headers overrides over client-supplied headers.
        let mut vary_resp = ResponseHeader::build(200, None).unwrap();
        vary_resp.insert_header("Vary", "X-Env").unwrap();
        let meta = CacheMeta::new(
            SystemTime::now() + Duration::from_secs(60),
            SystemTime::now(),
            0,
            0,
            vary_resp,
        );
        let mut r1 = RequestHeader::build("GET", b"/x", None).unwrap();
        r1.insert_header("X-Env", "client-a").unwrap();
        let mut r2 = RequestHeader::build("GET", b"/x", None).unwrap();
        r2.insert_header("X-Env", "client-b").unwrap();
        assert_ne!(variance(&meta, &r1, &[]), variance(&meta, &r2, &[]));
        let custom = [CustomHeader {
            key: "x-env".into(),
            value: "edge-prod".into(),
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
        };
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
            .check_request(&range_req, &policy, &route, None)
            .is_ok());
        assert_eq!(first_range_block(&range_req), 2);

        let mut suffix_req = RequestHeader::build("GET", b"/assets/video.bin", None).unwrap();
        suffix_req.insert_header("Range", "bytes=-512").unwrap();
        assert_eq!(first_range_block(&suffix_req), 0);

        let encoded = RequestHeader::build("GET", b"/assets/a%2Fb", None).unwrap();
        let plain = RequestHeader::build("GET", b"/assets/a/b", None).unwrap();
        assert_ne!(
            key(&encoded, "https", "example.com", "r1", true).combined(),
            key(&plain, "https", "example.com", "r1", true).combined()
        );

        assert!(!path_matches(&route, &policy.static_extensions, "/assets/../secret"));
        assert!(!path_matches(&route, &policy.static_extensions, "/assets/%2e%2e/secret"));
        assert!(path_matches(&route, &policy.static_extensions, "/assets/app.js"));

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
}
