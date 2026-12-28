pub(crate) mod performance;
pub(crate) mod tunnel_ingress;
pub(crate) mod tunnel_routing;

use crate::{
    config::{self, SnapshotStore},
    telemetry::tcp_sockets,
    EDGE_VERSION,
};
use anyhow::{Context, Result};
use serde::Serialize;
use std::{
    net::SocketAddr,
    path::Path,
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc,
    },
    time::Duration,
};

#[derive(Clone)]
pub struct Listeners {
    pub http: SocketAddr,
    pub tls: Option<SocketAddr>,
    pub http3: Option<SocketAddr>,
    pub http3_advertise_port: Option<u16>,
    pub http3_ready: Option<Arc<AtomicBool>>,
}

pub fn parse_listener(value: &str) -> Result<SocketAddr> {
    let address = value
        .parse::<SocketAddr>()
        .with_context(|| format!("invalid listener address {value}"))?;
    anyhow::ensure!(address.port() != 0, "listener must use a fixed port");
    Ok(address)
}

impl Listeners {
    pub fn new(http: &str, tls: Option<&str>) -> Result<Self> {
        let http = parse_listener(http)?;
        let tls = tls.map(parse_listener).transpose()?;
        anyhow::ensure!(
            tls != Some(http),
            "HTTP and HTTPS listeners need distinct addresses"
        );
        Ok(Self {
            http,
            tls,
            http3: None,
            http3_advertise_port: None,
            http3_ready: None,
        })
    }

    pub(crate) fn auto_dual_stack(&self, mapped: bool) -> bool {
        let Some(tls) = self.tls else { return false };
        let wildcard = std::net::IpAddr::V4(std::net::Ipv4Addr::UNSPECIFIED);
        self.http.ip() == wildcard
            && tls.ip() == wildcard
            && (mapped || (self.http.port() == 80 && tls.port() == 443))
    }

    pub(crate) fn try_dual_stack(&mut self) -> std::io::Result<()> {
        use socket2::{Domain, Socket, Type};
        let bind = |port| -> std::io::Result<_> {
            let addr = SocketAddr::from(([0u16; 8], port));
            let socket = Socket::new(Domain::IPV6, Type::STREAM, None)?;
            socket.set_reuse_address(true)?;
            socket.set_only_v6(false)?;
            socket.bind(&addr.into())?;
            socket.listen(1)?;
            Ok((addr, socket))
        };
        // Test both ports together before changing the addresses used by Pingora and readiness.
        let Some(https) = self.tls else { return Ok(()) };
        let (http, _http_socket) = bind(self.http.port())?;
        let (tls, _tls_socket) = bind(https.port())?;
        self.http = http;
        self.tls = Some(tls);
        Ok(())
    }

    pub(crate) fn covers(&self, ip: std::net::IpAddr, v6_only: bool) -> bool {
        [Some(self.http), self.tls]
            .into_iter()
            .flatten()
            .all(|bind| {
                bind.ip() == ip
                    || (bind.ip().is_unspecified()
                        && (bind.is_ipv6() == ip.is_ipv6() || (bind.is_ipv6() && !v6_only)))
            })
    }

    pub async fn ready(&self) -> bool {
        if self.http3.is_some()
            && self
                .http3_ready
                .as_ref()
                .is_none_or(|ready| !ready.load(Ordering::Acquire))
        {
            return false;
        }
        if cfg!(target_os = "linux") {
            let sockets = tcp_sockets();
            return [Some(self.http), self.tls]
                .into_iter()
                .flatten()
                .all(|address| {
                    sockets
                        .iter()
                        .any(|socket| socket.listening && socket.address == address)
                });
        }
        for mut address in [Some(self.http), self.tls].into_iter().flatten() {
            if address.ip().is_unspecified() {
                address.set_ip(if address.is_ipv4() {
                    std::net::Ipv4Addr::LOCALHOST.into()
                } else {
                    std::net::Ipv6Addr::LOCALHOST.into()
                });
            }
            if !tokio::time::timeout(
                Duration::from_millis(150),
                tokio::net::TcpStream::connect(address),
            )
            .await
            .is_ok_and(|result| result.is_ok())
            {
                return false;
            }
        }
        true
    }
}

