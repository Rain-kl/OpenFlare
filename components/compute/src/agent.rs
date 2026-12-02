use crate::managed::Managed;
use crate::relay::{ConnectedRelayReport, OnboardingDirective, RelayAgent};
use anyhow::{ensure, Context, Result};
use openflare_compute_call::control::{
    controller_client, AssignmentOffer, Controller, Executor, RetryDelay, ASSIGNMENTS_KEY,
};
use openflare_compute_call::{
    host_fingerprint, Verifier, DEPLOYMENT_HEADER, GRANT_HEADER, NODE_HEADER, PROBE_PATH,
};
use openflare_probe::{telemetry::HostSample, ProbeCollector, ProbeCollectorConfig};
use serde::Deserialize;
use std::net::SocketAddr;
use std::sync::Arc;
use std::{
    collections::BTreeMap,
    path::{Path, PathBuf},
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
use tokio::net::{TcpStream, UnixStream};

const CONFIG_SYNC_VERSION: u8 = 1;
const HEARTBEAT_INTERVAL: Duration = Duration::from_secs(5);
const FAST_ONBOARDING_INTERVAL: Duration = Duration::from_secs(2);
const ONBOARDING_KEY: &str = "compute_onboarding.v1";
const SELF_PROBE_TIMEOUT: Duration = Duration::from_secs(2);

#[derive(Deserialize)]
struct Manifest {
    version: u8,
    resources: BTreeMap<String, AssignmentOffer>,
}

pub(crate) struct OnboardingConfig {
    pub(crate) server_url: String,
    pub(crate) token: String,
    pub(crate) control_socket: PathBuf,
    pub(crate) invoke_socket: Option<PathBuf>,
    pub(crate) direct_listen: Option<SocketAddr>,
    pub(crate) direct_url: Option<String>,
    pub(crate) direct_tls: bool,
    pub(crate) host_fingerprint_override: Option<String>,
    pub(crate) managed: Arc<Managed>,
    pub(crate) verifier: Verifier,
}

pub(crate) fn read_token(token_file: &Path) -> Result<String> {
    let token = std::fs::read_to_string(token_file).context("read compute node token")?;
    let token = token.trim();
    ensure!(!token.is_empty(), "compute node token is empty");
    Ok(token.to_owned())
}

pub(crate) async fn run(cfg: OnboardingConfig) -> Result<()> {
    let (base_url, client) = controller_client(
        &cfg.server_url,
        &format!("openflare-compute/{}", crate::VERSION),
    )?;
    let relay_state_dir = cfg
        .control_socket
        .parent()
        .unwrap_or_else(|| Path::new("/tmp"))
        .join("relay-state");
    let parsed_base_url = reqwest::Url::parse(&base_url).context("invalid controller URL")?;
    let relay_agent = Arc::new(RelayAgent::new(
        parsed_base_url,
        client.clone(),
        cfg.token.clone(),
        cfg.managed.clone(),
        cfg.verifier.clone(),
        relay_state_dir,
    ));
    let controller = Controller::new(base_url, client, cfg.token.clone(), true);
    let collector = ProbeCollector::new(ProbeCollectorConfig {
        fallback_disk_path: cfg.control_socket.parent().map(Path::to_path_buf),
        excluded_nic_keywords: Vec::new(),
    });
    let executor = Executor::open(cfg.control_socket.clone(), None)?;
    tokio::select! {
        () = executor.run(&controller) => Ok(()),
        result = heartbeats(&controller, &executor, collector, cfg, relay_agent) => result,
    }
}

async fn heartbeats(
    controller: &Controller,
    executor: &Executor,
    mut collector: ProbeCollector,
    cfg: OnboardingConfig,
    relay_agent: Arc<RelayAgent>,
) -> Result<()> {
    let mut retry = RetryDelay::default();
    let fingerprint = cfg
        .host_fingerprint_override
        .as_deref()
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_owned)
        .or_else(host_fingerprint);
    let invoke_socket_str = cfg
        .invoke_socket
        .as_ref()
        .map(|path| path.to_string_lossy().into_owned());
    let mut startup_logged = false;

    loop {
        // Probe local path listeners in priority order: Unix socket first, then Direct HTTP(S).
        let invoke_socket_ready = match &cfg.invoke_socket {
            Some(path) => probe_self_unix(path, &cfg.token).await,
            None => false,
        };
        let direct_self_probe_ok = match cfg.direct_listen {
            Some(addr) => probe_self_direct(addr, cfg.direct_tls, &cfg.token).await,
            None => false,
        };
        if !startup_logged {
            tracing::info!(
                invoke_socket_ready,
                direct_self_probe_ok,
                host_fingerprint = fingerprint.as_deref().unwrap_or("none"),
                "Compute startup local path discovery completed"
            );
            startup_logged = true;
        }

        let connected_relays: Vec<ConnectedRelayReport> = relay_agent.connected_reports().await;
        let basic = collector.collect_basic_info(crate::VERSION, None, None);
        let metrics = collector.collect_metrics();
        let mut payload = serde_json::to_value(HostSample::new(basic, &metrics))?;
        payload["config_sync_version"] = CONFIG_SYNC_VERSION.into();
        payload["version"] = crate::VERSION.into();
        payload["edge_ingress_supported"] = true.into();
        payload["direct_ingress"] = direct_self_probe_ok.into();
        payload["direct_self_probe_ok"] = direct_self_probe_ok.into();
        payload["invoke_socket_ready"] = invoke_socket_ready.into();
        if let Some(fp) = &fingerprint {
            payload["host_fingerprint"] = fp.as_str().into();
        }
        if let Some(sock) = &invoke_socket_str {
            payload["invoke_socket_path"] = sock.as_str().into();
        }
        if let Some(addr) = cfg.direct_listen {
            payload["direct_listen"] = addr.to_string().into();
        }
        if let Some(url) = &cfg.direct_url {
            payload["direct_url"] = url.as_str().into();
        }
        if !connected_relays.is_empty() {
            payload["connected_relays"] = serde_json::to_value(&connected_relays)?;
        }
        if let Some(capacity) = executor.capacity().await {
            payload["compute_capacity"] = capacity;
        }
        let metrics = executor.take_metrics().await;
        if !metrics.is_empty() {
            payload["compute_metrics"] = metrics.into();
        }

        match controller.heartbeat::<Manifest>(payload).await {
            Ok(Some(manifest)) => {
                ensure!(
                    manifest.version == CONFIG_SYNC_VERSION,
                    "unsupported compute configuration protocol"
                );
                if let Some(offer) = manifest.resources.get(ASSIGNMENTS_KEY) {
                    executor.offer(&offer.sha256, &offer.inline_json);
                }
                let mut fast_resync = false;
                if let Some(offer) = manifest.resources.get(ONBOARDING_KEY) {
                    match serde_json::from_str::<OnboardingDirective>(&offer.inline_json) {
                        Ok(directive) => {
                            let was_active = relay_agent.is_active().await;
                            match relay_agent.reconcile(directive).await {
                                Ok(is_active) => {
                                    if was_active != is_active {
                                        fast_resync = true;
                                    }
                                }
                                Err(err) => {
                                    tracing::warn!(%err, "failed to reconcile Compute Relay sessions");
                                }
                            }
                        }
                        Err(err) => {
                            tracing::warn!(%err, "invalid compute onboarding directive payload");
                        }
                    }
                }
                retry = RetryDelay::default();
                let delay = if fast_resync {
                    FAST_ONBOARDING_INTERVAL
                } else {
                    HEARTBEAT_INTERVAL
                };
                tokio::time::sleep(delay).await;
            }
            Ok(None) => anyhow::bail!("compute node token was rejected by the controller"),
            Err(error) => {
                tracing::warn!(%error, "compute heartbeat failed");
                retry.wait().await;
            }
        }
    }
}

