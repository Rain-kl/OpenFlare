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

    fn collect_host(&mut self, addresses: [Option<std::net::IpAddr>; 2]) -> HostSample {
        let [ipv4, ipv6] = addresses.map(|ip| ip.map(|ip| ip.to_string()));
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

    pub fn sample(
        &mut self,
        last_error: &str,
        update: Option<HealthEvent>,
        addresses: [Option<std::net::IpAddr>; 2],
        interval: Duration,
    ) -> HostTelemetry {
        // Configuration wakes can arrive between scheduled reports. Only host
        // metrics need a sampling interval; connections and health are live.
        let host = if self.next_report_in(interval).is_zero() {
            self.last_sample = Some(Instant::now());
            Some(self.collect_host(addresses))
        } else {
            None
        };

        let edge_connections = tcp_sockets()
            .into_iter()
            .filter(|socket| socket.connected)
            .count();

        let mut health_events = Vec::new();
        if !last_error.is_empty() {
            health_events.push(HealthEvent {
                event_type: "sync_error",
                severity: "warning",
                message: last_error.into(),
                triggered_at_unix: crate::policy::unix_now(),
                metadata: None,
            });
        }
        health_events.extend(update);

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
pub(crate) struct HealthEvent {
    pub event_type: &'static str,
    pub severity: &'static str,
    pub message: String,
    pub triggered_at_unix: u64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub metadata: Option<serde_json::Value>,
}

pub(crate) struct TcpSocket {
    pub(crate) address: std::net::SocketAddr,
    pub(crate) listening: bool,
    connected: bool,
}

// Linux exposes the address as native-endian 32-bit words.
#[cfg(any(target_os = "linux", test))]
fn proc_ip(raw: &str) -> Option<std::net::IpAddr> {
    let word = |s: &str| u32::from_str_radix(s, 16).ok().map(u32::to_ne_bytes);
    match raw.len() {
        8 => Some(word(raw)?.into()),
        32 if raw.is_ascii() => {
            let mut bytes = [0; 16];
            for (i, part) in bytes.chunks_exact_mut(4).enumerate() {
                part.copy_from_slice(&word(&raw[i * 8..i * 8 + 8])?);
            }
            Some(bytes.into())
        }
        _ => None,
    }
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
            let Some((raw, port)) = fields[1].split_once(':') else {
                continue;
            };
            let Ok(port) = u16::from_str_radix(port, 16) else {
                continue;
            };
            let Some(ip) = proc_ip(raw) else { continue };
            sockets.push(TcpSocket {
                address: std::net::SocketAddr::new(ip, port),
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
    fn listener_families_follow_bound_addresses() {
        use crate::runtime::Listeners;
        let v4 = std::net::Ipv4Addr::LOCALHOST;
        let v6 = std::net::Ipv6Addr::LOCALHOST;
        let raw = format!("{:08X}", u32::from_ne_bytes(v4.octets()));
        assert_eq!(proc_ip(&raw), Some(v4.into()));
        let bind = Listeners::new("[::]:80", Some("[::]:443")).unwrap();
        assert!(bind.covers(v4.into(), false));
        assert!(bind.covers(v6.into(), true));
        assert!(!bind.covers(v4.into(), true));
        let mixed = Listeners::new("[::]:80", Some("0.0.0.0:443")).unwrap();
        assert!(!mixed.covers(v6.into(), false));
    }

    #[test]
    fn dual_stack_requires_both_ports_and_preserves_custom_binds() {
        use crate::runtime::Listeners;
        use std::net::TcpListener;
        assert!(Listeners::new("0.0.0.0:80", Some("0.0.0.0:443"))
            .unwrap()
            .auto_dual_stack(false));
        assert!(!Listeners::new("127.0.0.1:80", Some("0.0.0.0:443"))
            .unwrap()
            .auto_dual_stack(false));
        assert!(!Listeners::new("0.0.0.0:80", None)
            .unwrap()
            .auto_dual_stack(false));
        let mapped = Listeners::new("0.0.0.0:8080", Some("0.0.0.0:8443")).unwrap();
        assert!(!mapped.auto_dual_stack(false));
        assert!(mapped.auto_dual_stack(true));
        assert!(!Listeners::new("127.0.0.1:8080", Some("0.0.0.0:8443"))
            .unwrap()
            .auto_dual_stack(true));
        let Ok(occupied) = TcpListener::bind("[::]:0") else {
            return;
        };
        let http = TcpListener::bind("[::]:0").unwrap();
        let mut pair = Listeners::new(
            &format!("0.0.0.0:{}", http.local_addr().unwrap().port()),
            Some(&format!(
                "0.0.0.0:{}",
                occupied.local_addr().unwrap().port()
            )),
        )
        .unwrap();
        drop(http);
        assert!(pair.try_dual_stack().is_err());
        assert!(pair.http.is_ipv4() && pair.tls.unwrap().is_ipv4());
        drop(occupied);
        pair.try_dual_stack().unwrap();
        assert!(pair.http.is_ipv6() && pair.tls.unwrap().is_ipv6());
    }

    #[test]
    fn config_wake_reports_health_without_resampling_the_host() {
        let mut collector = HostCollector::new(std::env::temp_dir());
        let interval = Duration::from_secs(60);
        let mut report = |error: &str, interval| {
            serde_json::to_value(collector.sample(error, None, [None, None], interval)).unwrap()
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
