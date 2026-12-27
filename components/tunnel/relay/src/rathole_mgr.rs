use anyhow::{ensure, Context, Result};
use base64::{engine::general_purpose::STANDARD, Engine};
use openflare_compute_call::{Verifier, SERVICE_TYPE};
use openflare_tunnel_common::hardening::write_file_in_place_0600;
use openflare_tunnel_common::protocol::RelayServiceSpec;
use serde::Serialize;
use snowstorm::{Builder, NoiseParams, NoiseStream};
use std::collections::{BTreeMap, HashMap};
use std::io::ErrorKind;
use std::net::{SocketAddr, TcpListener as StdTcpListener};
use std::path::PathBuf;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::{broadcast, Mutex, OwnedSemaphorePermit, Semaphore};

use crate::attachments::{Attachments, ConnectorEntry, ConnectorKey};

const NOISE_PATTERN: &str = "Noise_NK_25519_ChaChaPoly_BLAKE2s";
const HANDSHAKE_TIMEOUT: Duration = Duration::from_secs(5);
const FIRST_FRAME_TIMEOUT: Duration = Duration::from_secs(5);
const BACKEND_CONNECT_ATTEMPTS: usize = 20;
const BACKEND_CONNECT_BACKOFF: Duration = Duration::from_millis(25);
const MAX_PENDING_HANDSHAKES: usize = 128;
const OVERLOAD_WARN_INTERVAL_SECS: u64 = 30;
const SHUTDOWN_TIMEOUT: Duration = Duration::from_secs(2);

// Must stay aligned with `openflare_rathole_client::NOISE_PROBE_{REQUEST,RESPONSE}`.
pub const NOISE_PROBE_REQUEST: [u8; 4] = *b"OFPB";
pub const NOISE_PROBE_RESPONSE: [u8; 4] = *b"OFOK";

// bincode v1 encodes `rathole::protocol::Hello` variants as little-endian u32 discriminants.
const RATHOLE_CONTROL_HELLO_TAG: [u8; 4] = 0u32.to_le_bytes();
const RATHOLE_DATA_HELLO_TAG: [u8; 4] = 1u32.to_le_bytes();

#[derive(Debug, Clone, Copy, Default, PartialEq, Eq)]
pub struct NoiseIngressMetrics {
    pub explicit_probes: u64,
    pub legacy_probes: u64,
    pub handshake_failures: u64,
    pub invalid_frames: u64,
    pub rejected_overloaded: u64,
    pub tunnel_connections: u64,
}

#[derive(Default)]
struct NoiseCounters {
    explicit_probes: AtomicU64,
    legacy_probes: AtomicU64,
    handshake_failures: AtomicU64,
    invalid_frames: AtomicU64,
    rejected_overloaded: AtomicU64,
    tunnel_connections: AtomicU64,
    last_overload_warn_secs: AtomicU64,
}

impl NoiseCounters {
    fn snapshot(&self) -> NoiseIngressMetrics {
        NoiseIngressMetrics {
            explicit_probes: self.explicit_probes.load(Ordering::Relaxed),
            legacy_probes: self.legacy_probes.load(Ordering::Relaxed),
            handshake_failures: self.handshake_failures.load(Ordering::Relaxed),
            invalid_frames: self.invalid_frames.load(Ordering::Relaxed),
            rejected_overloaded: self.rejected_overloaded.load(Ordering::Relaxed),
            tunnel_connections: self.tunnel_connections.load(Ordering::Relaxed),
        }
    }

    fn record_overload(&self, peer_addr: SocketAddr) {
        self.rejected_overloaded.fetch_add(1, Ordering::Relaxed);
        let now = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|elapsed| elapsed.as_secs())
            .unwrap_or(0);
        let previous = self.last_overload_warn_secs.load(Ordering::Relaxed);
        if now.saturating_sub(previous) >= OVERLOAD_WARN_INTERVAL_SECS
            && self
                .last_overload_warn_secs
                .compare_exchange(previous, now, Ordering::Relaxed, Ordering::Relaxed)
                .is_ok()
        {
            tracing::warn!(
                %peer_addr,
                limit = MAX_PENDING_HANDSHAKES,
                "dropping tunnel noise connection while handshake queue is saturated"
            );
        }
    }
}

