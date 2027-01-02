use super::{ProxyService, RequestLogContext};
use crate::policy::{self, PolicyDecision, RequestContext};
use pingora::{proxy::Session, Error, Result};
use pingora_error::ErrorType::{
    ConnectionClosed, HTTPStatus, InternalError, ReadError, ReadTimedout, WriteError, WriteTimedout,
};
use pingora_http::ResponseHeader;
use std::time::{Duration, Instant};

// An origin must not plant a known verifier or replace a signed site session.
pub(super) fn strip_upstream_site_cookies(response: &mut ResponseHeader) -> Result<()> {
    let cookies = response.headers.get_all(http::header::SET_COOKIE);
    let reserved = |value: &http::HeaderValue| {
        policy::is_site_cookie(&String::from_utf8_lossy(value.as_bytes()))
    };
    if !cookies.iter().any(reserved) {
        return Ok(());
    }
    let allowed: Vec<_> = cookies.iter().filter(|v| !reserved(v)).cloned().collect();
    response.remove_header(&http::header::SET_COOKIE);
    for value in allowed {
        response.append_header(http::header::SET_COOKIE, value)?;
    }
    Ok(())
}

impl ProxyService {
    pub(super) async fn filter_response(
        &self,
        session: &mut Session,
        response: &mut ResponseHeader,
        ctx: &mut RequestLogContext,
    ) -> Result<()> {
        if session.as_downstream().is_subrequest() {
            return Ok(());
        }
        let Some(matched) = &ctx.matched else {
            return Ok(());
        };
        let route = matched.route();
        let snapshot = matched.snapshot();
        if let Some(port) = self.http3_port.filter(|_| {
            ctx.https && route.enable_https && route.enable_http2
                && self.http3_ready.as_ref().is_some_and(|ready|
                    ready.load(std::sync::atomic::Ordering::Acquire))
        }) {
            response.insert_header("alt-svc", format!("h3=\":{port}\"; ma=300"))?;
        }
        if let Some(cookie) = &ctx.pow_cookie {
            response.append_header("set-cookie", cookie.as_str())?;
        }
        if response.status == http::StatusCode::SWITCHING_PROTOCOLS {
            session.as_downstream_mut().set_read_timeout(None);
            return Ok(());
        }
        if response.status.is_informational() {
            return Ok(());
        }
        if route.site_auth_ttl_hours != 0 {
            response.insert_header("cache-control", "private, no-store")?;
        }
        // A zero-length origin response can end on the header, without a body callback.
        let declares_empty_body = response
            .headers
            .get(http::header::CONTENT_LENGTH)
            .and_then(|value| value.to_str().ok())
            .and_then(|value| value.parse::<u64>().ok())
            == Some(0);
        if !route.is_pages() && !declares_empty_body {
            if let Some(page) = snapshot.config.origin_error_page.as_ref() {
                if let Some(body) = origin_error_body(
                    page,
                    session.req_header().method.as_str(),
                    &ctx.host,
                    response.status.as_u16(),
                ) {
                    response.insert_header("content-type", "text/html; charset=utf-8")?;
                    response.insert_header("content-length", body.len())?;
                    response.remove_header("content-encoding");
                    response.remove_header("transfer-encoding");
                    response.remove_header("etag");
                    if session.req_header().method != http::Method::HEAD {
                        ctx.origin_error_body = Some(body.into_bytes().into());
                        ctx.origin_error_replaced = true;
                    }
                }
            }
        }
        let performance = ctx
            .node_policy
            .get_or_insert_with(|| self.performance.current());
        let node = performance
            .policy
            .settings
            .as_ref()
            .map(|s| s.compression)
            .unwrap_or_default();
        let effective = ctx
            .request_policy
            .as_ref()
            .map(|site| site.response_settings(session.req_header(), response));
        if let Some(policy) = &effective {
            if let Some(transfer) = &ctx.transfer {
                transfer.received_header(policy);
            }
            if let Some(timeout) = policy.downstream_write_timeout {
                session
                    .as_downstream_mut()
                    .set_write_timeout(crate::runtime::performance::seconds(timeout));
            }
        }
        let gzip = effective
            .as_ref()
            .or(route.performance.as_deref())
            .map_or(node, |site| site.compression(node));
        if gzip.gzip_enabled && should_compress(response, gzip.gzip_min_length) {
            if let Some(compression) = session
                .downstream_modules_ctx
                .get_mut::<pingora::modules::http::compression::ResponseCompression>(
            ) {
                compression.adjust_algorithm_level(
                    pingora::protocols::http::compression::Algorithm::Gzip,
                    gzip.gzip_level,
                );
                // The disabled module skipped Accept-Encoding during the request phase.
                compression.request_filter(session.downstream_session.req_header());
            }
        }
        Ok(())
    }

