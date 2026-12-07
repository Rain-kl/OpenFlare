use crate::{
    control::compute_routing::{RemotePath, RemoteRoute, RemoteRoutes},
    runtime::tunnel_ingress::TunnelIngress,
};
use anyhow::{ensure, Context, Result};
use openflare_compute_call::{DEPLOYMENT_HEADER, GRANT_HEADER, NODE_HEADER};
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
    future::Future,
    io,
    pin::Pin,
    sync::Arc,
    task::{Context as TaskContext, Poll},
    time::Duration,
};
use tokio::{
    io::{self as aio, AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, ReadBuf},
    net::{TcpStream, UnixStream},
    sync::{OwnedSemaphorePermit, Semaphore},
    time::{timeout, timeout_at, Instant, Sleep},
};

pub(crate) const STREAM_PREFIX: u8 = 0;
const MAX_STREAMS: usize = 8;
const OPEN_TIMEOUT: Duration = Duration::from_millis(750);
const RELAY_IDLE_TIMEOUT: Duration = Duration::from_secs(60);
const MAX_INTENT: usize = 4096;
const ACCEPTED: u8 = 1;
const ROUTE_PURPOSE: &str = "openflare-ofc-compute-v1";

#[derive(Deserialize, Serialize)]
struct Intent {
    header: RouteHeader,
    project: u64,
    deployment: u64,
    node: u64,
    grant: String,
}

#[derive(Clone, Debug)]
pub(crate) struct Hop {
    pub(crate) cost: Duration,
    route: RouteCandidate,
}

impl PartialEq for Hop {
    fn eq(&self, other: &Self) -> bool {
        self.route.path == other.route.path
    }
}

impl Eq for Hop {}

impl std::fmt::Display for Hop {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "Edge {}", self.route.path.join(" -> "))
    }
}

pub(crate) fn paths(mesh: &Mesh, target: &RemotePath) -> Vec<Hop> {
    if target.mesh_peers.is_empty() {
        return Vec::new();
    }
    let Ok(candidates) = mesh.select_routes(&RouteFilter {
        channel: ChannelKind::ComputeRelay,
        targets: Some(target.mesh_peers.clone()),
        max_rtt: None,
        max_hops: 3,
        required_capability: Some(Capability::Compute),
    }) else {
        return Vec::new();
    };
    let mut hops: Vec<Hop> = candidates
        .into_iter()
        .map(|route| {
            let attachment_rtt = route
                .path
                .last()
                .and_then(|peer| target.mesh_peer_rtt_ms.get(peer))
                .copied()
                .unwrap_or_default();
            Hop {
                cost: route
                    .estimated_rtt
                    .saturating_add(Duration::from_millis(attachment_rtt)),
                route,
            }
        })
        .collect();
    hops.sort_unstable_by(|a, b| (a.cost, &a.route.path).cmp(&(b.cost, &b.route.path)));
    hops
}

pub(crate) fn connector(
    mesh: &Arc<Mesh>,
    hop: &Hop,
    route: &RemoteRoute,
    target: &RemotePath,
    budget: Duration,
    confirm_before_send: bool,
) -> Result<impl L4Connect + Send + Sync + use<>> {
    let budget = budget.min(OPEN_TIMEOUT);
    let intent = Intent {
        header: RouteHeader {
            purpose: ROUTE_PURPOSE.to_owned(),
            path: hop.route.path.clone(),
            nonce: random_nonce(),
            ttl_ms: budget.as_millis().min(u32::MAX as u128) as u32,
        },
        project: route.project_id(),
        deployment: target.deployment_id,
        node: target.node_id,
        grant: target.grant.clone(),
    };
    let envelope = mesh.sign_envelope(&intent)?;
    Ok(Connector {
        mesh: mesh.clone(),
        first_hop: hop.route.first_hop.clone(),
        message: serde_json::to_vec(&envelope)?,
        budget,
        confirm_before_send,
    })
}

pub(crate) struct Ingress {
    routes: RemoteRoutes,
    attachments: Option<Arc<TunnelIngress>>,
    streams: Semaphore,
}

impl Ingress {
    pub(crate) fn new(routes: RemoteRoutes, attachments: Option<Arc<TunnelIngress>>) -> Self {
        Self {
            routes,
            attachments,
            streams: Semaphore::new(MAX_STREAMS),
        }
    }