pub struct RatholeRelayManager {
    dir: PathBuf,
    attachments: Arc<Attachments>,
    metrics: Arc<NoiseCounters>,
    state: Mutex<ManagerState>,
}

struct ManagerState {
    port_allocations: HashMap<String, SocketAddr>,
    instance: Option<RunningServer>,
}

struct RunningServer {
    port: u16,
    internal_addr: SocketAddr,
    global_signature: String,
    shutdown_tx: broadcast::Sender<bool>,
    accept_handle: tokio::task::JoinHandle<()>,
    rathole_handle: tokio::task::JoinHandle<()>,
}

impl RunningServer {
    fn is_running(&self) -> bool {
        !self.accept_handle.is_finished() && !self.rathole_handle.is_finished()
    }

    async fn stop(mut self, timeout: Duration) {
        let _ = self.shutdown_tx.send(true);
        if !timeout.is_zero() {
            let accept = tokio::time::timeout(timeout, &mut self.accept_handle);
            let rathole = tokio::time::timeout(timeout, &mut self.rathole_handle);
            let (accept_res, rathole_res) = tokio::join!(accept, rathole);
            if accept_res.is_ok() && rathole_res.is_ok() {
                return;
            }
        }
        self.accept_handle.abort();
        self.rathole_handle.abort();
        let _ = self.accept_handle.await;
        let _ = self.rathole_handle.await;
    }
}

#[derive(Serialize)]
struct RatholeServerDoc {
    server: RatholeServerConfig,
}

#[derive(Serialize)]
struct RatholeServerConfig {
    bind_addr: String,
    transport: RatholeTransport,
    services: BTreeMap<String, RatholeServerService>,
}

#[derive(Serialize)]
struct RatholeTransport {
    #[serde(rename = "type")]
    transport_type: &'static str,
}

#[derive(Serialize)]
struct RatholeServerService {
    #[serde(rename = "type")]
    service_type: String,
    bind_addr: String,
    token: String,
    nodelay: bool,
}

impl RatholeRelayManager {
    pub fn new(dir: PathBuf, attachments: Arc<Attachments>) -> Self {
        Self {
            dir,
            attachments,
            metrics: Arc::new(NoiseCounters::default()),
            state: Mutex::new(ManagerState {
                port_allocations: HashMap::new(),
                instance: None,
            }),
        }
    }

    pub fn metrics(&self) -> NoiseIngressMetrics {
        self.metrics.snapshot()
    }

    pub async fn is_listening(&self, port: u16) -> bool {
        let guard = self.state.lock().await;
        guard
            .instance
            .as_ref()
            .is_some_and(|running| running.port == port && running.is_running())
    }

