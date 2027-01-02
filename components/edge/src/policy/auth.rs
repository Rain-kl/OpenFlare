use super::{
    constant_time_equal, cookie_values, encode_uri, hex, is_safe_redirect, parse_form,
    percent_decode, query_suffix, safe_redirect, with_brand_mark, PolicyDecision, RequestContext,
};
use crate::protocol::config::Route;
use base64::{engine::general_purpose::STANDARD as Base64, Engine as _};
use hmac::{Hmac, Mac};
use sha1::Sha1 as Sha1Digest;
use sha2::{Digest, Sha256};
use std::{sync::LazyLock, time::Duration};

pub const SITE_AUTH_COOKIE: &str = "__Host-openflare_site_auth";
pub const SITE_OIDC_COOKIE: &str = "__Host-openflare_site_oidc";
pub const SITE_AUTH_PATH: &str = "/.openflare/site-auth";
pub fn basic_auth(route: &Route, context: &RequestContext) -> PolicyDecision {
    if !route.basic_auth_enabled {
        return PolicyDecision::Continue;
    }
    let expected = format!(
        "{}:{}",
        route.basic_auth_username, route.basic_auth_password
    );
    let presented = context
        .authorization
        .split_once(' ')
        .filter(|(scheme, _)| scheme.eq_ignore_ascii_case("basic"))
        .and_then(|(_, encoded)| Base64.decode(encoded.trim()).ok());
    if presented.is_some_and(|credentials| constant_time_equal(&credentials, expected.as_bytes())) {
        PolicyDecision::Continue
    } else {
        PolicyDecision::Respond {
            status: 401,
            headers: vec![(
                "WWW-Authenticate".into(),
                "Basic realm=\"Restricted\"".into(),
            )],
            body: String::new(),
        }
    }
}

pub fn site_auth(route: &Route, context: &RequestContext, https: bool, now: u64) -> PolicyDecision {
    if route.site_auth_ttl_hours == 0 {
        return PolicyDecision::Continue;
    }
    if !https {
        return PolicyDecision::Respond {
            status: 403,
            headers: vec![],
            body: String::new(),
        };
    }
    if context.path == SITE_AUTH_PATH || valid_site_auth_cookie(route, context, now) {
        return PolicyDecision::Continue;
    }
    if context.method.eq_ignore_ascii_case("GET") || context.method.eq_ignore_ascii_case("HEAD") {
        PolicyDecision::Respond {
            status: 303,
            headers: vec![
                (
                    "Location".into(),
                    format!(
                        "{}?next={}",
                        SITE_AUTH_PATH,
                        encode_uri(&format!("{}{}", context.path, query_suffix(&context.query)))
                    ),
                ),
                ("Cache-Control".into(), "private, no-store".into()),
            ],
            body: String::new(),
        }
    } else {
        PolicyDecision::Respond {
            status: 403,
            headers: vec![("Cache-Control".into(), "private, no-store".into())],
            body: String::new(),
        }
    }
}

