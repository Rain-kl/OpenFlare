mod ofc;
mod sharing;

use crate::protocol::config::{CachePolicy, RouteCache};
use crate::runtime::performance::Cache;
use async_trait::async_trait;
use ofc::HttpStorage;
use pingora::{
    cache::{
        cache_control::CacheControl,
        filters,
        key::{hash_key, HashBinary},
        lock::CacheLock,
        CacheKey, CacheMeta, CacheMetaDefaults, CacheOptionOverrides, CachePhase, NoCacheReason,
        RespCacheable, VarianceBuilder,
    },
    proxy::Session,
    server::ShutdownWatch,
    services::background::BackgroundService,
};
use pingora_http::{RequestHeader, ResponseHeader};
use std::{
    sync::{Arc, LazyLock},
    time::Duration,
};
use tokio::time::{interval, MissedTickBehavior};

const MIB: usize = 1024 * 1024;
const DEFAULT_MAX_OBJECT_MIB: usize = 16;
const INDEX_INACTIVITY: Duration = Duration::from_secs(48 * 60 * 60);
static CACHE_LOCK: LazyLock<CacheLock> = LazyLock::new(|| CacheLock::new(Duration::from_secs(60)));

pub(super) struct EdgeCache {
    storage: &'static HttpStorage,
    max_object_bytes: usize,
}

impl EdgeCache {
    pub(super) fn new(blocks: Arc<crate::ofc::Cache>) -> Self {
        let settings = blocks.settings();
        Self {
            storage: Box::leak(Box::new(HttpStorage::new(blocks))),
            max_object_bytes: HttpStorage::max_object_bytes(
                settings.ofc_memory_capacity_mib,
                settings.ofc_disk_capacity_mib - settings.ofc_archive_capacity_mib,
            ),
        }
    }

    pub(super) fn index_cleanup(&self) -> IndexCleanup {
        IndexCleanup(self.storage)
    }

    pub(super) fn ofc_storage(&self) -> &'static HttpStorage {
        self.storage
    }

    pub(super) fn sharing_key(
        &self,
        key: &mut CacheKey,
        request: &RequestHeader,
        snapshot: &crate::config::AppliedConfig,
        host: &str,
        max_object: usize,
        pages: &crate::pages::ofpd::Reader,
    ) {
        let Some(route) = snapshot.route_for_host(host) else {
            return;
        };
        if route.cache.is_none()
            || route.is_pages()
            || route.tunnel_id.is_some()
            || route.basic_auth_enabled
            || route.site_auth_ttl_hours != 0
        {
            return;
        }
        if sharing::allowed_request(request) {
            self.storage
                .scope_key(key, route.id, snapshot, max_object, pages);
        }
    }

    pub(super) fn enable(
        &self,
        session: &mut Session,
        policy: &CachePolicy,
        route: &RouteCache,
        tuning: Option<&Cache>,
    ) {
        let req = session.req_header();
        if self.max_object_bytes == 0
            || tuning.is_some_and(|tuning| !tuning.cache_enabled)
            || req.method != http::Method::GET
            || req.headers.contains_key("authorization")
            || req.headers.contains_key("upgrade")
            || req.headers.contains_key("range")
            || !path_matches(route, &policy.static_extensions, req.uri.path())
        {
            return;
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
    }
}

pub(super) fn allows_compute_request(request: &RequestHeader) -> bool {
    sharing::allowed_request(request)
}