async fn probe_self_unix(path: &Path, token: &str) -> bool {
    let Ok(Ok(stream)) = tokio::time::timeout(SELF_PROBE_TIMEOUT, UnixStream::connect(path)).await
    else {
        return false;
    };
    send_self_probe_http(stream, token).await
}

async fn probe_self_direct(addr: SocketAddr, tls: bool, token: &str) -> bool {
    let port = addr.port();
    let target = SocketAddr::from(([127, 0, 0, 1], port));
    let Ok(Ok(stream)) = tokio::time::timeout(SELF_PROBE_TIMEOUT, TcpStream::connect(target)).await
    else {
        return false;
    };
    if !tls {
        return send_self_probe_http(stream, token).await;
    }
    // Loopback TLS listener self-check accepts its own configured server certificate regardless of SAN.
    let verifier = Arc::new(LoopbackSelfCertVerifier);
    let Ok(cfg) = rustls::ClientConfig::builder_with_provider(Arc::new(
        rustls::crypto::ring::default_provider(),
    ))
    .with_safe_default_protocol_versions()
    .map(|b| {
        b.dangerous()
            .with_custom_certificate_verifier(verifier)
            .with_no_client_auth()
    }) else {
        return false;
    };
    let Ok(server_name) = rustls::pki_types::ServerName::try_from("localhost") else {
        return false;
    };
    let connector = tokio_rustls::TlsConnector::from(Arc::new(cfg));
    let Ok(Ok(tls_stream)) =
        tokio::time::timeout(SELF_PROBE_TIMEOUT, connector.connect(server_name, stream)).await
    else {
        return false;
    };
    send_self_probe_http(tls_stream, token).await
}

