use crate::{BasicInfo, RealTimeMetrics};
use serde::Serialize;

#[derive(Serialize)]
pub struct HostSample {
    profile: SystemProfile,
    host_metrics: MetricSnapshot,
}

impl HostSample {
    pub fn new(basic: BasicInfo, metrics: &RealTimeMetrics) -> Self {
        let profile = SystemProfile {
            hostname: basic.hostname,
            os_name: basic.os_name,
            os_version: basic.os_version,
            kernel_version: basic.kernel_version,
            architecture: basic.arch,
            cpu_model: basic.cpu_name,
            cpu_cores: basic.cpu_cores,
            cpu_physical_cores: basic.cpu_physical_cores,
            virtualization: basic.virtualization,
            gpu_name: basic.gpu_name,
            total_memory_bytes: basic.mem_total,
            swap_total_bytes: basic.swap_total,
            total_disk_bytes: basic.disk_total,
            ipv4: basic.ipv4.unwrap_or_default(),
            ipv6: basic.ipv6.unwrap_or_default(),
            probe_version: basic.version,
            uptime_seconds: basic.uptime,
            reported_at_unix: basic.reported_at_unix,
        };

        let metric = MetricSnapshot {
            captured_at_unix: metrics.captured_at_unix,
            cpu_usage_percent: metrics.cpu.usage,
            gpu_usage_percent: metrics.gpu,
            memory_used_bytes: metrics.ram.used,
            memory_total_bytes: metrics.ram.total,
            swap_used_bytes: metrics.swap.used,
            swap_total_bytes: metrics.swap.total,
            load1: metrics.load.load1,
            load5: metrics.load.load5,
            load15: metrics.load.load15,
            temp: metrics.temp,
            storage_used_bytes: metrics.disk.used,
            storage_total_bytes: metrics.disk.total,
            disk_read_bytes: metrics.disk.read_bytes,
            disk_write_bytes: metrics.disk.write_bytes,
            net_in: metrics.network.down,
            net_out: metrics.network.up,
            net_total_up: metrics.network.total_up,
            net_total_down: metrics.network.total_down,
            process_count: metrics.process,
            tcp_connections: metrics.connections.tcp,
            udp_connections: metrics.connections.udp,
            uptime_seconds: metrics.uptime,
        };
        Self {
            profile,
            host_metrics: metric,
        }
    }
}

#[derive(Serialize)]
struct SystemProfile {
    hostname: String,
    os_name: String,
    os_version: String,
    kernel_version: String,
    architecture: String,
    cpu_model: String,
    cpu_cores: u64,
    cpu_physical_cores: u64,
    virtualization: String,
    gpu_name: String,
    total_memory_bytes: u64,
    swap_total_bytes: u64,
    total_disk_bytes: u64,
    ipv4: String,
    ipv6: String,
    probe_version: String,
    uptime_seconds: u64,
    reported_at_unix: u64,
}

#[derive(Serialize)]
struct MetricSnapshot {
    captured_at_unix: u64,
    cpu_usage_percent: f64,
    gpu_usage_percent: f64,
    memory_used_bytes: u64,
    memory_total_bytes: u64,
    swap_used_bytes: u64,
    swap_total_bytes: u64,
    load1: f64,
    load5: f64,
    load15: f64,
    temp: f64,
    storage_used_bytes: u64,
    storage_total_bytes: u64,
    disk_read_bytes: u64,
    disk_write_bytes: u64,
    net_in: u64,
    net_out: u64,
    net_total_up: u64,
    net_total_down: u64,
    process_count: u64,
    tcp_connections: u64,
    udp_connections: u64,
    uptime_seconds: u64,
}
