use anyhow::{ensure, Context, Result};
use serde::Serialize;
#[cfg(target_os = "linux")]
use std::path::Path;

#[derive(Serialize)]
pub(crate) struct Capacity {
    architecture: &'static str,
    runtime: &'static str,
    affinity_cores: u32,
    effective_cpu_millis: u64,
    memory_limit_bytes: u64,
    memory_available_bytes: u64,
    temporary_free_bytes: u64,
    temporary_free_inodes: u64,
    invocation_slots: usize,
    free_invocation_slots: usize,
    deployment_slots: usize,
    free_deployment_slots: usize,
}

impl Capacity {
    pub(crate) fn sample(invocations: (usize, usize), deployments: (usize, usize)) -> Result<Self> {
        let affinity_cores = affinity();
        let mut system = sysinfo::System::new();
        system.refresh_memory();
        let mut capacity = Self {
            architecture: std::env::consts::ARCH,
            runtime: super::package::RUNTIME,
            affinity_cores,
            effective_cpu_millis: u64::from(affinity_cores) * 1000,
            memory_limit_bytes: system.total_memory(),
            memory_available_bytes: system.available_memory(),
            temporary_free_bytes: 0,
            temporary_free_inodes: 0,
            invocation_slots: invocations.0,
            free_invocation_slots: invocations.1,
            deployment_slots: deployments.0,
            free_deployment_slots: deployments.1,
        };
        if let Ok(volume) = rustix::fs::statvfs(std::env::temp_dir()) {
            capacity.temporary_free_bytes = volume.f_bavail.saturating_mul(volume.f_frsize);
            capacity.temporary_free_inodes = volume.f_favail;
        }
        #[cfg(target_os = "linux")]
        {
            let mount = Path::new("/sys/fs/cgroup");
            let directory = cgroup_v2_directory().context("find executor cgroup v2 path")?;
            ensure!(
                mount.join(&directory).join("cgroup.controllers").is_file(),
                "executor cgroup v2 mount is unavailable"
            );
            capacity.apply_cgroup(mount, &directory);
        }
        #[cfg(not(target_os = "linux"))]
        anyhow::bail!("executor limits require Linux cgroup v2");
        #[cfg(target_os = "linux")]
        {
            ensure!(
                capacity.memory_limit_bytes > 0,
                "executor memory limit is unavailable"
            );
            capacity.memory_available_bytes = capacity
                .memory_available_bytes
                .min(capacity.memory_limit_bytes);
            Ok(capacity)
        }
    }

    #[cfg(target_os = "linux")]
    fn apply_cgroup(&mut self, mount: &Path, directory: &Path) {
        for ancestor in directory.ancestors() {
            let group = mount.join(ancestor);
            if let Some(quota) = read_cpu_limit(&group) {
                self.effective_cpu_millis = self.effective_cpu_millis.min(quota);
            }
            if let Some(limit) = read_bytes(group.join("memory.max")) {
                self.memory_limit_bytes = self.memory_limit_bytes.min(limit);
                let available = read_bytes(group.join("memory.current"))
                    .map_or(0, |usage| limit.saturating_sub(usage));
                self.memory_available_bytes = self.memory_available_bytes.min(available);
            }
        }
    }
}

fn affinity() -> u32 {
    #[cfg(target_os = "linux")]
    if let Some(count) = std::fs::read_to_string("/proc/thread-self/status")
        .ok()
        .as_deref()
        .and_then(|status| {
            let cpus = status
                .lines()
                .find_map(|line| line.strip_prefix("Cpus_allowed_list:"))?;
            cpus.trim().split(',').try_fold(0u32, |count, range| {
                let (start, end) = range.split_once('-').unwrap_or((range, range));
                let start: u32 = start.parse().ok()?;
                let end: u32 = end.parse().ok()?;
                count.checked_add(end.checked_sub(start)?.checked_add(1)?)
            })
        })
    {
        return count.max(1);
    }
    std::thread::available_parallelism().map_or(1, |count| count.get() as u32)
}

#[cfg(target_os = "linux")]
fn cgroup_v2_directory() -> Option<std::path::PathBuf> {
    let groups = std::fs::read_to_string("/proc/self/cgroup").ok()?;
    let path = Path::new(groups.lines().find_map(|line| line.strip_prefix("0::"))?);
    let path = path.strip_prefix("/").ok()?;
    path.components()
        .all(|item| matches!(item, std::path::Component::Normal(_)))
        .then(|| path.to_path_buf())
}

#[cfg(target_os = "linux")]
fn read_cpu_limit(group: &Path) -> Option<u64> {
    let value = std::fs::read_to_string(group.join("cpu.max")).ok()?;
    let (quota, period) = value.trim().split_once(' ')?;
    quota
        .parse::<u64>()
        .ok()?
        .saturating_mul(1000)
        .checked_div(period.parse().ok()?)
}

#[cfg(target_os = "linux")]
fn read_bytes(path: std::path::PathBuf) -> Option<u64> {
    std::fs::read_to_string(path).ok()?.trim().parse().ok()
}