    pub(super) fn filter_response_body(
        &self,
        _: &mut Session,
        body: &mut Option<bytes::Bytes>,
        _: bool,
        ctx: &mut RequestLogContext,
    ) -> Result<Option<Duration>> {
        if ctx.origin_error_replaced {
            *body = ctx.origin_error_body.take();
        }
        let Some(chunk) = body
            .as_ref()
            .filter(|chunk| ctx.response_rate != 0 && !chunk.is_empty())
        else {
            return Ok(None);
        };
        let now = Instant::now();
        let ready = ctx.next_response_write.unwrap_or(now).max(now);
        ctx.next_response_write = ready.checked_add(Duration::from_secs_f64(
            chunk.len() as f64 / ctx.response_rate as f64,
        ));
        Ok(Some(ready.saturating_duration_since(now)))
    }

    pub(super) async fn respond_to_failure(
        &self,
        session: &mut Session,
        error: &Error,
        ctx: &mut RequestLogContext,
    ) -> pingora::proxy::FailToProxy {
        let status = failure_status(error, session.req_header().version);
        if status > 0 && session.as_downstream().response_written().is_none() {
            let page = ctx
                .matched
                .as_ref()
                .filter(|matched| !matched.route().is_pages())
                .and_then(|matched| matched.snapshot().config.origin_error_page.as_ref())
                .filter(|page| !page.get_only);
            let result = if let Some(body) = page.and_then(|page| {
                origin_error_body(
                    page,
                    session.req_header().method.as_str(),
                    &ctx.host,
                    status,
                )
            }) {
                respond_policy_decision(
                    session,
                    PolicyDecision::Respond {
                        status,
                        headers: vec![("Content-Type".into(), "text/html; charset=utf-8".into())],
                        body,
                    },
                )
                .await
                .map(|_| ())
            } else {
                session.respond_error(status).await
            };
            if let Err(error) = result {
                tracing::debug!(%error, status, "could not write proxy failure response");
            }
        }
        pingora::proxy::FailToProxy {
            error_code: status,
            // On a local error Pingora would call finish() and send END_STREAM
            // on a truncated response. Dropping the H2 stream keeps siblings alive.
            can_reuse_downstream: false,
        }
    }
}

fn failure_status(error: &Error, version: http::Version) -> u16 {
    match error.etype() {
        HTTPStatus(status) => *status,
        _ => match error.esource() {
            pingora::ErrorSource::Upstream => 502,
            pingora::ErrorSource::Downstream => match error.etype() {
                ReadTimedout if version == http::Version::HTTP_2 => 408,
                WriteTimedout if version == http::Version::HTTP_2 => 0,
                WriteError | ReadError | ConnectionClosed => 0,
                _ => 400,
            },
            _ if error.etype() == &ConnectionClosed => 0,
            _ => 500,
        },
    }
}

fn origin_error_body(
    page: &crate::protocol::config::OriginErrorPage,
    method: &str,
    host: &str,
    status: u16,
) -> Option<String> {
    if (page.get_only && method != "GET") || !page.status_codes.contains(&status) {
        return None;
    }
    Some(
        page.html
            .replace("{{status}}", &status.to_string())
            .replace("{{host}}", host),
    )
}

