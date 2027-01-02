use crate::protocol::config::{
    CacheQueryMode, CacheShareScope, Config, PoWPageConfig, Route, UpstreamUrl, WafIPGroup,
};
use anyhow::{bail, Context, Result};
use pingora::tls::pkey::{PKey, Private};
use pingora::tls::x509::X509;
use rustls::{
    pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer},
    sign::CertifiedKey,
};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::borrow::Cow;
use std::collections::HashMap;
use std::io::Write;
use std::path::Path;
use std::sync::{Arc, OnceLock, RwLock};

pub const CONTRACT_VERSION: i64 = 4;
const PROXY_CAPABILITY: &str = "shared-snapshot-v1";
const BASE_CAPABILITY: &str = "tls-sni-h2-v1";
const POLICY_CAPABILITY: &str = "policy-runtime-v1";
const MEMORY_KEYS_CAPABILITY: &str = "tls-memory-keys-v1";
const WAF_WHITELIST_CAPABILITY: &str = "waf-request-whitelist-v1";
const CACHE_SCOPE_CAPABILITY: &str = "site-cache-scope-v1";
const CACHE_ADVANCED_CAPABILITY: &str = "site-cache-advanced-v1";
const SITE_OIDC_CAPABILITY: &str = "site-oidc-v1";
const MAX_CACHE_SCOPE_PATH_BYTES: usize = 2048;

#[derive(Debug, Clone)]
pub struct LoadedCertificate {
    pub cert: X509,
    pub chain: Vec<X509>,
    pub cert_sha256: String,
}

/// Computes the lowercase hex SHA-256 digest of a normalized certificate PEM.
pub fn certificate_pem_digest(cert_pem: &str) -> String {
    let trimmed = cert_pem.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    let normalized = format!("{trimmed}\n");
    format!("{:x}", Sha256::digest(normalized.as_bytes()))
}

// Secondary TLS representations share the lifetime of the installed private
// key. They must not be attached to a persisted or still-referenced snapshot.
pub(crate) struct InstalledKey {
    pub openssl: PKey<Private>,
    http3: OnceLock<Arc<CertifiedKey>>,
}

#[derive(Default)]
struct KeyRingState {
    generation: u64,
    keys: HashMap<(u64, String), Arc<InstalledKey>>,
}

/// Thread-safe in-memory store holding TLS private keys hydrated from the control plane.
/// A candidate certificate must not replace the active digest before snapshot commit.
#[derive(Clone, Default)]
pub struct CertificateKeyRing {
    inner: Arc<RwLock<KeyRingState>>,
}

impl CertificateKeyRing {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn generation(&self) -> Result<u64> {
        self.inner
            .read()
            .map(|guard| guard.generation)
            .map_err(|_| anyhow::anyhow!("certificate key ring lock poisoned"))
    }

    pub fn get(&self, cert_id: u64, expected_sha256: &str) -> Option<Arc<InstalledKey>> {
        let guard = self.inner.read().ok()?;
        guard.keys.get(&(cert_id, expected_sha256.to_ascii_lowercase())).cloned()
    }

    pub fn http3_key(&self, cert_id: u64, cert: &LoadedCertificate) -> Option<Arc<CertifiedKey>> {
        let entry = self.get(cert_id, &cert.cert_sha256)?;
        if let Some(key) = entry.http3.get() {
            return Some(Arc::clone(key));
        }
        // Convert outside the ring lock. Only publish successful conversions.
        let der = zeroize::Zeroizing::new(entry.openssl.private_key_to_pkcs8().ok()?);
        let key = PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(der.as_slice()));
        let signing_key = rustls::crypto::ring::sign::any_supported_type(&key).ok()?;
        let mut chain = Vec::with_capacity(1 + cert.chain.len());
        chain.push(CertificateDer::from(cert.cert.to_der().ok()?));
        for intermediate in &cert.chain {
            chain.push(CertificateDer::from(intermediate.to_der().ok()?));
        }
        let key = entry
            .http3
            .get_or_init(|| Arc::new(CertifiedKey::new(chain, signing_key)));
        Some(Arc::clone(key))
    }

    pub fn missing_for(&self, config: &AppliedConfig) -> Vec<(u64, String)> {
        let Ok(guard) = self.inner.read() else {
            return config.certificate_digests();
        };
        config
            .certificate_digests()
            .into_iter()
            .filter(|identity| !guard.keys.contains_key(identity))
            .collect()
    }

    pub fn install(
        &self,
        generation: u64,
        cert_id: u64,
        cert: &LoadedCertificate,
        key_pem: zeroize::Zeroizing<String>,
    ) -> Result<()> {
        let key = PKey::private_key_from_pem(key_pem.as_bytes())
            .with_context(|| format!("failed to decode private key {cert_id}"))?;
        if !cert.cert.public_key()?.public_eq(&key) {
            bail!("certificate {cert_id} does not match its private key");
        }
        let mut guard = self
            .inner
            .write()
            .map_err(|_| anyhow::anyhow!("certificate key ring lock poisoned"))?;
        anyhow::ensure!(
            guard.generation == generation,
            "TLS key hydration invalidated by key ring clear"
        );
        guard.keys.insert(
            (cert_id, cert.cert_sha256.clone()),
            Arc::new(InstalledKey {
                openssl: key,
                http3: OnceLock::new(),
            }),
        );
        Ok(())
    }

    pub fn retain_for(&self, config: &AppliedConfig) {
        let expected: HashMap<u64, String> = config.certificate_digests().into_iter().collect();
        if let Ok(mut guard) = self.inner.write() {
            guard.keys.retain(|(cert_id, digest), _| {
                expected.get(cert_id).is_some_and(|sha| sha == digest)
            });
        }
    }

    pub fn clear(&self) {
        if let Ok(mut guard) = self.inner.write() {
            guard.generation = guard.generation.wrapping_add(1);
            guard.keys.clear();
        }
    }

    #[cfg(test)]
    pub fn is_empty(&self) -> bool {
        self.inner
            .read()
            .map(|guard| guard.keys.is_empty())
            .unwrap_or(true)
    }
}

#[derive(Debug, Clone)]
pub struct AppliedConfig {
    pub version: String,
    pub checksum: String,
    pub release_sequence: i64,
    pub payload_checksum: String,
    pub payload_json: String,
    pub config: Config,
    pub waf: crate::policy::CompiledWaf,
    pub certificates: HashMap<u64, LoadedCertificate>,
    pub pages_releases: HashMap<u64, String>,
    pub(crate) cache_routes: Arc<HashMap<u64, String>>,
    hosts: Arc<HostIndex>,
    upstream_cursors: Arc<HashMap<u64, std::sync::atomic::AtomicUsize>>,
}

// Ordering is the matching contract: literal first, then last route, then
// last domain in that route. The policy slot is fixed for a given route.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
struct HostMatch {
    literal: bool,
    slot: usize,
    domain: usize,
    policy: usize,
}

impl HostMatch {
    fn certificate_id(self, routes: &[Route]) -> Option<u64> {
        let route = &routes[self.slot];
        let id = route.domain_cert_ids[self.domain];
        (route.enable_https && id != 0).then_some(id)
    }
}

#[derive(Debug, Default)]
struct HostIndex {
    exact: HashMap<String, HostMatch>,
    wildcard: HashMap<String, HostMatch>,
}

impl HostIndex {
    fn compile(routes: &[Route]) -> Self {
        let mut index = Self::default();
        let mut policies = HashMap::new();
        for (slot, route) in routes.iter().enumerate().filter(|(_, r)| r.enabled) {
            // WAF uses the first enabled record for the ID, not the last host match.
            let policy = *policies.entry(route.id).or_insert(slot);
            for (domain, name) in route.domains.iter().enumerate() {
                // Priority uses the original spelling; matching uses the normalized name.
                let target = HostMatch {
                    literal: !name.starts_with("*."),
                    slot,
                    domain,
                    policy,
                };
                let normalized = normalize_host(name);
                let best = match normalized.strip_prefix("*.") {
                    Some(suffix) => index.wildcard.entry(suffix.to_owned()),
                    None => index.exact.entry(normalized.into_owned()),
                }
                .or_insert(target);
                *best = target.max(*best);
            }
        }
        index
    }

    fn lookup(&self, host: &str) -> Option<HostMatch> {
        let host = normalize_host(host);
        let wildcard = host
            .split_once('.')
            .filter(|(label, _)| !label.is_empty())
            .and_then(|(_, suffix)| self.wildcard.get(suffix));
        self.exact.get(host.as_ref()).max(wildcard).copied()
    }
}

fn normalize_host(value: &str) -> Cow<'_, str> {
    let host = value.trim().trim_end_matches('.');
    if host.bytes().any(|b| b.is_ascii_uppercase()) {
        Cow::Owned(host.to_ascii_lowercase())
    } else {
        Cow::Borrowed(host)
    }
}

