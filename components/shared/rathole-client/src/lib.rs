use anyhow::{bail, Result};
use base64::{engine::general_purpose::STANDARD, Engine};
use serde::Serialize;
use snowstorm::{Builder, NoiseStream};
use std::collections::{BTreeMap, HashMap};
use std::fs::OpenOptions;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;
use tokio::sync::{broadcast, Mutex};

// Must stay aligned with `openflare_relay::rathole_mgr::NOISE_PROBE_{REQUEST,RESPONSE}`.
pub const NOISE_PROBE_REQUEST: [u8; 4] = *b"OFPB";
pub const NOISE_PROBE_RESPONSE: [u8; 4] = *b"OFOK";

const STABLE_PROBE_INTERVAL: Duration = Duration::from_secs(60);
const PROBE_BACKOFF_MIN: Duration = Duration::from_secs(10);
const PROBE_BACKOFF_MAX: Duration = Duration::from_secs(60);

/// Decouples Noise probing from heartbeats: probes immediately on change or failure,
/// uses exponential backoff when degraded, and settles to 60s when healthy and attached.
#[derive(Debug, Default)]
pub struct ProbeSchedule {
    last_probe_at: Option<Instant>,
    consecutive_failures: u32,
}

impl ProbeSchedule {
    pub fn should_probe(
        &self,
        changed: bool,
        force: bool,
        healthy_attached: bool,
        now: Instant,
    ) -> bool {
        if force || changed {
            return true;
        }
        let Some(last) = self.last_probe_at else {
            return true;
        };
        let interval = if healthy_attached {
            STABLE_PROBE_INTERVAL
        } else {
            let shift = self.consecutive_failures.saturating_sub(1).min(3);
            PROBE_BACKOFF_MIN
                .saturating_mul(1u32 << shift)
                .min(PROBE_BACKOFF_MAX)
        };
        now.duration_since(last) >= interval
    }

    pub fn record(&mut self, succeeded: bool, now: Instant) {
        self.last_probe_at = Some(now);
        self.consecutive_failures = if succeeded {
            0
        } else {
            self.consecutive_failures.saturating_add(1)
        };
    }
}

/// Keeps the current primary through brief RTT changes and promotes a verified backup on failure.
#[derive(Debug, Default)]
pub struct PrimarySelection {
    current: Option<u64>,
    reviewed_at: Option<Instant>,
}

impl PrimarySelection {
    pub fn select(
        &mut self,
        links: impl Iterator<Item = (u64, i64, bool)>,
        now: Instant,
    ) -> Option<(u64, bool)> {
        let mut best = None;
        let mut current = None;
        for (id, rtt, verified) in links {
            let rank = (!verified, rtt, id);
            if best.is_none_or(|best| rank < best) {
                best = Some(rank);
            }
            if self.current == Some(id) {
                current = Some(rank);
            }
        }
        let Some(best) = best else {
            *self = Self::default();
            return None;
        };
        let selected = if let Some(current) = current.filter(|current| !current.0 || best.0) {
            let due = self
                .reviewed_at
                .is_none_or(|last| now.duration_since(last) >= Duration::from_secs(60));
            if due {
                self.reviewed_at = Some(now);
            }
            if due && materially_faster(best.1, current.1) {
                best
            } else {
                current
            }
        } else {
            self.reviewed_at = Some(now);
            best
        };
        let previous = self.current.replace(selected.2);
        Some((selected.2, previous != self.current))
    }
}

pub fn materially_faster(candidate_ms: i64, current_ms: i64) -> bool {
    candidate_ms > 0
        && current_ms.saturating_sub(candidate_ms) >= 15
        && candidate_ms.saturating_mul(4) <= current_ms.saturating_mul(3)
}

/// Requires two consecutive results against the same incumbent before replacing a session.
#[derive(Debug, Default)]
pub struct AttachmentChallenger(Option<(u64, u64)>);

impl AttachmentChallenger {
    pub fn pending(&self) -> Option<u64> {
        self.0.map(|(candidate, _)| candidate)
    }

