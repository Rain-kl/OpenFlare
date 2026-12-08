use openflare_security::behavior::{
    ActionBudgetStatus, BehaviorObservation, BehaviorSignalKind, BehavioralAction,
    BehavioralPolicyConfig, BehavioralRiskPolicy, ClientIdentity, DecayingWindowRiskPolicy,
    IdentityKind,
};

fn id(kind: IdentityKind, raw: &str, shared_egress: bool) -> ClientIdentity {
    ClientIdentity {
        kind,
        identifier: raw.into(),
        shared_egress,
    }
}

#[test]
fn decays_exponentially_isolates_shared_nat_and_requires_independent_incidents() {
    let config = BehavioralPolicyConfig {
        half_life_ms: 10_000,
        max_tracked_identities: 100,
        min_incidents_for_block: 3,
        min_incidents_for_long_term_ban: 5,
        challenge_threshold: 20.0,
        throttle_threshold: 40.0,
        temp_block_threshold: 70.0,
        long_term_ban_threshold: 110.0,
        ..Default::default()
    };
    let mut engine = DecayingWindowRiskPolicy::new(config).unwrap();

    // Duplicate correlation_id on single request must NOT inflate incidents or risk.
    let attacker = id(IdentityKind::TrustedProxyClientIp, "198.51.100.77", false);
    let d1 = engine
        .observe(&BehaviorObservation {
            identity: attacker.clone(),
            signal: BehaviorSignalKind::HardBlockIncident,
            observed_at_ms: 1_000,
            correlation_id: "req-1".into(),
        })
        .unwrap();
    let d1_dup = engine
        .observe(&BehaviorObservation {
            identity: attacker.clone(),
            signal: BehaviorSignalKind::HardBlockIncident,
            observed_at_ms: 1_001,
            correlation_id: "req-1".into(),
        })
        .unwrap();
    assert_eq!(d1.distinct_incident_count, 1);
    assert_eq!(d1_dup.distinct_incident_count, 1);

    // High single-spike risk with only 2 incidents must NOT escalate straight to TempBlock/LongTermBan.
    let d2 = engine
        .observe(&BehaviorObservation {
            identity: attacker.clone(),
            signal: BehaviorSignalKind::HardBlockIncident,
            observed_at_ms: 1_100,
            correlation_id: "req-2".into(),
        })
        .unwrap();
    assert_eq!(d2.candidate_action, BehavioralAction::TempBlock);
    assert_eq!(d2.actual_action, BehavioralAction::Challenge);
    assert_eq!(d2.budget_status, ActionBudgetStatus::InsufficientIncidents);

    // Third independent incident at t=1200 unlocks TempBlock cleanly.
    let d3 = engine
        .observe(&BehaviorObservation {
            identity: attacker.clone(),
            signal: BehaviorSignalKind::HardBlockIncident,
            observed_at_ms: 1_200,
            correlation_id: "req-3".into(),
        })
        .unwrap();
    assert!(d3.decayed_risk >= 70.0);
    assert!(matches!(
        d3.actual_action,
        BehavioralAction::TempBlock | BehavioralAction::Challenge
    ));
    assert_eq!(d3.actual_action, BehavioralAction::TempBlock);

    // After 3 half-lives (30_000ms), decayed risk drops roughly 8x.
    let decayed = engine.inspect_identity(&attacker, 31_200).unwrap();
    assert!(decayed.decayed_risk < d3.decayed_risk * 0.16);
    assert!(decayed.actual_action < BehavioralAction::TempBlock);

    // Shared NAT gateway dampening & ban suppression prevents collateral lockout.
    let nat = id(IdentityKind::SharedNatIp, "203.0.113.10", true);
    let mut last_nat = None;
    for i in 0..8 {
        last_nat = Some(
            engine
                .observe(&BehaviorObservation {
                    identity: nat.clone(),
                    signal: BehaviorSignalKind::HardBlockIncident,
                    observed_at_ms: 1_000 + i,
                    correlation_id: format!("nat-{i}"),
                })
                .unwrap(),
        );
    }
    let nat_res = last_nat.unwrap();
    assert!(nat_res.actual_action <= BehavioralAction::Challenge);
    if nat_res.candidate_action >= BehavioralAction::TempBlock {
        assert_eq!(
            nat_res.budget_status,
            ActionBudgetStatus::SuppressedSharedNat
        );
    }
}

