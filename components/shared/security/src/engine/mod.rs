//! Strategy Pattern abstraction for pluggable request-inspection and risk-detection engines.

pub mod composite;
pub mod fixture;
#[cfg(feature = "engine-zentinel")]
pub mod zentinel;

use crate::error::SecurityError;
use crate::normalize::NormalizedRequest;
use crate::request::InspectionPhase;
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet, HashMap};
use std::sync::Arc;

/// Explicit request inspection completion state (§10.2).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum InspectionStatus {
    Complete,
    EarlyBlocked,
    Partial,
    Unsupported,
    Timeout,
    Failed,
}

impl InspectionStatus {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Complete => "complete",
            Self::EarlyBlocked => "early_blocked",
            Self::Partial => "partial",
            Self::Unsupported => "unsupported",
            Self::Timeout => "timeout",
            Self::Failed => "failed",
        }
    }

    /// Combines two engine statuses conservatively (worst completeness/failure wins).
    pub fn combine(self, other: Self) -> Self {
        fn rank(status: InspectionStatus) -> u8 {
            match status {
                InspectionStatus::Complete => 0,
                InspectionStatus::EarlyBlocked => 1,
                InspectionStatus::Unsupported => 2,
                InspectionStatus::Partial => 3,
                InspectionStatus::Timeout => 4,
                InspectionStatus::Failed => 5,
            }
        }
        if rank(other) > rank(self) {
            other
        } else {
            self
        }
    }
}

/// Structured reason code explaining non-complete inspection outcomes (§10.2).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum InspectionFailureReason {
    ProtocolError,
    BodyTruncated,
    DecompressionTruncated,
    DecompressionFailed,
    UnsupportedContentType,
    UnsupportedEncoding,
    UnsupportedProtocol,
    BudgetExceeded,
    QueueRejected,
    Cancelled,
    ScoreOverflow,
    EngineError,
    TruncatedInstances,
}

impl InspectionFailureReason {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::ProtocolError => "protocol_error",
            Self::BodyTruncated => "body_truncated",
            Self::DecompressionTruncated => "decompression_truncated",
            Self::DecompressionFailed => "decompression_failed",
            Self::UnsupportedContentType => "unsupported_content_type",
            Self::UnsupportedEncoding => "unsupported_encoding",
            Self::UnsupportedProtocol => "unsupported_protocol",
            Self::BudgetExceeded => "budget_exceeded",
            Self::QueueRejected => "queue_rejected",
            Self::Cancelled => "cancelled",
            Self::ScoreOverflow => "score_overflow",
            Self::EngineError => "engine_error",
            Self::TruncatedInstances => "truncated_instances",
        }
    }
}

/// Declared runtime capabilities of a [`DetectionEngine`] adapter.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct EngineCapabilities {
    pub engine_id: &'static str,
    pub engine_version: &'static str,
    pub supports_body_inspection: bool,
    pub supports_cooperative_cancel: bool,
    pub supports_matched_data: bool,
}

/// Per-request work and cardinality limits enforced during detection (§11.3).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct InspectionBudget {
    pub max_body_bytes: usize,
    pub max_decompressed_bytes: usize,
    pub max_instances_per_group: usize,
    pub max_findings: usize,
}

impl Default for InspectionBudget {
    fn default() -> Self {
        Self {
            max_body_bytes: crate::normalize::MAX_DECOMPRESSED_BODY_BYTES,
            max_decompressed_bytes: crate::normalize::MAX_DECOMPRESSED_BODY_BYTES,
            max_instances_per_group: 16,
            max_findings: 256,
        }
    }
}

/// Engine-agnostic raw rule/signal match emitted by a [`CompiledDetector`].
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RawFinding {
    pub engine_id: String,
    pub rule_id: u32,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub logical_field: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub view_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub position: Option<(usize, usize)>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub summary: Option<String>,
    pub phase: InspectionPhase,
}

/// Result returned by a [`CompiledDetector`] prior to SCEF scoring and policy decision.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct EngineInspectionOutput {
    pub status: InspectionStatus,
    pub failure_reason: Option<InspectionFailureReason>,
    pub findings: Vec<RawFinding>,
    pub hard_block_rule_ids: Vec<u32>,
    pub findings_truncated: bool,
}

impl EngineInspectionOutput {
    pub fn complete() -> Self {
        Self {
            status: InspectionStatus::Complete,
            failure_reason: None,
            findings: Vec::new(),
            hard_block_rule_ids: Vec::new(),
            findings_truncated: false,
        }
    }

