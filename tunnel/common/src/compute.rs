use bytes::Bytes;
use http::{header, HeaderMap, HeaderName, Method, Request, Response, StatusCode, Uri};
use http_body_util::{combinators::BoxBody, BodyExt, Full, LengthLimitError, Limited};
use hyper::{body::Incoming, client::conn::http1};
use hyper_util::rt::TokioIo;
use std::time::Duration;
use tokio::io::{AsyncRead, AsyncWrite};
use tokio::sync::OwnedSemaphorePermit;

pub use openflare_compute_call::{
    has_call_headers, is_probe, Verifier, CAPABILITY, DEPLOYMENT_HEADER, GRANT_HEADER, PROBE_PATH,
    PROBE_REPLY_HEADER, SERVICE_TYPE,
};

pub const MAX_BUFFERED_CALLS: usize = 8;
pub const MAX_BUFFERED_PROBES: usize = 2;
pub const CONNECT_TIMEOUT: Duration = Duration::from_millis(300);
pub const CONNECTOR_TIMEOUT: Duration = Duration::from_secs(4);
pub const RELAY_TIMEOUT: Duration = Duration::from_secs(5);
const INPUT_TIMEOUT: Duration = Duration::from_secs(2);
const MAX_BODY_BYTES: usize = openflare_compute_call::MAX_BODY_BYTES;

type Reply = Response<BoxBody<Bytes, hyper::Error>>;

pub fn accepts(request: &Request<Incoming>) -> bool {
    request.method() != Method::CONNECT
        && request.uri().path().starts_with('/')
        && !request.headers().contains_key(header::UPGRADE)
        && !connection_names(request.headers()).any(|name| name.eq_ignore_ascii_case("upgrade"))
}

pub async fn read_request(request: Request<Incoming>) -> Result<Request<Full<Bytes>>, StatusCode> {
    let (mut parts, body) = request.into_parts();
    let bytes =
        match tokio::time::timeout(INPUT_TIMEOUT, Limited::new(body, MAX_BODY_BYTES).collect())
            .await
        {
            Ok(Ok(body)) => body.to_bytes(),
            Ok(Err(error)) if error.is::<LengthLimitError>() => {
                return Err(StatusCode::PAYLOAD_TOO_LARGE)
            }
            Ok(Err(error)) => {
                tracing::debug!(%error, "invalid compute request body");
                return Err(StatusCode::BAD_REQUEST);
            }
            Err(_) => return Err(StatusCode::REQUEST_TIMEOUT),
        };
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
    parts.headers.remove(header::CONTENT_LENGTH);
    parts.headers.remove(header::EXPECT);
    parts
        .headers
        .remove(crate::protocol::HEADER_OPENFLARE_RELAY_AUTH);
    parts
        .headers
        .insert(header::CONNECTION, http::HeaderValue::from_static("close"));
    Ok(Request::from_parts(parts, Full::new(bytes)))
}

/// Once called, the request may have reached the executor. Callers must not retry.
pub async fn forward_once<S>(
    stream: S,
    request: Request<Full<Bytes>>,
    deadline: Duration,
    permit: OwnedSemaphorePermit,
) -> Reply
where
    S: AsyncRead + AsyncWrite + Unpin,
{
    match tokio::time::timeout(deadline, exchange(stream, request, permit)).await {
        Ok(Ok(reply)) => reply,
        Ok(Err(error)) => {
            tracing::debug!(%error, "compute forwarding failed");
            reject(StatusCode::BAD_GATEWAY)
        }
        Err(_) => reject(StatusCode::GATEWAY_TIMEOUT),
    }
}

async fn exchange<S>(
    stream: S,
    request: Request<Full<Bytes>>,
    permit: OwnedSemaphorePermit,
) -> anyhow::Result<Reply>
where
    S: AsyncRead + AsyncWrite + Unpin,
{
    let (mut sender, connection) = http1::handshake(TokioIo::new(stream)).await?;
    let response = async {
        let (mut parts, body) = sender.send_request(request).await?.into_parts();
        anyhow::ensure!(
            !parts.status.is_informational(),
            "invalid compute response status"
        );
        parts.headers = end_to_end_headers(&parts.headers);
        for name in [
            DEPLOYMENT_HEADER,
            GRANT_HEADER,
            crate::protocol::HEADER_OPENFLARE_TUNNEL_ID,
            crate::protocol::HEADER_OPENFLARE_RELAY_AUTH,
        ] {
            parts.headers.remove(name);
        }
        let bytes = Limited::new(body, MAX_BODY_BYTES)
            .collect()
            .await
            .map_err(|error| anyhow::anyhow!(error))?
            .to_bytes();
        let bytes = Bytes::from_owner(BufferedReply {
            bytes,
            _permit: permit,
        });
        Ok(Response::from_parts(parts, full_body(bytes)))
    };
    tokio::pin!(response);
    tokio::select! {
        result = &mut response => result,
        result = connection => {
            result?;
            response.await
        }
    }
}

struct BufferedReply {
    bytes: Bytes,
    _permit: OwnedSemaphorePermit,
}

impl AsRef<[u8]> for BufferedReply {
    fn as_ref(&self) -> &[u8] {
        &self.bytes
    }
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

fn full_body(body: Bytes) -> BoxBody<Bytes, hyper::Error> {
    Full::new(body).map_err(|never| match never {}).boxed()
}