fn should_compress(response: &ResponseHeader, minimum: u64) -> bool {
    use http::{header, StatusCode};

    let status = response.status;
    let headers = &response.headers;

    // 排除无响应体及部分内容响应
    if status.is_informational()
        || matches!(
            status,
            StatusCode::NO_CONTENT
                | StatusCode::RESET_CONTENT
                | StatusCode::NOT_MODIFIED
                | StatusCode::PARTIAL_CONTENT
        )
    {
        return false;
    }

    // 排除范围响应及已编码响应
    if headers.contains_key(header::CONTENT_RANGE)
        || headers.contains_key(header::CONTENT_ENCODING)
    {
        return false;
    }

    // 遵循 Cache-Control: no-transform
    if headers
        .get_all(header::CACHE_CONTROL)
        .iter()
        .filter_map(|v| v.to_str().ok())
        .flat_map(|v| v.split(','))
        .any(|v| v.trim().eq_ignore_ascii_case("no-transform"))
    {
        return false;
    }

    // 检查最小压缩体积，允许未知长度
    if let Some(size) = headers
        .get(header::CONTENT_LENGTH)
        .and_then(|v| v.to_str().ok())
        .and_then(|v| v.trim().parse::<u64>().ok())
    {
        if size == 0 || size < minimum {
            return false;
        }
    }

    // 标准化 MIME 类型
    let content = headers
        .get(header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .unwrap_or_default()
        .split(';')
        .next()
        .unwrap_or_default()
        .trim()
        .to_ascii_lowercase();

    // 排除实时流式响应及 gRPC
    if matches!(
        content.as_str(),
        "text/event-stream"
            | "application/x-ndjson"
            | "application/ndjson"
            | "application/json-seq"
            | "application/stream+json"
    ) || content.starts_with("application/grpc")
    {
        return false;
    }

    // 可压缩 MIME 类型
    content.starts_with("text/")
        || (content.starts_with("application/")
            && (content.ends_with("+json")
                || content.ends_with("+xml")))
        || matches!(
            content.as_str(),
            "application/json"
                | "application/javascript"
                | "application/x-javascript"
                | "application/ecmascript"
                | "application/x-ecmascript"
                | "application/xml"
                | "application/wasm"
                | "application/graphql"
                | "application/sql"
                | "application/yaml"
                | "application/x-yaml"
                | "application/toml"
                | "application/rtf"
                | "application/x-tar"
                | "application/postscript"
                | "application/x-font-ttf"
                | "application/x-font-otf"
                | "application/vnd.ms-fontobject"
                | "image/svg+xml"
                | "font/ttf"
                | "font/otf"
                | "font/sfnt"
                | "font/collection"
        )
}

pub(super) struct WafBlockContext<'a> {
    pub(super) host: &'a str,
    pub(super) request_id: &'a str,
    pub(super) client_ip: &'a str,
    pub(super) reason: &'a str,
}

pub(super) fn render_waf_block_body(
    page: &crate::protocol::config::WafBlockPage,
    status: u16,
    ctx: &WafBlockContext<'_>,
) -> String {
    let status = status.to_string();
    let template = page.html.as_str();
    let mut output = String::with_capacity(template.len() + 128);
    let mut rest = template;
    while let Some(start) = rest.find("{{") {
        output.push_str(&rest[..start]);
        let after_open = &rest[start + 2..];
        let Some(end) = after_open.find("}}") else {
            output.push_str("{{");
            rest = after_open;
            continue;
        };
        let key = &after_open[..end];
        let replacement = match key {
            "status" => Some(status.as_str()),
            "host" => Some(ctx.host),
            "request_id" => Some(ctx.request_id),
            "client_ip" => Some(ctx.client_ip),
            "reason" => Some(ctx.reason),
            _ => None,
        };
        if let Some(value) = replacement {
            output.push_str(&policy::html_escape(value));
        } else {
            output.push_str(&rest[start..start + 2 + end + 2]);
        }
        rest = &after_open[end + 2..];
    }
    output.push_str(rest);
    output
}

pub(super) async fn respond_waf_block(
    session: &mut Session,
    status: u16,
    body: String,
    page: Option<&crate::protocol::config::WafBlockPage>,
    ctx: &WafBlockContext<'_>,
) -> Result<()> {
    let body = if body.trim().is_empty() {
        match page {
            Some(page) => render_waf_block_body(page, status, ctx),
            None => return session.respond_error(status).await,
        }
    } else {
        body
    };
    session.set_keepalive(None);
    let mut response = ResponseHeader::build(status, Some(4))
        .map_err(|error| Error::because(InternalError, "failed to build block response", error))?;
    let _ = response.insert_header("Content-Type", "text/html; charset=utf-8");
    let _ = response.insert_header("Cache-Control", "private, no-store");
    let _ = response.insert_header("Content-Length", body.len());
    let end_of_stream = session.req_header().method == http::Method::HEAD;
    session
        .write_response_header(Box::new(response), end_of_stream)
        .await?;
    if !end_of_stream {
        write_local_body(session, body.into_bytes().into(), true).await?;
    }
    Ok(())
}

// Pingora bounds an entire write_body call, including successive waits for
// flow-control credit. Give large local H2 responses a fresh deadline for
// each frame-sized chunk without copying or changing H1/H3 write boundaries.
pub(crate) async fn write_local_body(
    session: &mut Session,
    mut data: bytes::Bytes,
    end: bool,
) -> Result<()> {
    const CHUNK: usize = 16 * 1024;
    if session.req_header().version != http::Version::HTTP_2 {
        return session.write_response_body(Some(data), end).await;
    }
    loop {
        let chunk = data.split_to(data.len().min(CHUNK));
        // Pingora's outer H2 write timeout has no source on direct writes.
        session
            .write_response_body(Some(chunk), end && data.is_empty())
            .await
            .map_err(|error| match error.etype() {
                WriteTimedout => error.into_down(),
                _ => error,
            })?;
        if data.is_empty() {
            return Ok(());
        }
    }
}

