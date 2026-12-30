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

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::{
        io::{AsyncReadExt, AsyncWriteExt},
        time::{sleep_until, Instant},
    };

    #[derive(Debug)]
    struct PeekableDuplex {
        inner: tokio::io::DuplexStream,
        peek_bytes: Vec<u8>,
    }

    #[async_trait]
    impl Peek for PeekableDuplex {
        async fn try_peek(&mut self, buf: &mut [u8]) -> io::Result<bool> {
            if self.peek_bytes.is_empty() {
                std::future::pending::<()>().await;
            }
            let n = buf.len().min(self.peek_bytes.len());
            buf[..n].copy_from_slice(&self.peek_bytes[..n]);
            Ok(true)
        }
    }

    impl AsyncRead for PeekableDuplex {
        fn poll_read(
            mut self: Pin<&mut Self>,
            cx: &mut Context<'_>,
            buf: &mut ReadBuf<'_>,
        ) -> Poll<io::Result<()>> {
            Pin::new(&mut self.inner).poll_read(cx, buf)
        }
    }

    impl AsyncWrite for PeekableDuplex {
        fn poll_write(
            mut self: Pin<&mut Self>,
            cx: &mut Context<'_>,
            buf: &[u8],
        ) -> Poll<io::Result<usize>> {
            Pin::new(&mut self.inner).poll_write(cx, buf)
        }
        fn poll_flush(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
            Pin::new(&mut self.inner).poll_flush(cx)
        }
        fn poll_shutdown(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<io::Result<()>> {
            Pin::new(&mut self.inner).poll_shutdown(cx)
        }
    }

    #[async_trait]
    impl Shutdown for PeekableDuplex {
        async fn shutdown(&mut self) {
            let _ = tokio::io::AsyncWriteExt::shutdown(&mut self.inner).await;
        }
    }
    impl UniqueID for PeekableDuplex {
        fn id(&self) -> UniqueIDType {
            0
        }
    }
    impl Ssl for PeekableDuplex {}
    impl GetTimingDigest for PeekableDuplex {
        fn get_timing_digest(&self) -> Vec<Option<TimingDigest>> {
            Vec::new()
        }
    }
    impl GetProxyDigest for PeekableDuplex {
        fn get_proxy_digest(&self) -> Option<Arc<ProxyDigest>> {
            None
        }
    }
    impl GetSocketDigest for PeekableDuplex {
        fn get_socket_digest(&self) -> Option<Arc<SocketDigest>> {
            None
        }
    }

    fn wrap_stream(inner: Stream) -> PrefaceStream {
        PrefaceStream {
            inner,
            timer: Some(Box::pin(sleep(HANDSHAKE_TIMEOUT))),
            received: 0,
            settings_len: 0,
        }
    }

    #[tokio::test]
    async fn preface_disarms_at_exact_empty_settings_boundary() {
        let (mut client, server) = tokio::io::duplex(1024);
        let mut stream = wrap_stream(Box::new(server));

        // 24-byte preface + 8 bytes of 9-byte empty SETTINGS frame.
        let mut payload = PREFACE.to_vec();
        payload.extend_from_slice(&[0, 0, 0, 0x04, 0, 0, 0, 0, 0]);
        client.write_all(&payload[..payload.len() - 1]).await.unwrap();
        let mut buf = [0u8; 64];
        let n = stream.read(&mut buf).await.unwrap();
        assert_eq!(n, 32);
        assert!(stream.timer.is_some());

        client.write_all(&payload[payload.len() - 1..]).await.unwrap();
        let n = stream.read(&mut buf).await.unwrap();
        assert_eq!(n, 1);
        assert!(stream.timer.is_none());
    }

    #[tokio::test]
    async fn preface_tracks_split_settings_length_across_single_byte_reads() {
        let (mut client, server) = tokio::io::duplex(1024);
        let mut stream = wrap_stream(Box::new(server));

        let mut payload = PREFACE.to_vec();
        // SETTINGS payload length = 0x000102 (258 bytes).
        payload.extend_from_slice(&[0x00, 0x01, 0x02, 0x04, 0, 0, 0, 0, 0]);
        payload.extend(std::iter::repeat_n(0xAA, 258));
        client.write_all(&payload).await.unwrap();

        let mut byte = [0u8; 1];
        for i in 0..payload.len() - 1 {
            let n = stream.read(&mut byte).await.unwrap();
            assert_eq!(n, 1);
            assert!(stream.timer.is_some(), "timer cleared early at byte {i}");
        }
        let n = stream.read(&mut byte).await.unwrap();
        assert_eq!(n, 1);
        assert_eq!(stream.settings_len, 258);
        assert!(stream.timer.is_none());
    }

    #[tokio::test]
    async fn preface_read_and_peek_return_timed_out_after_expiry() {
        let (_client, server) = tokio::io::duplex(64);
        let mut stream = wrap_stream(Box::new(server));
        stream.timer = Some(Box::pin(sleep_until(Instant::now() - Duration::from_secs(1))));
        let mut buf = [0u8; 24];
        let err = stream.read(&mut buf).await.unwrap_err();
        assert_eq!(err.kind(), io::ErrorKind::TimedOut);

        let (_client2, server2) = tokio::io::duplex(64);
        let mut peek_stream = wrap_stream(Box::new(PeekableDuplex {
            inner: server2,
            peek_bytes: Vec::new(),
        }));
        peek_stream.timer = Some(Box::pin(sleep_until(Instant::now() - Duration::from_secs(1))));
        let mut peek_buf = [0u8; 24];
        let err = peek_stream.try_peek(&mut peek_buf).await.unwrap_err();
        assert_eq!(err.kind(), io::ErrorKind::TimedOut);
    }

    #[tokio::test]
    async fn h2c_peek_disarms_timer_for_http1_and_keeps_it_for_h2() {
        let (_c1, s1) = tokio::io::duplex(64);
        let mut h1 = wrap_stream(Box::new(PeekableDuplex {
            inner: s1,
            peek_bytes: b"GET / HTTP/1.1\r\nHost: a\n".to_vec(),
        }));
        let mut buf = [0u8; PREFACE.len()];
        assert!(h1.try_peek(&mut buf).await.unwrap());
        assert!(h1.timer.is_none());

        let (_c2, s2) = tokio::io::duplex(64);
        let mut h2 = wrap_stream(Box::new(PeekableDuplex {
            inner: s2,
            peek_bytes: PREFACE.to_vec(),
        }));
        assert!(h2.try_peek(&mut buf).await.unwrap());
        assert!(h2.timer.is_some());
    }
}