pub async fn site_auth_login(
    route: &Route,
    context: &RequestContext,
    template: &str,
    now: u64,
) -> PolicyDecision {
    if !route.site_oidc_url.is_empty() {
        return oidc_login(route, context, now).await;
    }
    let no_store = ("Cache-Control".to_owned(), "private, no-store".to_owned());
    let page_headers = vec![
        ("Content-Type".into(), "text/html; charset=utf-8".into()),
        ("Referrer-Policy".into(), "strict-origin".into()),
        (
            "Content-Security-Policy".into(),
            "form-action 'self'; frame-ancestors 'none'; base-uri 'none'".into(),
        ),
    ];
    let default_html;
    let html = if template.trim().is_empty() {
        default_html = with_brand_mark(include_str!(
            "../../../shared/edgeassets/site_auth.html"
        ));
        default_html.as_str()
    } else {
        template
    };
    if context.method.eq_ignore_ascii_case("GET") || context.method.eq_ignore_ascii_case("HEAD") {
        return PolicyDecision::Respond {
            status: 200,
            headers: vec![no_store].into_iter().chain(page_headers).collect(),
            body: html.replace("{{login_error}}", ""),
        };
    }
    if !context.method.eq_ignore_ascii_case("POST") {
        return PolicyDecision::Respond {
            status: 405,
            headers: vec![no_store, ("Allow".into(), "GET, HEAD, POST".into())],
            body: String::new(),
        };
    }
    if let Some(origin) = context.origin_header.as_ref() {
        if *origin != format!("https://{}", context.authority) {
            return PolicyDecision::Respond {
                status: 403,
                headers: vec![no_store],
                body: String::new(),
            };
        }
    }
    if !context
        .content_type
        .to_ascii_lowercase()
        .starts_with("application/x-www-form-urlencoded")
    {
        return PolicyDecision::Respond {
            status: 415,
            headers: vec![no_store],
            body: String::new(),
        };
    }
    let form = parse_form(&context.body);
    let username = form.get("username").map(String::as_str).unwrap_or("");
    let password = form.get("password").map(String::as_str).unwrap_or("");
    let digest = site_auth_credential_digest(&route.site_auth_key, username, password);
    let expected = site_auth_credential_digest(
        &route.site_auth_key,
        &route.basic_auth_username,
        &route.basic_auth_password,
    );
    if username.len() > 255
        || password.len() > 255
        || username.contains('\0')
        || password.contains('\0')
        || !constant_time_equal(digest.as_bytes(), expected.as_bytes())
    {
        return PolicyDecision::Respond {
            status: 403,
            headers: vec![no_store].into_iter().chain(page_headers).collect(),
            body: html.replace(
                "{{login_error}}",
                "账号或密码错误 / Invalid username or password",
            ),
        };
    }
    login_success(route, context, now, safe_next_path(&context.query))
}

fn login_success(
    route: &Route,
    context: &RequestContext,
    now: u64,
    next: String,
) -> PolicyDecision {
    let ttl = (route.site_auth_ttl_hours as u64) * 3600;
    let expiry = now + ttl;
    let signature = site_auth_signature(&route.site_auth_key, &context.host, expiry);
    let mut headers = login_headers();
    headers.push(("Location".into(), next));
    headers.push((
        "Set-Cookie".into(),
        format!("{SITE_AUTH_COOKIE}={expiry}.{signature}; Max-Age={ttl}; Path=/; Secure; HttpOnly; SameSite=Lax"),
    ));
    if !route.site_oidc_url.is_empty() {
        headers.push(("Set-Cookie".into(), verifier_cookie("", 0)));
    }
    PolicyDecision::Respond {
        status: 303,
        headers,
        body: String::new(),
    }
}

fn login_headers() -> Vec<(String, String)> {
    let mut headers = Vec::with_capacity(5);
    headers.push(("Cache-Control".into(), "private, no-store".into()));
    headers.push(("Referrer-Policy".into(), "no-referrer".into()));
    headers
}

fn verifier_cookie(verifier: &str, ttl: u64) -> String {
    format!("{SITE_OIDC_COOKIE}={verifier}; Max-Age={ttl}; Path=/; Secure; HttpOnly; SameSite=Lax")
}

fn oidc_mac(key: &str, message: &str) -> String {
    let mut mac =
        Hmac::<Sha256>::new_from_slice(key.as_bytes()).expect("HMAC accepts any key length");
    mac.update(message.as_bytes());
    hex(mac.finalize().into_bytes())
}

fn site_https_port(authority: &str) -> Option<u16> {
    let parsed: http::uri::Authority = authority.trim().parse().ok()?;
    parsed.port_u16().filter(|port| *port != 0 && *port != 443)
}

fn site_authority(host: &str, port: Option<u16>) -> String {
    match port {
        Some(port) => format!("{host}:{port}"),
        None => host.to_owned(),
    }
}

fn oidc_start(route: &Route, context: &RequestContext, now: u64, verifier: &str) -> PolicyDecision {
    let next = safe_next_path(&context.query);
    let challenge = hex(Sha256::digest(verifier.as_bytes()));
    let host = &context.host;
    let port = site_https_port(&context.authority);
    let authority = site_authority(host, port);
    let id = route.id;
    let sig = oidc_mac(
        &route.site_auth_key,
        &format!("site-access:{id}:{authority}:{challenge}:{now}:{next}"),
    );
    let port_query = port.map(|p| format!("&port={p}")).unwrap_or_default();
    let location = format!(
        "{}/start?route_id={id}&host={}{port_query}&challenge={challenge}&ts={now}&sig={sig}&next={}",
        route.site_oidc_url,
        encode_uri(host),
        encode_uri(&next),
    );
    let mut headers = login_headers();
    headers.push(("Location".into(), location));
    headers.push(("Set-Cookie".into(), verifier_cookie(verifier, 600)));
    PolicyDecision::Respond {
        status: 303,
        headers,
        body: String::new(),
    }
}

