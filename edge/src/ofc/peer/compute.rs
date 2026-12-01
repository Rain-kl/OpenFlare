use super::{route, Regional};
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
    io,
    pin::Pin,
    task::{Context as TaskContext, Poll},
    time::Duration,
};
use tokio::{
    io::{self as aio, AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, ReadBuf},
    net::UnixStream,
    time::timeout,
};

pub(super) const STREAM_PREFIX: u8 = 0;
pub(super) const MAX_STREAMS: usize = 4;
const OPEN_TIMEOUT: Duration = Duration::from_millis(750);
const CALL_TIMEOUT: Duration = Duration::from_secs(10);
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
        write!(f, "OFC {}", self.path.nodes.join(" -> "))
    }
}

impl Regional {
    pub(crate) fn compute_hops(&self, targets: &[String]) -> Vec<Hop> {
        let state = self.state.lock().expect("OFC regional state lock poisoned");
        if !state.active() || !state.graph.two_hop {
            return Vec::new();
        }
        let mut hops = Vec::new();
        for (first, peer) in &state.connections {
            if !peer.usable() {
                continue;
            }
            for (cost, path) in state.graph.compute_paths(
                &self.node_id,
                first,
                &peer.connection_id,
                targets,
                peer.connection.rtt(),
            ) {
                hops.push(Hop { cost, path });
            }
        }
        hops.sort_unstable_by(|a, b| (a.cost, &a.path.nodes).cmp(&(b.cost, &b.path.nodes)));
        hops
    }

    pub(crate) fn compute_connector(
        &self,
        hop: &Hop,
        route: &crate::control::compute_routing::RemoteRoute,
        target: &crate::control::compute_routing::RemotePath,
        budget: Duration,
    ) -> Result<impl L4Connect + Send + Sync + use<>> {
        let budget = budget.min(OPEN_TIMEOUT);
        let state = self.state.lock().expect("OFC regional state lock poisoned");
        ensure!(state.active(), "OFC membership expired");
        let connection = state
            .connection(&hop.path.nodes[1])
            .filter(|peer| peer.connection_id == hop.path.links[0])
            .context("OFC Compute first hop is unavailable")?
            .connection
            .clone();
        drop(state);
        let intent = route::Signed::new(
            &self.identity,
            Intent {
                purpose: Purpose::Compute,
                path: hop.path.clone(),
                project: route.project_id(),
                deployment: route.deployment_id,
                node: target.node_id,
                grant: target.grant.clone(),
                expires_ms: route::now_millis() + budget.as_millis() as u64,
            },
        )?;
        Ok(Connector {
            connection,
            message: serde_json::to_vec(&intent)?,
            budget,
        })
    }