    pub async fn apply_config(
        &self,
        port: u16,
        noise_private_key: &str,
        specs: &[RelayServiceSpec],
    ) -> Result<()> {
        let private_key = STANDARD
            .decode(noise_private_key.trim())
            .context("decode tunnel noise private key")?;
        ensure!(
            private_key.len() == 32,
            "tunnel noise private key must be 32 bytes"
        );
        let params: NoiseParams = NOISE_PATTERN.parse().context("parse noise pattern")?;

        let mut guard = self.state.lock().await;
        let mut connector_endpoints: HashMap<ConnectorKey, Vec<Arc<ConnectorEntry>>> =
            HashMap::new();
        let mut services = BTreeMap::new();
        guard
            .port_allocations
            .retain(|name, _| specs.iter().any(|spec| &spec.service_name == name));

        for svc in specs {
            if svc.state == "stale" {
                continue;
            }
            let compute = if svc.service_type == SERVICE_TYPE {
                let Some(verifier) = Verifier::for_node(svc.compute_node_id, &svc.compute_call_key)
                else {
                    tracing::warn!(
                        compute_node_id = svc.compute_node_id,
                        "skipping compute service with invalid call key"
                    );
                    continue;
                };
                if svc.transport != "noise" || svc.listen_port != 0 {
                    tracing::warn!(
                        compute_node_id = svc.compute_node_id,
                        "skipping invalid compute attachment"
                    );
                    continue;
                }
                Some(verifier)
            } else {
                None
            };
            let is_l4 = matches!(svc.service_type.as_str(), "tcp" | "udp") && svc.listen_port > 0;
            let bind_addr = if is_l4 {
                SocketAddr::from(([0, 0, 0, 0], svc.listen_port))
            } else {
                let address = match guard.port_allocations.get(&svc.service_name) {
                    Some(address) => *address,
                    None => {
                        let address = allocate_free_loopback_port()?;
                        guard
                            .port_allocations
                            .insert(svc.service_name.clone(), address);
                        address
                    }
                };
                let key = if compute.is_some() {
                    ConnectorKey::Compute(svc.compute_node_id)
                } else {
                    ConnectorKey::Tunnel(svc.tunnel_id)
                };
                let mut entry = ConnectorEntry::new(
                    svc.connector_id.clone(),
                    svc.service_name.clone(),
                    address,
                );
                entry.compute = compute;
                connector_endpoints
                    .entry(key)
                    .or_default()
                    .push(Arc::new(entry));
                address
            };
            let udp = svc.service_type == "udp";
            services.insert(
                svc.service_name.clone(),
                RatholeServerService {
                    service_type: if udp { "udp" } else { "tcp" }.to_owned(),
                    bind_addr: bind_addr.to_string(),
                    token: svc.token.clone(),
                    nodelay: !is_l4 || !udp,
                },
            );
        }

        let signature = format!("{port}:{noise_private_key}");
        let path = self.dir.join("relay-tcp.toml");
        if let Some(running) = guard
            .instance
            .as_ref()
            .filter(|running| running.global_signature == signature && running.is_running())
        {
            let doc = build_server_doc(running.internal_addr, services);
            let toml_text = toml::to_string_pretty(&doc)?;
            write_file_in_place_0600(&path, &toml_text)?;
        } else {
            if let Some(old) = guard.instance.take() {
                old.stop(SHUTDOWN_TIMEOUT).await;
            }
            let internal_addr = allocate_free_loopback_port()?;
            let listener = TcpListener::bind(("0.0.0.0", port))
                .await
                .with_context(|| format!("bind tunnel noise listener on 0.0.0.0:{port}"))?;
            let doc = build_server_doc(internal_addr, services);
            let toml_text = toml::to_string_pretty(&doc)?;
            write_file_in_place_0600(&path, &toml_text)?;
            guard.instance = Some(spawn_ingress_server(
                port,
                listener,
                internal_addr,
                path,
                params,
                Arc::new(private_key),
                self.metrics.clone(),
                signature,
            ));
        }
        self.attachments
            .replace_connectors(connector_endpoints)
            .await;
        Ok(())
    }

    pub async fn shutdown(&self) {
        let mut guard = self.state.lock().await;
        if let Some(old) = guard.instance.take() {
            old.stop(Duration::ZERO).await;
        }
        self.attachments.replace_connectors(HashMap::new()).await;
    }
}

#[allow(clippy::too_many_arguments)]
fn spawn_ingress_server(
    port: u16,
    listener: TcpListener,
    internal_addr: SocketAddr,
    toml_path: PathBuf,
    params: NoiseParams,
    local_private_key: Arc<Vec<u8>>,
    metrics: Arc<NoiseCounters>,
    global_signature: String,
) -> RunningServer {
    let (shutdown_tx, rathole_shutdown_rx) = broadcast::channel(1);
    let accept_shutdown_rx = shutdown_tx.subscribe();
    let cli_path = toml_path.clone();
    let cli = rathole::Cli {
        config_path: Some(cli_path.clone()),
        server: true,
        client: false,
        genkey: None,
    };
    let rathole_handle = tokio::spawn(async move {
        if let Err(err) = rathole::run(cli, rathole_shutdown_rx).await {
            tracing::error!(%err, path = %cli_path.display(), "rathole relay task exited");
        }
    });
    let accept_handle = tokio::spawn(run_noise_acceptor(
        listener,
        internal_addr,
        params,
        local_private_key,
        metrics,
        shutdown_tx.clone(),
        accept_shutdown_rx,
    ));
    RunningServer {
        port,
        internal_addr,
        global_signature,
        shutdown_tx,
        accept_handle,
        rathole_handle,
    }
}

