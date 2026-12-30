use async_trait::async_trait;
use bytes::Bytes;
use futures_util::Stream;
use http::HeaderMap;
use openflare_security::{
    AdmissionController, AdmissionScope, BoundedSecurityExecutor, BufferReservation, CancelToken,
    ExecutionOutcome, ResourceLimits,
};
use pingora::{
    apps::{HttpPersistentSettings, HttpServerApp, HttpServerOptions, ReusedHttpStream},
    protocols::{
        http::{
            custom::{server::Session as CustomServerSession, CustomMessageWrite},
            v2::server::H2Options,
            HttpTask, ServerSession,
        },
        l4::socket::SocketAddr,
        Digest,
    },
    proxy::{HttpProxy, ProxyHttp, Session},
    server::ShutdownWatch,
    Result,
};
use pingora_http::{RequestHeader, ResponseHeader};
use std::{
    cell::RefCell,
    collections::VecDeque,
    future::Future,
    sync::Arc,
    time::{Duration, Instant},
};
use tokio::sync::oneshot;

tokio::task_local! {
    static REUSED_STREAM_SLOT: RefCell<Option<oneshot::Sender<Option<ReusedHttpStream>>>>;
}

/// Bounded security worker runtime shared across snapshot reloads (§11.3).
#[derive(Clone)]
pub(crate) struct SecurityRuntime {
    executor: BoundedSecurityExecutor,
}

impl SecurityRuntime {
    pub(super) fn new() -> Self {
        let eval_budget = if cfg!(debug_assertions) {
            Duration::from_secs(5)
        } else {
            Duration::from_secs(2)
        };
        let limits = ResourceLimits {
            max_header_bytes: 64 * 1024,
            max_body_bytes: 1024 * 1024,
            max_decompressed_bytes: openflare_security::normalize::MAX_DECOMPRESSED_BODY_BYTES,
            max_eval_duration: eval_budget,
            max_instances_per_group: 16,
            max_findings: 256,
            max_tenant_concurrency: 64,
            max_tenant_buffer_bytes: 16 * 1024 * 1024,
            max_tenant_queue_len: 256,
            max_node_concurrency: 256,
            max_node_buffer_bytes: 128 * 1024 * 1024,
            max_node_queue_len: 1024,
            worker_threads: 8,
            max_shadow_concurrency: 16,
            max_shadow_buffer_bytes: 8 * 1024 * 1024,
            max_shadow_queue_len: 128,
        };
        Self {
            executor: BoundedSecurityExecutor::new(limits)
                .expect("default edge security resource limits must be valid"),
        }
    }

    pub(super) fn admission(&self) -> &AdmissionController {
        self.executor.admission()
    }

    pub(super) async fn execute<T, F>(
        &self,
        scope: AdmissionScope,
        buffer: Option<BufferReservation>,
        work: F,
    ) -> ExecutionOutcome<T>
    where
        T: Send + 'static,
        F: FnOnce(&CancelToken) -> T + Send + 'static,
    {
        let budget = self.executor.admission().limits().max_eval_duration;
        let deadline = Instant::now() + budget;
        let handle = match self
            .executor
            .submit_with_resources(scope, deadline, buffer, work)
        {
            Ok(handle) => handle,
            Err((rejection, _buf)) => return ExecutionOutcome::Rejected(rejection),
        };
        // Pair an external async timeout slightly past the worker deadline so `ExecutionHandle::drop`
        // triggers cancellation immediately if the Tokio wakeup races with an uncooperative matcher.
        match tokio::time::timeout(budget + Duration::from_millis(25), handle).await {
            Ok(outcome) => outcome,
            Err(_) => ExecutionOutcome::TimedOut,
        }
    }
}

impl Default for SecurityRuntime {
    fn default() -> Self {
        Self::new()
    }
}

/// Server application wrapper preserving H1 keepalive reuse when `PrebufferedCustomSession` wraps
/// a real downstream session after buffering a >64 KiB body prior to upstream dialing (§10.3).
pub(crate) struct PrebufferedHttpProxy<SV> {
    proxy: Arc<HttpProxy<SV>>,
}

impl<SV> PrebufferedHttpProxy<SV> {
    pub(crate) fn new(proxy: HttpProxy<SV>) -> Self {
        Self {
            proxy: Arc::new(proxy),
        }
    }

