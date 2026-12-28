//! Bound the client preface without replacing Pingora's H2 accept loop.
//! The connection idle timeout only starts after the handshake.

use super::{PrebufferedHttpProxy, ProxyService};
use async_trait::async_trait;
use pingora::{
    apps::{HttpServerApp, ServerApp},
    protocols::{
        raw_connect::ProxyDigest,
        tls::{SslDigest, TlsRef},
        GetProxyDigest, GetSocketDigest, GetTimingDigest, Peek, Shutdown, SocketDigest, Ssl,
        Stream, TimingDigest, UniqueID, UniqueIDType, ALPN,
    },
    server::ShutdownWatch,
};
use std::{
    future::Future,
    io::{self, IoSlice},
    pin::Pin,
    sync::Arc,
    task::{Context, Poll},
    time::Duration,
};
use tokio::{
    io::{AsyncRead, AsyncWrite, ReadBuf},
    time::{sleep, timeout_at, Sleep},
};

const PREFACE: &[u8] = b"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n";
const HANDSHAKE_TIMEOUT: Duration = Duration::from_secs(60);

pub(super) struct HttpListener(pub Arc<PrebufferedHttpProxy<ProxyService>>);

#[async_trait]
impl ServerApp for HttpListener {
    async fn process_new(
        self: &Arc<Self>,
        stream: Stream,
        shutdown: &ShutdownWatch,
    ) -> Option<Stream> {
        let h2c =
            self.0.server_options().is_some_and(|o| o.h2c) && stream.get_ssl_digest().is_none();
        let stream: Stream = if h2c || stream.selected_alpn_proto() == Some(ALPN::H2) {
            Box::new(PrefaceStream {
                inner: stream,
                timer: Some(Box::pin(sleep(HANDSHAKE_TIMEOUT))),
                received: 0,
                settings_len: 0,
            })
        } else {
            stream
        };
        self.0.process_new(stream, shutdown).await
    }

    async fn cleanup(&self) {
        self.0.cleanup().await;
    }
}

#[derive(Debug)]
struct PrefaceStream {
    inner: Stream,
    timer: Option<Pin<Box<Sleep>>>,
    received: usize,
    settings_len: usize,
}

#[async_trait]
impl Peek for PrefaceStream {
    async fn try_peek(&mut self, buf: &mut [u8]) -> io::Result<bool> {
        let Some(timer) = &self.timer else {
            return self.inner.try_peek(buf).await;
        };
        let peeked = timeout_at(timer.deadline(), self.inner.try_peek(buf)).await??;
        if peeked && buf != PREFACE {
            // Cleartext HTTP/1.x. Pingora replays these bytes itself.
            self.timer = None;
        }
        Ok(peeked)
    }
}

impl AsyncRead for PrefaceStream {
    fn poll_read(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        buf: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        let Some(timer) = &mut self.timer else {
            return Pin::new(&mut self.inner).poll_read(cx, buf);
        };
        if timer.as_mut().poll(cx).is_ready() {
            return Poll::Ready(Err(io::ErrorKind::TimedOut.into()));
        }
        let start = buf.filled().len();
        std::task::ready!(Pin::new(&mut self.inner).poll_read(cx, buf))?;
        let data = &buf.filled()[start..];
        // RFC 9113 §3.4 includes the first SETTINGS frame. Count its
        // three-byte length even when split across reads. h2 validates it.
        let offset = PREFACE.len().saturating_sub(self.received);
        let end = (PREFACE.len() + 3).saturating_sub(self.received);
        for &byte in data.iter().take(end).skip(offset) {
            self.settings_len = (self.settings_len << 8) | usize::from(byte);
        }
        self.received += data.len();
        if self.received >= PREFACE.len() + 9 + self.settings_len {
            self.timer = None;
        }
        Poll::Ready(Ok(()))
    }
}

impl AsyncWrite for PrefaceStream {
    fn poll_write(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        buf: &[u8],
    ) -> Poll<io::Result<usize>> {
        Pin::new(&mut self.inner).poll_write(cx, buf)
    }

    fn poll_write_vectored(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        bufs: &[IoSlice<'_>],
    ) -> Poll<io::Result<usize>> {
        Pin::new(&mut self.inner).poll_write_vectored(cx, bufs)
    }

    fn is_write_vectored(&self) -> bool {
        self.inner.is_write_vectored()
    }

    fn poll_flush(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.inner).poll_flush(cx)
    }

    fn poll_shutdown(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.inner).poll_shutdown(cx)
    }
}

#[async_trait]
impl Shutdown for PrefaceStream {
    async fn shutdown(&mut self) {
        self.inner.shutdown().await
    }
}

impl UniqueID for PrefaceStream {
    fn id(&self) -> UniqueIDType {
        self.inner.id()
    }
}

impl Ssl for PrefaceStream {
    fn get_ssl(&self) -> Option<&TlsRef> {
        self.inner.get_ssl()
    }
    fn get_ssl_digest(&self) -> Option<Arc<SslDigest>> {
        self.inner.get_ssl_digest()
    }
    fn selected_alpn_proto(&self) -> Option<ALPN> {
        self.inner.selected_alpn_proto()
    }
}

impl GetTimingDigest for PrefaceStream {
    fn get_timing_digest(&self) -> Vec<Option<TimingDigest>> {
        self.inner.get_timing_digest()
    }
    fn get_read_pending_time(&self) -> Duration {
        self.inner.get_read_pending_time()
    }
    fn get_write_pending_time(&self) -> Duration {
        self.inner.get_write_pending_time()
    }
}

impl GetProxyDigest for PrefaceStream {
    fn get_proxy_digest(&self) -> Option<Arc<ProxyDigest>> {
        self.inner.get_proxy_digest()
    }
    fn set_proxy_digest(&mut self, digest: ProxyDigest) {
        self.inner.set_proxy_digest(digest)
    }
}

impl GetSocketDigest for PrefaceStream {
    fn get_socket_digest(&self) -> Option<Arc<SocketDigest>> {
        self.inner.get_socket_digest()
    }
    fn set_socket_digest(&mut self, digest: SocketDigest) {
        self.inner.set_socket_digest(digest)
    }
}
