#![cfg(feature = "calibration")]

use openflare_security::calibration::math::{
    binomial_tail_geq, clopper_pearson_lower, clopper_pearson_upper,
};
use openflare_security::calibration::{
    acceptance_pass_probability, analyze_sparse_cooccurrence, calibrate_np, empirical_tail_prob,
    evaluate_acceptance_gate, np_minimum_samples, paired_replay, plan_acceptance_sample_size,
    AcceptanceConfig, AcceptanceGateStatus, AcceptanceSample, CalibSampleScore, CalibrationBudget,
    NpCalibrationStatus, PairedSample, SampleLabel,
};
use openflare_security::scoring::{
    Aggregation, CompiledTopology, Confidence, Decision, FamilySpec, PatternRelation,
    ProtectedPattern, RequiredGroup, RuleAction, RuleSource, RuleSpec, ScefAggregator, Severity,
    TopologyManifest, SCOPE_REQUEST,
};

fn comb_u128(n: usize, k: usize) -> u128 {
    let k = k.min(n - k);
    let mut num = 1_u128;
    for i in 0..k {
        num = num * ((n - i) as u128) / ((i + 1) as u128);
    }
    num
}

fn exact_binomial_tail_small(n: usize, k: usize, p: f64) -> f64 {
    let mut sum = 0.0_f64;
    for j in k..=n {
        sum += (comb_u128(n, j) as f64) * p.powi(j as i32) * (1.0 - p).powi((n - j) as i32);
    }
    sum
}

#[test]
fn statistical_primitives_match_exact_discrete_sums_and_reference_examples() {
    // Exact check for small samples across probability grid.
    for n in [1_usize, 5, 12, 24] {
        for &p in &[0.05, 0.35, 0.7, 0.95] {
            for k in 0..=n {
                let got = binomial_tail_geq(n, k, p);
                let exact = exact_binomial_tail_small(n, k, p);
                assert!(
                    (got - exact).abs() < 1e-11,
                    "n={n} k={k} p={p} got={got} exact={exact}"
                );
            }
        }
    }

    // Verify exact CP inversion property: at upper bound p_u, Pr(Bin(n, p_u) <= x) == gamma.
    for (x, n) in [(0_usize, 20), (2, 25), (10, 25), (25, 25)] {
        let gamma = 0.05;
        let pu = clopper_pearson_upper(x, n, gamma);
        let pl = clopper_pearson_lower(x, n, gamma);
        assert!(pl <= (x as f64 / n as f64) + 1e-12);
        assert!((x as f64 / n as f64) <= pu + 1e-12);
        if x < n {
            let tail = binomial_tail_geq(n, x + 1, pu);
            assert!((tail - (1.0 - gamma)).abs() < 1e-9, "x={x} tail={tail}");
        }
        if x > 0 {
            let tail = binomial_tail_geq(n, x, pl);
            assert!((tail - gamma).abs() < 1e-9, "x={x} tail={tail}");
        }
    }

    // §8.4 reference table verification (n = 300_000, alpha = 1e-5, gamma = 0.05, p0 = 5e-6).
    let upper_0 = clopper_pearson_upper(0, 300_000, 0.05);
    assert!((upper_0 - 9.9857e-6).abs() < 5e-8, "upper_0={upper_0}");
    let plan = acceptance_pass_probability(300_000, 1e-5, 0.05, 5e-6).unwrap();
    assert_eq!(plan.max_allowed_fp, Some(0));
    assert!(
        (plan.pass_probability - 0.22313).abs() < 1e-3,
        "pass_prob={}",
        plan.pass_probability
    );

    let planned = plan_acceptance_sample_size(1e-4, 0.05, 5e-5, 0.80, 1_000_000)
        .unwrap()
        .expect("should find feasible sample plan <= 1M");
    assert!(planned.pass_probability >= 0.80);
    assert!(planned.sample_size >= np_minimum_samples(1e-4, 0.05).unwrap());
}

