//! Exact Beta/Binomial statistical primitives without external runtime dependencies (§8, §9).

const LANCZOS_G: f64 = 7.0;
#[rustfmt::skip]
const LANCZOS_COEFFS: [f64; 9] = [
    0.999_999_999_999_809_9,
    676.520_368_121_885_1,
    -1_259.139_216_722_402_8,
    771.323_428_777_653_1,
    -176.615_029_162_140_6,
    12.507_343_278_686_905,
    -0.138_571_095_265_720_12,
    9.984_369_578_019_572e-6,
    1.505_632_735_149_311_6e-7,
];

/// Computes $\ln \Gamma(z)$ for positive `z` via the 9-term Lanczos approximation.
pub fn ln_gamma(z: f64) -> f64 {
    if z < 0.5 {
        let sin_pz = (std::f64::consts::PI * z).sin().abs().max(f64::MIN_POSITIVE);
        std::f64::consts::PI.ln() - sin_pz.ln() - ln_gamma(1.0 - z)
    } else {
        let zm1 = z - 1.0;
        let mut x = LANCZOS_COEFFS[0];
        for (idx, &coeff) in LANCZOS_COEFFS.iter().enumerate().skip(1) {
            x += coeff / (zm1 + idx as f64);
        }
        let t = zm1 + LANCZOS_G + 0.5;
        0.5 * (2.0 * std::f64::consts::PI).ln() + (zm1 + 0.5) * t.ln() - t + x.ln()
    }
}

fn betacf(a: f64, b: f64, x: f64) -> f64 {
    const MAX_ITERS: usize = 1_000;
    const EPS: f64 = 3.0e-15;
    const FPMIN: f64 = 1.0e-300;

    let qab = a + b;
    let qap = a + 1.0;
    let qam = a - 1.0;
    let mut c = 1.0_f64;
    let mut d = 1.0 - qab * x / qap;
    if d.abs() < FPMIN {
        d = FPMIN;
    }
    d = 1.0 / d;
    let mut h = d;

    for m in 1..=MAX_ITERS {
        let m_f = m as f64;
        let m2 = 2.0 * m_f;
        let aa_even = m_f * (b - m_f) * x / ((qam + m2) * (a + m2));
        d = 1.0 + aa_even * d;
        if d.abs() < FPMIN {
            d = FPMIN;
        }
        c = 1.0 + aa_even / c;
        if c.abs() < FPMIN {
            c = FPMIN;
        }
        d = 1.0 / d;
        h *= d * c;

        let aa_odd = -(a + m_f) * (qab + m_f) * x / ((a + m2) * (qap + m2));
        d = 1.0 + aa_odd * d;
        if d.abs() < FPMIN {
            d = FPMIN;
        }
        c = 1.0 + aa_odd / c;
        if c.abs() < FPMIN {
            c = FPMIN;
        }
        d = 1.0 / d;
        let del = d * c;
        h *= del;
        if (del - 1.0).abs() < EPS {
            break;
        }
    }
    h
}

/// Evaluates regularized incomplete beta $I_p(a, b)$ given both $p$ and $q = 1 - p$
/// so tiny probabilities avoid $1 - (1 - \alpha)$ catastrophic cancellation.
pub fn incomplete_beta_pq(a: f64, b: f64, p: f64, q: f64) -> f64 {
    if p <= 0.0 || q >= 1.0 {
        return 0.0;
    }
    if p >= 1.0 || q <= 0.0 {
        return 1.0;
    }
    let log_p = if p > 0.5 { (-q).ln_1p() } else { p.ln() };
    let log_q = if q > 0.5 { (-p).ln_1p() } else { q.ln() };
    let log_beta = ln_gamma(a) + ln_gamma(b) - ln_gamma(a + b);
    let log_bt = a * log_p + b * log_q - log_beta;
    let bt = if log_bt < -745.0 { 0.0 } else { log_bt.exp() };

    if p < (a + 1.0) / (a + b + 2.0) {
        (bt * betacf(a, b, p) / a).clamp(0.0, 1.0)
    } else {
        (1.0 - bt * betacf(b, a, q) / b).clamp(0.0, 1.0)
    }
}

/// Computes $\Pr(\mathrm{Binomial}(n, p) \ge k)$ given both $p$ and $q = 1 - p$.
pub fn binomial_tail_geq_pq(n: usize, k: usize, p: f64, q: f64) -> f64 {
    if k == 0 {
        return 1.0;
    }
    if k > n || p <= 0.0 {
        return 0.0;
    }
    if p >= 1.0 || q <= 0.0 {
        return 1.0;
    }
    if k == n {
        let log_p = if p > 0.5 { (-q).ln_1p() } else { p.ln() };
        let log_prob = (n as f64) * log_p;
        return if log_prob < -745.0 {
            0.0
        } else {
            log_prob.exp().clamp(0.0, 1.0)
        };
    }
    incomplete_beta_pq(k as f64, (n - k + 1) as f64, p, q)
}

/// Computes $\Pr(\mathrm{Binomial}(n, p) \ge k)$ safely in log-space.
pub fn binomial_tail_geq(n: usize, k: usize, p: f64) -> f64 {
    binomial_tail_geq_pq(n, k, p, 1.0 - p)
}

/// One-sided Clopper–Pearson upper confidence bound at significance `gamma` ($\mathrm{CI} = 1 - \gamma$).
pub fn clopper_pearson_upper(x: usize, n: usize, gamma: f64) -> f64 {
    assert!(gamma > 0.0 && gamma < 1.0, "gamma must lie in (0, 1)");
    if n == 0 || x >= n {
        return 1.0;
    }
    if x == 0 {
        return (-((gamma.ln()) / (n as f64)).exp_m1()).clamp(0.0, 1.0);
    }
    let a = (x + 1) as f64;
    let b = (n - x) as f64;
    let target = 1.0 - gamma;
    let mut lo = 0.0_f64;
    let mut hi = 1.0_f64;
    for _ in 0..80 {
        let mid = 0.5 * (lo + hi);
        if incomplete_beta_pq(a, b, mid, 1.0 - mid) < target {
            lo = mid;
        } else {
            hi = mid;
        }
        if (hi - lo) <= 1.0e-14 * hi.max(1.0e-18) {
            break;
        }
    }
    0.5 * (lo + hi)
}

/// One-sided Clopper–Pearson lower confidence bound at significance `gamma` ($\mathrm{CI} = 1 - \gamma$).
pub fn clopper_pearson_lower(x: usize, n: usize, gamma: f64) -> f64 {
    assert!(gamma > 0.0 && gamma < 1.0, "gamma must lie in (0, 1)");
    if n == 0 || x == 0 {
        return 0.0;
    }
    if x >= n {
        return (gamma.ln() / (n as f64)).exp().clamp(0.0, 1.0);
    }
    let a = x as f64;
    let b = (n - x + 1) as f64;
    let mut lo = 0.0_f64;
    let mut hi = 1.0_f64;
    for _ in 0..80 {
        let mid = 0.5 * (lo + hi);
        if incomplete_beta_pq(a, b, mid, 1.0 - mid) > gamma {
            hi = mid;
        } else {
            lo = mid;
        }
        if (hi - lo) <= 1.0e-14 * hi.max(1.0e-18) {
            break;
        }
    }
    0.5 * (lo + hi)
}