/// All slots are meaningful only in the snapshot that selected them.
#[derive(Debug, Clone)]
pub(crate) struct MatchedRoute {
    snapshot: Arc<AppliedConfig>,
    target: HostMatch,
}

impl MatchedRoute {
    pub fn route(&self) -> &Route {
        &self.snapshot.config.routes[self.target.slot]
    }

    pub fn snapshot(&self) -> &AppliedConfig {
        &self.snapshot
    }

    pub fn waf_route(&self) -> &Route {
        &self.snapshot.config.routes[self.target.policy]
    }

    pub fn certificate_id(&self) -> Option<u64> {
        self.target.certificate_id(&self.snapshot.config.routes)
    }
}

impl AppliedConfig {
    pub fn merge_ip_groups(&mut self, groups: &[WafIPGroup]) -> bool {
        let mut changed = false;
        for group in groups {
            if let Some(existing) = self
                .config
                .waf
                .ip_groups
                .iter_mut()
                .find(|existing| group.id == existing.id)
            {
                if existing.checksum != group.checksum {
                    *existing = group.clone();
                    changed = true;
                }
            }
        }
        if changed {
            self.waf.sync_ip_groups(&self.config.waf.ip_groups);
        }
        changed
    }

    pub fn upstream_start(&self, route_id: u64) -> usize {
        self.upstream_cursors.get(&route_id).map_or(0, |cursor| {
            cursor.fetch_add(1, std::sync::atomic::Ordering::Relaxed)
        })
    }

    pub fn routes(&self) -> impl Iterator<Item = &Route> {
        self.config.routes.iter().filter(|route| route.enabled)
    }

    pub fn pow_page(&self) -> &PoWPageConfig {
        &self.config.pow_page
    }

    pub fn allows_http2(&self, host: &str) -> bool {
        self.route_for_host(host)
            .is_some_and(|route| route.enable_https && route.enable_http2)
    }

    pub fn certificate_for_host(&self, host: &str) -> Option<(u64, &LoadedCertificate)> {
        let cert_id = self
            .hosts
            .lookup(host)?
            .certificate_id(&self.config.routes)?;
        let cert = self.certificates.get(&cert_id)?;
        Some((cert_id, cert))
    }

    pub fn certificate_by_id(&self, cert_id: u64) -> Option<&LoadedCertificate> {
        self.certificates.get(&cert_id)
    }

    pub fn certificate_digests(&self) -> Vec<(u64, String)> {
        let mut digests: Vec<(u64, String)> = self
            .certificates
            .iter()
            .map(|(id, cert)| (*id, cert.cert_sha256.clone()))
            .collect();
        digests.sort_by_key(|(id, _)| *id);
        digests
    }

    fn route_for_host(&self, host: &str) -> Option<&Route> {
        let target = self.hosts.lookup(host)?;
        Some(&self.config.routes[target.slot])
    }

    pub fn bind_route(self: &Arc<Self>, host: &str) -> Option<MatchedRoute> {
        Some(MatchedRoute {
            target: self.hosts.lookup(host)?,
            snapshot: Arc::clone(self),
        })
    }
}

pub fn decode(
    version: &str,
    checksum: &str,
    release_sequence: i64,
    payload_checksum: &str,
    payload_json: &str,
) -> Result<AppliedConfig> {
    if version.trim().is_empty()
        || checksum.trim().is_empty()
        || payload_checksum.trim().is_empty()
        || payload_json.trim().is_empty()
    {
        bail!("active configuration is incomplete");
    }
    if release_sequence <= 0 {
        bail!("active configuration has an invalid release sequence");
    }
    let digest = format!("{:x}", Sha256::digest(payload_json.as_bytes()));
    if !constant_time_equal(digest.as_bytes(), payload_checksum.trim().as_bytes()) {
        bail!("active configuration payload checksum mismatch");
    }
    let envelope: crate::protocol::snapshot::SharedSnapshotEnvelope =
        serde_json::from_str(payload_json).context("decode shared edge snapshot")?;
    let config = envelope.compile()?;
    validate(&config)?;
    let waf = crate::policy::compile_waf(&config.waf)?;
    let certificates = load_certificates(&config)?;
    let cache_routes = compute_cache_routes(&config)?;
    let upstream_cursors = Arc::new(
        config
            .routes
            .iter()
            .filter(|route| route.upstreams.len() > 1)
            .map(|route| (route.id, std::sync::atomic::AtomicUsize::new(0)))
            .collect(),
    );
    Ok(AppliedConfig {
        version: version.to_owned(),
        checksum: checksum.to_owned(),
        release_sequence,
        payload_checksum: digest,
        payload_json: payload_json.to_owned(),
        hosts: Arc::new(HostIndex::compile(&config.routes)),
        config,
        waf,
        certificates,
        pages_releases: HashMap::new(),
        cache_routes: Arc::new(cache_routes),
        upstream_cursors,
    })
}

fn valid_site_oidc_url(value: &str) -> bool {
    let Some((authority, path)) = value
        .strip_prefix("https://")
        .and_then(|s| s.split_once('/'))
    else {
        return false;
    };
    !authority.is_empty()
        && !authority.contains('@')
        && !authority.ends_with(':')
        && !value.contains(['\\', '?', '#'])
        && value.bytes().all(|b| b.is_ascii_graphic())
        && value.ends_with("/v1/site-auth")
        && url::Url::parse(value).is_ok_and(|url| {
            url.host().is_some()
                && url.port() != Some(0)
                && url.path().strip_prefix('/') == Some(path)
        })
}