#[test]
fn action_budget_caps_blast_radius_and_eviction_bounds_identity_cardinality() {
    let config = BehavioralPolicyConfig {
        half_life_ms: 60_000,
        max_tracked_identities: 4,
        idle_ttl_ms: 1_000,
        min_incidents_for_block: 2,
        min_incidents_for_long_term_ban: 4,
        challenge_threshold: 10.0,
        throttle_threshold: 20.0,
        temp_block_threshold: 50.0,
        long_term_ban_threshold: 150.0,
        action_budget_window_ms: 10_000,
        max_temp_blocks_per_window: 1,
        max_long_term_bans_per_window: 1,
        ..Default::default()
    };
    let mut engine = DecayingWindowRiskPolicy::new(config).unwrap();

    // First abusive IP consumes the single TempBlock window budget.
    let ip1 = id(IdentityKind::DirectIp, "192.0.2.1", false);
    for r in 0..2 {
        engine
            .observe(&BehaviorObservation {
                identity: ip1.clone(),
                signal: BehaviorSignalKind::HardBlockIncident,
                observed_at_ms: 100 + r,
                correlation_id: format!("ip1-{r}"),
            })
            .unwrap();
    }
    let d1 = engine.inspect_identity(&ip1, 102).unwrap();
    assert_eq!(d1.actual_action, BehavioralAction::TempBlock);

    // Second abusive IP in the SAME window is degraded safely to RateThrottle via exhausted budget.
    let ip2 = id(IdentityKind::DirectIp, "192.0.2.2", false);
    engine
        .observe(&BehaviorObservation {
            identity: ip2.clone(),
            signal: BehaviorSignalKind::HardBlockIncident,
            observed_at_ms: 110,
            correlation_id: "ip2-0".into(),
        })
        .unwrap();
    let d2 = engine
        .observe(&BehaviorObservation {
            identity: ip2.clone(),
            signal: BehaviorSignalKind::HardBlockIncident,
            observed_at_ms: 111,
            correlation_id: "ip2-1".into(),
        })
        .unwrap();
    assert_eq!(d2.candidate_action, BehavioralAction::TempBlock);
    assert_eq!(d2.actual_action, BehavioralAction::RateThrottle);
    assert_eq!(d2.budget_status, ActionBudgetStatus::ExhaustedDegraded);

    // Bounded identity cardinality: inserting 10 unique spoofed IPs never exceeds max_tracked_identities=4.
    for i in 10..20 {
        let spoof = id(IdentityKind::DirectIp, &format!("192.0.2.{i}"), false);
        engine
            .observe(&BehaviorObservation {
                identity: spoof,
                signal: BehaviorSignalKind::SuspiciousProbe,
                observed_at_ms: 200 + i,
                correlation_id: format!("s-{i}"),
            })
            .unwrap();
        assert!(engine.tracked_identities() <= 4);
    }

    // Window rollover restores TempBlock action budget cleanly.
    let ip3 = id(IdentityKind::DirectIp, "192.0.2.30", false);
    engine
        .observe(&BehaviorObservation {
            identity: ip3.clone(),
            signal: BehaviorSignalKind::HardBlockIncident,
            observed_at_ms: 10_500,
            correlation_id: "ip3-0".into(),
        })
        .unwrap();
    let d3 = engine
        .observe(&BehaviorObservation {
            identity: ip3,
            signal: BehaviorSignalKind::HardBlockIncident,
            observed_at_ms: 10_501,
            correlation_id: "ip3-1".into(),
        })
        .unwrap();
    assert_eq!(d3.actual_action, BehavioralAction::TempBlock);
    assert_eq!(d3.budget_status, ActionBudgetStatus::WithinBudget);
}
