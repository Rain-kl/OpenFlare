use crate::{
    control::compute_routing::{RemotePath, RemoteRoute, RemoteRoutes},
    mesh::{route, Incoming, Mesh},
    runtime::tunnel_ingress::TunnelIngress,
};
use anyhow::{ensure, Context, Result};
use openflare_compute_call::{DEPLOYMENT_HEADER, GRANT_HEADER, NODE_HEADER};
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
    sync::Semaphore,
    time::{timeout, timeout_at, Instant, Sleep},
};

pub(crate) const STREAM_PREFIX: u8 = 0;
const MAX_STREAMS: usize = 8;
const RESPONSE_BUFFER: usize = 64 * 1024;
const OPEN_TIMEOUT: Duration = Duration::from_millis(750);
const MAX_INTENT: usize = 4096;
const ACCEPTED: u8 = 1;

#[derive(Clone, Copy, Deserialize, Serialize)]
enum Purpose {
    #[serde(rename = "openflare-ofc-compute-v1")]
    Compute,
}

#[derive(Deserialize, Serialize)]
struct Intent {
    purpose: Purpose,
    path: route::Path,
    project: u64,
    deployment: u64,
    node: u64,
    grant: String,
    expires_ms: u64,
}

#[derive(Clone, Debug)]
pub(crate) struct Hop {
    pub(crate) cost: Duration,
    path: route::Path,
}

impl PartialEq for Hop {
    fn eq(&self, other: &Self) -> bool {
        self.path == other.path
    }
}

impl Eq for Hop {}

impl std::fmt::Display for Hop {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "Edge {}", self.path.nodes.join(" -> "))
    }
}

pub(crate) fn paths(mesh: &Mesh, target: &RemotePath) -> Vec<Hop> {
    let mut hops = mesh
        .topology(|state| {
            if !state.graph.two_hop {
                return Vec::new();
            }
            state
                .peers()
                .flat_map(|(first, peer)| {
                    state.graph.paths_to(
                        mesh.node_id(),
                        first,
                        &peer.connection_id,
                        &target.mesh_peers,
                        peer.connection.rtt(),
                        |edge| edge.compute,
                    )
                })
                .map(|(cost, path)| {
                    let attachment_rtt = path
                        .nodes
                        .last()
                        .and_then(|peer| target.mesh_peer_rtt_ms.get(peer))
                        .copied()
                        .unwrap_or_default();
                    Hop {
                        cost: cost.saturating_add(Duration::from_millis(attachment_rtt)),
                        path,
                    }
                })
                .collect::<Vec<_>>()
        })
        .unwrap_or_default();
    hops.sort_unstable_by(|a, b| (a.cost, &a.path.nodes).cmp(&(b.cost, &b.path.nodes)));
    hops
}