fn validate(config: &Config) -> Result<()> {
    if config.schema_version != 1 || config.contract_version != CONTRACT_VERSION {
        bail!(
            "unsupported Pingora contract: schema {} / contract {}",
            config.schema_version,
            config.contract_version
        );
    }
    for capability in &config.required_capabilities {
        if !matches!(
            capability.as_str(),
            BASE_CAPABILITY
                | POLICY_CAPABILITY
                | PROXY_CAPABILITY
                | MEMORY_KEYS_CAPABILITY
                | WAF_WHITELIST_CAPABILITY
                | SITE_OIDC_CAPABILITY
                | "site-performance-v1"
                | "site-performance-v2"
                | CACHE_SCOPE_CAPABILITY
                | CACHE_ADVANCED_CAPABILITY
        ) {
            bail!("unsupported required capability {capability}");
        }
    }
    for required in [
        BASE_CAPABILITY,
        POLICY_CAPABILITY,
        PROXY_CAPABILITY,
        MEMORY_KEYS_CAPABILITY,
    ] {
        if !config
            .required_capabilities
            .iter()
            .any(|capability| capability == required)
        {
            bail!("configuration does not declare required capability {required}");
        }
    }
    let supports_oidc = config
        .required_capabilities
        .iter()
        .any(|c| c == SITE_OIDC_CAPABILITY);
    for route in &config.routes {
        let oidc = !route.site_oidc_url.is_empty();
        if oidc && !supports_oidc {
            bail!("missing {SITE_OIDC_CAPABILITY} capability");
        }
        if oidc || (route.enabled && route.site_auth_ttl_hours != 0) {
            let key = &route.site_auth_key;
            let valid_login = if oidc {
                route.id != 0
                    && valid_site_oidc_url(&route.site_oidc_url)
                    && route.basic_auth_username.is_empty()
                    && route.basic_auth_password.is_empty()
            } else {
                !route.basic_auth_username.is_empty() && !route.basic_auth_password.is_empty()
            };
            if !route.enable_https
                || !(1..=720).contains(&route.site_auth_ttl_hours)
                || key.len() != 64
                || !key.bytes().all(|byte| byte.is_ascii_hexdigit())
                || route.basic_auth_enabled
                || !valid_login
            {
                bail!(
                    "site {} has invalid site authentication configuration",
                    route.display_name()
                );
            }
        }
        if !route.enabled {
            continue;
        }
        if let Some(cache) = &route.cache {
            let uses_scope_ext = cache.share_scope != CacheShareScope::OriginExplicit
                || !cache.public_paths.is_empty()
                || !cache.exclude_paths.is_empty();
            if uses_scope_ext
                && !config
                    .required_capabilities
                    .iter()
                    .any(|c| c == CACHE_SCOPE_CAPABILITY)
            {
                bail!("missing {CACHE_SCOPE_CAPABILITY} capability");
            }
            if cache.share_scope == CacheShareScope::PublicPaths && cache.public_paths.is_empty() {
                bail!(
                    "site {} public_paths cache scope requires at least one path",
                    route.display_name()
                );
            }
            for path in cache.public_paths.iter().chain(cache.exclude_paths.iter()) {
                if !is_valid_cache_scope_path(path) {
                    bail!(
                        "site {} has invalid cache scope path {path}",
                        route.display_name()
                    );
                }
            }
            if let Some(ck) = &cache.cache_key {
                let uses_adv = ck.query_mode != CacheQueryMode::IncludeAll
                    || !ck.query_params.is_empty()
                    || !ck.extra_vary_headers.is_empty();
                if uses_adv
                    && !config
                        .required_capabilities
                        .iter()
                        .any(|c| c == CACHE_ADVANCED_CAPABILITY)
                {
                    bail!("missing {CACHE_ADVANCED_CAPABILITY} capability");
                }
                if matches!(
                    ck.query_mode,
                    CacheQueryMode::IgnoreList | CacheQueryMode::IncludeList
                ) && ck.query_params.is_empty()
                {
                    bail!(
                        "site {} cache key list mode requires query_params",
                        route.display_name()
                    );
                }
                if ck.query_params.len() > 64
                    || ck
                        .query_params
                        .iter()
                        .any(|p| !is_valid_query_param_pattern(p))
                {
                    bail!(
                        "site {} specifies an invalid cache key query_params entry",
                        route.display_name()
                    );
                }
                if ck.extra_vary_headers.len() > 8
                    || ck.extra_vary_headers.iter().any(|h| {
                        is_forbidden_extra_vary_header(h) || !is_valid_header_token(h)
                    })
                {
                    bail!(
                        "site {} specifies an invalid or forbidden extra Vary header",
                        route.display_name()
                    );
                }
            }
        }
        if let Some(su) = &route.signed_url {
            if su.enabled {
                if !config
                    .required_capabilities
                    .iter()
                    .any(|c| c == CACHE_ADVANCED_CAPABILITY)
                {
                    bail!("missing {CACHE_ADVANCED_CAPABILITY} capability");
                }
                if su.secret.len() < 16
                    || su.secret.len() > 256
                    || su.secret.bytes().any(|b| b.is_ascii_whitespace())
                {
                    bail!(
                        "site {} signed_url secret is invalid",
                        route.display_name()
                    );
                }
                let sign_param = su.effective_sign_param();
                let expires_param = su.effective_expires_param();
                if !is_valid_signed_param(sign_param)
                    || !is_valid_signed_param(expires_param)
                    || sign_param == expires_param
                {
                    bail!(
                        "site {} signed_url sign_param and expires_param must be valid and distinct",
                        route.display_name()
                    );
                }
                if su.clock_skew_sec > 300 {
                    bail!(
                        "site {} signed_url clock_skew_sec exceeds 300",
                        route.display_name()
                    );
                }
                if su.paths.len() > 32 {
                    bail!(
                        "site {} signed_url paths exceeds 32 entries",
                        route.display_name()
                    );
                }
                for path in &su.paths {
                    if !is_valid_cache_scope_path(path) {
                        bail!(
                            "site {} has invalid signed_url path {path}",
                            route.display_name()
                        );
                    }
                }
            }
        }
        if let Some(site) = &route.performance {
            site.validate()?;
            if site.has_rules()
                && !config
                    .required_capabilities
                    .iter()
                    .any(|c| c == "site-performance-v2")
            {
                bail!("missing site-performance-v2 capability");
            }
        }
        if let Some(pow) = &route.pow {
            crate::policy::validate_pow(pow)?;
        }
        for header in &route.custom_headers {
            http::header::HeaderName::from_bytes(header.key.as_bytes())?;
            http::header::HeaderValue::from_str(&header.value)?;
        }
        if route.is_compute() && !route.compute_project_id.is_some_and(|id| id != 0) {
            bail!("site {} has no compute project", route.display_name());
        }
        if let Some(deployment) = &route.pages {
            crate::pages::validate(deployment)?;
        } else if !route.is_pages() && !route.is_tunnel() && !route.is_compute() {
            for upstream in route.upstreams() {
                let url = upstream.parsed().context("invalid upstream URL")?;
                if !matches!(url.scheme(), "http" | "https") || url.host().is_none() {
                    bail!("unsupported upstream transport on {}", route.display_name());
                }
            }
        }
        if route.domains.is_empty() {
            bail!("enabled route {} has no domains", route.display_name());
        }
        if !route.is_pages()
            && !route.is_tunnel()
            && !route.is_compute()
            && route.upstreams.is_empty()
            && route.origin_url.is_empty()
        {
            bail!("enabled route {} has no upstream", route.display_name());
        }
        if route.domain_cert_ids.len() != route.domains.len() {
            bail!(
                "enabled route {} has inconsistent domain certificate references",
                route.display_name()
            );
        }
        for cert_id in route.domain_cert_ids.iter().filter(|id| **id != 0) {
            if !config
                .assets
                .certificates
                .contains_key(&cert_id.to_string())
            {
                bail!(
                    "certificate {cert_id} required by route {} is missing",
                    route.display_name()
                );
            }
        }
    }
    Ok(())
}

fn load_certificates(config: &Config) -> Result<HashMap<u64, LoadedCertificate>> {
    let mut certificates = HashMap::with_capacity(config.assets.certificates.len());
    for (id, asset) in &config.assets.certificates {
        let parsed_id = id
            .parse::<u64>()
            .with_context(|| format!("certificate asset has invalid identifier {id}"))?;
        let mut chain = X509::stack_from_pem(asset.cert_pem.as_bytes())
            .with_context(|| format!("failed to decode certificate {id}"))?
            .into_iter();
        let cert = chain
            .next()
            .with_context(|| format!("certificate {id} has no leaf"))?;
        let expected_sha256 = certificate_pem_digest(&asset.cert_pem);
        let provided_sha256 = asset.cert_sha256.trim().to_ascii_lowercase();
        if expected_sha256.is_empty() || provided_sha256 != expected_sha256 {
            bail!(
                "certificate {id} digest mismatch: expected {expected_sha256}, got {provided_sha256}"
            );
        }
        certificates.insert(
            parsed_id,
            LoadedCertificate {
                cert,
                chain: chain.collect(),
                cert_sha256: expected_sha256,
            },
        );
    }
    Ok(certificates)
}

fn constant_time_equal(left: &[u8], right: &[u8]) -> bool {
    if left.len() != right.len() {
        return false;
    }
    left.iter()
        .zip(right)
        .fold(0u8, |difference, (left, right)| difference | (left ^ right))
        == 0
}

impl Route {
    pub fn display_name(&self) -> &str {
        if self.site_name.is_empty() {
            "unnamed"
        } else {
            &self.site_name
        }
    }

    pub fn upstreams(&self) -> &[UpstreamUrl] {
        if self.upstreams.is_empty() {
            std::slice::from_ref(&self.origin_url)
        } else {
            &self.upstreams
        }
    }

    pub fn is_pages(&self) -> bool {
        self.upstream_type == "pages" && self.pages.is_some()
    }

    pub fn is_compute(&self) -> bool {
        self.upstream_type == "compute"
    }

    pub fn is_tunnel(&self) -> bool {
        self.upstream_type == "tunnel" && self.tunnel_id.is_some()
    }
}

pub(crate) fn has_path_traversal(path: &str) -> bool {
    let contains_traversal = |candidate: &str| {
        candidate.contains('\\')
            || candidate
                .split('/')
                .any(|segment| segment == "." || segment == "..")
    };
    if contains_traversal(path) {
        return true;
    }
    let decoded = crate::policy::percent_decode(path);
    decoded != path && contains_traversal(&decoded)
}

pub(crate) fn is_forbidden_extra_vary_header(name: &str) -> bool {
    matches!(
        name.trim().to_ascii_lowercase().as_str(),
        "*" | "cookie"
            | "authorization"
            | "proxy-authorization"
            | "x-real-ip"
            | "x-forwarded-for"
            | "forwarded"
            | "user-agent"
    )
}

fn is_valid_query_param_pattern(pattern: &str) -> bool {
    if pattern.is_empty() || pattern.len() > 64 {
        return false;
    }
    let stem = pattern.strip_suffix('*').unwrap_or(pattern);
    !stem.is_empty()
        && stem
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'.' | b'-'))
}

fn is_valid_signed_param(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= 64
        && name
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'.' | b'-'))
}

fn is_valid_header_token(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= 64
        && name
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'-')
}

fn is_valid_cache_scope_path(path: &str) -> bool {
    let trimmed = path.trim();
    if trimmed.len() > MAX_CACHE_SCOPE_PATH_BYTES
        || !trimmed.starts_with('/')
        || trimmed.contains("://")
        || trimmed.contains('\\')
        || trimmed.bytes().any(|b| b.is_ascii_whitespace())
    {
        return false;
    }
    !has_path_traversal(trimmed)
}