    /// Share the same Pingora routing, WAF, cache and upstream connection pool
    /// with a directly attached HTTP/3 Custom Session acceptor.
    pub(crate) fn proxy(&self) -> Arc<HttpProxy<SV>> {
        Arc::clone(&self.proxy)
    }

    pub(crate) fn inner_mut_ref(&mut self) -> Option<&mut HttpProxy<SV>> {
        Arc::get_mut(&mut self.proxy)
    }
}

#[async_trait]
impl<SV> HttpServerApp for PrebufferedHttpProxy<SV>
where
    SV: ProxyHttp + Send + Sync + 'static,
    <SV as ProxyHttp>::CTX: Send + Sync,
{
    async fn process_new_http(
        self: &Arc<Self>,
        session: ServerSession,
        shutdown: &ShutdownWatch,
    ) -> Option<ReusedHttpStream> {
        let (tx, mut rx) = oneshot::channel();
        let proxy_res = REUSED_STREAM_SLOT
            .scope(
                RefCell::new(Some(tx)),
                self.proxy.process_new_http(session, shutdown),
            )
            .await;
        if proxy_res.is_some() {
            return proxy_res;
        }
        rx.try_recv().ok().flatten()
    }

    fn h2_options(&self) -> Option<H2Options> {
        self.proxy.h2_options.clone()
    }

    fn server_options(&self) -> Option<&HttpServerOptions> {
        self.proxy.server_options.as_ref()
    }

    async fn http_cleanup(&self) {
        self.proxy.http_cleanup().await;
    }
}

#[derive(Clone)]
struct FinishedSessionSnapshot {
    req_header: RequestHeader,
    request_summary: String,
    response_written: Option<ResponseHeader>,
    body_bytes_sent: usize,
    body_bytes_read: usize,
    digest: Option<Digest>,
    client_addr: Option<SocketAddr>,
    server_addr: Option<SocketAddr>,
    is_upgrade_req: bool,
    was_upgraded: bool,
}

fn clone_digest(digest: &Digest) -> Digest {
    Digest {
        ssl_digest: digest.ssl_digest.clone(),
        timing_digest: digest.timing_digest.clone(),
        proxy_digest: digest.proxy_digest.clone(),
        socket_digest: digest.socket_digest.clone(),
    }
}

// Pingora polls read_body_or_idle alongside upstream tasks on H1 and H2.
// Keep the phase deadline across cancelled polls, resetting after a completed
// downstream write so flow control does not count as an idle origin.
#[derive(Debug)]
pub(super) struct Transfer {
    header: Option<Duration>,
    body: Option<Duration>,
    response: std::sync::OnceLock<(Option<Duration>, bool)>,
}

impl Transfer {
    pub(super) fn new(header: Option<Duration>, body: Option<Duration>) -> Arc<Self> {
        Arc::new(Self {
            header,
            body,
            response: Default::default(),
        })
    }

    pub fn received_header(&self, settings: &crate::runtime::performance::SitePerformance) {
        self.response.get_or_init(|| {
            (
                settings
                    .response_body_timeout
                    .map_or(self.body, crate::runtime::performance::seconds),
                settings.flush_immediately == Some(true),
            )
        });
    }

    fn idle(&self) -> Option<Duration> {
        self.response.get().map_or(self.header, |(body, _)| *body)
    }
}

/// Bound idle waits when reading a downstream HTTP/2 body before any upstream
/// read timeout exists (WAF prebuffering and site-auth login POSTs).
pub(super) struct Upload {
    timeout: Option<Duration>,
    deadline: Option<tokio::time::Instant>,
}

impl Upload {
    pub(super) fn new(timeout: Option<Duration>) -> Self {
        Self {
            timeout,
            deadline: None,
        }
    }

    pub(super) async fn read(&mut self, inner: &mut ServerSession) -> Result<Option<Bytes>> {
        self.read_future(inner.read_request_body()).await
    }

    async fn read_future<F>(&mut self, fut: F) -> Result<Option<Bytes>>
    where
        F: Future<Output = Result<Option<Bytes>>>,
    {
        let Some(timeout) = self.timeout else {
            return fut.await;
        };
        let deadline = *self
            .deadline
            .get_or_insert_with(|| tokio::time::Instant::now() + timeout);
        // Poll the inner body first so ready data/EOF is never aborted after expiry.
        let chunk = tokio::time::timeout_at(deadline, fut)
            .await
            .map_err(|_| pingora::Error::new_down(pingora_error::ErrorType::ReadTimedout))??;
        match chunk.as_ref() {
            Some(bytes) if bytes.is_empty() => {
                // Empty DATA frames must not bypass the deadline once it passes.
                if tokio::time::Instant::now() >= deadline {
                    return Err(pingora::Error::new_down(
                        pingora_error::ErrorType::ReadTimedout,
                    ));
                }
            }
            _ => self.deadline = None,
        }
        Ok(chunk)
    }
}

