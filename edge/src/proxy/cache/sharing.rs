use crate::ofc::peer::http_cache;
use anyhow::{ensure, Context, Result};
use http::header;
use pingora::cache::{cache_control::CacheControl, key::CacheHashKey, CacheKey, CacheMeta};
use pingora_http::{RequestHeader, ResponseHeader};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

const CLOCK_SKEW: Duration = Duration::from_secs(2);
const MAX_TTL: Duration = Duration::from_secs(3600);

pub(super) struct Directory {
    pub(super) policy: http_cache::Directory,
    pub(super) expires: std::time::Instant,
}

#[derive(Clone)]
pub(super) struct SharedLookup {
    pub(super) route: u64,
    pub(super) scope: [u8; 32],
    pub(super) primary: [u8; 16],
    pub(super) max_object: usize,
    pub(super) deadline: std::time::Instant,
    pub(super) variant: Option<http_cache::VariantHeaders>,
}

pub(super) fn allowed_request(request: &RequestHeader) -> bool {
    request.method == http::Method::GET
        && [
            header::COOKIE,
            header::AUTHORIZATION,
            header::PROXY_AUTHORIZATION,
            header::CACHE_CONTROL,
            header::PRAGMA,
        ]
        .iter()
        .all(|name| !request.headers.contains_key(name))
}

pub(super) fn scope(directory: &Directory, route: u64, snapshot: &str) -> Option<[u8; 32]> {
    (directory.expires > std::time::Instant::now()
        && directory.policy.routes.binary_search(&route).is_ok())
    .then(|| {
        let mut digest = Sha256::new();
        digest.update(b"openflare-ofc-http-v1");
        digest.update(directory.policy.generation.to_be_bytes());
        digest.update(route.to_be_bytes());
        digest.update([directory.policy.group.len() as u8]);
        digest.update(directory.policy.group.as_bytes());
        digest.update(snapshot.as_bytes());
        digest.finalize().into()
    })
}

pub(super) fn vary_values(request: &RequestHeader, name: &str) -> Vec<u8> {
    request
        .headers
        .get_all(name)
        .iter()
        .flat_map(|value| value.as_bytes().iter().copied().chain([0]))
        .collect()
}

pub(super) fn peer_variance(
    meta: &CacheMeta,
    headers: &http_cache::VariantHeaders,
) -> Option<[u8; 16]> {
    super::variance_with(meta, |name| {
        http_cache::VARY_NAMES
            .iter()
            .position(|header| name.eq_ignore_ascii_case(header))
            .map_or_else(Vec::new, |index| headers[index].clone())
    })
}

pub(super) fn set_key(
    key: &mut CacheKey,
    scope: [u8; 32],
    route: u64,
    max_object: usize,
    request: &RequestHeader,
) {
    let mut hash = Sha256::new();
    hash.update(scope);
    hash.update(key.primary_bin());
    let primary: [u8; 16] = hash.finalize()[..16].try_into().expect("fixed hash prefix");
    key.set_primary_bin_override(primary);
    let variant = http_cache::VARY_NAMES.map(|name| vary_values(request, name));
    // Bound the wire request even when all values use four-byte JSON integer encodings.
    let variant = (variant.iter().map(Vec::len).sum::<usize>() <= 1024).then_some(variant);
    key.extensions.insert(SharedLookup {
        route,
        scope,
        primary,
        max_object,
        deadline: std::time::Instant::now() + http_cache::BUDGET,
        variant,
    });
}

pub(super) fn explicit_public(meta: &CacheMeta) -> bool {
    allows_public_response(meta.response_header())
}

pub(super) fn allows_public_response(response: &ResponseHeader) -> bool {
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
    let ttl = Duration::from_secs(lifetime.into()).min(MAX_TTL);
    (!ttl.is_zero()).then_some(ttl)
}

#[derive(Deserialize, Serialize)]
struct Metadata {
    headers: Vec<(String, Vec<u8>)>,
    epoch: u64,
    fresh_until: u64,
    variance: Option<[u8; 16]>,
}

#[derive(Clone)]
pub(super) struct PublishedHeaders {
    pub(super) bytes: std::sync::Arc<[u8]>,
    expiry: SystemTime,
}

impl PublishedHeaders {
    pub(super) fn fresh(&self) -> bool {
        self.expiry > SystemTime::now() + CLOCK_SKEW
    }
}

