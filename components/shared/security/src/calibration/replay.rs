//! Dataset label contract, worst-case unknown-label acceptance gates, paired replay,
//! and sparse co-occurrence diagnostics (§9.1, §9.3, §9.4, §9.5).

use super::math::{clopper_pearson_lower, clopper_pearson_upper};
use crate::error::SecurityError;
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet, HashMap};

/// Offline verification label taxonomy (§9.1).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum SampleLabel {
    Benign,
    BenignTrigger,
    AttackAttempt,
    ExploitableAttack,
    Unknown,
}

impl SampleLabel {
    pub fn is_benign_class(self) -> bool {
        matches!(self, Self::Benign | Self::BenignTrigger)
    }

    pub fn is_attack_class(self) -> bool {
        matches!(self, Self::AttackAttempt | Self::ExploitableAttack)
    }
}

/// Candidate evaluation outcome for one labeled/unlabeled acceptance sample.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AcceptanceSample {
    pub label: SampleLabel,
    pub candidate_block: bool,
    pub critical_attack: bool,
    pub stratum: String,
}

/// Verification thresholds and significance allocations for independent acceptance (§9.3, §12.4).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct AcceptanceConfig {
    pub alpha_max_fpr: f64,
    pub gamma_fpr: f64,
    pub min_tpr: f64,
    pub gamma_tpr: f64,
    pub allow_critical_misses: usize,
}

impl AcceptanceConfig {
    pub fn validate(&self) -> Result<(), SecurityError> {
        if !(0.0 < self.alpha_max_fpr && self.alpha_max_fpr < 1.0) {
            return Err(SecurityError::InvalidConfig(
                "acceptance alpha_max_fpr must lie in (0, 1)".into(),
            ));
        }
        if !(0.0 < self.gamma_fpr && self.gamma_fpr < 1.0) {
            return Err(SecurityError::InvalidConfig(
                "acceptance gamma_fpr must lie in (0, 1)".into(),
            ));
        }
        if !(0.0..=1.0).contains(&self.min_tpr) {
            return Err(SecurityError::InvalidConfig(
                "acceptance min_tpr must lie in [0, 1]".into(),
            ));
        }
        if !(0.0 < self.gamma_tpr && self.gamma_tpr < 1.0) {
            return Err(SecurityError::InvalidConfig(
                "acceptance gamma_tpr must lie in (0, 1)".into(),
            ));
        }
        Ok(())
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum AcceptanceGateStatus {
    Passed,
    PendingLabelReview,
    FailedBudget,
    InsufficientData,
}

/// Full statistical report produced by [`evaluate_acceptance_gate`], blocking `Enforce` if `PendingLabelReview`.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct AcceptanceGateReport {
    pub status: AcceptanceGateStatus,
    pub known_benign: usize,
    pub false_positives: usize,
    pub unknown_blocked: usize,
    pub known_attacks: usize,
    pub true_positives: usize,
    pub unknown_passed: usize,
    pub critical_misses: usize,
    pub nominal_fpr: Option<f64>,
    pub worst_case_fpr: Option<f64>,
    pub worst_case_fpr_upper: Option<f64>,
    pub nominal_tpr: Option<f64>,
    pub worst_case_tpr: Option<f64>,
    pub worst_case_tpr_lower: Option<f64>,
    pub enforce_allowed: bool,
}

#[derive(Default)]
struct StratumCounts {
    known_benign: usize,
    false_positives: usize,
    unknown_blocked: usize,
    known_attacks: usize,
    true_positives: usize,
    unknown_passed: usize,
    critical_misses: usize,
}

struct StratumBounds {
    nominal_fpr: Option<f64>,
    nominal_fpr_upper: Option<f64>,
    worst_case_fpr: Option<f64>,
    worst_case_fpr_upper: Option<f64>,
    nominal_tpr: Option<f64>,
    nominal_tpr_lower: Option<f64>,
    worst_case_tpr: Option<f64>,
    worst_case_tpr_lower: Option<f64>,
}

impl StratumCounts {
    fn record(&mut self, sample: &AcceptanceSample) {
        match sample.label {
            SampleLabel::Benign | SampleLabel::BenignTrigger => {
                self.known_benign += 1;
                if sample.candidate_block {
                    self.false_positives += 1;
                }
            }
            SampleLabel::AttackAttempt | SampleLabel::ExploitableAttack => {
                self.known_attacks += 1;
                if sample.candidate_block {
                    self.true_positives += 1;
                } else if sample.critical_attack {
                    self.critical_misses += 1;
                }
            }
            SampleLabel::Unknown => {
                if sample.candidate_block {
                    self.unknown_blocked += 1;
                } else {
                    self.unknown_passed += 1;
                }
            }
        }
    }

