mod release;

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};
use std::fs;
use std::io::ErrorKind;
use std::os::unix::process::CommandExt;
use std::path::Path;
use std::time::Duration;
use tokio::sync::watch;
use tokio::time::Instant;

pub const VERSION: u8 = 1;
const NEXT: &str = "edge-update-next";
const TRIAL: &str = "edge-update-trial";
const ACTIVE: &str = "edge-update-active";
const LAST_CHECK: &str = "edge-update-check.json";
const CHECK_INTERVAL: Duration = Duration::from_secs(6 * 60 * 60);
const MIN_RETRY: Duration = Duration::from_secs(60);
const MAX_RETRY: Duration = Duration::from_secs(3 * 60 * 60);
const ROLLBACK_DELAY: Duration = Duration::from_secs(15 * 60);

#[derive(Debug, Deserialize)]
pub(super) struct Settings {
    repo: String,
    auto_update: bool,
    tag: Option<String>,
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
pub(super) struct UpdatePlan {
    repo: String,
    tag: Option<String>,
    server_version: Option<String>,
    server_build_time: Option<String>,
}

impl Settings {
    pub(super) fn plan(
        self,
        server_version: Option<String>,
        server_build_time: Option<String>,
    ) -> Option<UpdatePlan> {
        if self.tag.is_none() && !self.auto_update {
            return None;
        }
        // A pinned update must not be interrupted by a new server build.
        let (server_version, server_build_time) = if self.tag.is_some() {
            (None, None)
        } else {
            (server_version, server_build_time)
        };
        Some(UpdatePlan {
            repo: self.repo,
            tag: self.tag,
            server_version,
            server_build_time,
        })
    }
}

impl UpdatePlan {
    fn preview(&self) -> bool {
        let Some(version) = self.server_version.as_deref() else {
            return false;
        };
        matches!(version, "dev" | "canary")
            || semver::Version::parse(version.strip_prefix('v').unwrap_or(version))
                .is_ok_and(|version| !version.pre.is_empty())
    }

    // Only a completed automatic check can defer another check after restart.
    fn remaining_interval(&self, state_dir: &Path) -> Option<Duration> {
        self.server_version.as_ref()?;
        let file = fs::File::open(state_dir.join(LAST_CHECK)).ok()?;
        let elapsed = file.metadata().ok()?.modified().ok()?.elapsed().ok()?;
        let previous: Self = serde_json::from_reader(file).ok()?;
        (previous == *self).then(|| CHECK_INTERVAL.saturating_sub(elapsed))
    }