// Authorization runs before every lookup. Only bind inputs that determine
// the representation or its sharing policy, never the global WAF revision.
fn compute_cache_routes(config: &Config) -> Result<HashMap<u64, String>> {
    config
        .routes
        .iter()
        .filter(|route| route.enabled && route.cache.is_some())
        .map(|route| {
            let mut digest = Sha256::new();
            digest.update(b"shared-cache-v5");
            digest.update(serde_json::to_vec(&(
                route.id,
                &route.origin_url,
                &route.origin_host,
                &route.upstreams,
                &route.custom_headers,
                &route.upstream_type,
                route.tunnel_id,
                route.compute_project_id,
                route.compute_region_id,
                // Basic credentials can reach the origin. Site cookies are consumed locally.
                route.basic_auth_enabled.then_some((
                    &route.basic_auth_username,
                    &route.basic_auth_password,
                )),
                route.site_auth_ttl_hours != 0,
                &route.cache,
                &config.cache,
            ))?);
            Ok((route.id, hex::encode(digest.finalize())))
        })
        .collect()
}

#[derive(Clone, Default)]
pub struct SnapshotStore {
    active: Arc<RwLock<Option<Arc<AppliedConfig>>>>,
    policy_registry: Arc<openflare_security::SnapshotRegistry>,
}

impl SnapshotStore {
    pub fn open(state_dir: &Path) -> Self {
        let policy_registry = Arc::new(openflare_security::SnapshotRegistry::new());
        let restored = ["snapshot.json", "snapshot.previous.json"]
            .into_iter()
            .find_map(|name| {
                let path = state_dir.join(name);
                match std::fs::read_to_string(&path) {
                    Ok(data) => match restore_snapshot_from_str(&data) {
                        Ok(Some(snapshot)) => {
                            if let Err(error) = crate::policy::sync_snapshot_registry(
                                &policy_registry,
                                &snapshot.config.waf,
                                true,
                            ) {
                                tracing::warn!(path = %path.display(), %error, "snapshot policy registry rejected");
                                None
                            } else {
                                Some(snapshot)
                            }
                        }
                        Ok(None) => None,
                        Err(error) => {
                            tracing::warn!(path = %path.display(), %error, "snapshot rejected");
                            None
                        }
                    },
                    Err(error) if error.kind() == std::io::ErrorKind::NotFound => None,
                    Err(error) => {
                        tracing::warn!(path = %path.display(), %error, "snapshot unavailable");
                        None
                    }
                }
            });
        Self {
            active: Arc::new(RwLock::new(restored.map(Arc::new))),
            policy_registry,
        }
    }

    pub fn current(&self) -> Option<Arc<AppliedConfig>> {
        self.active.read().expect("snapshot lock poisoned").clone()
    }

    pub fn recover_latest(&self, state_dir: &Path) {
        let Some(recovered) = Self::open(state_dir).current() else {
            return;
        };
        let mut current = self.active.write().expect("snapshot lock poisoned");
        if current
            .as_ref()
            .is_none_or(|snapshot| recovered.release_sequence >= snapshot.release_sequence)
        {
            if let Err(error) = crate::policy::sync_snapshot_registry(
                &self.policy_registry,
                &recovered.config.waf,
                true,
            ) {
                tracing::warn!(%error, "recovered snapshot rejected by policy registry");
                return;
            }
            *current = Some(recovered);
        }
    }

    pub fn commit(&self, state_dir: &Path, candidate: AppliedConfig) -> Result<()> {
        // Pre-flight verify monotonic policy_snapshot progression BEFORE persisting to disk.
        crate::policy::sync_snapshot_registry(&self.policy_registry, &candidate.config.waf, false)?;
        if let Some(current) = self.current() {
            if current.release_sequence != candidate.release_sequence {
                persist_snapshot(&state_dir.join("snapshot.previous.json"), &current)?;
            }
        }
        persist_snapshot(&state_dir.join("snapshot.json"), &candidate)?;
        crate::policy::sync_snapshot_registry(&self.policy_registry, &candidate.config.waf, true)?;
        *self.active.write().expect("snapshot lock poisoned") = Some(Arc::new(candidate));
        Ok(())
    }
    pub fn apply_ip_groups(&self, state_dir: &Path, groups: &[WafIPGroup]) -> Result<()> {
        if groups.is_empty() {
            return Ok(());
        }
        if let Some(snapshot) = self.current() {
            let mut candidate = (*snapshot).clone();
            if candidate.merge_ip_groups(groups) {
                self.commit(state_dir, candidate)?;
            }
        }
        Ok(())
    }
}

pub(crate) fn is_disk_pressure(error: &anyhow::Error) -> bool {
    use std::io::ErrorKind;

    error.chain().any(|cause| {
        let kind = cause
            .downcast_ref::<std::io::Error>()
            .map(std::io::Error::kind)
            .or_else(|| {
                cause
                    .downcast_ref::<serde_json::Error>()
                    .and_then(serde_json::Error::io_error_kind)
            });
        matches!(
            kind,
            Some(ErrorKind::StorageFull | ErrorKind::QuotaExceeded)
        )
    })
}

pub fn persist_private_json<T: Serialize>(path: &Path, value: &T) -> Result<()> {
    let parent = path
        .parent()
        .context("state file requires a parent directory")?;
    std::fs::create_dir_all(parent)?;
    let mut file = tempfile::NamedTempFile::new_in(parent)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt as _;
        file.as_file()
            .set_permissions(std::fs::Permissions::from_mode(0o600))?;
    }
    {
        let mut writer = std::io::BufWriter::new(file.as_file_mut());
        serde_json::to_writer(&mut writer, value)?;
        writer.flush()?;
    }
    file.as_file().sync_all()?;
    file.persist(path)?;
    std::fs::File::open(parent)?.sync_all()?;
    Ok(())
}

#[derive(Serialize, Deserialize)]
struct SnapshotDocument {
    version: String,
    checksum: String,
    release_sequence: i64,
    payload_checksum: String,
    payload_json: String,
    pages_releases: HashMap<u64, String>,
    ip_groups: Vec<WafIPGroup>,
}

fn persist_snapshot(path: &Path, config: &AppliedConfig) -> Result<()> {
    persist_private_json(
        path,
        &SnapshotDocument {
            version: config.version.clone(),
            checksum: config.checksum.clone(),
            release_sequence: config.release_sequence,
            payload_checksum: config.payload_checksum.clone(),
            payload_json: config.payload_json.clone(),
            pages_releases: config.pages_releases.clone(),
            ip_groups: config.config.waf.ip_groups.clone(),
        },
    )
}

