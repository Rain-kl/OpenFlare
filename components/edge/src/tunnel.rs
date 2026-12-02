use crate::{
    mesh::{route, Incoming, Mesh},
    runtime::tunnel_ingress::TunnelIngress,
};
use anyhow::{ensure, Context, Result};
use pingora::{
    connectors::L4Connect,
    protocols::l4::{
        socket::SocketAddr,
        stream::Stream,
        virt::{VirtualSockOpt, VirtualSocket, VirtualSocketStream},
    },
    Error,
};
use pingora_error::ErrorType::ConnectError;
use quinn::{Connection, RecvStream, SendStream};
use serde::{Deserialize, Serialize};
use std::{
    fmt, io,
    pin::Pin,
    task::{Context as TaskContext, Poll},
    time::Duration,
};
use tokio::{
    io::{self as aio, AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, ReadBuf},
    net::TcpStream,
    sync::Semaphore,
    time::{timeout_at, Instant},
};

pub(crate) const STREAM_PREFIX: u8 = 4;
const MAX_INTENT: usize = 4096;
const OPEN_TIMEOUT: Duration = Duration::from_secs(1);
const ACK: u8 = 1;

#[derive(Serialize, Deserialize)]
enum Purpose {
    #[serde(rename = "openflare-tunnel-v1")]
    Tunnel,
}

#[derive(Serialize, Deserialize)]
struct Intent {
    purpose: Purpose,
    path: route::Path,
    tunnel_id: u64,
    expires_ms: u64,
}

pub(crate) struct Ingress {
    runtime: std::sync::Arc<TunnelIngress>,
    streams: Semaphore,
}

impl Ingress {
    pub(crate) fn new(runtime: std::sync::Arc<TunnelIngress>) -> Self {
        Self {
            runtime,
            streams: Semaphore::new(32),
        }
    }

    pub(crate) async fn serve(&self, mesh: &Mesh, incoming: Incoming) -> Result<()> {
        let _permit = self
            .streams
            .try_acquire()
            .context("Tunnel stream capacity exhausted")?;
        let Incoming {
            peer,
            connection,
            send,
            mut receive,
            deadline,
            ..
        } = incoming;
        let message = timeout_at(deadline, async {
            let len = usize::from(receive.read_u16().await?);
            ensure!(
                (1..=MAX_INTENT).contains(&len),
                "invalid Tunnel intent length"
            );
            let mut message = vec![0; len];
            receive.read_exact(&mut message).await?;
            Ok::<_, anyhow::Error>(message)
        })
        .await??;
        let signed: route::Signed<Intent> = serde_json::from_slice(&message)?;
        let intent = &signed.intent;
        let remaining =
            Duration::from_millis(intent.expires_ms.saturating_sub(route::now_millis()));
        ensure!(
            intent.tunnel_id != 0 && !remaining.is_zero() && remaining <= 2 * OPEN_TIMEOUT,
            "expired or invalid Tunnel intent"
        );
        let deadline = Instant::now() + remaining.min(OPEN_TIMEOUT);
        let next = mesh.route_next(&peer, &connection, &intent.path, &signed, |edge| {
            edge.tunnel
        })?;
        let mut incoming = aio::join(receive, send);
        if let Some(next) = next {
            let mut outgoing = timeout_at(deadline, open(&next, &message)).await??;
            aio::copy_bidirectional(&mut incoming, &mut outgoing).await?;
            return Ok(());
        }
        let addresses = self.runtime.addresses(intent.tunnel_id).await;
        for address in addresses {
            if let Ok(Ok(mut local)) = timeout_at(deadline, TcpStream::connect(address)).await {
                timeout_at(deadline, incoming.write_u8(ACK)).await??;
                aio::copy_bidirectional(&mut incoming, &mut local).await?;
                return Ok(());
            }
        }
        anyhow::bail!("no verified connector for Tunnel")
    }
}

pub(crate) fn connector(mesh: &Mesh, target: &str, tunnel_id: u64) -> Option<Connector> {
    let targets = [target.to_owned()];
    let mut candidates = mesh.topology(|state| {
        state
            .peers()
            .flat_map(|(first, peer)| {
                state
                    .graph
                    .paths_to(
                        mesh.node_id(),
                        first,
                        &peer.connection_id,
                        &targets,
                        peer.connection.rtt(),
                        |edge| edge.tunnel,
                    )
                    .into_iter()
                    .map(|(cost, path)| (cost, path, peer.connection.clone()))
            })
            .collect::<Vec<_>>()
    })?;
    candidates.sort_unstable_by(|a, b| (a.0, &a.1.nodes).cmp(&(b.0, &b.1.nodes)));
    let expires_ms = route::now_millis() + OPEN_TIMEOUT.as_millis() as u64;
    let attempts: Vec<_> = candidates
        .into_iter()
        .filter_map(|(_, path, connection)| {
            let signed = mesh
                .sign(Intent {
                    purpose: Purpose::Tunnel,
                    path,
                    tunnel_id,
                    expires_ms,
                })
                .ok()?;
            let message = serde_json::to_vec(&signed).ok()?;
            Some((connection, message))
        })
        .collect();
    (!attempts.is_empty()).then_some(Connector { attempts })
}

async fn open(connection: &Connection, message: &[u8]) -> Result<Socket> {
    ensure!(
        (1..=MAX_INTENT).contains(&message.len()),
        "invalid Tunnel intent length"
    );
    let (mut send, receive) = connection.open_bi().await?;
    send.write_u8(STREAM_PREFIX).await?;
    send.write_u16(message.len() as u16).await?;
    send.write_all(message).await?;
    Ok(Socket(aio::join(receive, send)))
}

pub(crate) struct Connector {
    attempts: Vec<(Connection, Vec<u8>)>,
}

impl fmt::Debug for Connector {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("Tunnel mesh connector")
            .finish_non_exhaustive()
    }
}

#[async_trait::async_trait]
impl L4Connect for Connector {
    async fn connect(&self, _: &SocketAddr) -> pingora::Result<Stream> {
        let deadline = Instant::now() + OPEN_TIMEOUT;
        for (connection, message) in &self.attempts {
            let attempt_deadline = deadline.min(Instant::now() + OPEN_TIMEOUT / 2);
            let connected = timeout_at(attempt_deadline, async {
                let mut stream = open(connection, message).await?;
                ensure!(stream.read_u8().await? == ACK, "Tunnel stream was rejected");
                Ok::<_, anyhow::Error>(stream)
            })
            .await;
            if let Ok(Ok(stream)) = connected {
                return Ok(VirtualSocketStream::new(Box::new(stream)).into());
            }
        }
        Err(Error::explain(
            ConnectError,
            "no usable Mesh path to Tunnel",
        ))
    }
}

#[derive(Debug)]
struct Socket(aio::Join<RecvStream, SendStream>);

impl AsyncRead for Socket {
    fn poll_read(
        mut self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        Pin::new(&mut self.0).poll_read(cx, buf)
    }
}

impl AsyncWrite for Socket {
    fn poll_write(
        mut self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &[u8],
    ) -> Poll<io::Result<usize>> {
        Pin::new(&mut self.0).poll_write(cx, buf)
    }

    fn poll_flush(mut self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.0).poll_flush(cx)
    }

    fn poll_shutdown(mut self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.0).poll_shutdown(cx)
    }
}

impl VirtualSocket for Socket {
    fn set_socket_option(&self, _: VirtualSockOpt) -> io::Result<()> {
        Ok(())
    }
}
