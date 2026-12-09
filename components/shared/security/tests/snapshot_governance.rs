use openflare_security::scoring::{
    Aggregation, CalibrationStatus, Decision, DisplayScale, FailurePolicy, FamilySpec, Mode,
    PatternRelation, ProtectedPattern, RequiredGroup, RuleAction, RuleSource, RuleSpec, Severity,
    TopologyManifest, Confidence, SCOPE_REQUEST,
};
use openflare_security::{
    InspectionCapability, PolicySnapshotPayload, ResourceLimits, ResourceLimitsSpec,
    RollbackAuthorization, SignedPolicySnapshot, SnapshotProvenance, SnapshotRegistry,
    SnapshotVerifyKey, SnapshotVerifyKeyRing,
};

fn complete_provenance() -> SnapshotProvenance {
    SnapshotProvenance {
        engine_version: "zentinel-modsec-0.17.0".into(),
        parser_version: "libmodsecurity-3.0.13".into(),
        pingora_dependency_version: "0.9.1".into(),
        adapter_version: "openflare-edge-0.1.3".into(),
        route_and_rewrite_version: "routes-v12".into(),
        backend_semantics_version: "backend-v3".into(),
        ruleset_version: "crs-4.3.0".into(),
        evidence_schema_version: "scef-2.1".into(),
        group_and_family_version: "families-v4".into(),
        weight_version: "weights-v7".into(),
        exclusions_version: "exclusions-v2".into(),
        calibration_version: "np-calib-2026-12".into(),
        protection_contract_version: "approved-patterns-v1".into(),
        acceptance_plan_version: "plan-v5".into(),
        acceptance_result_id: "accept-run-901".into(),
        policy_version: "balanced-default-v3".into(),
        display_scale_version: "anchor-70-v3".into(),
        resource_limits_version: "limits-v2".into(),
        failure_policy_version: "failure-v1".into(),
    }
}

fn sample_topology() -> TopologyManifest {
    TopologyManifest {
        schema_version: 1,
        group_and_family_version: "families-v4".into(),
        weight_version: "weights-v7".into(),
        weak_signal_budget: 20,
        combinations_enabled: false,
        approved_scopes: vec![SCOPE_REQUEST.into()],
        families: vec![
            FamilySpec {
                id: "sql.structure".into(),
                aggregation: Aggregation::Max,
                is_weak_signal: false,
            },
            FamilySpec {
                id: "sql.context".into(),
                aggregation: Aggregation::Max,
                is_weak_signal: false,
            },
        ],
        rules: vec![
            RuleSpec {
                id: 942100,
                revision: 1,
                category: "sql_injection".into(),
                message: "sqli structure".into(),
                paranoia: Some(1),
                essential: true,
                balanced: true,
                severity: Severity::Critical,
                confidence: Confidence::High,
                weight: 50,
                semantic_group: "sqli.tautology".into(),
                family: "sql.structure".into(),
                scope: SCOPE_REQUEST.into(),
                action: RuleAction::Score,
                source: RuleSource::Managed,
            },
            RuleSpec {
                id: 942200,
                revision: 1,
                category: "sql_injection".into(),
                message: "sqli comment".into(),
                paranoia: Some(1),
                essential: false,
                balanced: true,
                severity: Severity::Error,
                confidence: Confidence::Medium,
                weight: 25,
                semantic_group: "sqli.comment".into(),
                family: "sql.context".into(),
                scope: SCOPE_REQUEST.into(),
                action: RuleAction::Score,
                source: RuleSource::Managed,
            },
        ],
        combinations: Vec::new(),
        combination_family_caps: Default::default(),
        compatible_view_groups: Vec::new(),
    }
}

fn sample_payload(
    snapshot_id: &str,
    sequence: u64,
    mode: Mode,
    calibration_status: CalibrationStatus,
) -> PolicySnapshotPayload {
    PolicySnapshotPayload {
        schema_version: 1,
        snapshot_id: snapshot_id.into(),
        policy_id: "balanced-default".into(),
        sequence,
        issued_at_unix: 1_700_000_000 + sequence as i64,
        expires_at_unix: Some(1_800_000_000),
        provenance: complete_provenance(),
        mode,
        calibration_status,
        require_validated_snapshot_for_enforce: true,
        raw_block_boundary: Some(70),
        min_np_boundary: Some(70),
        display_scale: DisplayScale::ThresholdAnchor {
            anchor_score: 70.0,
            raw_block_boundary: 70,
            scale_id: "anchor-70-v3".into(),
        },
        failure_policy: FailurePolicy::bounded_partial_degradation(),
        inspection_capability: InspectionCapability::BufferedFull,
        max_instances_per_group: 16,
        topology: sample_topology(),
        protected_patterns: vec![ProtectedPattern {
            id: "sqli-pair".into(),
            policy_id: "balanced-default".into(),
            required_groups: vec![
                RequiredGroup {
                    semantic_id: "sqli.tautology".into(),
                    scope_id: SCOPE_REQUEST.into(),
                    min_units: 50,
                },
                RequiredGroup {
                    semantic_id: "sqli.comment".into(),
                    scope_id: SCOPE_REQUEST.into(),
                    min_units: 25,
                },
            ],
            required_relation: PatternRelation::RequestCooccurrence,
            required_action: Decision::Block,
        }],
        resource_limits: ResourceLimitsSpec::from(&ResourceLimits::default()),
    }
}