    pub(crate) async fn serve(&self, mesh: &Mesh, relay: IncomingRelay) -> Result<()> {
        let IncomingRelay {
            peer_id,
            mut send,
            mut recv,
            deadline,
            ..
        } = relay;
        let _permit = self
            .streams
            .try_acquire()
            .context("Edge Compute capacity exhausted")?;
        let message = timeout_at(deadline, async {
            let len = usize::from(recv.read_u16().await?);
            ensure!(
                (1..=MAX_INTENT).contains(&len),
                "invalid Edge Compute intent length"
            );
            let mut message = vec![0; len];
            recv.read_exact(&mut message).await?;
            Ok::<_, anyhow::Error>(message)
        })
        .await??;

        let envelope: SignedEnvelope = serde_json::from_slice(&message)?;
        let intent: Intent = serde_json::from_slice(&envelope.raw_payload)?;
        let (next_hop, remaining_ttl) = mesh.verify_and_advance(
            &peer_id,
            &intent.header,
            &envelope,
            ROUTE_PURPOSE,
            Capability::Compute,
            OPEN_TIMEOUT,
        )?;
        let budget = remaining_ttl.min(OPEN_TIMEOUT);

        if let Some(next_hop) = next_hop {
            // Forward the envelope untouched so downstream hops verify the origin Ed25519 signature.
            let outgoing = timeout(
                budget,
                open_relay_intent(mesh, &next_hop, &message, budget),
            )
            .await??;
            let (out_send, out_recv, _relay_permit) = outgoing.into_parts();
            let bridge = aio::join(out_recv, out_send);
            proxy_quic_bidirectional(send, recv, bridge, RELAY_IDLE_TIMEOUT, budget.max(Duration::from_secs(30))).await?;
            return Ok(());
        }

        let mut headers = http::HeaderMap::new();
        headers.insert(NODE_HEADER, intent.node.into());
        headers.insert(DEPLOYMENT_HEADER, intent.deployment.into());
        headers.insert(GRANT_HEADER, intent.grant.parse()?);
        if let Some((socket, verifier)) =
            self.routes
                .mesh_export(intent.project, intent.deployment, intent.node)
        {
            ensure!(
                verifier.authorize(&headers) == Some(intent.deployment),
                "Edge Compute grant is invalid"
            );
            if let Ok(Ok(local)) = timeout(budget, UnixStream::connect(socket.as_ref())).await {
                timeout(budget, send.write_u8(ACCEPTED)).await??;
                proxy_quic_bidirectional(
                    send,
                    recv,
                    local,
                    RELAY_IDLE_TIMEOUT,
                    Duration::from_secs(120),
                )
                .await?;
                return Ok(());
            }
        }
        ensure!(
            self.routes
                .can_export_attachment(intent.project, intent.deployment, intent.node),
            "Edge Compute deployment is unavailable on this Edge"
        );
        let attachment = self
            .attachments
            .as_ref()
            .context("Compute Edge attachment is unavailable")?;
        let (address, verifier) = attachment
            .compute_endpoint(intent.node)
            .await
            .context("Compute Edge attachment is offline")?;
        ensure!(
            verifier.authorize(&headers) == Some(intent.deployment),
            "Edge Compute grant is invalid"
        );
        let connector = timeout(budget, TcpStream::connect(address)).await??;
        connector.set_nodelay(true)?;
        timeout(budget, send.write_u8(ACCEPTED)).await??;
        proxy_quic_bidirectional(
            send,
            recv,
            connector,
            RELAY_IDLE_TIMEOUT,
            Duration::from_secs(120),
        )
        .await?;
        Ok(())
    }
}

async fn open_relay_intent(
    mesh: &Mesh,
    first_hop: &str,
    message: &[u8],
    timeout_budget: Duration,
) -> Result<RelayStream> {
    ensure!(
        (1..=MAX_INTENT).contains(&message.len()),
        "invalid Edge Compute intent length"
    );
    let mut relay = mesh
        .open_relay(first_hop, ChannelKind::ComputeRelay, STREAM_PREFIX, timeout_budget)
        .await?;
    relay.send.write_u16(message.len() as u16).await?;
    relay.send.write_all(message).await?;
    Ok(relay)
}

struct Connector {
    mesh: Arc<Mesh>,
    first_hop: String,
    message: Vec<u8>,
    budget: Duration,
    confirm_before_send: bool,
}

impl std::fmt::Debug for Connector {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Edge Compute connector")
            .finish_non_exhaustive()
    }
}