    pub fn observe(&mut self, candidate: (u64, i64), incumbent: (u64, i64)) -> bool {
        if !materially_faster(candidate.1, incumbent.1) {
            self.0 = None;
            return false;
        }
        let pair = (candidate.0, incumbent.0);
        if self.0 == Some(pair) {
            self.0 = None;
            true
        } else {
            self.0 = Some(pair);
            false
        }
    }
}

#[derive(Debug, Clone)]
pub struct RatholeClientServiceSpec {
    pub service_name: String,
    pub service_type: String,
    pub local_addr: String,
    pub token: String,
    pub nodelay: bool,
}

#[derive(Debug, Clone)]
pub struct RatholeRelaySpec {
    pub relay_id: u64,
    pub relay_public_id: String,
    pub remote_addr: String,
    pub transport: String,
    pub noise_public_key: String,
    pub proxy_url: Option<String>,
    pub primary_service_name: String,
    pub services: Vec<RatholeClientServiceSpec>,
}

#[derive(Debug, Clone)]
pub struct RatholeClientStatus {
    pub relay_id: u64,
    pub relay_public_id: String,
    pub service_name: String,
    pub transport: String,
    pub active: bool,
}

pub struct RatholeClientPool {
    dir: PathBuf,
    tasks: Mutex<HashMap<u64, RunningClientTask>>,
}

struct RunningClientTask {
    relay_public_id: String,
    service_name: String,
    transport: String,
    signature: String,
    toml_path: PathBuf,
    applied: String,
    shutdown_tx: broadcast::Sender<bool>,
    handle: tokio::task::JoinHandle<()>,
}

#[derive(Serialize)]
struct RatholeClientDoc {
    client: RatholeClientConfig,
}

#[derive(Serialize)]
struct RatholeClientConfig {
    remote_addr: String,
    transport: RatholeClientTransport,
    services: BTreeMap<String, RatholeClientService>,
}

#[derive(Serialize)]
struct RatholeClientTransport {
    #[serde(rename = "type")]
    transport_type: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    tcp: Option<RatholeTcpSection>,
    #[serde(skip_serializing_if = "Option::is_none")]
    noise: Option<RatholeClientNoise>,
    #[serde(skip_serializing_if = "Option::is_none")]
    websocket: Option<RatholeClientWebsocket>,
}

#[derive(Serialize)]
struct RatholeTcpSection {
    proxy: String,
}

#[derive(Serialize)]
struct RatholeClientNoise {
    pattern: &'static str,
    remote_public_key: String,
}

#[derive(Serialize)]
struct RatholeClientWebsocket {
    tls: bool,
}

#[derive(Serialize)]
struct RatholeClientService {
    #[serde(rename = "type")]
    service_type: String,
    local_addr: String,
    token: String,
    nodelay: bool,
}

impl RatholeClientPool {
    pub fn new(dir: PathBuf) -> Self {
        Self {
            dir,
            tasks: Mutex::new(HashMap::new()),
        }
    }

