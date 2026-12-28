use super::{running, supported, trial_running, ACTIVE, LAST_CHECK, NEXT, ROLLBACK_DELAY, TRIAL};
use crate::{config::persist_private_json, policy::unix_now, telemetry::HealthEvent, EDGE_VERSION};
use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};
use std::{fs, io::ErrorKind, os::unix::process::CommandExt, path::Path, time::Duration};

const RECORD: &str = "edge-update.json";

#[derive(Clone, Copy, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub(super) enum Phase {
    Downloading,
    Verifying,
    Staged,
    Trial,
    Recovering,
    Confirmed,
    Cancelled,
    Failed,
    RolledBack,
    RecoveryFailed,
}

#[derive(Clone, Deserialize, Serialize)]
pub(crate) struct Attempt {
    id: String,
    from_version: String,
    target_version: Option<String>,
    phase: Phase,
    started_at: u64,
    finished_at: Option<u64>,
    reason: String,
    reported: bool,
    recovery_pid: Option<u32>,
}

impl Attempt {
    pub(super) fn new(target_version: Option<String>) -> Self {
        Self {
            id: crate::telemetry::new_log_id(),
            from_version: EDGE_VERSION.to_owned(),
            target_version,
            phase: Phase::Downloading,
            started_at: unix_now(),
            finished_at: None,
            reason: String::new(),
            reported: false,
            recovery_pid: None,
        }
    }

    pub(super) fn load(dir: &Path) -> Option<Self> {
        let file = match fs::File::open(dir.join(RECORD)) {
            Ok(file) => file,
            Err(error) if error.kind() == ErrorKind::NotFound => return None,
            Err(error) => {
                tracing::warn!(%error, "cannot read Edge update record");
                return None;
            }
        };
        serde_json::from_reader(file)
            .map_err(|error| {
                tracing::warn!(%error, "invalid Edge update record");
            })
            .ok()
    }

    pub(super) fn download(&mut self, dir: &Path, version: String) -> Result<()> {
        self.target_version = Some(version);
        self.save(dir)
    }

    pub(super) fn advance(&mut self, dir: &Path, phase: Phase) -> Result<()> {
        anyhow::ensure!(self.finished_at.is_none(), "Edge update already completed");
        self.phase = phase;
        self.save(dir)
    }

    pub(super) fn cancel(&mut self, dir: &Path) {
        if Self::load(dir).is_some_and(|active| active.id == self.id) {
            self.finish(dir, Phase::Cancelled, "Edge update plan changed.");
        }
    }

    fn save(&self, dir: &Path) -> Result<()> {
        persist_private_json(&dir.join(RECORD), self).context("persist Edge update record")
    }

    pub(super) fn finish(&mut self, dir: &Path, phase: Phase, reason: &str) {
        if self.finished_at.is_some() {
            return;
        }
        self.phase = phase;
        self.finished_at = Some(unix_now());
        self.reason = reason.to_owned();
        if matches!(phase, Phase::RolledBack | Phase::RecoveryFailed) {
            // The check that staged this release cannot defer its retry for six hours.
            remove_slot(dir, LAST_CHECK);
        }
        tracing::info!(attempt = %self.id, from = %self.from_version, target = ?self.target_version,
            ?phase, reason, "Edge update completed");
        if let Err(error) = self.save(dir) {
            tracing::error!(%error, "cannot save Edge update result");
        }
    }

    pub(super) fn cooldown(&self) -> Option<Duration> {
        if !matches!(self.phase, Phase::RolledBack | Phase::RecoveryFailed) {
            return None;
        }
        let elapsed = Duration::from_secs(unix_now().saturating_sub(self.finished_at?));
        ROLLBACK_DELAY.checked_sub(elapsed)
    }

    pub(crate) fn event(&self) -> Option<HealthEvent> {
        let (event_type, severity) = match self.phase {
            Phase::Failed => ("update_failed", "warning"),
            Phase::RolledBack => ("update_rolled_back", "warning"),
            Phase::RecoveryFailed => ("update_recovery_failed", "critical"),
            _ => return None,
        };
        Some(HealthEvent {
            event_type,
            severity,
            message: self.reason.clone(),
            triggered_at_unix: self.finished_at?,
            metadata: Some(serde_json::json!({
                "attempt_id": self.id,
                "from_version": self.from_version,
                "target_version": self.target_version.as_deref().unwrap_or_default(),
                "running_version": EDGE_VERSION,
            })),
        })
    }

    pub(super) fn pending(&self) -> bool {
        !self.reported
            && matches!(
                self.phase,
                Phase::Failed | Phase::RolledBack | Phase::RecoveryFailed
            )
    }

    pub(crate) fn acknowledge(&self, dir: &Path) -> Result<()> {
        // Only mark the exact attempt carried by this heartbeat.
        if let Some(mut current) = Self::load(dir).filter(|a| a.id == self.id) {
            current.reported = true;
            current.save(dir)?;
        }
        Ok(())
    }

