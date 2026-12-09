//! Offline Beta-smoothed likelihood-ratio weight recommender and controlled
//! multi-model ablation comparator (§5.2, §12.2).

use super::math::{clopper_pearson_lower, clopper_pearson_upper};
use super::np::{calibrate_np, CalibSampleScore, CalibrationBudget, NpCalibrationStatus};
use crate::engine::RawFinding;
use crate::error::SecurityError;
use crate::scoring::{
    score_candidate, CompiledTopology, Decision, RuleAction, ScefAggregator, TopologyManifest,
    MAX_RULE_WEIGHT,
};
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, HashMap};

/// Hyperparameters for offline Beta-smoothed likelihood-ratio candidate weighting (§5.2).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct BetaLrConfig {
    pub alpha_prior_attack: f64,
    pub beta_prior_attack: f64,
    pub alpha_prior_benign: f64,
    pub beta_prior_benign: f64,
    /// Positive multiplier mapping `ln LR` -> candidate integer weight (`w = clip(round(c * max(0, ln LR)), 0, max_weight)`).
    pub scale_c: f64,
    pub max_weight: u64,
    /// Confidence level for Clopper-Pearson rate intervals (e.g. `0.95`).
    pub confidence_gamma: f64,
    /// Emits `low_sample_warning` when either class sample total falls below this floor.
    pub min_samples_warning: usize,
}

impl Default for BetaLrConfig {
    fn default() -> Self {
        Self {
            alpha_prior_attack: 0.5,
            beta_prior_attack: 0.5,
            alpha_prior_benign: 0.5,
            beta_prior_benign: 0.5,
            scale_c: 10.0,
            max_weight: MAX_RULE_WEIGHT,
            confidence_gamma: 0.95,
            min_samples_warning: 30,
        }
    }
}

impl BetaLrConfig {
    pub fn validate(&self) -> Result<(), SecurityError> {
        if self.alpha_prior_attack <= 0.0
            || self.beta_prior_attack <= 0.0
            || self.alpha_prior_benign <= 0.0
            || self.beta_prior_benign <= 0.0
            || !self.alpha_prior_attack.is_finite()
            || !self.beta_prior_attack.is_finite()
            || !self.alpha_prior_benign.is_finite()
            || !self.beta_prior_benign.is_finite()
        {
            return Err(SecurityError::InvalidConfig(
                "Beta priors (a, b) must be strictly positive finite numbers".into(),
            ));
        }
        if !self.scale_c.is_finite() || self.scale_c <= 0.0 {
            return Err(SecurityError::InvalidConfig(
                "Beta LR scale_c must be > 0".into(),
            ));
        }
        if self.max_weight > MAX_RULE_WEIGHT {
            return Err(SecurityError::InvalidConfig(format!(
                "max_weight {} exceeds MAX_RULE_WEIGHT ({MAX_RULE_WEIGHT})",
                self.max_weight
            )));
        }
        if !(0.0 < self.confidence_gamma && self.confidence_gamma < 1.0) {
            return Err(SecurityError::InvalidConfig(
                "confidence_gamma must lie in (0, 1)".into(),
            ));
        }
        Ok(())
    }
}

/// Aggregated hit counts for a semantic group or rule across labeled benign vs attack splits (§5.2).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct EvidenceCountRow {
    pub key: String,
    pub attack_hits: usize,
    pub attack_total: usize,
    pub benign_hits: usize,
    pub benign_total: usize,
}

/// Recommended integer weight and uncertainty report for one evidence key (§5.2).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct LrWeightRecommendation {
    pub key: String,
    pub attack_hits: usize,
    pub attack_total: usize,
    pub benign_hits: usize,
    pub benign_total: usize,
    pub p_attack_smoothed: f64,
    pub p_benign_smoothed: f64,
    pub p_attack_ci: (f64, f64),
    pub p_benign_ci: (f64, f64),
    pub likelihood_ratio: f64,
    pub ln_lr: f64,
    pub recommended_weight: u64,
    pub low_sample_warning: bool,
}