pub(super) async fn respond_policy_decision(
    session: &mut Session,
    decision: PolicyDecision,
) -> Result<bool> {
    if let PolicyDecision::Respond {
        status,
        headers,
        body,
    } = decision
    {
        let mut response = ResponseHeader::build(status, Some(4))
            .map_err(|error| Error::because(InternalError, "failed to build response", error))?;
        for (name, value) in headers {
            response
                .append_header(name, value)
                .map_err(|error| Error::because(InternalError, "failed to set header", error))?;
        }
        response
            .insert_header("Content-Length", body.len())
            .map_err(|error| Error::because(InternalError, "failed to set length", error))?;
        session
            .write_response_header(
                Box::new(response),
                body.is_empty() || session.req_header().method == http::Method::HEAD,
            )
            .await?;
        if !body.is_empty() && session.req_header().method != http::Method::HEAD {
            write_local_body(session, body.into_bytes().into(), true).await?;
        }
        return Ok(true);
    }
    Ok(false)
}

pub(super) async fn serve_pow_static(session: &mut Session, path: &str) -> Result<bool> {
    let relative = path
        .strip_prefix(policy::POW_STATIC_PREFIX)
        .unwrap_or_default()
        .trim_start_matches('/');
    let Some(relative) = sanitize_static_path(relative) else {
        let _ = session.respond_error(404).await;
        return Ok(true);
    };
    let Some((contents, content_type)) = policy::pow_static(relative) else {
        let _ = session.respond_error(404).await;
        return Ok(true);
    };
    let mut response = ResponseHeader::build(200, Some(2)).map_err(|error| {
        Error::because(InternalError, "failed to build PoW static response", error)
    })?;
    let _ = response.insert_header("Content-Type", content_type);
    let _ = response.insert_header("Content-Length", contents.len());
    let end_of_stream = contents.is_empty() || session.req_header().method == http::Method::HEAD;
    session
        .write_response_header(Box::new(response), end_of_stream)
        .await?;
    if !end_of_stream {
        write_local_body(session, contents.to_vec().into(), true).await?;
    }
    Ok(true)
}

fn sanitize_static_path(value: &str) -> Option<&str> {
    (!value.is_empty()
        && !value.starts_with('/')
        && !value.contains('\\')
        && !value.contains('\0')
        && value
            .split('/')
            .all(|segment| segment != ".." && !segment.is_empty()))
    .then_some(value)
}

impl ProxyService {
    pub(super) async fn issue_pow(
        &self,
        session: &mut Session,
        route: &crate::protocol::config::Route,
        config: &crate::protocol::config::PoWConfig,
        page: &crate::protocol::config::PoWPageConfig,
        context: &RequestContext,
    ) -> Result<bool> {
        if !session.as_downstream_mut().is_body_empty() {
            session.set_keepalive(None);
        }
        let Some((id, challenge)) = self.pow.issue(config, route, context, policy::unix_now())
        else {
            let _ = session.respond_error(503).await;
            return Ok(true);
        };
        let body = policy::render_pow_challenge(config, route, page, context, &id, &challenge);
        let mut response = ResponseHeader::build(200, Some(4))
            .map_err(|error| Error::because(InternalError, "failed to build challenge", error))?;
        let _ = response.insert_header("Content-Type", "text/html; charset=utf-8");
        let _ = response.insert_header("Cache-Control", "no-store");
        let _ = response.insert_header("Content-Length", body.len());
        let end_of_stream = body.is_empty() || session.req_header().method == http::Method::HEAD;
        session
            .write_response_header(Box::new(response), end_of_stream)
            .await?;
        if !end_of_stream {
            write_local_body(session, body.into_bytes().into(), true).await?;
        }
        Ok(true)
    }