    pub async fn reconcile(&self, desired: Vec<RatholeRelaySpec>) -> Result<()> {
        std::fs::create_dir_all(&self.dir)?;
        let mut desired_by_relay = HashMap::with_capacity(desired.len());
        for spec in desired {
            if !spec.services.is_empty() {
                desired_by_relay.insert(spec.relay_id, spec);
            }
        }

        let mut guard = self.tasks.lock().await;
        for (&relay_id, spec) in &desired_by_relay {
            let transport = spec.transport.trim().to_ascii_lowercase();
            let transport = if transport.is_empty() {
                "noise".to_owned()
            } else {
                transport
            };
            if transport == "noise" && spec.noise_public_key.trim().is_empty() {
                bail!("noise transport selected for relay {relay_id} without remote public key");
            }
            let proxy_url = spec
                .proxy_url
                .as_deref()
                .map(str::trim)
                .unwrap_or("")
                .to_owned();
            let mut services_map = BTreeMap::new();
            for svc in &spec.services {
                services_map.insert(
                    svc.service_name.clone(),
                    RatholeClientService {
                        service_type: svc.service_type.clone(),
                        local_addr: svc.local_addr.clone(),
                        token: svc.token.clone(),
                        nodelay: svc.nodelay,
                    },
                );
            }
            let doc = build_client_doc(
                spec.remote_addr.clone(),
                &transport,
                spec.noise_public_key.trim(),
                &proxy_url,
                services_map,
            );
            let toml_text = toml::to_string_pretty(&doc)?;
            let signature = format!(
                "{}:{}:{}:{}",
                spec.remote_addr, transport, spec.noise_public_key, proxy_url
            );

            let needs_spawn = match guard.get(&relay_id) {
                Some(existing) => existing.signature != signature || existing.handle.is_finished(),
                None => true,
            };

            if needs_spawn {
                if let Some(old) = guard.remove(&relay_id) {
                    let _ = old.shutdown_tx.send(true);
                    old.handle.abort();
                }
                let path = self.dir.join(format!("client-relay-{relay_id}.toml"));
                write_file_0600(&path, &toml_text)?;
                let mut running = spawn_rathole_client(
                    spec.relay_public_id.clone(),
                    spec.primary_service_name.clone(),
                    transport,
                    path,
                    signature,
                );
                running.applied = toml_text;
                guard.insert(relay_id, running);
            } else if let Some(existing) = guard.get_mut(&relay_id) {
                if existing.applied != toml_text {
                    write_file_0600(&existing.toml_path, &toml_text)?;
                    existing.applied = toml_text;
                }
                existing.service_name = spec.primary_service_name.clone();
            }
        }

        let obsolete_ids: Vec<u64> = guard
            .keys()
            .filter(|id| !desired_by_relay.contains_key(id))
            .copied()
            .collect();
        let mut retiring = Vec::new();
        for id in obsolete_ids {
            if let Some(old) = guard.remove(&id) {
                retiring.push(old);
            }
        }
        drop(guard);

        if !retiring.is_empty() {
            tokio::spawn(async move {
                tokio::time::sleep(Duration::from_millis(1500)).await;
                for old in retiring {
                    let _ = old.shutdown_tx.send(true);
                    let _ = tokio::time::timeout(Duration::from_secs(2), old.handle).await;
                }
            });
        }
        Ok(())
    }

    pub async fn statuses(&self) -> Vec<RatholeClientStatus> {
        let guard = self.tasks.lock().await;
        guard
            .iter()
            .map(|(&relay_id, task)| RatholeClientStatus {
                relay_id,
                relay_public_id: task.relay_public_id.clone(),
                service_name: task.service_name.clone(),
                transport: task.transport.clone(),
                active: !task.handle.is_finished(),
            })
            .collect()
    }

    pub async fn shutdown_all(&self) {
        let mut guard = self.tasks.lock().await;
        for (_, old) in guard.drain() {
            let _ = old.shutdown_tx.send(true);
            old.handle.abort();
        }
    }
}

/// Measures a connection to the configured Noise responder on its ingress port.
/// When `explicit_probe` is true, sends the first-class probe frame and expects its reply
/// so the responder never logs an early EOF. Legacy mode stays handshake-only for older Edges.
pub async fn probe_noise(
    host: &str,
    port: u16,
    public_key: &str,
    proxy: Option<&str>,
    explicit_probe: bool,
    timeout: Duration,
) -> Option<i64> {
    let host = host.trim().trim_start_matches('[').trim_end_matches(']');
    let key = STANDARD.decode(public_key.trim()).ok()?;
    if host.is_empty() || port == 0 || key.len() != 32 {
        return None;
    }
    let started = Instant::now();
    let handshake = async {
        let stream = connect_probe_socket(host, port, proxy).await?;
        let initiator = Builder::new("Noise_NK_25519_ChaChaPoly_BLAKE2s".parse()?)
            .remote_public_key(&key)
            .build_initiator()?;
        let mut noise = NoiseStream::handshake(stream, initiator).await?;
        if explicit_probe {
            noise.write_all(&NOISE_PROBE_REQUEST).await?;
            noise.flush().await?;
            let mut reply = [0u8; 4];
            noise.read_exact(&mut reply).await?;
            if reply != NOISE_PROBE_RESPONSE {
                bail!("unexpected tunnel noise probe reply");
            }
            let _ = noise.shutdown().await;
        }
        Ok::<_, anyhow::Error>(started.elapsed().as_millis().max(1) as i64)
    };
    tokio::time::timeout(timeout, handshake).await.ok()?.ok()
}