/// Custom server session adapter holding prebuffered body chunks (>64 KiB) read in `request_filter`
/// BEFORE upstream peer selection, replaying them verbatim and then streaming any unread tail (§10.3).
pub(super) struct PrebufferedCustomSession {
    inner: Option<Box<ServerSession>>,
    finished_snapshot: Option<FinishedSessionSnapshot>,
    buffered_chunks: VecDeque<Bytes>,
    buffered_bytes: usize,
    reservation: Option<BufferReservation>,
    finished_cleanly: bool,
    transfer: Option<Arc<Transfer>>,
    deadline: Option<tokio::time::Instant>,
}

impl PrebufferedCustomSession {
    /// Replaces `session.downstream_session` with a [`PrebufferedCustomSession`] replay adapter
    /// after full pre-upstream inspection has approved forwarding to origin.
    pub(super) fn install(
        session: &mut Session,
        buffered_chunks: VecDeque<Bytes>,
        reservation: Option<BufferReservation>,
    ) {
        Self::wrap(session, buffered_chunks, reservation, None);
    }

    pub(super) fn with_transfer(session: &mut Session, transfer: Arc<Transfer>) {
        Self::wrap(session, VecDeque::new(), None, Some(transfer));
    }

    fn wrap(
        session: &mut Session,
        buffered_chunks: VecDeque<Bytes>,
        reservation: Option<BufferReservation>,
        transfer: Option<Arc<Transfer>>,
    ) {
        let placeholder = Box::new(ServerSession::new_custom(Box::new(())));
        let inner = std::mem::replace(&mut session.downstream_session, placeholder);
        let buffered_bytes = buffered_chunks.iter().map(Bytes::len).sum();
        let wrapper = Self {
            inner: Some(inner),
            finished_snapshot: None,
            buffered_chunks,
            buffered_bytes,
            reservation,
            finished_cleanly: false,
            transfer,
            deadline: None,
        };
        *session.downstream_session = ServerSession::new_custom(Box::new(wrapper));
    }

    fn finished(&self) -> &FinishedSessionSnapshot {
        self.finished_snapshot
            .as_ref()
            .expect("PrebufferedCustomSession missing finished snapshot")
    }

    fn release_chunk_bytes(&mut self, len: usize) {
        self.buffered_bytes = self.buffered_bytes.saturating_sub(len);
        if let Some(reservation) = self.reservation.as_mut() {
            reservation.shrink_to(self.buffered_bytes);
        }
    }
}

#[async_trait]
impl CustomServerSession for PrebufferedCustomSession {
    fn req_header(&self) -> &RequestHeader {
        if let Some(inner) = self.inner.as_deref() {
            inner.req_header()
        } else {
            &self.finished().req_header
        }
    }

    fn req_header_mut(&mut self) -> &mut RequestHeader {
        match (&mut self.inner, &mut self.finished_snapshot) {
            (Some(inner), _) => inner.req_header_mut(),
            (None, Some(snap)) => &mut snap.req_header,
            (None, None) => panic!("PrebufferedCustomSession missing finished snapshot"),
        }
    }

    async fn read_body_bytes(&mut self) -> Result<Option<Bytes>> {
        if let Some(chunk) = self.buffered_chunks.pop_front() {
            self.release_chunk_bytes(chunk.len());
            return Ok(Some(chunk));
        }
        let Some(inner) = self.inner.as_deref_mut() else {
            return Ok(None);
        };
        inner.read_request_body().await
    }

    async fn drain_request_body(&mut self) -> Result<()> {
        self.buffered_chunks.clear();
        self.buffered_bytes = 0;
        self.reservation = None;
        let Some(inner) = self.inner.as_deref_mut() else {
            return Ok(());
        };
        inner.drain_request_body().await
    }

