//! Signed immutable versioned policy snapshots, canonical digests,
//! atomic switching, and rollback governance (§13.1, §13.2).

use crate::admission::ResourceLimits;
use crate::error::SecurityError;
use crate::request::InspectionCapability;
use crate::scoring::{
    CalibrationStatus, CompiledTopology, DisplayScale, FailurePolicy, Mode, PolicySnapshot,
    PolicySnapshotSpec, ProtectedPattern, TopologyManifest,
};
use ring::hmac;
use ring::signature::{Ed25519KeyPair, KeyPair, UnparsedPublicKey, ED25519};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::HashMap;
use std::sync::{Arc, RwLock};
use std::time::Duration;

const SNAPSHOT_DOMAIN: &[u8] = b"openflare-scef-snapshot-v1\0";
const ROLLBACK_DOMAIN: &[u8] = b"openflare-scef-rollback-v1\0";

/// Complete 19-field provenance metadata required by §13.1 for every atomic snapshot release.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct SnapshotProvenance {
    pub engine_version: String,
    pub parser_version: String,
    pub pingora_dependency_version: String,
    pub adapter_version: String,
    pub route_and_rewrite_version: String,
    pub backend_semantics_version: String,
    pub ruleset_version: String,
    pub evidence_schema_version: String,
    pub group_and_family_version: String,
    pub weight_version: String,
    pub exclusions_version: String,
    pub calibration_version: String,
    pub protection_contract_version: String,
    pub acceptance_plan_version: String,
    pub acceptance_result_id: String,
    pub policy_version: String,
    pub display_scale_version: String,
    pub resource_limits_version: String,
    pub failure_policy_version: String,
}

impl SnapshotProvenance {
    /// Ensures every §13.1 provenance version field is explicitly populated before verification/activation.
    pub fn validate(&self) -> Result<(), SecurityError> {
        let fields = [
            ("engine_version", &self.engine_version),
            ("parser_version", &self.parser_version),
            (
                "pingora_dependency_version",
                &self.pingora_dependency_version,
            ),
            ("adapter_version", &self.adapter_version),
            ("route_and_rewrite_version", &self.route_and_rewrite_version),
            ("backend_semantics_version", &self.backend_semantics_version),
            ("ruleset_version", &self.ruleset_version),
            ("evidence_schema_version", &self.evidence_schema_version),
            ("group_and_family_version", &self.group_and_family_version),
            ("weight_version", &self.weight_version),
            ("exclusions_version", &self.exclusions_version),
            ("calibration_version", &self.calibration_version),
            (
                "protection_contract_version",
                &self.protection_contract_version,
            ),
            ("acceptance_plan_version", &self.acceptance_plan_version),
            ("acceptance_result_id", &self.acceptance_result_id),
            ("policy_version", &self.policy_version),
            ("display_scale_version", &self.display_scale_version),
            ("resource_limits_version", &self.resource_limits_version),
            ("failure_policy_version", &self.failure_policy_version),
        ];
        for (name, val) in fields {
            if val.trim().is_empty() {
                return Err(SecurityError::InvalidConfig(format!(
                    "snapshot provenance field '{name}' must not be empty"
                )));
            }
        }
        Ok(())
    }
}

/// Serializable four-layer resource budget shipped inside an immutable snapshot (§11.3, §13.1).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ResourceLimitsSpec {
    pub max_header_bytes: usize,
    pub max_body_bytes: usize,
    pub max_decompressed_bytes: usize,
    pub max_eval_duration_ms: u64,
    pub max_instances_per_group: usize,
    pub max_findings: usize,
    pub max_tenant_concurrency: usize,
    pub max_tenant_buffer_bytes: usize,
    pub max_tenant_queue_len: usize,
    pub max_node_concurrency: usize,
    pub max_node_buffer_bytes: usize,
    pub max_node_queue_len: usize,
    pub worker_threads: usize,
    pub max_shadow_concurrency: usize,
    pub max_shadow_buffer_bytes: usize,
    pub max_shadow_queue_len: usize,
}

