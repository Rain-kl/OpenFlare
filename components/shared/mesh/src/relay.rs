use quinn::{RecvStream, SendStream};
use std::{
    io,
    time::Duration,
};
use tokio::{
    io::{self as aio, AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt},
    time::Instant,
};

/// Relays bytes bidirectionally between a QUIC stream pair and any local `AsyncRead + AsyncWrite`
/// (or another QUIC stream) while monitoring QUIC `STOP_SENDING`, per-activity idle timeout, and max lifetime.
///
/// Unlike `tokio::io::copy_bidirectional`, when the remote QUIC peer drops its stream (triggering
/// `STOP_SENDING`), both directions terminate promptly so local sockets and permits never leak.
pub async fn proxy_quic_bidirectional<B>(
    mut send: SendStream,
    mut recv: RecvStream,
    local: B,
    idle_timeout: Duration,
    max_lifetime: Duration,
) -> io::Result<(u64, u64)>
where
    B: AsyncRead + AsyncWrite + Unpin,
{
    let (mut local_read, mut local_write) = aio::split(local);
    let deadline = Instant::now() + max_lifetime;
    let lifetime_sleep = tokio::time::sleep_until(deadline);
    tokio::pin!(lifetime_sleep);

    let mut to_local_buf = vec![0u8; 16 * 1024];
    let mut to_quic_buf = vec![0u8; 16 * 1024];
    let mut to_local_bytes = 0u64;
    let mut to_quic_bytes = 0u64;
    let mut quic_eof = false;
    let mut local_eof = false;

    loop {
        if quic_eof && local_eof {
            return Ok((to_local_bytes, to_quic_bytes));
        }
        let idle = tokio::time::sleep(idle_timeout);
        tokio::select! {
            _ = &mut lifetime_sleep => {
                let _ = send.reset(0u32.into());
                return Err(io::Error::new(io::ErrorKind::TimedOut, "relay max lifetime elapsed"));
            }
            _ = idle => {
                let _ = send.reset(0u32.into());
                return Err(io::Error::new(io::ErrorKind::TimedOut, "relay idle timeout"));
            }
            stopped = send.stopped() => {
                // Remote canceled or stopped reading — immediately abort both directions.
                let _ = recv.stop(0u32.into());
                let _ = stopped;
                return Ok((to_local_bytes, to_quic_bytes));
            }
            read = recv.read(&mut to_local_buf), if !quic_eof => {
                match read.map_err(io::Error::other)? {
                    Some(0) => {}
                    Some(n) => {
                        local_write.write_all(&to_local_buf[..n]).await?;
                        local_write.flush().await?;
                        to_local_bytes += n as u64;
                    }
                    None => {
                        quic_eof = true;
                        let _ = local_write.shutdown().await;
                    }
                }
            }
            read = local_read.read(&mut to_quic_buf), if !local_eof => {
                let n = read?;
                if n == 0 {
                    local_eof = true;
                    let _ = send.finish();
                } else {
                    send.write_all(&to_quic_buf[..n]).await.map_err(io::Error::other)?;
                    to_quic_bytes += n as u64;
                }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::identity::{NodeIdentity, PeerEntry};
    use std::net::{Ipv4Addr, SocketAddr};
    use std::sync::Arc;
    use tokio::time::timeout;

    #[tokio::test]
    async fn stop_sending_unblocks_and_terminates_stalled_local_relay() {
        let id_a = NodeIdentity::generate("a").unwrap();
        let id_b = NodeIdentity::generate("b").unwrap();

        let server_cfg = id_b
            .quic_server_config(
                [rustls::pki_types::CertificateDer::from(id_a.cert_der().to_vec())].into_iter(),
            )
            .unwrap();
        let client_cfg = id_a
            .quic_client_config(id_b.cert_der(), crate::transport::ChannelKind::ComputeRelay)
            .unwrap();

        let ep_b = quinn::Endpoint::server(
            server_cfg,
            SocketAddr::from((Ipv4Addr::LOCALHOST, 0)),
        )
        .unwrap();
        let port_b = ep_b.local_addr().unwrap().port();
        let ep_a =
            quinn::Endpoint::client(SocketAddr::from((Ipv4Addr::LOCALHOST, 0))).unwrap();

        let accept_task = tokio::spawn(async move {
            let incoming = ep_b.accept().await.unwrap();
            let conn = incoming.await.unwrap();
            let (send, recv) = conn.accept_bi().await.unwrap();
            // Hung local duplex stream that never sends bytes or EOF.
            let (_hang_a, hang_b) = aio::duplex(1024);
            let _hold = Arc::new(_hang_a);
            proxy_quic_bidirectional(
                send,
                recv,
                hang_b,
                Duration::from_secs(60),
                Duration::from_secs(60),
            )
            .await
        });

        let conn_a = ep_a
            .connect_with(
                client_cfg,
                SocketAddr::from((Ipv4Addr::LOCALHOST, port_b)),
                crate::identity::SERVER_NAME,
            )
            .unwrap()
            .await
            .unwrap();
        let (mut send_a, recv_a) = conn_a.open_bi().await.unwrap();
        send_a.write_all(b"hi").await.unwrap();

        // Simulate caller cancellation by dropping both halves!
        tokio::time::sleep(Duration::from_millis(30)).await;
        drop(send_a);
        drop(recv_a);

        // Server relay MUST exit promptly instead of waiting 60s!
        let result = timeout(Duration::from_secs(2), accept_task)
            .await
            .expect("STOP_SENDING must terminate stalled relay promptly")
            .unwrap();
        let _ = result;
        let _ = PeerEntry {
            node_id: "x".into(),
            address: "1.1.1.1:1".parse().unwrap(),
            certificate: id_a.cert_base64().to_owned(),
            grpc_address: None,
        };
    }
}
