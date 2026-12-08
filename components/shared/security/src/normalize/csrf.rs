//! Origin / Fetch-Metadata CSRF signal derivation.

use crate::request::SecurityRequest;

fn has_application_cookies(headers: &http::HeaderMap, ignored_cookie_names: &[&str]) -> bool {
    headers
        .get_all(http::header::COOKIE)
        .iter()
        .filter_map(|value| value.to_str().ok())
        .flat_map(|header| header.split(';'))
        .map(str::trim)
        .filter(|part| !part.is_empty())
        .any(|part| {
            part.split_once('=').is_none_or(|(name, _)| {
                let name = name.trim();
                !name.is_empty() && !ignored_cookie_names.contains(&name)
            })
        })
}

/// Evaluates whether an unsafe cookie-authenticated request is cross-origin or lacks verifiable origin.
pub fn csrf_context(request: &SecurityRequest<'_>) -> Option<&'static str> {
    if matches!(request.method, "GET" | "HEAD" | "OPTIONS" | "TRACE")
        || !has_application_cookies(request.headers, request.ignored_cookie_names)
    {
        return None;
    }
    match request
        .headers
        .get("sec-fetch-site")
        .and_then(|value| value.to_str().ok())
        .map(|value| value.trim().to_ascii_lowercase())
        .as_deref()
    {
        Some("cross-site" | "same-site") => return Some("cross_origin"),
        Some("same-origin") => {
            if request
                .headers
                .get(http::header::ORIGIN)
                .and_then(|value| value.to_str().ok())
                .is_some_and(|raw| raw.trim().eq_ignore_ascii_case("null"))
            {
                return Some("cross_origin");
            }
            return None;
        }
        _ => {}
    }
    let https = request.https || request.trusted_https;
    let scheme = if https { "https" } else { "http" };
    let authority = if request.authority.is_empty() {
        request.host
    } else {
        request.authority
    };
    let target = url::Url::parse(&format!("{scheme}://{authority}")).ok()?;
    if let Some(value) = request.headers.get(http::header::ORIGIN) {
        let origin = value
            .to_str()
            .ok()
            .and_then(|value| url::Url::parse(value).ok());
        return (!origin.is_some_and(|origin| origin.origin() == target.origin()))
            .then_some("cross_origin");
    }
    if let Some(referer) = request
        .headers
        .get(http::header::REFERER)
        .and_then(|value| value.to_str().ok())
        .and_then(|value| url::Url::parse(value).ok())
    {
        return (referer.origin() != target.origin()).then_some("cross_origin");
    }
    Some("missing_origin")
}