async fn connect_probe_socket(host: &str, port: u16, proxy: Option<&str>) -> Result<TcpStream> {
    let Some(proxy) = proxy else {
        return Ok(TcpStream::connect((host, port)).await?);
    };
    let proxy = url::Url::parse(proxy)?;
    let (Some(proxy_host), Some(proxy_port)) = (proxy.host_str(), proxy.port()) else {
        bail!("invalid connector proxy address");
    };
    let password = proxy.password().unwrap_or_default();
    let authenticated = !proxy.username().is_empty() || proxy.password().is_some();
    let mut stream = TcpStream::connect((proxy_host, proxy_port)).await?;
    match proxy.scheme() {
        "socks5" => {
            let auth = authenticated.then(|| async_socks5::Auth {
                username: proxy.username().into(),
                password: password.into(),
            });
            async_socks5::connect(&mut stream, (host, port), auth).await?;
        }
        "http" if authenticated => {
            async_http_proxy::http_connect_tokio_with_basic_auth(
                &mut stream,
                host,
                port,
                proxy.username(),
                password,
            )
            .await?;
        }
        "http" => async_http_proxy::http_connect_tokio(&mut stream, host, port).await?,
        _ => bail!("unsupported connector proxy scheme"),
    }
    Ok(stream)
}

/// Formats `host:port`, bracketing bare IPv6 addresses when needed.
pub fn format_host_port(host: &str, port: u16) -> Option<String> {
    let trimmed = host.trim();
    if trimmed.is_empty() || port == 0 {
        return None;
    }
    if trimmed.contains(':') && !trimmed.starts_with('[') {
        Some(format!("[{trimmed}]:{port}"))
    } else {
        Some(format!("{trimmed}:{port}"))
    }
}

fn spawn_rathole_client(
    relay_public_id: String,
    service_name: String,
    transport: String,
    toml_path: PathBuf,
    signature: String,
) -> RunningClientTask {
    let (shutdown_tx, shutdown_rx) = broadcast::channel(1);
    let cli_path = toml_path.clone();
    let cli = rathole::Cli {
        config_path: Some(cli_path.clone()),
        server: false,
        client: true,
        genkey: None,
    };
    let handle = tokio::spawn(async move {
        if let Err(err) = rathole::run(cli, shutdown_rx).await {
            tracing::error!(%err, path = %cli_path.display(), "rathole client task exited");
        }
    });
    RunningClientTask {
        relay_public_id,
        service_name,
        transport,
        signature,
        toml_path,
        applied: String::new(),
        shutdown_tx,
        handle,
    }
}

fn build_client_doc(
    remote_addr: String,
    transport: &str,
    noise_public_key: &str,
    proxy_url: &str,
    services: BTreeMap<String, RatholeClientService>,
) -> RatholeClientDoc {
    let tcp = (!proxy_url.is_empty()).then(|| RatholeTcpSection {
        proxy: proxy_url.to_owned(),
    });
    let transport_cfg = match transport {
        "noise" => RatholeClientTransport {
            transport_type: "noise".to_owned(),
            tcp,
            noise: Some(RatholeClientNoise {
                pattern: "Noise_NK_25519_ChaChaPoly_BLAKE2s",
                remote_public_key: noise_public_key.to_owned(),
            }),
            websocket: None,
        },
        "websocket" => RatholeClientTransport {
            transport_type: "websocket".to_owned(),
            tcp,
            noise: None,
            websocket: Some(RatholeClientWebsocket { tls: false }),
        },
        _ => RatholeClientTransport {
            transport_type: "tcp".to_owned(),
            tcp,
            noise: None,
            websocket: None,
        },
    };
    RatholeClientDoc {
        client: RatholeClientConfig {
            remote_addr,
            transport: transport_cfg,
            services,
        },
    }
}