/// Computes Beta-smoothed `P(E|A)`, `P(E|N)`, `LR(E)`, `ln LR(E)`, Clopper-Pearson intervals,
/// and clipped integer candidate weights `w = clip(round(c * max(0, ln LR)), 0, W_max)` (§5.2).
pub fn recommend_beta_lr_weights(
    rows: &[EvidenceCountRow],
    config: &BetaLrConfig,
) -> Result<Vec<LrWeightRecommendation>, SecurityError> {
    config.validate()?;
    let one_sided_tail = 1.0 - config.confidence_gamma;
    let two_sided_tail = one_sided_tail * 0.5;
    let mut out = Vec::with_capacity(rows.len());
    for row in rows {
        if row.key.trim().is_empty() {
            return Err(SecurityError::InvalidConfig(
                "evidence key must not be empty".into(),
            ));
        }
        if row.attack_hits > row.attack_total || row.benign_hits > row.benign_total {
            return Err(SecurityError::InvalidConfig(format!(
                "hit count exceeds sample total for '{}'",
                row.key
            )));
        }
        let p_attack_smoothed = (row.attack_hits as f64 + config.alpha_prior_attack)
            / (row.attack_total as f64 + config.alpha_prior_attack + config.beta_prior_attack);
        let p_benign_smoothed = (row.benign_hits as f64 + config.alpha_prior_benign)
            / (row.benign_total as f64 + config.alpha_prior_benign + config.beta_prior_benign);
        let likelihood_ratio = p_attack_smoothed / p_benign_smoothed;
        let ln_lr = likelihood_ratio.ln();
        let raw = (config.scale_c * ln_lr.max(0.0)).round();
        let recommended_weight = if raw.is_finite() && raw >= 0.0 {
            (raw as u64).min(config.max_weight)
        } else {
            config.max_weight
        };

        let p_attack_ci = if row.attack_total == 0 {
            (0.0, 1.0)
        } else {
            (
                clopper_pearson_lower(row.attack_hits, row.attack_total, two_sided_tail),
                clopper_pearson_upper(row.attack_hits, row.attack_total, two_sided_tail),
            )
        };
        let p_benign_ci = if row.benign_total == 0 {
            (0.0, 1.0)
        } else {
            (
                clopper_pearson_lower(row.benign_hits, row.benign_total, two_sided_tail),
                clopper_pearson_upper(row.benign_hits, row.benign_total, two_sided_tail),
            )
        };
        let low_sample_warning = row.attack_total < config.min_samples_warning
            || row.benign_total < config.min_samples_warning
            || row.benign_hits == 0;

        out.push(LrWeightRecommendation {
            key: row.key.clone(),
            attack_hits: row.attack_hits,
            attack_total: row.attack_total,
            benign_hits: row.benign_hits,
            benign_total: row.benign_total,
            p_attack_smoothed,
            p_benign_smoothed,
            p_attack_ci,
            p_benign_ci,
            likelihood_ratio,
            ln_lr,
            recommended_weight,
            low_sample_warning,
        });
    }
    Ok(out)
}

/// Baseline and candidate scoring variants compared at a shared NP FPR budget (§12.2).
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum AblationModelKind {
    /// Naive additive rule sum without semantic-group `MAX`, family caps, or weak budget.
    RawRuleSum,
    /// L1 semantic-group `MAX` deduplication summed without family caps or weak budget.
    GroupMaxOnly,
    /// Deduplicated group weights ranked descending and decayed by `top_k` / `decay_factor`.
    TopKDecay,
    /// Full v2.1 SCEF L1+L2+L3 (with `B = 0`, P0/P1 baseline).
    ScefBase,
    /// Full v2.1 SCEF including L4 combinations (when enabled on the candidate manifest).
    ScefCombined,
}

impl AblationModelKind {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::RawRuleSum => "raw_rule_sum",
            Self::GroupMaxOnly => "group_max_only",
            Self::TopKDecay => "top_k_decay",
            Self::ScefBase => "scef_base",
            Self::ScefCombined => "scef_combined",
        }
    }
}

/// One labeled replay sample represented directly by raw findings under a common detector (§12.2).
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct AblationSample {
    pub is_attack: bool,
    pub direct_rejected: bool,
    pub critical_attack: bool,
    pub category: String,
    pub findings: Vec<RawFinding>,
}

/// Configuration for controlled ablation comparisons at a shared NP FPR budget (§12.2).
#[derive(Debug, Clone, PartialEq)]
pub struct AblationConfig {
    pub calibration_budget: CalibrationBudget,
    pub eval_confidence_gamma: f64,
    pub top_k: usize,
    pub decay_factor: f64,
}

impl Default for AblationConfig {
    fn default() -> Self {
        Self {
            calibration_budget: CalibrationBudget {
                alpha_total: 0.005,
                alpha_direct: 0.001,
                alpha_scoring: 0.004,
                delta_total: 0.05,
                delta_direct: 0.01,
                delta_scoring: 0.04,
            },
            eval_confidence_gamma: 0.95,
            top_k: 3,
            decay_factor: 0.5,
        }
    }
}

/// Per-attack-category recall summary with Clopper-Pearson confidence bounds (§12.2).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct CategoryRecallReport {
    pub hits: usize,
    pub total: usize,
    pub tpr: f64,
    pub tpr_ci: (f64, f64),
}

