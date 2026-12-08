//! SCEF v2.1 evidence data contract separating severity, confidence, weight, and semantic keys (§5).

use serde::{Deserialize, Serialize};

/// Maximum allowed rule evidence weight in SCEF v2.1 units.
pub const MAX_RULE_WEIGHT: u64 = 100;

/// Canonical whole-request approved scope name.
pub const SCOPE_REQUEST: &str = "request";

/// Potential security impact of the vulnerability class (§5.1).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Severity {
    Critical,
    Error,
    Warning,
    Notice,
}

impl Severity {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Critical => "critical",
            Self::Error => "error",
            Self::Warning => "warning",
            Self::Notice => "notice",
        }
    }
}

/// Discriminative reliability of the detection evidence (§5.1).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Confidence {
    Background,
    Low,
    Medium,
    High,
    VeryHigh,
}

impl Confidence {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Background => "background",
            Self::Low => "low",
            Self::Medium => "medium",
            Self::High => "high",
            Self::VeryHigh => "very_high",
        }
    }
}

/// Rule participation mode in the SCEF evaluation pipeline (§5.3, §10.1).
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum RuleAction {
    #[default]
    Score,
    Monitor,
    HardBlock,
}

/// Provenance class for governance and authorization (§13.3).
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum RuleSource {
    #[default]
    Managed,
    ThirdParty,
    Custom,
}

/// Bounded compile-time scope identifier; client input must never allocate scopes (§5.3).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord)]
pub struct ApprovedScopeId(pub u16);

impl ApprovedScopeId {
    pub const REQUEST: Self = Self(0);
}

/// Stable deduplication key combining canonical semantic identity and approved scope (§5.3).
#[derive(Debug, Clone, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize)]
pub struct EvidenceKey {
    pub canonical_semantic_id: String,
    pub approved_scope_id: String,
}

/// Bounded instance record kept separately from the scoring key for relationship evaluation & audit (§5.3).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct EvidenceInstance {
    pub rule_id: u32,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub logical_field: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub view_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub position: Option<(usize, usize)>,
}

/// Declarative SCEF v2.1 rule metadata contract (§5.3).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RuleSpec {
    pub id: u32,
    pub revision: u32,
    pub category: String,
    pub message: String,
    pub paranoia: Option<u8>,
    pub essential: bool,
    pub balanced: bool,
    pub severity: Severity,
    pub confidence: Confidence,
    pub weight: u64,
    pub semantic_group: String,
    pub family: String,
    #[serde(default = "default_scope")]
    pub scope: String,
    #[serde(default)]
    pub action: RuleAction,
    #[serde(default)]
    pub source: RuleSource,
}

fn default_scope() -> String {
    SCOPE_REQUEST.to_owned()
}
