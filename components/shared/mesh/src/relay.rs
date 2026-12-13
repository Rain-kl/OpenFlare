use futures_util::{stream, FutureExt, Stream, TryStreamExt};
use quinn::{RecvStream, SendStream};
use std::{io, time::Duration};
use tokio::{
    io::{self as aio, AsyncBufReadExt, AsyncRead, AsyncWrite, AsyncWriteExt},
    time::{sleep, Instant},
};

/// Keep the pending write in the stream: selecting a different event must never
/// cancel a partially written chunk or start another read in this direction.
fn copy_chunks<R, W>(reader: R, writer: W) -> impl Stream<Item = io::Result<u64>>
where
    R: AsyncRead + Unpin,
    W: AsyncWrite + Unpin,
{
    let reader = aio::BufReader::with_capacity(16 * 1024, reader);
    stream::try_unfold((reader, writer), |(mut reader, mut writer)| async move {
        let buf = reader.fill_buf().await?;
        if buf.is_empty() {
            writer.shutdown().await?;
            return Ok(None);
        }
        let n = writer.write(buf).await?;
        if n == 0 {
            return Err(io::ErrorKind::WriteZero.into());
        }
        if n == buf.len() {
            writer.flush().await?;
        }
        // Even a partial write is activity. Leave the unsent suffix in the reader.
        reader.consume(n);
        Ok(Some((n as u64, (reader, writer))))
    })
}

