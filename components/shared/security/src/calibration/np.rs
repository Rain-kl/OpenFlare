//! Branched Neyman–Pearson order-statistic calibration and protection intersection (§8.2, §8.3, §8.6).

use super::math::{binomial_tail_geq_pq, clopper_pearson_upper};
use crate::error::SecurityError;
use crate::scoring::{CompiledTopology, ProtectedPattern, ProtectionCompiler};
use serde::{Deserialize, Serialize};

/// Branched FPR ($\alpha$) and exceedance ($\delta$) error budgets (§8.2).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct CalibrationBudget {
    pub alpha_total: f64,
    pub alpha_direct: f64,
    pub alpha_scoring: f64,
    pub delta_total: f64,
    pub delta_direct: f64,
    pub delta_scoring: f64,
}

impl CalibrationBudget {
    pub fn validate(&self) -> Result<(), SecurityError> {
        let probs = [
            ("alpha_total", self.alpha_total),
            ("alpha_direct", self.alpha_direct),
            ("alpha_scoring", self.alpha_scoring),
            ("delta_total", self.delta_total),
            ("delta_direct", self.delta_direct),
            ("delta_scoring", self.delta_scoring),
        ];
        for (name, v) in probs {
            if !(0.0 < v && v < 1.0) || !v.is_finite() {
                return Err(SecurityError::InvalidConfig(format!(
                    "calibration budget '{name}' must lie strictly in (0, 1), got {v}"
                )));
            }
        }
        if self.alpha_direct + self.alpha_scoring > self.alpha_total + 1e-15 {
            return Err(SecurityError::InvalidConfig(format!(
                "alpha_direct ({}) + alpha_scoring ({}) exceeds alpha_total ({})",
                self.alpha_direct, self.alpha_scoring, self.alpha_total
            )));
        }
        if self.delta_direct + self.delta_scoring > self.delta_total + 1e-15 {
            return Err(SecurityError::InvalidConfig(format!(
                "delta_direct ({}) + delta_scoring ({}) exceeds delta_total ({})",
                self.delta_direct, self.delta_scoring, self.delta_total
            )));
        }
        Ok(())
    }
}

/// Ordered score representation including explicit $-\infty$ sentinels (§8.2).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum CalibSampleScore {
    /// Rejected unconditionally by branch D (protocol / hard-block / fail-closed).
    DirectRejected,
    /// Not eligible for scoring (e.g. partial allowed, headers skipped); denominator-preserving sentinel.
    NotScored,
    /// Complete integer raw units $U \ge 0$ eligible for threshold selection.
    Scored(u64),
}

impl CalibSampleScore {
    fn ord_key(self) -> (u8, u64) {
        match self {
            // Both sentinel categories map to -infinity before finite U >= 0.
            Self::DirectRejected | Self::NotScored => (0, 0),
            Self::Scored(u) => (1, u),
        }
    }
}

/// Outcome state returned by [`calibrate_np`].
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum NpCalibrationStatus {
    ValidatedFeasible,
    UncalibratedInsufficientSamples,
    DirectBranchExceededBudget,
    MonitorOnlyAllPass,
    InfeasibleProtectionConflict,
}

/// Structured output from branched Neyman–Pearson threshold selection and protection feasibility check.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct NpCalibrationResult {
    pub status: NpCalibrationStatus,
    pub sample_count: usize,
    pub direct_rejections: usize,
    pub direct_upper_bound: f64,
    pub order_k: Option<usize>,
    pub tail_prob_v: Option<f64>,
    pub selected_cutoff_c: Option<u64>,
    pub np_min_boundary: Option<u64>,
    pub protection_upper_boundary: Option<u64>,
    pub chosen_boundary: Option<u64>,
}

