//! Adapt one authenticated HTTP/3 request stream into Pingora's native HTTP
//! session API. Protocol conversion and local TLS proxying are not needed:
//! Pingora owns request policy, upstream selection, caching, and responses.
use async_trait::async_trait;
use bytes::{Buf, Bytes};
use h3::{
    error::{Code, StreamError},
    server::RequestStream,
};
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
use std::{
    future::Future,
    io::SeekFrom,
    sync::{Arc, Mutex as StdMutex},
    time::Duration,
};
use tokio::{
    io::{AsyncReadExt, AsyncSeekExt, AsyncWriteExt},
    sync::{watch, Mutex, OwnedSemaphorePermit, Semaphore},
};

// The H3 receive stream belongs to Pingora; the deferred response flush
// owns its task and shares only the QUIC sender to survive a canceled read.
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

struct DeferredWriteResult {
    header: Box<ResponseHeader>,
    finished: bool,
}

/// Owned by the request task, not by Pingora's Custom Session. The guard
/// cancels a detached writer if the enclosing H3 request is abandoned.
pub(super) struct DeferredWriteGuard(Arc<StdMutex<Option<tokio::task::AbortHandle>>>);

impl Drop for DeferredWriteGuard {
    fn drop(&mut self) {
        if let Ok(mut abort) = self.0.lock() {
            if let Some(handle) = abort.take() {
                handle.abort();
            }
        }
    }
}