fn restore_snapshot_from_str(document: &str) -> Result<Option<AppliedConfig>> {
    let document: SnapshotDocument = serde_json::from_str(document)?;
    let mut snapshot = decode(
        &document.version,
        &document.checksum,
        document.release_sequence,
        &document.payload_checksum,
        &document.payload_json,
    )?;
    for hash in document.pages_releases.values() {
        if hash.len() != 64 || !hash.bytes().all(|byte| byte.is_ascii_hexdigit()) {
            bail!("invalid Pages release hash in saved snapshot");
        }
    }
    snapshot.pages_releases = document.pages_releases;
    snapshot.config.waf.ip_groups = document.ip_groups;
    snapshot.waf.sync_ip_groups(&snapshot.config.waf.ip_groups);
    Ok(Some(snapshot))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn payload(cert: u64) -> String {
        serde_json::json!({
            "schema_version": 1, "contract_version": CONTRACT_VERSION,
            "required_capabilities": [
                BASE_CAPABILITY,
                POLICY_CAPABILITY,
                PROXY_CAPABILITY,
                MEMORY_KEYS_CAPABILITY
            ],
            "snapshot": {
                "routes": [{
                    "id": 1, "site_name": "example", "domains": ["example.com"], "domain_cert_ids": [cert],
                    "origin_url": "http://127.0.0.1:9080", "enabled": true,
                    "enable_https": cert != 0, "enable_http2": cert != 0, "redirect_http": false
                }],
                "edge_config": {}, "waf": {"rule_groups": [], "bindings": []}
            },
            "assets": { "certificates": {} }
        }).to_string()
    }

    #[test]
    fn site_oidc_requires_capability_https_and_exclusive_credentials() {
        let envelope: crate::protocol::snapshot::SharedSnapshotEnvelope =
            serde_json::from_str(&payload(0)).unwrap();
        let mut config = envelope.compile().unwrap();
        let route = &mut config.routes[0];
        route.enable_https = true;
        route.site_auth_ttl_hours = 24;
        route.site_auth_key = "a".repeat(64);
        route.site_oidc_url = "https://panel.example:9443/custom/api/v1/site-auth".into();
        assert!(validate(&config).is_err());
        config
            .required_capabilities
            .push(SITE_OIDC_CAPABILITY.into());
        validate(&config).unwrap();

        for alter in [
            |r: &mut Route| r.basic_auth_enabled = true,
            |r: &mut Route| r.basic_auth_username = "user".into(),
            |r: &mut Route| r.basic_auth_password = "pass".into(),
            |r: &mut Route| r.enable_https = false,
            |r: &mut Route| r.site_auth_ttl_hours = 0,
            |r: &mut Route| r.site_auth_ttl_hours = 721,
            |r: &mut Route| r.site_auth_key.clear(),
            |r: &mut Route| r.site_oidc_url.clear(),
        ] {
            let mut invalid = config.clone();
            alter(&mut invalid.routes[0]);
            assert!(validate(&invalid).is_err());
        }
        for url in [
            "http://panel.example/api/v1/site-auth",
            "https:///api/v1/site-auth",
            "https://user:password@panel.example/api/v1/site-auth",
            "https://panel.example/api/v1/site-auth/",
            "https://panel.example/path?query=/v1/site-auth",
            "https://panel.example/#/v1/site-auth",
            "https://panel.example/../v1/site-auth",
            "https://panel.example/wrong",
        ] {
            config.routes[0].site_oidc_url = url.into();
            assert!(validate(&config).is_err(), "accepted {url}");
        }
    }

    #[test]
    fn upstream_validation_uses_the_pool_without_rewriting_the_wire_urls() {
        let load = |body: &serde_json::Value| {
            let payload = body.to_string();
            let digest = format!("{:x}", Sha256::digest(payload.as_bytes()));
            decode("v1", "checksum", 1, &digest, &payload)
        };
        let mut body: serde_json::Value = serde_json::from_str(&payload(0)).unwrap();
        let route = &mut body["snapshot"]["routes"][0];
        route["origin_url"] = serde_json::json!("path-only");
        route["upstreams"] = serde_json::json!(["HTTP://Origin.Example:80"]);
        let decoded = load(&body).unwrap();
        let route = decoded.route_for_host("example.com").unwrap();
        let url = route.upstreams()[0].parsed().unwrap();
        assert_eq!(url.as_str(), "http://origin.example/");
        let wire = serde_json::to_value(route).unwrap();
        assert_eq!(
            wire["upstreams"],
            serde_json::json!(["HTTP://Origin.Example:80"])
        );
        assert_eq!(wire["origin_url"], "path-only");

        body["snapshot"]["routes"][0]["upstreams"] = serde_json::Value::Null;
        let error = load(&body).err().expect("invalid single origin");
        assert_eq!(error.to_string(), "invalid upstream URL");
    }

    #[test]
    fn checks_payload_digest_before_decoding() {
        let payload = payload(0);
        let digest = format!("{:x}", Sha256::digest(payload.as_bytes()));
        assert!(decode("v1", "checksum", 1, &digest, &payload).is_ok());
        assert!(decode("v1", "checksum", 1, "bad", &payload).is_err());
    }

    #[test]
    fn snapshot_round_trips_and_restores_the_previous_snapshot() {
        let payload = payload(0);
        let digest = format!("{:x}", Sha256::digest(payload.as_bytes()));
        let first = decode("v1", "checksum", 7, &digest, &payload).unwrap();
        let second = decode("v2", "checksum", 8, &digest, &payload).unwrap();
        let state_dir = tempfile::tempdir().unwrap();
        let store = SnapshotStore::default();
        store.commit(state_dir.path(), first).unwrap();
        store.commit(state_dir.path(), second).unwrap();
        let restored = SnapshotStore::open(state_dir.path()).current().unwrap();
        assert_eq!(restored.release_sequence, 8);
        assert_eq!(restored.payload_json, payload);
        std::fs::write(state_dir.path().join("snapshot.json"), "broken").unwrap();
        let restored = SnapshotStore::open(state_dir.path()).current().unwrap();
        assert_eq!(restored.release_sequence, 7);
    }

    #[test]
    fn restores_site_snapshot_before_pages_files_are_available() {
        let mut body: serde_json::Value = serde_json::from_str(&payload(0)).unwrap();
        let route = &mut body["snapshot"]["routes"][0];
        route["upstream_type"] = serde_json::json!("pages");
        route["pages_project_id"] = serde_json::json!(42);
        route["pages_deployment"] =
            serde_json::json!({"project_id": 42, "entry_file": "index.html"});
        let body = body.to_string();
        let digest = format!("{:x}", Sha256::digest(body.as_bytes()));
        let decoded = decode("v1", "checksum", 1, &digest, &body).unwrap();
        assert!(decoded.route_for_host("example.com").unwrap().is_pages());
        let state = tempfile::tempdir().unwrap();
        SnapshotStore::default()
            .commit(state.path(), decoded)
            .unwrap();
        let restored = SnapshotStore::open(state.path()).current().unwrap();
        assert!(restored.route_for_host("example.com").unwrap().is_pages());
        assert!(restored.pages_releases.is_empty());
    }

    #[test]
    fn matches_exact_and_single_level_wildcard_domains() {
        let routes = [
            Route {
                id: 1,
                site_name: "wildcard".into(),
                domains: vec!["*.example.com".into()],
                domain_cert_ids: vec![10],
                origin_host: String::new(),
                upstreams: vec![],
                enabled: true,
                enable_https: true,
                enable_http2: true,
                redirect_http: true,
                ..Route::default()
            },
            Route {
                id: 2,
                site_name: "exact".into(),
                domains: vec!["api.example.com".into()],
                domain_cert_ids: vec![20],
                origin_host: String::new(),
                upstreams: vec![],
                enabled: true,
                enable_https: true,
                enable_http2: true,
                redirect_http: true,
                ..Route::default()
            },
        ];
        let exact_first = [routes[1].clone(), routes[0].clone()];
        let wildcard_first = [routes[0].clone(), routes[1].clone()];
        let index = HostIndex::compile(&exact_first);
        let matched = index.lookup("API.EXAMPLE.COM.").unwrap();
        assert_eq!(matched.slot, 0);
        assert_eq!(matched.certificate_id(&exact_first), Some(20));
        let index = HostIndex::compile(&wildcard_first);
        let matched = index.lookup("a.example.com").unwrap();
        assert_eq!(matched.slot, 0);
        assert_eq!(matched.certificate_id(&wildcard_first), Some(10));
        assert!(index.lookup("a.b.example.com").is_none());
        assert!(index.lookup("example.com").is_none());
        assert!(index.lookup(".example.com").is_none());
    }

    #[test]
    fn same_site_keeps_last_matching_domain_and_its_own_certificate() {
        let routes = [Route {
            enabled: true,
            enable_https: true,
            domains: [
                "*.Example.com.",
                "www.example.com",
                "WWW.EXAMPLE.COM.",
                "*.example.com",
            ]
            .map(String::from)
            .to_vec(),
            domain_cert_ids: vec![1, 2, 0, 3],
            ..Route::default()
        }];
        let index = HostIndex::compile(&routes);
        // A more specific domain with no certificate never borrows the wildcard key.
        assert_eq!(
            index
                .lookup("www.example.com")
                .unwrap()
                .certificate_id(&routes),
            None
        );
        assert_eq!(
            index
                .lookup("img.example.com")
                .unwrap()
                .certificate_id(&routes),
            Some(3)
        );
    }

    #[test]
    fn domain_priority_uses_the_declared_spelling_before_normalization() {
        let routes = [Route {
            enabled: true,
            enable_https: true,
            domains: ["api.example.com", " *.Example.com. ", "*.example.com"]
                .map(String::from)
                .to_vec(),
            domain_cert_ids: vec![1, 2, 3],
            ..Route::default()
        }];
        let index = HostIndex::compile(&routes);
        // Trimming is for comparison only. The old selector ranked the second
        // entry as literal, so it wins both an equal-priority tie and a wildcard.
        assert_eq!(index.lookup("api.example.com").unwrap().domain, 1);
        assert_eq!(index.lookup("cdn.example.com").unwrap().domain, 1);
    }

    #[test]
    fn request_route_keeps_its_snapshot_across_reordered_releases() {
        let store = SnapshotStore::default();
        let state = tempfile::tempdir().unwrap();
        let publish = |seq, ids: &[u64]| {
            let mut doc: serde_json::Value = serde_json::from_str(&payload(0)).unwrap();
            let route = doc["snapshot"]["routes"][0].clone();
            doc["snapshot"]["routes"] = ids
                .iter()
                .map(|id| {
                    let mut entry = route.clone();
                    entry["id"] = (*id).into();
                    entry["enabled"] = (*id != 0).into();
                    entry
                })
                .collect();
            let body = doc.to_string();
            let digest = hex::encode(Sha256::digest(body.as_bytes()));
            let snapshot = decode("v", "checksum", seq, &digest, &body).unwrap();
            store.commit(state.path(), snapshot).unwrap();
            store.current().unwrap().bind_route("EXAMPLE.COM.").unwrap()
        };

        // A disabled entry must not shift the slot. The last enabled tie wins.
        let first = publish(1, &[0, 1, 2, 0]);
        let second = publish(2, &[3]);
        assert_eq!(
            (first.snapshot().release_sequence, first.route().id),
            (1, 2)
        );
        assert_eq!(
            (second.snapshot().release_sequence, second.route().id),
            (2, 3)
        );
    }

    #[test]
    fn policy_keeps_first_enabled_binding_for_a_repeated_id() {
        let mut doc: serde_json::Value = serde_json::from_str(&payload(0)).unwrap();
        let route = doc["snapshot"]["routes"][0].clone();
        doc["snapshot"]["routes"] = [(43, false), (15, true), (43, true), (43, true)]
            .into_iter()
            .map(|(id, enabled)| {
                let mut entry = route.clone();
                entry["id"] = id.into();
                entry["enabled"] = enabled.into();
                entry
            })
            .collect();
        let json = doc.to_string();
        let digest = hex::encode(Sha256::digest(json.as_bytes()));
        let snapshot = Arc::new(decode("v1", "chk", 1, &digest, &json).unwrap());
        let matched = snapshot.bind_route("example.com").unwrap();
        assert!(std::ptr::eq(matched.route(), &snapshot.config.routes[3]));
        assert!(std::ptr::eq(
            matched.waf_route(),
            &snapshot.config.routes[2]
        ));
    }

    #[test]
    fn rejects_missing_certificate_asset() {
        let payload = payload(10);
        let digest = format!("{:x}", Sha256::digest(payload.as_bytes()));
        assert!(decode("v1", "checksum", 1, &digest, &payload).is_err());
    }

    fn test_cert_and_key() -> (String, String) {
        use openssl::asn1::Asn1Time;
        use openssl::bn::{BigNum, MsbOption};
        use openssl::ec::{EcGroup, EcKey};
        use openssl::hash::MessageDigest;
        use openssl::nid::Nid;
        use openssl::x509::{X509NameBuilder, X509};

        let group = EcGroup::from_curve_name(Nid::X9_62_PRIME256V1).unwrap();
        let ec_key = EcKey::generate(&group).unwrap();
        let pkey = PKey::from_ec_key(ec_key).unwrap();
        let mut name = X509NameBuilder::new().unwrap();
        name.append_entry_by_text("CN", "example.com").unwrap();
        let name = name.build();
        let mut serial = BigNum::new().unwrap();
        serial.rand(64, MsbOption::MAYBE_ZERO, false).unwrap();
        let serial = serial.to_asn1_integer().unwrap();
        let mut builder = X509::builder().unwrap();
        builder.set_version(2).unwrap();
        builder.set_serial_number(&serial).unwrap();
        builder.set_subject_name(&name).unwrap();
        builder.set_issuer_name(&name).unwrap();
        builder.set_pubkey(&pkey).unwrap();
        let not_before = Asn1Time::days_from_now(0).unwrap();
        let not_after = Asn1Time::days_from_now(30).unwrap();
        builder.set_not_before(&not_before).unwrap();
        builder.set_not_after(&not_after).unwrap();
        builder.sign(&pkey, MessageDigest::sha256()).unwrap();
        let cert_pem = String::from_utf8(builder.build().to_pem().unwrap()).unwrap();
        let key_pem = String::from_utf8(pkey.private_key_to_pem_pkcs8().unwrap()).unwrap();
        (cert_pem, key_pem)
    }

    fn payload_with_cert(cert_id: u64, cert_pem: &str, cert_sha256: &str) -> String {
        serde_json::json!({
            "schema_version": 1,
            "contract_version": CONTRACT_VERSION,
            "required_capabilities": [
                BASE_CAPABILITY,
                POLICY_CAPABILITY,
                PROXY_CAPABILITY,
                MEMORY_KEYS_CAPABILITY
            ],
            "snapshot": {
                "routes": [{
                    "id": 1,
                    "site_name": "example",
                    "domains": ["example.com"],
                    "domain_cert_ids": [cert_id],
                    "origin_url": "http://127.0.0.1:9080",
                    "enabled": true,
                    "enable_https": true,
                    "enable_http2": true,
                    "redirect_http": false
                }],
                "edge_config": {},
                "waf": {"rule_groups": [], "bindings": []}
            },
            "assets": {
                "certificates": {
                    cert_id.to_string(): {
                        "cert_pem": cert_pem,
                        "cert_sha256": cert_sha256
                    }
                }
            }
        })
        .to_string()
    }

    #[test]
    fn snapshot_persists_zero_private_keys_and_key_ring_enforces_digest() {
        let (cert1, key1) = test_cert_and_key();
        let sha1 = certificate_pem_digest(&cert1);
        let payload1 = payload_with_cert(10, &cert1, &sha1);
        let digest1 = format!("{:x}", Sha256::digest(payload1.as_bytes()));
        let first = decode("v1", "c1", 1, &digest1, &payload1).unwrap();

        let state_dir = tempfile::tempdir().unwrap();
        let store = SnapshotStore::default();
        store.commit(state_dir.path(), first.clone()).unwrap();
        let persisted = std::fs::read_to_string(state_dir.path().join("snapshot.json")).unwrap();
        assert!(!persisted.contains("PRIVATE KEY"));
        assert!(!persisted.contains("key_pem"));
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt as _;
            let mode = std::fs::metadata(state_dir.path().join("snapshot.json"))
                .unwrap()
                .permissions()
                .mode();
            assert_eq!(mode & 0o077, 0);
        }

        let (cert2, key2) = test_cert_and_key();
        let sha2 = certificate_pem_digest(&cert2);
        let payload2 = payload_with_cert(10, &cert2, &sha2);
        let digest2 = format!("{:x}", Sha256::digest(payload2.as_bytes()));
        let second = decode("v2", "c2", 2, &digest2, &payload2).unwrap();

        let ring = CertificateKeyRing::new();
        let generation = ring.generation().unwrap();
        assert_eq!(ring.missing_for(&first), vec![(10, sha1.clone())]);

        let loaded1 = first.certificate_by_id(10).unwrap();
        assert!(ring
            .install(generation, 10, loaded1, zeroize::Zeroizing::new(key2.clone()))
            .is_err());
        ring.install(generation, 10, loaded1, zeroize::Zeroizing::new(key1))
            .unwrap();
        assert!(ring.get(10, &sha1).unwrap().http3.get().is_none());
        assert!(ring.missing_for(&first).is_empty());
        let first_key = ring.http3_key(10, loaded1).unwrap();
        assert_eq!(first_key.cert[0].as_ref(), loaded1.cert.to_der().unwrap());
        assert!(Arc::ptr_eq(
            &first_key,
            &ring.http3_key(10, loaded1).unwrap()
        ));
        let retired = Arc::downgrade(&first_key);
        drop(first_key);

        // Digest rotation invalidates stale lookups and retains nothing old after retain_for.
        assert!(ring.get(10, &sha2).is_none());
        assert_eq!(ring.missing_for(&second), vec![(10, sha2.clone())]);
        ring.retain_for(&second);
        assert!(ring.is_empty());
        assert!(ring.http3_key(10, loaded1).is_none());
        assert!(retired.upgrade().is_none());

        let loaded2 = second.certificate_by_id(10).unwrap();
        ring.install(generation, 10, loaded2, zeroize::Zeroizing::new(key2.clone()))
            .unwrap();
        let in_flight = ring.http3_key(10, loaded2).unwrap();
        ring.clear();
        assert!(ring.http3_key(10, loaded2).is_none());
        assert_eq!(Arc::strong_count(&in_flight), 1);
        assert!(ring.is_empty());
        assert!(ring.get(10, &sha2).is_none());
        assert!(ring.install(generation, 10, loaded2, zeroize::Zeroizing::new(key2)).is_err());
    }

    #[test]
    fn failed_rotation_preserves_active_certificate_key() {
        let (cert1, key1) = test_cert_and_key();
        let sha1 = certificate_pem_digest(&cert1);
        let payload1 = payload_with_cert(10, &cert1, &sha1);
        let first = decode("v1", "c1", 1, &format!("{:x}", Sha256::digest(payload1.as_bytes())), &payload1).unwrap();
        let (cert2, key2) = test_cert_and_key();
        let sha2 = certificate_pem_digest(&cert2);
        let payload2 = payload_with_cert(10, &cert2, &sha2);
        let second = decode("v2", "c2", 2, &format!("{:x}", Sha256::digest(payload2.as_bytes())), &payload2).unwrap();

        let dir = tempfile::tempdir().unwrap();
        let store = SnapshotStore::default();
        store.commit(dir.path(), first.clone()).unwrap();
        let ring = CertificateKeyRing::new();
        let generation = ring.generation().unwrap();
        ring.install(generation, 10, first.certificate_by_id(10).unwrap(), zeroize::Zeroizing::new(key1)).unwrap();
        ring.install(generation, 10, second.certificate_by_id(10).unwrap(), zeroize::Zeroizing::new(key2)).unwrap();

        // Simulate persistence failure at the previous-snapshot replacement.
        std::fs::create_dir(dir.path().join("snapshot.previous.json")).unwrap();
        assert!(store.commit(dir.path(), second).is_err());
        assert_eq!(store.current().unwrap().version, "v1");
        assert!(ring.get(10, &sha1).is_some(), "staging a rotation must preserve the active HTTPS key");
        ring.retain_for(&store.current().unwrap());
        assert!(ring.get(10, &sha1).is_some());
        assert!(ring.get(10, &sha2).is_none());
    }

    #[test]
    fn tunnel_route_validates_with_empty_origin_and_upstreams() {
        let payload = serde_json::json!({
            "schema_version": 1,
            "contract_version": CONTRACT_VERSION,
            "required_capabilities": [
                BASE_CAPABILITY,
                POLICY_CAPABILITY,
                PROXY_CAPABILITY,
                MEMORY_KEYS_CAPABILITY
            ],
            "snapshot": {
                "routes": [{
                    "id": 42,
                    "site_name": "intranet-app",
                    "domains": ["app.example.com"],
                    "domain_cert_ids": [0],
                    "origin_url": "",
                    "upstreams": [],
                    "enabled": true,
                    "enable_https": false,
                    "enable_http2": false,
                    "redirect_http": false,
                    "upstream_type": "tunnel",
                    "tunnel_id": 7
                }],
                "edge_config": {},
                "waf": {"rule_groups": [], "bindings": []}
            },
            "assets": { "certificates": {} }
        })
        .to_string();
        let digest = format!("{:x}", Sha256::digest(payload.as_bytes()));
        let applied = decode("v1", "checksum", 1, &digest, &payload).unwrap();
        let route = applied.route_for_host("app.example.com").unwrap();
        assert!(route.is_tunnel());
        assert_eq!(route.tunnel_id, Some(7));
    }

    #[test]
    fn decode_preserves_custom_pow_page_configuration() {
        let payload = serde_json::json!({
            "schema_version": 1,
            "contract_version": CONTRACT_VERSION,
            "required_capabilities": [
                BASE_CAPABILITY,
                POLICY_CAPABILITY,
                PROXY_CAPABILITY,
                MEMORY_KEYS_CAPABILITY
            ],
            "snapshot": {
                "routes": [{
                    "id": 1,
                    "site_name": "example",
                    "domains": ["example.com"],
                    "domain_cert_ids": [0],
                    "origin_url": "http://127.0.0.1:9080",
                    "enabled": true,
                    "enable_https": false,
                    "enable_http2": false,
                    "redirect_http": false
                }],
                "edge_config": {
                    "pow_page": {
                        "template": "classic",
                        "widget": "turnstile",
                        "html": "<main>{{host}}{{widget}}</main>"
                    }
                },
                "waf": {"rule_groups": [], "bindings": []}
            },
            "assets": { "certificates": {} }
        })
        .to_string();
        let digest = format!("{:x}", Sha256::digest(payload.as_bytes()));
        let applied = decode("v1", "checksum", 1, &digest, &payload).unwrap();
        let pow_page = applied.pow_page();
        assert_eq!(pow_page.template, "classic");
        assert_eq!(pow_page.widget, "turnstile");
        assert_eq!(pow_page.html, "<main>{{host}}{{widget}}</main>");
    }

    #[test]
    fn snapshot_store_enforces_monotonic_policy_snapshot_and_allows_idempotent_ip_sync() {
        use openflare_security::scoring::{
            CalibrationStatus, DisplayScale, FailurePolicy, Mode, TopologyManifest, SCOPE_REQUEST,
        };
        use openflare_security::{
            InspectionCapability, PolicySnapshotPayload, ResourceLimits, ResourceLimitsSpec,
            SignedPolicySnapshot, SnapshotProvenance, SnapshotVerifyKey,
        };

        let now_unix = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map_or(1_750_000_000, |d| d.as_secs() as i64);
        let hmac_secret = b"snapshot-store-hmac-secret-32byt";
        let provenance = SnapshotProvenance {
            engine_version: "zentinel-modsec-0.17.0".into(),
            parser_version: "libmodsecurity-3.0.13".into(),
            pingora_dependency_version: "0.9.1".into(),
            adapter_version: "openflare-edge-test".into(),
            route_and_rewrite_version: "routes-v1".into(),
            backend_semantics_version: "backend-v1".into(),
            ruleset_version: "crs-4.30".into(),
            evidence_schema_version: "scef-2.1".into(),
            group_and_family_version: "families-v1".into(),
            weight_version: "weights-v1".into(),
            exclusions_version: "exclusions-v1".into(),
            calibration_version: "np-v1".into(),
            protection_contract_version: "contract-v1".into(),
            acceptance_plan_version: "plan-v1".into(),
            acceptance_result_id: "accept-1".into(),
            policy_version: "policy-v1".into(),
            display_scale_version: "anchor-70-v1".into(),
            resource_limits_version: "limits-v1".into(),
            failure_policy_version: "failure-v1".into(),
        };
        let make_signed = |snapshot_id: &str, sequence: u64| {
            let payload = PolicySnapshotPayload {
                schema_version: 1,
                snapshot_id: snapshot_id.into(),
                policy_id: "signed-edge-policy".into(),
                sequence,
                issued_at_unix: now_unix - 10,
                expires_at_unix: Some(now_unix + 3600),
                provenance: provenance.clone(),
                mode: Mode::Enforce,
                calibration_status: CalibrationStatus::ValidatedGlobal,
                require_validated_snapshot_for_enforce: true,
                raw_block_boundary: Some(70),
                min_np_boundary: Some(70),
                display_scale: DisplayScale::ThresholdAnchor {
                    anchor_score: 70.0,
                    raw_block_boundary: 70,
                    scale_id: "anchor-70-v1".into(),
                },
                failure_policy: FailurePolicy::bounded_partial_degradation(),
                inspection_capability: InspectionCapability::BufferedFull,
                max_instances_per_group: 16,
                topology: TopologyManifest {
                    schema_version: 1,
                    group_and_family_version: "families-v1".into(),
                    weight_version: "weights-v1".into(),
                    weak_signal_budget: 20,
                    combinations_enabled: false,
                    approved_scopes: vec![SCOPE_REQUEST.into()],
                    families: vec![],
                    rules: vec![],
                    combinations: vec![],
                    combination_family_caps: Default::default(),
                    compatible_view_groups: vec![],
                },
                protected_patterns: vec![],
                resource_limits: ResourceLimitsSpec::from(&ResourceLimits::default()),
            };
            SignedPolicySnapshot::sign_hmac(payload, "hmac-k1", hmac_secret).unwrap()
        };
        let verify_keys = HashMap::from([(
            "hmac-k1".to_owned(),
            SnapshotVerifyKey::HmacSha256 {
                secret_hex: hex::encode(hmac_secret),
            },
        )]);

        let build_config = |seq: i64, signed_seq: u64, ip_checksum: &str| {
            let signed = make_signed(&format!("snap-{signed_seq}"), signed_seq);
            let payload = serde_json::json!({
                "schema_version": 1,
                "contract_version": CONTRACT_VERSION,
                "required_capabilities": [BASE_CAPABILITY, POLICY_CAPABILITY, PROXY_CAPABILITY, MEMORY_KEYS_CAPABILITY],
                "snapshot": {
                    "routes": [{
                        "id": 1,
                        "site_name": "example",
                        "domains": ["example.com"],
                        "domain_cert_ids": [0],
                        "origin_url": "http://127.0.0.1:9080",
                        "enabled": true,
                        "enable_https": false,
                        "enable_http2": false,
                        "redirect_http": false
                    }],
                    "waf": {
                        "rule_groups": [],
                        "bindings": [],
                        "ip_groups": [{
                            "id": 7,
                            "name": "g",
                            "enabled": true,
                            "checksum": ip_checksum,
                            "ip_list": ["203.0.113.1/32"]
                        }],
                        "policy_snapshot": signed,
                        "snapshot_verify_keys": verify_keys,
                    }
                },
                "assets": { "certificates": {} }
            })
            .to_string();
            let digest = format!("{:x}", Sha256::digest(payload.as_bytes()));
            decode(&format!("v{seq}"), &format!("c{seq}"), seq, &digest, &payload).unwrap()
        };

        let dir = tempfile::tempdir().unwrap();
        let store = SnapshotStore::open(dir.path());
        store.commit(dir.path(), build_config(1, 2, "ip-1")).unwrap();
        store.commit(dir.path(), build_config(2, 3, "ip-1")).unwrap();
        // Idempotent IP-group sync keeping policy sequence 3 must succeed.
        store
            .apply_ip_groups(
                dir.path(),
                &[WafIPGroup {
                    id: 7,
                    name: "g".into(),
                    enabled: true,
                    ip_list: vec!["203.0.113.2/32".into()],
                    checksum: "ip-2".into(),
                }],
            )
            .unwrap();
        // Replay/downgrade of policy_snapshot sequence 2 must be rejected even if outer release_sequence increases.
        assert!(store.commit(dir.path(), build_config(3, 2, "ip-2")).is_err());
        assert_eq!(store.current().unwrap().release_sequence, 2);
    }

    #[test]
    fn decode_validates_site_performance_capability_and_route_overrides() {
        let mut body: serde_json::Value = serde_json::from_str(&payload(0)).unwrap();
        body["required_capabilities"]
            .as_array_mut()
            .unwrap()
            .push(serde_json::json!("site-performance-v1"));
        body["snapshot"]["routes"][0]["performance"] = serde_json::json!({
            "max_retries": 2,
            "read_timeout": 0,
            "gzip_enabled": false
        });
        let encoded = body.to_string();
        let digest = format!("{:x}", Sha256::digest(encoded.as_bytes()));
        let decoded = decode("v1", "checksum", 1, &digest, &encoded).unwrap();
        let route_perf = decoded.routes().next().unwrap().performance.as_deref().unwrap();
        assert_eq!(route_perf.max_retries, Some(2));

        body["snapshot"]["routes"][0]["performance"] = serde_json::json!({
            "max_retries": 0
        });
        let invalid = body.to_string();
        let invalid_digest = format!("{:x}", Sha256::digest(invalid.as_bytes()));
        assert!(decode("v2", "checksum2", 2, &invalid_digest, &invalid).is_err());
    }

    #[test]
    fn decode_validates_cache_scope_capability_and_rotates_cache_digest_on_policy_change() {
        let decode_body = |body: &serde_json::Value| {
            let encoded = body.to_string();
            let digest = format!("{:x}", Sha256::digest(encoded.as_bytes()));
            decode("v1", "checksum", 1, &digest, &encoded)
        };

        let mut body: serde_json::Value = serde_json::from_str(&payload(0)).unwrap();
        body["snapshot"]["routes"][0]["cache_enabled"] = serde_json::json!(true);
        body["snapshot"]["routes"][0]["cache_policy"] = serde_json::json!("static");
        body["snapshot"]["routes"][0]["cache_share_scope"] = serde_json::json!("public_paths");
        body["snapshot"]["routes"][0]["cache_public_paths"] = serde_json::json!(["/assets/"]);
        assert!(decode_body(&body).is_err());

        body["required_capabilities"]
            .as_array_mut()
            .unwrap()
            .push(serde_json::json!(CACHE_SCOPE_CAPABILITY));
        let mut applied = decode_body(&body).unwrap();
        let route_id = applied.routes().next().unwrap().id;
        let base_digest = applied.cache_routes.get(&route_id).unwrap().clone();

        // Rejects empty public_paths and traversal segments.
        let mut invalid = body.clone();
        invalid["snapshot"]["routes"][0]["cache_public_paths"] = serde_json::json!([]);
        assert!(decode_body(&invalid).is_err());
        invalid["snapshot"]["routes"][0]["cache_public_paths"] =
            serde_json::json!(["/assets/../secret"]);
        assert!(decode_body(&invalid).is_err());
        invalid["snapshot"]["routes"][0]["cache_public_paths"] =
            serde_json::json!([format!("/{}", "a".repeat(MAX_CACHE_SCOPE_PATH_BYTES))]);
        assert!(decode_body(&invalid).is_err());
        invalid["snapshot"]["routes"][0]["cache_public_paths"] = serde_json::json!([format!(
            "/{}",
            "a".repeat(MAX_CACHE_SCOPE_PATH_BYTES - 1)
        )]);
        assert!(decode_body(&invalid).is_ok());

        // A sharing scope change rotates keys. Access-only updates do not.
        let mut protected = body.clone();
        protected["snapshot"]["routes"][0]["cache_share_scope"] =
            serde_json::json!("edge_protected");
        protected["snapshot"]["routes"][0]["cache_public_paths"] = serde_json::json!([]);
        let protected_applied = decode_body(&protected).unwrap();
        assert_ne!(
            base_digest,
            *protected_applied.cache_routes.get(&route_id).unwrap()
        );

        applied.config.waf.ip_groups.push(WafIPGroup {
            id: 99,
            name: "allow".into(),
            enabled: true,
            ip_list: vec!["198.51.100.1/32".into()],
            checksum: "sum-1".into(),
        });
        assert!(applied.merge_ip_groups(&[WafIPGroup {
            id: 99,
            name: "allow".into(),
            enabled: true,
            ip_list: vec!["198.51.100.2/32".into()],
            checksum: "sum-2".into(),
        }]));
        assert_eq!(base_digest, applied.cache_routes[&route_id]);
        assert_eq!(base_digest, compute_cache_routes(&applied.config).unwrap()[&route_id]);
        applied.config.routes[0].origin_host = "new.example.com".into();
        assert_ne!(base_digest, compute_cache_routes(&applied.config).unwrap()[&route_id]);

        let mut adv = body.clone();
        adv["snapshot"]["routes"][0]["cache_advanced"] = serde_json::json!({
            "cache_key": {
                "query_mode": "ignore_list",
                "query_params": ["utm_*"],
                "extra_vary_headers": ["x-device-class"]
            },
            "signed_url": {
                "enabled": true,
                "secret": "0123456789abcdef0123456789abcdef",
                "paths": ["/downloads/"],
                "sign_param": "sign",
                "expires_param": "expires",
                "bind_client_ip": false,
                "clock_skew_sec": 30
            }
        });
        assert!(decode_body(&adv).is_err());

        adv["required_capabilities"]
            .as_array_mut()
            .unwrap()
            .push(serde_json::json!(CACHE_ADVANCED_CAPABILITY));
        let adv_applied = decode_body(&adv).unwrap();
        let adv_digest_1 = adv_applied.cache_routes.get(&route_id).unwrap().clone();

        let mut rotated = adv.clone();
        rotated["snapshot"]["routes"][0]["cache_advanced"]["signed_url"]["secret"] =
            serde_json::json!("{{SECRET_c4rdw8vr}}");
        assert_eq!(adv_digest_1, decode_body(&rotated).unwrap().cache_routes[&route_id]);

        adv["snapshot"]["routes"][0]["cache_purge_generation"] = serde_json::json!(2);
        let adv_purged = decode_body(&adv).unwrap();
        assert_eq!(
            adv_digest_1,
            *adv_purged.cache_routes.get(&route_id).unwrap()
        );

        let mut forbidden_vary = adv.clone();
        forbidden_vary["snapshot"]["routes"][0]["cache_advanced"]["cache_key"]
            ["extra_vary_headers"] = serde_json::json!(["Cookie"]);
        assert!(decode_body(&forbidden_vary).is_err());

        let mut bad_query_param = adv.clone();
        bad_query_param["snapshot"]["routes"][0]["cache_advanced"]["cache_key"]["query_params"] =
            serde_json::json!(["utm**"]);
        assert!(decode_body(&bad_query_param).is_err());

        let mut too_many_vary = adv.clone();
        too_many_vary["snapshot"]["routes"][0]["cache_advanced"]["cache_key"]
            ["extra_vary_headers"] = serde_json::json!([
            "x-h1", "x-h2", "x-h3", "x-h4", "x-h5", "x-h6", "x-h7", "x-h8", "x-h9"
        ]);
        assert!(decode_body(&too_many_vary).is_err());

        let mut bad_sign_param = adv.clone();
        bad_sign_param["snapshot"]["routes"][0]["cache_advanced"]["signed_url"]["sign_param"] =
            serde_json::json!("bad param");
        assert!(decode_body(&bad_sign_param).is_err());

        let mut too_many_paths = adv.clone();
        let paths: Vec<String> = (0..33).map(|i| format!("/p{i}/")).collect();
        too_many_paths["snapshot"]["routes"][0]["cache_advanced"]["signed_url"]["paths"] =
            serde_json::json!(paths);
        assert!(decode_body(&too_many_paths).is_err());
    }
}