async fn run_noise_acceptor(
    listener: TcpListener,
    internal_addr: SocketAddr,
    params: NoiseParams,
    local_private_key: Arc<Vec<u8>>,
    metrics: Arc<NoiseCounters>,
    shutdown_tx: broadcast::Sender<bool>,
    mut shutdown_rx: broadcast::Receiver<bool>,
) {
    let pending_handshakes = Arc::new(Semaphore::new(MAX_PENDING_HANDSHAKES));
    loop {
        tokio::select! {
            _ = shutdown_rx.recv() => break,
            accepted = listener.accept() => {
                match accepted {
                    Ok((stream, peer_addr)) => {
                        let _ = stream.set_nodelay(true);
                        let Ok(permit) = pending_handshakes.clone().try_acquire_owned() else {
                            metrics.record_overload(peer_addr);
                            continue;
                        };
                        let params = params.clone();
                        let key = local_private_key.clone();
                        let metrics = metrics.clone();
                        let conn_shutdown = shutdown_tx.subscribe();
                        tokio::spawn(async move {
                            handle_noise_connection(
                                stream,
                                peer_addr,
                                internal_addr,
                                params,
                                key,
                                permit,
                                metrics,
                                conn_shutdown,
                            )
                            .await;
                        });
                    }
                    Err(err) => {
                        tracing::error!(%err, "failed to accept tunnel noise connection");
                        tokio::time::sleep(Duration::from_millis(100)).await;
                    }
                }
            }
        }
    }
}

#[allow(clippy::too_many_arguments)]
async fn handle_noise_connection(
    stream: TcpStream,
    peer_addr: SocketAddr,
    internal_addr: SocketAddr,
    params: NoiseParams,
    local_private_key: Arc<Vec<u8>>,
    permit: OwnedSemaphorePermit,
    metrics: Arc<NoiseCounters>,
    mut shutdown_rx: broadcast::Receiver<bool>,
) {
    let responder = match Builder::new(params)
        .local_private_key(&local_private_key)
        .build_responder()
    {
        Ok(responder) => responder,
        Err(err) => {
            tracing::error!(%err, "failed to build noise responder");
            return;
        }
    };
    let mut noise = match tokio::time::timeout(
        HANDSHAKE_TIMEOUT,
        NoiseStream::handshake(stream, responder),
    )
    .await
    {
        Ok(Ok(stream)) => stream,
        Ok(Err(err)) => {
            metrics.handshake_failures.fetch_add(1, Ordering::Relaxed);
            tracing::debug!(%peer_addr, %err, "tunnel noise handshake failed");
            return;
        }
        Err(_) => {
            metrics.handshake_failures.fetch_add(1, Ordering::Relaxed);
            tracing::debug!(%peer_addr, "tunnel noise handshake timed out");
            return;
        }
    };
    drop(permit);

    let mut prefix = [0u8; 4];
    let read_prefix = async {
        let mut filled = 0;
        while filled < prefix.len() {
            match noise.read(&mut prefix[filled..]).await {
                Ok(0) => return Ok(filled),
                Ok(n) => filled += n,
                Err(err) => return Err(err),
            }
        }
        Ok(filled)
    };
    match tokio::time::timeout(FIRST_FRAME_TIMEOUT, read_prefix).await {
        Ok(Ok(0)) => {
            metrics.legacy_probes.fetch_add(1, Ordering::Relaxed);
            tracing::debug!(%peer_addr, mode = "legacy", "handled tunnel noise probe");
            return;
        }
        Ok(Ok(4)) => {}
        Ok(Ok(partial)) => {
            metrics.invalid_frames.fetch_add(1, Ordering::Relaxed);
            tracing::debug!(%peer_addr, partial, "closed truncated tunnel noise frame");
            return;
        }
        Ok(Err(err)) => {
            metrics.invalid_frames.fetch_add(1, Ordering::Relaxed);
            tracing::debug!(%peer_addr, %err, "failed to read initial tunnel noise frame");
            return;
        }
        Err(_) => {
            metrics.invalid_frames.fetch_add(1, Ordering::Relaxed);
            tracing::debug!(%peer_addr, "timed out waiting for initial tunnel noise frame");
            return;
        }
    }

    if prefix == NOISE_PROBE_REQUEST {
        if let Err(err) = noise.write_all(&NOISE_PROBE_RESPONSE).await {
            tracing::debug!(%peer_addr, %err, "failed to write tunnel noise probe reply");
            return;
        }
        let _ = noise.flush().await;
        let _ = noise.shutdown().await;
        metrics.explicit_probes.fetch_add(1, Ordering::Relaxed);
        tracing::debug!(%peer_addr, mode = "explicit", "handled tunnel noise probe");
        return;
    }

    if prefix != RATHOLE_CONTROL_HELLO_TAG && prefix != RATHOLE_DATA_HELLO_TAG {
        metrics.invalid_frames.fetch_add(1, Ordering::Relaxed);
        tracing::debug!(%peer_addr, "rejected unexpected frame after tunnel noise handshake");
        return;
    }

    metrics.tunnel_connections.fetch_add(1, Ordering::Relaxed);
    let Some(mut backend) = connect_backend(internal_addr, peer_addr, &mut shutdown_rx).await else {
        return;
    };
    if let Err(err) = backend.write_all(&prefix).await {
        if !is_benign_disconnect(&err) {
            tracing::error!(%peer_addr, %internal_addr, %err, "failed to forward tunnel hello prefix");
        }
        return;
    }
    tokio::select! {
        _ = shutdown_rx.recv() => {}
        result = tokio::io::copy_bidirectional(&mut noise, &mut backend) => {
            if let Err(err) = result {
                if !is_benign_disconnect(&err) {
                    tracing::debug!(%peer_addr, %err, "tunnel noise proxy stream ended with error");
                }
            }
        }
    }
}

