//! Error types returned by `openflare-security`.

use thiserror::Error;

/// Errors produced when compiling security topologies, policy snapshots, or running detection engines.
#[derive(Debug, Error)]
pub enum SecurityError {
    #[error("invalid security configuration: {0}")]
    InvalidConfig(String),

    #[error("unknown attack protection category: {0}")]
    UnknownCategory(String),

    #[error("unknown attack protection rule IDs: {0:?}")]
    UnknownRuleIds(Vec<u32>),

    #[error("duplicate rule ID {0}")]
    DuplicateRuleId(u32),

    #[error(
        "semantic group '{group}' is assigned to multiple families ('{first}' and '{second}')"
    )]
    ConflictingSemanticGroupFamily {
        group: String,
        first: String,
        second: String,
    },

    #[error("rule {rule_id} references unknown correlation family '{family}'")]
    UnknownFamily { rule_id: u32, family: String },

    #[error("rule {rule_id} references unapproved scope '{scope}'")]
    UnapprovedScope { rule_id: u32, scope: String },

    #[error("rule {rule_id} weight {weight} exceeds max allowed {max}")]
    WeightOutOfRange { rule_id: u32, weight: u64, max: u64 },

    #[error(
        "family '{family}' cap {cap} is below max active scoring rule weight {max_rule_weight}"
    )]
    FamilyCapBelowRuleWeight {
        family: String,
        cap: u64,
        max_rule_weight: u64,
    },

    #[error("raw block boundary must be > 0 in numeric-score mode")]
    ZeroBlockBoundary,

    #[error("protected pattern '{pattern_id}' is unreachable: {reason}")]
    UnreachableProtectedPattern { pattern_id: String, reason: String },

    #[error(
        "infeasible protection boundary: candidate {candidate} exceeds b_protect {b_protect} (interval [{min_boundary}, {b_protect}])"
    )]
    InfeasibleProtectionBoundary {
        candidate: u64,
        min_boundary: u64,
        b_protect: u64,
    },

    #[error("cannot enable enforce mode with unvalidated snapshot (calibration status: {0})")]
    EnforceRequiresValidatedSnapshot(String),

    #[error("invalid combination rule '{id}': {reason}")]
    InvalidCombination { id: String, reason: String },

    #[error("score integer overflow during evidence aggregation")]
    ScoreOverflow,

    #[error("detection engine '{engine}' failed: {message}")]
    Engine {
        engine: &'static str,
        message: String,
    },
}