impl From<&ResourceLimits> for ResourceLimitsSpec {
    fn from(limits: &ResourceLimits) -> Self {
        Self {
            max_header_bytes: limits.max_header_bytes,
            max_body_bytes: limits.max_body_bytes,
            max_decompressed_bytes: limits.max_decompressed_bytes,
            max_eval_duration_ms: limits.max_eval_duration.as_millis().max(1) as u64,
            max_instances_per_group: limits.max_instances_per_group,
            max_findings: limits.max_findings,
            max_tenant_concurrency: limits.max_tenant_concurrency,
            max_tenant_buffer_bytes: limits.max_tenant_buffer_bytes,
            max_tenant_queue_len: limits.max_tenant_queue_len,
            max_node_concurrency: limits.max_node_concurrency,
            max_node_buffer_bytes: limits.max_node_buffer_bytes,
            max_node_queue_len: limits.max_node_queue_len,
            worker_threads: limits.worker_threads,
            max_shadow_concurrency: limits.max_shadow_concurrency,
            max_shadow_buffer_bytes: limits.max_shadow_buffer_bytes,
            max_shadow_queue_len: limits.max_shadow_queue_len,
        }
    }
}

impl ResourceLimitsSpec {
    pub fn into_limits(&self) -> Result<ResourceLimits, SecurityError> {
        let limits = ResourceLimits {
            max_header_bytes: self.max_header_bytes,
            max_body_bytes: self.max_body_bytes,
            max_decompressed_bytes: self.max_decompressed_bytes,
            max_eval_duration: Duration::from_millis(self.max_eval_duration_ms),
            max_instances_per_group: self.max_instances_per_group,
            max_findings: self.max_findings,
            max_tenant_concurrency: self.max_tenant_concurrency,
            max_tenant_buffer_bytes: self.max_tenant_buffer_bytes,
            max_tenant_queue_len: self.max_tenant_queue_len,
            max_node_concurrency: self.max_node_concurrency,
            max_node_buffer_bytes: self.max_node_buffer_bytes,
            max_node_queue_len: self.max_node_queue_len,
            worker_threads: self.worker_threads,
            max_shadow_concurrency: self.max_shadow_concurrency,
            max_shadow_buffer_bytes: self.max_shadow_buffer_bytes,
            max_shadow_queue_len: self.max_shadow_queue_len,
        };
        limits.validate()?;
        Ok(limits)
    }
}

/// Complete serializable SCEF v2.1 policy snapshot payload bound atomically to each request (§13.1).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct PolicySnapshotPayload {
    pub schema_version: u32,
    pub snapshot_id: String,
    pub policy_id: String,
    pub sequence: u64,
    pub issued_at_unix: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub expires_at_unix: Option<i64>,
    pub provenance: SnapshotProvenance,
    pub mode: Mode,
    pub calibration_status: CalibrationStatus,
    pub require_validated_snapshot_for_enforce: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub raw_block_boundary: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub min_np_boundary: Option<u64>,
    pub display_scale: DisplayScale,
    pub failure_policy: FailurePolicy,
    pub inspection_capability: InspectionCapability,
    pub max_instances_per_group: usize,
    pub topology: TopologyManifest,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub protected_patterns: Vec<ProtectedPattern>,
    pub resource_limits: ResourceLimitsSpec,
}

impl PolicySnapshotPayload {
    /// Deterministic RFC 8785 JCS canonical domain-separated digest bytes over the full payload.
    pub fn canonical_digest(&self) -> Result<String, SecurityError> {
        let val = serde_json::to_value(self)
            .map_err(|e| SecurityError::InvalidConfig(format!("encode snapshot payload: {e}")))?;
        let mut encoded = Vec::with_capacity(512);
        write_jcs_value(&val, &mut encoded)?;
        let mut hasher = Sha256::new();
        hasher.update(SNAPSHOT_DOMAIN);
        hasher.update(&encoded);
        Ok(hex::encode(hasher.finalize()))
    }
}