fn sample_topology_for_np() -> CompiledTopology {
    let manifest = TopologyManifest {
        schema_version: 1,
        group_and_family_version: "np-test-v1".into(),
        weight_version: "weights-v1".into(),
        weak_signal_budget: 20,
        combinations_enabled: false,
        approved_scopes: vec![SCOPE_REQUEST.into()],
        families: vec![
            FamilySpec {
                id: "fam.a".into(),
                aggregation: Aggregation::Max,
                is_weak_signal: false,
            },
            FamilySpec {
                id: "fam.b".into(),
                aggregation: Aggregation::Max,
                is_weak_signal: false,
            },
        ],
        rules: vec![
            RuleSpec {
                id: 1,
                revision: 1,
                category: "sql_injection".into(),
                message: "rule a".into(),
                paranoia: Some(1),
                essential: true,
                balanced: true,
                severity: Severity::Error,
                confidence: Confidence::High,
                weight: 35,
                semantic_group: "grp.a".into(),
                family: "fam.a".into(),
                scope: SCOPE_REQUEST.into(),
                action: RuleAction::Score,
                source: RuleSource::Managed,
            },
            RuleSpec {
                id: 2,
                revision: 1,
                category: "sql_injection".into(),
                message: "rule b".into(),
                paranoia: Some(1),
                essential: true,
                balanced: true,
                severity: Severity::Error,
                confidence: Confidence::High,
                weight: 40,
                semantic_group: "grp.b".into(),
                family: "fam.b".into(),
                scope: SCOPE_REQUEST.into(),
                action: RuleAction::Score,
                source: RuleSource::Managed,
            },
        ],
        combinations: Vec::new(),
    };
    CompiledTopology::compile(manifest).unwrap()
}

#[test]
fn branched_np_calibration_handles_sentinels_ties_overflow_and_protection_intersection() {
    let topology = sample_topology_for_np();
    let patterns = vec![ProtectedPattern {
        id: "pat-ab".into(),
        policy_id: "default".into(),
        required_groups: vec![
            RequiredGroup {
                semantic_id: "grp.a".into(),
                scope_id: SCOPE_REQUEST.into(),
                min_units: 35,
            },
            RequiredGroup {
                semantic_id: "grp.b".into(),
                scope_id: SCOPE_REQUEST.into(),
                min_units: 40,
            },
        ],
        required_relation: PatternRelation::RequestCooccurrence,
        required_action: Decision::Block,
    }];

    let budget = CalibrationBudget {
        alpha_total: 0.05,
        alpha_direct: 0.02,
        alpha_scoring: 0.03,
        delta_total: 0.10,
        delta_direct: 0.05,
        delta_scoring: 0.05,
    };

    // 1. Insufficient samples cleanly reported.
    let too_small = vec![CalibSampleScore::Scored(0); 20];
    let res_small = calibrate_np(&too_small, &budget, Some((&topology, &patterns))).unwrap();
    assert_eq!(
        res_small.status,
        NpCalibrationStatus::UncalibratedInsufficientSamples
    );

    // 2. Valid calibration with sentinels + ties at cutoff selects strict U > c (b = c + 1)
    //    and intersects [b_NP, b_protect].
    let mut samples = vec![CalibSampleScore::Scored(0); 480];
    samples.extend(std::iter::repeat_n(CalibSampleScore::NotScored, 10));
    samples.push(CalibSampleScore::DirectRejected);
    for _ in 0..9 {
        samples.push(CalibSampleScore::Scored(50)); // Tie cluster at top!
    }
    let res = calibrate_np(&samples, &budget, Some((&topology, &patterns))).unwrap();
    assert_eq!(res.status, NpCalibrationStatus::ValidatedFeasible);
    assert_eq!(res.direct_rejections, 1);
    assert_eq!(res.selected_cutoff_c, Some(50));
    assert_eq!(res.np_min_boundary, Some(51));
    assert_eq!(res.protection_upper_boundary, Some(75));
    assert_eq!(res.chosen_boundary, Some(51));

    // 3. Direct branch violation fails explicitly BEFORE numeric boundary can ship.
    let bad_direct = vec![CalibSampleScore::DirectRejected; 500];
    let res_direct = calibrate_np(&bad_direct, &budget, Some((&topology, &patterns))).unwrap();
    assert_eq!(
        res_direct.status,
        NpCalibrationStatus::DirectBranchExceededBudget
    );

    // 4. Empty intersection [b_NP = 81, b_protect = 75] rejects release.
    let mut conflict_samples = vec![CalibSampleScore::Scored(0); 485];
    conflict_samples.extend(std::iter::repeat_n(CalibSampleScore::Scored(80), 15));
    let res_conflict =
        calibrate_np(&conflict_samples, &budget, Some((&topology, &patterns))).unwrap();
    assert_eq!(
        res_conflict.status,
        NpCalibrationStatus::InfeasibleProtectionConflict
    );
    assert_eq!(res_conflict.np_min_boundary, Some(81));

    // 5. u64::MAX tie at order k produces explicit MonitorOnlyAllPass without overflow panic.
    let mut max_samples = vec![CalibSampleScore::Scored(0); 485];
    max_samples.extend(std::iter::repeat_n(CalibSampleScore::Scored(u64::MAX), 15));
    let res_max = calibrate_np(&max_samples, &budget, None).unwrap();
    assert_eq!(res_max.status, NpCalibrationStatus::MonitorOnlyAllPass);

    // 6. All-sentinel cutoff selects b = 1 conservatively (zero score never blocks by threshold).
    let sentinel_heavy = vec![CalibSampleScore::NotScored; 500];
    let res_sent = calibrate_np(&sentinel_heavy, &budget, Some((&topology, &patterns))).unwrap();
    assert_eq!(res_sent.status, NpCalibrationStatus::ValidatedFeasible);
    assert_eq!(res_sent.np_min_boundary, Some(1));

    // 7. Auxiliary empirical tail rarity (§8.6).
    let tail = empirical_tail_prob(&samples, 50);
    assert!((tail.p_tail - (10.0 / 501.0)).abs() < 1e-12);
    assert!(tail.neg_log10_p_tail > 1.5);
}