#[async_trait::async_trait]
impl L4Connect for Connector {
    async fn connect(&self, _: &SocketAddr) -> pingora::Result<Stream> {
        let deadline = Instant::now() + self.budget;
        let (mut stream, permit) = timeout_at(deadline, async {
            let relay = open_relay_intent(&self.mesh, &self.first_hop, &self.message, self.budget)
                .await?;
            let (send, recv, permit) = relay.into_parts();
            let mut stream = aio::join(recv, send);
            if self.confirm_before_send {
                ensure!(
                    stream.read_u8().await? == ACCEPTED,
                    "Edge Compute stream was not accepted"
                );
            }
            Ok::<_, anyhow::Error>((stream, permit))
        })
        .await
        .context("Edge Compute connection timed out")
        .and_then(|result| result)
        .map_err(|error| {
            Error::because(ConnectError, "connect to Compute over Edge mesh", error)
        })?;
        // Dummy read check removed; stream carries joined Recv/Send halves + relay permit.
        let _ = &mut stream;
        let stream = QuicStream {
            io: stream,
            _permit: permit,
            acceptance_deadline: (!self.confirm_before_send)
                .then(|| Box::pin(tokio::time::sleep_until(deadline))),
        };
        Ok(VirtualSocketStream::new(Box::new(stream)).into())
    }
}

#[derive(Debug)]
struct QuicStream {
    io: aio::Join<RecvStream, SendStream>,
    _permit: Option<OwnedSemaphorePermit>,
    acceptance_deadline: Option<Pin<Box<Sleep>>>,
}

#[derive(Debug)]
struct AcceptanceError(io::Error);

impl std::fmt::Display for AcceptanceError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "Edge Compute stream was not accepted: {}", self.0)
    }
}

impl std::error::Error for AcceptanceError {}

fn acceptance_error(error: io::Error) -> io::Error {
    io::Error::new(error.kind(), AcceptanceError(error))
}

pub(crate) fn admission_failed(error: &Error) -> bool {
    error
        .root_cause()
        .downcast_ref::<io::Error>()
        .and_then(io::Error::get_ref)
        .is_some_and(|cause| cause.is::<AcceptanceError>())
}

impl AsyncRead for QuicStream {
    fn poll_read(
        self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        if buf.remaining() == 0 {
            return Poll::Ready(Ok(()));
        }
        let stream = self.get_mut();
        if let Some(deadline) = &mut stream.acceptance_deadline {
            // HTTP writes can proceed while this read waits for the terminal hop.
            let mut byte = [0];
            let mut ack = ReadBuf::new(&mut byte);
            match Pin::new(&mut stream.io).poll_read(cx, &mut ack) {
                Poll::Pending if deadline.as_mut().poll(cx).is_pending() => return Poll::Pending,
                Poll::Pending => {
                    return Poll::Ready(Err(acceptance_error(io::ErrorKind::TimedOut.into())));
                }
                Poll::Ready(Err(error)) => return Poll::Ready(Err(acceptance_error(error))),
                Poll::Ready(Ok(())) if ack.filled() != [ACCEPTED] => {
                    return Poll::Ready(Err(acceptance_error(
                        io::ErrorKind::ConnectionRefused.into(),
                    )));
                }
                Poll::Ready(Ok(())) => stream.acceptance_deadline = None,
            }
        }
        Pin::new(&mut stream.io).poll_read(cx, buf)
    }
}

impl AsyncWrite for QuicStream {
    fn poll_write(
        self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &[u8],
    ) -> Poll<io::Result<usize>> {
        let stream = self.get_mut();
        let result = Pin::new(&mut stream.io).poll_write(cx, buf);
        if stream.acceptance_deadline.is_some() {
            return result.map_err(acceptance_error);
        }
        result
    }

    fn poll_flush(self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.get_mut().io).poll_flush(cx)
    }

    fn poll_shutdown(self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.get_mut().io).poll_shutdown(cx)
    }
}

