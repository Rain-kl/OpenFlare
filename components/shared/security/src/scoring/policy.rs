//! Five-branch SCEF v2.1 policy snapshot and decision evaluator (§10.1, §10.2, §11.1, §11.5).

use super::aggregator::ScefAggregator;
use super::evidence::RuleAction;
use super::presenter::{DisplayScale, ScorePresenter};
use super::protection::{CompiledProtection, ProtectedPattern, ProtectionCompiler};
use super::topology::CompiledTopology;
use crate::audit::SecurityAudit;
use crate::engine::{EngineInspectionOutput, InspectionFailureReason, InspectionStatus};
use crate::error::SecurityError;
use crate::request::InspectionCapability;
use serde::{Deserialize, Serialize};
use std::sync::Arc;

/// Operational enforcement mode (§11.1).
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Mode {
    #[default]
    Monitor,
    Enforce,
}

impl Mode {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Monitor => "monitor",
            Self::Enforce => "enforce",
        }
    }
}

/// Calibration provenance status separating uncalibrated presets from NP-validated snapshots (§8.5, §11.5).
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum CalibrationStatus {
    #[default]
    Uncalibrated,
    UncalibratedPreset,
    UncalibratedLocal,
    ValidatedGlobal,
    ValidatedLocal,
}

impl CalibrationStatus {
    pub fn is_validated(self) -> bool {
        matches!(self, Self::ValidatedGlobal | Self::ValidatedLocal)
    }

    pub fn as_str(self) -> &'static str {
        match self {
            Self::Uncalibrated => "uncalibrated",
            Self::UncalibratedPreset => "uncalibrated_preset",
            Self::UncalibratedLocal => "uncalibrated_local",
            Self::ValidatedGlobal => "validated_global",
            Self::ValidatedLocal => "validated_local",
        }
    }
}

/// Candidate or final action decided for a single HTTP request (§11.1).
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Decision {
    #[default]
    Pass,
    Block,
}

impl Decision {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Pass => "pass",
            Self::Block => "block",
        }
    }
}

/// Explicit security branch responsible for the request's candidate decision (§10.1, §11.5).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum DecisionBranch {
    Protocol,
    HardBlock,
    FailurePolicy,
    Scoring,
    DefaultPass,
}

impl DecisionBranch {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Protocol => "protocol",
            Self::HardBlock => "hard_block",
            Self::FailurePolicy => "failure_policy",
            Self::Scoring => "scoring",
            Self::DefaultPass => "default_pass",
        }
    }
}

/// Action taken when inspection fails, times out, is partial, or encounters unsupported content (§10.2).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum FailureAction {
    /// Reject request immediately (contributes to independent direct-rejection budget `D`).
    FailClosed,
    /// Evaluate collected partial evidence against scoring boundary; allow if below boundary (still records incomplete status).
    EvaluatePartialThenAllow,
    /// Allow request without trusting score (`score_complete = false`).
    FailOpen,
}

/// Explicit per-status failure handling policy (§10.2).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
pub struct FailurePolicy {
    pub partial: FailureAction,
    pub unsupported: FailureAction,
    pub timeout: FailureAction,
    pub failed: FailureAction,
}

impl FailurePolicy {
    /// Conservative fail-closed defaults for strict / high-risk routes.
    pub fn fail_closed() -> Self {
        Self {
            partial: FailureAction::FailClosed,
            unsupported: FailureAction::FailClosed,
            timeout: FailureAction::FailClosed,
            failed: FailureAction::FailClosed,
        }
    }

    /// Bounded degradation allowing partial inspection to still block known attacks while preserving availability.
    pub fn bounded_partial_degradation() -> Self {
        Self {
            partial: FailureAction::EvaluatePartialThenAllow,
            unsupported: FailureAction::EvaluatePartialThenAllow,
            timeout: FailureAction::FailOpen,
            failed: FailureAction::FailOpen,
        }
    }
}

