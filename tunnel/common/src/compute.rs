use bytes::Bytes;
use http::{header, HeaderMap, HeaderName, Method, Request, Response, StatusCode, Uri};
use http_body_util::{combinators::BoxBody, BodyExt, Full};
use hyper::{body::Incoming, client::conn::http1};
use hyper_util::rt::TokioIo;
use std::time::Duration;
use tokio::io::{AsyncRead, AsyncWrite};
use tokio::time::{timeout_at, Instant};
use tokio_util::task::AbortOnDropHandle;

pub use openflare_compute_call::stream::BodyError;
use openflare_compute_call::stream::{declared_body_too_large, Stream};

pub use openflare_compute_call::{
    has_call_headers, is_probe, Verifier, CAPABILITY, DEPLOYMENT_HEADER, GRANT_HEADER,
    NODE_HEADER, PROBE_NOT_READY, PROBE_PATH, PROBE_READY, PROBE_REPLY_HEADER, RELAY_ERROR_HEADER,
    RELAY_ERR_UPSTREAM_CONNECT, SERVICE_TYPE,
};

pub const MAX_CALLS: usize = 8;
pub const MAX_PROBES: usize = 2;
pub const CONNECT_TIMEOUT: Duration = Duration::from_millis(300);
pub const CONNECTOR_TIMEOUT: Duration = Duration::from_secs(4);
pub const RELAY_TIMEOUT: Duration = Duration::from_secs(5);
const MAX_BODY_BYTES: usize = openflare_compute_call::MAX_BODY_BYTES;

type Reply = Response<BoxBody<Bytes, BodyError>>;

pub fn accepts(request: &Request<Incoming>) -> bool {
    request.method() != Method::CONNECT
        && request.uri().path().starts_with('/')
        && !request.headers().contains_key(header::UPGRADE)
        && !connection_names(request.headers()).any(|name| name.eq_ignore_ascii_case("upgrade"))
}

pub fn prepare_request(request: Request<Incoming>) -> Result<Request<Incoming>, StatusCode> {
    if declared_body_too_large(request.headers(), MAX_BODY_BYTES) {
        return Err(StatusCode::PAYLOAD_TOO_LARGE);
    }
    let (mut parts, body) = request.into_parts();
    parts.uri = Uri::builder()
        .path_and_query(
            parts
                .uri
                .path_and_query()
                .ok_or(StatusCode::BAD_REQUEST)?
                .clone(),
        )
        .build()
        .map_err(|_| StatusCode::BAD_REQUEST)?;
    parts.version = http::Version::HTTP_11;
    parts.headers = end_to_end_headers(&parts.headers);
    if let Some(host) = parts.headers.remove("x-forwarded-host") {
        let valid_host = host
            .to_str()
            .ok()
            .and_then(|value| value.parse::<http::uri::Authority>().ok())
            .is_some();
        if !valid_host {
            return Err(StatusCode::BAD_REQUEST);
        }
        parts.headers.insert(header::HOST, host);
    }
    parts.headers.remove(header::EXPECT);
    parts
        .headers
        .remove(crate::protocol::HEADER_OPENFLARE_RELAY_AUTH);
    parts
        .headers
        .insert(header::CONNECTION, http::HeaderValue::from_static("close"));
    Ok(Request::from_parts(parts, body))
}

/// Once called, the request may have reached the executor. Callers must not retry.
pub async fn forward_once<S, G>(
    stream: S,
    request: Request<Incoming>,
    budget: Duration,
    guard: G,
) -> Reply
where
    S: AsyncRead + AsyncWrite + Unpin + Send + 'static,
    G: Send + Sync + Unpin + 'static,
{
    let deadline = Instant::now() + budget;
    match timeout_at(deadline, exchange(stream, request, deadline, guard)).await {
        Ok(Ok(reply)) => reply,
        Ok(Err(error)) => {
            tracing::debug!(%error, "compute forwarding failed");
            reject_with_relay_error(StatusCode::BAD_GATEWAY, RELAY_ERR_UPSTREAM_CONNECT)
        }
        Err(_) => reject_with_relay_error(StatusCode::GATEWAY_TIMEOUT, RELAY_ERR_UPSTREAM_CONNECT),
    }
}

async fn exchange<S, G>(
    stream: S,
    request: Request<Incoming>,
    deadline: Instant,
    guard: G,
) -> anyhow::Result<Reply>
where
    S: AsyncRead + AsyncWrite + Unpin + Send + 'static,
    G: Send + Sync + Unpin + 'static,
{
    let (mut sender, connection) = http1::handshake(TokioIo::new(stream)).await?;
    let connection = AbortOnDropHandle::new(tokio::spawn(async move {
        if let Err(error) = connection.await {
            tracing::debug!(%error, "compute connection closed with an error");
        }
    }));
    let request = request.map(|body| Stream::new(body, MAX_BODY_BYTES, deadline, ()));
    let (mut parts, body) = sender.send_request(request).await?.into_parts();
    anyhow::ensure!(
        !parts.status.is_informational(),
        "invalid compute response status"
    );
    parts.headers = end_to_end_headers(&parts.headers);
    for name in [
        DEPLOYMENT_HEADER,
        GRANT_HEADER,
        NODE_HEADER,
        crate::protocol::HEADER_OPENFLARE_TUNNEL_ID,
        crate::protocol::HEADER_OPENFLARE_RELAY_AUTH,
    ] {
        parts.headers.remove(name);
    }
    let body = Stream::new(body, MAX_BODY_BYTES, deadline, (guard, connection));
    Ok(Response::from_parts(parts, body.boxed()))
}

fn end_to_end_headers(headers: &HeaderMap) -> HeaderMap {
    headers
        .iter()
        .filter(|(name, _)| {
            !is_hop_header(name)
                && !connection_names(headers).any(|item| item.eq_ignore_ascii_case(name.as_str()))
        })
        .map(|(name, value)| (name.clone(), value.clone()))
        .collect()
}

fn is_hop_header(name: &HeaderName) -> bool {
    matches!(
        name.as_str(),
        "connection"
            | "keep-alive"
            | "proxy-authenticate"
            | "proxy-authorization"
            | "proxy-connection"
            | "te"
            | "trailer"
            | "transfer-encoding"
            | "upgrade"
    )
}

fn connection_names(headers: &HeaderMap) -> impl Iterator<Item = &str> {
    headers
        .get_all(header::CONNECTION)
        .into_iter()
        .filter_map(|value| value.to_str().ok())
        .flat_map(|value| value.split(',').map(str::trim))
}

pub fn reject(status: StatusCode) -> Reply {
    Response::builder()
        .status(status)
        .header(header::CACHE_CONTROL, "no-store")
        .body(full_body(Bytes::new()))
        .expect("valid static response")
}

pub fn reject_with_relay_error(status: StatusCode, relay_error: &str) -> Reply {
    Response::builder()
        .status(status)
        .header(header::CACHE_CONTROL, "no-store")
        .header(RELAY_ERROR_HEADER, relay_error)
        .body(full_body(Bytes::new()))
        .expect("valid static response")
}

fn full_body(body: Bytes) -> BoxBody<Bytes, BodyError> {
    Full::new(body).map_err(|never| match never {}).boxed()
}