pub(crate) async fn claim_control(state_dir: &Path) -> Result<std::fs::File> {
    use std::os::fd::AsRawFd;

    let lock = std::fs::OpenOptions::new()
        .create(true)
        .truncate(false)
        .read(true)
        .write(true)
        .open(state_dir.join("control.lock"))?;
    loop {
        // Durably writing snapshots requires exclusive ownership while listeners overlap.
        if unsafe { libc::flock(lock.as_raw_fd(), libc::LOCK_EX | libc::LOCK_NB) } == 0 {
            return Ok(lock);
        }
        let error = std::io::Error::last_os_error();
        if error.kind() != std::io::ErrorKind::WouldBlock {
            return Err(error).context("lock Edge control loop");
        }
        tokio::time::sleep(Duration::from_millis(250)).await;
    }
}

pub async fn announce_ready(
    listeners: &Listeners,
    state_dir: &Path,
    state: &SnapshotStore,
) -> Result<()> {
    tokio::time::timeout(Duration::from_secs(15), async {
        while !listeners.ready().await {
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
    })
    .await
    .context("configured listeners did not become ready")?;
    #[derive(Serialize)]
    struct Ready<'a> {
        pid: u32,
        binary_version: &'static str,
        applied_version: &'a str,
        payload_checksum: &'a str,
    }
    loop {
        let Some(current) = state.current() else {
            tokio::time::sleep(Duration::from_millis(100)).await;
            continue;
        };
        match config::persist_private_json(
            &state_dir.join("ready.json"),
            &Ready {
                pid: std::process::id(),
                binary_version: EDGE_VERSION,
                applied_version: &current.version,
                payload_checksum: &current.payload_checksum,
            },
        ) {
            Ok(()) => break,
            Err(error)
                if config::is_disk_pressure(&error)
                    && !crate::control::update::trial_running(state_dir) =>
            {
                // A restored data plane can keep serving while its readiness
                // document is temporarily unwritable. Do not confirm an update
                // or notify systemd until the document has been persisted.
                tracing::warn!(%error, "could not persist Edge readiness; will retry");
                // Type=notify services have a finite TimeoutStartSec. Keep a
                // running, snapshot-backed data plane alive without declaring
                // READY until ready.json has been durably persisted.
                if let Err(notify_error) = extend_systemd_startup() {
                    tracing::warn!(%notify_error, "cannot extend systemd startup deadline");
                }
                tokio::time::sleep(Duration::from_secs(3)).await;
            }
            Err(error) => return Err(error),
        }
    }
    // Keep the last working executable until the notify socket accepts readiness.
    notify_systemd()?;
    crate::control::update::confirm(state_dir)
}

#[cfg(target_os = "linux")]
fn notify_systemd() -> Result<()> {
    notify_systemd_message(b"READY=1\nSTATUS=Pingora configuration active")
}

#[cfg(target_os = "linux")]
fn extend_systemd_startup() -> Result<()> {
    notify_systemd_message(b"EXTEND_TIMEOUT_USEC=30000000\nSTATUS=Waiting for disk space")
}

#[cfg(target_os = "linux")]
fn notify_systemd_message(message: &[u8]) -> Result<()> {
    use std::os::linux::net::SocketAddrExt;
    use std::os::unix::{
        ffi::OsStrExt,
        net::{SocketAddr, UnixDatagram},
    };
    let Some(socket) = std::env::var_os("NOTIFY_SOCKET") else {
        return Ok(());
    };
    let addr = match socket.as_bytes().strip_prefix(b"@") {
        Some(name) => SocketAddr::from_abstract_name(name),
        None => SocketAddr::from_pathname(&socket),
    }?;
    UnixDatagram::unbound()?.send_to_addr(message, &addr)?;
    Ok(())
}

#[cfg(not(target_os = "linux"))]
fn notify_systemd() -> Result<()> {
    Ok(())
}
#[cfg(not(target_os = "linux"))]
fn extend_systemd_startup() -> Result<()> {
    Ok(())
}

// Pingora handles SIGTERM by draining listeners. The service manager restarts the node.
pub(crate) fn request_restart() {
    let status = unsafe { libc::raise(libc::SIGTERM) };
    if status != 0 {
        tracing::error!(error = %std::io::Error::last_os_error(), "could not signal Edge restart");
    }
}
