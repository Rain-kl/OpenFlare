use openflare_tunnel_common::protocol::PATH_CONNECTOR_HEALTH;
use std::net::SocketAddr;
use std::sync::atomic::Ordering;
use std::time::{Duration, Instant};
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;
use tokio::task::JoinSet;

use crate::attachments::Attachments;

const PROBE_TIMEOUT: Duration = Duration::from_secs(2);

/// Refreshes the attachment proofs used by the controller and local dispatch.
pub async fn probe_connectors(state: &Attachments) {
    const MAX_PROBES: usize = 16;
    let mut probes = JoinSet::new();
    for entry in state.all_connectors().await {
        if probes.len() == MAX_PROBES {
            let _ = probes.join_next().await;
        }
        probes.spawn(async move {
            let rtt = probe_connector_endpoint(entry.address).await;
            if let Some(rtt_ms) = rtt {
                entry.rtt_ms.store(rtt_ms, Ordering::Release);
            }
            entry.healthy.store(rtt.is_some(), Ordering::Release);
        });
    }
    while probes.join_next().await.is_some() {}
}

async fn probe_connector_endpoint(addr: SocketAddr) -> Option<i64> {
    let start = Instant::now();
    let probe = async {
        let mut stream = TcpStream::connect(addr).await.ok()?;
        let req = format!(
            "GET {PATH_CONNECTOR_HEALTH} HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n"
        );
        stream.write_all(req.as_bytes()).await.ok()?;
        let mut buf = [0u8; 256];
        let n = stream.read(&mut buf).await.ok()?;
        let head = std::str::from_utf8(&buf[..n]).ok()?;
        if head.starts_with("HTTP/1.1 200") || head.starts_with("HTTP/1.0 200") {
            Some(start.elapsed().as_millis().max(1) as i64)
        } else {
            None
        }
    };
    tokio::time::timeout(PROBE_TIMEOUT, probe)
        .await
        .ok()
        .flatten()
}
