use anyhow::Result;
#[cfg(target_os = "linux")]
use anyhow::{ensure, Context};
use serde::{Deserialize, Serialize};
use std::path::Path;
#[cfg(target_os = "linux")]
use std::path::PathBuf;

#[derive(Serialize)]
pub(crate) struct Capacity {
    architecture: &'static str,
    direct_ingress: bool,
    runtime: &'static str,
    #[serde(skip_serializing_if = "Option::is_none")]
    benchmark: Option<super::benchmark::Measurement>,
    #[serde(flatten)]
    cpu: CpuLimit,
    memory_limit_bytes: u64,
    memory_available_bytes: u64,
    temporary_free_bytes: u64,
    temporary_free_inodes: u64,
    invocation_slots: usize,
    free_invocation_slots: usize,
    deployment_slots: usize,
    free_deployment_slots: usize,
}

#[derive(Clone, Debug, Deserialize, Eq, PartialEq, Serialize)]
pub(crate) struct CpuLimit {
    affinity_cores: u32,
    effective_cpu_millis: u64,
}

impl Capacity {
    #[cfg(target_os = "linux")]
    pub(crate) fn sample(
        invocations: (usize, usize),
        deployments: (usize, usize),
        report: Option<&Path>,
        direct_ingress: bool,
    ) -> Result<Self> {
        let group = cgroup_v2_directory()?;
        let cpu = CpuLimit::sample(&group);
        let mut system = sysinfo::System::new();
        system.refresh_memory();
        let mut capacity = Self {
            architecture: std::env::consts::ARCH,
            direct_ingress,
            runtime: super::package::RUNTIME,
            benchmark: report.and_then(|path| super::benchmark::load_report(path, &cpu)),
            cpu,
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
        for group in cgroup_ancestors(&group) {
            if let Some(limit) = read_bytes(group.join("memory.max")) {
                capacity.memory_limit_bytes = capacity.memory_limit_bytes.min(limit);
                let available = read_bytes(group.join("memory.current"))
                    .map_or(0, |usage| limit.saturating_sub(usage));
                capacity.memory_available_bytes = capacity.memory_available_bytes.min(available);
            }
        }
        ensure!(
            capacity.memory_limit_bytes > 0,
            "executor memory limit is unavailable"
        );
        capacity.memory_available_bytes = capacity
            .memory_available_bytes
            .min(capacity.memory_limit_bytes);
        Ok(capacity)
    }

    #[cfg(not(target_os = "linux"))]
    pub(crate) fn sample(
        _: (usize, usize),
        _: (usize, usize),
        _: Option<&Path>,
        _: bool,
    ) -> Result<Self> {
        anyhow::bail!("executor limits require Linux cgroup v2");
    }
}

impl CpuLimit {
    pub(crate) fn current() -> Result<Self> {
        #[cfg(target_os = "linux")]
        return Ok(Self::sample(&cgroup_v2_directory()?));
        #[cfg(not(target_os = "linux"))]
        anyhow::bail!("benchmark reports require Linux cgroup v2");
    }

    #[cfg(target_os = "linux")]
    fn sample(directory: &Path) -> Self {
        let affinity_cores = affinity();
        let effective_cpu_millis = cgroup_ancestors(directory)
            .filter_map(read_cpu_limit)
            .fold(u64::from(affinity_cores) * 1000, u64::min);
        Self {
            affinity_cores,
            effective_cpu_millis,
        }
    }
}

#[cfg(target_os = "linux")]
fn affinity() -> u32 {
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
const CGROUP_MOUNT: &str = "/sys/fs/cgroup";

#[cfg(target_os = "linux")]
fn cgroup_v2_directory() -> Result<PathBuf> {
    let groups = std::fs::read_to_string("/proc/self/cgroup")?;
    let directory = groups
        .lines()
        .find_map(|line| line.strip_prefix("0::/"))
        .context("find executor cgroup v2 path")?;
    let relative = Path::new(directory);
    ensure!(
        relative
            .components()
            .all(|item| matches!(item, std::path::Component::Normal(_))),
        "invalid cgroup v2 path"
    );
    let path = Path::new(CGROUP_MOUNT).join(relative);
    ensure!(
        path.join("cgroup.controllers").is_file(),
        "executor cgroup v2 mount is unavailable"
    );
    Ok(path)
}

#[cfg(target_os = "linux")]
fn cgroup_ancestors(group: &Path) -> impl Iterator<Item = &Path> {
    group
        .ancestors()
        .take_while(|path| path.starts_with(CGROUP_MOUNT))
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