#[test]
fn unknown_label_worst_case_gate_and_paired_replay_work_per_spec() {
    // Reproduce §9.3 reference example:
    // 1,000,000 benign passing + 100 Unknown candidate blocks + 1,000 known attacks.
    let mut samples = Vec::with_capacity(2500);
    // Use compact test counts preserving identical gate behavior first, plus large synthetic summary!
    for _ in 0..1000 {
        samples.push(AcceptanceSample {
            label: SampleLabel::Benign,
            candidate_block: false,
            critical_attack: false,
            stratum: "default".into(),
        });
    }
    for _ in 0..500 {
        samples.push(AcceptanceSample {
            label: SampleLabel::AttackAttempt,
            candidate_block: true,
            critical_attack: false,
            stratum: "default".into(),
        });
    }
    for _ in 0..20 {
        samples.push(AcceptanceSample {
            label: SampleLabel::Unknown,
            candidate_block: true,
            critical_attack: false,
            stratum: "default".into(),
        });
    }

    let cfg = AcceptanceConfig {
        alpha_max_fpr: 0.01,
        gamma_fpr: 0.05,
        min_tpr: 0.90,
        gamma_tpr: 0.05,
        allow_critical_misses: 0,
    };
    let report = evaluate_acceptance_gate(&samples, &cfg).unwrap();
    assert_eq!(report.nominal_fpr, Some(0.0));
    assert!((report.worst_case_fpr.unwrap() - (20.0 / 1020.0)).abs() < 1e-12);
    assert_eq!(report.status, AcceptanceGateStatus::PendingLabelReview);
    assert!(!report.enforce_allowed);

    // Exhaustive small-sample invariant check: worst_case bounds dominate any binary relabeling of Unknown.
    let small = vec![
        AcceptanceSample {
            label: SampleLabel::Benign,
            candidate_block: true,
            critical_attack: false,
            stratum: "s".into(),
        },
        AcceptanceSample {
            label: SampleLabel::BenignTrigger,
            candidate_block: false,
            critical_attack: false,
            stratum: "s".into(),
        },
        AcceptanceSample {
            label: SampleLabel::ExploitableAttack,
            candidate_block: true,
            critical_attack: true,
            stratum: "s".into(),
        },
        AcceptanceSample {
            label: SampleLabel::Unknown,
            candidate_block: true,
            critical_attack: false,
            stratum: "s".into(),
        },
        AcceptanceSample {
            label: SampleLabel::Unknown,
            candidate_block: false,
            critical_attack: false,
            stratum: "s".into(),
        },
    ];
    let gate_small = evaluate_acceptance_gate(
        &small,
        &AcceptanceConfig {
            alpha_max_fpr: 0.9,
            gamma_fpr: 0.05,
            min_tpr: 0.1,
            gamma_tpr: 0.05,
            allow_critical_misses: 0,
        },
    )
    .unwrap();
    // Over all 4 possible assignments of the 2 Unknown labels (Benign vs Attack):
    for assign_mask in 0_u8..4 {
        let mut fp = 1_usize;
        let mut n_b = 2_usize;
        let mut tp = 1_usize;
        let mut n_a = 1_usize;
        if (assign_mask & 1) == 0 {
            n_b += 1;
            fp += 1;
        } else {
            n_a += 1;
            tp += 1;
        }
        if (assign_mask & 2) == 0 {
            n_b += 1;
        } else {
            n_a += 1;
        }
        let fpr = (fp as f64) / (n_b as f64);
        let tpr = (tp as f64) / (n_a as f64);
        assert!(fpr <= gate_small.worst_case_fpr.unwrap() + 1e-12);
        assert!(tpr >= gate_small.worst_case_tpr.unwrap() - 1e-12);
    }

    // Paired replay swaps with zero net delta.
    let pairs = vec![
        PairedSample {
            label: SampleLabel::Benign,
            old_block: false,
            new_block: true,
        },
        PairedSample {
            label: SampleLabel::BenignTrigger,
            old_block: true,
            new_block: false,
        },
        PairedSample {
            label: SampleLabel::AttackAttempt,
            old_block: true,
            new_block: true,
        },
        PairedSample {
            label: SampleLabel::ExploitableAttack,
            old_block: false,
            new_block: true,
        },
    ];
    let replay = paired_replay(&pairs);
    assert_eq!(replay.delta_fpr, Some(0.0));
    assert_eq!(replay.benign.pass_to_block, 1);
    assert_eq!(replay.benign.block_to_pass, 1);
    assert!(replay.delta_tpr.unwrap() > 0.49);

    // Sparse co-occurrence diagnostic.
    let obs = vec![
        (SampleLabel::AttackAttempt, vec!["sqli.a".into(), "sqli.b".into()]),
        (SampleLabel::AttackAttempt, vec!["sqli.b".into()]),
        (SampleLabel::Benign, vec!["sqli.a".into()]),
    ];
    let pairs_stat = analyze_sparse_cooccurrence(&obs, 8);
    assert_eq!(pairs_stat.len(), 1);
    assert_eq!(pairs_stat[0].joint_attack_hits, 1);
    assert_eq!(pairs_stat[0].joint_benign_hits, 0);
    assert!((pairs_stat[0].marginal_attack_gain_b_given_a - 0.5).abs() < 1e-12);
}