    fn bounds(&self, config: &AcceptanceConfig) -> StratumBounds {
        let nominal_fpr =
            (self.known_benign > 0).then(|| (self.false_positives as f64) / (self.known_benign as f64));
        let nominal_fpr_upper = (self.known_benign > 0)
            .then(|| clopper_pearson_upper(self.false_positives, self.known_benign, config.gamma_fpr));

        let worst_benign_denom = self.known_benign + self.unknown_blocked;
        let worst_case_fpr = (worst_benign_denom > 0).then(|| {
            ((self.false_positives + self.unknown_blocked) as f64) / (worst_benign_denom as f64)
        });
        let worst_case_fpr_upper = (worst_benign_denom > 0).then(|| {
            clopper_pearson_upper(
                self.false_positives + self.unknown_blocked,
                worst_benign_denom,
                config.gamma_fpr,
            )
        });

        let nominal_tpr =
            (self.known_attacks > 0).then(|| (self.true_positives as f64) / (self.known_attacks as f64));
        let nominal_tpr_lower = (self.known_attacks > 0)
            .then(|| clopper_pearson_lower(self.true_positives, self.known_attacks, config.gamma_tpr));

        let worst_attack_denom = self.known_attacks + self.unknown_passed;
        let worst_case_tpr = (worst_attack_denom > 0)
            .then(|| (self.true_positives as f64) / (worst_attack_denom as f64));
        let worst_case_tpr_lower = (worst_attack_denom > 0)
            .then(|| clopper_pearson_lower(self.true_positives, worst_attack_denom, config.gamma_tpr));

        StratumBounds {
            nominal_fpr,
            nominal_fpr_upper,
            worst_case_fpr,
            worst_case_fpr_upper,
            nominal_tpr,
            nominal_tpr_lower,
            worst_case_tpr,
            worst_case_tpr_lower,
        }
    }

