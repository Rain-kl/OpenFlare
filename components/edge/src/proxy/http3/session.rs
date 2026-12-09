//! Adapt one authenticated HTTP/3 request stream into Pingora's native HTTP
//! session API. Protocol conversion and local TLS proxying are not needed:
//! Pingora owns request policy, upstream selection, caching, and responses.
use async_trait::async_trait;
use bytes::{Buf, Bytes};
use h3::{error::Code, server::RequestStream};
use http::{HeaderMap, Response, StatusCode};
use pingora::{
    protocols::{
        http::{
            custom::{server::Session as CustomSession, CustomMessageWrite},
            HttpTask,
        },
        l4::socket::SocketAddr,
        Digest,
    },
    Result,
};
use pingora_error::{Error, ErrorType};
use pingora_http::{RequestHeader, ResponseHeader};
use std::{io::SeekFrom, sync::Arc, time::Duration};
use tokio::{
    io::{AsyncReadExt, AsyncSeekExt, AsyncWriteExt},
    sync::{Mutex, OwnedSemaphorePermit, Semaphore},
};

// The h3 stream halves remain part of the one Pingora session. Mutexes provide
// Sync; the Pingora lifecycle accesses them through exclusive &mut self.
type SendH3 = RequestStream<h3_quinn::SendStream<Bytes>, Bytes>;
type RecvH3 = RequestStream<h3_quinn::RecvStream, Bytes>;

/// Response DATA can precede request FIN and flow-control-block the origin.
/// Keep only that early portion on disk until request framing is validated.
struct DeferredResponse {
    header: Box<ResponseHeader>,
    file: tokio::fs::File,
    size: usize,
    finish: bool,
    trailers: Option<HeaderMap>,
    _slot: OwnedSemaphorePermit,
}

pub(super) struct H3Session {
    header: RequestHeader,
    send: Mutex<SendH3>,
    recv: Mutex<RecvH3>,
    remote: SocketAddr,
    local: SocketAddr,
    digest: Digest,
    response: Option<Box<ResponseHeader>>,
    deferred: Option<DeferredResponse>,
    spool_slots: Arc<Semaphore>,
    buffered: Option<Bytes>,
    read_timeout: Option<Duration>,
    write_timeout: Option<Duration>,
    drain_timeout: Option<Duration>,
    body_read: usize,
    body_sent: usize,
    content_length: Option<usize>,
    request_done: bool,
    response_done: bool,
}

impl H3Session {
    pub(super) fn new(
        request: http::Request<()>,
        send: SendH3,
        recv: RecvH3,
        remote: std::net::SocketAddr,
        local: std::net::SocketAddr,
        content_length: Option<usize>,
        buffered: Option<Bytes>,
        spool_slots: Arc<Semaphore>,
    ) -> Result<Self> {
        let target = request
            .uri()
            .path_and_query()
            .map_or("/", |part| part.as_str());
        let mut header =
            RequestHeader::build_no_case(request.method().clone(), target.as_bytes(), None)?;
        header.set_uri(request.uri().clone());
        header.set_version(http::Version::HTTP_3);
        for (name, value) in request.headers() {
            header.append_header(name.clone(), value.clone())?;
        }
        // Unlike the previous localhost H2 relay, the underlying QUIC TLS
        // handshake itself supplies the HTTPS security context.
        let digest = Digest {
            ssl_digest: Some(Arc::new(pingora::protocols::tls::digest::SslDigest::new(
                "unknown",
                "TLSv1.3",
                None,
                None,
                Vec::new(),
            ))),
            ..Digest::default()
        };
        Ok(Self {
            header,
            send: Mutex::new(send),
            recv: Mutex::new(recv),
            remote: remote.into(),
            local: local.into(),
            digest,
            response: None,
            deferred: None,
            spool_slots,
            request_done: buffered.is_some(),
            buffered,
            read_timeout: Some(Duration::from_secs(30)),
            write_timeout: Some(Duration::from_secs(60)),
            drain_timeout: Some(Duration::from_secs(30)),
            body_read: 0,
            body_sent: 0,
            content_length,
            response_done: false,
        })
    }

    fn read_error(message: &'static str) -> pingora_error::BError {
        Error::explain(ErrorType::ReadError, message).into_down()
    }
    fn client_error(status: u16, message: &'static str) -> pingora_error::BError {
        Error::explain(ErrorType::HTTPStatus(status), message).into_down()
    }

    fn write_error(message: &'static str) -> pingora_error::BError {
        Error::explain(ErrorType::WriteError, message).into_down()
    }