fn write_jcs_value(value: &serde_json::Value, out: &mut Vec<u8>) -> Result<(), SecurityError> {
    match value {
        serde_json::Value::Null => out.extend_from_slice(b"null"),
        serde_json::Value::Bool(true) => out.extend_from_slice(b"true"),
        serde_json::Value::Bool(false) => out.extend_from_slice(b"false"),
        serde_json::Value::Number(num) => {
            if let Some(i) = num.as_i64() {
                serde_json::to_writer(&mut *out, &i)
                    .map_err(|e| SecurityError::InvalidConfig(format!("encode jcs int: {e}")))?;
            } else if let Some(u) = num.as_u64() {
                serde_json::to_writer(&mut *out, &u)
                    .map_err(|e| SecurityError::InvalidConfig(format!("encode jcs uint: {e}")))?;
            } else if let Some(f) = num.as_f64() {
                if !f.is_finite() {
                    return Err(SecurityError::InvalidConfig(
                        "non-finite float cannot be canonicalized in snapshot payload".into(),
                    ));
                }
                if f == 0.0 {
                    out.push(b'0');
                } else if f.fract() == 0.0 && f.abs() <= 9_007_199_254_740_991.0 {
                    let int_val = f as i64;
                    serde_json::to_writer(&mut *out, &int_val).map_err(|e| {
                        SecurityError::InvalidConfig(format!("encode jcs float-int: {e}"))
                    })?;
                } else {
                    serde_json::to_writer(&mut *out, &f).map_err(|e| {
                        SecurityError::InvalidConfig(format!("encode jcs float: {e}"))
                    })?;
                }
            }
        }
        serde_json::Value::String(s) => {
            serde_json::to_writer(&mut *out, s)
                .map_err(|e| SecurityError::InvalidConfig(format!("encode jcs string: {e}")))?;
        }
        serde_json::Value::Array(items) => {
            out.push(b'[');
            for (idx, item) in items.iter().enumerate() {
                if idx > 0 {
                    out.push(b',');
                }
                write_jcs_value(item, out)?;
            }
            out.push(b']');
        }
        serde_json::Value::Object(map) => {
            let mut entries: Vec<(&str, &serde_json::Value)> =
                map.iter().map(|(k, v)| (k.as_str(), v)).collect();
            // RFC 8785 §3.2.3 sorts keys by UTF-16 code units.
            entries.sort_by(|(a, _), (b, _)| a.encode_utf16().cmp(b.encode_utf16()));
            out.push(b'{');
            for (idx, (k, v)) in entries.into_iter().enumerate() {
                if idx > 0 {
                    out.push(b',');
                }
                serde_json::to_writer(&mut *out, k).map_err(|e| {
                    SecurityError::InvalidConfig(format!("encode jcs key: {e}"))
                })?;
                out.push(b':');
                write_jcs_value(v, out)?;
            }
            out.push(b'}');
        }
    }
    Ok(())
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum SignatureAlgorithm {
    Ed25519,
    HmacSha256,
}

/// Cryptographic public/shared verification key registered for verifying signed snapshots.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum SnapshotVerifyKey {
    Ed25519 { public_key_hex: String },
    HmacSha256 { secret_hex: String },
}

/// Key ring mapping `key_id` -> verification key.
#[derive(Debug, Clone, Default)]
pub struct SnapshotVerifyKeyRing {
    keys: HashMap<String, SnapshotVerifyKey>,
}

impl SnapshotVerifyKeyRing {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn insert(&mut self, key_id: impl Into<String>, key: SnapshotVerifyKey) {
        self.keys.insert(key_id.into(), key);
    }

