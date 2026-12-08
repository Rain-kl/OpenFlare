//! Offline statistical calibration, independent acceptance gates, paired replay,
//! sample-size planning, and correlation diagnostics (§8, §9).

pub mod math;
pub mod np;
pub mod planner;
pub mod replay;
pub mod tuner;

pub use np::{
    calibrate_np, empirical_tail_prob, CalibSampleScore, CalibrationBudget, EmpiricalTail,
    NpCalibrationResult, NpCalibrationStatus,
};
pub use planner::{
    acceptance_pass_probability, np_minimum_samples, plan_acceptance_sample_size,
    AcceptancePlanPoint,
};
pub use replay::{
    analyze_sparse_cooccurrence, evaluate_acceptance_gate, paired_replay, AcceptanceConfig,
    AcceptanceGateReport, AcceptanceGateStatus, AcceptanceSample, PairedConfusionCounts,
    PairedReplayReport, PairedSample, SampleLabel, SparsePairStat,
};
pub use tuner::{
    compare_ablation_models, recommend_beta_lr_weights, AblationConfig, AblationModelKind,
    AblationSample, BetaLrConfig, CategoryRecallReport, EvidenceCountRow, LrWeightRecommendation,
    ModelAblationReport,
};