    async fn emit_header(&mut self, header: &ResponseHeader) -> Result<()> {
        let mut response = Response::builder().status(header.status);
        for (name, value) in header.headers.iter() {
            if !super::hop_by_hop(name) {
                response = response.header(name, value);
            }
        }
        self.send
            .get_mut()
            .send_response(
                response
                    .body(())
                    .map_err(|_| Self::write_error("invalid HTTP/3 response headers"))?,
            )
            .await
            .map_err(|_| Self::write_error("HTTP/3 response HEADERS failed"))
    }

    /// Invalid trailers and exhausted spool resources must never turn a
    /// success response already written by the origin into HTTP 200 on QUIC.
    async fn reject_pending(&mut self, status: StatusCode) -> Result<()> {
        self.deferred = None;
        if self.response_done {
            return Ok(());
        }
        self.send
            .get_mut()
            .send_response(
                Response::builder()
                    .status(status)
                    .body(())
                    .map_err(|_| Self::write_error("HTTP/3 status construction failed"))?,
            )
            .await
            .map_err(|_| Self::write_error("HTTP/3 rejection HEADERS failed"))?;
        self.send
            .get_mut()
            .finish()
            .await
            .map_err(|_| Self::write_error("HTTP/3 rejection FIN failed"))?;
        self.response_done = true;
        Ok(())
    }

    async fn flush_deferred(&mut self) -> Result<()> {
        let Some(mut pending) = self.deferred.take() else {
            return Ok(());
        };
        self.emit_header(&pending.header).await?;
        self.response = Some(pending.header);
        pending
            .file
            .flush()
            .await
            .map_err(|_| Self::write_error("HTTP/3 staged response flush failed"))?;
        pending
            .file
            .seek(SeekFrom::Start(0))
            .await
            .map_err(|_| Self::write_error("HTTP/3 staged response seek failed"))?;
        let mut buf = vec![0u8; 64 * 1024];
        loop {
            let n = pending
                .file
                .read(&mut buf)
                .await
                .map_err(|_| Self::write_error("HTTP/3 staged response read failed"))?;
            if n == 0 {
                break;
            }
            self.send
                .get_mut()
                .send_data(Bytes::copy_from_slice(&buf[..n]))
                .await
                .map_err(|_| Self::write_error("HTTP/3 staged response DATA failed"))?;
        }
        if let Some(trailers) = pending.trailers {
            self.send
                .get_mut()
                .send_trailers(trailers)
                .await
                .map_err(|_| Self::write_error("HTTP/3 staged response trailers failed"))?;
        }
        if pending.finish {
            self.send
                .get_mut()
                .finish()
                .await
                .map_err(|_| Self::write_error("HTTP/3 staged response FIN failed"))?;
            self.response_done = true;
            tracing::debug!("HTTP/3 response stream finished");
        }
        Ok(())
    }
}

#[async_trait]
impl CustomSession for H3Session {
    fn req_header(&self) -> &RequestHeader {
        &self.header
    }
    fn req_header_mut(&mut self) -> &mut RequestHeader {
        &mut self.header
    }

    async fn read_body_bytes(&mut self) -> Result<Option<Bytes>> {
        // Eagerly validated bodies are staged before entering Pingora; they
        // must still be delivered once to its WAF and upstream body reader.
        if let Some(buffered) = self.buffered.take() {
            self.body_read = buffered.len();
            return Ok((!buffered.is_empty()).then_some(buffered));
        }
        if self.request_done {
            return Ok(None);
        }
        let recv = self.recv.get_mut();
        let future = recv.recv_data();
        let data = if let Some(wait) = self.read_timeout {
            tokio::time::timeout(wait, future)
                .await
                .map_err(|_| Self::read_error("HTTP/3 request body timed out"))?
        } else {
            future.await
        };
        match data.map_err(|_| Self::read_error("HTTP/3 request DATA framing failed"))? {
            Some(mut data) => {
                let size = data.remaining();
                self.body_read = self
                    .body_read
                    .checked_add(size)
                    .filter(|&bytes| bytes <= super::MAX_REQUEST_BODY)
                    .ok_or_else(|| Self::client_error(413, "HTTP/3 request body exceeds limit"))?;
                if self
                    .content_length
                    .is_some_and(|expected| self.body_read > expected)
                {
                    return Err(Self::client_error(400, "HTTP/3 Content-Length mismatch"));
                }
                Ok(Some(data.copy_to_bytes(size)))
            }
            None => {
                let trailers_future = recv.recv_trailers();
                let trailers = if let Some(wait) = self.read_timeout {
                    tokio::time::timeout(wait, trailers_future)
                        .await
                        .map_err(|_| Self::read_error("HTTP/3 request trailers timed out"))?
                } else {
                    trailers_future.await
                }
                .map_err(|_| Self::client_error(400, "HTTP/3 trailers malformed"))?;
                if trailers.is_some() {
                    if self.deferred.is_some() {
                        self.reject_pending(StatusCode::BAD_REQUEST).await?;
                    }
                    return Err(Self::client_error(
                        400,
                        "unsupported HTTP/3 request trailers",
                    ));
                }
                if self
                    .content_length
                    .is_some_and(|expected| self.body_read != expected)
                {
                    if self.deferred.is_some() {
                        self.reject_pending(StatusCode::BAD_REQUEST).await?;
                    }
                    return Err(Self::client_error(400, "HTTP/3 Content-Length mismatch"));
                }
                self.request_done = true;
                tracing::debug!(
                    body_bytes = self.body_read,
                    "HTTP/3 request FIN and trailers validated"
                );
                self.flush_deferred().await?;
                Ok(None)
            }
        }
    }