async fn connect_backend(
    internal_addr: SocketAddr,
    peer_addr: SocketAddr,
    shutdown_rx: &mut broadcast::Receiver<bool>,
) -> Option<TcpStream> {
    let mut last_err = None;
    for attempt in 0..BACKEND_CONNECT_ATTEMPTS {
        match TcpStream::connect(internal_addr).await {
            Ok(stream) => {
                let _ = stream.set_nodelay(true);
                return Some(stream);
            }
            Err(err) if err.kind() == ErrorKind::ConnectionRefused => {
                last_err = Some(err);
                if attempt + 1 < BACKEND_CONNECT_ATTEMPTS {
                    tokio::select! {
                        _ = shutdown_rx.recv() => return None,
                        _ = tokio::time::sleep(BACKEND_CONNECT_BACKOFF) => {}
                    }
                }
            }
            Err(err) => {
                tracing::error!(%peer_addr, %internal_addr, %err, "failed to connect to local tunnel backend");
                return None;
            }
        }
    }
    if let Some(err) = last_err {
        tracing::error!(%peer_addr, %internal_addr, %err, "local tunnel backend did not accept connections");
    }
    None
}

fn is_benign_disconnect(err: &std::io::Error) -> bool {
    matches!(
        err.kind(),
        ErrorKind::ConnectionReset
            | ErrorKind::BrokenPipe
            | ErrorKind::UnexpectedEof
            | ErrorKind::NotConnected
            | ErrorKind::ConnectionAborted
    )
}

fn build_server_doc(
    internal_addr: SocketAddr,
    services: BTreeMap<String, RatholeServerService>,
) -> RatholeServerDoc {
    RatholeServerDoc {
        server: RatholeServerConfig {
            bind_addr: internal_addr.to_string(),
            transport: RatholeTransport {
                transport_type: "tcp",
            },
            services,
        },
    }
}

fn allocate_free_loopback_port() -> Result<SocketAddr> {
    let listener = StdTcpListener::bind("127.0.0.1:0")?;
    Ok(listener.local_addr()?)
}