fn valid_token(value: &str) -> bool {
    value.len() == 64
        && value
            .bytes()
            .all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
}

#[derive(serde::Serialize)]
struct Redemption<'a> {
    route_id: u64,
    host: &'a str,
    #[serde(skip_serializing_if = "Option::is_none")]
    port: Option<u16>,
    ticket: &'a str,
    verifier: &'a str,
    proof: String,
}

fn redemption<'a>(route: &Route, context: &'a RequestContext) -> Option<Redemption<'a>> {
    let ticket = context.query.strip_prefix("ticket=")?;
    let mut cookies = cookie_values(&context.cookie, SITE_OIDC_COOKIE);
    let verifier = cookies.next()?;
    if !valid_token(ticket) || !valid_token(verifier) || cookies.next().is_some() {
        return None;
    }
    let host = &context.host;
    let port = site_https_port(&context.authority);
    let authority = site_authority(host, port);
    Some(Redemption {
        route_id: route.id,
        host,
        port,
        ticket,
        verifier,
        proof: oidc_mac(
            &route.site_auth_key,
            &format!("site-redeem:{}:{authority}:{ticket}", route.id),
        ),
    })
}

fn redeemed_next(body: &[u8]) -> Option<String> {
    #[derive(serde::Deserialize)]
    struct Response {
        error_msg: String,
        data: Data,
    }
    #[derive(serde::Deserialize)]
    struct Data {
        next: String,
    }
    let response: Response = serde_json::from_slice(body).ok()?;
    let next = response.data.next;
    (response.error_msg.is_empty() && is_safe_redirect(&next)).then_some(next)
}

async fn redeem(route: &Route, context: &RequestContext) -> Option<String> {
    static CLIENT: LazyLock<Result<reqwest::Client, reqwest::Error>> = LazyLock::new(|| {
        reqwest::Client::builder()
            .https_only(true)
            .redirect(reqwest::redirect::Policy::none())
            .timeout(Duration::from_secs(5))
            .build()
    });
    let request = redemption(route, context)?;
    let response = CLIENT
        .as_ref()
        .ok()?
        .post(format!("{}/redeem", route.site_oidc_url))
        .json(&request)
        .send()
        .await
        .ok()?;
    if response.status() != reqwest::StatusCode::OK {
        return None;
    }
    let body = crate::control::read_control_body(response, 64 * 1024)
        .await
        .ok()?;
    redeemed_next(&body)
}

pub(crate) fn has_site_ticket(query: &str) -> bool {
    query
        .split('&')
        .any(|p| p == "ticket" || p.starts_with("ticket="))
}

async fn oidc_login(route: &Route, context: &RequestContext, now: u64) -> PolicyDecision {
    if !matches!(context.method.as_str(), "GET" | "HEAD") {
        let mut headers = login_headers();
        headers.push(("Allow".into(), "GET, HEAD".into()));
        return PolicyDecision::Respond {
            status: 405,
            headers,
            body: String::new(),
        };
    }
    if has_site_ticket(&context.query) {
        if context.method == "GET" {
            if let Some(next) = redeem(route, context).await {
                return login_success(route, context, now, next);
            }
        }
    } else {
        let mut bytes = [0; 32];
        if openssl::rand::rand_bytes(&mut bytes).is_ok() {
            return oidc_start(route, context, now, &hex(bytes));
        }
    }
    let mut headers = login_headers();
    headers.push(("Set-Cookie".into(), verifier_cookie("", 0)));
    PolicyDecision::Respond {
        status: 403,
        headers,
        body: String::new(),
    }
}