    pub fn verify_bytes(
        &self,
        key_id: &str,
        algorithm: SignatureAlgorithm,
        message: &[u8],
        signature_hex: &str,
    ) -> Result<(), SecurityError> {
        let key = self.keys.get(key_id).ok_or_else(|| {
            SecurityError::InvalidConfig(format!("unknown snapshot verification key_id '{key_id}'"))
        })?;
        let sig_bytes = hex::decode(signature_hex)
            .map_err(|_| SecurityError::InvalidConfig("invalid signature hex".into()))?;

        match (algorithm, key) {
            (SignatureAlgorithm::Ed25519, SnapshotVerifyKey::Ed25519 { public_key_hex }) => {
                let pub_bytes = hex::decode(public_key_hex)
                    .map_err(|_| SecurityError::InvalidConfig("invalid ed25519 key hex".into()))?;
                UnparsedPublicKey::new(&ED25519, &pub_bytes)
                    .verify(message, &sig_bytes)
                    .map_err(|_| {
                        SecurityError::InvalidConfig("snapshot Ed25519 signature mismatch".into())
                    })
            }
            (SignatureAlgorithm::HmacSha256, SnapshotVerifyKey::HmacSha256 { secret_hex }) => {
                let secret = hex::decode(secret_hex)
                    .map_err(|_| SecurityError::InvalidConfig("invalid hmac secret hex".into()))?;
                let mac_key = hmac::Key::new(hmac::HMAC_SHA256, &secret);
                hmac::verify(&mac_key, message, &sig_bytes).map_err(|_| {
                    SecurityError::InvalidConfig("snapshot HMAC-SHA256 signature mismatch".into())
                })
            }
            _ => Err(SecurityError::InvalidConfig(
                "snapshot signature algorithm does not match key type".into(),
            )),
        }
    }
}

/// Signed immutable policy snapshot envelope (§13.1).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct SignedPolicySnapshot {
    pub payload: PolicySnapshotPayload,
    pub payload_sha256: String,
    pub algorithm: SignatureAlgorithm,
    pub key_id: String,
    pub signature_hex: String,
}

impl SignedPolicySnapshot {
    /// Signs `payload` deterministically with an Ed25519 PKCS#8 seed/keypair.
    pub fn sign_ed25519(
        payload: PolicySnapshotPayload,
        key_id: impl Into<String>,
        seed_32: &[u8; 32],
    ) -> Result<(Self, SnapshotVerifyKey), SecurityError> {
        let keypair = Ed25519KeyPair::from_seed_unchecked(seed_32)
            .map_err(|_| SecurityError::InvalidConfig("invalid Ed25519 seed".into()))?;
        let digest = payload.canonical_digest()?;
        let msg = signing_message(&digest);
        let sig = keypair.sign(&msg);
        let pub_key = SnapshotVerifyKey::Ed25519 {
            public_key_hex: hex::encode(keypair.public_key().as_ref()),
        };
        Ok((
            Self {
                payload,
                payload_sha256: digest,
                algorithm: SignatureAlgorithm::Ed25519,
                key_id: key_id.into(),
                signature_hex: hex::encode(sig.as_ref()),
            },
            pub_key,
        ))
    }

    /// Signs `payload` deterministically with an HMAC-SHA256 shared secret.
    pub fn sign_hmac(
        payload: PolicySnapshotPayload,
        key_id: impl Into<String>,
        secret: &[u8],
    ) -> Result<Self, SecurityError> {
        if secret.len() < 16 {
            return Err(SecurityError::InvalidConfig(
                "HMAC snapshot signing secret must be at least 16 bytes".into(),
            ));
        }
        let digest = payload.canonical_digest()?;
        let msg = signing_message(&digest);
        let key = hmac::Key::new(hmac::HMAC_SHA256, secret);
        let tag = hmac::sign(&key, &msg);
        Ok(Self {
            payload,
            payload_sha256: digest,
            algorithm: SignatureAlgorithm::HmacSha256,
            key_id: key_id.into(),
            signature_hex: hex::encode(tag.as_ref()),
        })
    }