pub(crate) fn connector(
    mesh: &Mesh,
    hop: &Hop,
    route: &RemoteRoute,
    target: &RemotePath,
    budget: Duration,
    confirm_before_send: bool,
) -> Result<impl L4Connect + Send + Sync + use<>> {
    let budget = budget.min(OPEN_TIMEOUT);
    let connection = mesh
        .topology(|state| {
            state
                .connection(&hop.path.nodes[1])
                .filter(|peer| peer.connection_id == hop.path.links[0])
                .map(|peer| peer.connection.clone())
        })
        .flatten()
        .context("Compute first hop is unavailable")?;
    let intent = mesh.sign(Intent {
        purpose: Purpose::Compute,
        path: hop.path.clone(),
        project: route.project_id(),
        deployment: target.deployment_id,
        node: target.node_id,
        grant: target.grant.clone(),
        expires_ms: route::now_millis() + budget.as_millis() as u64,
    })?;
    Ok(Connector {
        connection,
        message: serde_json::to_vec(&intent)?,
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

    pub(crate) async fn serve(&self, mesh: &Mesh, incoming: Incoming) -> Result<()> {
        let Incoming {
            peer,
            connection,
            send,
            mut receive,
            ..
        } = incoming;
        let _permit = self
            .streams
            .try_acquire()
            .context("Edge Compute capacity exhausted")?;
        let message = timeout(OPEN_TIMEOUT, async {
            let len = usize::from(receive.read_u16().await?);
            ensure!(
                (1..=MAX_INTENT).contains(&len),
                "invalid Edge Compute intent length"
            );
            let mut message = vec![0; len];
            receive.read_exact(&mut message).await?;
            Ok::<_, anyhow::Error>(message)
        })
        .await??;
        let signed: route::Signed<Intent> = serde_json::from_slice(&message)?;
        let intent = &signed.intent;
        let budget = Duration::from_millis(intent.expires_ms.saturating_sub(route::now_millis()));
        ensure!(
            !budget.is_zero() && budget <= OPEN_TIMEOUT + Duration::from_millis(500),
            "Edge Compute intent expired or has an invalid deadline"
        );
        let next = mesh.route_next(&peer, &connection, &intent.path, &signed, |edge| {
            edge.compute
        })?;
        let budget = budget.min(OPEN_TIMEOUT);
        let mut incoming = aio::join(receive, send);
        if let Some(next) = next {
            // Forward the terminal hop's acknowledgement in the response stream.
            let mut outgoing = timeout(budget, open(&next, &message)).await??;
            aio::copy_bidirectional_with_sizes(
                &mut incoming,
                &mut outgoing,
                8 * 1024,
                RESPONSE_BUFFER,
            )
            .await?;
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
            if let Ok(Ok(mut local)) = timeout(budget, UnixStream::connect(socket.as_ref())).await {
                incoming.write_u8(ACCEPTED).await?;
                aio::copy_bidirectional_with_sizes(
                    &mut incoming,
                    &mut local,
                    8 * 1024,
                    RESPONSE_BUFFER,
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
        let mut connector = timeout(budget, TcpStream::connect(address)).await??;
        connector.set_nodelay(true)?;
        incoming.write_u8(ACCEPTED).await?;
        aio::copy_bidirectional_with_sizes(
            &mut incoming,
            &mut connector,
            8 * 1024,
            RESPONSE_BUFFER,
        )
        .await?;
        Ok(())
    }
}

async fn open(
    connection: &Connection,
    message: &[u8],
) -> Result<aio::Join<RecvStream, SendStream>> {
    ensure!(
        (1..=MAX_INTENT).contains(&message.len()),
        "invalid Edge Compute intent length"
    );
    let (mut send, receive) = connection.open_bi().await?;
    send.write_u8(STREAM_PREFIX).await?;
    send.write_u16(message.len() as u16).await?;
    send.write_all(message).await?;
    Ok(aio::join(receive, send))
}

struct Connector {
    connection: Connection,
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
        let stream = timeout_at(deadline, async {
            let mut stream = open(&self.connection, &self.message).await?;
            if self.confirm_before_send {
                ensure!(
                    stream.read_u8().await? == ACCEPTED,
                    "Edge Compute stream was not accepted"
                );
            }
            Ok::<_, anyhow::Error>(stream)
        })
        .await
        .context("Edge Compute connection timed out")
        .and_then(|result| result)
        .map_err(|error| {
            Error::because(ConnectError, "connect to Compute over Edge mesh", error)
        })?;
        let stream = QuicStream {
            io: stream,
            acceptance_deadline: (!self.confirm_before_send)
                .then(|| Box::pin(tokio::time::sleep_until(deadline))),
        };
        Ok(VirtualSocketStream::new(Box::new(stream)).into())
    }
}

#[derive(Debug)]
struct QuicStream {
    io: aio::Join<RecvStream, SendStream>,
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
    use openssl::{pkey::PKey, sign::Signer};
    use pingora::{connectors::http::v1, upstreams::peer::HttpPeer};
    use serde_json::json;
    use sha2::{Digest, Sha256};
    use std::sync::{
        atomic::{AtomicBool, Ordering},
        Arc,
    };
    use tokio::net::UnixListener;

    #[tokio::test]
    async fn mesh_compute_reaches_a_unix_executor_via_the_shortest_route() -> Result<()> {
        let dir = tempfile::tempdir()?;
        let socket = dir.path().join("exec.sock");
        let listener = UnixListener::bind(&socket)?;
        let routes = RemoteRoutes::default();
        let a = Mesh::bind("a", 0)?;
        let b = Mesh::bind("b", 0)?;
        let c = Mesh::bind("c", 0)?;
        let wait_for_request = Arc::new(AtomicBool::new(false));
        struct ComputeHandler(Ingress, Arc<AtomicBool>);
        #[async_trait::async_trait]
        impl crate::mesh::Handler for ComputeHandler {
            async fn handle(&self, mesh: &Mesh, mut incoming: Incoming) -> Result<()> {
                ensure!(incoming.prefix == STREAM_PREFIX, "unexpected stream");
                if mesh.node_id() == "c" && self.1.load(Ordering::Relaxed) {
                    let len = incoming.receive.read_u16().await?;
                    let mut message = vec![0; len.into()];
                    incoming.receive.read_exact(&mut message).await?;
                    let mut request = Vec::new();
                    while !request.ends_with(b"\r\n\r\nhello") {
                        request.push(incoming.receive.read_u8().await?);
                    }
                    ensure!(request.starts_with(b"POST /compute?test=1 HTTP/1.1\r\n"));
                    incoming.send.write_u8(ACCEPTED).await?;
                    incoming.send.write_all(RESPONSE).await?;
                    return Ok(());
                }
                self.0.serve(mesh, incoming).await
            }
        }
        const RESPONSE: &[u8] =
            b"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nworld";
        let mut running = tokio::task::JoinSet::new();
        for (node, neighbors) in [(&a, [&b, &c]), (&b, [&a, &c]), (&c, [&a, &b])] {
            let neighbors = neighbors.into_iter().map(|peer| {
                let report = peer.advertisement().unwrap();
                serde_json::from_value(json!({"node_id": peer.node_id(),
                    "address": format!("[::1]:{}", report.port), "certificate": report.certificate})).unwrap()
            }).collect::<Vec<_>>();
            node.reconcile(0, neighbors.into(), None, None)?;
            let node = node.clone();
            let handler = Arc::new(ComputeHandler(
                Ingress::new(routes.clone(), None),
                wait_for_request.clone(),
            ));
            running.spawn(node.run(handler));
        }
        let mut edges = Vec::new();
        for (from, to, cost) in [(&a, &b, 5_000), (&a, &c, 100_000), (&b, &c, 5_000)] {
            let link = timeout(Duration::from_secs(4), async {
                loop {
                    let link = from
                        .topology(|topology| {
                            topology
                                .connection(to.node_id())
                                .map(|peer| peer.connection_id.clone())
                        })
                        .flatten();
                    let connected = to
                        .topology(|topology| topology.connection(from.node_id()).is_some())
                        .unwrap_or_default();
                    if let Some(link) = link.filter(|_| connected) {
                        break link;
                    }
                    tokio::time::sleep(Duration::from_millis(5)).await;
                }
            })
            .await?;
            let hash = |peer: &Mesh| {
                hex::encode(Sha256::digest(peer.advertisement().unwrap().certificate))
            };
            edges.push(json!({
                "a": from.node_id(), "b": to.node_id(), "connection_id": link,
                "rtt_micros": cost, "valid_until_unix": crate::mesh::graph::unix_time() + 25,
                "a_certificate_sha256": hash(from), "b_certificate_sha256": hash(to),
                "topology_graph": true, "three_hop": true, "compute": true,
            }));
        }
        for node in [&a, &b, &c] {
            node.reconcile_graph(
                0,
                crate::mesh::graph::Graph::new(
                    serde_json::from_value(json!(edges))?,
                    "three-hop.v1",
                    node.node_id(),
                )?,
            );
        }
        let key = PKey::generate_ed25519()?;
        let expires = crate::mesh::graph::unix_time() + 25;
        let message = format!("of-compute-direct-v1:3:2:1:{expires}");
        let signature =
            Signer::new_without_digest(&key)?.sign_oneshot_to_vec(message.as_bytes())?;
        let grant = format!("{message}.{}", URL_SAFE_NO_PAD.encode(signature));
        let release = json!({"project_id": 1, "deployment_id": 2, "release_sequence": 1});
        let offer = |paths: serde_json::Value| -> Result<RemoteRoute> {
            let mut value = release.clone();
            value["replicas"] = json!([{"node_id": 3, "paths": paths}]);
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
        let hops = paths(&a, &target.mesh_peers);
        assert_eq!(hops[0].path.nodes, ["a", "b", "c"]);
        assert_eq!(hops[1].path.nodes, ["a", "c"]);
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

        routes.replace(vec![serde_json::from_value(release.clone())?], Some(vec![offer(json!([{
            "kind": "local_unix", "socket_path": socket, "expires_at": expires,
            "ofc_key": URL_SAFE_NO_PAD.encode(key.raw_public_key()?), "ofc_ready_until": expires,
        }]))?]));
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
        // Both the connector and the intermediate hop must forward before the ACK.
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