/// Runs branched NP calibration over an independent benign sample set (§8.2, §8.3, §6.7).
pub fn calibrate_np(
    samples: &[CalibSampleScore],
    budget: &CalibrationBudget,
    protection: Option<(&CompiledTopology, &[ProtectedPattern])>,
) -> Result<NpCalibrationResult, SecurityError> {
    budget.validate()?;
    let n = samples.len();
    let direct_rejections = samples
        .iter()
        .filter(|s| matches!(s, CalibSampleScore::DirectRejected))
        .count();
    let direct_upper_bound = clopper_pearson_upper(direct_rejections, n, budget.delta_direct);
    let b_protect = match protection {
        Some((topology, patterns)) if !patterns.is_empty() => {
            ProtectionCompiler::compile_and_verify(topology, patterns, None, None)?.b_protect
        }
        _ => None,
    };

    if n == 0 {
        return Ok(NpCalibrationResult {
            status: NpCalibrationStatus::UncalibratedInsufficientSamples,
            sample_count: 0,
            direct_rejections: 0,
            direct_upper_bound: 1.0,
            order_k: None,
            tail_prob_v: None,
            selected_cutoff_c: None,
            np_min_boundary: None,
            protection_upper_boundary: b_protect,
            chosen_boundary: None,
        });
    }

    let zero_direct_upper = clopper_pearson_upper(0, n, budget.delta_direct);
    let min_v = binomial_tail_geq_pq(n, n, 1.0 - budget.alpha_scoring, budget.alpha_scoring);
    if min_v > budget.delta_scoring || zero_direct_upper > budget.alpha_direct {
        return Ok(NpCalibrationResult {
            status: NpCalibrationStatus::UncalibratedInsufficientSamples,
            sample_count: n,
            direct_rejections,
            direct_upper_bound,
            order_k: None,
            tail_prob_v: Some(min_v),
            selected_cutoff_c: None,
            np_min_boundary: None,
            protection_upper_boundary: b_protect,
            chosen_boundary: None,
        });
    }

    if direct_upper_bound > budget.alpha_direct {
        return Ok(NpCalibrationResult {
            status: NpCalibrationStatus::DirectBranchExceededBudget,
            sample_count: n,
            direct_rejections,
            direct_upper_bound,
            order_k: None,
            tail_prob_v: None,
            selected_cutoff_c: None,
            np_min_boundary: None,
            protection_upper_boundary: b_protect,
            chosen_boundary: None,
        });
    }

    // Binary search for smallest 1-based order k in [1..=n] with v(k) <= delta_scoring,
    // since v(k) is monotonically non-increasing in k.
    let mut lo = 1_usize;
    let mut hi = n;
    while lo < hi {
        let mid = lo + (hi - lo) / 2;
        let v = binomial_tail_geq_pq(n, mid, 1.0 - budget.alpha_scoring, budget.alpha_scoring);
        if v <= budget.delta_scoring {
            hi = mid;
        } else {
            lo = mid + 1;
        }
    }
    let k = lo;
    let tail_prob_v = binomial_tail_geq_pq(n, k, 1.0 - budget.alpha_scoring, budget.alpha_scoring);

    let mut ordered: Vec<CalibSampleScore> = samples.to_vec();
    let (_, &mut s_k, _) = ordered.select_nth_unstable_by_key(k - 1, |s| s.ord_key());

    let (selected_cutoff_c, np_min_boundary) = match s_k {
        CalibSampleScore::DirectRejected | CalibSampleScore::NotScored => (None, 1_u64),
        CalibSampleScore::Scored(c) => match c.checked_add(1) {
            Some(b_np) => (Some(c), b_np.max(1)),
            None => {
                return Ok(NpCalibrationResult {
                    status: NpCalibrationStatus::MonitorOnlyAllPass,
                    sample_count: n,
                    direct_rejections,
                    direct_upper_bound,
                    order_k: Some(k),
                    tail_prob_v: Some(tail_prob_v),
                    selected_cutoff_c: Some(c),
                    np_min_boundary: None,
                    protection_upper_boundary: b_protect,
                    chosen_boundary: None,
                });
            }
        },
    };

    if let Some((topology, patterns)) = protection {
        match ProtectionCompiler::compile_and_verify(
            topology,
            patterns,
            Some(np_min_boundary),
            Some(np_min_boundary),
        ) {
            Ok(compiled) => {
                let chosen = compiled
                    .feasible_interval
                    .map_or(np_min_boundary, |(min_b, _)| min_b);
                Ok(NpCalibrationResult {
                    status: NpCalibrationStatus::ValidatedFeasible,
                    sample_count: n,
                    direct_rejections,
                    direct_upper_bound,
                    order_k: Some(k),
                    tail_prob_v: Some(tail_prob_v),
                    selected_cutoff_c,
                    np_min_boundary: Some(np_min_boundary),
                    protection_upper_boundary: compiled.b_protect,
                    chosen_boundary: Some(chosen),
                })
            }
            Err(SecurityError::InfeasibleProtectionBoundary { b_protect, .. }) => {
                Ok(NpCalibrationResult {
                    status: NpCalibrationStatus::InfeasibleProtectionConflict,
                    sample_count: n,
                    direct_rejections,
                    direct_upper_bound,
                    order_k: Some(k),
                    tail_prob_v: Some(tail_prob_v),
                    selected_cutoff_c,
                    np_min_boundary: Some(np_min_boundary),
                    protection_upper_boundary: Some(b_protect),
                    chosen_boundary: None,
                })
            }
            Err(err) => Err(err),
        }
    } else {
        Ok(NpCalibrationResult {
            status: NpCalibrationStatus::ValidatedFeasible,
            sample_count: n,
            direct_rejections,
            direct_upper_bound,
            order_k: Some(k),
            tail_prob_v: Some(tail_prob_v),
            selected_cutoff_c,
            np_min_boundary: Some(np_min_boundary),
            protection_upper_boundary: None,
            chosen_boundary: Some(np_min_boundary),
        })
    }
}

/// Auxiliary empirical tail rarity ($p_{tail}$ and $-\log_{10} p_{tail}$) for drift/triage (§8.6).
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
pub struct EmpiricalTail {
    pub p_tail: f64,
    pub neg_log10_p_tail: f64,
}

pub fn empirical_tail_prob(benign_scores: &[CalibSampleScore], observed_u: u64) -> EmpiricalTail {
    let n = benign_scores.len();
    let exceed_or_equal = benign_scores
        .iter()
        .filter(|s| matches!(s, CalibSampleScore::Scored(u) if *u >= observed_u))
        .count();
    let p_tail = ((1 + exceed_or_equal) as f64) / ((n + 1) as f64);
    EmpiricalTail {
        p_tail,
        neg_log10_p_tail: -p_tail.log10(),
    }
}