    async fn drain_request_body(&mut self) -> Result<()> {
        while self.read_body_bytes().await?.is_some() {}
        Ok(())
    }

    async fn write_response_header(
        &mut self,
        header: Box<ResponseHeader>,
        end: bool,
    ) -> Result<()> {
        if self.response_done || self.deferred.is_some() {
            return Err(Self::write_error("HTTP/3 response already started"));
        }
        if !self.request_done && (header.status.is_success() || header.status.is_redirection()) {
            // Validated request DATA/trailers are a prerequisite for committing
            // success HEADERS. Concurrent DATA consumption must not be blocked
            // by the origin's own H2 response receive window.
            let slot = match self.spool_slots.clone().try_acquire_owned() {
                Ok(slot) => slot,
                Err(_) => {
                    self.reject_pending(StatusCode::SERVICE_UNAVAILABLE).await?;
                    return Err(Self::client_error(503, "HTTP/3 early response spool busy"));
                }
            };
            let file = match tempfile::tempfile() {
                Ok(file) => tokio::fs::File::from_std(file),
                Err(_) => {
                    self.reject_pending(StatusCode::SERVICE_UNAVAILABLE).await?;
                    return Err(Self::client_error(
                        503,
                        "HTTP/3 early response spool unavailable",
                    ));
                }
            };
            self.deferred = Some(DeferredResponse {
                header,
                file,
                size: 0,
                finish: end,
                trailers: None,
                _slot: slot,
            });
            tracing::debug!("HTTP/3 Custom Session staged early response HEADERS");
            if end {
                self.finish().await?;
            }
        } else {
            self.emit_header(&header).await?;
            self.response = Some(header);
            if end {
                self.finish().await?;
            }
        }
        Ok(())
    }

    async fn write_response_header_ref(
        &mut self,
        header: &ResponseHeader,
        end: bool,
    ) -> Result<()> {
        self.write_response_header(Box::new(header.clone()), end)
            .await
    }

    async fn write_body(&mut self, data: Bytes, end: bool) -> Result<()> {
        if self.response_done {
            return Err(Self::write_error("HTTP/3 response already completed"));
        }
        self.body_sent += data.len();
        if let Some(pending) = self.deferred.as_mut() {
            if pending.size.saturating_add(data.len()) > super::EARLY_RESPONSE_SPOOL_LIMIT {
                self.reject_pending(StatusCode::SERVICE_UNAVAILABLE).await?;
                return Err(Self::client_error(
                    503,
                    "HTTP/3 early response exceeded staging cap",
                ));
            }
            if !data.is_empty() {
                pending
                    .file
                    .write_all(&data)
                    .await
                    .map_err(|_| Self::write_error("HTTP/3 early response file write failed"))?;
                pending.size += data.len();
            }
            if end {
                self.finish().await?;
            }
        } else {
            if !data.is_empty() {
                self.send
                    .get_mut()
                    .send_data(data)
                    .await
                    .map_err(|_| Self::write_error("HTTP/3 response DATA failed"))?;
            }
            if end {
                self.finish().await?;
            }
        }
        Ok(())
    }

    async fn write_trailers(&mut self, trailers: HeaderMap) -> Result<()> {
        if let Some(pending) = self.deferred.as_mut() {
            pending.trailers = Some(trailers);
            return self.finish().await;
        }
        self.send
            .get_mut()
            .send_trailers(trailers)
            .await
            .map_err(|_| Self::write_error("HTTP/3 response trailers failed"))?;
        self.finish().await
    }

    async fn response_duplex_vec(&mut self, tasks: Vec<HttpTask>) -> Result<bool> {
        let mut done = false;
        for task in tasks {
            done = match task {
                HttpTask::Header(header, end) => {
                    self.write_response_header(header, end).await?;
                    end
                }
                HttpTask::Body(data, end) | HttpTask::UpgradedBody(data, end) => {
                    self.write_body(data.unwrap_or_default(), end).await?;
                    end
                }
                HttpTask::Trailer(trailers) => {
                    if let Some(trailers) = trailers {
                        self.write_trailers(*trailers).await?;
                    } else {
                        self.finish().await?;
                    }
                    true
                }
                HttpTask::Done => {
                    self.finish().await?;
                    true
                }
                HttpTask::Failed(error) => return Err(error),
            };
        }
        Ok(done)
    }