    /// Cryptographically verifies digest, signature, expiry, 19-field provenance, and compiles
    /// into an immutable [`CompiledSignedSnapshot`].
    pub fn verify_and_compile(
        &self,
        key_ring: &SnapshotVerifyKeyRing,
        now_unix: i64,
    ) -> Result<CompiledSignedSnapshot, SecurityError> {
        if self.payload.schema_version == 0 || self.payload.snapshot_id.trim().is_empty() {
            return Err(SecurityError::InvalidConfig(
                "snapshot schema_version and snapshot_id must be valid".into(),
            ));
        }
        if self.payload.sequence == 0 {
            return Err(SecurityError::InvalidConfig(
                "snapshot sequence must be > 0".into(),
            ));
        }
        if self
            .payload
            .expires_at_unix
            .is_some_and(|exp| now_unix > exp)
        {
            return Err(SecurityError::InvalidConfig(format!(
                "snapshot '{}' expired",
                self.payload.snapshot_id
            )));
        }
        let expected_digest = self.payload.canonical_digest()?;
        if !constant_time_eq(self.payload_sha256.as_bytes(), expected_digest.as_bytes()) {
            return Err(SecurityError::InvalidConfig(
                "snapshot canonical digest mismatch".into(),
            ));
        }
        let msg = signing_message(&expected_digest);
        key_ring.verify_bytes(&self.key_id, self.algorithm, &msg, &self.signature_hex)?;

        self.payload.provenance.validate()?;
        let resource_limits = self.payload.resource_limits.into_limits()?;
        let topology = Arc::new(CompiledTopology::compile(self.payload.topology.clone())?);
        let policy = Arc::new(PolicySnapshot::compile(PolicySnapshotSpec {
            snapshot_id: self.payload.snapshot_id.clone(),
            policy_id: self.payload.policy_id.clone(),
            protection_contract_version: self.payload.provenance.protection_contract_version.clone(),
            mode: self.payload.mode,
            calibration_status: self.payload.calibration_status,
            require_validated_snapshot_for_enforce: self
                .payload
                .require_validated_snapshot_for_enforce,
            raw_block_boundary: self.payload.raw_block_boundary,
            min_np_boundary: self.payload.min_np_boundary,
            display_scale: self.payload.display_scale.clone(),
            failure_policy: self.payload.failure_policy,
            inspection_capability: self.payload.inspection_capability,
            max_instances_per_group: self.payload.max_instances_per_group,
            topology,
            protected_patterns: self.payload.protected_patterns.clone(),
        })?);

        Ok(CompiledSignedSnapshot {
            signed: self.clone(),
            policy,
            resource_limits,
        })
    }
}

/// Verified, compiled immutable snapshot ready for atomic production swap or isolated shadow evaluation.
#[derive(Clone)]
pub struct CompiledSignedSnapshot {
    pub signed: SignedPolicySnapshot,
    pub policy: Arc<PolicySnapshot>,
    pub resource_limits: ResourceLimits,
}

impl CompiledSignedSnapshot {
    pub fn snapshot_id(&self) -> &str {
        &self.signed.payload.snapshot_id
    }

    pub fn sequence(&self) -> u64 {
        self.signed.payload.sequence
    }

    pub fn provenance(&self) -> &SnapshotProvenance {
        &self.signed.payload.provenance
    }
}

/// Signed authorization token permitting an explicit emergency rollback to a retained prior snapshot (§13.2).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RollbackAuthorization {
    pub target_snapshot_id: String,
    pub target_sequence: u64,
    pub reason: String,
    pub issued_at_unix: i64,
    pub algorithm: SignatureAlgorithm,
    pub key_id: String,
    pub signature_hex: String,
}

