use anyhow::{ensure, Context, Result};
use openflare_compute_call::control::{
    controller_client, AssignmentOffer, Controller, Executor, RetryDelay, ASSIGNMENTS_KEY,
};
use openflare_probe::{telemetry::HostSample, ProbeCollector, ProbeCollectorConfig};
use serde::Deserialize;
use std::{
    collections::BTreeMap,
    path::{Path, PathBuf},
    time::Duration,
};

const CONFIG_SYNC_VERSION: u8 = 1;
const HEARTBEAT_INTERVAL: Duration = Duration::from_secs(5);

#[derive(Deserialize)]
struct Manifest {
    version: u8,
    resources: BTreeMap<String, AssignmentOffer>,
}

pub(crate) fn read_token(token_file: &Path) -> Result<String> {
    let token = std::fs::read_to_string(token_file).context("read compute node token")?;
    let token = token.trim();
    ensure!(!token.is_empty(), "compute node token is empty");
    Ok(token.to_owned())
}

pub(crate) async fn run(
    server_url: &str,
    token: String,
    socket: PathBuf,
    direct: bool,
) -> Result<()> {
    let (base_url, client) =
        controller_client(server_url, &format!("openflare-compute/{}", crate::VERSION))?;
    let controller = Controller::new(base_url, client, token, true);
    let collector = ProbeCollector::new(ProbeCollectorConfig {
        fallback_disk_path: socket.parent().map(Path::to_path_buf),
        excluded_nic_keywords: Vec::new(),
    });
    let executor = Executor::open(socket, None)?;
    tokio::select! {
        () = executor.run(&controller) => Ok(()),
        result = heartbeats(&controller, &executor, collector, direct) => result,
    }
}

async fn heartbeats(
    controller: &Controller,
    executor: &Executor,
    mut collector: ProbeCollector,
    direct: bool,
) -> Result<()> {
    let mut retry = RetryDelay::default();
    loop {
        let basic = collector.collect_basic_info(crate::VERSION, None, None);
        let metrics = collector.collect_metrics();
        let mut payload = serde_json::to_value(HostSample::new(basic, &metrics))?;
        payload["config_sync_version"] = CONFIG_SYNC_VERSION.into();
        payload["version"] = crate::VERSION.into();
        payload["direct_ingress"] = direct.into();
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
                retry = RetryDelay::default();
                tokio::time::sleep(HEARTBEAT_INTERVAL).await;
            }
            Ok(None) => anyhow::bail!("compute node token was rejected by the controller"),
            Err(error) => {
                tracing::warn!(%error, "compute heartbeat failed");
                retry.wait().await;
            }
        }
    }
}
