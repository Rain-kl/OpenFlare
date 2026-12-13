use crate::{
    identity::{NodeIdentity, PeerDirectory},
    routing::{Capability, RoutingTable},
};
use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use lru::LruCache;
use rand::RngCore;
use serde::{de::DeserializeOwned, Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    collections::HashSet,
    num::NonZeroUsize,
    sync::Mutex,
    time::{Duration, Instant},
};

const REPLAY_CACHE_CAP: usize = 4096;
const REPLAY_WINDOW: Duration = Duration::from_secs(10);

/// Replay guard bounding seen multi-hop route nonces.
pub struct ReplayGuard {
    seen: Mutex<LruCache<[u8; 16], Instant>>,
}

impl Default for ReplayGuard {
    fn default() -> Self {
        Self {
            seen: Mutex::new(LruCache::new(NonZeroUsize::new(REPLAY_CACHE_CAP).unwrap())),
        }
    }
}

impl ReplayGuard {
    pub fn check_and_record(&self, nonce: [u8; 16]) -> Result<()> {
        let now = Instant::now();
        let mut guard = self.seen.lock().expect("mesh replay guard lock poisoned");
        if let Some(seen_at) = guard.get(&nonce) {
            if now.duration_since(*seen_at) < REPLAY_WINDOW {
                anyhow::bail!("replayed multi-hop route nonce");
            }
        }
        guard.put(nonce, now);
        Ok(())
    }
}

/// The inner JSON is signed as produced. Each hop verifies its exact bytes
/// and forwards the original protobuf frame without re-encoding either layer.
#[derive(Clone, PartialEq, prost::Message)]
pub struct SignedEnvelope {
    #[prost(bytes = "bytes", tag = "1")]
    pub raw_payload: Bytes,
    #[prost(bytes = "bytes", tag = "2")]
    pub certificate: Bytes,
    #[prost(bytes = "bytes", tag = "3")]
    pub signature: Bytes,
}

/// Common routing header embedded inside multi-hop relay intents.
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct RouteHeader {
    pub purpose: String,
    pub path: Vec<String>,
    pub nonce: [u8; 16],
    pub ttl_ms: u32,
}

impl SignedEnvelope {
    pub fn sign<T: Serialize>(identity: &NodeIdentity, payload: &T) -> Result<Self> {
        let raw_payload = serde_json::to_vec(payload)?;
        let signature = identity.sign(&raw_payload)?;
        Ok(Self {
            raw_payload: raw_payload.into(),
            certificate: Bytes::copy_from_slice(identity.cert_der()),
            signature: signature.into(),
        })
    }

    pub fn decode_and_verify<T: DeserializeOwned>(
        &self,
        expected_origin: &str,
        expected_cert_sha256: Option<&str>,
    ) -> Result<T> {
        if let Some(expected_hash) = expected_cert_sha256 {
            use base64::{engine::general_purpose::STANDARD, Engine};
            let encoded = STANDARD.encode(&self.certificate);
            let actual = hex::encode(Sha256::digest(encoded.as_bytes()));
            ensure!(actual == expected_hash, "origin certificate hash mismatch");
        }
        NodeIdentity::verify_cert_signature(
            &self.certificate,
            expected_origin,
            &self.raw_payload,
            &self.signature,
        )?;
        serde_json::from_slice(&self.raw_payload).context("decode signed route payload")
    }
}

pub fn random_nonce() -> [u8; 16] {
    let mut nonce = [0u8; 16];
    rand::thread_rng().fill_bytes(&mut nonce);
    nonce
}

/// Validates a received multi-hop [`SignedEnvelope`] and returns `(position, next_hop, remaining_ttl)`.
pub fn verify_and_advance(
    self_id: &str,
    incoming_peer: &str,
    header: &RouteHeader,
    envelope: &SignedEnvelope,
    expected_purpose: &str,
    required_cap: Capability,
    max_ttl: Duration,
    peers: &PeerDirectory,
    routing: &RoutingTable,
    replay: &ReplayGuard,
) -> Result<(Option<String>, Duration)> {
    ensure!(header.purpose == expected_purpose, "unexpected route purpose");
    ensure!(
        header.ttl_ms > 0 && u64::from(header.ttl_ms) <= max_ttl.as_millis() as u64 + 250,
        "expired or excessive route TTL"
    );
    ensure!(
        (2..=4).contains(&header.path.len()),
        "invalid mesh route length"
    );
    ensure!(
        header.path.iter().collect::<HashSet<_>>().len() == header.path.len(),
        "mesh route repeats a node"
    );
    let pos = header
        .path
        .windows(2)
        .position(|pair| pair[0] == incoming_peer && pair[1] == self_id)
        .map(|idx| idx + 1)
        .context("mesh route does not match incoming peer")?;

    let expected_hash = routing
        .cert_sha256_for_node(&header.path[0], peers)
        .context("origin certificate hash is absent from routing directory")?;
    if pos == 1 {
        let peer_hash = peers
            .cert_sha256(incoming_peer)
            .context("incoming peer certificate missing")?;
        ensure!(peer_hash == expected_hash, "incoming peer cert mismatch");
    }

    // Authorize each hop capability along the path.
    for pair in header.path.windows(2) {
        ensure!(
            routing.authorizes_hop_capability(&pair[0], &pair[1], required_cap, peers),
            "mesh hop {} -> {} lacks required capability",
            pair[0],
            pair[1]
        );
    }

    use base64::{engine::general_purpose::STANDARD, Engine};
    let encoded = STANDARD.encode(&envelope.certificate);
    let actual_hash = hex::encode(Sha256::digest(encoded.as_bytes()));
    ensure!(
        actual_hash == expected_hash,
        "route envelope certificate does not match origin"
    );
    NodeIdentity::verify_cert_signature(
        &envelope.certificate,
        &header.path[0],
        &envelope.raw_payload,
        &envelope.signature,
    )?;

    replay.check_and_record(header.nonce)?;

    let next_hop = header.path.get(pos + 1).cloned();
    Ok((
        next_hop,
        Duration::from_millis(u64::from(header.ttl_ms)).min(max_ttl),
    ))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn replay_guard_rejects_duplicate_nonce() {
        let guard = ReplayGuard::default();
        let nonce = random_nonce();
        guard.check_and_record(nonce).unwrap();
        assert!(guard.check_and_record(nonce).is_err());
    }
}