impl RollbackAuthorization {
    pub fn sign_hmac(
        target_snapshot_id: impl Into<String>,
        target_sequence: u64,
        reason: impl Into<String>,
        issued_at_unix: i64,
        key_id: impl Into<String>,
        secret: &[u8],
    ) -> Self {
        let target_snapshot_id = target_snapshot_id.into();
        let reason = reason.into();
        let msg = rollback_message(&target_snapshot_id, target_sequence, &reason, issued_at_unix);
        let key = hmac::Key::new(hmac::HMAC_SHA256, secret);
        let tag = hmac::sign(&key, &msg);
        Self {
            target_snapshot_id,
            target_sequence,
            reason,
            issued_at_unix,
            algorithm: SignatureAlgorithm::HmacSha256,
            key_id: key_id.into(),
            signature_hex: hex::encode(tag.as_ref()),
        }
    }
}

#[derive(Default)]
struct RegistryState {
    current: Option<Arc<CompiledSignedSnapshot>>,
    shadow: Option<Arc<CompiledSignedSnapshot>>,
    previous: Option<Arc<CompiledSignedSnapshot>>,
    highest_sequence: u64,
}

/// Atomic single-request-consistent registry guarding monotonic upgrades, shadow candidates,
/// and cryptographically authorized full-snapshot rollbacks (§13.1, §13.2).
#[derive(Clone, Default)]
pub struct SnapshotRegistry {
    state: Arc<RwLock<RegistryState>>,
}

impl SnapshotRegistry {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn current(&self) -> Option<Arc<CompiledSignedSnapshot>> {
        self.state.read().expect("registry lock poisoned").current.clone()
    }

    pub fn shadow(&self) -> Option<Arc<CompiledSignedSnapshot>> {
        self.state.read().expect("registry lock poisoned").shadow.clone()
    }

    pub fn highest_sequence(&self) -> u64 {
        self.state.read().expect("registry lock poisoned").highest_sequence
    }

    /// Atomically verifies and activates a monotonically newer signed snapshot.
    /// Rejects replayed or older sequence numbers to prevent unauthorized downgrades.
    pub fn switch(
        &self,
        signed: &SignedPolicySnapshot,
        keys: &SnapshotVerifyKeyRing,
        now_unix: i64,
    ) -> Result<Arc<CompiledSignedSnapshot>, SecurityError> {
        let compiled = Arc::new(signed.verify_and_compile(keys, now_unix)?);
        let mut guard = self.state.write().expect("registry lock poisoned");
        if compiled.sequence() <= guard.highest_sequence {
            return Err(SecurityError::InvalidConfig(format!(
                "stale or downgraded snapshot sequence {} <= active sequence {}",
                compiled.sequence(),
                guard.highest_sequence
            )));
        }
        if let Some(prev_active) = guard.current.take() {
            guard.previous = Some(prev_active);
        }
        guard.highest_sequence = compiled.sequence();
        guard.current = Some(Arc::clone(&compiled));
        Ok(compiled)
    }

    /// Stages a cryptographically verified shadow/canary snapshot WITHOUT affecting production routing
    /// (shadow evaluations execute solely in `Mode::Monitor` on an isolated budget).
    pub fn stage_shadow(
        &self,
        signed: &SignedPolicySnapshot,
        keys: &SnapshotVerifyKeyRing,
        now_unix: i64,
    ) -> Result<Arc<CompiledSignedSnapshot>, SecurityError> {
        let mut compiled = signed.verify_and_compile(keys, now_unix)?;
        if compiled.policy.mode != Mode::Monitor {
            return Err(SecurityError::InvalidConfig(
                "shadow candidate snapshot must carry Mode::Monitor to guarantee non-interfering shadow execution".into(),
            ));
        }
        // Explicitly preserve inner immutable signed snapshot while wrapping CompiledSignedSnapshot.
        compiled.signed.payload.mode = Mode::Monitor;
        let compiled = Arc::new(compiled);
        let mut guard = self.state.write().expect("registry lock poisoned");
        guard.shadow = Some(Arc::clone(&compiled));
        Ok(compiled)
    }