pub(super) struct H3Session {
    header: RequestHeader,
    send: Arc<Mutex<SendH3>>,
    recv: Mutex<RecvH3>,
    remote: SocketAddr,
    local: SocketAddr,
    digest: Digest,
    response: Option<Box<ResponseHeader>>,
    deferred: Option<DeferredResponse>,
    flush_task: Option<tokio::task::JoinHandle<Result<DeferredWriteResult>>>,
    flush_progress: watch::Sender<Option<bool>>,
    flush_abort: Arc<StdMutex<Option<tokio::task::AbortHandle>>>,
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
        streams: (SendH3, RecvH3),
        remote: std::net::SocketAddr,
        local: std::net::SocketAddr,
        content_length: Option<usize>,
        buffered: Option<Bytes>,
        spool_slots: Arc<Semaphore>,
    ) -> Self {
        // Keep the validated H3 URI and header map; transport extensions stay here.
        let (mut parts, ()) = request.into_parts();
        parts.extensions.clear();
        let header = RequestHeader::from(parts);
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
        let (flush_progress, _) = watch::channel(None);
        Self {
            header,
            send: Arc::new(Mutex::new(streams.0)),
            recv: Mutex::new(streams.1),
            remote: remote.into(),
            local: local.into(),
            digest,
            response: None,
            deferred: None,
            flush_task: None,
            flush_progress,
            flush_abort: Arc::new(StdMutex::new(None)),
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
        }
    }

    pub(super) fn deferred_flush_guard(&self) -> DeferredWriteGuard {
        DeferredWriteGuard(Arc::clone(&self.flush_abort))
    }

    pub(super) fn deferred_flush_progress(&self) -> watch::Receiver<Option<bool>> {
        self.flush_progress.subscribe()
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

    async fn send_with_timeout<T>(
        timeout: Option<Duration>,
        operation: impl Future<Output = std::result::Result<T, StreamError>>,
        message: &'static str,
    ) -> Result<T> {
        let result = match timeout {
            Some(duration) => tokio::time::timeout(duration, operation)
                .await
                .map_err(|_| Self::write_error("HTTP/3 response write timed out"))?,
            None => operation.await,
        };
        result.map_err(|_| Self::write_error(message))
    }

    async fn finish_response_only(&mut self) -> Result<()> {
        if self.deferred.is_some() {
            if let Some(pending) = self.deferred.as_mut() {
                pending.finish = true;
            }
            // Do not steal incoming DATA here. Pingora's normal duplex body
            // pump must continue forwarding it to the origin, even after an
            // early upstream response has completed. Its next read sees FIN,
            // validates trailers and flushes the deferred response.
            if self.request_done {
                self.schedule_deferred_flush();
                self.wait_deferred_flush().await?;
            }
            return Ok(());
        }
        self.wait_deferred_flush().await?;
        if !self.response_done && self.response.is_some() {
            Self::send_with_timeout(
                self.write_timeout,
                self.send.lock().await.finish(),
                "HTTP/3 response FIN failed",
            )
            .await?;
            self.response_done = true;
            tracing::debug!("HTTP/3 response stream finished");
        }
        Ok(())
    }

    fn encode_header(header: &ResponseHeader) -> Result<Response<()>> {
        let invalid = |_| Self::write_error("invalid HTTP/3 response headers");
        let mut response = Response::new(());
        *response.status_mut() = header.status;
        let fields = response.headers_mut();
        // The first insert already gives http 1.5's HeaderMap six key slots.
        // Only larger responses can save a resize by counting forwarded keys.
        if header.headers.keys_len() > 6 {
            let keys = header
                .headers
                .keys()
                .filter(|name| !super::hop_by_hop(name))
                .count();
            fields.try_reserve(keys).map_err(invalid)?;
        }
        for (name, value) in &header.headers {
            if !super::hop_by_hop(name) {
                fields.try_append(name, value.clone()).map_err(invalid)?;
            }
        }
        Ok(response)
    }

    async fn emit_header(&mut self, header: &ResponseHeader) -> Result<()> {
        Self::send_with_timeout(
            self.write_timeout,
            self.send
                .lock()
                .await
                .send_response(Self::encode_header(header)?),
            "HTTP/3 response HEADERS failed",
        )
        .await
    }

    /// Invalid trailers and exhausted spool resources must never turn a
    /// success response already written by the origin into HTTP 200 on QUIC.
    async fn reject_pending(&mut self, status: StatusCode) -> Result<()> {
        self.deferred = None;
        if self.response_done {
            return Ok(());
        }
        Self::send_with_timeout(
            self.write_timeout,
            self.send.lock().await.send_response(
                Response::builder()
                    .status(status)
                    .body(())
                    .map_err(|_| Self::write_error("HTTP/3 status construction failed"))?,
            ),
            "HTTP/3 rejection HEADERS failed",
        )
        .await?;
        self.response = Some(Box::new(ResponseHeader::build(status, Some(0))?));
        Self::send_with_timeout(
            self.write_timeout,
            self.send.lock().await.finish(),
            "HTTP/3 rejection FIN failed",
        )
        .await?;
        self.response_done = true;
        Ok(())
    }

    async fn fail_body(
        &mut self,
        status: StatusCode,
        error: pingora_error::BError,
    ) -> Result<Option<Bytes>> {
        // Pingora cannot send an error response after it has already asked
        // this Custom Session to stage successful origin HEADERS. Resolve
        // the staged response here, before returning the body framing error.
        if self.deferred.is_some() {
            self.reject_pending(status).await?;
        }
        Err(error)
    }

    async fn fail_malformed_body(&mut self, message: &'static str) -> Result<Option<Bytes>> {
        // RFC 9114 §4.1.2 requires H3_MESSAGE_ERROR for malformed HTTP message
        // framing. Never commit a deferred successful response in that case.
        self.deferred = None;
        self.recv.get_mut().stop_sending(Code::H3_MESSAGE_ERROR);
        self.send.lock().await.stop_stream(Code::H3_MESSAGE_ERROR);
        self.response_done = true;
        Err(Self::client_error(400, message))
    }

    fn schedule_deferred_flush(&mut self) {
        let Some(pending) = self.deferred.take() else {
            return;
        };
        // Pingora's duplex select! may cancel read_body_bytes() the moment an
        // upstream body task becomes ready. Never perform file I/O or QUIC
        // writes in that cancelable read future after taking the response.
        self.response = Some(pending.header.clone());
        self.flush_progress.send_replace(Some(false));
        let progress = self.flush_progress.clone();
        let send = Arc::clone(&self.send);
        let timeout = self.write_timeout;
        let task = tokio::spawn(async move {
            let result = Self::write_deferred(send, pending, timeout).await;
            if let Err(error) = &result {
                tracing::warn!(%error, "HTTP/3 deferred response flush failed");
            }
            progress.send_replace(Some(true));
            result
        });
        *self.flush_abort.lock().expect("HTTP/3 writer guard lock") = Some(task.abort_handle());
        self.flush_task = Some(task);
    }

    async fn wait_deferred_flush(&mut self) -> Result<()> {
        if let Some(task) = self.flush_task.as_mut() {
            // Tokio JoinHandle is cancel-safe: if Pingora selects an upstream
            // event first, the owned writer continues instead of being dropped.
            let result = task
                .await
                .map_err(|_| Self::write_error("HTTP/3 deferred writer task failed"))?;
            self.flush_task = None;
            let result = result?;
            self.response = Some(result.header);
            self.response_done = result.finished;
        }
        Ok(())
    }

    async fn write_deferred(
        send: Arc<Mutex<SendH3>>,
        mut pending: DeferredResponse,
        timeout: Option<Duration>,
    ) -> Result<DeferredWriteResult> {
        let mut writer = send.lock().await;
        // Validate the staged file before committing successful HEADERS;
        // failure must not look like a completed 200 response.
        if pending.file.flush().await.is_err()
            || pending.file.seek(SeekFrom::Start(0)).await.is_err()
        {
            let status = StatusCode::SERVICE_UNAVAILABLE;
            Self::send_with_timeout(
                timeout,
                writer.send_response(
                    Response::builder()
                        .status(status)
                        .body(())
                        .map_err(|_| Self::write_error("HTTP/3 rejection status invalid"))?,
                ),
                "HTTP/3 rejection HEADERS failed",
            )
            .await?;
            Self::send_with_timeout(timeout, writer.finish(), "HTTP/3 rejection FIN failed")
                .await?;
            return Ok(DeferredWriteResult {
                header: Box::new(ResponseHeader::build(status, Some(0))?),
                finished: true,
            });
        }
        let response = Self::encode_header(&pending.header)?;
        Self::send_with_timeout(
            timeout,
            writer.send_response(response),
            "HTTP/3 response HEADERS failed",
        )
        .await?;
        let mut buf = vec![0u8; 64 * 1024];
        loop {
            let n = match pending.file.read(&mut buf).await {
                Ok(n) => n,
                Err(_) => {
                    writer.stop_stream(Code::H3_INTERNAL_ERROR);
                    return Err(Self::write_error("HTTP/3 staged response read failed"));
                }
            };
            if n == 0 {
                break;
            }
            Self::send_with_timeout(
                timeout,
                writer.send_data(Bytes::copy_from_slice(&buf[..n])),
                "HTTP/3 staged response DATA failed",
            )
            .await?;
        }
        if let Some(trailers) = pending.trailers {
            Self::send_with_timeout(
                timeout,
                writer.send_trailers(trailers),
                "HTTP/3 staged response trailers failed",
            )
            .await?;
        }
        if pending.finish {
            Self::send_with_timeout(
                timeout,
                writer.finish(),
                "HTTP/3 staged response FIN failed",
            )
            .await?;
            tracing::debug!("HTTP/3 deferred response stream finished");
        }
        Ok(DeferredWriteResult {
            header: pending.header,
            finished: pending.finish,
        })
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
        if let Some(mut buffered) = self.buffered.take() {
            // Preserve the WAF prebuffer budget by handing Pingora small
            // chunks rather than one large eagerly staged body.
            let count = buffered.len().min(super::STAGING_UNIT);
            let chunk = buffered.split_to(count);
            if !buffered.is_empty() {
                self.buffered = Some(buffered);
            }
            self.body_read += chunk.len();
            return Ok((!chunk.is_empty()).then_some(chunk));
        }
        if self.request_done {
            return Ok(None);
        }
        let data = match self.read_timeout {
            Some(duration) => {
                match tokio::time::timeout(duration, self.recv.get_mut().recv_data()).await {
                    Ok(Ok(data)) => data,
                    Ok(Err(StreamError::StreamError {
                        code: Code::H3_MESSAGE_ERROR,
                        ..
                    })) => {
                        return self
                            .fail_malformed_body("HTTP/3 request DATA framing failed")
                            .await
                    }
                    Ok(Err(_)) => {
                        return self
                            .fail_body(
                                StatusCode::BAD_REQUEST,
                                Self::read_error("HTTP/3 request DATA framing failed"),
                            )
                            .await;
                    }
                    Err(_) => {
                        return self
                            .fail_body(
                                StatusCode::REQUEST_TIMEOUT,
                                Self::read_error("HTTP/3 request body timed out"),
                            )
                            .await;
                    }
                }
            }
            None => match self.recv.get_mut().recv_data().await {
                Ok(data) => data,
                Err(StreamError::StreamError {
                    code: Code::H3_MESSAGE_ERROR,
                    ..
                }) => {
                    return self
                        .fail_malformed_body("HTTP/3 request DATA framing failed")
                        .await
                }
                Err(_) => {
                    return self
                        .fail_body(
                            StatusCode::BAD_REQUEST,
                            Self::read_error("HTTP/3 request DATA framing failed"),
                        )
                        .await;
                }
            },
        };
        match data {
            Some(mut data) => {
                let size = data.remaining();
                let Some(total) = self
                    .body_read
                    .checked_add(size)
                    .filter(|&bytes| bytes <= super::MAX_REQUEST_BODY)
                else {
                    return self
                        .fail_body(
                            StatusCode::PAYLOAD_TOO_LARGE,
                            Self::client_error(413, "HTTP/3 request body exceeds limit"),
                        )
                        .await;
                };
                if self.content_length.is_some_and(|expected| total > expected) {
                    return self
                        .fail_malformed_body("HTTP/3 Content-Length mismatch")
                        .await;
                }
                self.body_read = total;
                Ok(Some(data.copy_to_bytes(size)))
            }
            None => {
                let trailers = match self.read_timeout {
                    Some(duration) => {
                        match tokio::time::timeout(duration, self.recv.get_mut().recv_trailers())
                            .await
                        {
                            Ok(result) => result,
                            Err(_) => {
                                return self
                                    .fail_body(
                                        StatusCode::REQUEST_TIMEOUT,
                                        Self::read_error("HTTP/3 request trailers timed out"),
                                    )
                                    .await;
                            }
                        }
                    }
                    None => self.recv.get_mut().recv_trailers().await,
                };
                let trailers = match trailers {
                    Ok(trailers) => trailers,
                    Err(StreamError::StreamError {
                        code: Code::H3_MESSAGE_ERROR,
                        ..
                    }) => return self.fail_malformed_body("HTTP/3 trailers malformed").await,
                    Err(_) => {
                        return self
                            .fail_body(
                                StatusCode::BAD_REQUEST,
                                Self::client_error(400, "HTTP/3 trailers malformed"),
                            )
                            .await;
                    }
                };
                if let Some(trailers) = trailers {
                    // Pingora's CustomSession has no request-trailer sink.
                    // Valid trailers are discarded at the intermediary boundary;
                    // h3 has already enforced their protocol framing.
                    tracing::debug!(fields = trailers.len(), "HTTP/3 request trailers discarded");
                }
                if self
                    .content_length
                    .is_some_and(|expected| self.body_read != expected)
                {
                    return self
                        .fail_malformed_body("HTTP/3 Content-Length mismatch")
                        .await;
                }
                self.request_done = true;
                tracing::debug!(
                    body_bytes = self.body_read,
                    "HTTP/3 request FIN and trailers validated"
                );
                self.schedule_deferred_flush();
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
        self.wait_deferred_flush().await?;
        if self.response_done || self.deferred.is_some() {
            return Err(Self::write_error("HTTP/3 response already started"));
        }
        if !self.request_done
            && self.content_length.is_some()
            && (header.status.is_success() || header.status.is_redirection())
        {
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
                self.finish_response_only().await?;
            }
        } else {
            self.emit_header(&header).await?;
            // 1xx does not count as a final response; a later origin failure
            // must still be able to produce an HTTP 502.
            if !header.status.is_informational() || header.status == StatusCode::SWITCHING_PROTOCOLS
            {
                self.response = Some(header);
            }
            if end {
                self.finish_response_only().await?;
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
        self.wait_deferred_flush().await?;
        if self.response_done {
            return Err(Self::write_error("HTTP/3 response already completed"));
        }
        if self.response.is_none() && self.deferred.is_none() {
            return Err(Self::write_error("HTTP/3 response DATA before HEADERS"));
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
                if pending.file.write_all(&data).await.is_err() {
                    self.reject_pending(StatusCode::SERVICE_UNAVAILABLE).await?;
                    return Err(Self::write_error("HTTP/3 early response file write failed"));
                }
                pending.size += data.len();
            }
            if end {
                self.finish_response_only().await?;
            }
        } else {
            if !data.is_empty() {
                Self::send_with_timeout(
                    self.write_timeout,
                    self.send.lock().await.send_data(data),
                    "HTTP/3 response DATA failed",
                )
                .await?;
            }
            if end {
                self.finish_response_only().await?;
            }
        }
        Ok(())
    }

    async fn write_trailers(&mut self, trailers: HeaderMap) -> Result<()> {
        self.wait_deferred_flush().await?;
        if self.response.is_none() && self.deferred.is_none() {
            return Err(Self::write_error("HTTP/3 response trailers before HEADERS"));
        }
        if let Some(pending) = self.deferred.as_mut() {
            pending.trailers = Some(trailers);
            return self.finish_response_only().await;
        }
        Self::send_with_timeout(
            self.write_timeout,
            self.send.lock().await.send_trailers(trailers),
            "HTTP/3 response trailers failed",
        )
        .await?;
        self.finish_response_only().await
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
                        self.finish_response_only().await?;
                    }
                    true
                }
                HttpTask::Done => {
                    self.finish_response_only().await?;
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
        if let Some(writer) = self.flush_task.take() {
            writer.abort();
            let _ = writer.await;
            self.flush_progress.send_replace(Some(true));
        }
        if !self.response_done {
            self.send
                .lock()
                .await
                .stop_stream(Code::H3_REQUEST_CANCELLED);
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
        // Local Pingora responses never enter the duplex pump. Drain the
        // remaining upload before exposing a staged 2xx/3xx response.
        if self.deferred.is_some() && !self.request_done {
            self.drain_request_body().await?;
        }
        self.finish_response_only().await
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
        self.wait_deferred_flush().await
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
