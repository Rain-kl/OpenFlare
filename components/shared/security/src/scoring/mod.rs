//! Statistically Constrained Evidence Fusion (SCEF v2.1) scoring core.

pub mod aggregator;
pub mod evidence;
pub mod policy;
pub mod presenter;
pub mod protection;
pub mod topology;

pub use aggregator::ScefAggregator;
pub use evidence::{
    ApprovedScopeId, Confidence, EvidenceInstance, EvidenceKey, RuleAction, RuleSource, RuleSpec,
    Severity, MAX_RULE_WEIGHT, SCOPE_REQUEST,
};
pub use policy::{
    score_candidate, AssessmentResult, CalibrationStatus, Decision, DecisionBranch, FailureAction,
    FailurePolicy, Mode, PolicyEvaluator, PolicySnapshot, PolicySnapshotSpec,
};
pub use presenter::{DisplayScale, ScorePresenter};
pub use protection::{
    CompiledProtection, PatternRelation, ProtectedPattern, ProtectionCompiler, RequiredGroup,
    RuleContributionReport,
};
pub use topology::{
    Aggregation, CombinationRelation, CombinationRuleSpec, CompiledTopology, FamilySpec,
    TopologyManifest,
};