pub(super) struct IndexCleanup(&'static HttpStorage);

#[async_trait]
impl BackgroundService for IndexCleanup {
    async fn start(&self, mut shutdown: ShutdownWatch) {
        let mut ticker = interval(Duration::from_secs(3600));
        ticker.set_missed_tick_behavior(MissedTickBehavior::Skip);
        loop {
            tokio::select! {
                biased;
                _ = shutdown.changed() => return,
                _ = ticker.tick() => self.0.sweep(INDEX_INACTIVITY),
            }
        }
    }
}

fn path_matches(route: &RouteCache, static_extensions: &[String], path: &str) -> bool {
    let suffix = |rules: &[String]| {
        let extension = path.rsplit_once('.').map(|(_, extension)| extension);
        extension.is_some_and(|extension| {
            rules
                .iter()
                .any(|rule| extension.eq_ignore_ascii_case(rule.trim_start_matches('.')))
        })
    };
    match route.policy.as_str() {
        "all" | "url" => true,
        "path_exact" => route.rules.iter().any(|rule| path == rule),
        "path_prefix" => route.rules.iter().any(|rule| path.starts_with(rule)),
        "suffix" => suffix(&route.rules),
        _ => suffix(static_extensions),
    }
}

pub(super) fn key(
    request: &RequestHeader,
    scheme: &str,
    host: &str,
    digest: &str,
    max_object_bytes: usize,
) -> CacheKey {
    let request_uri = request
        .uri
        .path_and_query()
        .map_or(request.uri.path(), |value| value.as_str());
    // Keep the URL and query parameters out of the primary cache key,
    // including its query, so storage logs and filenames carry only opaque IDs.
    // Limiting the size also selects a namespace that can only contain admitted sizes.
    CacheKey::new(
        hash_key(format!(
            "{digest}|{max_object_bytes}|{scheme}|{host}|{request_uri}"
        )),
        "",
    )
}

pub(super) fn response(
    session: &Session,
    response: &ResponseHeader,
    policy: &CachePolicy,
    compute: bool,
) -> RespCacheable {
    if (compute && !sharing::allows_public_response(response))
        || response.headers.contains_key("set-cookie")
        || response.headers.get_all("vary").iter().any(|value| {
            value.to_str().map_or(true, |value| {
                value.split(',').any(|name| name.trim() == "*")
            })
        })
    {
        return RespCacheable::Uncacheable(NoCacheReason::OriginNotCache);
    }
    let controls = CacheControl::from_resp_headers(response);
    let defaults = CacheMetaDefaults::new(
        default_ttl,
        if !compute && policy.stale_updating {
            60
        } else {
            0
        },
        if !compute && policy.stale_on_error {
            60
        } else {
            0
        },
    );
    filters::resp_cacheable(
        controls.as_ref(),
        response.clone(),
        session.req_header().headers.contains_key("authorization"),
        &defaults,
    )
}

fn default_ttl(status: http::StatusCode) -> Option<Duration> {
    let seconds = match status.as_u16() {
        200 | 206 | 301 => 7200,
        302 | 303 => 1200,
        404 | 410 => 180,
        _ => return None,
    };
    Some(Duration::from_secs(seconds))
}

pub(super) fn variance(meta: &CacheMeta, request: &RequestHeader) -> Option<HashBinary> {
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
            let joined = request
                .headers
                .get_all(name)
                .iter()
                .flat_map(|value| value.as_bytes().iter().copied().chain([0]))
                .collect();
            builder.add_owned_name_value(name.to_ascii_lowercase(), joined);
        }
    }
    builder.finalize()
}

pub(super) fn status(session: &Session) -> &'static str {
    match session.cache.phase() {
        CachePhase::Hit => "HIT",
        CachePhase::Miss => "MISS",
        CachePhase::Stale => "STALE",
        CachePhase::StaleUpdating => "UPDATING",
        CachePhase::Expired => "EXPIRED",
        CachePhase::Revalidated => "REVALIDATED",
        CachePhase::Bypass => "BYPASS",
        _ => "-",
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use pingora::cache::key::CacheHashKey;

    #[test]
    fn cache_keys_isolate_host_query_snapshot_and_size_limit() {
        let request = RequestHeader::build("GET", b"/route?ticket=secret", None).unwrap();
        let other = RequestHeader::build("GET", b"/route?ticket=other", None).unwrap();
        let base = key(&request, "https", "one.example", "snapshot-a", 4096);
        for changed in [
            key(&request, "http", "one.example", "snapshot-a", 4096),
            key(&request, "https", "two.example", "snapshot-a", 4096),
            key(&other, "https", "one.example", "snapshot-a", 4096),
            key(&request, "https", "one.example", "snapshot-b", 4096),
            key(&request, "https", "one.example", "snapshot-a", 8192),
        ] {
            assert_ne!(base.combined(), changed.combined());
        }
        assert_eq!(base.primary_key().len(), 16);
    }

    #[test]
    fn ofc_cache_uses_the_shared_budget_and_leaves_legacy_directory_untouched() {
        let state = tempfile::tempdir().unwrap();
        let path = state.path().join("http-cache");
        std::fs::write(&path, b"legacy").unwrap();
        let settings = crate::ofc::Settings::default();
        let blocks = Arc::new(crate::ofc::Cache::new(settings, Default::default()));
        let cache = EdgeCache::new(blocks);
        assert!(cache.max_object_bytes > DEFAULT_MAX_OBJECT_MIB * MIB);
        assert_eq!(std::fs::read(path).unwrap(), b"legacy");
    }
}