impl Default for FailurePolicy {
    fn default() -> Self {
        Self::bounded_partial_degradation()
    }
}

/// Parameters constructing a validated [`PolicySnapshot`].
#[derive(Debug, Clone)]
pub struct PolicySnapshotSpec {
    pub snapshot_id: String,
    pub policy_id: String,
    pub protection_contract_version: String,
    pub mode: Mode,
    pub calibration_status: CalibrationStatus,
    pub require_validated_snapshot_for_enforce: bool,
    pub raw_block_boundary: Option<u64>,
    pub min_np_boundary: Option<u64>,
    pub display_scale: DisplayScale,
    pub failure_policy: FailurePolicy,
    pub inspection_capability: InspectionCapability,
    pub max_instances_per_group: usize,
    pub topology: Arc<CompiledTopology>,
    pub protected_patterns: Vec<ProtectedPattern>,
}

/// Immutable, compile-verified policy snapshot used on the online request path (§11.1, §13.1).
#[derive(Debug, Clone)]
pub struct PolicySnapshot {
    pub snapshot_id: String,
    pub policy_id: String,
    pub protection_contract_version: String,
    pub mode: Mode,
    pub calibration_status: CalibrationStatus,
    pub raw_block_boundary: Option<u64>,
    pub display_scale: DisplayScale,
    pub failure_policy: FailurePolicy,
    pub inspection_capability: InspectionCapability,
    pub max_instances_per_group: usize,
    pub topology: Arc<CompiledTopology>,
    pub protection: CompiledProtection,
}

impl PolicySnapshot {
    /// Validates boundary, calibration enforce gate, display scale, and protected patterns before activation.
    pub fn compile(spec: PolicySnapshotSpec) -> Result<Self, SecurityError> {
        if spec.mode == Mode::Enforce
            && spec.require_validated_snapshot_for_enforce
            && !spec.calibration_status.is_validated()
        {
            return Err(SecurityError::EnforceRequiresValidatedSnapshot(
                spec.calibration_status.as_str().to_owned(),
            ));
        }
        if spec.raw_block_boundary == Some(0) {
            return Err(SecurityError::ZeroBlockBoundary);
        }
        for pattern in &spec.protected_patterns {
            if !pattern.policy_id.trim().is_empty()
                && pattern.policy_id != "default"
                && pattern.policy_id != spec.policy_id
            {
                return Err(SecurityError::UnreachableProtectedPattern {
                    pattern_id: pattern.id.clone(),
                    reason: format!(
                        "pattern policy_id '{}' does not match snapshot policy_id '{}'",
                        pattern.policy_id, spec.policy_id
                    ),
                });
            }
        }
        let _ = spec.display_scale.resolve_h()?;
        let protection = ProtectionCompiler::compile_and_verify(
            &spec.topology,
            &spec.protected_patterns,
            spec.raw_block_boundary,
            spec.min_np_boundary,
        )?;
        Ok(Self {
            snapshot_id: spec.snapshot_id,
            policy_id: spec.policy_id,
            protection_contract_version: spec.protection_contract_version,
            mode: spec.mode,
            calibration_status: spec.calibration_status,
            raw_block_boundary: spec.raw_block_boundary,
            display_scale: spec.display_scale,
            failure_policy: spec.failure_policy,
            inspection_capability: spec.inspection_capability,
            max_instances_per_group: spec.max_instances_per_group.max(1),
            topology: spec.topology,
            protection,
        })
    }
}

/// Complete single-request policy decision and structured audit output.
#[derive(Debug, Clone)]
pub struct AssessmentResult {
    pub candidate_decision: Decision,
    pub actual_action: Decision,
    pub decision_branch: DecisionBranch,
    pub raw_units: u64,
    pub combination_boost: u64,
    pub raw_block_boundary: u64,
    pub display_score: Option<f64>,
    pub score_complete: bool,
    pub audit: SecurityAudit,
}