    /// Initializes inspection status from normalized body-preparation preconditions (§10.2).
    pub fn from_normalized(request: &NormalizedRequest<'_>, phase: InspectionPhase) -> Self {
        let mut out = Self::complete();
        if phase == InspectionPhase::FullRequest {
            if request.body_prep.unsupported_encoding {
                out.status = InspectionStatus::Unsupported;
                out.failure_reason = Some(InspectionFailureReason::UnsupportedEncoding);
            } else if request.body_prep.decompressed_truncated {
                out.status = InspectionStatus::Partial;
                out.failure_reason = Some(InspectionFailureReason::DecompressionTruncated);
            } else if request.raw.body_truncated_by_proxy || request.body_prep.repaired_truncated {
                out.status = InspectionStatus::Partial;
                out.failure_reason = Some(InspectionFailureReason::BodyTruncated);
            } else if request.body_prep.decompression_failed {
                out.status = InspectionStatus::Partial;
                out.failure_reason = Some(InspectionFailureReason::DecompressionFailed);
            } else if request.body_prep.skipped_binary {
                out.status = InspectionStatus::Unsupported;
                out.failure_reason = Some(InspectionFailureReason::UnsupportedContentType);
            }
        }
        out
    }
}

/// Engine-neutral compilation request passed to a [`DetectionEngine`] strategy.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct CompiledEngineSpec {
    pub active_rule_ids: BTreeSet<u32>,
    pub hard_block_rule_ids: BTreeSet<u32>,
    pub engine_options: BTreeMap<String, String>,
}

/// Catalog entry provided by an underlying rule-based engine.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct EngineRuleMetadata {
    pub id: u32,
    pub category: String,
    pub message: String,
    pub paranoia: Option<u8>,
    pub essential: bool,
    pub balanced: bool,
    pub severity: String,
}

/// Catalog returned by a [`DetectionEngine`].
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct EngineRuleCatalog {
    pub engine_id: String,
    pub ruleset_version: String,
    pub rules: Vec<EngineRuleMetadata>,
}

/// Strategy factory interface implemented by every detection engine backend (Zentinel, native, ML, etc.).
pub trait DetectionEngine: Send + Sync {
    fn engine_id(&self) -> &'static str;
    fn capabilities(&self) -> EngineCapabilities;
    fn compile(
        &self,
        spec: &CompiledEngineSpec,
    ) -> Result<Arc<dyn CompiledDetector>, SecurityError>;
    fn catalog(&self) -> Result<Option<EngineRuleCatalog>, SecurityError> {
        Ok(None)
    }
}

/// Compiled, immutable, thread-safe strategy instance for inspecting normalized HTTP requests.
pub trait CompiledDetector: Send + Sync {
    fn engine_id(&self) -> &'static str;
    fn inspect(
        &self,
        request: &NormalizedRequest<'_>,
        phase: InspectionPhase,
        budget: &InspectionBudget,
    ) -> Result<EngineInspectionOutput, SecurityError>;
}

/// Registry holding available [`DetectionEngine`] strategy implementations.
#[derive(Default)]
pub struct EngineRegistry {
    engines: HashMap<&'static str, Arc<dyn DetectionEngine>>,
    default_engine_id: Option<&'static str>,
}

impl EngineRegistry {
    pub fn new() -> Self {
        Self::default()
    }

    /// Registers a detection engine strategy; the first registered engine becomes the default unless overridden.
    pub fn register(&mut self, engine: Arc<dyn DetectionEngine>) {
        let id = engine.engine_id();
        if self.default_engine_id.is_none() {
            self.default_engine_id = Some(id);
        }
        self.engines.insert(id, engine);
    }

    pub fn set_default(&mut self, engine_id: &'static str) -> Result<(), SecurityError> {
        if !self.engines.contains_key(engine_id) {
            return Err(SecurityError::InvalidConfig(format!(
                "engine '{engine_id}' is not registered"
            )));
        }
        self.default_engine_id = Some(engine_id);
        Ok(())
    }

    pub fn get(&self, engine_id: &str) -> Option<Arc<dyn DetectionEngine>> {
        self.engines.get(engine_id).cloned()
    }

    pub fn default_engine(&self) -> Result<Arc<dyn DetectionEngine>, SecurityError> {
        self.default_engine_id
            .and_then(|id| self.engines.get(id).cloned())
            .ok_or_else(|| {
                SecurityError::InvalidConfig("no default detection engine registered".into())
            })
    }

    pub fn registered_ids(&self) -> Vec<&'static str> {
        let mut ids: Vec<_> = self.engines.keys().copied().collect();
        ids.sort_unstable();
        ids
    }
}
