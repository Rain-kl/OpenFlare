use openflare_probe::{telemetry::HostSample, ProbeCollector, ProbeCollectorConfig};
use serde::Serialize;
use std::path::PathBuf;
use std::time::{Duration, Instant};

pub(crate) struct HostCollector {
    probe: ProbeCollector,
    probe_version: String,
    last_sample: Option<Instant>,
}

impl HostCollector {
    pub fn new(root: PathBuf) -> Self {
        Self {
            probe: ProbeCollector::new(ProbeCollectorConfig {
                fallback_disk_path: Some(root),
                excluded_nic_keywords: Vec::new(),
            }),
            last_sample: None,
            probe_version: format!("openflare-edge/{}", crate::EDGE_VERSION),
        }
    }

    fn collect_host(&mut self, node_ip: &str) -> HostSample {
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

        HostSample::new(basic, &metrics)
    }

    // An early wake must not push the next host report back a full interval.
    pub fn next_report_in(&self, interval: Duration) -> Duration {
        self.last_sample.map_or(Duration::ZERO, |last| {
            interval.saturating_sub(last.elapsed())
        })
    }

    pub fn sample(&mut self, last_error: &str, node_ip: &str, interval: Duration) -> HostTelemetry {
        // Configuration wakes can arrive between scheduled reports. Only host
        // metrics need a sampling interval; connections and health are live.
        let host = if self.next_report_in(interval).is_zero() {
            self.last_sample = Some(Instant::now());
            Some(self.collect_host(node_ip))
        } else {
            None
        };

        let edge_connections = tcp_sockets()
            .into_iter()
            .filter(|socket| socket.connected)
            .count();

        let health_events = if last_error.is_empty() {
            vec![]
        } else {
            vec![HealthEvent {
                event_type: "sync_error",
                severity: "warning",
                message: last_error.into(),
                triggered_at_unix: crate::policy::unix_now(),
            }]
        };

        HostTelemetry {
            host,
            edge_connections,
            health_events,
        }
    }
}

#[derive(Serialize)]
pub(crate) struct HostTelemetry {
    #[serde(flatten)]
    host: Option<HostSample>,
    edge_connections: usize,
    health_events: Vec<HealthEvent>,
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

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn config_wake_reports_health_without_resampling_the_host() {
        let mut collector = HostCollector::new(std::env::temp_dir());
        let interval = Duration::from_secs(60);
        let mut report = |error: &str, interval| {
            serde_json::to_value(collector.sample(error, "127.0.0.1", interval)).unwrap()
        };
        assert!(report("", interval)["host_metrics"].is_object());
        let wake = report("sync failed", interval);
        assert!(wake.get("host_metrics").is_none() && wake.get("profile").is_none());
        assert!(wake["edge_connections"].is_number());
        assert_eq!(wake["health_events"][0]["message"], "sync failed");
        assert_eq!(report("", interval)["health_events"], serde_json::json!([]));
        assert!(report("", Duration::ZERO)["host_metrics"].is_object());
    }
}