    fn set_read_timeout(&mut self, timeout: Option<Duration>) {
        self.read_timeout = timeout;
    }
    fn get_read_timeout(&self) -> Option<Duration> {
        self.read_timeout
    }
    fn set_write_timeout(&mut self, timeout: Option<Duration>) {
        self.write_timeout = timeout;
    }
    fn get_write_timeout(&self) -> Option<Duration> {
        self.write_timeout
    }
    fn set_total_drain_timeout(&mut self, timeout: Option<Duration>) {
        self.drain_timeout = timeout;
    }
    fn get_total_drain_timeout(&self) -> Option<Duration> {
        self.drain_timeout
    }
    fn request_summary(&self) -> String {
        format!("{} {} HTTP/3", self.header.method, self.header.uri)
    }
    fn response_written(&self) -> Option<&ResponseHeader> {
        self.response.as_deref()
    }

    async fn shutdown(&mut self, _code: u32, _ctx: &str) {
        if !self.response_done {
            self.send.get_mut().stop_stream(Code::H3_REQUEST_CANCELLED);
        }
        self.recv.get_mut().stop_sending(Code::H3_REQUEST_CANCELLED);
    }

    async fn abandon(&mut self, ctx: &str) {
        self.shutdown(0, ctx).await;
    }
    fn is_body_done(&mut self) -> bool {
        self.request_done && self.buffered.is_none()
    }
    async fn finish(&mut self) -> Result<()> {
        if self.deferred.is_some() {
            if let Some(pending) = self.deferred.as_mut() {
                pending.finish = true;
            }
            // Do not steal incoming DATA here. Pingora's normal duplex body
            // pump must continue forwarding it to the origin, even after an
            // early upstream response has completed. Its next read sees FIN,
            // validates trailers and flushes the deferred response.
            if self.request_done {
                self.flush_deferred().await?;
            }
            return Ok(());
        }
        if !self.response_done && self.response.is_some() {
            self.send
                .get_mut()
                .finish()
                .await
                .map_err(|_| Self::write_error("HTTP/3 response FIN failed"))?;
            self.response_done = true;
            tracing::debug!("HTTP/3 response stream finished");
        }
        Ok(())
    }
    fn is_body_empty(&mut self) -> bool {
        (self.request_done && self.buffered.as_ref().is_none_or(Bytes::is_empty))
            || self.content_length == Some(0)
    }
    async fn read_body_or_idle(&mut self, no_body_expected: bool) -> Result<Option<Bytes>> {
        if no_body_expected || (self.request_done && self.buffered.is_none()) {
            std::future::pending().await
        } else {
            self.read_body_bytes().await
        }
    }
    fn body_bytes_sent(&self) -> usize {
        self.body_sent
    }
    fn body_bytes_read(&self) -> usize {
        self.body_read
    }
    fn digest(&self) -> Option<&Digest> {
        Some(&self.digest)
    }
    fn digest_mut(&mut self) -> Option<&mut Digest> {
        Some(&mut self.digest)
    }
    fn client_addr(&self) -> Option<&SocketAddr> {
        Some(&self.remote)
    }
    fn server_addr(&self) -> Option<&SocketAddr> {
        Some(&self.local)
    }
    fn pseudo_raw_h1_request_header(&self) -> Bytes {
        Bytes::from(format!(
            "{} {} HTTP/3.0\r\n\r\n",
            self.header.method, self.header.uri
        ))
    }
    fn enable_retry_buffering(&mut self) {}
    fn retry_buffer_truncated(&self) -> bool {
        true
    }
    fn get_retry_buffer(&self) -> Option<Bytes> {
        None
    }
    async fn finish_custom(&mut self) -> Result<()> {
        Ok(())
    }
    fn take_custom_message_reader(
        &mut self,
    ) -> Option<Box<dyn futures_util::Stream<Item = Result<Bytes>> + Unpin + Send + Sync + 'static>>
    {
        None
    }
    fn restore_custom_message_reader(
        &mut self,
        _reader: Box<
            dyn futures_util::Stream<Item = Result<Bytes>> + Unpin + Send + Sync + 'static,
        >,
    ) -> Result<()> {
        Err(Self::read_error("HTTP/3 custom messages are unsupported"))
    }
    fn take_custom_message_writer(&mut self) -> Option<Box<dyn CustomMessageWrite>> {
        None
    }
    fn restore_custom_message_writer(
        &mut self,
        _writer: Box<dyn CustomMessageWrite>,
    ) -> Result<()> {
        Err(Self::write_error("HTTP/3 custom messages are unsupported"))
    }
}