#[test]
fn signed_snapshot_enforces_ed25519_hmac_provenance_expiry_and_calibration_gates() {
    let seed = [42_u8; 32];
    let p1 = sample_payload("snap-v1", 1, Mode::Enforce, CalibrationStatus::ValidatedGlobal);
    let (mut signed_ed, ed_pub) = SignedPolicySnapshot::sign_ed25519(p1, "ed-k1", &seed).unwrap();
    let mut ring = SnapshotVerifyKeyRing::new();
    ring.insert("ed-k1", ed_pub);

    // Valid snapshot verifies and compiles cleanly.
    let compiled = signed_ed.verify_and_compile(&ring, 1_750_000_000).unwrap();
    assert_eq!(compiled.snapshot_id(), "snap-v1");
    assert_eq!(compiled.provenance().acceptance_result_id, "accept-run-901");

    // Expired snapshot rejected.
    assert!(signed_ed.verify_and_compile(&ring, 1_850_000_001).is_err());

    // Tampering any payload field breaks digest/signature verification BEFORE compilation.
    signed_ed.payload.raw_block_boundary = Some(10);
    assert!(signed_ed.verify_and_compile(&ring, 1_750_000_000).is_err());

    // Empty provenance field (e.g. pingora_dependency_version) rejected even if validly signed!
    let mut p_missing = sample_payload("snap-missing", 2, Mode::Enforce, CalibrationStatus::ValidatedGlobal);
    p_missing.provenance.pingora_dependency_version = "  ".into();
    let (signed_missing, _) = SignedPolicySnapshot::sign_ed25519(p_missing, "ed-k1", &seed).unwrap();
    assert!(signed_missing.verify_and_compile(&ring, 1_750_000_000).is_err());

    // Enforce mode blocked when uncalibrated even with valid HMAC signature!
    let secret = b"control-plane-hmac-secret-32byte";
    ring.insert(
        "hmac-k1",
        SnapshotVerifyKey::HmacSha256 {
            secret_hex: hex::encode(secret),
        },
    );
    let p_uncal = sample_payload(
        "snap-uncal",
        3,
        Mode::Enforce,
        CalibrationStatus::UncalibratedLocal,
    );
    let signed_uncal = SignedPolicySnapshot::sign_hmac(p_uncal, "hmac-k1", secret).unwrap();
    assert!(signed_uncal.verify_and_compile(&ring, 1_750_000_000).is_err());
}

#[test]
fn registry_atomic_switch_shadow_staging_anti_rollback_and_authorized_rollback() {
    let secret = b"registry-hmac-signing-key-32byte";
    let mut ring = SnapshotVerifyKeyRing::new();
    ring.insert(
        "hmac-k1",
        SnapshotVerifyKey::HmacSha256 {
            secret_hex: hex::encode(secret),
        },
    );

    let registry = SnapshotRegistry::new();
    let s1 = SignedPolicySnapshot::sign_hmac(
        sample_payload("snap-1", 10, Mode::Enforce, CalibrationStatus::ValidatedGlobal),
        "hmac-k1",
        secret,
    )
    .unwrap();
    let s2 = SignedPolicySnapshot::sign_hmac(
        sample_payload("snap-2", 11, Mode::Enforce, CalibrationStatus::ValidatedGlobal),
        "hmac-k1",
        secret,
    )
    .unwrap();

    // Activate v1 then v2 atomically.
    registry.switch(&s1, &ring, 1_750_000_000).unwrap();
    assert_eq!(registry.current().unwrap().snapshot_id(), "snap-1");
    registry.switch(&s2, &ring, 1_750_000_000).unwrap();
    assert_eq!(registry.current().unwrap().snapshot_id(), "snap-2");

    // Unauthorized downgrade replay of v1 via `switch` is rejected.
    assert!(registry.switch(&s1, &ring, 1_750_000_000).is_err());
    assert_eq!(registry.current().unwrap().snapshot_id(), "snap-2");

    // Shadow candidate MUST carry Mode::Monitor; Enforce shadow is rejected.
    assert!(registry.stage_shadow(&s2, &ring, 1_750_000_000).is_err());
    let s_shadow = SignedPolicySnapshot::sign_hmac(
        sample_payload("snap-shadow-3", 12, Mode::Monitor, CalibrationStatus::UncalibratedLocal),
        "hmac-k1",
        secret,
    )
    .unwrap();
    registry.stage_shadow(&s_shadow, &ring, 1_750_000_000).unwrap();
    assert_eq!(registry.shadow().unwrap().snapshot_id(), "snap-shadow-3");
    assert_eq!(registry.current().unwrap().snapshot_id(), "snap-2");

    // Signed rollback authorization cleanly restores full verified v1 snapshot.
    let bad_auth = RollbackAuthorization::sign_hmac(
        "wrong-id",
        10,
        "rollback",
        1_750_000_010,
        "hmac-k1",
        secret,
    );
    assert!(registry.rollback(&bad_auth, &ring, 1_750_000_020).is_err());

    let auth = RollbackAuthorization::sign_hmac(
        "snap-1",
        10,
        "canary-drift-detected",
        1_750_000_010,
        "hmac-k1",
        secret,
    );
    let restored = registry.rollback(&auth, &ring, 1_750_000_020).unwrap();
    assert_eq!(restored.snapshot_id(), "snap-1");
    assert_eq!(registry.current().unwrap().snapshot_id(), "snap-1");
}
