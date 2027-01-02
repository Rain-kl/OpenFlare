mod auth;
mod limits;
mod pow;
mod service_worker;
pub mod signed_url;
mod waf;

pub(crate) use openflare_security::attack::attack_rule_catalog;
pub(crate) use auth::has_site_ticket;
pub use auth::{basic_auth, site_auth, site_auth_login, SITE_AUTH_PATH, SITE_OIDC_COOKIE};
pub use limits::{
    request_rate_limit, request_rate_limit_with_burst, ConcurrencyLimiter, RateLimiter,
    RequestPermit,
};
pub(crate) use pow::{html_escape, validate as validate_pow};
pub use pow::{
    pow_required, pow_static, render_pow_challenge, session_cookie, PowState, POW_API_PREFIX,
    POW_STATIC_PREFIX,
};
pub(crate) use service_worker::select as service_worker;
pub use signed_url::{requires_signed_url, verify_signed_url};
pub(crate) use waf::{compile as compile_waf, sync_snapshot_registry, DetectionBatch};
pub use waf::{has_waf_pow, CompiledWaf, WafAudit, WafDecision, WafPrecheck, WafRequest};

use crate::geoip::GeoResult;
use std::{
    collections::HashMap,
    time::{SystemTime, UNIX_EPOCH},
};

const EDGE_INTERNAL_COOKIES: [&str; 3] =
    [auth::SITE_AUTH_COOKIE, SITE_OIDC_COOKIE, pow::POW_COOKIE];

pub(crate) fn is_site_cookie(pair: &str) -> bool {
    pair.split_once('=')
        .is_some_and(|(name, _)| matches!(name.trim(), auth::SITE_AUTH_COOKIE | SITE_OIDC_COOKIE))
}

// Cookies can outlive a route's authentication mode. Never forward a stale verifier.
pub(crate) fn upstream_cookies(headers: &http::HeaderMap, compute: bool) -> Option<String> {
    let cookies = headers.get_all(http::header::COOKIE);
    let parts = || {
        cookies
            .iter()
            .filter_map(|v| v.to_str().ok())
            .flat_map(|v| v.split(';'))
            .map(str::trim)
    };
    if !compute && !parts().any(is_site_cookie) {
        return None;
    }
    let mut filtered = String::new();
    for part in parts() {
        if part.is_empty() || is_site_cookie(part) {
            continue;
        }
        if compute
            && part
                .split_once('=')
                .is_none_or(|(name, _)| name.trim() == pow::POW_COOKIE)
        {
            continue;
        }
        if !filtered.is_empty() {
            filtered.push_str("; ");
        }
        filtered.push_str(part);
    }
    Some(filtered)
}

#[derive(Debug, Clone, Default)]
pub struct RequestContext {
    pub method: String,
    pub host: String,
    pub path: String,
    pub query: String,
    pub remote_addr: String,
    pub user_agent: String,
    pub cookie: String,
    pub authorization: String,
    pub content_type: String,
    pub body: Vec<u8>,
    pub origin_header: Option<String>,
    pub accept_language: String,
    pub authority: String,
    pub geo: Option<GeoResult>,
    pub trusted_https: bool,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum PolicyDecision {
    Continue,
    Respond {
        status: u16,
        headers: Vec<(String, String)>,
        body: String,
    },
}

fn with_brand_mark(html: &str) -> String {
    html.replace(
        "<!-- openflare-brand -->",
        include_str!("../../../shared/edgeassets/pow_static/img/openflare-mark.svg"),
    )
}

pub use openflare_security::features::{ip_in_cidr, normalize_ip, parse_normalized_ip};
pub(super) use openflare_security::features::is_safe_whitelist_path;

pub fn cookie_values<'a>(cookie: &'a str, name: &'a str) -> impl Iterator<Item = &'a str> {
    cookie.split(';').filter_map(move |part| {
        let (key, value) = part.trim().split_once('=')?;
        (key == name).then_some(value)
    })
}
pub fn unix_now() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or_default()
}
pub fn parse_form(body: &[u8]) -> HashMap<String, String> {
    String::from_utf8_lossy(body)
        .split('&')
        .filter_map(|pair| {
            let (key, value) = pair.split_once('=')?;
            Some((percent_decode(key), percent_decode(value)))
        })
        .collect()
}
pub fn percent_decode(value: &str) -> String {
    let bytes = value.as_bytes();
    let mut output = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'+' {
            output.push(b' ');
            i += 1;
        } else if i + 2 < bytes.len()
            && bytes[i] == b'%'
            && bytes[i + 1..i + 3].iter().all(u8::is_ascii_hexdigit)
        {
            if let Ok(byte) = u8::from_str_radix(&value[i + 1..i + 3], 16) {
                output.push(byte);
                i += 3;
            } else {
                output.push(bytes[i]);
                i += 1;
            }
        } else {
            output.push(bytes[i]);
            i += 1;
        }
    }
    String::from_utf8_lossy(&output).into_owned()
}
pub fn encode_uri(value: &str) -> String {
    const HEX: &[u8] = b"0123456789ABCDEF";
    let mut encoded = String::with_capacity(value.len());
    for b in value.bytes() {
        if b.is_ascii_alphanumeric() || matches!(b, b'-' | b'.' | b'_' | b'~') {
            encoded.push(b as char);
        } else {
            encoded.push('%');
            encoded.push(HEX[(b >> 4) as usize] as char);
            encoded.push(HEX[(b & 15) as usize] as char);
        }
    }
    encoded
}
fn is_safe_redirect(value: &str) -> bool {
    value.starts_with('/')
        && !value.starts_with("//")
        && !value
            .bytes()
            .any(|b| b.is_ascii_control() || b == b' ' || b == b'\\')
}
fn safe_redirect(value: &str) -> String {
    if is_safe_redirect(value) {
        value.into()
    } else {
        "/".into()
    }
}
fn query_suffix(query: &str) -> String {
    if query.is_empty() {
        String::new()
    } else {
        format!("?{query}")
    }
}
pub fn constant_time_equal(left: &[u8], right: &[u8]) -> bool {
    left.len() == right.len()
        && left
            .iter()
            .zip(right)
            .fold(0, |diff, (l, r)| diff | (l ^ r))
            == 0
}
pub fn hex(bytes: impl AsRef<[u8]>) -> String {
    hex::encode(bytes)
}

#[cfg(test)]
mod tests {
    use super::auth::{site_auth_signature, SITE_AUTH_COOKIE};
    use super::limits::{calculate_burst, parse_rate};
    use super::pow::{PowChallenge, POW_COOKIE};
    use super::*;
    use crate::geoip::geo_region;
    use crate::pages::{pages_api_target, pages_resolve};
    use crate::protocol::config::{LimitConfig, WafBinding, WafGraph, WafNode};
    use crate::protocol::config::{PagesDeployment, PoWConfig, PoWPageConfig, Route, WafDocument};
    use base64::{engine::general_purpose::STANDARD as Base64, Engine as _};
    use sha2::{Digest, Sha256};
    use std::path::Path;
    use std::time::Instant;

    fn route() -> Route {
        Route {
            id: 1,
            site_name: "site".into(),
            domains: vec!["example.com".into()],
            domain_cert_ids: vec![0],
            origin_url: Default::default(),
            origin_host: String::new(),
            custom_headers: vec![],
            cache: None,
            cache_purge_generation: 0,
            cache_purge_history: vec![],
            signed_url: None,
            upstreams: vec![],
            enabled: true,
            enable_https: true,
            enable_http2: true,
            redirect_http: true,
            limit: LimitConfig::default(),
            pow_enabled: false,
            pow: None,
            basic_auth_enabled: false,
            basic_auth_username: "user".into(),
            basic_auth_password: "pass".into(),
            site_auth_ttl_hours: 2,
            site_auth_key: "32bytes".into(),
            site_oidc_url: String::new(),
            upstream_type: String::new(),
            tunnel_id: None,
            compute_project_id: None,
            compute_region_id: 0,
            pages: None,
            performance: None,
        }
    }
    fn context() -> RequestContext {
        RequestContext {
            method: "GET".into(),
            host: "example.com".into(),
            path: "/private".into(),
            query: String::new(),
            remote_addr: "192.0.2.1".into(),
            user_agent: "curl/8".into(),
            cookie: String::new(),
            authorization: String::new(),
            content_type: String::new(),
            body: Vec::new(),
            origin_header: None,
            accept_language: String::new(),
            authority: "example.com".into(),
            trusted_https: false,
            geo: None,
        }
    }
    fn next_node(kind: &str, next: &str) -> WafNode {
        WafNode {
            node_type: kind.into(),
            config: serde_json::Value::Null,
            next: HashMap::from([("next".into(), next.into())]),
        }
    }