    pub(super) async fn serve_compute(
        &self,
        peer: &str,
        connection: &Connection,
        send: SendStream,
        mut receive: RecvStream,
    ) -> Result<()> {
        let _permit = self
            .compute_streams
            .try_acquire()
            .context("OFC Compute capacity exhausted")?;
        let message = timeout(OPEN_TIMEOUT, async {
            let len = usize::from(receive.read_u16().await?);
            ensure!(
                (1..=MAX_INTENT).contains(&len),
                "invalid OFC Compute intent length"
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
            "OFC Compute intent expired or has an invalid deadline"
        );
        let next = self.route_next(peer, connection, &intent.path, &signed, true)?;
        let incoming = QuicStream(aio::join(receive, send));
        if let Some(next) = next {
            let outgoing = timeout(budget.min(OPEN_TIMEOUT), open(&next, &message)).await??;
            return bridge(incoming, outgoing).await;
        }
        let (socket, verifier) = self
            .compute_routes
            .ofc_export(intent.project, intent.deployment, intent.node)
            .context("OFC Compute deployment is unavailable on this Edge")?;
        let mut headers = http::HeaderMap::new();
        headers.insert(NODE_HEADER, intent.node.into());
        headers.insert(DEPLOYMENT_HEADER, intent.deployment.into());
        headers.insert(GRANT_HEADER, intent.grant.parse()?);
        ensure!(
            verifier.authorize(&headers) == Some(intent.deployment),
            "OFC Compute grant is invalid"
        );
        let local = timeout(
            budget.min(OPEN_TIMEOUT),
            UnixStream::connect(socket.as_ref()),
        )
        .await??;
        bridge(incoming, local).await
    }
}

async fn bridge(
    mut incoming: QuicStream,
    mut outgoing: impl AsyncRead + AsyncWrite + Unpin,
) -> Result<()> {
    incoming.write_u8(ACCEPTED).await?;
    timeout(
        CALL_TIMEOUT,
        aio::copy_bidirectional(&mut incoming, &mut outgoing),
    )
    .await??;
    Ok(())
}

async fn open(connection: &Connection, message: &[u8]) -> Result<QuicStream> {
    ensure!(
        (1..=MAX_INTENT).contains(&message.len()),
        "invalid OFC Compute intent length"
    );
    let (mut send, mut receive) = connection.open_bi().await?;
    send.write_u8(STREAM_PREFIX).await?;
    send.write_u16(message.len() as u16).await?;
    send.write_all(message).await?;
    ensure!(
        receive.read_u8().await? == ACCEPTED,
        "OFC Compute stream was rejected"
    );
    Ok(QuicStream(aio::join(receive, send)))
}

struct Connector {
    connection: Connection,
    message: Vec<u8>,
    budget: Duration,
}

impl std::fmt::Debug for Connector {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("OFC Compute connector")
            .finish_non_exhaustive()
    }
}

#[async_trait::async_trait]
impl L4Connect for Connector {
    async fn connect(&self, _: &SocketAddr) -> pingora::Result<Stream> {
        let stream = timeout(self.budget, open(&self.connection, &self.message))
            .await
            .context("OFC Compute connection timed out")
            .and_then(|result| result)
            .map_err(|error| Error::because(ConnectError, "connect to Compute over OFC", error))?;
        Ok(VirtualSocketStream::new(Box::new(stream)).into())
    }
}

#[derive(Debug)]
struct QuicStream(aio::Join<RecvStream, SendStream>);

impl AsyncRead for QuicStream {
    fn poll_read(
        self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &mut ReadBuf<'_>,
    ) -> Poll<io::Result<()>> {
        Pin::new(&mut self.get_mut().0).poll_read(cx, buf)
    }
}

impl AsyncWrite for QuicStream {
    fn poll_write(
        self: Pin<&mut Self>,
        cx: &mut TaskContext<'_>,
        buf: &[u8],
    ) -> Poll<io::Result<usize>> {
        Pin::new(&mut self.get_mut().0).poll_write(cx, buf)
    }

    fn poll_flush(self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.get_mut().0).poll_flush(cx)
    }