pub(super) fn encode(meta: &CacheMeta, length: usize) -> Result<PublishedHeaders> {
    ensure!(
        length <= http_cache::MAX_BODY,
        "OFC HTTP cache body exceeds its budget"
    );
    let response = meta.response_header();
    let ttl = ttl(response).context("response is not explicitly publicly cacheable")?;
    let upstream_age = response
        .headers
        .get(header::AGE)
        .map(|value| -> Option<Duration> {
            Some(Duration::from_secs(value.to_str().ok()?.parse().ok()?))
        })
        .unwrap_or(Some(Duration::ZERO))
        .context("invalid origin Age")?;
    let apparent_age = response
        .headers
        .get(header::DATE)
        .and_then(|value| httpdate::parse_http_date(value.to_str().ok()?).ok())
        .and_then(|date| meta.epoch().duration_since(date).ok())
        .unwrap_or_default();
    let epoch = meta
        .epoch()
        .checked_sub(upstream_age.max(apparent_age))
        .context("invalid cache age")?;
    let expiry = meta
        .fresh_until()
        .min(epoch.checked_add(ttl).context("invalid cache ttl")?);
    ensure!(
        expiry > SystemTime::now() + CLOCK_SKEW,
        "OFC HTTP response is stale"
    );
    let mut fields = Vec::new();
    let mut size = 0;
    for (name, value) in &response.headers {
        size += name.as_str().len() + value.as_bytes().len();
        ensure!(
            size <= http_cache::MAX_HEADER && fields.len() < 64,
            "OFC HTTP headers exceed their budget"
        );
        fields.push((name.to_string(), value.as_bytes().to_vec()));
    }
    ensure!(
        valid_headers(response, length),
        "OFC HTTP cache header mismatch"
    );
    let bytes = serde_json::to_vec(&Metadata {
        headers: fields,
        epoch: epoch.duration_since(UNIX_EPOCH)?.as_secs(),
        fresh_until: expiry.duration_since(UNIX_EPOCH)?.as_secs(),
        variance: meta.variance(),
    })?;
    ensure!(
        bytes.len() <= http_cache::MAX_HEADER,
        "OFC HTTP serialized headers exceed their budget"
    );
    Ok(PublishedHeaders {
        bytes: bytes.into(),
        expiry,
    })
}

pub(super) fn decode(metadata: &[u8], length: usize) -> Result<CacheMeta> {
    let metadata: Metadata = serde_json::from_slice(metadata)?;
    ensure!(metadata.headers.len() <= 64, "too many OFC HTTP headers");
    let mut response = ResponseHeader::build(200, Some(metadata.headers.len()))?;
    for (name, value) in metadata.headers {
        response.append_header(
            http::HeaderName::from_bytes(name.as_bytes())?,
            http::HeaderValue::from_bytes(&value)?,
        )?;
    }
    ensure!(
        valid_headers(&response, length),
        "OFC HTTP cache header mismatch"
    );
    let ttl = ttl(&response).context("OFC HTTP cache response is not public")?;
    let epoch = UNIX_EPOCH
        .checked_add(Duration::from_secs(metadata.epoch))
        .context("invalid OFC HTTP epoch")?;
    let fresh_until = UNIX_EPOCH
        .checked_add(Duration::from_secs(metadata.fresh_until))
        .context("invalid OFC HTTP expiry")?;
    let now = SystemTime::now();
    ensure!(
        epoch <= now + CLOCK_SKEW
            && epoch
                .checked_add(ttl)
                .is_some_and(|expires| fresh_until <= expires)
            && fresh_until > now + CLOCK_SKEW,
        "OFC HTTP cache reply is stale"
    );
    let mut meta = CacheMeta::new(fresh_until - CLOCK_SKEW, epoch, 0, 0, response);
    meta.set_epoch_override(epoch.min(now));
    if let Some(variance) = metadata.variance {
        meta.set_variance(variance);
    }
    Ok(meta)
}

fn valid_headers(response: &ResponseHeader, length: usize) -> bool {
    let lengths = response.headers.get_all(header::CONTENT_LENGTH);
    lengths.iter().count() <= 1
        && response.headers.get_all(header::AGE).iter().count() <= 1
        && lengths
            .iter()
            .all(|value| value.to_str().ok().and_then(|value| value.parse().ok()) == Some(length))
        && [
            "connection",
            "keep-alive",
            "upgrade",
            "proxy-connection",
            "proxy-authenticate",
            "proxy-authorization",
            "te",
            "transfer-encoding",
            "trailer",
        ]
        .iter()
        .all(|name| !response.headers.contains_key(*name))
        && response.headers.get_all(header::VARY).iter().all(|value| {
            value.to_str().is_ok_and(|value| {
                value.split(',').all(|name| {
                    matches!(
                        name.trim().to_ascii_lowercase().as_str(),
                        "accept" | "accept-encoding" | "accept-language"
                    )
                })
            })
        })
}