pub fn valid_site_auth_cookie(route: &Route, context: &RequestContext, now: u64) -> bool {
    cookie_values(&context.cookie, SITE_AUTH_COOKIE).any(|value| {
        let Some((expiry, signature)) = value.split_once('.') else {
            return false;
        };
        if expiry.len() > 11 || !expiry.bytes().all(|b| b.is_ascii_digit()) {
            return false;
        }
        let Ok(expiry) = expiry.parse::<u64>() else {
            return false;
        };
        expiry > now
            && constant_time_equal(
                signature.as_bytes(),
                site_auth_signature(&route.site_auth_key, &context.host, expiry).as_bytes(),
            )
    })
}

pub fn site_auth_signature(key: &str, host: &str, expiry: u64) -> String {
    let mut mac =
        Hmac::<Sha1Digest>::new_from_slice(key.as_bytes()).expect("HMAC accepts any key length");
    mac.update(format!("{host}:{expiry}").as_bytes());
    hex(mac.finalize().into_bytes())
}

pub fn site_auth_credential_digest(key: &str, username: &str, password: &str) -> String {
    hex(Sha256::digest(
        format!("{key}\0{username}\0{password}").as_bytes(),
    ))
}

fn safe_next_path(query: &str) -> String {
    safe_redirect(&percent_decode(
        query
            .split('&')
            .find_map(|p| p.strip_prefix("next="))
            .unwrap_or(""),
    ))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn oidc() -> (Route, RequestContext) {
        let route = Route {
            id: 31,
            enable_https: true,
            site_oidc_url: "https://panel.example/custom/v1/site-auth".into(),
            site_auth_key: "1234567890abcdef".repeat(4),
            site_auth_ttl_hours: 2,
            ..Default::default()
        };
        let req = RequestContext {
            host: "site.example".into(),
            method: "GET".into(),
            path: SITE_AUTH_PATH.into(),
            query: "next=%2Fdashboard%3Ftab%3Da%26sort%3Db%2520c".into(),
            ..Default::default()
        };
        (route, req)
    }

    #[test]
    fn site_oidc_signs_the_decoded_destination_and_binds_redemption_to_the_verifier() {
        let (route, mut req) = oidc();
        let verifier = "2a".repeat(32);
        let PolicyDecision::Respond {
            status: 303,
            headers,
            ..
        } = oidc_start(&route, &req, 120, &verifier)
        else {
            panic!("expected OIDC redirect");
        };
        let location = concat!(
            "https://panel.example/custom/v1/site-auth/start?route_id=31&host=site.example",
            "&challenge=0611b4c073fe9f6b2de3aa64b2b1cbe6f5ee13516e3229b6527aa039ba3395cf",
            "&ts=120&sig=69851e42c0f6ebd62de342360e98993be69198ce4904dbb2771e68cd86cf2953",
            "&next=%2Fdashboard%3Ftab%3Da%26sort%3Db%2520c"
        );
        assert!(headers.contains(&("Location".into(), location.into())));
        assert!(headers.contains(&(
            "Set-Cookie".into(),
            format!("{SITE_OIDC_COOKIE}={verifier}; Max-Age=600; Path=/; Secure; HttpOnly; SameSite=Lax")
        )));
        let ticket = "aa".repeat(32);
        req.cookie = format!("other=1; {SITE_OIDC_COOKIE}={verifier}");
        req.query = format!("ticket={ticket}");
        assert_eq!(
            serde_json::to_value(redemption(&route, &req).unwrap()).unwrap(),
            serde_json::json!({
                "route_id": 31,
                "host": "site.example",
                "ticket": ticket,
                "verifier": verifier,
                "proof": "9e82a95b5286d821284c5c514ab93041aff396b7813514db55ee9d82a621864d"
            })
        );
        req.authority = "site.example:443".into();
        assert_eq!(redemption(&route, &req).unwrap().port, None);
        req.authority = "site.example:9443".into();
        let PolicyDecision::Respond {
            status: 303,
            headers: port_headers,
            ..
        } = oidc_start(&route, &req, 120, &verifier)
        else {
            panic!("expected OIDC redirect with port");
        };
        let port_loc = port_headers
            .iter()
            .find(|(k, _)| k == "Location")
            .unwrap()
            .1
            .as_str();
        assert!(port_loc.contains("host=site.example&port=9443&challenge="));
        assert_eq!(redemption(&route, &req).unwrap().port, Some(9443));
    }

    #[tokio::test]
    async fn site_oidc_login_sends_only_the_challenge_and_sanitizes_next() {
        let (route, mut req) = oidc();
        req.query = "next=%2F%2Fother.example".into();
        for method in ["GET", "HEAD"] {
            req.method = method.into();
            let PolicyDecision::Respond {
                status: 303,
                headers,
                ..
            } = site_auth_login(&route, &req, "password form", 120).await
            else {
                panic!("expected controller redirect");
            };
            let header = |name| headers.iter().find(|(k, _)| k == name).unwrap().1.as_str();
            let verifier = cookie_values(header("Set-Cookie"), SITE_OIDC_COOKIE)
                .next()
                .unwrap();
            assert!(valid_token(verifier));
            let location = header("Location");
            assert!(location.contains(&format!("&challenge={:x}&", Sha256::digest(verifier))));
            assert!(!location.contains(verifier));
            assert!(location.ends_with("&next=%2F"));
        }
    }

    #[tokio::test]
    async fn site_oidc_rejects_empty_form_credentials_and_invalid_callbacks() {
        let (route, mut req) = oidc();
        req.method = "POST".into();
        req.content_type = "application/x-www-form-urlencoded".into();
        req.body = b"username=&password=".to_vec();
        assert!(matches!(
            site_auth_login(&route, &req, "", 120).await,
            PolicyDecision::Respond { status: 405, .. }
        ));
        let ticket = format!("ticket={}", "a".repeat(64));
        let cookie = format!("{SITE_OIDC_COOKIE}={}", "b".repeat(64));
        for (method, query, cookies) in [
            ("GET", ticket.clone(), String::new()),
            ("GET", ticket.clone(), format!("{SITE_OIDC_COOKIE}=bad")),
            ("GET", ticket.clone(), format!("{cookie}; {cookie}")),
            ("GET", "ticket=".into(), cookie.clone()),
            ("GET", format!("ticket={}", "A".repeat(64)), cookie.clone()),
            ("GET", format!("{ticket}&{ticket}"), cookie.clone()),
            ("HEAD", ticket, cookie),
        ] {
            req.method = method.into();
            req.query = query;
            req.cookie = cookies;
            let PolicyDecision::Respond {
                status: 403,
                headers,
                ..
            } = site_auth_login(&route, &req, "", 120).await
            else {
                panic!("invalid callback was not denied");
            };
            assert!(!headers
                .iter()
                .any(|(k, v)| k == "Location" || v.starts_with(SITE_AUTH_COOKIE)));
        }
    }

    #[test]
    fn site_oidc_only_grants_a_local_session_for_a_successful_redeem() {
        for body in [
            r#"{"error_msg":"denied","data":{"next":"/"}}"#,
            r#"{"data":{"next":"/"}}"#,
            r#"{"error_msg":"","data":null}"#,
            r#"{"error_msg":"","data":{"next":"//other.example"}}"#,
            r#"{"error_msg":"","data":{"next":"/\\other.example"}}"#,
            r#"{"error_msg":"","data":{"next":"/\r\nX-Test: true"}}"#,
        ] {
            assert!(redeemed_next(body.as_bytes()).is_none());
        }
        let (route, mut req) = oidc();
        let body = br#"{"error_msg":"","data":{"next":"/reports?q=1"}}"#;
        let PolicyDecision::Respond {
            status: 303,
            headers,
            ..
        } = login_success(&route, &req, 120, redeemed_next(body).unwrap())
        else {
            panic!("expected session redirect");
        };
        assert!(headers.contains(&("Location".into(), "/reports?q=1".into())));
        assert!(headers.contains(&("Set-Cookie".into(), verifier_cookie("", 0))));
        let (_, session) = headers
            .iter()
            .find(|(name, value)| name == "Set-Cookie" && value.starts_with(SITE_AUTH_COOKIE))
            .unwrap();
        assert!(session.ends_with("; Max-Age=7200; Path=/; Secure; HttpOnly; SameSite=Lax"));
        req.cookie = session.split_once(';').unwrap().0.into();
        assert!(valid_site_auth_cookie(&route, &req, 7319));
        assert!(!valid_site_auth_cookie(&route, &req, 7320));
        req.host = "other.example".into();
        assert!(!valid_site_auth_cookie(&route, &req, 121));
    }
}