/// Integer scoring predicate (§11.1): caller must guard `b > 0` at snapshot compile time.
#[inline]
pub fn score_candidate(u: u64, b: u64) -> Decision {
    if u >= b {
        Decision::Block
    } else {
        Decision::Pass
    }
}

/// Deterministic five-branch SCEF v2.1 policy evaluator (§10.1, §10.2).
pub struct PolicyEvaluator;

impl PolicyEvaluator {
    pub fn evaluate(
        snapshot: &PolicySnapshot,
        output: &EngineInspectionOutput,
        protocol_violation: Option<&str>,
    ) -> Result<AssessmentResult, SecurityError> {
        let fast_clean = output.findings.is_empty() && output.hard_block_rule_ids.is_empty();
        let aggregator = if fast_clean {
            None
        } else {
            let mut agg = ScefAggregator::new(&snapshot.topology, snapshot.max_instances_per_group);
            for finding in &output.findings {
                agg.record_finding_deferred(finding)?;
            }
            agg.finalize()?;
            Some(agg)
        };

        let mut status = output.status;
        let mut failure_reason = output.failure_reason;
        if snapshot.topology.combinations_enabled
            && aggregator
                .as_ref()
                .is_some_and(ScefAggregator::instances_truncated)
            && status == InspectionStatus::Complete
        {
            status = InspectionStatus::Partial;
            failure_reason.get_or_insert(InspectionFailureReason::TruncatedInstances);
        }

        let topology_hard_block = output.findings.iter().any(|finding| {
            snapshot
                .topology
                .rule(finding.rule_id)
                .is_some_and(|rule| rule.action == RuleAction::HardBlock)
        });
        let engine_hard_block = output.hard_block_rule_ids.iter().any(|rule_id| {
            snapshot
                .topology
                .rule(*rule_id)
                .is_none_or(|rule| rule.action != RuleAction::Monitor)
        });

        let (raw_units, combination_boost) = match aggregator.as_ref() {
            Some(agg) => (agg.raw_units()?, agg.combination_boost()),
            None => (0, 0),
        };
        let boundary = snapshot.raw_block_boundary.unwrap_or(0);
        let mut score_complete = matches!(
            status,
            InspectionStatus::Complete | InspectionStatus::EarlyBlocked
        ) && protocol_violation.is_none();

        let (candidate_decision, decision_branch, mut decision_reason) = if let Some(reason) =
            protocol_violation
        {
            score_complete = false;
            (
                Decision::Block,
                DecisionBranch::Protocol,
                format!("protocol_violation:{reason}"),
            )
        } else if topology_hard_block || engine_hard_block {
            (
                Decision::Block,
                DecisionBranch::HardBlock,
                "hard_block_rule".to_owned(),
            )
        } else {
            let failure_action = match status {
                InspectionStatus::Complete | InspectionStatus::EarlyBlocked => None,
                InspectionStatus::Partial => Some(snapshot.failure_policy.partial),
                InspectionStatus::Unsupported => Some(snapshot.failure_policy.unsupported),
                InspectionStatus::Timeout => Some(snapshot.failure_policy.timeout),
                InspectionStatus::Failed => Some(snapshot.failure_policy.failed),
            };
            match failure_action {
                Some(FailureAction::FailClosed) => (
                    Decision::Block,
                    DecisionBranch::FailurePolicy,
                    failure_reason_label("fail_closed", status, failure_reason),
                ),
                Some(FailureAction::FailOpen) => (
                    Decision::Pass,
                    DecisionBranch::FailurePolicy,
                    failure_reason_label("fail_open", status, failure_reason),
                ),
                Some(FailureAction::EvaluatePartialThenAllow) => {
                    if let Some(b) = snapshot.raw_block_boundary {
                        if score_candidate(raw_units, b) == Decision::Block {
                            (
                                Decision::Block,
                                DecisionBranch::Scoring,
                                "score_threshold_exceeded".to_owned(),
                            )
                        } else {
                            (
                                Decision::Pass,
                                DecisionBranch::FailurePolicy,
                                failure_reason_label(
                                    "incomplete_below_boundary",
                                    status,
                                    failure_reason,
                                ),
                            )
                        }
                    } else {
                        (
                            Decision::Pass,
                            DecisionBranch::FailurePolicy,
                            failure_reason_label("incomplete_monitor_only", status, failure_reason),
                        )
                    }
                }
                None => match snapshot.raw_block_boundary {
                    Some(b) if score_candidate(raw_units, b) == Decision::Block => (
                        Decision::Block,
                        DecisionBranch::Scoring,
                        "score_threshold_exceeded".to_owned(),
                    ),
                    _ => (
                        Decision::Pass,
                        DecisionBranch::DefaultPass,
                        "within_budget".to_owned(),
                    ),
                },
            }
        };

        let actual_action = match snapshot.mode {
            Mode::Enforce => candidate_decision,
            Mode::Monitor => {
                decision_reason = "monitor_mode".to_owned();
                Decision::Pass
            }
        };

        let display_score =
            ScorePresenter::present(&snapshot.display_scale, raw_units, score_complete);
        let (protected_patterns_matched, family_contributions, group_count, max_evidence_weight) =
            match aggregator.as_ref() {
                Some(agg) => (
                    if score_complete {
                        snapshot
                            .protection
                            .matched_patterns(&snapshot.topology, agg)
                    } else {
                        Vec::new()
                    },
                    agg.family_contributions(),
                    agg.group_count(),
                    agg.max_evidence_weight(),
                ),
                None => (Vec::new(), Vec::new(), 0, 0),
            };

        let audit = SecurityAudit {
            snapshot_id: snapshot.snapshot_id.clone(),
            policy_id: snapshot.policy_id.clone(),
            scale_id: snapshot.display_scale.scale_id().to_owned(),
            inspection_status: status.as_str().to_owned(),
            calibration_status: snapshot.calibration_status.as_str().to_owned(),
            raw_units,
            raw_block_boundary: boundary,
            protection_contract_version: snapshot.protection_contract_version.clone(),
            protected_patterns_matched,
            inspection_capability: snapshot.inspection_capability.as_str().to_owned(),
            inspection_failure_reason: failure_reason.map(|r| r.as_str().to_owned()),
            decision_branch: decision_branch.as_str().to_owned(),
            display_score,
            max_evidence_weight,
            group_count,
            family_contributions,
            candidate_decision: candidate_decision.as_str().to_owned(),
            actual_action: actual_action.as_str().to_owned(),
            decision_reason,
            score_complete,
        };

        Ok(AssessmentResult {
            candidate_decision,
            actual_action,
            decision_branch,
            raw_units,
            combination_boost,
            raw_block_boundary: boundary,
            display_score,
            score_complete,
            audit,
        })
    }

    /// Verifies §10.4 early-block equivalence preconditions before short-circuiting.
    pub fn can_early_block(
        snapshot: &PolicySnapshot,
        current_raw_units: u64,
        has_pending_overrides_or_exceptions: bool,
    ) -> bool {
        if snapshot.mode != Mode::Enforce || has_pending_overrides_or_exceptions {
            return false;
        }
        let Some(boundary) = snapshot.raw_block_boundary else {
            return false;
        };
        if score_candidate(current_raw_units, boundary) != Decision::Block {
            return false;
        }
        // Only short-circuit when failure policies on remaining steps could never soften a Block into Pass.
        !matches!(snapshot.failure_policy.failed, FailureAction::FailOpen)
            && !matches!(snapshot.failure_policy.timeout, FailureAction::FailOpen)
    }
}

fn failure_reason_label(
    prefix: &str,
    status: InspectionStatus,
    reason: Option<InspectionFailureReason>,
) -> String {
    match reason {
        Some(r) => format!("{prefix}:{}:{}", status.as_str(), r.as_str()),
        None => format!("{prefix}:{}", status.as_str()),
    }
}