    fn record_check(&self, state_dir: &Path) {
        if self.server_version.is_none() {
            return;
        }
        if let Err(error) = crate::config::persist_private_json(&state_dir.join(LAST_CHECK), self) {
            tracing::warn!(%error, "could not persist Edge update check");
        }
    }
}

pub fn supported() -> bool {
    cfg!(target_os = "linux")
        && matches!(std::env::consts::ARCH, "x86_64" | "aarch64")
        && unsafe { libc::geteuid() } != 0
        && std::env::var_os("NOTIFY_SOCKET").is_some()
        && std::env::var_os("INVOCATION_ID").is_some()
}

fn running(path: &Path) -> bool {
    std::env::current_exe()
        .is_ok_and(|current| same_file::is_same_file(current, path).unwrap_or(false))
}

// The root-owned binary remains systemd's entry point. It only executes a
// replacement as the unprivileged service account and tries a candidate once.
pub fn launch(state_dir: &Path) {
    if !supported() {
        return;
    }
    let trial = state_dir.join(TRIAL);
    let active = state_dir.join(ACTIVE);
    if running(&trial) || running(&active) {
        return;
    }
    match fs::rename(state_dir.join(NEXT), &trial) {
        Ok(()) => {
            tracing::info!("starting staged Edge update");
            exec(&trial);
        }
        Err(error) if error.kind() == ErrorKind::NotFound => {}
        Err(error) => tracing::error!(%error, "could not start trial of staged Edge update"),
    }
    if active.is_file() {
        exec(&active);
    }
}

fn exec(path: &Path) {
    let error = std::process::Command::new(path)
        .args(std::env::args_os().skip(1))
        .exec();
    tracing::error!(%error, path = %path.display(), "could not start updated Edge binary");
}

pub fn trial_running(state_dir: &Path) -> bool {
    supported() && running(&state_dir.join(TRIAL))
}

pub fn restart_pending(state_dir: &Path) -> bool {
    supported() && state_dir.join(NEXT).exists()
}

pub fn confirm(state_dir: &Path) -> Result<()> {
    if trial_running(state_dir) {
        fs::rename(state_dir.join(TRIAL), state_dir.join(ACTIVE))
            .context("commit ready Edge update")?;
        tracing::info!(version = crate::EDGE_VERSION, "Edge update is ready");
    }
    Ok(())
}

fn rollback_delay(state_dir: &Path) -> Option<Duration> {
    let trial = state_dir.join(TRIAL);
    let modified = fs::metadata(trial).ok()?.modified().ok()?;
    Some(ROLLBACK_DELAY.saturating_sub(modified.elapsed().unwrap_or_default()))
}

pub(super) async fn run(
    state_dir: &Path,
    mut plans: watch::Receiver<Option<UpdatePlan>>,
    errors: watch::Sender<Option<String>>,
) {
    if !supported() {
        return;
    }
    let mut plan = None;
    let mut next_check = Instant::now();
    let mut retry = MIN_RETRY;
    let mut rollback = rollback_delay(state_dir).map(|delay| Instant::now() + delay);
    if rollback.is_some() {
        errors.send_replace(Some(
            "Edge update did not become ready. The previous version was restored.".into(),
        ));
    }
    loop {
        let incoming = plans.borrow_and_update().clone();
        if plan != incoming {
            retry = MIN_RETRY;
            if plan.is_some() {
                errors.send_replace(None);
            }
            if let Some(current) = &incoming {
                next_check = rollback.take().unwrap_or_else(|| {
                    Instant::now() + current.remaining_interval(state_dir).unwrap_or_default()
                });
            }
            plan = incoming;
        }
        let Some(current) = plan.as_ref() else {
            if plans.changed().await.is_err() {
                return;
            }
            continue;
        };
        let check = async {
            tokio::time::sleep_until(next_check).await;
            let client = release::client()?;
            release::download(&client, state_dir, current).await
        };
        let result = tokio::select! {
            biased;
            changed = plans.changed() => {
                if changed.is_err() {
                    return;
                }
                continue;
            }
            result = check => result,
        };
        let result = result.and_then(|candidate| {
            if let Some(candidate) = candidate {
                candidate
                    .persist(state_dir.join(NEXT))
                    .context("stage verified Edge update")?;
                return Ok(true);
            }
            Ok(false)
        });
        if result.is_ok() {
            current.record_check(state_dir);
        }
        match result {
            Ok(true) => {
                tracing::info!(repo = %current.repo, tag = ?current.tag, "verified Edge update staged");
                crate::runtime::request_restart();
                return;
            }
            Ok(false) => {
                errors.send_replace(None);
                next_check = Instant::now() + CHECK_INTERVAL;
                retry = MIN_RETRY;
            }
            Err(error) => {
                tracing::warn!(%error, retry_seconds = retry.as_secs(), "Edge update failed");
                errors.send_replace(Some(format!("Edge update failed: {error}")));
                next_check = Instant::now() + retry;
                retry = (retry * 2).min(MAX_RETRY);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn heartbeat_changes_bypass_the_saved_interval_only_for_automatic_updates() {
        let dir = tempfile::tempdir().unwrap();
        let plan = |version: &str, build: &str, auto_update: bool, tag: Option<&str>| {
            let heartbeat: super::super::Heartbeat = serde_json::from_value(json!({
                "server_version": version, "server_build_time": build,
                "config": {"version": 1, "resources": {}},
                "agent_settings": {"edge_update": {
                    "repo": "owner/repo", "auto_update": auto_update, "tag": tag,
                }}
            }))
            .unwrap();
            heartbeat
                .agent_settings
                .unwrap()
                .edge_update
                .unwrap()
                .plan(heartbeat.server_version, heartbeat.server_build_time)
        };
        let stable = plan("v4.4.1", "", true, None).unwrap();
        assert!(!stable.preview());
        assert_eq!(stable.remaining_interval(dir.path()), None);
        stable.record_check(dir.path());
        assert!(stable.remaining_interval(dir.path()).unwrap() > Duration::ZERO);
        let newer = plan("v4.4.2", "", true, None).unwrap();
        assert_eq!(newer.remaining_interval(dir.path()), None);
        assert!(!newer.preview());
        for version in ["dev", "canary", "v4.4.2-canary.9"] {
            assert!(plan(version, "", true, None).unwrap().preview());
        }
        let rolling = plan("canary", "build1", true, None).unwrap();
        rolling.record_check(dir.path());
        let rebuilt = plan("canary", "build2", true, None).unwrap();
        assert_eq!(rebuilt.remaining_interval(dir.path()), None);
        assert!(plan("canary", "build2", false, None).is_none());
        let tag = Some("edge-v1.3.2");
        let pinned = plan("canary", "build2", false, tag).unwrap();
        assert_eq!(Some(pinned.clone()), plan("v4.4.3", "", true, tag));
        pinned.record_check(dir.path());
        assert!(rolling.remaining_interval(dir.path()).is_some());
    }
}