/// Controlled evaluation metrics for one scoring model under the shared NP FPR budget (§12.2).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct ModelAblationReport {
    pub model_name: String,
    pub np_status: NpCalibrationStatus,
    pub calibrated_boundary: Option<u64>,
    pub benign_eval_total: usize,
    pub benign_eval_fp: usize,
    pub eval_fpr: Option<f64>,
    pub eval_fpr_upper: Option<f64>,
    pub attack_eval_total: usize,
    pub attack_eval_tp: usize,
    pub eval_tpr: Option<f64>,
    pub eval_tpr_ci: Option<(f64, f64)>,
    pub critical_total: usize,
    pub critical_tp: usize,
    pub critical_tpr: Option<f64>,
    pub category_tpr: BTreeMap<String, CategoryRecallReport>,
}

/// Evaluates all built-in comparator models (§12.2) plus an optional tuned manifest (e.g. Beta-LR weights)
/// on the exact same calibration/evaluation split and NP FPR budget.
pub fn compare_ablation_models(
    base_manifest: &TopologyManifest,
    tuned_manifest: Option<(&str, &TopologyManifest)>,
    calib_benign: &[AblationSample],
    eval_samples: &[AblationSample],
    config: &AblationConfig,
) -> Result<Vec<ModelAblationReport>, SecurityError> {
    if !(0.0 < config.eval_confidence_gamma && config.eval_confidence_gamma < 1.0) {
        return Err(SecurityError::InvalidConfig(
            "eval_confidence_gamma must lie in (0, 1)".into(),
        ));
    }
    if !(0.0..=1.0).contains(&config.decay_factor) {
        return Err(SecurityError::InvalidConfig(
            "decay_factor must lie in [0, 1]".into(),
        ));
    }

    let mut base_off = base_manifest.clone();
    base_off.combinations_enabled = false;
    let compiled_off = CompiledTopology::compile(base_off)?;
    let compiled_on = CompiledTopology::compile(base_manifest.clone())?;

    let mut reports = Vec::with_capacity(if tuned_manifest.is_some() { 6 } else { 5 });
    for kind in [
        AblationModelKind::RawRuleSum,
        AblationModelKind::GroupMaxOnly,
        AblationModelKind::TopKDecay,
        AblationModelKind::ScefBase,
        AblationModelKind::ScefCombined,
    ] {
        let topo = match kind {
            AblationModelKind::ScefCombined => &compiled_on,
            _ => &compiled_off,
        };
        let report = evaluate_single_ablation_model(
            kind.as_str(),
            |findings| score_for_kind(topo, kind, findings, config.top_k, config.decay_factor),
            calib_benign,
            eval_samples,
            config,
        )?;
        reports.push(report);
    }

    if let Some((label, custom_manifest)) = tuned_manifest {
        let compiled_custom = CompiledTopology::compile(custom_manifest.clone())?;
        let report = evaluate_single_ablation_model(
            label,
            |findings| {
                score_for_kind(
                    &compiled_custom,
                    if compiled_custom.combinations_enabled {
                        AblationModelKind::ScefCombined
                    } else {
                        AblationModelKind::ScefBase
                    },
                    findings,
                    config.top_k,
                    config.decay_factor,
                )
            },
            calib_benign,
            eval_samples,
            config,
        )?;
        reports.push(report);
    }

    Ok(reports)
}

fn score_for_kind(
    topology: &CompiledTopology,
    kind: AblationModelKind,
    findings: &[RawFinding],
    top_k: usize,
    decay_factor: f64,
) -> Result<u64, SecurityError> {
    match kind {
        AblationModelKind::RawRuleSum => {
            let mut sum = 0u64;
            for f in findings {
                let Some(rule) = topology.rule(f.rule_id) else {
                    continue;
                };
                if rule.action == RuleAction::Score {
                    sum = sum
                        .checked_add(rule.weight)
                        .ok_or(SecurityError::ScoreOverflow)?;
                }
            }
            Ok(sum)
        }
        AblationModelKind::GroupMaxOnly | AblationModelKind::TopKDecay => {
            let mut group_max: HashMap<&str, u64> = HashMap::new();
            for f in findings {
                let Some(rule) = topology.rule(f.rule_id) else {
                    continue;
                };
                if rule.action == RuleAction::Score {
                    let entry = group_max.entry(rule.semantic_group.as_str()).or_insert(0);
                    *entry = (*entry).max(rule.weight);
                }
            }
            if kind == AblationModelKind::GroupMaxOnly {
                return group_max
                    .into_values()
                    .try_fold(0u64, |acc, w| acc.checked_add(w))
                    .ok_or(SecurityError::ScoreOverflow);
            }
            let mut weights: Vec<u64> = group_max.into_values().collect();
            weights.sort_unstable_by(|a, b| b.cmp(a));
            let mut sum = 0u64;
            for (rank, w) in weights.into_iter().take(top_k).enumerate() {
                let scaled = ((w as f64) * decay_factor.powi(rank as i32)).round() as u64;
                sum = sum
                    .checked_add(scaled)
                    .ok_or(SecurityError::ScoreOverflow)?;
            }
            Ok(sum)
        }
        AblationModelKind::ScefBase | AblationModelKind::ScefCombined => {
            let mut agg = ScefAggregator::new(topology, 16);
            for f in findings {
                agg.record_finding(f)?;
            }
            agg.raw_units()
        }
    }
}