async fn send_self_probe_http<S: AsyncRead + AsyncWrite + Unpin>(
    mut stream: S,
    token: &str,
) -> bool {
    let now = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0);
    let Some(grant) = Verifier::sign_self_probe_grant(token, 1, now + 30) else {
        return false;
    };
    let request = format!(
        "HEAD {PROBE_PATH} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n{NODE_HEADER}: 1\r\n{DEPLOYMENT_HEADER}: 0\r\n{GRANT_HEADER}: {grant}\r\n\r\n"
    );
    let fut = async {
        stream.write_all(request.as_bytes()).await.ok()?;
        let mut buf = [0u8; 512];
        let mut read = 0;
        while read < buf.len() {
            let n = stream.read(&mut buf[read..]).await.ok()?;
            if n == 0 {
                break;
            }
            read += n;
            if buf[..read].windows(4).any(|w| w == b"\r\n\r\n") {
                break;
            }
        }
        let text = std::str::from_utf8(&buf[..read]).ok()?;
        let first_line = text.lines().next()?;
        Some(first_line.starts_with("HTTP/1.1 204") || first_line.starts_with("HTTP/1.0 204"))
    };
    tokio::time::timeout(SELF_PROBE_TIMEOUT, fut)
        .await
        .ok()
        .flatten()
        .unwrap_or(false)
}

#[derive(Debug)]
struct LoopbackSelfCertVerifier;

impl rustls::client::danger::ServerCertVerifier for LoopbackSelfCertVerifier {
    fn verify_server_cert(
        &self,
        _end_entity: &rustls::pki_types::CertificateDer<'_>,
        _intermediates: &[rustls::pki_types::CertificateDer<'_>],
        _server_name: &rustls::pki_types::ServerName<'_>,
        _ocsp_response: &[u8],
        _now: rustls::pki_types::UnixTime,
    ) -> std::result::Result<rustls::client::danger::ServerCertVerified, rustls::Error> {
        Ok(rustls::client::danger::ServerCertVerified::assertion())
    }

    fn verify_tls12_signature(
        &self,
        _message: &[u8],
        _cert: &rustls::pki_types::CertificateDer<'_>,
        _dss: &rustls::DigitallySignedStruct,
    ) -> std::result::Result<rustls::client::danger::HandshakeSignatureValid, rustls::Error> {
        Ok(rustls::client::danger::HandshakeSignatureValid::assertion())
    }

    fn verify_tls13_signature(
        &self,
        _message: &[u8],
        _cert: &rustls::pki_types::CertificateDer<'_>,
        _dss: &rustls::DigitallySignedStruct,
    ) -> std::result::Result<rustls::client::danger::HandshakeSignatureValid, rustls::Error> {
        Ok(rustls::client::danger::HandshakeSignatureValid::assertion())
    }

    fn supported_verify_schemes(&self) -> Vec<rustls::SignatureScheme> {
        vec![
            rustls::SignatureScheme::RSA_PKCS1_SHA256,
            rustls::SignatureScheme::ECDSA_NISTP256_SHA256,
            rustls::SignatureScheme::ED25519,
            rustls::SignatureScheme::RSA_PSS_SHA256,
        ]
    }
}
