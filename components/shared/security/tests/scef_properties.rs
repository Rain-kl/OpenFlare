use openflare_security::audit::capture_request_preview;
use openflare_security::engine::composite::CompositeEngine;
use openflare_security::engine::fixture::{FixtureEngine, FixturePattern};
use openflare_security::engine::{
    CompiledEngineSpec, DetectionEngine, EngineInspectionOutput, EngineRegistry, InspectionBudget,
    InspectionFailureReason, InspectionStatus, RawFinding,
};
use openflare_security::normalize::NormalizedRequest;
use openflare_security::request::{InspectionCapability, InspectionPhase, SecurityRequest};
use openflare_security::scoring::{
    score_candidate, Aggregation, CalibrationStatus, CombinationRelation, CombinationRuleSpec,
    CompiledTopology, Confidence, Decision, DecisionBranch, DisplayScale, FailureAction,
    FailurePolicy, FamilySpec, Mode, PatternRelation, PolicyEvaluator, PolicySnapshot,
    PolicySnapshotSpec, ProtectedPattern, ProtectionCompiler, RequiredGroup, RuleAction,
    RuleSource, RuleSpec, ScefAggregator, ScorePresenter, Severity, TopologyManifest,
    SCOPE_REQUEST,
};
use openflare_security::SecurityError;
use proptest::prelude::*;
use std::collections::{BTreeMap, BTreeSet, HashMap};
use std::sync::Arc;

fn make_rule(id: u32, weight: u64, group: &str, family: &str, action: RuleAction) -> RuleSpec {
    RuleSpec {
        id,
        revision: 1,
        category: "test".into(),
        message: format!("rule-{id}"),
        paranoia: Some(1),
        essential: true,
        balanced: true,
        severity: Severity::Critical,
        confidence: Confidence::High,
        weight,
        semantic_group: group.into(),
        family: family.into(),
        scope: SCOPE_REQUEST.into(),
        action,
        source: RuleSource::Managed,
    }
}

fn make_finding(rule_id: u32) -> RawFinding {
    RawFinding {
        engine_id: "fixture".into(),
        rule_id,
        logical_field: None,
        view_id: None,
        position: None,
        summary: None,
        phase: InspectionPhase::FullRequest,
    }
}