    fn poll_shutdown(self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<io::Result<()>> {
        Pin::new(&mut self.get_mut().0).poll_shutdown(cx)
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
    use base64::{
        engine::general_purpose::{STANDARD, URL_SAFE_NO_PAD},
        Engine,
    };
    use openssl::{pkey::PKey, sign::Signer};
    use pingora::{connectors::http::v1, upstreams::peer::HttpPeer};
    use serde_json::json;
    use sha2::{Digest, Sha256};
    use std::sync::Arc;
    use tokio::net::UnixListener;

    #[tokio::test]
    async fn ofc_compute_reaches_a_unix_executor_via_the_shortest_route() -> Result<()> {
        let dir = tempfile::tempdir()?;
        let socket = dir.path().join("exec.sock");
        let listener = UnixListener::bind(&socket)?;
        let routes = RemoteRoutes::default();
        let a = Regional::bind("a", 0, RemoteRoutes::default())?;
        let b = Regional::bind("b", 0, RemoteRoutes::default())?;
        let c = Regional::bind("c", 0, routes.clone())?;
        let source = Arc::new(crate::pages::ofpd::Reader::open(
            dir.path(),
            String::new(),
            reqwest::Client::new(),
            Default::default(),
            Default::default(),
        ));
        let mut accepting = tokio::task::JoinSet::new();
        for (node, neighbors) in [(&a, [&b, &c]), (&b, [&a, &c]), (&c, [&a, &b])] {
            let neighbors = neighbors
                .into_iter()
                .map(|peer| super::super::Neighbor {
                    node_id: peer.node_id.clone(),
                    address: std::net::SocketAddr::new(
                        "::1".parse().unwrap(),
                        peer.endpoint.local_addr().unwrap().port(),
                    ),
                    certificate: STANDARD.encode(peer.identity.certificate.as_ref()),
                    probe: false,
                    staging: false,
                    backbone: false,
                })
                .collect::<Vec<_>>();
            node.reconcile(0, neighbors.into(), None, None)?;
            let node = node.clone();
            let source = source.clone();
            accepting.spawn(async move { node.accept_loop(source).await });
        }
        let mut edges = Vec::new();
        for (from, to, cost) in [(&a, &b, 5_000), (&a, &c, 100_000), (&b, &c, 5_000)] {
            let neighbor = from
                .state
                .lock()
                .unwrap()
                .neighbors
                .iter()
                .find(|peer| peer.node_id == to.node_id)
                .unwrap()
                .clone();
            from.dial(&neighbor, source.clone()).await?;
            timeout(OPEN_TIMEOUT, async {
                while to.state.lock().unwrap().connection(&from.node_id).is_none() {
                    tokio::task::yield_now().await;
                }
            })
            .await?;
            let state = from.state.lock().unwrap();
            let connection = state.connection(&to.node_id).unwrap();
            let hash = |peer: &Regional| {
                hex::encode(Sha256::digest(
                    STANDARD.encode(peer.identity.certificate.as_ref()),
                ))
            };
            edges.push(json!({
                "a": from.node_id, "b": to.node_id, "connection_id": connection.connection_id,
                "rtt_micros": cost, "valid_until_unix": super::super::graph::unix_time() + 25,
                "a_certificate_sha256": hash(from), "b_certificate_sha256": hash(to),
                "topology_graph": true, "three_hop": true, "compute": true,
            }));
        }
        for node in [&a, &b, &c] {
            node.reconcile_graph(
                0,
                super::super::graph::Graph::new(
                    serde_json::from_value(json!(edges))?,
                    "three-hop.v1",
                    &node.node_id,
                )?,
            );
        }
        let key = PKey::generate_ed25519()?;
        let expires = super::super::graph::unix_time() + 25;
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
        let hops = a.compute_hops(&target.ofc_peers);
        assert_eq!(hops[0].path.nodes, ["a", "b", "c"]);
        assert_eq!(hops[1].path.nodes, ["a", "c"]);
        let connect = || a.compute_connector(&hops[0], &route, target, OPEN_TIMEOUT);
        let mut peer = HttpPeer::new("127.0.0.1:0", false, String::new());
        let connector = v1::Connector::new(None);
        peer.options.custom_l4 = Some(Arc::new(connect()?));
        assert!(
            connector.get_http_session(&peer).await.is_err(),
            "deployment has no export"
        );

        routes.replace(vec![serde_json::from_value(release.clone())?], Some(vec![offer(json!([{
            "kind": "local_unix", "socket_path": socket, "expires_at": expires,
            "ofc_key": URL_SAFE_NO_PAD.encode(key.raw_public_key()?), "ofc_ready_until": expires,
        }]))?]));
        let mut invalid = target.clone();
        invalid.grant.push('x');
        peer.options.custom_l4 = Some(Arc::new(a.compute_connector(
            &hops[0],
            &route,
            &invalid,
            OPEN_TIMEOUT,
        )?));
        assert!(
            connector.get_http_session(&peer).await.is_err(),
            "invalid grant"
        );

        let executor = tokio::spawn(async move {
            let (mut client, _) = listener.accept().await.unwrap();
            let mut request = Vec::new();
            while !request.ends_with(b"\r\n\r\nhello") {
                request.push(client.read_u8().await.unwrap());
            }
            assert!(request.starts_with(b"POST /compute?test=1 HTTP/1.1\r\n"));
            client
                .write_all(
                    b"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nConnection: close\r\n\r\nworld",
                )
                .await
                .unwrap();
        });
        peer.options.custom_l4 = Some(Arc::new(connect()?));
        let (mut session, reused) = connector.get_http_session(&peer).await?;
        assert!(!reused);
        let mut request = pingora_http::RequestHeader::build("POST", b"/compute?test=1", None)?;
        request.insert_header("host", "app.example")?;
        request.insert_header("content-length", "5")?;
        request.insert_header("connection", "close")?;
        session.write_request_header(Box::new(request)).await?;
        session.write_body(b"hello").await?;
        session.finish_body().await?;
        session.read_response().await?;
        assert_eq!(session.get_status(), Some(http::StatusCode::OK));
        assert_eq!(session.read_body_bytes().await?.unwrap(), &b"world"[..]);
        executor.await?;
        Ok(())
    }
}