/// Relay a QUIC pair to a local socket or the next hop. A FIN closes only that
/// direction; an explicit STOP_SENDING cancels both, including any pending write.
pub async fn proxy_quic_bidirectional<B>(
    mut send: SendStream,
    recv: RecvStream,
    local: B,
    idle_timeout: Duration,
    max_lifetime: Duration,
) -> io::Result<(u64, u64)>
where
    B: AsyncRead + AsyncWrite + Unpin,
{
    let (local_read, local_write) = aio::split(local);
    let stopped = send.stopped().fuse();
    let lifetime = sleep(max_lifetime);
    let idle = sleep(idle_timeout);
    tokio::pin!(stopped, lifetime, idle);

    let timeout = {
        // Round-robin across ready directions, even when one of them is always writable.
        let progress = stream::select(
            copy_chunks(recv, local_write).map_ok(|n| (n, 0)),
            copy_chunks(local_read, &mut send).map_ok(|n| (0, n)),
        );
        tokio::pin!(progress);
        let mut bytes = (0, 0);
        loop {
            tokio::select! {
                biased;
                _ = &mut lifetime => break "relay max lifetime elapsed",
                _ = &mut idle => break "relay idle timeout",
                reason = &mut stopped => {
                    // None acknowledges our FIN; the peer may still be uploading.
                    if reason?.is_some() {
                        return Ok(bytes);
                    }
                }
                next = progress.try_next() => {
                    let Some((to_local, to_quic)) = next? else {
                        return Ok(bytes);
                    };
                    bytes.0 += to_local;
                    bytes.1 += to_quic;
                    idle.as_mut().reset(Instant::now() + idle_timeout);
                }
            }
        }
    };
    let _ = send.reset(0u32.into());
    Err(io::Error::new(io::ErrorKind::TimedOut, timeout))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{identity::NodeIdentity, ChannelKind};
    use std::net::{Ipv4Addr, SocketAddr};
    use tokio::{io::AsyncReadExt, time::timeout};

    const WAIT: Duration = Duration::from_secs(2);
    const LIMIT: Duration = Duration::from_secs(60);

    async fn pair(data: &[u8]) -> ((SendStream, RecvStream), (SendStream, RecvStream)) {
        let a = NodeIdentity::generate("a").unwrap();
        let b = NodeIdentity::generate("b").unwrap();
        let server_config = b
            .quic_server_config([a.cert_der().to_vec().into()].into_iter())
            .unwrap();
        let client_config = a
            .quic_client_config(b.cert_der(), ChannelKind::ComputeRelay)
            .unwrap();
        let addr = SocketAddr::from((Ipv4Addr::LOCALHOST, 0));
        let server = quinn::Endpoint::server(server_config, addr).unwrap();
        let client = quinn::Endpoint::client(addr).unwrap();
        let connect = client
            .connect_with(
                client_config,
                server.local_addr().unwrap(),
                crate::identity::SERVER_NAME,
            )
            .unwrap();
        let (client, server) =
            tokio::join!(connect, async { server.accept().await.unwrap().await });
        let (mut tx, rx) = client.unwrap().open_bi().await.unwrap();
        tx.write_all(data).await.unwrap();
        ((tx, rx), server.unwrap().accept_bi().await.unwrap())
    }

    #[tokio::test]
    async fn relay_envelope_at_limit_preserves_signature_and_following_data() {
        use crate::{IncomingRelay, SignedEnvelope};
        use prost::Message;

        let origin = NodeIdentity::generate("origin").unwrap();
        let sign = |text: &str| {
            SignedEnvelope::sign(&origin, &text)
                .unwrap()
                .encode_to_vec()
        };
        let mut text = "a".repeat(4096);
        let overhead = sign(&text).len() - text.len();
        text.truncate(4096 - overhead);
        let message = sign(&text);
        assert_eq!(message.len(), 4096);
        let mut wire = 4096u16.to_be_bytes().to_vec();
        wire.extend_from_slice(&message);
        wire.push(b'!');
        let (_client, (send, recv)) = pair(&wire).await;
        let mut relay = IncomingRelay {
            peer_id: "a".into(),
            channel: ChannelKind::ComputeRelay,
            prefix: 1,
            send,
            recv,
            deadline: Instant::now() + WAIT,
        };
        let (frame, envelope) = relay.read_envelope().await.unwrap();
        assert_eq!(frame, message);
        for field in [
            &envelope.raw_payload,
            &envelope.certificate,
            &envelope.signature,
        ] {
            assert!(frame.as_ptr_range().contains(&field.as_ptr()));
        }
        let decoded: String = envelope
            .decode_and_verify("origin", Some(origin.cert_sha256()))
            .unwrap();
        assert_eq!(decoded, text);
        assert_eq!(relay.recv.read_u8().await.unwrap(), b'!');
    }

    #[tokio::test]
    async fn stalled_write_allows_reply_and_stop_sending() {
        let ((_tx, mut rx), (send, recv)) = pair(b"upload").await;
        let (mut local, socket) = aio::duplex(1);
        let relay = tokio::spawn(proxy_quic_bidirectional(send, recv, socket, LIMIT, LIMIT));

        // After consuming just one byte, the rest of the upload cannot fit.
        assert_eq!(local.read_u8().await.unwrap(), b'u');
        local.write_all(b"!").await.unwrap();
        assert_eq!(timeout(WAIT, rx.read_u8()).await.unwrap().unwrap(), b'!');
        rx.stop(0u32.into()).unwrap();
        let (_, sent) = timeout(WAIT, relay).await.unwrap().unwrap().unwrap();
        assert_eq!(sent, 1);
    }

    #[tokio::test]
    async fn acknowledged_fin_keeps_the_upload_open() {
        let ((mut tx, mut rx), (send, recv)) = pair(b"a").await;
        let acknowledged = send.stopped();
        let (mut local, socket) = aio::duplex(8);
        let relay = tokio::spawn(proxy_quic_bidirectional(send, recv, socket, LIMIT, LIMIT));

        local.shutdown().await.unwrap();
        assert!(rx.read_to_end(1).await.unwrap().is_empty());
        assert_eq!(timeout(WAIT, acknowledged).await.unwrap().unwrap(), None);
        tx.write_all(b"bc").await.unwrap();
        tx.finish().unwrap();
        let mut received = Vec::new();
        timeout(WAIT, local.read_to_end(&mut received))
            .await
            .unwrap()
            .unwrap();
        assert_eq!(received, b"abc");
        assert_eq!(relay.await.unwrap().unwrap(), (3, 0));
    }

    #[tokio::test]
    async fn partial_writes_report_progress_without_replaying_the_prefix() {
        let (mut local, socket) = aio::duplex(1);
        let progress = copy_chunks(&b"abc"[..], socket);
        tokio::pin!(progress);
        for byte in b"abc" {
            assert_eq!(
                timeout(WAIT, progress.try_next()).await.unwrap().unwrap(),
                Some(1)
            );
            assert_eq!(local.read_u8().await.unwrap(), *byte);
        }
        assert_eq!(progress.try_next().await.unwrap(), None);
    }

    #[tokio::test]
    async fn idle_and_lifetime_still_bound_stalled_writes() {
        let short = Duration::from_millis(75);
        for (idle, lifetime, reason) in [
            (short, LIMIT, "relay idle timeout"),
            (LIMIT, short, "relay max lifetime elapsed"),
        ] {
            let (_client, (send, recv)) = pair(b"upload").await;
            let (_local, socket) = aio::duplex(1);
            let error = timeout(
                WAIT,
                proxy_quic_bidirectional(send, recv, socket, idle, lifetime),
            )
            .await
            .unwrap()
            .unwrap_err();
            assert_eq!(error.kind(), io::ErrorKind::TimedOut);
            assert_eq!(error.to_string(), reason);
        }
    }
}