    // Existing systemd entry points may predate the record. Only an actual
    // candidate or a fresh next -> trial rename can start an unrecorded trial.
    fn trial(dir: &Path) -> Self {
        if let Some(attempt) =
            Self::load(dir).filter(|a| matches!(a.phase, Phase::Staged | Phase::Trial))
        {
            return attempt;
        }
        #[derive(Deserialize)]
        struct Ready {
            binary_version: String,
        }
        let mut attempt = Self::new(None);
        attempt.from_version = fs::File::open(dir.join("ready.json"))
            .ok()
            .and_then(|file| serde_json::from_reader::<_, Ready>(file).ok())
            .map(|ready| ready.binary_version)
            .unwrap_or_default();
        attempt
    }
}

fn remove_slot(dir: &Path, name: &str) {
    if let Err(error) = fs::remove_file(dir.join(name)) {
        if error.kind() != ErrorKind::NotFound {
            tracing::warn!(%error, name, "cannot remove Edge update file");
        }
    }
}

fn exec(path: &Path) {
    let error = std::process::Command::new(path)
        .args(std::env::args_os().skip(1))
        .exec();
    tracing::error!(%error, path = %path.display(), "could not start updated Edge binary");
}

// systemd invokes the installed entry point again after a failed exec or
// startup. Only next is eligible for a trial. Never retry a stranded trial.
pub fn launch(dir: &Path) -> Result<()> {
    if !supported() {
        return Ok(());
    }
    let trial = dir.join(TRIAL);
    let active = dir.join(ACTIVE);
    if running(&trial) {
        let mut attempt = Attempt::trial(dir);
        anyhow::ensure!(
            attempt
                .target_version
                .as_deref()
                .is_none_or(|target| target == EDGE_VERSION),
            "running Edge trial does not match the staged version"
        );
        attempt.target_version = Some(EDGE_VERSION.to_owned());
        return attempt.advance(dir, Phase::Trial);
    }
    let entry = !running(&active);
    if entry {
        match fs::rename(dir.join(NEXT), &trial) {
            Ok(()) => {
                tracing::info!("starting staged Edge update");
                let mut attempt = Attempt::trial(dir);
                if let Err(error) = attempt.advance(dir, Phase::Trial) {
                    tracing::error!(%error, "could not record Edge trial");
                } else {
                    exec(&trial);
                }
            }
            Err(error) if error.kind() == ErrorKind::NotFound => {}
            Err(error) => {
                tracing::error!(%error, "could not start trial of staged Edge update");
                remove_slot(dir, NEXT);
                Attempt::trial(dir).finish(
                    dir,
                    Phase::Failed,
                    &format!("Could not stage Edge trial: {error}"),
                );
            }
        }
    }
    // Record recovery before exec: the previous binary can fail before reaching main.
    // exec keeps the PID, whereas a systemd restart starts a different process.
    if let Some(mut attempt) = Attempt::load(dir) {
        match attempt.phase {
            Phase::Trial | Phase::Staged if trial.exists() => {
                attempt.recovery_pid = Some(std::process::id());
                if let Err(error) = attempt.advance(dir, Phase::Recovering) {
                    tracing::error!(%error, "could not record Edge recovery");
                }
            }
            Phase::Recovering if attempt.recovery_pid != Some(std::process::id()) => {
                attempt.finish(
                    dir,
                    Phase::RecoveryFailed,
                    "The previous Edge version did not become ready during recovery.",
                );
            }
            Phase::Downloading | Phase::Verifying | Phase::Staged if !dir.join(NEXT).exists() => {
                attempt.finish(
                    dir,
                    Phase::Failed,
                    "Edge update was interrupted before trial.",
                )
            }
            _ => {}
        }
    }
    if entry && active.is_file() {
        exec(&active);
    }
    Ok(())
}

pub fn confirm(dir: &Path) -> Result<()> {
    if !supported() {
        return Ok(());
    }
    let candidate = trial_running(dir);
    if candidate {
        fs::rename(dir.join(TRIAL), dir.join(ACTIVE)).context("commit ready Edge update")?;
        tracing::info!(version = EDGE_VERSION, "Edge update is ready");
    }
    if let Some(mut attempt) = Attempt::load(dir) {
        match attempt.phase {
            // A crash after promotion can leave the record one write behind.
            Phase::Trial
                if candidate
                    || (running(&dir.join(ACTIVE))
                        && !dir.join(TRIAL).exists()
                        && attempt.target_version.as_deref() == Some(EDGE_VERSION)) =>
            {
                attempt.finish(dir, Phase::Confirmed, "");
            }
            Phase::Recovering if attempt.from_version == EDGE_VERSION => {
                attempt.finish(
                    dir,
                    Phase::RolledBack,
                    "Edge update did not become ready. The previous version was restored.",
                );
            }
            Phase::Recovering | Phase::Trial => {
                attempt.finish(
                    dir,
                    Phase::RecoveryFailed,
                    "Edge could not restore the previous version.",
                );
            }
            _ => {}
        }
    }
    if !candidate && !dir.join(NEXT).exists() {
        remove_slot(dir, TRIAL);
    }
    Ok(())
}