    async fn write_response_header(&mut self, resp: Box<ResponseHeader>, end: bool) -> Result<()> {
        let Some(inner) = self.inner.as_deref_mut() else {
            return Err(pingora::Error::new_str(
                "PrebufferedCustomSession cannot write response header after finish",
            ));
        };
        match inner {
            ServerSession::H1(s) => {
                s.write_response_header(resp).await?;
                if end {
                    s.finish_body().await?;
                }
                Ok(())
            }
            ServerSession::H2(s) => s.write_response_header(resp, end),
            other => other.write_response_header(resp).await,
        }
    }

    async fn write_response_header_ref(&mut self, resp: &ResponseHeader, end: bool) -> Result<()> {
        let Some(inner) = self.inner.as_deref_mut() else {
            return Err(pingora::Error::new_str(
                "PrebufferedCustomSession cannot write response header after finish",
            ));
        };
        match inner {
            ServerSession::H1(s) => {
                s.write_response_header_ref(resp).await?;
                if end {
                    s.finish_body().await?;
                }
                Ok(())
            }
            ServerSession::H2(s) => s.write_response_header_ref(resp, end),
            other => other.write_response_header_ref(resp).await,
        }
    }

    async fn write_body(&mut self, data: Bytes, end: bool) -> Result<()> {
        let Some(inner) = self.inner.as_deref_mut() else {
            return Err(pingora::Error::new_str(
                "PrebufferedCustomSession cannot write response body after finish",
            ));
        };
        inner.write_response_body(data, end).await
    }

    async fn write_trailers(&mut self, trailers: HeaderMap) -> Result<()> {
        let Some(inner) = self.inner.as_deref_mut() else {
            return Err(pingora::Error::new_str(
                "PrebufferedCustomSession cannot write trailers after finish",
            ));
        };
        inner.write_response_trailers(trailers).await
    }

    async fn response_duplex_vec(&mut self, tasks: Vec<HttpTask>) -> Result<bool> {
        let Some(inner) = self.inner.as_deref_mut() else {
            return Err(pingora::Error::new_str(
                "PrebufferedCustomSession cannot duplex response after finish",
            ));
        };
        let Some(transfer) = &self.transfer else {
            return inner.response_duplex_vec(tasks).await;
        };
        let immediate = transfer.response.get().is_some_and(|(_, flush)| *flush);
        let done = if immediate && tasks.len() > 1 {
            let mut done = false;
            for task in tasks {
                done |= inner.response_duplex_vec(vec![task]).await?;
            }
            done
        } else {
            inner.response_duplex_vec(tasks).await?
        };
        if transfer.response.get().is_some() {
            self.deadline = None;
        }
        Ok(done)
    }

    fn proxy_tasks_enabled(&self) -> bool {
        self.inner
            .as_deref()
            .is_some_and(ServerSession::supports_proxy_task_api)
    }

    fn set_proxy_tasks_enabled(&mut self, enabled: bool) {
        if let Some(inner) = self.inner.as_deref_mut() {
            inner.set_proxy_tasks_enabled(enabled);
        }
    }

    fn send_proxy_task(&mut self, task: HttpTask) {
        if let Some(inner) = self.inner.as_deref_mut() {
            inner.send_downstream_proxy_task(task);
        }
    }

    fn has_pending_proxy_tasks(&self) -> bool {
        self.inner
            .as_deref()
            .is_some_and(ServerSession::has_pending_downstream_proxy_tasks)
    }

    async fn write_proxy_tasks(&mut self) -> Result<bool> {
        let Some(inner) = self.inner.as_deref_mut() else {
            return Ok(false);
        };
        inner.write_downstream_proxy_tasks().await
    }

    fn set_read_timeout(&mut self, timeout: Option<Duration>) {
        if let Some(inner) = self.inner.as_deref_mut() {
            inner.set_read_timeout(timeout);
        }
    }

    fn get_read_timeout(&self) -> Option<Duration> {
        self.inner
            .as_deref()
            .and_then(ServerSession::get_read_timeout)
    }

    fn set_write_timeout(&mut self, timeout: Option<Duration>) {
        if let Some(inner) = self.inner.as_deref_mut() {
            inner.set_write_timeout(timeout);
        }
    }

    fn get_write_timeout(&self) -> Option<Duration> {
        self.inner
            .as_deref()
            .and_then(ServerSession::get_write_timeout)
    }

    fn set_total_drain_timeout(&mut self, timeout: Option<Duration>) {
        if let Some(inner) = self.inner.as_deref_mut() {
            inner.set_total_drain_timeout(timeout);
        }
    }