fn evaluate_single_ablation_model<F>(
    name: &str,
    score_fn: F,
    calib_benign: &[AblationSample],
    eval_samples: &[AblationSample],
    config: &AblationConfig,
) -> Result<ModelAblationReport, SecurityError>
where
    F: Fn(&[RawFinding]) -> Result<u64, SecurityError>,
{
    let mut calib_scores = Vec::with_capacity(calib_benign.len());
    for s in calib_benign {
        if s.is_attack {
            return Err(SecurityError::InvalidConfig(
                "calibration split must contain benign samples only".into(),
            ));
        }
        if s.direct_rejected {
            calib_scores.push(CalibSampleScore::DirectRejected);
        } else {
            let u = score_fn(&s.findings)?;
            calib_scores.push(CalibSampleScore::Scored(u));
        }
    }

    let np = calibrate_np(&calib_scores, &config.calibration_budget, None)?;
    let boundary = np.chosen_boundary;

    let mut benign_total = 0usize;
    let mut benign_fp = 0usize;
    let mut attack_total = 0usize;
    let mut attack_tp = 0usize;
    let mut critical_total = 0usize;
    let mut critical_tp = 0usize;
    let mut cat_counts: BTreeMap<String, (usize, usize)> = BTreeMap::new();

    for sample in eval_samples {
        let blocked = if sample.direct_rejected {
            true
        } else {
            let u = score_fn(&sample.findings)?;
            boundary.is_some_and(|b| score_candidate(u, b) == Decision::Block)
        };
        if sample.is_attack {
            attack_total += 1;
            if blocked {
                attack_tp += 1;
            }
            if sample.critical_attack {
                critical_total += 1;
                if blocked {
                    critical_tp += 1;
                }
            }
            let entry = cat_counts.entry(sample.category.clone()).or_insert((0, 0));
            entry.1 += 1;
            if blocked {
                entry.0 += 1;
            }
        } else {
            benign_total += 1;
            if blocked {
                benign_fp += 1;
            }
        }
    }

    let one_sided_tail = 1.0 - config.eval_confidence_gamma;
    let two_sided_tail = one_sided_tail * 0.5;
    let (eval_fpr, eval_fpr_upper) = if benign_total > 0 && boundary.is_some() {
        (
            Some(benign_fp as f64 / benign_total as f64),
            Some(clopper_pearson_upper(
                benign_fp,
                benign_total,
                one_sided_tail,
            )),
        )
    } else {
        (None, None)
    };
    let (eval_tpr, eval_tpr_ci) = if attack_total > 0 && boundary.is_some() {
        (
            Some(attack_tp as f64 / attack_total as f64),
            Some((
                clopper_pearson_lower(attack_tp, attack_total, two_sided_tail),
                clopper_pearson_upper(attack_tp, attack_total, two_sided_tail),
            )),
        )
    } else {
        (None, None)
    };
    let critical_tpr = (critical_total > 0 && boundary.is_some())
        .then_some(critical_tp as f64 / critical_total as f64);

    let mut category_tpr = BTreeMap::new();
    if boundary.is_some() {
        for (cat, (hits, total)) in cat_counts {
            let tpr = hits as f64 / total as f64;
            let ci = (
                clopper_pearson_lower(hits, total, two_sided_tail),
                clopper_pearson_upper(hits, total, two_sided_tail),
            );
            category_tpr.insert(
                cat,
                CategoryRecallReport {
                    hits,
                    total,
                    tpr,
                    tpr_ci: ci,
                },
            );
        }
    }

    Ok(ModelAblationReport {
        model_name: name.to_owned(),
        np_status: np.status,
        calibrated_boundary: boundary,
        benign_eval_total: benign_total,
        benign_eval_fp: benign_fp,
        eval_fpr,
        eval_fpr_upper,
        attack_eval_total: attack_total,
        attack_eval_tp: attack_tp,
        eval_tpr,
        eval_tpr_ci,
        critical_total,
        critical_tp,
        critical_tpr,
        category_tpr,
    })
}
