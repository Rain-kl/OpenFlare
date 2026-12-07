use crate::runtime::tunnel_ingress::TunnelIngress;
use anyhow::{ensure, Context, Result};
use openflare_mesh::{
    proxy_quic_bidirectional, random_nonce, Capability, ChannelKind, IncomingRelay, Mesh,
    RelayStream, RouteCandidate, RouteFilter, RouteHeader, SignedEnvelope,
};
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
use quinn::{RecvStream, SendStream};
use serde::{Deserialize, Serialize};
use std::{
    fmt, io,
    pin::Pin,
    sync::Arc,
    task::{Context as TaskContext, Poll},
    time::Duration,
};
use tokio::{
    io::{self as aio, AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, ReadBuf},
    net::TcpStream,
    sync::{OwnedSemaphorePermit, Semaphore},
    time::{timeout_at, Instant},
};

pub(crate) const STREAM_PREFIX: u8 = 4;
const MAX_INTENT: usize = 4096;
const OPEN_TIMEOUT: Duration = Duration::from_secs(1);
const RELAY_IDLE_TIMEOUT: Duration = Duration::from_secs(90);
const RELAY_MAX_LIFETIME: Duration = Duration::from_secs(3600);
const ACK: u8 = 1;
const ROUTE_PURPOSE: &str = "openflare-tunnel-v1";

#[derive(Serialize, Deserialize)]
struct Intent {
    header: RouteHeader,
    tunnel_id: u64,
}

pub(crate) struct Ingress {
    runtime: Arc<TunnelIngress>,
    streams: Semaphore,
}

impl Ingress {
    pub(crate) fn new(runtime: Arc<TunnelIngress>) -> Self {
        Self {
            runtime,
            streams: Semaphore::new(32),
        }
    }

    pub(crate) async fn serve(&self, mesh: &Mesh, relay: IncomingRelay) -> Result<()> {
        let _permit = self
            .streams
            .try_acquire()
            .context("Tunnel stream capacity exhausted")?;
        let IncomingRelay {
            peer_id,
            mut send,
            mut recv,
            deadline,
            ..
        } = relay;
        let message = timeout_at(deadline, async {
            let len = usize::from(recv.read_u16().await?);
            ensure!(
                (1..=MAX_INTENT).contains(&len),
                "invalid Tunnel intent length"
            );
            let mut message = vec![0; len];
            recv.read_exact(&mut message).await?;
            Ok::<_, anyhow::Error>(message)
        })
        .await??;

        let envelope: SignedEnvelope = serde_json::from_slice(&message)?;
        let intent: Intent = serde_json::from_slice(&envelope.raw_payload)?;
        ensure!(intent.tunnel_id != 0, "invalid Tunnel id");
        let (next_hop, remaining) = mesh.verify_and_advance(
            &peer_id,
            &intent.header,
            &envelope,
            ROUTE_PURPOSE,
            Capability::Tunnel,
            2 * OPEN_TIMEOUT,
        )?;
        let open_deadline = Instant::now() + remaining.min(OPEN_TIMEOUT);

        if let Some(next_hop) = next_hop {
            let outgoing = timeout_at(
                open_deadline,
                open_relay_intent(mesh, &next_hop, &message, OPEN_TIMEOUT),
            )
            .await??;
            let (out_send, out_recv, _relay_permit) = outgoing.into_parts();
            let bridge = aio::join(out_recv, out_send);
            proxy_quic_bidirectional(send, recv, bridge, RELAY_IDLE_TIMEOUT, RELAY_MAX_LIFETIME)
                .await?;
            return Ok(());
        }

        let addresses = self.runtime.addresses(intent.tunnel_id).await;
        for address in addresses {
            if let Ok(Ok(local)) = timeout_at(open_deadline, TcpStream::connect(address)).await {
                // Best-effort low-latency TCP forwarding for tunnel relay streams.
                let _ = local.set_nodelay(true);
                timeout_at(open_deadline, send.write_u8(ACK)).await??;
                proxy_quic_bidirectional(send, recv, local, RELAY_IDLE_TIMEOUT, RELAY_MAX_LIFETIME)
                    .await?;
                return Ok(());
            }
        }
        anyhow::bail!("no verified connector for Tunnel")
    }
}

pub(crate) fn connector(mesh: &Arc<Mesh>, target: &str, tunnel_id: u64) -> Option<Connector> {
    let routes = mesh
        .select_routes(&RouteFilter {
            channel: ChannelKind::TunnelRelay,
            targets: Some(vec![target.to_owned()]),
            max_rtt: None,
            max_hops: 3,
            required_capability: Some(Capability::Tunnel),
        })
        .ok()?;
    (!routes.is_empty()).then_some(Connector {
        mesh: mesh.clone(),
        routes,
        tunnel_id,
    })
}

async fn open_relay_intent(
    mesh: &Mesh,
    first_hop: &str,
    message: &[u8],
    timeout_budget: Duration,
) -> Result<RelayStream> {
    ensure!(
        (1..=MAX_INTENT).contains(&message.len()),
        "invalid Tunnel intent length"
    );
    let mut relay = mesh
        .open_relay(first_hop, ChannelKind::TunnelRelay, STREAM_PREFIX, timeout_budget)
        .await?;
    relay.send.write_u16(message.len() as u16).await?;
    relay.send.write_all(message).await?;
    Ok(relay)
}

pub(crate) struct Connector {
    mesh: Arc<Mesh>,
    routes: Vec<RouteCandidate>,
    tunnel_id: u64,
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
        for route in &self.routes {
            let Ok(envelope) = self.mesh.sign_envelope(&Intent {
                header: RouteHeader {
                    purpose: ROUTE_PURPOSE.to_owned(),
                    path: route.path.clone(),
                    nonce: random_nonce(),
                    ttl_ms: OPEN_TIMEOUT.as_millis() as u32,
                },
                tunnel_id: self.tunnel_id,
            }) else {
                continue;
            };
            let Ok(message) = serde_json::to_vec(&envelope) else {
                continue;
            };
            let attempt_deadline = deadline.min(Instant::now() + OPEN_TIMEOUT / 2);
            let connected = timeout_at(attempt_deadline, async {
                let relay =
                    open_relay_intent(&self.mesh, &route.first_hop, &message, OPEN_TIMEOUT / 2)
                        .await?;
                let (send, recv, permit) = relay.into_parts();
                let mut stream = Socket {
                    io: aio::join(recv, send),
                    _permit: permit,
                };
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
struct Socket {
    io: aio::Join<RecvStream, SendStream>,
    _permit: Option<OwnedSemaphorePermit>,
}

impl AsyncRead for Socket {
    fn poll_read(
        mut self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        Pin::new(&mut self.io).poll_read(cx, buf)
    }
}

impl AsyncWrite for Socket {
    fn poll_write(
        mut self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &[u8],
    ) -> Poll<io::Result<usize>> {
        Pin::new(&mut self.io).poll_write(cx, buf)
    }

    fn poll_flush(mut self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.io).poll_flush(cx)
    }

    fn poll_shutdown(mut self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.io).poll_shutdown(cx)
    }
}

impl VirtualSocket for Socket {
    fn set_socket_option(&self, _: VirtualSockOpt) -> io::Result<()> {
        Ok(())
    }
}
