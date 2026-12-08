use async_trait::async_trait;
use bytes::Bytes;
use futures_util::Stream;
use http::HeaderMap;
use openflare_security::{
    AdmissionController, AdmissionRejection, AdmissionScope, BoundedSecurityExecutor,
    BufferReservation, CancelToken, ExecutionOutcome, ResourceLimits,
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

pub(super) fn rejection_reason(rejection: &AdmissionRejection) -> (openflare_security::InspectionStatus, openflare_security::InspectionFailureReason) {
    rejection.to_status_and_reason()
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

/// Custom server session adapter holding prebuffered body chunks (>64 KiB) read in `request_filter`
/// BEFORE upstream peer selection, replaying them verbatim and then streaming any unread tail (§10.3).
pub(super) struct PrebufferedCustomSession {
    inner: Option<Box<ServerSession>>,
    buffered_chunks: VecDeque<Bytes>,
    response_written_flag: bool,
}

impl PrebufferedCustomSession {
    /// Replaces `session.downstream_session` with a [`PrebufferedCustomSession`] replay adapter
    /// after full pre-upstream inspection has approved forwarding to origin.
    pub(super) fn install(session: &mut Session, buffered_chunks: VecDeque<Bytes>) {
        let placeholder = Box::new(ServerSession::new_custom(Box::new(())));
        let inner = std::mem::replace(&mut session.downstream_session, placeholder);
        let wrapper = Self {
            inner: Some(inner),
            buffered_chunks,
            response_written_flag: false,
        };
        session.downstream_session = Box::new(ServerSession::new_custom(Box::new(wrapper)));
    }

    fn inner(&self) -> &ServerSession {
        self.inner
            .as_deref()
            .expect("PrebufferedCustomSession inner accessed after finish")
    }

    fn inner_mut(&mut self) -> &mut ServerSession {
        self.inner
            .as_deref_mut()
            .expect("PrebufferedCustomSession inner accessed after finish")
    }
}

#[async_trait]
impl CustomServerSession for PrebufferedCustomSession {
    fn req_header(&self) -> &RequestHeader {
        self.inner().req_header()
    }

    fn req_header_mut(&mut self) -> &mut RequestHeader {
        self.inner_mut().req_header_mut()
    }

    async fn read_body_bytes(&mut self) -> Result<Option<Bytes>> {
        if let Some(chunk) = self.buffered_chunks.pop_front() {
            return Ok(Some(chunk));
        }
        self.inner_mut().read_request_body().await
    }

    async fn drain_request_body(&mut self) -> Result<()> {
        self.buffered_chunks.clear();
        self.inner_mut().drain_request_body().await
    }

    async fn write_response_header(&mut self, resp: Box<ResponseHeader>, end: bool) -> Result<()> {
        self.response_written_flag = true;
        match self.inner_mut() {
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
        self.response_written_flag = true;
        match self.inner_mut() {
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
        self.inner_mut().write_response_body(data, end).await
    }

    async fn write_trailers(&mut self, trailers: HeaderMap) -> Result<()> {
        self.inner_mut().write_response_trailers(trailers).await
    }

    async fn response_duplex_vec(&mut self, tasks: Vec<HttpTask>) -> Result<bool> {
        if tasks
            .iter()
            .any(|task| matches!(task, HttpTask::Header(_, _)))
        {
            self.response_written_flag = true;
        }
        self.inner_mut().response_duplex_vec(tasks).await
    }

    fn proxy_tasks_enabled(&self) -> bool {
        self.inner().supports_proxy_task_api()
    }

    fn set_proxy_tasks_enabled(&mut self, enabled: bool) {
        self.inner_mut().set_proxy_tasks_enabled(enabled);
    }

    fn send_proxy_task(&mut self, task: HttpTask) {
        if matches!(task, HttpTask::Header(_, _)) {
            self.response_written_flag = true;
        }
        self.inner_mut().send_downstream_proxy_task(task);
    }

    fn has_pending_proxy_tasks(&self) -> bool {
        self.inner().has_pending_downstream_proxy_tasks()
    }

    async fn write_proxy_tasks(&mut self) -> Result<bool> {
        self.inner_mut().write_downstream_proxy_tasks().await
    }

    fn set_read_timeout(&mut self, timeout: Option<Duration>) {
        self.inner_mut().set_read_timeout(timeout);
    }

    fn get_read_timeout(&self) -> Option<Duration> {
        self.inner().get_read_timeout()
    }

    fn set_write_timeout(&mut self, timeout: Option<Duration>) {
        self.inner_mut().set_write_timeout(timeout);
    }

    fn get_write_timeout(&self) -> Option<Duration> {
        self.inner().get_write_timeout()
    }

    fn set_total_drain_timeout(&mut self, timeout: Option<Duration>) {
        self.inner_mut().set_total_drain_timeout(timeout);
    }

    fn get_total_drain_timeout(&self) -> Option<Duration> {
        self.inner().get_total_drain_timeout()
    }

    fn request_summary(&self) -> String {
        self.inner().request_summary()
    }

    fn response_written(&self) -> Option<&ResponseHeader> {
        self.inner().response_written()
    }

    async fn shutdown(&mut self, _code: u32, _ctx: &str) {
        if let Some(inner) = self.inner.as_mut() {
            inner.shutdown().await;
        }
    }

    async fn abandon(&mut self, _ctx: &str) {
        if let Some(inner) = self.inner.as_mut() {
            inner.shutdown().await;
        }
    }

    fn is_body_done(&mut self) -> bool {
        self.buffered_chunks.is_empty() && self.inner_mut().is_body_done()
    }

    async fn finish(&mut self) -> Result<()> {
        // Pingora calls `ServerSession::finish_body()` at the end of response transmission,
        // which delegates here for `Custom` sessions BEFORE `logging()` executes. Keep
        // `self.inner` intact here and release/reuse the real session once `logging()` completes.
        if let Some(inner) = self.inner.as_mut() {
            inner.finish_body().await?;
        }
        Ok(())
    }

    fn is_body_empty(&mut self) -> bool {
        self.buffered_chunks.is_empty() && self.inner_mut().is_body_empty()
    }

    async fn read_body_or_idle(&mut self, no_body_expected: bool) -> Result<Option<Bytes>> {
        if let Some(chunk) = self.buffered_chunks.pop_front() {
            return Ok(Some(chunk));
        }
        self.inner_mut().read_body_or_idle(no_body_expected).await
    }

    fn body_bytes_sent(&self) -> usize {
        self.inner().body_bytes_sent()
    }

    fn body_bytes_read(&self) -> usize {
        self.inner().body_bytes_read()
    }

    fn digest(&self) -> Option<&Digest> {
        self.inner().digest()
    }

    fn digest_mut(&mut self) -> Option<&mut Digest> {
        self.inner_mut().digest_mut()
    }

    fn client_addr(&self) -> Option<&SocketAddr> {
        self.inner().client_addr()
    }

    fn server_addr(&self) -> Option<&SocketAddr> {
        self.inner().server_addr()
    }

    fn pseudo_raw_h1_request_header(&self) -> Bytes {
        self.inner().to_h1_raw()
    }

    fn enable_retry_buffering(&mut self) {}

    fn retry_buffer_truncated(&self) -> bool {
        true
    }

    fn get_retry_buffer(&self) -> Option<Bytes> {
        None
    }

    async fn finish_custom(&mut self) -> Result<()> {
        let Some(inner) = self.inner.take() else {
            return Ok(());
        };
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

    fn restore_custom_message_writer(&mut self, _writer: Box<dyn CustomMessageWrite>) -> Result<()> {
        Ok(())
    }

    fn is_upgrade_req(&self) -> bool {
        self.inner().is_upgrade_req()
    }

    fn was_upgraded(&self) -> bool {
        self.inner().was_upgraded()
    }
}