    fn get_total_drain_timeout(&self) -> Option<Duration> {
        self.inner
            .as_deref()
            .and_then(ServerSession::get_total_drain_timeout)
    }

    fn request_summary(&self) -> String {
        if let Some(inner) = self.inner.as_deref() {
            inner.request_summary()
        } else {
            self.finished().request_summary.clone()
        }
    }

    fn response_written(&self) -> Option<&ResponseHeader> {
        if let Some(inner) = self.inner.as_deref() {
            inner.response_written()
        } else {
            self.finished_snapshot
                .as_ref()
                .and_then(|snap| snap.response_written.as_ref())
        }
    }

    async fn shutdown(&mut self, _code: u32, _ctx: &str) {
        if let Some(inner) = self.inner.as_mut() {
            inner.shutdown().await;
        }
    }

    async fn abandon(&mut self, _ctx: &str) {
        self.buffered_chunks.clear();
        self.buffered_bytes = 0;
        self.reservation = None;
        if let Some(inner) = self.inner.as_mut() {
            inner.shutdown().await;
        }
    }

    fn is_body_done(&mut self) -> bool {
        if !self.buffered_chunks.is_empty() {
            return false;
        }
        self.inner
            .as_deref_mut()
            .is_none_or(ServerSession::is_body_done)
    }

    async fn finish(&mut self) -> Result<()> {
        // Pingora calls `ServerSession::finish_body()` at the end of response transmission,
        // which delegates here for `Custom` sessions BEFORE `logging()` executes. Keep
        // `self.inner` intact here and mark clean completion so `finish_custom()` can reuse H1.
        self.finished_cleanly = true;
        if let Some(inner) = self.inner.as_mut() {
            inner.finish_body().await?;
        }
        Ok(())
    }

    fn is_body_empty(&mut self) -> bool {
        if !self.buffered_chunks.is_empty() {
            return false;
        }
        self.inner
            .as_deref_mut()
            .is_none_or(ServerSession::is_body_empty)
    }

    async fn read_body_or_idle(&mut self, no_body_expected: bool) -> Result<Option<Bytes>> {
        if let Some(chunk) = self.buffered_chunks.pop_front() {
            self.release_chunk_bytes(chunk.len());
            return Ok(Some(chunk));
        }
        let Some(inner) = self.inner.as_deref_mut() else {
            return Ok(None);
        };
        if no_body_expected {
            if let Some(idle) = self.transfer.as_ref().and_then(|t| t.idle()) {
                let deadline = *self
                    .deadline
                    .get_or_insert_with(|| tokio::time::Instant::now() + idle);
                return tokio::time::timeout_at(deadline, inner.read_body_or_idle(true))
                    .await
                    .map_err(|_| {
                        pingora::Error::explain(
                            pingora_error::ErrorType::HTTPStatus(504),
                            "upstream response idle timeout",
                        )
                    })?;
            }
        }
        inner.read_body_or_idle(no_body_expected).await
    }

    fn body_bytes_sent(&self) -> usize {
        if let Some(inner) = self.inner.as_deref() {
            inner.body_bytes_sent()
        } else {
            self.finished_snapshot
                .as_ref()
                .map_or(0, |snap| snap.body_bytes_sent)
        }
    }

    fn body_bytes_read(&self) -> usize {
        if let Some(inner) = self.inner.as_deref() {
            inner.body_bytes_read()
        } else {
            self.finished_snapshot
                .as_ref()
                .map_or(0, |snap| snap.body_bytes_read)
        }
    }

    fn digest(&self) -> Option<&Digest> {
        if let Some(inner) = self.inner.as_deref() {
            inner.digest()
        } else {
            self.finished_snapshot
                .as_ref()
                .and_then(|snap| snap.digest.as_ref())
        }
    }

    fn digest_mut(&mut self) -> Option<&mut Digest> {
        self.inner
            .as_deref_mut()
            .and_then(ServerSession::digest_mut)
    }

    fn client_addr(&self) -> Option<&SocketAddr> {
        if let Some(inner) = self.inner.as_deref() {
            inner.client_addr()
        } else {
            self.finished_snapshot
                .as_ref()
                .and_then(|snap| snap.client_addr.as_ref())
        }
    }

    fn server_addr(&self) -> Option<&SocketAddr> {
        if let Some(inner) = self.inner.as_deref() {
            inner.server_addr()
        } else {
            self.finished_snapshot
                .as_ref()
                .and_then(|snap| snap.server_addr.as_ref())
        }
    }