    fn status(&self, config: &AcceptanceConfig) -> AcceptanceGateStatus {
        if self.known_benign == 0 || self.known_attacks == 0 {
            return AcceptanceGateStatus::InsufficientData;
        }
        let bounds = self.bounds(config);
        let nom_ok = bounds.nominal_fpr_upper.unwrap() <= config.alpha_max_fpr
            && bounds.nominal_tpr_lower.unwrap() >= config.min_tpr
            && self.critical_misses <= config.allow_critical_misses;
        let worst_ok = bounds.worst_case_fpr_upper.unwrap() <= config.alpha_max_fpr
            && bounds.worst_case_tpr_lower.unwrap() >= config.min_tpr
            && self.critical_misses <= config.allow_critical_misses;
        if !nom_ok {
            AcceptanceGateStatus::FailedBudget
        } else if !worst_ok {
            AcceptanceGateStatus::PendingLabelReview
        } else {
            AcceptanceGateStatus::Passed
        }
    }
}

/// Computes worst-case `unknown` bounds ($CP_U(FP+u_B, n_N+u_B; \gamma_N)$ and
/// $CP_L(TP, n_A+u_P; \gamma_A)$) per §9.3, checking per-stratum budgets when named strata exist (§12.4).
pub fn evaluate_acceptance_gate(
    samples: &[AcceptanceSample],
    config: &AcceptanceConfig,
) -> Result<AcceptanceGateReport, SecurityError> {
    config.validate()?;

    let mut global = StratumCounts::default();
    let mut by_stratum: BTreeMap<&str, StratumCounts> = BTreeMap::new();
    for sample in samples {
        global.record(sample);
        if !sample.stratum.trim().is_empty() {
            by_stratum
                .entry(sample.stratum.as_str())
                .or_default()
                .record(sample);
        }
    }

    let bounds = global.bounds(config);

    let mut status = global.status(config);
    if status != AcceptanceGateStatus::InsufficientData && by_stratum.len() > 1 {
        for stratum in by_stratum.values() {
            let stratum_status = stratum.status(config);
            if stratum_status == AcceptanceGateStatus::FailedBudget
                || stratum_status == AcceptanceGateStatus::InsufficientData
            {
                status = AcceptanceGateStatus::FailedBudget;
                break;
            }
            if stratum_status == AcceptanceGateStatus::PendingLabelReview
                && status == AcceptanceGateStatus::Passed
            {
                status = AcceptanceGateStatus::PendingLabelReview;
            }
        }
    }

    Ok(AcceptanceGateReport {
        status,
        known_benign: global.known_benign,
        false_positives: global.false_positives,
        unknown_blocked: global.unknown_blocked,
        known_attacks: global.known_attacks,
        true_positives: global.true_positives,
        unknown_passed: global.unknown_passed,
        critical_misses: global.critical_misses,
        nominal_fpr: bounds.nominal_fpr,
        worst_case_fpr: bounds.worst_case_fpr,
        worst_case_fpr_upper: bounds.worst_case_fpr_upper,
        nominal_tpr: bounds.nominal_tpr,
        worst_case_tpr: bounds.worst_case_tpr,
        worst_case_tpr_lower: bounds.worst_case_tpr_lower,
        enforce_allowed: status == AcceptanceGateStatus::Passed,
    })
}

/// Paired old vs. new decision on one shared sample (§9.4).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct PairedSample {
    pub label: SampleLabel,
    pub old_block: bool,
    pub new_block: bool,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct PairedConfusionCounts {
    pub keep_pass: usize,
    pub pass_to_block: usize,
    pub block_to_pass: usize,
    pub keep_block: usize,
}

impl PairedConfusionCounts {
    pub fn total(&self) -> usize {
        self.keep_pass + self.pass_to_block + self.block_to_pass + self.keep_block
    }
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct PairedReplayReport {
    pub benign: PairedConfusionCounts,
    pub attack: PairedConfusionCounts,
    pub unknown_changed: usize,
    pub old_fpr: Option<f64>,
    pub new_fpr: Option<f64>,
    pub delta_fpr: Option<f64>,
    pub old_tpr: Option<f64>,
    pub new_tpr: Option<f64>,
    pub delta_tpr: Option<f64>,
}

/// Computes exact 4-quadrant swaps and $\Delta FPR$ / $\Delta TPR$ between two rule revisions (§9.4).
pub fn paired_replay(pairs: &[PairedSample]) -> PairedReplayReport {
    let mut benign = PairedConfusionCounts::default();
    let mut attack = PairedConfusionCounts::default();
    let mut unknown_changed = 0_usize;

    for pair in pairs {
        if pair.label.is_benign_class() {
            match (pair.old_block, pair.new_block) {
                (false, false) => benign.keep_pass += 1,
                (false, true) => benign.pass_to_block += 1,
                (true, false) => benign.block_to_pass += 1,
                (true, true) => benign.keep_block += 1,
            }
        } else if pair.label.is_attack_class() {
            match (pair.old_block, pair.new_block) {
                (false, false) => attack.keep_pass += 1,
                (false, true) => attack.pass_to_block += 1,
                (true, false) => attack.block_to_pass += 1,
                (true, true) => attack.keep_block += 1,
            }
        } else if pair.old_block != pair.new_block {
            unknown_changed += 1;
        }
    }

    let n_b = benign.total();
    let old_fpr = (n_b > 0).then(|| ((benign.block_to_pass + benign.keep_block) as f64) / (n_b as f64));
    let new_fpr = (n_b > 0).then(|| ((benign.pass_to_block + benign.keep_block) as f64) / (n_b as f64));
    let delta_fpr = old_fpr.zip(new_fpr).map(|(old, new)| new - old);

    let n_a = attack.total();
    let old_tpr = (n_a > 0).then(|| ((attack.block_to_pass + attack.keep_block) as f64) / (n_a as f64));
    let new_tpr = (n_a > 0).then(|| ((attack.pass_to_block + attack.keep_block) as f64) / (n_a as f64));
    let delta_tpr = old_tpr.zip(new_tpr).map(|(old, new)| new - old);

    PairedReplayReport {
        benign,
        attack,
        unknown_changed,
        old_fpr,
        new_fpr,
        delta_fpr,
        old_tpr,
        new_tpr,
        delta_tpr,
    }
}

/// Sparse pair co-occurrence statistic summarizing joint FP/TP & marginal detection lift (§9.5).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct SparsePairStat {
    pub group_a: String,
    pub group_b: String,
    pub joint_benign_hits: usize,
    pub joint_attack_hits: usize,
    pub marginal_attack_gain_b_given_a: f64,
    pub marginal_benign_fp_b_given_a: f64,
}

/// Analyzes sparse co-occurring semantic groups without $O(N^2)$ dense blowup (§9.5).
pub fn analyze_sparse_cooccurrence(
    observations: &[(SampleLabel, Vec<String>)],
    max_pairs: usize,
) -> Vec<SparsePairStat> {
    let mut total_benign = 0_usize;
    let mut total_attack = 0_usize;
    let mut single_benign: HashMap<String, usize> = HashMap::new();
    let mut single_attack: HashMap<String, usize> = HashMap::new();
    let mut pair_counts: HashMap<(String, String), (usize, usize)> = HashMap::new();

    for (label, groups) in observations {
        if !label.is_benign_class() && !label.is_attack_class() {
            continue;
        }
        let is_attack = label.is_attack_class();
        if is_attack {
            total_attack += 1;
        } else {
            total_benign += 1;
        }
        let unique: BTreeSet<&str> = groups.iter().map(String::as_str).collect();
        let keys: Vec<&str> = unique.into_iter().collect();
        for &g in &keys {
            if is_attack {
                *single_attack.entry(g.to_owned()).or_default() += 1;
            } else {
                *single_benign.entry(g.to_owned()).or_default() += 1;
            }
        }
        for i in 0..keys.len() {
            for j in (i + 1)..keys.len() {
                let pair = (keys[i].to_owned(), keys[j].to_owned());
                let entry = pair_counts.entry(pair).or_default();
                if is_attack {
                    entry.1 += 1;
                } else {
                    entry.0 += 1;
                }
            }
        }
    }

    let benign_denom = total_benign.max(1) as f64;
    let attack_denom = total_attack.max(1) as f64;
    let mut results: Vec<SparsePairStat> = pair_counts
        .into_iter()
        .map(|((group_a, group_b), (joint_benign, joint_attack))| {
            let b_attack = single_attack.get(&group_b).copied().unwrap_or(0);
            let b_benign = single_benign.get(&group_b).copied().unwrap_or(0);
            // Only-B hits (hits where B caught an attack missed by A, or caused FP missed by A).
            let marginal_attack = b_attack.saturating_sub(joint_attack) as f64 / attack_denom;
            let marginal_fp = b_benign.saturating_sub(joint_benign) as f64 / benign_denom;
            SparsePairStat {
                group_a,
                group_b,
                joint_benign_hits: joint_benign,
                joint_attack_hits: joint_attack,
                marginal_attack_gain_b_given_a: marginal_attack,
                marginal_benign_fp_b_given_a: marginal_fp,
            }
        })
        .collect();

    results.sort_unstable_by(|a, b| {
        b.joint_attack_hits
            .cmp(&a.joint_attack_hits)
            .then_with(|| b.joint_benign_hits.cmp(&a.joint_benign_hits))
            .then_with(|| a.group_a.cmp(&b.group_a))
            .then_with(|| a.group_b.cmp(&b.group_b))
    });
    results.truncate(max_pairs);
    results
}
