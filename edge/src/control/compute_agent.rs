use super::compute::{Controller, Executor};
use super::config_sync::{Manifest, VERSION};
use super::{controller_client, decode_bounded_response, RetryDelay};
use crate::telemetry::HostCollector;
use anyhow::{ensure, Context, Result};
use reqwest::StatusCode;
use std::{path::PathBuf, time::Duration};

const HEARTBEAT_INTERVAL: Duration = Duration::from_secs(5);
const REVOKE_DRAIN: Duration = Duration::from_secs(5);

#[tokio::main(flavor = "current_thread")]
pub(crate) async fn run(
    server_url: String,
    token_file: PathBuf,
    state_dir: PathBuf,
    socket: PathBuf,
) -> Result<()> {
    let (base_url, client) = controller_client(&server_url)?;
    let token = std::fs::read_to_string(&token_file).context("read private compute node token")?;
    let token = token.trim();
    ensure!(!token.is_empty(), "private compute node token is empty");
    let controller = Controller {
        base_url,
        client,
        token: token.to_owned(),
        private_node: true,
    };
    let executor = Executor::open(socket, None)?;
    std::fs::create_dir_all(&state_dir)?;
    let host = HostCollector::new(state_dir);
    let mut terminate = tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())?;
    tokio::select! {
        () = executor.run(&controller) => Ok(()),
        result = heartbeats(&controller, &executor, host) => result,
        _ = terminate.recv() => Ok(()),
        interrupt = tokio::signal::ctrl_c() => interrupt.context("wait for compute Agent interrupt"),
    }
}

async fn heartbeats(
    controller: &Controller,
    executor: &Executor,
    mut host: HostCollector,
) -> Result<()> {
    let mut retry = RetryDelay::default();
    loop {
        let result = heartbeat(controller, executor, &mut host).await;
        match result {
            Ok(Some(manifest)) => {
                executor.offer(&manifest);
                retry = RetryDelay::default();
                tokio::time::sleep(HEARTBEAT_INTERVAL).await;
            }
            Ok(None) => {
                executor.revoke();
                tokio::time::sleep(REVOKE_DRAIN).await;
                anyhow::bail!("private compute node token was rejected by the controller");
            }
            Err(error) => {
                tracing::warn!(%error, "private compute heartbeat failed");
                retry.wait().await;
            }
        }
    }
}

async fn heartbeat(
    controller: &Controller,
    executor: &Executor,
    host: &mut HostCollector,
) -> Result<Option<Manifest>> {
    let mut payload =
        serde_json::to_value(host.sample("unknown", "Compute agent online", "", "0.0.0.0"))?;
    payload["config_sync_version"] = VERSION.into();
    payload["version"] = crate::EDGE_VERSION.into();
    if let Some(capacity) = executor.capacity().await {
        payload["compute_capacity"] = capacity;
    }
    let response = controller
        .client
        .post(format!(
            "{}/api/v1/agent/compute/heartbeat",
            controller.base_url
        ))
        .header("X-Agent-Token", &controller.token)
        .json(&payload)
        .send()
        .await?;
    if matches!(
        response.status(),
        StatusCode::UNAUTHORIZED | StatusCode::FORBIDDEN
    ) {
        return Ok(None);
    }
    let manifest: Manifest = decode_bounded_response(response, 64 << 10).await?;
    ensure!(
        manifest.version == VERSION,
        "unsupported compute configuration protocol"
    );
    Ok(Some(manifest))
}