    fn pseudo_raw_h1_request_header(&self) -> Bytes {
        self.inner
            .as_deref()
            .map_or_else(Bytes::new, ServerSession::to_h1_raw)
    }

    fn enable_retry_buffering(&mut self) {
        if self.transfer.is_some() {
            if let Some(inner) = self.inner.as_mut() {
                inner.enable_retry_buffering();
            }
        }
    }

    fn retry_buffer_truncated(&self) -> bool {
        self.transfer.is_none()
            || self
                .inner
                .as_ref()
                .is_none_or(|inner| inner.retry_buffer_truncated())
    }

    fn get_retry_buffer(&self) -> Option<Bytes> {
        self.transfer.as_ref()?;
        self.inner.as_ref()?.get_retry_buffer()
    }

    async fn finish_custom(&mut self) -> Result<()> {
        let Some(mut inner) = self.inner.take() else {
            return Ok(());
        };
        self.reservation = None;
        self.finished_snapshot = Some(FinishedSessionSnapshot {
            req_header: inner.req_header().clone(),
            request_summary: inner.request_summary(),
            response_written: inner.response_written().cloned(),
            body_bytes_sent: inner.body_bytes_sent(),
            body_bytes_read: inner.body_bytes_read(),
            digest: inner.digest().map(clone_digest),
            client_addr: inner.client_addr().cloned(),
            server_addr: inner.server_addr().cloned(),
            is_upgrade_req: inner.is_upgrade_req(),
            was_upgraded: inner.was_upgraded(),
        });
        if !self.finished_cleanly || !self.buffered_chunks.is_empty() || !inner.is_body_done() {
            // Pingora's `ServerSession::write_error_response` calls `set_keepalive(None)` on the
            // outer `Custom` wrapper (a no-op on `Custom`), or upstream errored before draining.
            // Explicitly disable keepalive on `inner` so dirty H1 connections are never pooled.
            inner.set_keepalive(None);
        }
        let persistent_settings = HttpPersistentSettings::for_session(&inner);
        let reused = inner.finish().await?;
        if let Some(reusable) = reused {
            let stream = ReusedHttpStream::from_reusable_stream(reusable, persistent_settings);
            let _ = REUSED_STREAM_SLOT.try_with(|slot| {
                if let Some(tx) = slot.borrow_mut().take() {
                    let _ = tx.send(Some(stream));
                }
            });
        }
        Ok(())
    }