impl VirtualSocket for QuicStream {
    fn set_socket_option(&self, _: VirtualSockOpt) -> io::Result<()> {
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::control::compute_routing::{RemoteRoute, RemoteRoutes};
    use base64::{engine::general_purpose::URL_SAFE_NO_PAD, Engine};
    use openflare_mesh::{
        peer_entry_for_test, LsdbEdge, LsdbSnapshot, MeshConfig, NoopRpcHandler, RelayHandler,
        TransportKind,
    };
    use openssl::{pkey::PKey, sign::Signer};
    use pingora::{connectors::http::v1, upstreams::peer::HttpPeer};
    use serde_json::json;
    use std::{
        sync::{
            atomic::{AtomicBool, Ordering},
            Arc,
        },
        time::{SystemTime, UNIX_EPOCH},
    };
    use tokio::net::UnixListener;

    #[tokio::test]
    async fn mesh_compute_reaches_a_unix_executor_via_the_shortest_route() -> Result<()> {
        let dir = tempfile::tempdir()?;
        let socket = dir.path().join("exec.sock");
        let listener = UnixListener::bind(&socket)?;
        let routes = RemoteRoutes::default();
        let cfg = MeshConfig {
            cache_transport: TransportKind::Quic,
            compute_transport: TransportKind::Quic,
            tunnel_transport: TransportKind::Quic,
            bind_grpc: false,
            bind_quic: true,
        };
        let a = Mesh::bind("a", 0, cfg.clone())?;
        let b = Mesh::bind("b", 0, cfg.clone())?;
        let c = Mesh::bind("c", 0, cfg)?;

        let wait_for_request = Arc::new(AtomicBool::new(false));
        struct ComputeHandler(Arc<Mesh>, Ingress, Arc<AtomicBool>);
        #[async_trait::async_trait]
        impl RelayHandler for ComputeHandler {
            async fn handle_relay(&self, mut relay: IncomingRelay) -> Result<()> {
                ensure!(relay.prefix == STREAM_PREFIX, "unexpected stream");
                if self.0.node_id() == "c" && self.2.load(Ordering::Relaxed) {
                    let len = relay.recv.read_u16().await?;
                    let mut message = vec![0; len.into()];
                    relay.recv.read_exact(&mut message).await?;
                    let mut request = Vec::new();
                    while !request.ends_with(b"\r\n\r\nhello") {
                        request.push(relay.recv.read_u8().await?);
                    }
                    ensure!(request.starts_with(b"POST /compute?test=1 HTTP/1.1\r\n"));
                    relay.send.write_u8(ACCEPTED).await?;
                    relay.send.write_all(RESPONSE).await?;
                    let _ = relay.send.finish();
                    return Ok(());
                }
                self.1.serve(&self.0, relay).await
            }
        }
        const RESPONSE: &[u8] =
            b"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nworld";

        let mut running = tokio::task::JoinSet::new();
        for (node, neighbors) in [(&a, [&b, &c]), (&b, [&a, &c]), (&c, [&a, &b])] {
            let entries = neighbors
                .into_iter()
                .map(|peer| peer_entry_for_test(peer))
                .collect::<Result<Vec<_>>>()?;
            node.reconcile_peers(entries).await?;
            let handler = Arc::new(ComputeHandler(
                node.clone(),
                Ingress::new(routes.clone(), None),
                wait_for_request.clone(),
            ));
            running.spawn(node.clone().run(Arc::new(NoopRpcHandler), handler));
        }

        // Wait for direct QUIC links + populate high RTT on a<->c so SPF picks a->b->c.
        let edges = vec![
            LsdbEdge {
                a: "a".into(),
                b: "b".into(),
                rtt_micros: 5_000,
                a_certificate_sha256: a.identity().cert_sha256().to_owned(),
                b_certificate_sha256: b.identity().cert_sha256().to_owned(),
                cache: true,
                compute: true,
                tunnel: true,
            },
            LsdbEdge {
                a: "a".into(),
                b: "c".into(),
                rtt_micros: 100_000,
                a_certificate_sha256: a.identity().cert_sha256().to_owned(),
                b_certificate_sha256: c.identity().cert_sha256().to_owned(),
                cache: true,
                compute: true,
                tunnel: true,
            },
            LsdbEdge {
                a: "b".into(),
                b: "c".into(),
                rtt_micros: 5_000,
                a_certificate_sha256: b.identity().cert_sha256().to_owned(),
                b_certificate_sha256: c.identity().cert_sha256().to_owned(),
                cache: true,
                compute: true,
                tunnel: true,
            },
        ];
        for node in [&a, &b, &c] {
            node.reconcile_lsdb(LsdbSnapshot {
                version: "spf.v1".into(),
                ttl_secs: 45,
                edges: edges.clone(),
            })?;
        }

        let key = PKey::generate_ed25519()?;
        let expires = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs()
            + 25;
        let message = format!("of-compute-direct-v1:3:2:1:{expires}");
        let signature =
            Signer::new_without_digest(&key)?.sign_oneshot_to_vec(message.as_bytes())?;
        let grant = format!("{message}.{}", URL_SAFE_NO_PAD.encode(signature));
        let release = json!({"project_id": 1, "deployment_id": 2, "release_sequence": 1});
        let offer = |paths_json: serde_json::Value| -> Result<RemoteRoute> {
            let mut value = release.clone();
            value["replicas"] = json!([{"node_id": 3, "paths": paths_json}]);
            Ok(serde_json::from_value(value)?)
        };
        let ingress = RemoteRoutes::default();
        ingress.replace(
            vec![serde_json::from_value(release.clone())?],
            Some(vec![offer(json!([{
                "kind": "ofc", "ofc_peers": ["c"], "grant": grant, "expires_at": expires,
            }]))?]),
        );
        let route = ingress.get(1).unwrap().remote.unwrap();
        let target = &route.paths[0];

        let hops = timeout(Duration::from_secs(5), async {
            loop {
                a.record_probe_rtt("b", TransportKind::Quic, Duration::from_millis(5));
                a.record_probe_rtt("c", TransportKind::Quic, Duration::from_millis(100));
                b.record_probe_rtt("c", TransportKind::Quic, Duration::from_millis(5));
                let candidate_hops = paths(&a, target);
                if candidate_hops.len() >= 2
                    && candidate_hops[0].route.path == ["a", "b", "c"]
                    && candidate_hops[1].route.path == ["a", "c"]
                {
                    break candidate_hops;
                }
                tokio::time::sleep(Duration::from_millis(20)).await;
            }
        })
        .await
        .context("mesh ComputeRelay SPF did not converge")?;

        let connect = || self::connector(&a, &hops[0], &route, target, OPEN_TIMEOUT, false);
        let mut peer = HttpPeer::new("127.0.0.1:0", false, String::new());
        let http_connector = v1::Connector::new(None);
        let invoke = async |peer: &HttpPeer| -> pingora::Result<_> {
            let (mut session, reused) = http_connector.get_http_session(peer).await?;
            assert!(!reused);
            let mut request = pingora_http::RequestHeader::build("POST", b"/compute?test=1", None)?;
            request.insert_header("host", "app.example")?;
            request.insert_header("content-length", "5")?;
            request.insert_header("connection", "close")?;
            session.write_request_header(Box::new(request)).await?;
            session.write_body(b"hello").await?;
            session.finish_body().await?;
            session.read_response().await?;
            Ok(session)
        };
        peer.options.custom_l4 = Some(Arc::new(connect()?));
        assert!(
            invoke(&peer)
                .await
                .is_err_and(|error| admission_failed(&error)),
            "deployment has no export"
        );

        routes.replace(
            vec![serde_json::from_value(release.clone())?],
            Some(vec![offer(json!([{
                "kind": "local_unix", "socket_path": socket, "expires_at": expires,
                "ofc_key": URL_SAFE_NO_PAD.encode(key.raw_public_key()?), "ofc_ready_until": expires,
            }]))?]),
        );
        let mut invalid = target.clone();
        invalid.grant.push('x');
        peer.options.custom_l4 = Some(Arc::new(self::connector(
            &a,
            &hops[0],
            &route,
            &invalid,
            OPEN_TIMEOUT,
            false,
        )?));
        assert!(
            invoke(&peer)
                .await
                .is_err_and(|error| admission_failed(&error)),
            "invalid grant"
        );

        let executor = tokio::spawn(async move {
            let (mut client, _) = listener.accept().await.unwrap();
            let mut request = Vec::new();
            while !request.ends_with(b"\r\n\r\nhello") {
                request.push(client.read_u8().await.unwrap());
            }
            assert!(request.starts_with(b"POST /compute?test=1 HTTP/1.1\r\n"));
            client.write_all(RESPONSE).await.unwrap();
        });
        peer.options.custom_l4 = Some(Arc::new(connect()?));
        let mut session = invoke(&peer).await?;
        assert_eq!(session.get_status(), Some(http::StatusCode::OK));
        assert_eq!(session.read_body_bytes().await?.unwrap(), &b"world"[..]);
        executor.await?;

        // Delay the acknowledgement until the terminal hop has received the request.
        wait_for_request.store(true, Ordering::Relaxed);
        peer.options.custom_l4 = Some(Arc::new(connect()?));
        let mut session = timeout(OPEN_TIMEOUT + Duration::from_secs(1), invoke(&peer))
            .await?
            .context("HTTP must reach the terminal hop before the acknowledgement")?;
        assert_eq!(session.get_status(), Some(http::StatusCode::OK));
        assert_eq!(session.read_body_bytes().await?.unwrap(), &b"world"[..]);
        Ok(())
    }
}
