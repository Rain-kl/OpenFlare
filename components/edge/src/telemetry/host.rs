use openflare_probe::{telemetry::HostSample, ProbeCollector, ProbeCollectorConfig};
use serde::Serialize;
use std::path::PathBuf;

pub(crate) struct HostCollector {
    probe: ProbeCollector,
    probe_version: String,
}

impl HostCollector {
    pub fn new(root: PathBuf) -> Self {
        Self {
            probe: ProbeCollector::new(ProbeCollectorConfig {
                fallback_disk_path: Some(root),
                excluded_nic_keywords: Vec::new(),
            }),
            probe_version: format!("openflare-edge/{}", crate::EDGE_VERSION),
        }
    }

    pub fn sample(
        &mut self,
        status: &'static str,
        message: &'static str,
        last_error: &str,
        node_ip: &str,
    ) -> HostTelemetry {
        let ipv4 = if node_ip.contains('.') && node_ip != "0.0.0.0" {
            Some(node_ip.to_owned())
        } else {
            None
        };
        let ipv6 = if node_ip.contains(':') {
            Some(node_ip.to_owned())
        } else {
            None
        };

        let basic = self
            .probe
            .collect_basic_info(&self.probe_version, ipv4, ipv6);
        let metrics = self.probe.collect_metrics();

        let host = HostSample::new(basic, &metrics);

        let health = EdgeHealth {
            captured_at_unix: metrics.captured_at_unix,
            status,
            message,
            connections: tcp_sockets()
                .into_iter()
                .filter(|socket| socket.connected)
                .count(),
        };

        let health_events = if last_error.is_empty() {
            vec![]
        } else {
            vec![HealthEvent {
                event_type: "sync_error",
                severity: "warning",
                message: last_error.into(),
                triggered_at_unix: metrics.captured_at_unix,
            }]
        };

        HostTelemetry {
            host,
            edge_health: health,
            health_events,
        }
    }
}

#[derive(Serialize)]
pub(crate) struct HostTelemetry {
    #[serde(flatten)]
    host: HostSample,
    edge_health: EdgeHealth,
    health_events: Vec<HealthEvent>,
}

#[derive(Serialize)]
struct EdgeHealth {
    captured_at_unix: u64,
    status: &'static str,
    message: &'static str,
    connections: usize,
}

#[derive(Serialize)]
struct HealthEvent {
    event_type: &'static str,
    severity: &'static str,
    message: String,
    triggered_at_unix: u64,
}

pub(crate) struct TcpSocket {
    pub(crate) port: u16,
    pub(crate) listening: bool,
    connected: bool,
}

#[cfg(target_os = "linux")]
pub(crate) fn tcp_sockets() -> Vec<TcpSocket> {
    let Ok(fds) = std::fs::read_dir("/proc/self/fd") else {
        return vec![];
    };
    let mut inodes = std::collections::HashSet::new();
    for entry in fds.flatten() {
        if let Ok(target) = std::fs::read_link(entry.path()) {
            if let Some(inode) = target
                .to_str()
                .and_then(|value| value.strip_prefix("socket:["))
                .and_then(|value| value.strip_suffix(']'))
            {
                inodes.insert(inode.to_owned());
            }
        }
    }
    let mut sockets = Vec::new();
    for path in ["/proc/net/tcp", "/proc/net/tcp6"] {
        let Ok(table) = std::fs::read_to_string(path) else {
            continue;
        };
        for line in table.lines().skip(1) {
            let fields = line.split_whitespace().collect::<Vec<_>>();
            if fields.len() < 10 || !inodes.contains(fields[9]) {
                continue;
            }
            let Some(port) = fields[1]
                .split_once(':')
                .and_then(|(_, value)| u16::from_str_radix(value, 16).ok())
            else {
                continue;
            };
            sockets.push(TcpSocket {
                port,
                listening: fields[3] == "0A",
                connected: fields[3] == "01",
            });
        }
    }
    sockets
}

#[cfg(not(target_os = "linux"))]
pub(crate) fn tcp_sockets() -> Vec<TcpSocket> {
    vec![]
}
