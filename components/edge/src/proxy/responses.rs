use super::{ProxyService, RequestLogContext};
use crate::policy::{self, PolicyDecision, RequestContext};
use pingora::{proxy::Session, Error, Result};
use pingora_error::ErrorType::{
    ConnectionClosed, HTTPStatus, InternalError, ReadError, WriteError,
};
use pingora_http::ResponseHeader;
use std::time::{Duration, Instant};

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
        let Some(snapshot) = ctx.snapshot.as_ref() else {
            return Ok(());
        };
        let Some(route) = snapshot.route_for_host(&ctx.host) else {
            return Ok(());
        };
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
        if snapshot.config.gzip && should_compress(response, snapshot.config.gzip_min_length) {
            if let Some(compression) = session
                .downstream_modules_ctx
                .get_mut::<pingora::modules::http::compression::ResponseCompression>(
            ) {
                compression.adjust_algorithm_level(
                    pingora::protocols::http::compression::Algorithm::Gzip,
                    5,
                );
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
        if let Some(response) = ctx.deferred_waf_response.take() {
            if session.as_downstream().response_written().is_some() {
                ctx.waf_responded = true;
                return pingora::proxy::FailToProxy {
                    error_code: 0,
                    can_reuse_downstream: false,
                };
            }
            match response {
                super::request::DeferredWafResponse::Block { status, body } => {
                    ctx.waf_responded = true;
                    if let Err(error) = respond_waf_block(session, status, body).await {
                        tracing::debug!(
                            %error,
                            status,
                            "could not write deferred WAF block response"
                        );
                    }
                    return pingora::proxy::FailToProxy {
                        error_code: status,
                        can_reuse_downstream: false,
                    };
                }
                super::request::DeferredWafResponse::Takeover { pow, context } => {
                    if let Some((snapshot, route)) = ctx.snapshot.as_ref().and_then(|snapshot| {
                        snapshot
                            .route_for_host(&ctx.host)
                            .map(|route| (snapshot, route))
                    }) {
                        ctx.waf_responded = true;
                        if let Err(error) = self
                            .issue_pow(session, route, &pow, snapshot.pow_page(), &context)
                            .await
                        {
                            tracing::debug!(
                                %error,
                                "could not write deferred WAF PoW challenge"
                            );
                        }
                        return pingora::proxy::FailToProxy {
                            error_code: 200,
                            can_reuse_downstream: false,
                        };
                    }
                }
            }
        }
        let status = match error.etype() {
            HTTPStatus(status) => *status,
            _ => match error.esource() {
                pingora::ErrorSource::Upstream => 502,
                pingora::ErrorSource::Downstream => match error.etype() {
                    WriteError | ReadError | ConnectionClosed => 0,
                    _ => 400,
                },
                _ if error.etype() == &ConnectionClosed => 0,
                _ => 500,
            },
        };
        if status > 0 && session.as_downstream().response_written().is_none() {
            let page = ctx
                .snapshot
                .as_ref()
                .filter(|snapshot| {
                    snapshot
                        .route_for_host(&ctx.host)
                        .is_some_and(|route| !route.is_pages())
                })
                .and_then(|snapshot| snapshot.config.origin_error_page.as_ref())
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
            can_reuse_downstream: false,
        }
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
    if response.status != http::StatusCode::OK {
        return false;
    }
    let headers = &response.headers;
    if headers.contains_key(http::header::CONTENT_RANGE)
        || headers.contains_key(http::header::CONTENT_ENCODING)
    {
        return false;
    }
    let size = headers
        .get("content-length")
        .and_then(|value| value.to_str().ok())
        .and_then(|value| value.parse::<u64>().ok());
    let content = headers
        .get("content-type")
        .and_then(|value| value.to_str().ok())
        .unwrap_or_default();
    size.is_none_or(|size| size >= minimum)
        && (content.starts_with("text/")
            || content.starts_with("application/json")
            || content.starts_with("application/javascript")
            || content.starts_with("application/xml")
            || content.starts_with("image/svg+xml"))
}

pub(super) async fn respond_waf_block(
    session: &mut Session,
    status: u16,
    body: String,
) -> Result<()> {
    if body.is_empty() {
        return session.respond_error(status).await;
    }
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
        session
            .write_response_body(Some(body.into_bytes().into()), true)
            .await?;
    }
    Ok(())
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
                .insert_header(name, value)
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
            session
                .write_response_body(Some(body.into_bytes().into()), true)
                .await?;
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
        session
            .write_response_body(Some(contents.to_vec().into()), true)
            .await?;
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
            session
                .write_response_body(Some(body.into_bytes().into()), true)
                .await?;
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
    use super::should_compress;
    use pingora_http::ResponseHeader;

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
}
