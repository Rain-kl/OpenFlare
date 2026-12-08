//! Sample-size planning and acceptance pass-probability calculations (§8.4).

use super::math::{binomial_tail_geq_pq, clopper_pearson_upper};
use crate::error::SecurityError;
use serde::{Deserialize, Serialize};

/// Evaluates minimum sample size $n \ge \lceil \ln \delta / \ln(1 - \alpha) \rceil$ required for NP order statistics (§8.4).
pub fn np_minimum_samples(alpha: f64, delta: f64) -> Result<usize, SecurityError> {
    if !(0.0 < alpha && alpha < 1.0) {
        return Err(SecurityError::InvalidConfig(format!(
            "alpha must lie in (0, 1), got {alpha}"
        )));
    }
    if !(0.0 < delta && delta < 1.0) {
        return Err(SecurityError::InvalidConfig(format!(
            "delta must lie in (0, 1), got {delta}"
        )));
    }
    let denom = (-alpha).ln_1p();
    let n = (delta.ln() / denom).ceil();
    if !n.is_finite() || n > (usize::MAX as f64) {
        return Err(SecurityError::InvalidConfig(
            "required NP sample count overflows usize".into(),
        ));
    }
    Ok(n.max(1.0) as usize)
}

/// Summary of achievable acceptance margin and pass probability for a planned sample size `n` (§8.4).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct AcceptancePlanPoint {
    pub sample_size: usize,
    pub target_alpha: f64,
    pub gamma: f64,
    pub expected_fpr: f64,
    pub max_allowed_fp: Option<usize>,
    pub pass_probability: f64,
}

/// Finds maximum allowed false positives $m(n)$ such that $CP_U(m, n; \gamma) \le \alpha$
/// and computes $P_{pass}(n, p_0) = \sum_{x=0}^{m(n)} \binom{n}{x} p_0^x (1-p_0)^{n-x}$.
pub fn acceptance_pass_probability(
    n: usize,
    target_alpha: f64,
    gamma: f64,
    expected_fpr: f64,
) -> Result<AcceptancePlanPoint, SecurityError> {
    if n == 0 {
        return Err(SecurityError::InvalidConfig(
            "acceptance sample size must be > 0".into(),
        ));
    }
    if !(0.0 < target_alpha && target_alpha < 1.0) {
        return Err(SecurityError::InvalidConfig(format!(
            "target_alpha must lie in (0, 1), got {target_alpha}"
        )));
    }
    if !(0.0 < gamma && gamma < 1.0) {
        return Err(SecurityError::InvalidConfig(format!(
            "gamma must lie in (0, 1), got {gamma}"
        )));
    }
    if !(0.0..1.0).contains(&expected_fpr) {
        return Err(SecurityError::InvalidConfig(format!(
            "expected_fpr must lie in [0, 1), got {expected_fpr}"
        )));
    }

    if clopper_pearson_upper(0, n, gamma) > target_alpha {
        return Ok(AcceptancePlanPoint {
            sample_size: n,
            target_alpha,
            gamma,
            expected_fpr,
            max_allowed_fp: None,
            pass_probability: 0.0,
        });
    }

    let mut lo = 0_usize;
    let mut hi = n;
    while lo < hi {
        let mid = lo + (hi - lo).div_ceil(2);
        if clopper_pearson_upper(mid, n, gamma) <= target_alpha {
            lo = mid;
        } else {
            hi = mid - 1;
        }
    }
    let m = lo;
    let pass_probability = if m == n || expected_fpr == 0.0 {
        1.0
    } else {
        (1.0 - binomial_tail_geq_pq(n, m + 1, expected_fpr, 1.0 - expected_fpr)).clamp(0.0, 1.0)
    };

    Ok(AcceptancePlanPoint {
        sample_size: n,
        target_alpha,
        gamma,
        expected_fpr,
        max_allowed_fp: Some(m),
        pass_probability,
    })
}

/// Plans minimum sample count $n \le \text{max\_search\_n}$ achieving $P_{pass}(n, p_0) \ge \text{min\_pass\_prob}$.
pub fn plan_acceptance_sample_size(
    target_alpha: f64,
    gamma: f64,
    expected_fpr: f64,
    min_pass_prob: f64,
    max_search_n: usize,
) -> Result<Option<AcceptancePlanPoint>, SecurityError> {
    if !(0.0 < min_pass_prob && min_pass_prob < 1.0) {
        return Err(SecurityError::InvalidConfig(format!(
            "min_pass_prob must lie in (0, 1), got {min_pass_prob}"
        )));
    }
    let n_0 = np_minimum_samples(target_alpha, gamma)?;
    if n_0 > max_search_n {
        return Ok(None);
    }

    // Notice P_pass(n, p_0) = Pr(Bin(n, p_0) <= m(n)) only increases at the discrete thresholds
    // n_m = min{n : CP_U(m, n; gamma) <= target_alpha}, equivalently I_alpha(m + 1, n - m) >= 1 - gamma.
    let mut prev_n = n_0;
    let target_cdf = 1.0 - gamma;
    let one_minus_alpha = 1.0 - target_alpha;

    for m in 0..=max_search_n {
        let n_m = if m == 0 {
            n_0
        } else {
            let low_bound = prev_n.saturating_add(1).max(m + 1);
            if low_bound > max_search_n {
                break;
            }
            if super::math::incomplete_beta_pq(
                (m + 1) as f64,
                (max_search_n - m) as f64,
                target_alpha,
                one_minus_alpha,
            ) < target_cdf
            {
                break;
            }
            let mut lo = low_bound;
            let mut hi = max_search_n;
            while lo < hi {
                let mid = lo + (hi - lo) / 2;
                let ok = super::math::incomplete_beta_pq(
                    (m + 1) as f64,
                    (mid - m) as f64,
                    target_alpha,
                    one_minus_alpha,
                ) >= target_cdf;
                if ok {
                    hi = mid;
                } else {
                    lo = mid + 1;
                }
            }
            lo
        };

        let pass_prob = if expected_fpr == 0.0 {
            1.0
        } else {
            (1.0 - binomial_tail_geq_pq(n_m, m + 1, expected_fpr, 1.0 - expected_fpr))
                .clamp(0.0, 1.0)
        };
        if pass_prob >= min_pass_prob {
            return Ok(Some(AcceptancePlanPoint {
                sample_size: n_m,
                target_alpha,
                gamma,
                expected_fpr,
                max_allowed_fp: Some(m),
                pass_probability: pass_prob,
            }));
        }
        prev_n = n_m;
    }

    Ok(None)
}