    fn take_custom_message_reader(
        &mut self,
    ) -> Option<Box<dyn Stream<Item = Result<Bytes>> + Unpin + Send + Sync + 'static>> {
        None
    }

    fn restore_custom_message_reader(
        &mut self,
        _reader: Box<dyn Stream<Item = Result<Bytes>> + Unpin + Send + Sync + 'static>,
    ) -> Result<()> {
        Ok(())
    }

    fn take_custom_message_writer(&mut self) -> Option<Box<dyn CustomMessageWrite>> {
        None
    }

    fn restore_custom_message_writer(
        &mut self,
        _writer: Box<dyn CustomMessageWrite>,
    ) -> Result<()> {
        Ok(())
    }

    fn is_upgrade_req(&self) -> bool {
        if let Some(inner) = self.inner.as_deref() {
            inner.is_upgrade_req()
        } else {
            self.finished().is_upgrade_req
        }
    }

    fn was_upgraded(&self) -> bool {
        if let Some(inner) = self.inner.as_deref() {
            inner.was_upgraded()
        } else {
            self.finished().was_upgraded
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::io::AsyncWriteExt;

    async fn test_h1_session(raw: &[u8]) -> (Session, tokio::task::JoinHandle<()>) {
        let (server, mut client) = tokio::io::duplex(64 * 1024);
        let payload = raw.to_vec();
        let writer = tokio::spawn(async move {
            let _ = client.write_all(&payload).await;
            let _ = client.shutdown().await;
            tokio::time::sleep(Duration::from_millis(200)).await;
        });
        let mut session = Session::new_h1(Box::new(server));
        assert!(session.read_request().await.unwrap());
        (session, writer)
    }

    #[tokio::test]
    async fn finish_custom_on_error_path_preserves_telemetry_and_disables_keepalive() {
        let raw = b"POST /upload HTTP/1.1\r\nHost: example.test\r\nContent-Length: 5\r\n\r\nhello";
        let (mut session, _guard) = test_h1_session(raw).await;
        let mut chunks = VecDeque::new();
        chunks.push_back(Bytes::from_static(b"hello"));
        PrebufferedCustomSession::install(&mut session, chunks, None);

        // Simulate Pingora error handling writing an error response and calling finish_custom()
        // BEFORE `ProxyHttp::logging()` reads session metadata.
        let resp = Box::new(ResponseHeader::build(502, None).unwrap());
        session
            .as_downstream_mut()
            .as_custom_mut()
            .unwrap()
            .write_response_header(resp, true)
            .await
            .unwrap();

        let (tx, mut rx) = oneshot::channel();
        REUSED_STREAM_SLOT
            .scope(RefCell::new(Some(tx)), async {
                session
                    .as_downstream_mut()
                    .as_custom_mut()
                    .unwrap()
                    .finish_custom()
                    .await
                    .unwrap();
            })
            .await;

        // Error path without `finish()` and with unconsumed chunks MUST NOT leak keepalive.
        assert!(rx.try_recv().ok().flatten().is_none());

        // All logging getters must work cleanly after `finish_custom()` without panicking.
        let downstream = session.as_downstream();
        assert_eq!(downstream.req_header().uri.path(), "/upload");
        assert_eq!(
            downstream.response_written().map(|r| r.status.as_u16()),
            Some(502)
        );
        let _ = downstream.body_bytes_sent();
        let _ = downstream.body_bytes_read();
        let _ = downstream.digest();
        let _ = downstream.client_addr();
        let _ = downstream.server_addr();
        assert!(!downstream.request_summary().is_empty());
        assert!(!downstream.is_upgrade_req());
        assert!(!downstream.was_upgraded());
    }

    #[tokio::test]
    async fn upload_allows_ready_data_and_eof_past_deadline_but_rejects_empty() {
        let past = tokio::time::Instant::now() - Duration::from_secs(1);

        let mut upload = Upload::new(Some(Duration::from_secs(4)));
        upload.deadline = Some(past);
        let chunk = upload
            .read_future(std::future::ready(Ok(Some(Bytes::from_static(b"ok")))))
            .await
            .unwrap();
        assert_eq!(chunk, Some(Bytes::from_static(b"ok")));
        assert!(upload.deadline.is_none());

        upload.deadline = Some(past);
        let eof = upload
            .read_future(std::future::ready(Ok(None)))
            .await
            .unwrap();
        assert!(eof.is_none());
        assert!(upload.deadline.is_none());

        let future_deadline = tokio::time::Instant::now() + Duration::from_secs(10);
        upload.deadline = Some(future_deadline);
        let empty = upload
            .read_future(std::future::ready(Ok(Some(Bytes::new()))))
            .await
            .unwrap();
        assert_eq!(empty, Some(Bytes::new()));
        assert_eq!(upload.deadline, Some(future_deadline));

        upload.deadline = Some(past);
        let err = upload
            .read_future(std::future::ready(Ok(Some(Bytes::new()))))
            .await
            .unwrap_err();
        assert_eq!(err.etype(), &pingora_error::ErrorType::ReadTimedout);
        assert_eq!(err.esource(), &pingora_error::ErrorSource::Downstream);
    }

    #[tokio::test]
    async fn upload_preserves_deadline_across_cancelled_poll_and_times_out() {
        let mut upload = Upload::new(Some(Duration::from_secs(30)));
        let waker = futures_util::task::noop_waker();
        let mut cx = std::task::Context::from_waker(&waker);
        let mut pending_read = Box::pin(upload.read_future(std::future::pending()));
        assert!(std::future::Future::poll(pending_read.as_mut(), &mut cx).is_pending());
        drop(pending_read);
        let first_deadline = upload.deadline.expect("deadline must be armed");

        let mut pending_again = Box::pin(upload.read_future(std::future::pending()));
        assert!(std::future::Future::poll(pending_again.as_mut(), &mut cx).is_pending());
        drop(pending_again);
        assert_eq!(upload.deadline, Some(first_deadline));

        upload.deadline = Some(tokio::time::Instant::now() - Duration::from_secs(1));
        let err = upload
            .read_future(std::future::pending())
            .await
            .unwrap_err();
        assert_eq!(err.etype(), &pingora_error::ErrorType::ReadTimedout);
        assert_eq!(err.esource(), &pingora_error::ErrorSource::Downstream);
    }
}