#[cfg(test)]
mod tests {
    use super::*;

    const TEST_NOISE_PRIV: &str = "dwdtCnMYpX08FsFyUbJmRd9ML4frwJkqsXf7pR25LCo=";
    const TEST_NOISE_PUB: &str = "hSDwCYkwp1R0i33ctD73Wg2/Og0mOBr066SpjqqbTmo=";

    async fn connect_test_noise(port: u16) -> NoiseStream<TcpStream> {
        let key = STANDARD.decode(TEST_NOISE_PUB).expect("decode pubkey");
        let stream = TcpStream::connect(("127.0.0.1", port))
            .await
            .expect("connect");
        let initiator = Builder::new(NOISE_PATTERN.parse().expect("pattern"))
            .remote_public_key(&key)
            .build_initiator()
            .expect("initiator");
        NoiseStream::handshake(stream, initiator)
            .await
            .expect("handshake")
    }

    #[test]
    fn generates_loopback_tcp_rathole_server_toml_with_active_services() {
        let mut services = BTreeMap::new();
        services.insert(
            "tun_1_c1".to_owned(),
            RatholeServerService {
                service_type: "tcp".to_owned(),
                bind_addr: "127.0.0.1:19001".to_owned(),
                token: "tok-123".to_owned(),
                nodelay: true,
            },
        );
        let doc = build_server_doc("127.0.0.1:29001".parse().unwrap(), services);
        let rendered = toml::to_string_pretty(&doc).expect("serialize toml");
        assert!(rendered.contains("bind_addr = \"127.0.0.1:29001\""));
        assert!(rendered.contains("type = \"tcp\""));
        assert!(!rendered.contains("noise"));
        assert!(rendered.contains("tun_1_c1"));
    }

    #[tokio::test]
    async fn demuxes_explicit_legacy_invalid_and_bad_handshake_without_backend_errors() {
        let temp = tempfile::tempdir().expect("tempdir");
        let port = allocate_free_loopback_port().expect("free port").port();
        let manager = RatholeRelayManager::new(temp.path().to_path_buf(), Arc::default());
        assert!(!manager.is_listening(port).await);
        manager
            .apply_config(port, TEST_NOISE_PRIV, &[])
            .await
            .expect("apply_config");
        assert!(manager.is_listening(port).await);

        // Explicit probe receives OFOK.
        let mut explicit = connect_test_noise(port).await;
        explicit.write_all(&NOISE_PROBE_REQUEST).await.expect("write");
        explicit.flush().await.expect("flush");
        let mut reply = [0u8; 4];
        explicit.read_exact(&mut reply).await.expect("read reply");
        assert_eq!(reply, NOISE_PROBE_RESPONSE);
        drop(explicit);

        // Legacy handshake-only probe closes with 0 bytes.
        let legacy = connect_test_noise(port).await;
        drop(legacy);

        // Unexpected post-handshake frame is rejected cleanly.
        let mut invalid = connect_test_noise(port).await;
        invalid.write_all(b"NOPE").await.expect("write invalid");
        invalid.flush().await.expect("flush invalid");
        let mut eof = [0u8; 1];
        assert_eq!(invalid.read(&mut eof).await.expect("read eof"), 0);

        // Raw non-Noise bytes fail handshake without crashing listener.
        let mut scanner = TcpStream::connect(("127.0.0.1", port))
            .await
            .expect("connect scanner");
        scanner.write_all(b"GET / HTTP/1.1\r\n\r\n").await.unwrap();
        drop(scanner);

        tokio::time::timeout(Duration::from_secs(2), async {
            loop {
                let m = manager.metrics();
                if m.explicit_probes == 1
                    && m.legacy_probes == 1
                    && m.invalid_frames == 1
                    && m.handshake_failures == 1
                {
                    assert_eq!(m.tunnel_connections, 0);
                    assert_eq!(m.rejected_overloaded, 0);
                    break;
                }
                tokio::time::sleep(Duration::from_millis(10)).await;
            }
        })
        .await
        .expect("expected noise ingress counters");

        manager.shutdown().await;
        assert!(!manager.is_listening(port).await);
    }
}