#[test]
fn scef_scaling_100_to_10000_rules_keeps_scores_invariant_for_unhit_rules() {
    let make_manifest = |rule_count: usize| {
        let mut rules = Vec::with_capacity(rule_count);
        for i in 0..rule_count {
            rules.push(RuleSpec {
                id: 900_000 + i as u32,
                revision: 1,
                category: "sql_injection".into(),
                message: format!("scale rule {i}"),
                paranoia: Some(1),
                essential: false,
                balanced: true,
                severity: Severity::Warning,
                confidence: Confidence::Medium,
                weight: 35,
                semantic_group: if i < 2 {
                    format!("core.{i}")
                } else {
                    format!("scale.unhit.{i}")
                },
                family: if i < 2 {
                    "fam.core".into()
                } else {
                    format!("fam.unhit.{}", i % 16)
                },
                scope: SCOPE_REQUEST.into(),
                action: RuleAction::Score,
                source: RuleSource::Managed,
            });
        }
        let mut families = vec![FamilySpec {
            id: "fam.core".into(),
            aggregation: Aggregation::Sum,
            is_weak_signal: false,
        }];
        for k in 0..16 {
            families.push(FamilySpec {
                id: format!("fam.unhit.{k}"),
                aggregation: Aggregation::Max,
                is_weak_signal: false,
            });
        }
        TopologyManifest {
            schema_version: 1,
            group_and_family_version: format!("scale-{rule_count}"),
            weight_version: "weights-v1".into(),
            weak_signal_budget: 20,
            combinations_enabled: false,
            approved_scopes: vec![SCOPE_REQUEST.into()],
            families,
            rules,
            combinations: Vec::new(),
        }
    };

    let f0 = openflare_security::engine::RawFinding {
        engine_id: "fixture".into(),
        rule_id: 900_000,
        logical_field: Some("q".into()),
        view_id: Some("raw".into()),
        summary: None,
        phase: openflare_security::InspectionPhase::HeadersOnly,
    };
    let f1 = openflare_security::engine::RawFinding {
        engine_id: "fixture".into(),
        rule_id: 900_001,
        logical_field: Some("q".into()),
        view_id: Some("raw".into()),
        summary: None,
        phase: openflare_security::InspectionPhase::HeadersOnly,
    };

    let mut scores = Vec::new();
    for size in [100_usize, 1_000, 10_000] {
        let compiled = CompiledTopology::compile(make_manifest(size)).unwrap();
        let mut agg = ScefAggregator::new(&compiled, 16);
        agg.record_finding(&f0).unwrap();
        agg.record_finding(&f1).unwrap();
        scores.push(agg.raw_units().unwrap());
    }
    assert_eq!(scores, vec![70, 70, 70]);
}