fn sample_topology(extra_unhit_rules: usize, weak_budget: u64) -> CompiledTopology {
    let mut families = vec![
        FamilySpec {
            id: "fam.max".into(),
            aggregation: Aggregation::Max,
            is_weak_signal: false,
        },
        FamilySpec {
            id: "fam.capped".into(),
            aggregation: Aggregation::CappedSum {
                cap: 60,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "fam.sum".into(),
            aggregation: Aggregation::Sum,
            is_weak_signal: false,
        },
    ];
    for idx in 0..8 {
        families.push(FamilySpec {
            id: format!("bg.weak.{idx}"),
            aggregation: Aggregation::Max,
            is_weak_signal: true,
        });
    }

    let mut rules = vec![
        // Same semantic group g.dup -> MAX
        make_rule(1, 25, "g.dup", "fam.max", RuleAction::Score),
        make_rule(2, 40, "g.dup", "fam.max", RuleAction::Score),
        make_rule(3, 40, "g.dup2", "fam.max", RuleAction::Score),
        // Correlated family fam.capped (cap=60)
        make_rule(10, 35, "g.cap.a", "fam.capped", RuleAction::Score),
        make_rule(11, 35, "g.cap.b", "fam.capped", RuleAction::Score),
        make_rule(12, 50, "g.cap.c", "fam.capped", RuleAction::Score),
        // Independent sum family fam.sum
        make_rule(20, 30, "g.sum.a", "fam.sum", RuleAction::Score),
        make_rule(21, 45, "g.sum.b", "fam.sum", RuleAction::Score),
        make_rule(22, 80, "g.sum.strong", "fam.sum", RuleAction::Score),
        // Observe-only rule must contribute 0
        make_rule(90, 90, "g.obs", "fam.sum", RuleAction::Monitor),
        // Hard block rule
        make_rule(99, 0, "g.hard", "fam.max", RuleAction::HardBlock),
    ];

    for idx in 0..8u32 {
        rules.push(make_rule(
            200 + idx,
            10,
            &format!("g.weak.{idx}"),
            &format!("bg.weak.{idx}"),
            RuleAction::Score,
        ));
    }

    for i in 0..extra_unhit_rules {
        let fam_id = format!("fam.unhit.{}", i % 10);
        if i < 10 {
            families.push(FamilySpec {
                id: fam_id.clone(),
                aggregation: Aggregation::Sum,
                is_weak_signal: false,
            });
        }
        rules.push(make_rule(
            10_000 + i as u32,
            75,
            &format!("g.unhit.{i}"),
            &fam_id,
            RuleAction::Score,
        ));
    }

    CompiledTopology::compile(TopologyManifest {
        schema_version: 1,
        group_and_family_version: "prop-v1".into(),
        weight_version: "w-v1".into(),
        weak_signal_budget: weak_budget,
        combinations_enabled: false,
        approved_scopes: vec![SCOPE_REQUEST.into()],
        families,
        rules,
        combinations: Vec::new(),
        combination_family_caps: Default::default(),
        compatible_view_groups: Vec::new(),
    })
    .unwrap()
}

fn eval_units(topo: &CompiledTopology, rule_ids: &[u32]) -> u64 {
    let mut agg = ScefAggregator::new(topo, 16);
    for &id in rule_ids {
        agg.record_finding(&make_finding(id)).unwrap();
    }
    agg.raw_units().unwrap()
}

proptest! {
    #![proptest_config(ProptestConfig::with_cases(128))]

    #[test]
    fn prop_unhit_rules_do_not_change_existing_raw_units(
        hits in proptest::collection::vec(prop::sample::select(vec![1u32, 2, 3, 10, 11, 12, 20, 21, 22, 90, 200, 201, 202]), 0..20),
        extra in 1usize..500,
    ) {
        let base = sample_topology(0, 20);
        let expanded = sample_topology(extra, 20);
        prop_assert_eq!(eval_units(&base, &hits), eval_units(&expanded, &hits));
    }

    #[test]
    fn prop_duplicate_same_evidence_is_idempotent(
        hits in proptest::collection::vec(prop::sample::select(vec![1u32, 2, 3, 10, 11, 20, 21, 200, 205]), 1..15),
        repeats in 2usize..8,
    ) {
        let topo = sample_topology(0, 20);
        let once = eval_units(&topo, &hits);
        let repeated: Vec<u32> = hits.iter().copied().cycle().take(hits.len() * repeats).collect();
        prop_assert_eq!(once, eval_units(&topo, &repeated));
    }

    #[test]
    fn prop_monotonic_in_weights_and_independent_positive_evidence(
        w_a in 1u64..=60,
        delta in 0u64..=40,
        extra_w in 0u64..=80,
    ) {
        let build = |wa: u64| {
            CompiledTopology::compile(TopologyManifest {
                schema_version: 1,
                group_and_family_version: "mono".into(),
                weight_version: "1".into(),
                weak_signal_budget: 20,
                combinations_enabled: false,
                approved_scopes: vec![SCOPE_REQUEST.into()],
                families: vec![
                    FamilySpec { id: "f1".into(), aggregation: Aggregation::Sum, is_weak_signal: false },
                    FamilySpec { id: "f2".into(), aggregation: Aggregation::Sum, is_weak_signal: false },
                ],
                rules: vec![
                    make_rule(1, wa, "g1", "f1", RuleAction::Score),
                    make_rule(2, extra_w, "g2", "f2", RuleAction::Score),
                ],
                combinations: Vec::new(),
                combination_family_caps: Default::default(),
                compatible_view_groups: Vec::new(),
            }).unwrap()
        };
        let t1 = build(w_a);
        let t2 = build(w_a + delta);
        let u1 = eval_units(&t1, &[1]);
        let u2 = eval_units(&t2, &[1]);
        let u3 = eval_units(&t2, &[1, 2]);
        prop_assert!(u2 >= u1);
        prop_assert!(u3 >= u2);
    }

    #[test]
    fn prop_order_permutation_and_parallel_merge_equivalence(
        hits in proptest::collection::vec(prop::sample::select(vec![1u32, 2, 3, 10, 11, 12, 20, 21, 22, 90, 200, 201, 202, 203]), 0..25),
        split_pct in 0usize..=100,
    ) {
        let topo = sample_topology(0, 20);
        let serial = eval_units(&topo, &hits);

        let mut rev = hits.clone();
        rev.reverse();
        prop_assert_eq!(serial, eval_units(&topo, &rev));

        let mid = (hits.len() * split_pct) / 100;
        let mut left = ScefAggregator::new(&topo, 16);
        let mut right = ScefAggregator::new(&topo, 16);
        for &id in &hits[..mid] {
            left.record_finding(&make_finding(id)).unwrap();
        }
        for &id in &hits[mid..] {
            right.record_finding(&make_finding(id)).unwrap();
        }
        left.merge(&right).unwrap();
        prop_assert_eq!(serial, left.raw_units().unwrap());
    }

    #[test]
    fn prop_weak_signal_count_never_exceeds_budget(
        group_count in 1usize..=400,
        budget in 0u64..=50,
    ) {
        let mut families = Vec::with_capacity(group_count);
        let mut rules = Vec::with_capacity(group_count);
        let mut hit_ids = Vec::with_capacity(group_count);
        for i in 0..group_count {
            let fam = format!("bg.{i}");
            families.push(FamilySpec {
                id: fam.clone(),
                aggregation: Aggregation::Max,
                is_weak_signal: true,
            });
            let id = 1 + i as u32;
            rules.push(make_rule(id, 15, &format!("g.{i}"), &fam, RuleAction::Score));
            hit_ids.push(id);
        }
        let topo = CompiledTopology::compile(TopologyManifest {
            schema_version: 1,
            group_and_family_version: "weak".into(),
            weight_version: "1".into(),
            weak_signal_budget: budget,
            combinations_enabled: false,
            approved_scopes: vec![SCOPE_REQUEST.into()],
            families,
            rules,
            combinations: Vec::new(),
            combination_family_caps: Default::default(),
            compatible_view_groups: Vec::new(),
        }).unwrap();
        let u = eval_units(&topo, &hit_ids);
        prop_assert!(u <= budget);
    }

    #[test]
    fn prop_raising_boundary_never_expands_block_set(
        u in 0u64..=300,
        b_low in 1u64..=150,
        delta in 0u64..=150,
    ) {
        let b_high = b_low + delta;
        if score_candidate(u, b_high) == Decision::Block {
            prop_assert_eq!(score_candidate(u, b_low), Decision::Block);
        }
    }

    #[test]
    fn prop_display_rounding_isolation_and_anchor_70_equivalence(
        u in 0u64..=500,
        b in 1u64..=200,
    ) {
        let scale = DisplayScale::ThresholdAnchor {
            anchor_score: 70.0,
            raw_block_boundary: b,
            scale_id: "anchor-70".into(),
        };
        let r = ScorePresenter::present(&scale, u, true).unwrap();
        let internal = score_candidate(u, b);
        if u >= b {
            prop_assert_eq!(internal, Decision::Block);
            prop_assert!(r >= 70.0 - 1e-12);
        } else {
            prop_assert_eq!(internal, Decision::Pass);
            prop_assert!(r < 70.0);
        }
        // Display formatting/rounding must never govern internal decision
        let rounded_r = r.round();
        if u < b && rounded_r >= 70.0 {
            prop_assert_eq!(score_candidate(u, b), Decision::Pass);
        }
    }
}

#[test]
fn equivalent_rule_split_or_merge_under_same_semantic_key_preserves_units() {
    let single = CompiledTopology::compile(TopologyManifest {
        schema_version: 1,
        group_and_family_version: "eq1".into(),
        weight_version: "1".into(),
        weak_signal_budget: 20,
        combinations_enabled: false,
        approved_scopes: vec![SCOPE_REQUEST.into()],
        families: vec![FamilySpec {
            id: "f".into(),
            aggregation: Aggregation::Sum,
            is_weak_signal: false,
        }],
        rules: vec![make_rule(1, 50, "sql.syntax", "f", RuleAction::Score)],
        combinations: Vec::new(),
        combination_family_caps: Default::default(),
        compatible_view_groups: Vec::new(),
    })
    .unwrap();

    let split = CompiledTopology::compile(TopologyManifest {
        schema_version: 1,
        group_and_family_version: "eq2".into(),
        weight_version: "1".into(),
        weak_signal_budget: 20,
        combinations_enabled: false,
        approved_scopes: vec![SCOPE_REQUEST.into()],
        families: vec![FamilySpec {
            id: "f".into(),
            aggregation: Aggregation::Sum,
            is_weak_signal: false,
        }],
        rules: vec![
            make_rule(101, 50, "sql.syntax", "f", RuleAction::Score),
            make_rule(102, 50, "sql.syntax", "f", RuleAction::Score),
        ],
        combinations: Vec::new(),
        combination_family_caps: Default::default(),
        compatible_view_groups: Vec::new(),
    })
    .unwrap();

    assert_eq!(eval_units(&single, &[1]), eval_units(&split, &[101, 102]));
}

#[test]
fn topology_and_protection_compiler_enforces_invariants_and_standalone_consistency() {
    let topo = Arc::new(sample_topology(0, 20));
    let patterns = vec![ProtectedPattern {
        id: "p.three".into(),
        policy_id: "default".into(),
        required_groups: vec![
            RequiredGroup {
                semantic_id: "g.sum.a".into(),
                scope_id: SCOPE_REQUEST.into(),
                min_units: 30,
            },
            RequiredGroup {
                semantic_id: "g.sum.b".into(),
                scope_id: SCOPE_REQUEST.into(),
                min_units: 45,
            },
        ],
        required_relation: PatternRelation::RequestCooccurrence,
        required_action: Decision::Block,
    }];

    // Valid feasible interval [70, 75]
    let compiled =
        ProtectionCompiler::compile_and_verify(&topo, &patterns, Some(72), Some(70)).unwrap();
    assert_eq!(compiled.pattern_lower_bounds["p.three"], 75);
    assert_eq!(compiled.b_protect, Some(75));
    assert_eq!(compiled.feasible_interval, Some((70, 75)));

    // Compiler standalone contributions must equal runtime ScefAggregator for every scoring rule
    for report in &compiled.standalone_contributions {
        let runtime = eval_units(&topo, &[report.rule_id]);
        assert_eq!(report.effective_standalone_units, runtime);
    }

    // Empty feasible interval (min_np = 80 > b_protect = 75) must reject publish
    let infeasible = ProtectionCompiler::compile_and_verify(&topo, &patterns, Some(80), Some(80));
    assert!(matches!(
        infeasible,
        Err(SecurityError::InfeasibleProtectionBoundary { .. })
    ));

    // Unreachable pattern (min_units 99 > max weight 30 in g.sum.a) must fail
    let unreachable = ProtectionCompiler::compile_and_verify(
        &topo,
        &[ProtectedPattern {
            id: "p.bad".into(),
            policy_id: "default".into(),
            required_groups: vec![RequiredGroup {
                semantic_id: "g.sum.a".into(),
                scope_id: SCOPE_REQUEST.into(),
                min_units: 99,
            }],
            required_relation: PatternRelation::RequestCooccurrence,
            required_action: Decision::Block,
        }],
        Some(70),
        None,
    );
    assert!(matches!(
        unreachable,
        Err(SecurityError::UnreachableProtectedPattern { .. })
    ));

    // Zero boundary rejected
    assert!(matches!(
        ProtectionCompiler::compile_and_verify(&topo, &[], Some(0), None),
        Err(SecurityError::ZeroBlockBoundary)
    ));

    // Conflicting semantic group -> family assignment rejected
    let conflict = CompiledTopology::compile(TopologyManifest {
        schema_version: 1,
        group_and_family_version: "bad".into(),
        weight_version: "1".into(),
        weak_signal_budget: 20,
        combinations_enabled: false,
        approved_scopes: vec![SCOPE_REQUEST.into()],
        families: vec![
            FamilySpec {
                id: "f1".into(),
                aggregation: Aggregation::Max,
                is_weak_signal: false,
            },
            FamilySpec {
                id: "f2".into(),
                aggregation: Aggregation::Max,
                is_weak_signal: false,
            },
        ],
        rules: vec![
            make_rule(1, 50, "shared.group", "f1", RuleAction::Score),
            make_rule(2, 50, "shared.group", "f2", RuleAction::Score),
        ],
        combinations: Vec::new(),
        combination_family_caps: Default::default(),
        compatible_view_groups: Vec::new(),
    });
    assert!(matches!(
        conflict,
        Err(SecurityError::ConflictingSemanticGroupFamily { .. })
    ));

    // Unvalidated enforce snapshot rejected when require_validated_snapshot_for_enforce = true
    let unvalidated = PolicySnapshot::compile(PolicySnapshotSpec {
        snapshot_id: "s1".into(),
        policy_id: "p1".into(),
        protection_contract_version: "v1".into(),
        mode: Mode::Enforce,
        calibration_status: CalibrationStatus::Uncalibrated,
        require_validated_snapshot_for_enforce: true,
        raw_block_boundary: Some(70),
        min_np_boundary: None,
        display_scale: DisplayScale::Disabled,
        failure_policy: FailurePolicy::bounded_partial_degradation(),
        inspection_capability: InspectionCapability::BufferedFull,
        max_instances_per_group: 16,
        topology: Arc::clone(&topo),
        protected_patterns: Vec::new(),
    });
    assert!(matches!(
        unvalidated,
        Err(SecurityError::EnforceRequiresValidatedSnapshot(_))
    ));
}

#[test]
fn failure_states_early_block_and_strategy_pattern_swappability_work() {
    let topo = Arc::new(sample_topology(0, 20));
    let snapshot = PolicySnapshot::compile(PolicySnapshotSpec {
        snapshot_id: "snap-1".into(),
        policy_id: "strict-api".into(),
        protection_contract_version: "v1".into(),
        mode: Mode::Enforce,
        calibration_status: CalibrationStatus::ValidatedGlobal,
        require_validated_snapshot_for_enforce: true,
        raw_block_boundary: Some(70),
        min_np_boundary: Some(70),
        display_scale: DisplayScale::ThresholdAnchor {
            anchor_score: 70.0,
            raw_block_boundary: 70,
            scale_id: "anchor-70-v1".into(),
        },
        failure_policy: FailurePolicy {
            partial: FailureAction::EvaluatePartialThenAllow,
            unsupported: FailureAction::EvaluatePartialThenAllow,
            timeout: FailureAction::FailClosed,
            failed: FailureAction::FailClosed,
        },
        inspection_capability: InspectionCapability::BufferedFull,
        max_instances_per_group: 16,
        topology: Arc::clone(&topo),
        protected_patterns: Vec::new(),
    })
    .unwrap();

    // Timeout never produces a silent 0-score pass under FailClosed policy
    let timeout_out = EngineInspectionOutput {
        status: InspectionStatus::Timeout,
        failure_reason: Some(InspectionFailureReason::BudgetExceeded),
        findings: Vec::new(),
        hard_block_rule_ids: Vec::new(),
        findings_truncated: false,
    };
    let res = PolicyEvaluator::evaluate(&snapshot, &timeout_out, None).unwrap();
    assert_eq!(res.actual_action, Decision::Block);
    assert_eq!(res.decision_branch, DecisionBranch::FailurePolicy);
    assert!(!res.score_complete);
    assert!(res.display_score.is_none());
    assert_eq!(res.audit.inspection_status, "timeout");
    assert_eq!(
        res.audit.inspection_failure_reason.as_deref(),
        Some("budget_exceeded")
    );

    // Partial below boundary allows with score_complete = false and no display_score
    let partial_low = EngineInspectionOutput {
        status: InspectionStatus::Partial,
        failure_reason: Some(InspectionFailureReason::BodyTruncated),
        findings: vec![make_finding(1)],
        hard_block_rule_ids: Vec::new(),
        findings_truncated: false,
    };
    let res_low = PolicyEvaluator::evaluate(&snapshot, &partial_low, None).unwrap();
    assert_eq!(res_low.actual_action, Decision::Pass);
    assert!(!res_low.score_complete);
    assert!(res_low.display_score.is_none());
    assert_eq!(res_low.raw_units, 25);

    // Early block allowed only when failure_policy won't soften Block into Pass
    assert!(PolicyEvaluator::can_early_block(&snapshot, 75, false));
    assert!(!PolicyEvaluator::can_early_block(&snapshot, 75, true));
    assert!(!PolicyEvaluator::can_early_block(&snapshot, 60, false));

    // Strategy pattern registry + CompositeEngine combining independent detectors
    let engine_a = Arc::new(FixtureEngine::with_patterns(vec![FixturePattern {
        rule_id: 20,
        needle: "bad_alpha".into(),
        logical_field: Some("ARGS:a".into()),
        hard_block: false,
    }]));
    let engine_b = Arc::new(FixtureEngine::with_patterns(vec![FixturePattern {
        rule_id: 21,
        needle: "bad_beta".into(),
        logical_field: Some("ARGS:b".into()),
        hard_block: false,
    }]));

    let mut registry = EngineRegistry::new();
    registry.register(engine_a.clone());
    registry.register(engine_b.clone());
    assert_eq!(registry.registered_ids(), vec!["fixture"]);

    let composite = CompositeEngine::new(vec![engine_a, engine_b]);
    let compiled = composite
        .compile(&CompiledEngineSpec {
            active_rule_ids: BTreeSet::from([20, 21]),
            hard_block_rule_ids: BTreeSet::new(),
            engine_options: Default::default(),
        })
        .unwrap();
    let headers = http::HeaderMap::new();
    let req = SecurityRequest {
        method: "POST",
        host: "example.test",
        authority: "example.test",
        path: "/submit",
        query: "a=bad_alpha",
        remote_addr: "192.0.2.1",
        headers: &headers,
        version: http::Version::HTTP_2,
        https: true,
        trusted_https: false,
        body: Some(b"b=bad_beta"),
        body_truncated_by_proxy: false,
        ignored_cookie_names: &[],
    };
    let norm = NormalizedRequest::prepare(&req, InspectionPhase::FullRequest, 65536, false);
    let out = compiled
        .inspect(
            &norm,
            InspectionPhase::FullRequest,
            &InspectionBudget::default(),
        )
        .unwrap();
    let combined_res = PolicyEvaluator::evaluate(&snapshot, &out, None).unwrap();
    assert_eq!(combined_res.actual_action, Decision::Block);
    assert_eq!(combined_res.raw_units, 75);
    assert_eq!(combined_res.decision_branch, DecisionBranch::Scoring);

    // Monitor mode records candidate Block while keeping actual Pass
    let monitor_snap = PolicySnapshot::compile(PolicySnapshotSpec {
        snapshot_id: "snap-mon".into(),
        policy_id: "monitor-default".into(),
        protection_contract_version: "v1".into(),
        mode: Mode::Monitor,
        calibration_status: CalibrationStatus::Uncalibrated,
        require_validated_snapshot_for_enforce: true,
        raw_block_boundary: Some(70),
        min_np_boundary: None,
        display_scale: DisplayScale::ThresholdAnchor {
            anchor_score: 70.0,
            raw_block_boundary: 70,
            scale_id: "anchor-70-v1".into(),
        },
        failure_policy: FailurePolicy::bounded_partial_degradation(),
        inspection_capability: InspectionCapability::BufferedFull,
        max_instances_per_group: 16,
        topology: topo,
        protected_patterns: Vec::new(),
    })
    .unwrap();
    let mon_res = PolicyEvaluator::evaluate(&monitor_snap, &out, None).unwrap();
    assert_eq!(mon_res.candidate_decision, Decision::Block);
    assert_eq!(mon_res.actual_action, Decision::Pass);
    assert_eq!(mon_res.audit.decision_reason, "monitor_mode");
}

#[test]
fn captures_and_redacts_text_omits_binary_and_compressed_and_truncates_large_bodies() {
    use http::header::{CONTENT_ENCODING, CONTENT_TYPE};
    use http::{HeaderMap, Method, Uri, Version};

    let mut headers = HeaderMap::new();
    headers.insert(
        CONTENT_TYPE,
        http::HeaderValue::from_static("application/problem+json"),
    );
    let uri: Uri = "/v1/chat?api_key=secret-q".parse().unwrap();
    let preview = capture_request_preview(
        &Method::POST,
        &uri,
        Version::HTTP_11,
        &headers,
        br#"{"password":"top-secret","message":"hello"}"#,
        true,
    );
    assert!(!preview.body_omitted);
    assert!(!preview.truncated);
    assert!(preview.message.contains("api_key=[REDACTED]"));
    assert!(preview.message.contains("\"password\":\"[REDACTED]\""));

    let mut bin_headers = HeaderMap::new();
    bin_headers.insert(
        CONTENT_TYPE,
        http::HeaderValue::from_static("application/octet-stream"),
    );
    let bin_uri: Uri = "/upload".parse().unwrap();
    let bin_preview = capture_request_preview(
        &Method::POST,
        &bin_uri,
        Version::HTTP_11,
        &bin_headers,
        b"\x89PNG\r\n\x1a\n\x00\x00",
        true,
    );
    assert!(bin_preview.body_omitted);
    assert!(!bin_preview.truncated);

    let mut gz_headers = HeaderMap::new();
    gz_headers.insert(
        CONTENT_TYPE,
        http::HeaderValue::from_static("application/json"),
    );
    gz_headers.insert(CONTENT_ENCODING, http::HeaderValue::from_static("gzip"));
    let gz_preview = capture_request_preview(
        &Method::POST,
        &uri,
        Version::HTTP_2,
        &gz_headers,
        b"\x1f\x8b\x08\x00",
        true,
    );
    assert!(gz_preview.body_omitted);

    let big = serde_json::json!({ "message": "a".repeat(12 * 1024) })
        .to_string()
        .into_bytes();
    let big_preview =
        capture_request_preview(&Method::POST, &uri, Version::HTTP_11, &headers, &big, true);
    assert!(big_preview.truncated);
    assert!(!big_preview.body_omitted);
    assert!(big_preview.message.len() <= 8 * 1024);

    let _ = HashMap::<String, String>::new();
}

#[test]
fn instance_capping_preserves_complete_when_combinations_disabled_and_honors_topology_hard_block() {
    let build_topo = |combinations_enabled: bool| {
        Arc::new(
            CompiledTopology::compile(TopologyManifest {
                schema_version: 1,
                group_and_family_version: "inst-cap".into(),
                weight_version: "1".into(),
                weak_signal_budget: 20,
                combinations_enabled,
                approved_scopes: vec![SCOPE_REQUEST.into()],
                families: vec![FamilySpec {
                    id: "f".into(),
                    aggregation: Aggregation::Sum,
                    is_weak_signal: false,
                }],
                rules: vec![
                    make_rule(1, 35, "g.many", "f", RuleAction::Score),
                    make_rule(2, 0, "g.hb", "f", RuleAction::HardBlock),
                    make_rule(3, 80, "g.mon", "f", RuleAction::Monitor),
                ],
                combinations: Vec::new(),
                combination_family_caps: Default::default(),
                compatible_view_groups: Vec::new(),
            })
            .unwrap(),
        )
    };

    let make_snap = |topo: Arc<CompiledTopology>| {
        PolicySnapshot::compile(PolicySnapshotSpec {
            snapshot_id: "s-cap".into(),
            policy_id: "p-cap".into(),
            protection_contract_version: "v1".into(),
            mode: Mode::Enforce,
            calibration_status: CalibrationStatus::ValidatedGlobal,
            require_validated_snapshot_for_enforce: true,
            raw_block_boundary: Some(70),
            min_np_boundary: Some(70),
            display_scale: DisplayScale::ThresholdAnchor {
                anchor_score: 70.0,
                raw_block_boundary: 70,
                scale_id: "anchor-70-v1".into(),
            },
            failure_policy: FailurePolicy::bounded_partial_degradation(),
            inspection_capability: InspectionCapability::BufferedFull,
            max_instances_per_group: 4,
            topology: topo,
            protected_patterns: Vec::new(),
        })
        .unwrap()
    };

    let duplicate_findings = EngineInspectionOutput {
        status: InspectionStatus::Complete,
        failure_reason: None,
        findings: (0..6).map(|_| make_finding(1)).collect(),
        hard_block_rule_ids: Vec::new(),
        findings_truncated: false,
    };
    let dup_p2 =
        PolicyEvaluator::evaluate(&make_snap(build_topo(true)), &duplicate_findings, None).unwrap();
    assert_eq!(dup_p2.audit.inspection_status, "complete");
    assert!(dup_p2.score_complete);

    let many_findings = EngineInspectionOutput {
        status: InspectionStatus::Complete,
        failure_reason: None,
        findings: (0..6)
            .map(|idx| RawFinding {
                logical_field: Some(format!("ARGS:p{idx}")),
                ..make_finding(1)
            })
            .collect(),
        hard_block_rule_ids: Vec::new(),
        findings_truncated: false,
    };

    // When combinations_enabled = false, >max_instances_per_group metadata truncation keeps Complete.
    let res_p0 =
        PolicyEvaluator::evaluate(&make_snap(build_topo(false)), &many_findings, None).unwrap();
    assert_eq!(res_p0.audit.inspection_status, "complete");
    assert!(res_p0.score_complete);
    assert_eq!(res_p0.raw_units, 35);

    // When combinations_enabled = true, instance truncation marks Partial(TruncatedInstances).
    let res_p2 =
        PolicyEvaluator::evaluate(&make_snap(build_topo(true)), &many_findings, None).unwrap();
    assert_eq!(res_p2.audit.inspection_status, "partial");
    assert_eq!(
        res_p2.audit.inspection_failure_reason.as_deref(),
        Some("truncated_instances")
    );
    assert!(!res_p2.score_complete);

    // Topology-level RuleAction::HardBlock triggers HardBlock branch even without engine hard_block_rule_ids,
    // while RuleAction::Monitor prevents hard-block even if engine flagged hard_block_rule_ids.
    let snap = make_snap(build_topo(false));
    let hb_out = EngineInspectionOutput {
        status: InspectionStatus::Complete,
        failure_reason: None,
        findings: vec![make_finding(2)],
        hard_block_rule_ids: Vec::new(),
        findings_truncated: false,
    };
    let hb_res = PolicyEvaluator::evaluate(&snap, &hb_out, None).unwrap();
    assert_eq!(hb_res.actual_action, Decision::Block);
    assert_eq!(hb_res.decision_branch, DecisionBranch::HardBlock);

    let mon_hb_out = EngineInspectionOutput {
        status: InspectionStatus::Complete,
        failure_reason: None,
        findings: vec![make_finding(3)],
        hard_block_rule_ids: vec![3],
        findings_truncated: false,
    };
    let mon_res = PolicyEvaluator::evaluate(&snap, &mon_hb_out, None).unwrap();
    assert_eq!(mon_res.actual_action, Decision::Pass);
    assert_eq!(mon_res.decision_branch, DecisionBranch::DefaultPass);
}

#[test]
fn l4_combinations_enforce_positive_relations_family_caps_and_p0_p1_isolation() {
    let build = |combinations_enabled: bool| {
        let mut caps = BTreeMap::new();
        caps.insert("cf.sqli".into(), 25_u64);
        CompiledTopology::compile(TopologyManifest {
            schema_version: 1,
            group_and_family_version: "p2-l4-v1".into(),
            weight_version: "1".into(),
            weak_signal_budget: 20,
            combinations_enabled,
            approved_scopes: vec![SCOPE_REQUEST.into()],
            families: vec![FamilySpec {
                id: "f.sqli".into(),
                aggregation: Aggregation::Sum,
                is_weak_signal: false,
            }],
            rules: vec![
                make_rule(1, 20, "g.kw", "f.sqli", RuleAction::Score),
                make_rule(2, 20, "g.op", "f.sqli", RuleAction::Score),
                make_rule(3, 15, "g.lit", "f.sqli", RuleAction::Score),
            ],
            combinations: vec![
                CombinationRuleSpec {
                    id: "c.same_field".into(),
                    combination_family: "cf.sqli".into(),
                    required_semantic_groups: vec!["g.kw".into(), "g.op".into()],
                    relation: CombinationRelation::SameLogicalField,
                    boost: 15,
                },
                CombinationRuleSpec {
                    id: "c.compat_view".into(),
                    combination_family: "cf.sqli".into(),
                    required_semantic_groups: vec!["g.kw".into(), "g.lit".into()],
                    relation: CombinationRelation::CompatibleView,
                    boost: 15,
                },
                CombinationRuleSpec {
                    id: "c.ordered".into(),
                    combination_family: "cf.ordered".into(),
                    required_semantic_groups: vec!["g.kw".into(), "g.op".into(), "g.lit".into()],
                    relation: CombinationRelation::OrderedPosition,
                    boost: 20,
                },
            ],
            combination_family_caps: caps,
            compatible_view_groups: vec![vec!["raw_query".into(), "decoded_query".into()]],
        })
        .unwrap()
    };

    let topo_off = build(false);
    let topo_on = build(true);

    let f_kw = RawFinding {
        engine_id: "fixture".into(),
        rule_id: 1,
        logical_field: Some("ARGS:id".into()),
        view_id: Some("raw_query".into()),
        position: Some((2, 7)),
        summary: None,
        phase: InspectionPhase::FullRequest,
    };
    let f_op_reversed = RawFinding {
        engine_id: "fixture".into(),
        rule_id: 2,
        logical_field: Some("ARGS:other".into()),
        view_id: Some("raw_query".into()),
        position: Some((0, 2)),
        summary: None,
        phase: InspectionPhase::FullRequest,
    };
    let f_lit_wrong_view = RawFinding {
        engine_id: "fixture".into(),
        rule_id: 3,
        logical_field: Some("ARGS:id".into()),
        view_id: Some("body".into()),
        position: Some((12, 16)),
        summary: None,
        phase: InspectionPhase::FullRequest,
    };

    // Negative cases: different logical fields, incompatible views, and out-of-order position => B=0.
    let mut agg_neg = ScefAggregator::new(&topo_on, 16);
    agg_neg.record_finding(&f_kw).unwrap();
    agg_neg.record_finding(&f_op_reversed).unwrap();
    agg_neg.record_finding(&f_lit_wrong_view).unwrap();
    assert_eq!(agg_neg.combination_boost(), 0);
    assert_eq!(agg_neg.raw_units().unwrap(), 55);

    // Positive witness added monolithically flips all three combinations ON:
    // cf.sqli raw boost = 15 + 15 = 30, capped to B_j = 25;
    // cf.ordered = 20; total B = 45, total U = 55 + 45 = 100.
    let f_op_match = RawFinding {
        engine_id: "fixture".into(),
        rule_id: 2,
        logical_field: Some("ARGS:id".into()),
        view_id: Some("decoded_query".into()),
        position: Some((7, 10)),
        summary: None,
        phase: InspectionPhase::FullRequest,
    };
    let f_lit_match = RawFinding {
        engine_id: "fixture".into(),
        rule_id: 3,
        logical_field: Some("ARGS:id".into()),
        view_id: Some("decoded_query".into()),
        position: Some((10, 15)),
        summary: None,
        phase: InspectionPhase::FullRequest,
    };

    // P0/P1 stays B=0 even when all L4 witnesses are present.
    let mut agg_off = ScefAggregator::new(&topo_off, 16);
    for f in [&f_kw, &f_op_match, &f_lit_match] {
        agg_off.record_finding(f).unwrap();
    }
    assert_eq!(agg_off.combination_boost(), 0);
    assert_eq!(agg_off.raw_units().unwrap(), 55);

    // P2 serial vs reverse vs parallel merge equivalence
    let mut agg_on = agg_neg.clone();
    agg_on.record_finding(&f_op_match).unwrap();
    agg_on.record_finding(&f_lit_match).unwrap();
    assert_eq!(agg_on.combination_boost(), 45);
    assert_eq!(agg_on.raw_units().unwrap(), 100);

    let mut left = ScefAggregator::new(&topo_on, 16);
    left.record_finding(&f_lit_match).unwrap();
    left.record_finding(&f_lit_wrong_view).unwrap();
    let mut right = ScefAggregator::new(&topo_on, 16);
    right.record_finding(&f_op_match).unwrap();
    right.record_finding(&f_op_reversed).unwrap();
    right.record_finding(&f_kw).unwrap();
    left.merge(&right).unwrap();
    assert_eq!(left.combination_boost(), 45);
    assert_eq!(left.raw_units().unwrap(), 100);
}

proptest! {
    #![proptest_config(ProptestConfig::with_cases(64))]

    #[test]
    fn prop_l4_combinations_preserve_monotonicity_permutation_and_merge(
        extra in proptest::collection::vec((1u32..=3, 0usize..=2, 0usize..=2, 0usize..=20), 0..8),
    ) {
        let topo = CompiledTopology::compile(TopologyManifest {
            schema_version: 1,
            group_and_family_version: "p2-prop".into(),
            weight_version: "1".into(),
            weak_signal_budget: 20,
            combinations_enabled: true,
            approved_scopes: vec![SCOPE_REQUEST.into()],
            families: vec![FamilySpec {
                id: "f".into(),
                aggregation: Aggregation::Sum,
                is_weak_signal: false,
            }],
            rules: vec![
                make_rule(1, 10, "g1", "f", RuleAction::Score),
                make_rule(2, 10, "g2", "f", RuleAction::Score),
                make_rule(3, 10, "g3", "f", RuleAction::Score),
            ],
            combinations: vec![
                CombinationRuleSpec {
                    id: "c.field".into(),
                    combination_family: "cf.a".into(),
                    required_semantic_groups: vec!["g1".into(), "g2".into()],
                    relation: CombinationRelation::SameLogicalField,
                    boost: 12,
                },
                CombinationRuleSpec {
                    id: "c.order".into(),
                    combination_family: "cf.b".into(),
                    required_semantic_groups: vec!["g1".into(), "g2".into(), "g3".into()],
                    relation: CombinationRelation::OrderedPosition,
                    boost: 18,
                },
            ],
            combination_family_caps: BTreeMap::from([("cf.a".into(), 12)]),
            compatible_view_groups: vec![vec!["v0".into(), "v1".into()]],
        })
        .unwrap();

        let base = vec![
            RawFinding {
                engine_id: "fixture".into(),
                rule_id: 1,
                logical_field: Some("f0".into()),
                view_id: Some("v0".into()),
                position: Some((0, 3)),
                summary: None,
                phase: InspectionPhase::FullRequest,
            },
            RawFinding {
                engine_id: "fixture".into(),
                rule_id: 2,
                logical_field: Some("f0".into()),
                view_id: Some("v1".into()),
                position: Some((3, 6)),
                summary: None,
                phase: InspectionPhase::FullRequest,
            },
        ];
        let mut agg_base = ScefAggregator::new(&topo, 16);
        for f in &base {
            agg_base.record_finding(f).unwrap();
        }

        let mut all = base;
        for (rule_id, field_idx, view_idx, pos) in extra {
            all.push(RawFinding {
                engine_id: "fixture".into(),
                rule_id,
                logical_field: Some(format!("f{field_idx}")),
                view_id: Some(format!("v{view_idx}")),
                position: Some((pos, pos + 2)),
                summary: None,
                phase: InspectionPhase::FullRequest,
            });
        }

        let mut fwd = ScefAggregator::new(&topo, 16);
        let mut rev = ScefAggregator::new(&topo, 16);
        for f in &all {
            fwd.record_finding(f).unwrap();
        }
        for f in all.iter().rev() {
            rev.record_finding(f).unwrap();
        }
        let mid = all.len() / 2;
        let mut s1 = ScefAggregator::new(&topo, 16);
        let mut s2 = ScefAggregator::new(&topo, 16);
        for f in &all[..mid] {
            s1.record_finding(f).unwrap();
        }
        for f in &all[mid..] {
            s2.record_finding(f).unwrap();
        }
        s1.merge(&s2).unwrap();

        prop_assert!(fwd.raw_units().unwrap() >= agg_base.raw_units().unwrap());
        prop_assert!(fwd.combination_boost() >= agg_base.combination_boost());
        prop_assert_eq!(fwd.raw_units().unwrap(), rev.raw_units().unwrap());
        prop_assert_eq!(fwd.combination_boost(), rev.combination_boost());
        prop_assert_eq!(fwd.raw_units().unwrap(), s1.raw_units().unwrap());
        prop_assert_eq!(fwd.combination_boost(), s1.combination_boost());
    }
}