    pub(super) async fn serve_pow_api(
        &self,
        session: &mut Session,
        route: &crate::protocol::config::Route,
        context: &RequestContext,
        https: bool,
    ) -> Result<bool> {
        if !context.path.ends_with("/pass-challenge") {
            let _ = session.respond_error(404).await;
            return Ok(true);
        }
        let mut form = policy::parse_form(context.query.as_bytes());
        form.extend(policy::parse_form(&context.body));
        let id = form.get("id").map(String::as_str).unwrap_or_default();
        let response = form.get("response").map(String::as_str).unwrap_or_default();
        let nonce = form.get("nonce").map(String::as_str).unwrap_or_default();
        match self
            .pow
            .verify(route, context, id, response, nonce, policy::unix_now())
        {
            Ok((token, redirect, ttl)) => {
                let cookie = policy::session_cookie(&token, ttl, https);
                let mut headers = vec![
                    ("Set-Cookie".into(), cookie),
                    ("Cache-Control".into(), "no-store".into()),
                ];
                if form.get("redir").is_some_and(|redir| !redir.is_empty()) {
                    headers.push(("Location".into(), redirect));
                    respond_policy_decision(
                        session,
                        PolicyDecision::Respond {
                            status: 302,
                            headers,
                            body: String::new(),
                        },
                    )
                    .await
                } else {
                    headers.push(("Content-Type".into(), "application/json".into()));
                    respond_policy_decision(
                        session,
                        PolicyDecision::Respond {
                            status: 200,
                            headers,
                            body: r#"{"ok":true}"#.to_owned(),
                        },
                    )
                    .await
                }
            }
            Err(status) => {
                let _ = session.respond_error(status).await;
                Ok(true)
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::{failure_status, should_compress};
    use pingora::Error;
    use pingora_error::ErrorType::{HTTPStatus, ReadTimedout, WriteTimedout};
    use pingora_http::ResponseHeader;

    #[test]
    fn failure_status_maps_downstream_h2_read_timeout_to_408() {
        let down_read = Error::new_down(ReadTimedout);
        assert_eq!(failure_status(&down_read, http::Version::HTTP_2), 408);
        assert_eq!(failure_status(&down_read, http::Version::HTTP_11), 400);

        let up_read = Error::new_up(ReadTimedout);
        assert_eq!(failure_status(&up_read, http::Version::HTTP_2), 502);

        let down_write = Error::new_down(WriteTimedout);
        assert_eq!(failure_status(&down_write, http::Version::HTTP_2), 0);

        let status_504 = Error::explain(HTTPStatus(504), "timeout");
        assert_eq!(failure_status(&status_504, http::Version::HTTP_2), 504);
    }

    #[test]
    fn site_oidc_blocks_origin_cookie_injection_without_combining_application_cookies() {
        let mut response = ResponseHeader::build(200, None).unwrap();
        for value in [
            "theme=dark",
            "__Host-openflare_site_oidc=known; Secure; Path=/",
            "__Host-openflare_site_auth=invalid; Secure; Path=/",
            "lang=en",
        ] {
            response.append_header("set-cookie", value).unwrap();
        }
        super::strip_upstream_site_cookies(&mut response).unwrap();
        let values: Vec<_> = response
            .headers
            .get_all("set-cookie")
            .iter()
            .map(|v| v.to_str().unwrap())
            .collect();
        assert_eq!(values, ["theme=dark", "lang=en"]);
    }

    #[test]
    fn should_compress_skips_partial_and_already_encoded_responses() {
        let mut ok_html = ResponseHeader::build(200, None).unwrap();
        ok_html
            .insert_header("Content-Type", "text/html; charset=utf-8")
            .unwrap();
        assert!(should_compress(&ok_html, 1024));

        let mut partial = ResponseHeader::build(206, None).unwrap();
        partial
            .insert_header("Content-Type", "text/html; charset=utf-8")
            .unwrap();
        partial
            .insert_header("Content-Range", "bytes 0-99/2048")
            .unwrap();
        assert!(!should_compress(&partial, 0));

        let mut with_range = ok_html.clone();
        with_range
            .insert_header("Content-Range", "bytes 0-99/2048")
            .unwrap();
        assert!(!should_compress(&with_range, 0));

        let mut preencoded = ok_html;
        preencoded.insert_header("Content-Encoding", "br").unwrap();
        assert!(!should_compress(&preencoded, 0));
    }

    #[test]
    fn render_waf_block_body_substitutes_and_escapes_context() {
        let page = crate::protocol::config::WafBlockPage {
            html: "{{status}}|{{host}}|{{request_id}}|{{client_ip}}|{{reason}}|{{unknown}}|{{unclosed".into(),
        };
        let rendered = super::render_waf_block_body(
            &page,
            403,
            &super::WafBlockContext {
                host: "a.example<script>",
                request_id: "{{host}}",
                client_ip: "198.51.100.7",
                reason: "attack_protection",
            },
        );
        assert_eq!(
            rendered,
            "403|a.example&lt;script&gt;|{{host}}|198.51.100.7|attack_protection|{{unknown}}|{{unclosed"
        );
    }
}