fn write_file_0600(path: &Path, content: &str) -> Result<()> {
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent)?;
    }
    let mut options = OpenOptions::new();
    options.create(true).write(true).truncate(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600);
    }
    let mut file = options.open(path)?;
    file.write_all(content.as_bytes())?;
    file.flush()?;
    file.sync_all()?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        file.set_permissions(std::fs::Permissions::from_mode(0o600))?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn generates_valid_rathole_client_toml_with_noise_and_proxy() {
        let mut services = BTreeMap::new();
        services.insert(
            "compute_node_1".to_owned(),
            RatholeClientService {
                service_type: "tcp".to_owned(),
                local_addr: "127.0.0.1:45123".to_owned(),
                token: "cmp_abc".to_owned(),
                nodelay: true,
            },
        );
        let doc = build_client_doc(
            "relay.example.com:7443".into(),
            "noise",
            "pubkey==",
            "socks5://127.0.0.1:1080",
            services,
        );
        let rendered = toml::to_string_pretty(&doc).expect("serialize");
        assert!(rendered.contains("type = \"noise\""));
        assert!(rendered.contains("remote_public_key = \"pubkey==\""));
        assert!(rendered.contains("proxy = \"socks5://127.0.0.1:1080\""));
    }

    #[test]
    fn formats_ipv4_hostname_and_ipv6_endpoints() {
        assert_eq!(format_host_port("", 7443), None);
        assert_eq!(format_host_port("127.0.0.1", 0), None);
        assert_eq!(
            format_host_port(" 198.51.100.10 ", 7443).as_deref(),
            Some("198.51.100.10:7443")
        );
        assert_eq!(format_host_port("::1", 7443).as_deref(), Some("[::1]:7443"));
        assert_eq!(
            format_host_port("[::1]", 7443).as_deref(),
            Some("[::1]:7443")
        );
    }

    #[test]
    fn probe_schedule_settles_to_60s_when_healthy_and_backs_off_on_failure() {
        let mut schedule = ProbeSchedule::default();
        let t0 = Instant::now();
        assert!(schedule.should_probe(false, false, true, t0));
        schedule.record(true, t0);
        assert!(!schedule.should_probe(false, false, true, t0 + Duration::from_secs(59)));
        assert!(schedule.should_probe(false, false, true, t0 + Duration::from_secs(60)));
        assert!(schedule.should_probe(true, false, true, t0 + Duration::from_secs(1)));
        assert!(schedule.should_probe(false, true, true, t0 + Duration::from_secs(1)));

        // Degraded failure backs off 10s -> 20s -> 40s -> 60s.
        schedule.record(false, t0);
        assert!(!schedule.should_probe(false, false, false, t0 + Duration::from_secs(9)));
        assert!(schedule.should_probe(false, false, false, t0 + Duration::from_secs(10)));
        schedule.record(false, t0 + Duration::from_secs(10));
        assert!(!schedule.should_probe(false, false, false, t0 + Duration::from_secs(29)));
        assert!(schedule.should_probe(false, false, false, t0 + Duration::from_secs(30)));
        schedule.record(false, t0 + Duration::from_secs(30));
        assert!(schedule.should_probe(false, false, false, t0 + Duration::from_secs(70)));
        schedule.record(false, t0 + Duration::from_secs(70));
        assert!(!schedule.should_probe(false, false, false, t0 + Duration::from_secs(129)));
        assert!(schedule.should_probe(false, false, false, t0 + Duration::from_secs(130)));
        schedule.record(true, t0 + Duration::from_secs(130));
        assert!(schedule.should_probe(false, false, false, t0 + Duration::from_secs(140)));
    }
}
