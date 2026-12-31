use crate::config::SnapshotStore;
use openflare_ofc::peer::CachePeers;
pub(crate) use compute::read_control_body;
use compute::{decode_bounded_response, ApiResponse, RetryDelay};
pub(crate) use openflare_compute_call::control as compute;
use openflare_mesh::{
    Advertisement, ChannelKind, IncomingRelay, LsdbSnapshot, Mesh, MeshConfig, PeerEntry,
    RelayHandler, RpcHandler, RpcRouter, MAX_LSDB_BYTES,
};
pub(crate) mod compute_probe;
pub(crate) mod compute_routing;
pub(crate) mod config_sync;
mod node_ip;
mod pages_sync;
mod site_sync;
pub(crate) mod update;
mod websocket;

use config_sync::{Manifest, PERFORMANCE_KEY, TUNNEL_ROUTING_KEY};
use site_sync::{ActiveConfigMeta, SiteSync};

use crate::config::{self, AppliedConfig, CertificateKeyRing};
use crate::pages::PagesReleases;
use crate::protocol::config::TunnelRoutingSnapshot;
use crate::runtime::{
    performance::{LivePolicy, NodePolicy},
    tunnel_ingress::{self, TunnelIngress},
    tunnel_routing::LiveTunnelRouting,
    Listeners,
};
use crate::telemetry::{AccessLogSpool, HostCollector, HostTelemetry, NodeAccessLog};
use crate::{edge_user_agent, EDGE_VERSION};
use anyhow::{Context, Result};
use async_trait::async_trait;
use pingora::server::ShutdownWatch;
use pingora::services::background::BackgroundService;
use rand::RngCore;
use reqwest::Client;
use serde::{Deserialize, Serialize};
use serde_json::json;
use std::path::{Path, PathBuf};
use std::sync::{Arc, OnceLock};
use std::time::Duration;
use tokio::sync::{watch, Notify};

#[derive(Clone)]
pub struct Runtime {
    base_url: String,
    token_type: TokenType,
    token: String,
    state_dir: PathBuf,
    state: SnapshotStore,
    pages_releases: PagesReleases,
    pages_ofpd: crate::pages::ofpd::Reader,
    mesh: Arc<OnceLock<Arc<Mesh>>>,
    http_cache_rpc: Option<Arc<dyn RpcHandler>>,
    http_cache_purger: Option<crate::proxy::cache::CachePurger>,
    cache_peers: CachePeers,
    block_cache: Arc<openflare_ofc::Cache>,
    keys: CertificateKeyRing,
    offline_tls: Option<crate::offline_tls::OfflineTls>,
    client: Client,
    access_logs: AccessLogSpool,
    listeners: Listeners,
    geo_ip: crate::geoip::GeoIpStore,
    performance: LivePolicy,
    initial_ofc_port: u16,
    tunnel_routing: LiveTunnelRouting,
    tunnel_ingress: Arc<TunnelIngress>,
    node_ip: node_ip::NodeIpResolver,
    ready: watch::Sender<bool>,
    heartbeat_received: Arc<Notify>,
    compute_executor: Option<compute::Executor>,
    compute_invoke_socket: Option<String>,
    host_fingerprint: String,
    compute_routes: compute_routing::RemoteRoutes,
    compute_probes: compute_probe::ProbeTargets,
    compute_paths: crate::proxy::compute_paths::PathQuality,
    compute_observations: compute_probe::ObservationRecorder,
}

struct PeerStreams {
    mesh: Arc<Mesh>,
    compute: crate::compute::Ingress,
    tunnel: crate::tunnel::Ingress,
}

#[async_trait]
impl RelayHandler for PeerStreams {
    async fn handle_relay(&self, relay: IncomingRelay) -> Result<()> {
        match relay.channel {
            ChannelKind::ComputeRelay if relay.prefix == crate::compute::STREAM_PREFIX => {
                self.compute.serve(&self.mesh, relay).await
            }
            ChannelKind::TunnelRelay if relay.prefix == crate::tunnel::STREAM_PREFIX => {
                self.tunnel.serve(&self.mesh, relay).await
            }
            _ => anyhow::bail!("unexpected mesh relay stream prefix {}", relay.prefix),
        }
    }
}

