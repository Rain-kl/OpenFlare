use std::{
    collections::HashMap,
    path::{Path, PathBuf},
    sync::{Arc, RwLock},
};

#[derive(Clone)]
pub struct PagesReleases {
    path: PathBuf,
    releases: Arc<RwLock<HashMap<u64, String>>>,
}

impl PagesReleases {
    pub fn open(state_dir: &Path, legacy: Option<&HashMap<u64, String>>) -> Self {
        let path = state_dir.join("pages").join("releases.json");
        let releases = match std::fs::read(&path) {
            Ok(data) => match serde_json::from_slice::<HashMap<u64, String>>(&data) {
                Ok(mut releases) => {
                    releases.retain(|id, hash| *id != 0 && valid_hash(hash));
                    releases
                }
                Err(error) => {
                    tracing::warn!(%error, "could not restore Pages release pointers");
                    legacy.cloned().unwrap_or_default()
                }
            },
            Err(error) => {
                if error.kind() != std::io::ErrorKind::NotFound {
                    tracing::warn!(%error, "could not read Pages release pointers");
                }
                legacy.cloned().unwrap_or_default()
            }
        };
        Self {
            path,
            releases: Arc::new(RwLock::new(releases)),
        }
    }

    pub(super) fn root(&self, project_id: u64) -> Option<PathBuf> {
        let releases = self.releases.read().expect("Pages release lock poisoned");
        let hash = releases.get(&project_id)?;
        Some(
            self.path
                .parent()
                .expect("Pages release state directory")
                .join("projects")
                .join(project_id.to_string())
                .join("releases")
                .join(hash),
        )
    }

    pub(crate) fn entries(&self) -> HashMap<u64, String> {
        self.releases
            .read()
            .expect("Pages release lock poisoned")
            .clone()
    }

    // The Pages sync loop is the sole writer. Publish only after the pointer is durable.
    pub(crate) async fn replace(&self, releases: HashMap<u64, String>) -> anyhow::Result<()> {
        let state = self.clone();
        tokio::task::spawn_blocking(move || {
            // Before publishing a changed project pointer, durably start its
            // own drain window. A shared releases.json mtime is not sufficient:
            // unrelated projects must not affect each other's reclamation.
            let old = state.releases.read().expect("Pages release lock poisoned");
            for (project, previous) in old.iter() {
                if releases.get(project) != Some(previous) {
                    super::record_project_switch(
                        state.path.parent().expect("Pages release state directory"),
                        *project,
                    )?;
                }
            }
            drop(old);
            crate::config::persist_private_json(&state.path, &releases)?;
            *state.releases.write().expect("Pages release lock poisoned") = releases;
            Ok(())
        })
        .await?
    }
}

pub(super) fn valid_hash(hash: &str) -> bool {
    hash.len() == 64 && hash.bytes().all(|byte| byte.is_ascii_hexdigit())
}