    /// Performs an authorized atomic rollback to the retained complete previous snapshot after
    /// re-verifying the authorization token freshness, target binding, and prior snapshot signature.
    pub fn rollback(
        &self,
        auth: &RollbackAuthorization,
        keys: &SnapshotVerifyKeyRing,
        now_unix: i64,
    ) -> Result<Arc<CompiledSignedSnapshot>, SecurityError> {
        const MAX_CLOCK_SKEW_SECS: i64 = 300;
        const ROLLBACK_TOKEN_TTL_SECS: i64 = 3600;
        if auth.target_snapshot_id.trim().is_empty()
            || auth.target_sequence == 0
            || auth.reason.trim().is_empty()
        {
            return Err(SecurityError::InvalidConfig(
                "rollback authorization must specify target_snapshot_id, target_sequence, and reason".into(),
            ));
        }
        if auth.issued_at_unix > now_unix.saturating_add(MAX_CLOCK_SKEW_SECS)
            || now_unix.saturating_sub(auth.issued_at_unix) > ROLLBACK_TOKEN_TTL_SECS
        {
            return Err(SecurityError::InvalidConfig(
                "rollback authorization token expired or outside clock skew tolerance".into(),
            ));
        }
        let msg = rollback_message(
            &auth.target_snapshot_id,
            auth.target_sequence,
            &auth.reason,
            auth.issued_at_unix,
        );
        keys.verify_bytes(&auth.key_id, auth.algorithm, &msg, &auth.signature_hex)?;

        let mut guard = self.state.write().expect("registry lock poisoned");
        let prev = guard.previous.as_ref().cloned().ok_or_else(|| {
            SecurityError::InvalidConfig("no previous complete snapshot retained for rollback".into())
        })?;
        if prev.snapshot_id() != auth.target_snapshot_id || prev.sequence() != auth.target_sequence {
            return Err(SecurityError::InvalidConfig(format!(
                "rollback target ({}, seq {}) does not match retained snapshot ({}, seq {})",
                auth.target_snapshot_id,
                auth.target_sequence,
                prev.snapshot_id(),
                prev.sequence()
            )));
        }
        // Re-verify full signature and protection contract invariants before switching back.
        let reverified = Arc::new(prev.signed.verify_and_compile(keys, now_unix)?);
        let rolled_back_from = guard.current.replace(Arc::clone(&reverified));
        guard.previous = rolled_back_from;
        Ok(reverified)
    }
}

fn signing_message(payload_digest_hex: &str) -> Vec<u8> {
    let mut msg = Vec::with_capacity(SNAPSHOT_DOMAIN.len() + payload_digest_hex.len());
    msg.extend_from_slice(SNAPSHOT_DOMAIN);
    msg.extend_from_slice(payload_digest_hex.as_bytes());
    msg
}

fn rollback_message(
    snapshot_id: &str,
    sequence: u64,
    reason: &str,
    issued_at_unix: i64,
) -> Vec<u8> {
    let mut msg =
        Vec::with_capacity(ROLLBACK_DOMAIN.len() + snapshot_id.len() + reason.len() + 48);
    msg.extend_from_slice(ROLLBACK_DOMAIN);
    msg.extend_from_slice(snapshot_id.as_bytes());
    msg.push(0);
    msg.extend_from_slice(sequence.to_string().as_bytes());
    msg.push(0);
    msg.extend_from_slice(issued_at_unix.to_string().as_bytes());
    msg.push(0);
    msg.extend_from_slice(reason.as_bytes());
    msg
}

fn constant_time_eq(a: &[u8], b: &[u8]) -> bool {
    if a.len() != b.len() {
        return false;
    }
    let mut diff = 0_u8;
    for (&x, &y) in a.iter().zip(b.iter()) {
        diff |= x ^ y;
    }
    diff == 0
}