async fn bind_mesh_with_retry(node_id: &str, peer_port: u16) -> Result<Arc<Mesh>> {
    const MAX_ATTEMPTS: usize = 16;
    const RETRY_DELAY: Duration = Duration::from_millis(250);
    let mut attempt = 1usize;
    loop {
        match Mesh::bind(node_id, peer_port, MeshConfig::default()) {
            Ok(mesh) => return Ok(mesh),
            Err(error) if attempt < MAX_ATTEMPTS => {
                tracing::debug!(attempt, port = peer_port, %error, "mesh port busy on startup; retrying");
                attempt += 1;
                tokio::time::sleep(RETRY_DELAY).await;
            }
            Err(error) => return Err(error),
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum TokenType {
    Discovery,
    Node,
}

// The u128 spool keys are private to this node. The controller sees only
// immutable batch membership and the per-request identity in each log.
#[derive(Serialize)]
struct ReportedBatch {
    batch_id: String,
    issued_at: u64,
    logs: Vec<NodeAccessLog>,
}

// The controller and Edge ship as a coordinated upgrade. A response from
// another schema cannot authorize spool deletion or detail capture.
const EDGE_SCHEMA_VERSION: u8 = 3;

fn require_edge_schema(version: u8) -> Result<()> {
    anyhow::ensure!(
        version == EDGE_SCHEMA_VERSION,
        "unsupported Edge report schema; upgrade controller and Edge together"
    );
    Ok(())
}

#[derive(Serialize)]
struct NodePayload<'a> {
    schema_version: u8,
    name: &'a str,
    ip: &'a str,
    listener_families: Option<[bool; 2]>,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    ipv4_probe_expired: bool,
    version: &'a str,
    current_version: &'a str,
    latest_config_version: &'a str,
    edge_status: &'a str,
    edge_message: &'a str,
    engine: &'a str,
    contract_version: u8,
    config_sync_version: u8,
    edge_update_supported: bool,
    edge_update_ready: bool,
    #[serde(skip_serializing_if = "str::is_empty")]
    host_fingerprint: &'a str,
    #[serde(skip_serializing_if = "str::is_empty")]
    compute_invoke_socket: &'a str,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    compute_executor_supported: bool,
    compute_routing_supported: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    compute_capacity: Option<serde_json::Value>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    compute_metrics: Vec<serde_json::Value>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    compute_path_observations: Vec<compute_probe::PathObservationReport>,
    #[serde(skip_serializing_if = "Option::is_none")]
    ofc_peer: Option<Advertisement>,
    #[serde(skip_serializing_if = "Option::is_none")]
    tunnel_ingress: Option<tunnel_ingress::Report>,
    // Always send an array, even when there are no pending batches.
    access_log_batches: Vec<ReportedBatch>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    access_log_details: Vec<crate::telemetry::detail::Attachment>,
    #[serde(skip_serializing_if = "str::is_empty")]
    last_error: &'a str,
    #[serde(flatten, skip_serializing_if = "Option::is_none")]
    telemetry: Option<HostTelemetry>,
}

#[derive(Debug, Deserialize)]
struct Registration {
    #[serde(default)]
    schema_version: u8,
    node_id: String,
    agent_token: String,
}

#[derive(Debug, Default, Clone, Serialize, Deserialize)]
struct PersistedIdentity {
    node_id: String,
    agent_token: String,
    registration_key: Option<String>,
}

#[derive(Deserialize)]
struct Heartbeat {
    server_version: Option<String>,
    server_build_time: Option<String>,
    #[serde(default)]
    schema_version: u8,
    config: Manifest,
    access_log_receipts: Option<Vec<String>>,
    #[serde(default)]
    retry_health_events: bool,
    access_detail_scope: Option<serde_json::Value>,
    #[serde(default)]
    agent_settings: Option<AgentSettings>,
    compute_routes: Option<Vec<compute_routing::RemoteRoute>>,
    compute_releases: Option<Vec<compute_routing::ActiveRelease>>,
    compute_probes: Option<Vec<compute_probe::ConnectivityTarget>>,
}

impl Heartbeat {
    fn acknowledged(&self, sent: &[ReportedBatch]) -> Vec<String> {
        let Some(receipts) = &self.access_log_receipts else {
            return Vec::new();
        };
        sent.iter()
            .filter(|batch| receipts.contains(&batch.batch_id))
            .map(|batch| batch.batch_id.clone())
            .collect()
    }
}

#[derive(Debug, Deserialize)]
struct AgentSettings {
    #[serde(default = "default_heartbeat_interval")]
    heartbeat_interval: u32,
    #[serde(default)]
    restart_edge_now: bool,
    edge_update: Option<update::Settings>,
}

fn default_heartbeat_interval() -> u32 {
    3000
}

impl Runtime {
    pub fn new(
        server_url: String,
        token_type: String,
        token_file: PathBuf,
        state_dir: PathBuf,
        state: SnapshotStore,
        access_logs: AccessLogSpool,
        listeners: Listeners,
    ) -> Result<Self> {
        let token_type = match token_type.to_lowercase().as_str() {
            "discovery" => TokenType::Discovery,
            "node" => TokenType::Node,
            _ => anyhow::bail!("invalid token type; use discovery or node"),
        };
        let token = if matches!(token_type, TokenType::Discovery)
            && load_identity(&state_dir)?
                .is_some_and(|id| !id.node_id.is_empty() && !id.agent_token.is_empty())
        {
            String::new()
        } else {
            let token = std::fs::read_to_string(&token_file)
                .with_context(|| format!("failed to read token file {}", token_file.display()))?;
            if token.trim().is_empty() {
                anyhow::bail!("token file is empty");
            }
            token.trim().to_owned()
        };
        let (base_url, client) = controller_client(&server_url)?;
        let performance = LivePolicy::new(NodePolicy::load(&state_dir));
        let tunnel_routing = LiveTunnelRouting::open(&state_dir);
        let node_ip = node_ip::NodeIpResolver::new(&base_url)?;
        let current = state.current();
        let pages_releases = PagesReleases::open(
            &state_dir,
            current.as_ref().map(|config| &config.pages_releases),
        );
        let ofc = performance
            .current()
            .policy
            .settings
            .as_ref()
            .map_or_else(openflare_ofc::Settings::default, |settings| {
                settings.startup.ofc
            });
        let cache_peers = CachePeers::default();
        let block_cache = Arc::new(openflare_ofc::Cache::new(ofc, Default::default()));
        let pages_ofpd = crate::pages::ofpd::Reader::open(
            &state_dir,
            base_url.clone(),
            client.clone(),
            block_cache.clone(),
            cache_peers.clone(),
        );
        Ok(Self {
            base_url,
            token_type,
            token,
            geo_ip: crate::geoip::GeoIpStore::open(state_dir.clone()),
            tunnel_ingress: Arc::new(TunnelIngress::new(state_dir.join("tunnel-ingress"))),
            state_dir,
            state,
            pages_releases,
            pages_ofpd,
            mesh: Arc::default(),
            http_cache_rpc: None,
            http_cache_purger: None,
            cache_peers,
            block_cache,
            keys: CertificateKeyRing::new(),
            offline_tls: None,
            client,
            access_logs,
            listeners,
            performance,
            initial_ofc_port: 0,
            tunnel_routing,
            node_ip,
            ready: watch::Sender::new(false),
            heartbeat_received: Arc::default(),
            compute_executor: None,
            compute_invoke_socket: None,
            host_fingerprint: openflare_compute_call::host_fingerprint().unwrap_or_default(),
            compute_routes: Default::default(),
            compute_probes: Default::default(),
            compute_paths: Default::default(),
            compute_observations: Default::default(),
        })
    }

    pub fn with_key_ring(mut self, keys: CertificateKeyRing) -> Self {
        self.keys = keys;
        self
    }

    pub(crate) fn with_offline_tls(
        mut self,
        offline_tls: Option<crate::offline_tls::OfflineTls>,
    ) -> Self {
        self.offline_tls = offline_tls;
        self
    }

    pub(crate) fn offline_tls(&self) -> Option<crate::offline_tls::OfflineTls> {
        self.offline_tls.clone()
    }

    pub(crate) fn with_initial_ofc_port(mut self, port: u16) -> Self {
        self.initial_ofc_port = port;
        self
    }

    pub fn with_host_fingerprint(mut self, fingerprint: Option<String>) -> Self {
        if let Some(value) = fingerprint
            .map(|v| v.trim().to_owned())
            .filter(|v| !v.is_empty())
        {
            self.host_fingerprint = value;
        }
        self
    }

    pub(crate) fn with_compute_executor(
        mut self,
        control_socket: Option<PathBuf>,
        invoke_socket: Option<PathBuf>,
    ) -> Result<Self> {
        if let Some(path) = invoke_socket.as_ref() {
            anyhow::ensure!(path.is_absolute(), "compute invoke socket must be absolute");
            self.compute_invoke_socket = Some(path.to_string_lossy().into_owned());
        }
        self.compute_executor = control_socket
            .map(|control_socket| compute::Executor::open(control_socket, invoke_socket))
            .transpose()?;
        Ok(self)
    }

    pub(crate) fn compute_ingress(&self) -> Option<compute::Ingress> {
        self.compute_executor.as_ref()?.ingress()
    }

    pub(crate) fn compute_routes(&self) -> compute_routing::RemoteRoutes {
        self.compute_routes.clone()
    }

    fn v6_only(&self) -> bool {
        self.performance
            .current()
            .policy
            .settings
            .as_ref()
            .map_or_else(
                || {
                    std::fs::read_to_string("/proc/sys/net/ipv6/bindv6only")
                        .map_or(true, |v| v.trim() != "0")
                },
                |settings| settings.startup.ipv6_only,
            )
    }

    pub fn startup_listeners(&mut self, auto: bool) -> &Listeners {
        if auto && !self.v6_only() {
            if let Err(error) = self.listeners.try_dual_stack() {
                tracing::warn!(%error, "dual-stack listeners unavailable, retaining IPv4");
            }
        }
        &self.listeners
    }

    pub fn performance(&self) -> LivePolicy {
        self.performance.clone()
    }

    pub fn tunnel_routing(&self) -> LiveTunnelRouting {
        self.tunnel_routing.clone()
    }

    pub(crate) fn tunnel_ingress(&self) -> Arc<TunnelIngress> {
        self.tunnel_ingress.clone()
    }

    pub fn geo_ip(&self) -> crate::geoip::GeoIpStore {
        self.geo_ip.clone()
    }

    pub fn pages_releases(&self) -> PagesReleases {
        self.pages_releases.clone()
    }

    pub(crate) fn mesh(&self) -> Arc<OnceLock<Arc<Mesh>>> {
        self.mesh.clone()
    }

    pub(crate) fn set_http_cache_rpc(&mut self, handler: Arc<dyn RpcHandler>) {
        self.http_cache_rpc = Some(handler);
    }

    pub(crate) fn set_http_cache_purger(&mut self, purger: crate::proxy::cache::CachePurger) {
        if let Some(active) = self.state.current() {
            purger.reconcile(&active);
        }
        self.http_cache_purger = Some(purger);
    }

    pub(crate) fn block_cache(&self) -> Arc<openflare_ofc::Cache> {
        self.block_cache.clone()
    }

    pub(crate) fn pages_ofpd(&self) -> crate::pages::ofpd::Reader {
        self.pages_ofpd.clone()
    }

    pub(crate) fn compute_paths(&self) -> crate::proxy::compute_paths::PathQuality {
        self.compute_paths.clone()
    }

    pub(crate) fn compute_observations(&self) -> compute_probe::ObservationRecorder {
        self.compute_observations.clone()
    }

    async fn run(&self) {
        let _lease = match crate::runtime::claim_control(&self.state_dir).await {
            Ok(lease) => lease,
            Err(error) => {
                tracing::error!(%error, "could not claim the Edge control loop");
                std::process::exit(1);
            }
        };
        self.state.recover_latest(&self.state_dir);
        if let (Some(offline), Some(active), Ok(Some(identity))) = (
            &self.offline_tls,
            self.state.current(),
            load_identity(&self.state_dir),
        ) {
            if let Err(error) = offline.restore(&active, &identity.node_id, &self.keys) {
                tracing::warn!(%error, "offline TLS state unavailable; controller hydration required");
                self.keys.clear();
            }
        }
        tokio::join!(
            self.node_ip.refresh_once(),
            self.hydrate_persisted_keys(),
            self.pages_ofpd.initialize_disk(&self.state_dir),
        );
        let node_ip_refresher = self.node_ip.clone();
        let control_loop = async {
            let mut retry = RetryDelay::default();
            let identity = loop {
                match self.ensure_identity().await {
                    Ok(identity) => break identity,
                    Err(error) => {
                        tracing::warn!(%error, "node enrollment failed");
                        retry.wait().await;
                    }
                }
            };
            let authenticated = Self {
                token_type: TokenType::Node,
                token: identity.agent_token,
                ..self.clone()
            };
            authenticated.pages_ofpd.authorize(&authenticated.token);
            let peer_port = self
                .performance
                .current()
                .policy
                .settings
                .as_ref()
                .map_or(self.initial_ofc_port, |settings| {
                    settings.startup.ofc.ofc_peer_port
                });
            let mesh = if peer_port == 0 {
                None
            } else {
                match bind_mesh_with_retry(&identity.node_id, peer_port).await {
                    Ok(mesh) => {
                        let distributed_perf = self.performance.clone();
                        let peers = Arc::new(
                            openflare_ofc::peer::RegionalCache::new(
                                mesh.clone(),
                                Arc::new(authenticated.pages_ofpd.clone()),
                            )
                            .with_enabled_check(Arc::new(move || {
                                distributed_perf
                                    .current()
                                    .policy
                                    .settings
                                    .as_ref()
                                    .is_none_or(|s| s.cache.cache_distributed_enabled)
                            })),
                        );
                        assert!(
                            self.cache_peers.set(peers.clone()).is_ok(),
                            "OFC peers already initialized"
                        );
                        assert!(
                            self.mesh.set(mesh.clone()).is_ok(),
                            "Edge mesh already initialized"
                        );
                        let mut router = RpcRouter::new()
                            .register(openflare_ofc::peer::OFC_SERVICE, peers);
                        if let Some(http_rpc) = self.http_cache_rpc.clone() {
                            router = router.register(
                                crate::proxy::cache::HTTP_CACHE_SERVICE,
                                http_rpc,
                            );
                        }
                        let rpc_handler: Arc<dyn RpcHandler> = Arc::new(router);
                        Some((
                            mesh.clone(),
                            rpc_handler,
                            Arc::new(PeerStreams {
                                mesh,
                                compute: crate::compute::Ingress::new(
                                    self.compute_routes.clone(),
                                    Some(self.tunnel_ingress.clone()),
                                ),
                                tunnel: crate::tunnel::Ingress::new(self.tunnel_ingress.clone()),
                            }),
                        ))
                    }
                    Err(error) => {
                        tracing::warn!(%error, "Edge mesh endpoint unavailable");
                        None
                    }
                }
            };
            if let Some(current) = self.state.current() {
                if let Err(error) = authenticated.fetch_missing_keys(&current).await {
                    tracing::warn!(%error, "initial TLS private key hydration failed");
                }
            }
            let wake = websocket::Wake::default();
            let (pages_updates, pages_manifest) = watch::channel(pages_sync::Update::Unavailable);
            let (plans, updates) = watch::channel(None);
            let update_errors = watch::Sender::new(None);
            tokio::join!(
                authenticated.run_heartbeats(&identity.node_id, &wake, pages_updates, plans, &update_errors),
                authenticated.sync_pages(pages_manifest),
                authenticated.tunnel_ingress.run(),
                websocket::run(
                    &authenticated.base_url,
                    &authenticated.token,
                    &authenticated.client,
                    &wake,
                    &authenticated.keys,
                    authenticated.offline_tls.as_ref(),
                    authenticated.mesh.get().map(Arc::as_ref),
                    authenticated.http_cache_purger.as_ref(),
                ),
                async {
                    if let Some((mesh, rpc_handler, relay_handler)) = mesh {
                        mesh.run(rpc_handler, relay_handler).await;
                    }
                },
                compute_probe::run(
                    &authenticated.compute_routes,
                    &authenticated.compute_probes,
                    &authenticated.compute_paths,
                    &authenticated.compute_observations,
                ),
                async {
                    if let Some(executor) = &authenticated.compute_executor {
                        executor
                            .run(&compute::Controller::new(
                                authenticated.base_url.clone(), authenticated.client.clone(),
                                authenticated.token.clone(), false,
                            ))
                            .await;
                    }
                },
                update::run(
                    &self.state_dir,
                    updates,
                    &update_errors,
                    self.ready.subscribe()
                ),
            );
        };
        tokio::join!(control_loop, node_ip_refresher.refresh_loop());
    }

    async fn run_heartbeats(
        &self,
        node_id: &str,
        wake: &websocket::Wake,
        pages_updates: watch::Sender<pages_sync::Update>,
        updates: watch::Sender<Option<update::UpdatePlan>>,
        errors: &watch::Sender<Option<update::Attempt>>,
    ) {
        let mut interval = Duration::from_secs(3);
        let mut retry = RetryDelay::default();
        let mut site = SiteSync::open(&self.state_dir, self.state.current().as_deref());
        let mut collector = HostCollector::new(self.state_dir.clone());
        loop {
            let current = self.state.current();
            let update_error = errors.borrow().clone();
            let mesh_active = self.mesh.get().is_some();
            let response = self
                .heartbeat(
                    current.as_deref(),
                    site.latest_version(),
                    site.last_error(),
                    update_error.as_ref().and_then(update::Attempt::event),
                    &mut collector,
                    interval,
                )
                .await;
            let response = match response {
                Ok(response) => response,
                Err(error) => {
                    tracing::warn!(%error, "node heartbeat failed");
                    retry.wait().await;
                    continue;
                }
            };
            if let Some(attempt) = update_error.filter(|_| !response.retry_health_events) {
                match attempt.acknowledge(&self.state_dir) {
                    Ok(()) => {
                        errors.send_replace(None);
                    }
                    Err(error) => tracing::warn!(%error, "cannot acknowledge Edge update result"),
                }
            }
            retry = RetryDelay::default();
            if response.config.version == config_sync::VERSION {
                self.heartbeat_received.notify_one();
            }
            let plan = if let Some(settings) = response.agent_settings {
                interval = Duration::from_millis(settings.heartbeat_interval.max(100).into());
                if settings.restart_edge_now {
                    tracing::info!("controller requested a local Edge restart");
                    crate::runtime::request_restart();
                    return;
                }
                settings.edge_update.and_then(|update| {
                    update.plan(response.server_version, response.server_build_time)
                })
            } else {
                None
            };
            let plan = plan.filter(|_| *self.ready.borrow());
            updates.send_if_modified(|previous| {
                if *previous == plan {
                    return false;
                }
                *previous = plan;
                true
            });
            let manifest = response.config;
            if manifest.version != config_sync::VERSION {
                tracing::error!(
                    version = manifest.version,
                    "unsupported Edge configuration sync protocol"
                );
                retry.wait().await;
                continue;
            }
            if let Some(releases) = response.compute_releases {
                self.compute_routes.replace(releases, response.compute_routes);
            }
            if let Some(probes) = response.compute_probes {
                self.compute_probes.replace(probes);
            }
            let performance_policy = match manifest.resources.get(PERFORMANCE_KEY) {
                Some(resource) => match resource.read_bounded(self, PERFORMANCE_KEY, 1 << 20).await {
                    Ok(policy) => Some(policy),
                    Err(error) => {
                        tracing::error!(%error, "could not load Pingora performance policy");
                        None
                    }
                },
                None => None,
            };
            if current.is_some() && self.reconcile_performance(performance_policy.clone()) {
                return;
            }
            if let Some(resource) = manifest.resources.get(TUNNEL_ROUTING_KEY) {
                self.reconcile_tunnel_routing(resource).await;
            }
            self.reconcile_tunnel_ingress(manifest.resources.get(tunnel_ingress::KEY)).await;
            if mesh_active {
                self.reconcile_mesh(&manifest).await;
            }
            if let (Some(executor), Some(resource)) = (
                &self.compute_executor,
                manifest.resources.get(compute::ASSIGNMENTS_KEY),
            ) {
                executor.offer(&resource.sha256, &resource.inline_json);
            }
            site.reconcile(self, node_id, &manifest, wake).await;
            if let (Some(offline), Some(active), Some(resource)) = (
                &self.offline_tls,
                self.state.current(),
                manifest.resources.get(config_sync::SITE_KEY),
            ) {
                if active.version == resource.revision
                    && active.payload_checksum == resource.sha256
                    && offline.due(&active)
                {
                    match offline.stage(&active, node_id, &self.keys) {
                        Ok(grant) => {
                            if let Err(error) = offline.activate(grant) {
                                tracing::warn!(%error, "offline TLS authorization not activated");
                            }
                        }
                        Err(error) if config::is_disk_pressure(&error) => {
                            tracing::warn!(%error, "TLS offline seal failed; renewing authenticated online keys");
                            match offline
                                .authorize_online(&active, &self.keys)
                                .and_then(|grant| offline.activate(grant))
                            {
                                Ok(()) => (),
                                Err(error) => {
                                    tracing::warn!(%error, "online TLS authorization not refreshed")
                                }
                            }
                        }
                        Err(error) => {
                            tracing::warn!(%error, "offline TLS authorization not refreshed");
                        }
                    }
                }
            }
            let pages_update = match manifest.resources.get(pages_sync::KEY) {
                Some(resource) => pages_sync::Update::Catalog(resource.clone()),
                None if manifest.pages_delivery_supported => pages_sync::Update::Unavailable,
                None => pages_sync::Update::Legacy,
            };
            pages_updates.send_replace(pages_update);
            if current.is_none() && self.reconcile_performance(performance_policy) {
                return;
            }
            let mut sleep = collector.next_report_in(interval);
            if mesh_active {
                sleep = sleep.min(Duration::from_secs(10));
            }
            tokio::select! {
                _ = tokio::time::sleep(sleep) => {}
                _ = wake.changed() => {}
            }
        }
    }

    async fn reconcile_mesh(&self, manifest: &Manifest) {
        const KEY: &str = "ofc-neighbors.v1";
        const GRAPH_KEY: &str = "ofc-graph.v1";
        const MAX_PEERS_BYTES: usize = 256 << 10;
        let Some(mesh) = self.mesh.get() else {
            return;
        };

        let peers_ok = match manifest.resources.get(KEY) {
            Some(resource) => match resource.read_bounded::<Vec<PeerEntry>>(self, KEY, MAX_PEERS_BYTES).await {
                Ok(entries) => match mesh.reconcile_peers(entries).await {
                    Ok(()) => true,
                    Err(error) => {
                        tracing::warn!(%error, "could not apply mesh neighbor directory; keeping existing lease");
                        false
                    }
                },
                Err(error) => {
                    tracing::warn!(%error, "could not fetch mesh neighbor directory; keeping existing lease");
                    false
                }
            },
            None => match mesh.reconcile_peers(Vec::new()).await {
                Ok(()) => true,
                Err(error) => {
                    tracing::warn!(%error, "could not clear empty mesh peer directory");
                    false
                }
            },
        };
        if !peers_ok {
            mesh.renew_lease();
            return;
        }

        match manifest.resources.get(GRAPH_KEY) {
            Some(resource) if resource.revision == "spf.v1" => {
                match resource
                    .read_bounded::<LsdbSnapshot>(self, GRAPH_KEY, MAX_LSDB_BYTES)
                    .await
                {
                    Ok(snapshot) => {
                        if let Err(error) = mesh.reconcile_lsdb(snapshot) {
                            tracing::warn!(%error, "could not apply mesh LSDB snapshot; keeping prior routes");
                            mesh.renew_lease();
                        }
                    }
                    Err(error) => {
                        tracing::warn!(%error, "could not fetch mesh LSDB snapshot; keeping prior routes");
                        mesh.renew_lease();
                    }
                }
            }
            Some(resource) => {
                tracing::debug!(revision = %resource.revision, "ignoring non-SPF mesh graph revision");
                mesh.renew_lease();
            }
            None => {
                mesh.renew_lease();
            }
        }
    }

    async fn reconcile_tunnel_routing(&self, resource: &config_sync::Resource) {
        if self.tunnel_routing.matches_sha256(&resource.sha256) {
            return;
        }
        match resource
            .read::<TunnelRoutingSnapshot>(self, TUNNEL_ROUTING_KEY)
            .await
        {
            Ok(snapshot) => {
                if let Err(error) =
                    self.tunnel_routing
                        .apply(&self.state_dir, &resource.sha256, snapshot)
                {
                    tracing::error!(%error, "could not apply Pingora tunnel routing table");
                }
            }
            Err(error) => {
                tracing::error!(%error, "could not load Pingora tunnel routing snapshot");
            }
        }
    }

    async fn reconcile_tunnel_ingress(&self, resource: Option<&config_sync::Resource>) {
        let Some(resource) = resource else {
            self.tunnel_ingress.stop().await;
            return;
        };
        if self.tunnel_ingress.renew(&resource.sha256).await {
            return;
        }
        let configured = async {
            let config = resource
                .read_bounded(self, tunnel_ingress::KEY, 4 << 20)
                .await?;
            self.tunnel_ingress.apply(&resource.sha256, config).await
        };
        if let Err(error) = configured.await {
            tracing::warn!(%error, "could not apply Tunnel ingress configuration");
        }
    }

    fn reconcile_performance(&self, desired: Option<NodePolicy>) -> bool {
        let Some(desired) = desired else {
            return false;
        };
        self.performance
            .reconcile(&self.state_dir, &self.listeners, desired)
            .unwrap_or_else(|error| {
                tracing::error!(%error, "could not apply Pingora performance policy");
                false
            })
    }

    async fn report_result(
        &self,
        node_id: &str,
        meta: &ActiveConfigMeta,
        result: &str,
        message: &str,
    ) {
        if let Err(error) = self.report_apply(node_id, meta, result, message).await {
            tracing::warn!(version = %meta.version, %error, "could not report application result");
        }
    }

    async fn ensure_identity(&self) -> Result<Registration> {
        let saved = load_identity(&self.state_dir)?;
        let node_token = match self.token_type {
            TokenType::Node => Some(self.token.as_str()),
            TokenType::Discovery => saved
                .as_ref()
                .filter(|identity| !identity.node_id.is_empty() && !identity.agent_token.is_empty())
                .map(|identity| identity.agent_token.as_str()),
        };
        let (registration, registration_key) = if let Some(token) = node_token {
            (
                self.register(token, None).await?,
                saved.and_then(|identity| identity.registration_key),
            )
        } else {
            let mut key = saved
                .and_then(|identity| identity.registration_key)
                .unwrap_or_default();
            if key.is_empty() {
                let mut bytes = [0u8; 32];
                rand::thread_rng().fill_bytes(&mut bytes);
                key = bytes.iter().map(|byte| format!("{byte:02x}")).collect();
                save_identity(
                    &self.state_dir,
                    &PersistedIdentity {
                        node_id: String::new(),
                        agent_token: String::new(),
                        registration_key: Some(key.clone()),
                    },
                )?;
            }
            (self.register(&self.token, Some(&key)).await?, Some(key))
        };
        let identity = PersistedIdentity {
            node_id: registration.node_id.clone(),
            agent_token: registration.agent_token.clone(),
            registration_key,
        };
        save_identity(&self.state_dir, &identity)?;
        Ok(registration)
    }

    async fn register(
        &self,
        bearer_token: &str,
        registration_key: Option<&str>,
    ) -> Result<Registration> {
        let node_ip = self.node_ip.current();
        let mut payload = json!(NodePayload {
            schema_version: EDGE_SCHEMA_VERSION,
            name: "openflare-edge",
            ip: &node_ip,
            listener_families: Some([false, false]),
            ipv4_probe_expired: false,
            version: EDGE_VERSION,
            current_version: self
                .state
                .current()
                .as_ref()
                .map_or("", |config| config.version.as_str()),
            latest_config_version: "",
            edge_status: "unknown",
            edge_message: "Pingora enrollment",
            engine: "pingora",
            contract_version: config::CONTRACT_VERSION as u8,
            config_sync_version: config_sync::VERSION,
            edge_update_supported: update::supported(),
            edge_update_ready: false,
            host_fingerprint: &self.host_fingerprint,
            compute_invoke_socket: self.compute_invoke_socket.as_deref().unwrap_or(""),
            compute_executor_supported: self.compute_executor.is_some(),
            compute_routing_supported: false,
            compute_capacity: None,
            compute_metrics: Vec::new(),
            compute_path_observations: Vec::new(),
            ofc_peer: None,
            tunnel_ingress: None,
            access_log_batches: Vec::new(),
            access_log_details: Vec::new(),
            last_error: "",
            telemetry: None,
        });
        if let Some(registration_key) = registration_key {
            payload["registration_key"] = json!(registration_key);
        }
        let response = self
            .client
            .post(format!("{}/api/v1/agent/nodes/register", self.base_url))
            .header("X-Agent-Token", bearer_token)
            .json(&payload)
            .send()
            .await?;
        self.clear_keys_if_revoked(&response);
        let registration: Registration = decode_response(response).await?;
        require_edge_schema(registration.schema_version)?;
        if registration.node_id.trim().is_empty() || registration.agent_token.trim().is_empty() {
            anyhow::bail!("registration response is missing node identity");
        }
        Ok(registration)
    }

    async fn heartbeat(
        &self,
        current: Option<&AppliedConfig>,
        latest_version: &str,
        last_error: &str,
        update: Option<crate::telemetry::HealthEvent>,
        collector: &mut HostCollector,
        interval: Duration,
    ) -> Result<Heartbeat> {
        const MAX_HEARTBEAT_ACCESS_LOGS: usize = 1024;
        let spool = self.access_logs.clone();
        let logs =
            match tokio::task::spawn_blocking(move || spool.deliveries(MAX_HEARTBEAT_ACCESS_LOGS))
                .await
                .context("access log reader stopped")
                .and_then(|result| result)
            {
                Ok(logs) => logs,
                Err(error) => {
                    tracing::warn!(%error, "access log spool unavailable");
                    vec![]
                }
            };
        let access_log_details = self.access_logs.details.take(&logs);
        let access_log_batches = logs
            .into_iter()
            .map(|batch| ReportedBatch {
                batch_id: batch.batch_id,
                issued_at: batch.issued_at,
                logs: batch.entries.into_iter().map(|entry| entry.log).collect(),
            })
            .collect();
        let ready = self.listeners.ready().await;
        let (status, message) = if !ready {
            ("unhealthy", "Pingora listener unavailable")
        } else if current.is_some() {
            ("healthy", "Pingora serving active configuration")
        } else {
            ("unknown", "Waiting for configuration")
        };
        let node_ip = self.node_ip.current();
        let report = self.node_ip.report(&self.listeners, self.v6_only());
        let (compute_capacity, compute_metrics) = match &self.compute_executor {
            Some(executor) => tokio::join!(executor.capacity(), executor.take_metrics()),
            None => (None, Vec::new()),
        };
        let update_ready = *self.ready.borrow();
        let payload =
            NodePayload {
                schema_version: EDGE_SCHEMA_VERSION,
                name: "openflare-edge",
                ip: &node_ip,
                listener_families: Some(report.listening.map(|listening| ready && listening)),
                ipv4_probe_expired: report.probe_expired,
                version: EDGE_VERSION,
                current_version: current.map_or("", |config| config.version.as_str()),
                latest_config_version: latest_version,
                edge_status: status,
                edge_message: message,
                engine: "pingora",
                contract_version: config::CONTRACT_VERSION as u8,
                config_sync_version: config_sync::VERSION,
                edge_update_supported: update::supported(),
                edge_update_ready: update_ready,
                host_fingerprint: &self.host_fingerprint,
                compute_invoke_socket: self.compute_invoke_socket.as_deref().unwrap_or(""),
                compute_executor_supported: self.compute_executor.is_some(),
                compute_routing_supported: true,
                compute_capacity,
                compute_metrics,
                compute_path_observations: self.compute_observations.take_batch(),
                ofc_peer: self.mesh.get().and_then(|mesh| mesh.advertisement()).map(
                    |mut report| {
                        report.compute_supported = true;
                        report
                    },
                ),
                tunnel_ingress: Some(self.tunnel_ingress.report().await),
                access_log_batches,
                access_log_details,
                last_error,
                telemetry: Some(collector.sample(last_error, update, report.addresses, interval)),
            };
        let response = match self
            .client
            .post(format!("{}/api/v1/agent/nodes/heartbeat", self.base_url))
            .header("X-Agent-Token", &self.token)
            .json(&payload)
            .send()
            .await
        {
            Ok(response) => response,
            Err(error) => {
                self.compute_observations
                    .restore_batch(payload.compute_path_observations);
                return Err(error.into());
            }
        };
        let revoked = self.clear_keys_if_revoked(&response);
        let decoded = match decode_response::<Heartbeat>(response)
            .await
            .and_then(|reply| {
                require_edge_schema(reply.schema_version)?;
                Ok(reply)
            }) {
            Ok(decoded) => decoded,
            Err(error) => {
                self.compute_observations
                    .restore_batch(payload.compute_path_observations);
                return Err(error);
            }
        };
        if !revoked {
            self.access_logs.details.refresh(
                decoded
                    .access_detail_scope
                    .as_ref()
                    .and_then(serde_json::Value::as_str),
            );
        }
        let acknowledged = decoded.acknowledged(&payload.access_log_batches);
        if !acknowledged.is_empty() {
            let spool = self.access_logs.clone();
            if let Err(error) = tokio::task::spawn_blocking(move || spool.commit(acknowledged))
                .await
                .context("access log acknowledgement task stopped")
                .and_then(|result| result)
            {
                tracing::warn!(%error, "could not acknowledge access log batch");
            }
        }
        Ok(decoded)
    }

    async fn report_apply(
        &self,
        node_id: &str,
        config: &ActiveConfigMeta,
        result: &str,
        message: &str,
    ) -> Result<()> {
        let response = self
            .client
            .post(format!("{}/api/v1/agent/apply-logs", self.base_url))
            .header("X-Agent-Token", &self.token)
            .json(&json!({
                "node_id": node_id,
                "version": config.version,
                "result": result,
                "message": message,
                "checksum": config.checksum,
                "engine": "pingora",
                "release_sequence": config.release_sequence,
                "payload_checksum": config.payload_checksum,
            }))
            .send()
            .await?;
        decode_response::<serde_json::Value>(response).await?;
        Ok(())
    }

    fn clear_keys_if_revoked(&self, response: &reqwest::Response) -> bool {
        let quarantined = response
            .headers()
            .get("X-OpenFlare-Quarantined")
            .and_then(|value| value.to_str().ok())
            .is_some_and(|value| value.trim().eq_ignore_ascii_case("true"));
        let invalid_token = response.status() == reqwest::StatusCode::UNAUTHORIZED
            && response
                .headers()
                .get("X-OpenFlare-Auth-Error")
                .and_then(|value| value.to_str().ok())
                .is_some_and(|value| value.trim().eq_ignore_ascii_case("invalid_token"));
        if quarantined || invalid_token {
            self.access_logs.details.refresh(None);
            tracing::warn!(
                status = %response.status(),
                quarantined,
                invalid_token,
                "control plane revoked node credentials; wiping in-memory TLS keys"
            );
            self.keys.clear();
            if let Some(offline) = &self.offline_tls {
                offline.revoke();
            }
            self.compute_routes.replace(Vec::new(), None);
            if let Some(mesh) = self.mesh.get() {
                mesh.revoke();
            }
            if let Some(executor) = &self.compute_executor {
                executor.revoke();
            }
            return true;
        }
        false
    }

    pub(super) async fn hydrate_persisted_keys(&self) {
        let Some(current) = self.state.current() else {
            return;
        };
        let token = match self.token_type {
            TokenType::Node => {
                let trimmed = self.token.trim();
                if trimmed.is_empty() {
                    return;
                }
                trimmed.to_owned()
            }
            TokenType::Discovery => match load_identity(&self.state_dir) {
                Ok(Some(identity)) if !identity.agent_token.trim().is_empty() => {
                    identity.agent_token
                }
                _ => return,
            },
        };
        let preauth = Self {
            token_type: TokenType::Node,
            token,
            ..self.clone()
        };
        preauth.pages_ofpd.authorize(&preauth.token);
        match tokio::time::timeout(Duration::from_secs(3), preauth.fetch_missing_keys(&current))
            .await
        {
            Ok(Ok(())) => {}
            Ok(Err(error)) => {
                tracing::warn!(%error, "startup TLS private key hydration failed");
            }
            Err(_) => {
                tracing::warn!("startup TLS private key hydration timed out");
            }
        }
    }

    pub(super) async fn fetch_missing_keys(&self, config: &AppliedConfig) -> Result<()> {
        const MAX_TLS_KEY_BATCH: usize = 1024;
        const MAX_KEY_RESPONSE_BYTES: usize = 16 * 1024 * 1024;

        #[derive(Serialize)]
        struct TLSKeyRequestItem {
            certificate_id: u64,
            cert_sha256: String,
        }

        #[derive(Deserialize)]
        struct FetchTLSKeysData {
            #[serde(default)]
            keys: std::collections::HashMap<String, String>,
        }

        let generation = self.keys.generation()?;
        let missing = self.keys.missing_for(config);
        if missing.is_empty() {
            return Ok(());
        }

        for batch in missing.chunks(MAX_TLS_KEY_BATCH) {
            let certificates: Vec<TLSKeyRequestItem> = batch
                .iter()
                .map(|(certificate_id, cert_sha256)| TLSKeyRequestItem {
                    certificate_id: *certificate_id,
                    cert_sha256: cert_sha256.clone(),
                })
                .collect();
            let response = self
                .client
                .post(format!("{}/api/v1/agent/tls/keys", self.base_url))
                .header("X-Agent-Token", &self.token)
                .json(&json!({
                    "release_sequence": config.release_sequence,
                    "certificates": certificates,
                }))
                .send()
                .await?;
            self.clear_keys_if_revoked(&response);
            let mut response = response.error_for_status()?;
            if response
                .content_length()
                .is_some_and(|length| length > MAX_KEY_RESPONSE_BYTES as u64)
            {
                anyhow::bail!("TLS key response exceeds the size limit");
            }
            let mut body = zeroize::Zeroizing::new(Vec::new());
            while let Some(chunk) = response.chunk().await? {
                anyhow::ensure!(
                    body.len().saturating_add(chunk.len()) <= MAX_KEY_RESPONSE_BYTES,
                    "TLS key response exceeds the size limit"
                );
                body.extend_from_slice(&chunk);
            }
            let mut decoded: ApiResponse<FetchTLSKeysData> = serde_json::from_slice(&body)?;
            drop(body);
            if !decoded.error_msg.is_empty() {
                anyhow::bail!("server returned error: {}", decoded.error_msg);
            }
            let mut data = decoded
                .data
                .take()
                .ok_or_else(|| anyhow::anyhow!("server response has no TLS key data"))?;
            for (cert_id, _) in batch {
                let cert_key = cert_id.to_string();
                let key_pem = data
                    .keys
                    .remove(&cert_key)
                    .map(zeroize::Zeroizing::new)
                    .ok_or_else(|| {
                        anyhow::anyhow!("controller response omitted key for certificate {cert_id}")
                    })?;
                let loaded_cert = config.certificate_by_id(*cert_id).ok_or_else(|| {
                    anyhow::anyhow!("snapshot certificate {cert_id} disappeared during key install")
                })?;
                self.keys.install(generation, *cert_id, loaded_cert, key_pem)?;
            }
            for (_, mut leftover) in data.keys.drain() {
                zeroize::Zeroize::zeroize(&mut leftover);
            }
        }
        anyhow::ensure!(
            self.keys.generation()? == generation,
            "TLS key hydration invalidated by key ring clear"
        );
        Ok(())
    }
}

fn controller_client(server_url: &str) -> Result<(String, Client)> {
    compute::controller_client(server_url, &edge_user_agent())
}

async fn decode_response<T: for<'de> Deserialize<'de>>(response: reqwest::Response) -> Result<T> {
    decode_bounded_response(response, 128 * 1024 * 1024).await
}

#[async_trait]
impl BackgroundService for Runtime {
    async fn start(&self, mut shutdown: ShutdownWatch) {
        tokio::select! {
            _ = async {
                let readiness = async {
                    if update::trial_running(&self.state_dir) {
                        self.heartbeat_received.notified().await;
                    }
                    if let Err(error) = crate::runtime::announce_ready(&self.listeners, &self.state_dir, &self.state).await {
                        tracing::error!(%error, "Edge data plane failed to become ready");
                        std::process::exit(1);
                    }
                    self.ready.send_replace(true);
                };
                tokio::join!(self.run(), self.geo_ip.refresh_periodically(), readiness);
            } => {}
            _ = shutdown.changed() => {}
        }
    }
}

fn identity_path(state_dir: &Path) -> PathBuf {
    state_dir.join("identity.json")
}

fn load_identity(state_dir: &Path) -> Result<Option<PersistedIdentity>> {
    let path = identity_path(state_dir);
    if !path.exists() {
        return Ok(None);
    }
    let identity = serde_json::from_slice(&std::fs::read(&path)?)
        .with_context(|| format!("failed to decode identity file {}", path.display()))?;
    Ok(Some(identity))
}

fn save_identity(state_dir: &Path, identity: &PersistedIdentity) -> Result<()> {
    std::fs::create_dir_all(state_dir)?;
    config::persist_private_json(&identity_path(state_dir), identity)
}

#[cfg(test)]
mod tests {
    use super::*;
    use sha2::{Digest, Sha256};

    #[test]
    fn only_explicit_receipts_for_sent_batches_release_logs() {
        let batches = ["a", "b"].map(|id| ReportedBatch {
            batch_id: id.repeat(32),
            issued_at: 123,
            logs: Vec::new(),
        });
        let mut reply = json!({"schema_version":3,"config":{"version":1,"resources":{}}});
        let confirmed = |value: &serde_json::Value| {
            serde_json::from_value::<Heartbeat>(value.clone())
                .unwrap()
                .acknowledged(&batches)
        };
        assert!(confirmed(&reply).is_empty());
        for receipts in [json!(null), json!([]), json!(["unknown"])] {
            reply["access_log_receipts"] = receipts;
            assert!(confirmed(&reply).is_empty());
        }
        reply["access_log_receipts"] = json!(["b".repeat(32), "other", "b".repeat(32)]);
        assert_eq!(confirmed(&reply), vec!["b".repeat(32)]);
        reply["access_log_receipts"] = json!(["b".repeat(32), "a".repeat(32)]);
        assert_eq!(confirmed(&reply), vec!["a".repeat(32), "b".repeat(32)]);
    }

    #[test]
    fn a_receipt_cannot_upgrade_a_controller_response() {
        let mut reply = json!({
            "config": {"version": 1, "resources": {}},
            "access_log_receipts": ["a".repeat(32)]
        });
        for version in [None, Some(2), Some(4)] {
            if let Some(v) = version {
                reply["schema_version"] = json!(v);
            }
            let old: Heartbeat = serde_json::from_value(reply.clone()).unwrap();
            assert!(require_edge_schema(old.schema_version).is_err());
        }
    }

    #[test]
    fn registration_decodes_the_controller_response() {
        let payload =
            r#"{"schema_version":3,"node_id":"node-1","agent_token":"issued","name":"Fixture"}"#;
        let registration: Registration = serde_json::from_str(payload).expect("registration");
        require_edge_schema(registration.schema_version).unwrap();
        assert_eq!(registration.agent_token, "issued");
        let expired = r#"{"schema_version":3,"node_id":"node-1","access_token":"issued"}"#;
        assert!(serde_json::from_str::<Registration>(expired).is_err());
    }

    #[test]
    fn decodes_null_pow_lists_as_empty() {
        let payload = r#"{
          "schema_version":1,
          "contract_version":4,
          "required_capabilities":["tls-sni-h2-v1","policy-runtime-v1","shared-snapshot-v1","tls-memory-keys-v1"],
          "snapshot":{
          "routes":[{
            "id":1,
            "site_name":"example",
            "domains":["example.com"],
            "domain_cert_ids":[0],
            "origin_url":"http://127.0.0.1:9080",
            "upstreams":[],
            "enabled":true,
            "enable_https":true,
            "enable_http2":true,
            "redirect_http":true,
            "pow_config":{
              "difficulty":4,
              "algorithm":"fast",
              "session_ttl":600,
              "challenge_ttl":300,
              "whitelist":{"ips":null,"ip_cidrs":null,"paths":null,"path_regexes":null,"user_agents":null},
              "blacklist":{"ips":null,"ip_cidrs":null,"paths":null,"path_regexes":null,"user_agents":null}
            }
          }],
          "edge_config":{}, "waf":{"rule_groups":[],"bindings":[]}},
          "assets":{"certificates":{}}
        }"#;
        let digest = format!("{:x}", Sha256::digest(payload.as_bytes()));
        let config = crate::config::decode("v1", "checksum", 1, &digest, payload)
            .expect("payload with null PoW lists decodes");
        let route = config
            .routes()
            .next()
            .expect("payload contains an enabled route");
        let pow = route.pow.as_ref().expect("PoW config");
        assert!(pow.whitelist.ips.is_empty());
        assert!(pow.blacklist.user_agents.is_empty());
    }
}