    #[test]
    fn site_auth_redirect_and_cookie_signature_match() {
        let route = route();
        let context = context();
        assert_eq!(
            site_auth(&route, &context, true, 100),
            PolicyDecision::Respond {
                status: 303,
                headers: vec![
                    (
                        "Location".into(),
                        "/.openflare/site-auth?next=%2Fprivate".into()
                    ),
                    ("Cache-Control".into(), "private, no-store".into())
                ],
                body: String::new()
            }
        );
        let signature = site_auth_signature(&route.site_auth_key, &context.host, 200);
        let signed = RequestContext {
            cookie: format!("{SITE_AUTH_COOKIE}=200.{signature}"),
            ..context
        };
        assert_eq!(
            site_auth(&route, &signed, true, 100),
            PolicyDecision::Continue
        );
    }
    #[test]
    fn basic_auth_uses_constant_time_expected_header() {
        let mut route = route();
        route.basic_auth_enabled = true;
        let context = RequestContext {
            authorization: format!("Basic {}", Base64.encode("user:pass")),
            ..context()
        };
        assert_eq!(basic_auth(&route, &context), PolicyDecision::Continue);
    }
    #[test]
    fn rate_limit_matches_burst_and_rejects_after_burst() {
        let limiter = RateLimiter::default();
        let start = Instant::now();
        assert_eq!(calculate_burst(parse_rate("10r/s").unwrap()), 20);
        assert_eq!(calculate_burst(parse_rate("10r/m").unwrap()), 5);
        for _ in 0..21 {
            assert!(request_rate_limit(
                &limiter,
                "site",
                "192.0.2.1",
                "10r/s",
                start
            ));
        }
        assert!(!request_rate_limit(
            &limiter,
            "site",
            "192.0.2.1",
            "10r/s",
            start
        ));
    }
    #[test]
    fn waf_graph_executes_ip_group_and_block() {
        let mut route = route();
        let context = context();
        let mut block = next_node("block", "");
        block.node_type = "block".into();
        block.config = serde_json::json!({"status_code":403,"response_body":"blocked"});
        let mut ip = WafNode {
            node_type: "ip_match".into(),
            config: serde_json::json!({"ip_group_ids":[7]}),
            next: HashMap::from([
                ("true".into(), "block".into()),
                ("false".into(), "allow".into()),
            ]),
        };
        ip.node_type = "ip_match".into();
        let mut allow = next_node("allow", "");
        allow.node_type = "allow".into();
        let mut start = next_node("start", "ip");
        start.node_type = "start".into();
        let graph = WafGraph {
            entry: "start".into(),
            nodes: HashMap::from([
                ("start".into(), start),
                ("ip".into(), ip),
                ("block".into(), block),
                ("allow".into(), allow),
            ]),
        };
        let mut document = WafDocument {
            rule_groups: vec![crate::protocol::config::WafRuleGroup {
                id: 7,
                name: "global".into(),
                enabled: true,
                is_global: true,
                graph,
            }],
            ip_groups: vec![crate::protocol::config::WafIPGroup {
                id: 7,
                name: "group".into(),
                enabled: true,
                checksum: String::new(),
                ip_list: vec!["192.0.2.0/24".into()],
            }],
            bindings: vec![WafBinding {
                route_id: route.id,
                site_name: route.site_name.clone(),
                rule_group_ids: vec![],
            }],
            ..Default::default()
        };
        document.request_whitelist = serde_json::from_value(serde_json::json!([
            {"domain":"example.test", "path_match":"exact", "path":"/health"},
            {"domain":"example.test", "path_match":"prefix", "path":"/public/"},
            {"domain":"*.example.test", "path_match":"suffix", "path":".webp"},
            {"domain":"*.example.test", "path_match":"regex", "path":"^/hooks/[0-9]+$"}
        ]))
        .unwrap();
        let waf = compile_waf(&document).unwrap();
        let evaluate = |context: &RequestContext, route: &Route| {
            waf.execute(
                &document,
                route,
                WafRequest {
                    context,
                    headers: &http::HeaderMap::new(),
                    version: http::Version::HTTP_11,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap()
        };
        let (decision, audit) = evaluate(&context, &route);
        let audit = audit.unwrap();
        assert_eq!(audit.flow_id, 7);
        assert_eq!(audit.flow_node_id, "ip");
        assert_eq!(audit.reason, "ip_match");
        assert_eq!(
            decision,
            WafDecision::Block {
                status: 403,
                body: "blocked".into()
            }
        );
        // Whitelist must NOT bypass IP blocks.
        let blocked_ip_whitelisted_path = RequestContext {
            host: "example.test".into(),
            path: "/health".into(),
            ..context.clone()
        };
        assert_eq!(
            evaluate(&blocked_ip_whitelisted_path, &route).0,
            WafDecision::Block {
                status: 403,
                body: "blocked".into()
            }
        );
        for (host, path, matched) in [
            ("example.test", "/health", true),
            ("example.test", "/public/file", true),
            ("app.example.test", "/images/a.webp", true),
            ("app.example.test", "/hooks/12", true),
            ("example.test", "/health/check", false),
            ("example.test", "/publicity/file", false),
            ("example.test", "/images/a.webp", false),
            ("deep.app.example.test", "/images/a.webp", false),
            ("example.test.other", "/health", false),
            ("app.example.test", "/hooks/name", false),
        ] {
            assert_eq!(waf.is_whitelisted(host, path), matched, "{host}{path}");
        }
        route.id = 2;
        let other = RequestContext {
            remote_addr: "198.51.100.1".into(),
            ..context
        };
        assert_eq!(evaluate(&other, &route).0, WafDecision::Allow);
    }
    #[test]
    fn geo_region_matches_country_subdivision_format() {
        assert_eq!(geo_region(Some("US"), Some("CA")).as_deref(), Some("US-CA"));
        assert_eq!(
            geo_region(Some("US"), Some("US-CA")).as_deref(),
            Some("US-CA")
        );
        assert_eq!(geo_region(Some("US"), None), None);
        assert_eq!(geo_region(None, Some("CA")), None);
    }

    #[test]
    fn pow_html_challenge_matches_runtime_shape() {
        let mut route = route();
        route.pow_enabled = true;
        route.pow = Some(PoWConfig {
            difficulty: 4,
            algorithm: "fast".into(),
            challenge_ttl: 300,
            ..Default::default()
        });
        let mut context = context();
        context.accept_language = "zh-CN,zh;q=0.9".into();
        let challenge = PowChallenge {
            data: "randomdata".into(),
            difficulty: 4,
            host: context.host.clone(),
            site: route.site_name.clone(),
            redir: "/".into(),
            algorithm: "fast".into(),
            session_ttl: 600,
            expires_at: 400,
        };
        let html = render_pow_challenge(
            route.pow.as_ref().unwrap(),
            &route,
            &PoWPageConfig::default(),
            &context,
            "id-1",
            &challenge,
        );
        assert!(html.contains(r#"<script id="openflare-pow-config" type="application/json">"#));
        assert!(html.contains(r#"<script type="module" src="/.within.website/x/cmd/anubis/static/js/main.mjs"></script>"#));
        assert!(html.contains(r#""id":"id-1""#));
        assert!(html.contains(r#""randomData":"randomdata""#));
        assert!(html.contains(r#""challengeTTL":300"#));
        assert!(
            html.contains("正在确认你是不是机器人") || html.contains("正在确认你是不是机器人！")
        );
        assert!(html.contains(r#"<openflare-pow appearance="progress"></openflare-pow>"#));
        assert!(html.contains(r#"class="brand-icon""#));
        assert!(!html.contains("<!-- openflare-brand -->"));
        assert!(html.contains("</script>\n</body>"));
    }

    #[test]
    fn pow_custom_html_preserves_custom_markup_and_widget_style() {
        let mut route = route();
        route.pow_enabled = true;
        route.pow = Some(PoWConfig {
            difficulty: 4,
            algorithm: "fast".into(),
            challenge_ttl: 300,
            ..Default::default()
        });
        let mut context = context();
        context.accept_language = "en-US".into();
        let challenge = PowChallenge {
            data: "randomdata".into(),
            difficulty: 4,
            host: context.host.clone(),
            site: route.site_name.clone(),
            redir: "/".into(),
            algorithm: "fast".into(),
            session_ttl: 600,
            expires_at: 400,
        };
        let custom_page = PoWPageConfig {
            template: "shield".into(),
            widget: "turnstile".into(),
            html: "<!DOCTYPE html><html><head><script>const o = {{a: 1}}; const s = '</body>';</script></head><BODY><h1>Custom {{host}}</h1>{{widget}}{{{widget}}} {{ title }} {{host}x {{unknown}}</BODY></html>".into(),
        };
        let html = render_pow_challenge(
            route.pow.as_ref().unwrap(),
            &route,
            &custom_page,
            &context,
            "id-custom",
            &challenge,
        );
        assert!(html.contains("<h1>Custom example.com</h1>"));
        assert!(html.contains(
            r#"<openflare-pow appearance="turnstile"></openflare-pow>{<openflare-pow appearance="turnstile"></openflare-pow>}"#
        ));
        assert!(html.contains("const o = {{a: 1}};"));
        assert!(html.contains("const s = '</body>';"));
        assert!(html.contains("{{ title }} {{host}x {{unknown}}"));
        assert!(html.contains("</script>\n</BODY></html>"));
        assert!(!html.contains("const s = '<script"));

        let blank_page = PoWPageConfig {
            template: "classic".into(),
            widget: "progress".into(),
            html: "   \n".into(),
        };
        let fallback_html = render_pow_challenge(
            route.pow.as_ref().unwrap(),
            &route,
            &blank_page,
            &context,
            "id-blank",
            &challenge,
        );
        assert!(fallback_html.contains("pensive.webp"));
        assert!(fallback_html.contains(r#"class="brand-icon""#));

        let fragment_page = PoWPageConfig {
            template: "shield".into(),
            widget: "progress".into(),
            html: "<main>{{widget}}</main>".into(),
        };
        let fragment_html = render_pow_challenge(
            route.pow.as_ref().unwrap(),
            &route,
            &fragment_page,
            &context,
            "id-fragment",
            &challenge,
        );
        assert!(fragment_html
            .starts_with(r#"<main><openflare-pow appearance="progress"></openflare-pow></main>"#));
        assert!(fragment_html.contains(r#"<script id="openflare-pow-config""#));
    }

    #[test]
    fn pow_static_assets_are_embedded_and_path_lookup_is_safe() {
        assert!(pow_static("js/main.mjs").is_some());
        assert_eq!(
            pow_static("js/main.mjs").unwrap().1,
            "text/javascript; charset=utf-8"
        );
        assert!(pow_static("css/xess.css").is_some());
        assert_eq!(
            pow_static("img/openflare-mark.svg").unwrap().1,
            "image/svg+xml"
        );
        assert!(pow_static("locales/challenge.zh-CN.json").is_some());
        assert!(pow_static("../secret").is_none());
        assert!(pow_static("missing.js").is_none());
    }

    #[test]
    fn pow_issue_verify_and_replay_are_bound_to_site() {
        let mut route = route();
        route.pow_enabled = true;
        route.pow = Some(PoWConfig {
            difficulty: 1,
            session_ttl: 600,
            challenge_ttl: 300,
            ..Default::default()
        });
        let state = PowState::default();
        let context = context();
        let (challenge_id, challenge) = state
            .issue(route.pow.as_ref().unwrap(), &route, &context, 100)
            .unwrap();
        let mut nonce = 0;
        let hash = loop {
            let hash = hex(Sha256::digest(
                format!("{}{}", challenge.data, nonce).as_bytes(),
            ));
            if hash.starts_with('0') {
                break hash;
            }
            nonce += 1;
        };
        let (token, _, _) = state
            .verify(
                &route,
                &context,
                &challenge_id,
                &hash,
                &nonce.to_string(),
                100,
            )
            .unwrap();
        let cookie = format!("{POW_COOKIE}={token}");
        assert!(state.valid_session(&context.host, &cookie, 101).is_some());
        assert_eq!(
            state
                .verify(
                    &route,
                    &context,
                    &challenge_id,
                    &hash,
                    &nonce.to_string(),
                    101
                )
                .unwrap_err(),
            410
        );
    }

    #[test]
    fn pow_valid_session_checks_all_matching_cookies() {
        let mut route = route();
        route.pow_enabled = true;
        route.pow = Some(PoWConfig {
            difficulty: 1,
            session_ttl: 600,
            challenge_ttl: 300,
            ..Default::default()
        });
        let state = PowState::default();
        let context = context();

        let solve = |now| {
            let (id, challenge) = state
                .issue(route.pow.as_ref().unwrap(), &route, &context, now)
                .unwrap();
            let mut nonce = 0;
            let hash = loop {
                let hash = hex(Sha256::digest(
                    format!("{}{}", challenge.data, nonce).as_bytes(),
                ));
                if hash.starts_with('0') {
                    break hash;
                }
                nonce += 1;
            };
            state
                .verify(&route, &context, &id, &hash, &nonce.to_string(), now)
                .unwrap()
                .0
        };

        let expired_token = solve(100);
        let valid_token = solve(800);
        let stale_and_valid = format!("other=1; {POW_COOKIE}=stale; {POW_COOKIE}={valid_token}");
        assert_eq!(
            state.valid_session(&context.host, &stale_and_valid, 801),
            Some(valid_token.clone())
        );

        let expired_and_valid = format!(
            "preexisting=1; {POW_COOKIE}={expired_token}; {POW_COOKIE}={valid_token}"
        );
        assert_eq!(
            state.valid_session(&context.host, &expired_and_valid, 801),
            Some(valid_token)
        );
        assert!(state
            .valid_session(&context.host, &format!("{POW_COOKIE}={expired_token}"), 801)
            .is_none());
    }

    #[test]
    fn site_auth_validates_when_other_or_stale_cookies_precede_valid_cookie() {
        let mut route = route();
        route.site_auth_ttl_hours = 1;
        route.site_auth_key = "secret".into();
        let expiry = 500;
        let signature = site_auth_signature(&route.site_auth_key, "example.com", expiry);
        let mut req = context();
        req.cookie = format!(
            "other=1; {SITE_AUTH_COOKIE}=stale.bad; {SITE_AUTH_COOKIE}={expiry}.{signature}"
        );
        assert!(auth::valid_site_auth_cookie(&route, &req, 200));
        let mut headers = http::HeaderMap::new();
        headers.append(http::header::COOKIE, req.cookie.parse().unwrap());
        let extra = format!("{SITE_OIDC_COOKIE}=secret; {POW_COOKIE}=token; theme=dark");
        headers.append(http::header::COOKIE, extra.parse().unwrap());
        assert_eq!(
            upstream_cookies(&headers, false).unwrap(),
            format!("other=1; {POW_COOKIE}=token; theme=dark")
        );
        assert_eq!(
            upstream_cookies(&headers, true).unwrap(),
            "other=1; theme=dark"
        );
    }
    #[test]
    fn pages_paths_are_contained_and_api_target_is_rewritten() {
        let deployment = PagesDeployment {
            entry_file: "index.html".into(),
            api_proxy_enabled: true,
            api_proxy_path: "/api".into(),
            api_proxy_pass: "https://api.example.com/base".into(),
            api_proxy_rewrite: "/v1".into(),
            ..Default::default()
        };
        assert_eq!(
            pages_api_target(&deployment, "/api/users?x=1")
                .unwrap()
                .as_str(),
            "https://api.example.com/v1/users?x=1"
        );
        assert!(pages_resolve(&deployment, Path::new("/tmp/pages"), "/../etc/passwd").is_none());

        let mut pages_route = route();
        pages_route.upstream_type = "pages".into();
        pages_route.pages = Some(deployment);
        pages_route.basic_auth_enabled = true;
        pages_route.basic_auth_username = "alice".into();
        pages_route.basic_auth_password = "secret".into();
        let mut ctx = RequestContext {
            method: "GET".into(),
            host: "pages.example".into(),
            path: "/api/users".into(),
            ..Default::default()
        };
        assert!(matches!(
            basic_auth(&pages_route, &ctx),
            PolicyDecision::Respond { status: 401, .. }
        ));
        ctx.authorization = format!("Basic {}", Base64.encode("alice:secret"));
        assert_eq!(basic_auth(&pages_route, &ctx), PolicyDecision::Continue);
    }
    #[test]
    fn waf_whitelist_matches_domains_case_insensitively() {
        let doc = WafDocument {
            request_whitelist: vec![crate::protocol::config::WafWhitelistEntry {
                domain: "API.Example.COM".into(),
                path: "/healthz".into(),
                path_match: crate::protocol::config::WafPathMatch::Exact,
            }],
            ..Default::default()
        };
        let compiled = waf::compile(&doc).expect("compile waf");
        assert!(compiled.is_whitelisted("api.example.com", "/healthz"));
        assert!(compiled.is_whitelisted("API.EXAMPLE.COM", "/healthz"));
        assert!(!compiled.is_whitelisted("other.example.com", "/healthz"));
    }

    #[test]
    fn waf_precheck_short_circuits_and_defers_body_inspection_cleanly() {
        let mut route = route();
        let allow = WafNode {
            node_type: "allow".into(),
            config: serde_json::Value::Null,
            next: HashMap::new(),
        };
        let block = WafNode {
            node_type: "block".into(),
            config: serde_json::json!({"status_code": 403, "response_body": "blocked"}),
            next: HashMap::new(),
        };
        let ip_allow_before_attack = crate::protocol::config::WafRuleGroup {
            id: 1,
            name: "ip-bypass".into(),
            enabled: true,
            is_global: false,
            graph: WafGraph {
                entry: "start".into(),
                nodes: HashMap::from([
                    ("start".into(), next_node("start", "ip")),
                    (
                        "ip".into(),
                        WafNode {
                            node_type: "ip_match".into(),
                            config: serde_json::json!({"ips": ["192.0.2.1"]}),
                            next: HashMap::from([
                                ("true".into(), "allow".into()),
                                ("false".into(), "attack".into()),
                            ]),
                        },
                    ),
                    (
                        "attack".into(),
                        WafNode {
                            node_type: "attack_protection".into(),
                            config: serde_json::json!({
                                "id": 11,
                                "name": "strict",
                                "levels": {"malformed_http": "balanced", "csrf": "balanced"}
                            }),
                            next: HashMap::from([
                                ("true".into(), "allow".into()),
                                ("false".into(), "block".into()),
                            ]),
                        },
                    ),
                    ("allow".into(), allow.clone()),
                    ("block".into(), block.clone()),
                ]),
            },
        };
        let observe_group = crate::protocol::config::WafRuleGroup {
            id: 2,
            name: "observe-only".into(),
            enabled: true,
            is_global: false,
            graph: WafGraph {
                entry: "attack".into(),
                nodes: HashMap::from([
                    (
                        "attack".into(),
                        WafNode {
                            node_type: "attack_protection".into(),
                            config: serde_json::json!({
                                "id": 12,
                                "name": "observe",
                                "levels": {"sql_injection": "observe"}
                            }),
                            next: HashMap::from([
                                ("true".into(), "allow".into()),
                                ("false".into(), "block".into()),
                            ]),
                        },
                    ),
                    ("allow".into(), allow.clone()),
                    ("block".into(), block.clone()),
                ]),
            },
        };
        let ip_block_group = crate::protocol::config::WafRuleGroup {
            id: 3,
            name: "ip-block".into(),
            enabled: true,
            is_global: false,
            graph: WafGraph {
                entry: "ip".into(),
                nodes: HashMap::from([
                    (
                        "ip".into(),
                        WafNode {
                            node_type: "ip_match".into(),
                            config: serde_json::json!({"ips": ["198.51.100.9"]}),
                            next: HashMap::from([
                                ("true".into(), "block".into()),
                                ("false".into(), "allow".into()),
                            ]),
                        },
                    ),
                    ("allow".into(), allow),
                    ("block".into(), block),
                ]),
            },
        };
        let mut document = WafDocument {
            request_whitelist: vec![crate::protocol::config::WafWhitelistEntry {
                domain: "example.com".into(),
                path: "/exempt".into(),
                path_match: crate::protocol::config::WafPathMatch::Exact,
            }],
            rule_groups: vec![ip_allow_before_attack, observe_group, ip_block_group],
            bindings: vec![WafBinding {
                route_id: route.id,
                site_name: route.site_name.clone(),
                rule_group_ids: vec![1],
            }],
            ..Default::default()
        };
        let waf = waf::compile(&document).unwrap();
        let base_ctx = RequestContext {
            method: "POST".into(),
            path: "/v1/chat/completions".into(),
            ..context()
        };
        let run_precheck =
            |doc: &WafDocument, r: &Route, ctx: &RequestContext, headers: &http::HeaderMap| {
                waf.precheck(
                    doc,
                    r,
                    WafRequest {
                        context: ctx,
                        headers,
                        version: http::Version::HTTP_2,
                        https: true,
                        body_truncated: false,
                    },
                    false,
                )
                .unwrap()
            };

        // 1. Whitelist skips attack_protection without needing body buffering.
        let non_whitelisted_ip = RequestContext {
            remote_addr: "203.0.113.10".into(),
            ..base_ctx.clone()
        };
        let exempt_ctx = RequestContext {
            path: "/exempt".into(),
            query: "id=1'%20OR%20'1'%3D'1".into(),
            ..non_whitelisted_ip.clone()
        };
        assert_eq!(
            run_precheck(&document, &route, &exempt_ctx, &http::HeaderMap::new()),
            WafPrecheck::Complete(WafDecision::Allow, None)
        );

        // 2. Leading ip_match takes allow and skips attack_protection completely.
        assert_eq!(
            run_precheck(&document, &route, &base_ctx, &http::HeaderMap::new()),
            WafPrecheck::Complete(WafDecision::Allow, None)
        );

        // 3. Single WARNING (920190 score=3 < 5) stays non-blocking (observed), while
        //    correlating two WARNINGs (920190 + 920660 = 6 >= 5) blocks in Phase 1 precheck.
        let mut warning_headers = http::HeaderMap::new();
        warning_headers.insert("range", http::HeaderValue::from_static("bytes=9-0"));
        assert_eq!(
            run_precheck(&document, &route, &non_whitelisted_ip, &warning_headers),
            WafPrecheck::NeedsBody
        );
        let (decision, audit) = waf
            .execute(
                &document,
                &route,
                WafRequest {
                    context: &non_whitelisted_ip,
                    headers: &warning_headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap();
        assert_eq!(decision, WafDecision::Allow);
        let audit = audit.expect("observed audit for single WARNING");
        assert_eq!(audit.action, "observed");
        assert!(audit.rules.iter().any(|r| r.id == 920190));

        warning_headers.insert("request-range", http::HeaderValue::from_static("bytes=0-1"));
        match run_precheck(&document, &route, &non_whitelisted_ip, &warning_headers) {
            WafPrecheck::Complete(WafDecision::Block { status: 403, .. }, Some(audit)) => {
                assert_eq!(audit.flow_id, 1);
                assert!(audit.rules.iter().any(|r| r.id == 920190));
                assert!(audit.rules.iter().any(|r| r.id == 920660));
            }
            other => panic!("expected Phase 1 correlated block, got {other:?}"),
        }

        // 4. Blocking attack_protection passing Phase 1 requires body inspection.
        assert_eq!(
            run_precheck(
                &document,
                &route,
                &non_whitelisted_ip,
                &http::HeaderMap::new()
            ),
            WafPrecheck::NeedsBody
        );

        // 5. Observe-only group followed by ip_block still short-circuits to Block in precheck.
        document.bindings[0].rule_group_ids = vec![2, 3];
        let ip_blocked_ctx = RequestContext {
            remote_addr: "198.51.100.9".into(),
            ..base_ctx.clone()
        };
        match run_precheck(&document, &route, &ip_blocked_ctx, &http::HeaderMap::new()) {
            WafPrecheck::Complete(WafDecision::Block { status: 403, .. }, Some(audit)) => {
                assert_eq!(audit.flow_id, 3);
                assert_eq!(audit.reason, "ip_match");
            }
            other => panic!("expected group 3 block, got {other:?}"),
        }

        // 6. Observe-only group with no blocking rule requests body for observe audit only.
        document.bindings[0].rule_group_ids = vec![2];
        assert_eq!(
            run_precheck(&document, &route, &base_ctx, &http::HeaderMap::new()),
            WafPrecheck::NeedsBody
        );
        route.id = 999;
        assert_eq!(
            run_precheck(&document, &route, &base_ctx, &http::HeaderMap::new()),
            WafPrecheck::Complete(WafDecision::Allow, None)
        );
    }

    #[test]
    fn ip_normalization_and_cidr_cover_ipv4_mapped_and_ipv6_forms() {
        assert_eq!(
            parse_normalized_ip("::ffff:192.0.2.1"),
            Some("192.0.2.1".parse().unwrap())
        );
        assert_eq!(
            parse_normalized_ip(" 2001:0DB8:0000:0000:0000:0000:0000:0001 "),
            Some("2001:db8::1".parse().unwrap())
        );
        assert!(ip_in_cidr("::ffff:192.0.2.42", "192.0.2.0/24"));
        assert!(ip_in_cidr("192.0.2.42", "::ffff:192.0.2.0/120"));
        assert!(ip_in_cidr("2001:0DB8::1", "2001:db8::/32"));
        assert!(ip_in_cidr("192.0.2.1", "0.0.0.0/0"));
        assert!(ip_in_cidr("2001:db8::1", "::/0"));
        assert!(!ip_in_cidr("192.0.2.1", "::/0"));
    }

    #[test]
    fn waf_ip_groups_sync_updates_precompiled_sets_and_normalizes_addresses() {
        let route = route();
        let make_block = || WafNode {
            node_type: "block".into(),
            config: serde_json::json!({"status_code": 403}),
            next: HashMap::new(),
        };
        let make_allow = || WafNode {
            node_type: "allow".into(),
            config: serde_json::Value::Null,
            next: HashMap::new(),
        };
        let ip_group_node = WafNode {
            node_type: "ip_match".into(),
            config: serde_json::json!({
                "ips": ["2001:0DB8::5"],
                "cidrs": ["198.51.100.0/24"],
                "ip_group_ids": [7]
            }),
            next: HashMap::from([
                ("true".into(), "block".into()),
                ("false".into(), "allow".into()),
            ]),
        };
        let document = WafDocument {
            rule_groups: vec![crate::protocol::config::WafRuleGroup {
                id: 1,
                name: "ip".into(),
                enabled: true,
                is_global: true,
                graph: WafGraph {
                    entry: "ip".into(),
                    nodes: HashMap::from([
                        ("ip".into(), ip_group_node),
                        ("block".into(), make_block()),
                        ("allow".into(), make_allow()),
                    ]),
                },
            }],
            ip_groups: vec![crate::protocol::config::WafIPGroup {
                id: 7,
                name: "group".into(),
                enabled: false,
                checksum: "v1".into(),
                ip_list: vec!["::ffff:192.0.2.0/120".into()],
            }],
            ..Default::default()
        };
        let mut waf = waf::compile(&document).unwrap();
        let run = |waf: &CompiledWaf, ip: &str| {
            let ctx = RequestContext {
                remote_addr: ip.into(),
                ..context()
            };
            waf.execute(
                &document,
                &route,
                WafRequest {
                    context: &ctx,
                    headers: &http::HeaderMap::new(),
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap()
            .0
        };
        assert_eq!(run(&waf, "::ffff:198.51.100.9"), WafDecision::Block { status: 403, body: String::new() });
        assert_eq!(run(&waf, "2001:db8::5"), WafDecision::Block { status: 403, body: String::new() });
        assert_eq!(run(&waf, "::ffff:192.0.2.7"), WafDecision::Allow);

        waf.sync_ip_groups(&[crate::protocol::config::WafIPGroup {
            id: 7,
            name: "group".into(),
            enabled: true,
            checksum: "v2".into(),
            ip_list: vec!["::ffff:192.0.2.0/120".into()],
        }]);
        assert_eq!(run(&waf, "192.0.2.7"), WafDecision::Block { status: 403, body: String::new() });
        assert_eq!(run(&waf, "::ffff:192.0.2.7"), WafDecision::Block { status: 403, body: String::new() });
    }

    #[test]
    fn waf_whitelist_blocks_traversal_and_multi_group_precheck_evaluates_trailing_ip_block() {
        let route = route();
        let block = WafNode {
            node_type: "block".into(),
            config: serde_json::json!({"status_code": 403}),
            next: HashMap::new(),
        };
        let allow = WafNode {
            node_type: "allow".into(),
            config: serde_json::Value::Null,
            next: HashMap::new(),
        };
        let attack_group = crate::protocol::config::WafRuleGroup {
            id: 1,
            name: "attack".into(),
            enabled: true,
            is_global: false,
            graph: WafGraph {
                entry: "attack".into(),
                nodes: HashMap::from([
                    (
                        "attack".into(),
                        WafNode {
                            node_type: "attack_protection".into(),
                            config: serde_json::json!({
                                "id": 10,
                                "name": "strict",
                                "levels": {"sql_injection": "strict"}
                            }),
                            next: HashMap::from([
                                ("true".into(), "allow".into()),
                                ("false".into(), "block".into()),
                            ]),
                        },
                    ),
                    ("allow".into(), allow.clone()),
                    ("block".into(), block.clone()),
                ]),
            },
        };
        let ip_block_group = crate::protocol::config::WafRuleGroup {
            id: 2,
            name: "ip-block".into(),
            enabled: true,
            is_global: false,
            graph: WafGraph {
                entry: "ip".into(),
                nodes: HashMap::from([
                    (
                        "ip".into(),
                        WafNode {
                            node_type: "ip_match".into(),
                            config: serde_json::json!({"ips": ["198.51.100.9"]}),
                            next: HashMap::from([
                                ("true".into(), "block".into()),
                                ("false".into(), "allow".into()),
                            ]),
                        },
                    ),
                    ("allow".into(), allow),
                    ("block".into(), block),
                ]),
            },
        };
        let document = WafDocument {
            request_whitelist: vec![
                crate::protocol::config::WafWhitelistEntry {
                    domain: "example.com".into(),
                    path: "/public/".into(),
                    path_match: crate::protocol::config::WafPathMatch::Prefix,
                },
                crate::protocol::config::WafWhitelistEntry {
                    domain: "example.com".into(),
                    path: "/.well-known/acme-challenge/".into(),
                    path_match: crate::protocol::config::WafPathMatch::Prefix,
                },
            ],
            rule_groups: vec![attack_group, ip_block_group],
            bindings: vec![WafBinding {
                route_id: route.id,
                site_name: route.site_name.clone(),
                rule_group_ids: vec![1, 2],
            }],
            ..Default::default()
        };
        let waf = waf::compile(&document).unwrap();
        for unsafe_path in [
            "/public/../admin",
            "/public/%2e%2e/admin",
            "/public/%252e%252e/admin",
            "/public/..;/admin",
            "/public/..%2fadmin",
            "/public/foo%00.png",
            "/public\\..\\admin",
        ] {
            assert!(
                !waf.is_whitelisted("example.com", unsafe_path),
                "path traversal must not match whitelist: {unsafe_path}"
            );
        }
        for safe_path in [
            "/public/v1.2/file.png",
            "/.well-known/acme-challenge/tok",
        ] {
            assert!(
                waf.is_whitelisted("example.com", safe_path),
                "benign path should match whitelist: {safe_path}"
            );
        }

        let blocked_ctx = RequestContext {
            method: "POST".into(),
            path: "/v1/chat".into(),
            remote_addr: "198.51.100.9".into(),
            ..context()
        };
        match waf
            .precheck(
                &document,
                &route,
                WafRequest {
                    context: &blocked_ctx,
                    headers: &http::HeaderMap::new(),
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap()
        {
            WafPrecheck::Complete(WafDecision::Block { status: 403, .. }, Some(audit)) => {
                assert_eq!(audit.flow_id, 2);
                assert_eq!(audit.reason, "ip_match");
            }
            other => panic!("expected group 2 IP block after NeedsBody group 1, got {other:?}"),
        }

        let allowed_ip_ctx = RequestContext {
            remote_addr: "203.0.113.10".into(),
            ..blocked_ctx
        };
        assert_eq!(
            waf.precheck(
                &document,
                &route,
                WafRequest {
                    context: &allowed_ip_ctx,
                    headers: &http::HeaderMap::new(),
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap(),
            WafPrecheck::NeedsBody
        );
    }

    #[test]
    fn waf_precheck_skips_body_for_binary_uploads_and_supports_deferred_pow_takeover() {
        let route = route();
        let allow = WafNode {
            node_type: "allow".into(),
            config: serde_json::Value::Null,
            next: HashMap::new(),
        };
        let block = WafNode {
            node_type: "block".into(),
            config: serde_json::json!({"status_code": 406, "response_body": "custom-block"}),
            next: HashMap::new(),
        };
        let pow = WafNode {
            node_type: "pow".into(),
            config: serde_json::json!({
                "difficulty": 1,
                "algorithm": "fast",
                "session_ttl": 600,
                "challenge_ttl": 300
            }),
            next: HashMap::from([("next".into(), "allow".into())]),
        };
        let attack_to_block = crate::protocol::config::WafRuleGroup {
            id: 1,
            name: "strict-custom".into(),
            enabled: true,
            is_global: false,
            graph: WafGraph {
                entry: "attack".into(),
                nodes: HashMap::from([
                    (
                        "attack".into(),
                        WafNode {
                            node_type: "attack_protection".into(),
                            config: serde_json::json!({
                                "id": 11,
                                "name": "strict",
                                "levels": {"sql_injection": "strict", "malformed_http": "balanced"},
                                "rule_overrides": {"934180": "enabled"}
                            }),
                            next: HashMap::from([
                                ("true".into(), "allow".into()),
                                ("false".into(), "block".into()),
                            ]),
                        },
                    ),
                    ("allow".into(), allow.clone()),
                    ("block".into(), block),
                ]),
            },
        };
        let observe_group = crate::protocol::config::WafRuleGroup {
            id: 2,
            name: "observe".into(),
            enabled: true,
            is_global: false,
            graph: WafGraph {
                entry: "attack".into(),
                nodes: HashMap::from([
                    (
                        "attack".into(),
                        WafNode {
                            node_type: "attack_protection".into(),
                            config: serde_json::json!({
                                "id": 12,
                                "name": "observe",
                                "levels": {"malformed_http": "observe"}
                            }),
                            next: HashMap::from([
                                ("true".into(), "allow".into()),
                                ("false".into(), "allow".into()),
                            ]),
                        },
                    ),
                    ("allow".into(), allow.clone()),
                ]),
            },
        };
        let attack_to_pow = crate::protocol::config::WafRuleGroup {
            id: 3,
            name: "pow-fallback".into(),
            enabled: true,
            is_global: false,
            graph: WafGraph {
                entry: "attack".into(),
                nodes: HashMap::from([
                    (
                        "attack".into(),
                        WafNode {
                            node_type: "attack_protection".into(),
                            config: serde_json::json!({
                                "id": 13,
                                "name": "ssti",
                                "levels": {},
                                "rule_overrides": {"934180": "enabled"}
                            }),
                            next: HashMap::from([
                                ("true".into(), "allow".into()),
                                ("false".into(), "pow".into()),
                            ]),
                        },
                    ),
                    ("pow".into(), pow),
                    ("allow".into(), allow),
                ]),
            },
        };
        let mut document = WafDocument {
            rule_groups: vec![attack_to_block, observe_group, attack_to_pow],
            bindings: vec![WafBinding {
                route_id: route.id,
                site_name: route.site_name.clone(),
                rule_group_ids: vec![1],
            }],
            ..Default::default()
        };
        let waf = waf::compile(&document).unwrap();
        let req_ctx = RequestContext {
            method: "POST".into(),
            path: "/upload".into(),
            ..context()
        };

        // 1. Explicit binary Content-Type completes in precheck without buffering body.
        let mut bin_headers = http::HeaderMap::new();
        bin_headers.insert(
            http::header::CONTENT_TYPE,
            http::HeaderValue::from_static("application/octet-stream"),
        );
        assert_eq!(
            waf.precheck(
                &document,
                &route,
                WafRequest {
                    context: &req_ctx,
                    headers: &bin_headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap(),
            WafPrecheck::Complete(WafDecision::Allow, None)
        );

        // 2. Binary Content-Type with query injection still blocks immediately in precheck.
        let bad_query_ctx = RequestContext {
            query: "id=1'%20UNION%20SELECT%201,2--".into(),
            ..req_ctx.clone()
        };
        match waf
            .precheck(
                &document,
                &route,
                WafRequest {
                    context: &bad_query_ctx,
                    headers: &bin_headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap()
        {
            WafPrecheck::Complete(WafDecision::Block { status: 406, body }, _) => {
                assert_eq!(body, "custom-block");
            }
            other => panic!("expected 406 custom-block on binary upload with bad query, got {other:?}"),
        }

        // 3. Observe-only group with binary Content-Type records header observation without NeedsBody.
        document.bindings[0].rule_group_ids = vec![2];
        let mut bad_range_headers = bin_headers.clone();
        bad_range_headers.insert("range", http::HeaderValue::from_static("bytes=9-0"));
        match waf
            .precheck(
                &document,
                &route,
                WafRequest {
                    context: &req_ctx,
                    headers: &bad_range_headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap()
        {
            WafPrecheck::Complete(WafDecision::Allow, Some(audit)) => {
                assert_eq!(audit.action, "observed");
                assert!(audit.rules.iter().any(|r| r.id == 920190));
            }
            other => panic!("expected observed allow on binary upload in observe mode, got {other:?}"),
        }

        // 4. Structured image/svg+xml still asks for body inspection.
        let mut svg_headers = http::HeaderMap::new();
        svg_headers.insert(
            http::header::CONTENT_TYPE,
            http::HeaderValue::from_static("image/svg+xml"),
        );
        document.bindings[0].rule_group_ids = vec![1];
        assert_eq!(
            waf.precheck(
                &document,
                &route,
                WafRequest {
                    context: &req_ctx,
                    headers: &svg_headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap(),
            WafPrecheck::NeedsBody
        );

        // 5. attack_protection -> pow requires body in precheck and triggers Takeover on execute.
        document.bindings[0].rule_group_ids = vec![3];
        assert_eq!(
            waf.precheck(
                &document,
                &route,
                WafRequest {
                    context: &req_ctx,
                    headers: &http::HeaderMap::new(),
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap(),
            WafPrecheck::NeedsBody
        );
        let mut json_headers = http::HeaderMap::new();
        json_headers.insert(
            http::header::CONTENT_TYPE,
            http::HeaderValue::from_static("application/json"),
        );
        let attack_ctx = RequestContext {
            body: br#"{"template":"{% sample %}"}"#.to_vec(),
            ..req_ctx
        };
        let (decision, _) = waf
            .execute(
                &document,
                &route,
                WafRequest {
                    context: &attack_ctx,
                    headers: &json_headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap();
        assert!(matches!(decision, WafDecision::Takeover(_)));
    }

    #[test]
    fn waf_ua_check_uses_re2_regex_and_blocks_disguised_bots() {
        let route = route();
        let allow = WafNode {
            node_type: "allow".into(),
            config: serde_json::Value::Null,
            next: HashMap::new(),
        };
        let block = WafNode {
            node_type: "block".into(),
            config: serde_json::json!({"status_code": 403, "response_body": "ua-blocked"}),
            next: HashMap::new(),
        };
        let document = WafDocument {
            rule_groups: vec![crate::protocol::config::WafRuleGroup {
                id: 1,
                name: "ua-guard".into(),
                enabled: true,
                is_global: false,
                graph: WafGraph {
                    entry: "ua".into(),
                    nodes: HashMap::from([
                        (
                            "ua".into(),
                            WafNode {
                                node_type: "ua_check".into(),
                                config: serde_json::json!({
                                    "require_ua": true,
                                    "browsers": [],
                                    "operating_systems": [],
                                    "match_mode": "or",
                                    "block_common_bots": true,
                                    "block_abnormal_ua": false,
                                    "block_custom_ua": true,
                                    "custom_ua_patterns": [
                                        "python-requests/[0-9]+\\.[0-9]+",
                                        "^BadClient$"
                                    ]
                                }),
                                next: HashMap::from([
                                    ("true".into(), "allow".into()),
                                    ("false".into(), "block".into()),
                                ]),
                            },
                        ),
                        ("allow".into(), allow),
                        ("block".into(), block),
                    ]),
                },
            }],
            bindings: vec![WafBinding {
                route_id: route.id,
                site_name: route.site_name.clone(),
                rule_group_ids: vec![1],
            }],
            ..Default::default()
        };
        let waf = waf::compile(&document).unwrap();
        let eval_ua = |ua: &str| {
            let ctx = RequestContext {
                user_agent: ua.into(),
                ..context()
            };
            waf.execute(
                &document,
                &route,
                WafRequest {
                    context: &ctx,
                    headers: &http::HeaderMap::new(),
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap()
            .0
        };

        // Regex custom patterns match real versioned requests and exact anchors, not plain substrings.
        assert!(matches!(
            eval_ua("python-requests/2.31.0"),
            WafDecision::Block { status: 403, .. }
        ));
        assert_eq!(eval_ua("python-requests/dev"), WafDecision::Allow);
        assert!(matches!(
            eval_ua("BadClient"),
            WafDecision::Block { status: 403, .. }
        ));
        assert_eq!(eval_ua("MyBadClient/1.0"), WafDecision::Allow);

        // Disguised mobile/Chrome crawlers must classify as Bot before Chrome/Android.
        assert!(matches!(
            eval_ua("Mozilla/5.0 (Linux; Android 6.0.1; Nexus 5X Build/MMB29P) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"),
            WafDecision::Block { status: 403, .. }
        ));
        assert!(matches!(
            eval_ua("Mozilla/5.0 (Linux; Android 8.0) AppleWebKit/537.36 Chrome/120.0.0.0 Mobile Safari/537.36; Bytespider"),
            WafDecision::Block { status: 403, .. }
        ));
        assert_eq!(
            eval_ua("Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/124.0.0.0 Mobile Safari/537.36"),
            WafDecision::Allow
        );

        // Invalid custom UA regex fails graph compilation just like Go control-plane validation.
        let mut invalid = document;
        if let Some(node) = invalid.rule_groups[0].graph.nodes.get_mut("ua") {
            node.config["custom_ua_patterns"] = serde_json::json!(["[unclosed"]);
        }
        assert!(waf::compile(&invalid).is_err());
    }

    #[test]
    fn waf_whitelist_only_skips_attack_protection_and_anchors_regex() {
        let route = route();
        let allow = WafNode {
            node_type: "allow".into(),
            config: serde_json::Value::Null,
            next: HashMap::new(),
        };
        let block = WafNode {
            node_type: "block".into(),
            config: serde_json::json!({"status_code": 403, "response_body": "blocked"}),
            next: HashMap::new(),
        };
        let document = WafDocument {
            request_whitelist: vec![crate::protocol::config::WafWhitelistEntry {
                domain: "example.com".into(),
                path: "/webhooks/[0-9]+".into(),
                path_match: crate::protocol::config::WafPathMatch::Regex,
            }],
            rule_groups: vec![crate::protocol::config::WafRuleGroup {
                id: 1,
                name: "full-pipeline".into(),
                enabled: true,
                is_global: false,
                graph: WafGraph {
                    entry: "ip".into(),
                    nodes: HashMap::from([
                        (
                            "ip".into(),
                            WafNode {
                                node_type: "ip_match".into(),
                                config: serde_json::json!({"ips": ["198.51.100.9"]}),
                                next: HashMap::from([
                                    ("true".into(), "block".into()),
                                    ("false".into(), "ua".into()),
                                ]),
                            },
                        ),
                        (
                            "ua".into(),
                            WafNode {
                                node_type: "ua_check".into(),
                                config: serde_json::json!({
                                    "require_ua": false,
                                    "browsers": [],
                                    "operating_systems": [],
                                    "match_mode": "or",
                                    "block_common_bots": false,
                                    "block_abnormal_ua": false,
                                    "block_custom_ua": true,
                                    "custom_ua_patterns": ["^EvilBot$"]
                                }),
                                next: HashMap::from([
                                    ("true".into(), "attack".into()),
                                    ("false".into(), "block".into()),
                                ]),
                            },
                        ),
                        (
                            "attack".into(),
                            WafNode {
                                node_type: "attack_protection".into(),
                                config: serde_json::json!({
                                    "id": 11,
                                    "name": "sqli",
                                    "levels": {"sql_injection": "strict"}
                                }),
                                next: HashMap::from([
                                    ("true".into(), "pow".into()),
                                    ("false".into(), "block".into()),
                                ]),
                            },
                        ),
                        (
                            "pow".into(),
                            WafNode {
                                node_type: "pow".into(),
                                config: serde_json::json!({
                                    "difficulty": 1,
                                    "algorithm": "fast",
                                    "session_ttl": 600,
                                    "challenge_ttl": 300
                                }),
                                next: HashMap::from([("next".into(), "allow".into())]),
                            },
                        ),
                        ("allow".into(), allow),
                        ("block".into(), block),
                    ]),
                },
            }],
            bindings: vec![WafBinding {
                route_id: route.id,
                site_name: route.site_name.clone(),
                rule_group_ids: vec![1],
            }],
            ..Default::default()
        };
        let waf = waf::compile(&document).unwrap();

        // Regex whitelist must anchor the full path.
        assert!(waf.is_whitelisted("example.com", "/webhooks/42"));
        assert!(!waf.is_whitelisted("example.com", "/v1/webhooks/42"));
        assert!(!waf.is_whitelisted("example.com", "/webhooks/42/secret"));

        let eval = |ctx: &RequestContext, pow_valid: bool| {
            waf.execute(
                &document,
                &route,
                WafRequest {
                    context: ctx,
                    headers: &http::HeaderMap::new(),
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                pow_valid,
            )
            .unwrap()
        };

        // Whitelisted path + SQLi query skips attack_protection, but still stops on ip_match...
        let ip_bad = RequestContext {
            path: "/webhooks/42".into(),
            query: "id=1'%20OR%20'1'%3D'1".into(),
            remote_addr: "198.51.100.9".into(),
            ..context()
        };
        assert_eq!(eval(&ip_bad, true).1.unwrap().reason, "ip_match");

        // ...and still stops on ua_check...
        let ua_bad = RequestContext {
            remote_addr: "203.0.113.10".into(),
            user_agent: "EvilBot".into(),
            ..ip_bad.clone()
        };
        assert_eq!(eval(&ua_bad, true).1.unwrap().reason, "ua_check");

        // ...and still enforces PoW when pow_valid == false, allowing only once PoW is satisfied.
        let clean_whitelisted = RequestContext {
            remote_addr: "203.0.113.10".into(),
            user_agent: "Mozilla/5.0".into(),
            ..ip_bad
        };
        assert!(matches!(
            eval(&clean_whitelisted, false).0,
            WafDecision::Takeover(_)
        ));
        assert_eq!(eval(&clean_whitelisted, true), (WafDecision::Allow, None));

        // Unanchored near-match paths remain protected by attack_protection even with valid PoW.
        let near_match = RequestContext {
            path: "/v1/webhooks/42".into(),
            ..clean_whitelisted
        };
        assert_eq!(
            eval(&near_match, true).1.unwrap().reason,
            "attack_protection"
        );
    }

    #[test]
    fn waf_observe_header_audit_survives_downstream_pow_takeover() {
        let route = route();
        let document = WafDocument {
            rule_groups: vec![crate::protocol::config::WafRuleGroup {
                id: 1,
                name: "observe-then-pow".into(),
                enabled: true,
                is_global: false,
                graph: WafGraph {
                    entry: "inspect".into(),
                    nodes: HashMap::from([
                        (
                            "inspect".into(),
                            WafNode {
                                node_type: "attack_protection".into(),
                                config: serde_json::json!({
                                    "id": 77,
                                    "name": "observe-sqli",
                                    "levels": {"sql_injection": "observe"}
                                }),
                                next: HashMap::from([
                                    ("true".into(), "pow".into()),
                                    ("false".into(), "block".into()),
                                ]),
                            },
                        ),
                        (
                            "pow".into(),
                            WafNode {
                                node_type: "pow".into(),
                                config: serde_json::json!({
                                    "difficulty": 1,
                                    "algorithm": "fast",
                                    "session_ttl": 600,
                                    "challenge_ttl": 300
                                }),
                                next: HashMap::from([("next".into(), "allow".into())]),
                            },
                        ),
                        (
                            "block".into(),
                            WafNode {
                                node_type: "block".into(),
                                config: serde_json::json!({"status_code": 403}),
                                next: HashMap::new(),
                            },
                        ),
                        (
                            "allow".into(),
                            WafNode {
                                node_type: "allow".into(),
                                config: serde_json::Value::Null,
                                next: HashMap::new(),
                            },
                        ),
                    ]),
                },
            }],
            bindings: vec![WafBinding {
                route_id: route.id,
                site_name: route.site_name.clone(),
                rule_group_ids: vec![1],
            }],
            ..Default::default()
        };
        let waf = waf::compile(&document).unwrap();
        let mut headers = http::HeaderMap::new();
        headers.insert(
            http::header::CONTENT_TYPE,
            http::HeaderValue::from_static("application/json"),
        );
        let ctx = RequestContext {
            method: "POST".into(),
            path: "/submit".into(),
            query: "id=1'%20OR%20'1'%3D'1".into(),
            ..context()
        };
        let precheck = waf
            .precheck(
                &document,
                &route,
                WafRequest {
                    context: &ctx,
                    headers: &headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                false,
            )
            .unwrap();
        match precheck {
            WafPrecheck::Complete(WafDecision::Takeover(_), Some(audit)) => {
                assert_eq!(audit.action, "observed");
                assert_eq!(audit.reason, "attack_protection");
                assert_eq!(audit.anomaly_score, 0);
                assert!(audit.rules.iter().all(|rule| rule.level == "observe"));
                assert!(!audit.rules.is_empty());
            }
            other => panic!("expected PoW Takeover with observed audit, got {other:?}"),
        }
    }

    #[test]
    fn legacy_security_check_config_uses_balanced_level() {
        let route = route();
        let document = WafDocument {
            rule_groups: vec![crate::protocol::config::WafRuleGroup {
                id: 1,
                name: "legacy-attack".into(),
                enabled: true,
                is_global: false,
                graph: WafGraph {
                    entry: "inspect".into(),
                    nodes: HashMap::from([
                        (
                            "inspect".into(),
                            WafNode {
                                node_type: "security_check".into(),
                                config: serde_json::json!({
                                    "xxe": true,
                                    "command_injection": true
                                }),
                                next: HashMap::from([
                                    ("true".into(), "allow".into()),
                                    ("false".into(), "block".into()),
                                ]),
                            },
                        ),
                        (
                            "block".into(),
                            WafNode {
                                node_type: "block".into(),
                                config: serde_json::json!({"status_code": 403}),
                                next: HashMap::new(),
                            },
                        ),
                        (
                            "allow".into(),
                            WafNode {
                                node_type: "allow".into(),
                                config: serde_json::Value::Null,
                                next: HashMap::new(),
                            },
                        ),
                    ]),
                },
            }],
            bindings: vec![WafBinding {
                route_id: route.id,
                site_name: route.site_name.clone(),
                rule_group_ids: vec![1],
            }],
            ..Default::default()
        };
        let waf = waf::compile(&document).unwrap();
        let mut headers = http::HeaderMap::new();
        headers.insert(
            http::header::CONTENT_TYPE,
            http::HeaderValue::from_static("application/xml"),
        );

        // Essential/Balanced XXE (11071) and Balanced RCE (932236) block; Strict-only 11072 does not.
        let entity_ctx = RequestContext {
            method: "POST".into(),
            path: "/xml".into(),
            body: br#"<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg/>"#.to_vec(),
            ..context()
        };
        let (decision, audit) = waf
            .execute(
                &document,
                &route,
                WafRequest {
                    context: &entity_ctx,
                    headers: &headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                true,
            )
            .unwrap();
        assert!(matches!(decision, WafDecision::Block { status: 403, .. }));
        let audit = audit.unwrap();
        assert_eq!(audit.anomaly_score, 80);
        let scef = audit.scef.as_ref().unwrap();
        assert_eq!(scef.raw_units, 80);
        assert_eq!(scef.raw_block_boundary, 70);
        assert!(scef.display_score.is_some_and(|score| score > 70.0));
        assert!(audit.rules.iter().any(|r| r.id == 11071 && r.level == "balanced"));

        let balanced_rce_ctx = RequestContext {
            method: "GET".into(),
            path: "/run".into(),
            query: "cmd=echo%20pwned%7Csh".into(),
            ..context()
        };
        let (rce_decision, rce_audit) = waf
            .execute(
                &document,
                &route,
                WafRequest {
                    context: &balanced_rce_ctx,
                    headers: &http::HeaderMap::new(),
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                true,
            )
            .unwrap();
        assert!(matches!(rce_decision, WafDecision::Block { status: 403, .. }));
        assert!(rce_audit.unwrap().rules.iter().any(|r| r.id == 932236 && r.level == "balanced"));

        let strict_only_public_ctx = RequestContext {
            method: "POST".into(),
            path: "/xml".into(),
            body: br#"<!DOCTYPE evil PUBLIC "-//Custom//Evil//EN" "http://evil.example/e.dtd"><evil/>"#
                .to_vec(),
            ..context()
        };
        assert_eq!(
            waf.execute(
                &document,
                &route,
                WafRequest {
                    context: &strict_only_public_ctx,
                    headers: &headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                true,
            )
            .unwrap(),
            (WafDecision::Allow, None)
        );
    }

    #[test]
    fn attack_protection_respects_custom_block_threshold() {
        let route = route();
        let make_doc = |config: serde_json::Value| WafDocument {
            rule_groups: vec![crate::protocol::config::WafRuleGroup {
                id: 1,
                name: "custom-threshold".into(),
                enabled: true,
                is_global: false,
                graph: WafGraph {
                    entry: "inspect".into(),
                    nodes: HashMap::from([
                        (
                            "inspect".into(),
                            WafNode {
                                node_type: "attack_protection".into(),
                                config,
                                next: HashMap::from([
                                    ("true".into(), "allow".into()),
                                    ("false".into(), "block".into()),
                                ]),
                            },
                        ),
                        (
                            "block".into(),
                            WafNode {
                                node_type: "block".into(),
                                config: serde_json::json!({"status_code": 403}),
                                next: HashMap::new(),
                            },
                        ),
                        (
                            "allow".into(),
                            WafNode {
                                node_type: "allow".into(),
                                config: serde_json::Value::Null,
                                next: HashMap::new(),
                            },
                        ),
                    ]),
                },
            }],
            bindings: vec![WafBinding {
                route_id: route.id,
                site_name: route.site_name.clone(),
                rule_group_ids: vec![1],
            }],
            ..Default::default()
        };

        assert!(waf::compile(&make_doc(serde_json::json!({
            "id": 9,
            "name": "Zero invalid",
            "levels": { "xxe": "balanced" },
            "block_threshold": 0
        })))
        .is_err());

        let mut headers = http::HeaderMap::new();
        headers.insert(
            http::header::CONTENT_TYPE,
            http::HeaderValue::from_static("application/xml"),
        );
        let entity_ctx = RequestContext {
            method: "POST".into(),
            path: "/xml".into(),
            body: br#"<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg/>"#.to_vec(),
            ..context()
        };

        // Omitted block_threshold defaults to 70 and blocks 80-unit XXE hit.
        let default_waf = waf::compile(&make_doc(serde_json::json!({
            "id": 9,
            "name": "Default",
            "levels": { "xxe": "balanced" }
        })))
        .unwrap();
        let (decision, audit) = default_waf
            .execute(
                &make_doc(serde_json::json!({"id": 9, "name": "Default", "levels": {"xxe": "balanced"}})),
                &route,
                WafRequest {
                    context: &entity_ctx,
                    headers: &headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                true,
            )
            .unwrap();
        assert!(matches!(decision, WafDecision::Block { status: 403, .. }));
        assert_eq!(audit.unwrap().scef.unwrap().raw_block_boundary, 70);

        // Raising block_threshold to 100 lets an 80-unit hit pass down the true branch with an observed audit.
        let relaxed_doc = make_doc(serde_json::json!({
            "id": 9,
            "name": "Relaxed",
            "levels": { "xxe": "balanced" },
            "block_threshold": 100
        }));
        let relaxed_waf = waf::compile(&relaxed_doc).unwrap();
        let (decision, audit) = relaxed_waf
            .execute(
                &relaxed_doc,
                &route,
                WafRequest {
                    context: &entity_ctx,
                    headers: &headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                true,
            )
            .unwrap();
        assert!(matches!(decision, WafDecision::Allow));
        let audit = audit.unwrap();
        assert_eq!(audit.action, "observed");
        let scef = audit.scef.unwrap();
        assert_eq!(scef.raw_units, 80);
        assert_eq!(scef.raw_block_boundary, 100);
    }

    #[test]
    fn signed_policy_and_shadow_snapshots_enforce_verify_and_isolate_shadow() {
        use openflare_security::scoring::{
            Aggregation, CalibrationStatus, Confidence, DisplayScale, FailurePolicy, FamilySpec,
            Mode, RuleAction, RuleSource, RuleSpec, Severity, TopologyManifest, SCOPE_REQUEST,
        };
        use openflare_security::{
            InspectionCapability, InspectionFailureReason, InspectionPhase, InspectionStatus,
            PolicySnapshotPayload, ResourceLimits, ResourceLimitsSpec, SignedPolicySnapshot,
            SnapshotProvenance,
        };

        let route = route();
        let now_unix = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map_or(1_750_000_000, |d| d.as_secs() as i64);

        let provenance = SnapshotProvenance {
            engine_version: "zentinel-modsec-0.17.0".into(),
            parser_version: "libmodsecurity-3.0.13".into(),
            pingora_dependency_version: "0.9.1".into(),
            adapter_version: "openflare-edge-test".into(),
            route_and_rewrite_version: "routes-v1".into(),
            backend_semantics_version: "backend-v1".into(),
            ruleset_version: "crs-4.3.0".into(),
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

        let make_payload = |snapshot_id: &str,
                            sequence: u64,
                            mode: Mode,
                            calibration_status: CalibrationStatus| PolicySnapshotPayload {
            schema_version: 1,
            snapshot_id: snapshot_id.into(),
            policy_id: "signed-edge-policy".into(),
            sequence,
            issued_at_unix: now_unix - 10,
            expires_at_unix: Some(now_unix + 3600),
            provenance: provenance.clone(),
            mode,
            calibration_status,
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
                families: vec![FamilySpec {
                    id: "xxe.entity".into(),
                    aggregation: Aggregation::Max,
                    is_weak_signal: false,
                }],
                rules: vec![RuleSpec {
                    id: 11071,
                    revision: 1,
                    category: "xxe".into(),
                    message: "xml external entity".into(),
                    paranoia: Some(1),
                    essential: true,
                    balanced: true,
                    severity: Severity::Critical,
                    confidence: Confidence::High,
                    weight: 80,
                    semantic_group: "xxe.external_entity".into(),
                    family: "xxe.entity".into(),
                    scope: SCOPE_REQUEST.into(),
                    action: RuleAction::Score,
                    source: RuleSource::Custom,
                }],
                combinations: Vec::new(),
                combination_family_caps: Default::default(),
                compatible_view_groups: Vec::new(),
            },
            protected_patterns: Vec::new(),
            resource_limits: ResourceLimitsSpec::from(&ResourceLimits::default()),
        };

        let seed = [0x42u8; 32];
        let (signed_policy, pub_key) = SignedPolicySnapshot::sign_ed25519(
            make_payload(
                "snap-prod-v1",
                1,
                Mode::Enforce,
                CalibrationStatus::ValidatedGlobal,
            ),
            "ed25519-k1",
            &seed,
        )
        .unwrap();
        let (signed_shadow, _) = SignedPolicySnapshot::sign_ed25519(
            make_payload(
                "snap-shadow-v2",
                2,
                Mode::Monitor,
                CalibrationStatus::ValidatedGlobal,
            ),
            "ed25519-k1",
            &seed,
        )
        .unwrap();

        let mut verify_keys = std::collections::HashMap::new();
        verify_keys.insert("ed25519-k1".into(), pub_key);

        // Tampered signature must fail compile.
        let mut tampered_policy = signed_policy.clone();
        tampered_policy.signature_hex = "00".repeat(64);
        let tampered_doc = WafDocument {
            policy_snapshot: Some(tampered_policy),
            snapshot_verify_keys: verify_keys.clone(),
            ..Default::default()
        };
        assert!(waf::compile(&tampered_doc).is_err());

        // Uncalibrated Enforce snapshot must fail compile.
        let (uncalibrated_enforce, _) = SignedPolicySnapshot::sign_ed25519(
            make_payload(
                "snap-uncal-v1",
                1,
                Mode::Enforce,
                CalibrationStatus::UncalibratedPreset,
            ),
            "ed25519-k1",
            &seed,
        )
        .unwrap();
        let uncal_doc = WafDocument {
            policy_snapshot: Some(uncalibrated_enforce),
            snapshot_verify_keys: verify_keys.clone(),
            ..Default::default()
        };
        assert!(waf::compile(&uncal_doc).is_err());

        // Valid calibrated Enforce primary + non-blocking Monitor shadow compiles and enforces.
        let doc = WafDocument {
            policy_snapshot: Some(signed_policy),
            shadow_snapshot: Some(signed_shadow),
            snapshot_verify_keys: verify_keys,
            ..Default::default()
        };
        let compiled = waf::compile(&doc).unwrap();
        assert!(compiled.has_shadow_detector());

        let mut headers = http::HeaderMap::new();
        headers.insert(
            http::header::CONTENT_TYPE,
            http::HeaderValue::from_static("application/xml"),
        );
        let xxe_ctx = RequestContext {
            method: "POST".into(),
            path: "/xml".into(),
            body: br#"<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg/>"#.to_vec(),
            ..context()
        };
        let req = WafRequest {
            context: &xxe_ctx,
            headers: &headers,
            version: http::Version::HTTP_2,
            https: true,
            body_truncated: false,
        };
        let (decision, audit) = compiled
            .execute_with_capability(
                &doc,
                &route,
                WafRequest {
                    context: &xxe_ctx,
                    headers: &headers,
                    version: http::Version::HTTP_2,
                    https: true,
                    body_truncated: false,
                },
                true,
                InspectionCapability::BufferedFull,
            )
            .unwrap();
        assert!(matches!(decision, WafDecision::Block { status: 403, .. }));
        let audit = audit.unwrap();
        let scef = audit.scef.as_ref().unwrap();
        assert_eq!(scef.snapshot_id, "snap-prod-v1");
        assert_eq!(scef.raw_units, 80);

        // Staged shadow evaluates same attack payload strictly in non-blocking monitor mode.
        let (shadow_res, candidate_action) = compiled
            .evaluate_shadow(&req, InspectionPhase::FullRequest, InspectionCapability::BufferedFull)
            .unwrap()
            .expect("shadow result");
        assert!(!shadow_res.blocked);
        assert_eq!(shadow_res.audit.snapshot_id, "snap-shadow-v2");
        assert_eq!(candidate_action, "block");
        assert_eq!(shadow_res.audit.actual_action, "pass");

        // Failure policy applies explicitly for signed policy snapshots on timeout/rejection.
        let (fail_dec, fail_audit) = compiled
            .failure_decision(
                &doc,
                &route,
                &req,
                InspectionCapability::BufferedFull,
                InspectionStatus::Timeout,
                InspectionFailureReason::BudgetExceeded,
            )
            .unwrap();
        assert_eq!(fail_dec, WafDecision::Allow);
        let fail_scef = fail_audit.unwrap().scef.unwrap();
        assert_eq!(fail_scef.snapshot_id, "snap-prod-v1");
        assert_eq!(fail_scef.inspection_status, "timeout");

        // An early FailOpen Attack node group must not mask a later FailClosed signed snapshot.
        let mut fail_closed_payload = make_payload(
            "snap-fail-closed-v1",
            10,
            Mode::Enforce,
            CalibrationStatus::ValidatedGlobal,
        );
        fail_closed_payload.failure_policy.timeout =
            openflare_security::scoring::FailureAction::FailClosed;
        let (fail_closed_signed, _) =
            SignedPolicySnapshot::sign_ed25519(fail_closed_payload, "ed25519-k1", &seed).unwrap();
        let mut fail_doc = doc.clone();
        fail_doc.policy_snapshot = Some(fail_closed_signed);
        fail_doc.shadow_snapshot = None;
        fail_doc.rule_groups = vec![crate::protocol::config::WafRuleGroup {
            id: 99,
            name: "fail_open_group".into(),
            enabled: true,
            is_global: true,
            graph: crate::protocol::config::WafGraph {
                entry: "n1".into(),
                nodes: [
                    (
                        "n1".into(),
                        crate::protocol::config::WafNode {
                            node_type: "attack_protection".into(),
                            config: serde_json::json!({
                                "id": 99,
                                "name": "fail_open_group",
                                "levels": { "xss": "strict" }
                            }),
                            next: [
                                ("true".into(), "allow".into()),
                                ("false".into(), "block".into()),
                            ]
                            .into_iter()
                            .collect(),
                        },
                    ),
                    (
                        "allow".into(),
                        crate::protocol::config::WafNode {
                            node_type: "allow".into(),
                            config: serde_json::json!({}),
                            next: Default::default(),
                        },
                    ),
                    (
                        "block".into(),
                        crate::protocol::config::WafNode {
                            node_type: "block".into(),
                            config: serde_json::json!({ "status": 403 }),
                            next: Default::default(),
                        },
                    ),
                ]
                .into_iter()
                .collect(),
            },
        }];
        let fail_compiled = waf::compile(&fail_doc).unwrap();
        let (masked_dec, masked_audit) = fail_compiled
            .failure_decision(
                &fail_doc,
                &route,
                &req,
                InspectionCapability::BufferedFull,
                InspectionStatus::Timeout,
                InspectionFailureReason::BudgetExceeded,
            )
            .unwrap();
        assert!(
            matches!(masked_dec, WafDecision::Block { status: 503, .. }),
            "FailClosed policy_snapshot must override earlier FailOpen group: {masked_dec:?}"
        );
        assert_eq!(
            masked_audit.unwrap().scef.unwrap().snapshot_id,
            "snap-fail-closed-v1"
        );
    }
}
