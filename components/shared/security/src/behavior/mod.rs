//! Cross-request behavioral risk engine strictly isolated from single-request SCEF scoring (§10.5).
//!
//! Design guarantees:
//! - Zero coupling to single-request SCEF `display_score` / `ScorePresenter`: single-request
//!   scoring resets at request completion, while cross-request state only ingests independent
//!   behavioral observations tied to authenticated/verified client identities.
//! - Shared-NAT / egress collateral dampening so shared IPs do not trigger unbounded lockouts.
//! - Exponential half-life time decay and bounded identity state table (O(capacity) memory).
//! - Explicit per-window action budgets (`TempBlock`, `LongTermBan`) that fail safe to
//!   challenge/observation when automation quotas exhaust.

use crate::error::SecurityError;
use serde::{Deserialize, Serialize};
use std::collections::{HashMap, VecDeque};

const MAX_RECENT_CORRELATIONS: usize = 16;
const EVICTION_PROBE_SAMPLE: usize = 256;

/// Origin and trust classification of a client identifier (§10.5).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum IdentityKind {
    /// Direct socket peer IP without upstream proxy header rewriting.
    DirectIp,
    /// Client IP derived through an explicitly trusted proxy hop.
    TrustedProxyClientIp,
    /// Verified authenticated principal/session ID (immune to shared IP NAT).
    AuthenticatedSubject,
    /// Keyed digest/prefix of an API token or credential (never stores raw secrets).
    KeyedTokenDigest,
    /// Explicitly flagged shared egress / CGNAT / corporate NAT gateway IP.
    SharedNatIp,
}

/// Stable cross-request client identity key (§10.5).
#[derive(Debug, Clone, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize)]
pub struct ClientIdentity {
    pub kind: IdentityKind,
    pub identifier: String,
    #[serde(default)]
    pub shared_egress: bool,
}

impl ClientIdentity {
    pub fn validate(&self) -> Result<(), SecurityError> {
        if self.identifier.trim().is_empty() {
            return Err(SecurityError::InvalidConfig(
                "behavioral identity identifier must not be empty".into(),
            ));
        }
        Ok(())
    }

    pub fn is_shared_nat(&self) -> bool {
        self.shared_egress || self.kind == IdentityKind::SharedNatIp
    }
}

/// Independent cross-request security observation (strictly decoupled from SCEF `display_score`).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum BehaviorSignalKind {
    /// Complete single-request enforcement block decision.
    ConfirmedAttackBlock,
    /// High-certainty protocol violation or hard-block rule.
    HardBlockIncident,
    /// Repeated authentication / token / PoW challenge failure.
    ChallengeFailure,
    /// Route or rate-limit burst abuse.
    RateAbuse,
    /// Low-severity suspicious probing observed across requests.
    SuspiciousProbe,
    /// Verified legitimate completed interaction slightly reducing decayed risk.
    BenignVerified,
}

/// Input event recorded against a [`ClientIdentity`] after independent request processing completes.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct BehaviorObservation {
    pub identity: ClientIdentity,
    pub signal: BehaviorSignalKind,
    pub observed_at_ms: u64,
    /// Independent correlation token (e.g. request ID or flow epoch) preventing duplicate counting
    /// of the exact same single-request event.
    pub correlation_id: String,
}

/// Progressive mitigation tiers emitted by [`BehavioralRiskPolicy`].
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum BehavioralAction {
    None,
    ObserveOnly,
    Challenge,
    RateThrottle,
    TempBlock,
    LongTermBan,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ActionBudgetStatus {
    WithinBudget,
    ExhaustedDegraded,
    SuppressedSharedNat,
    InsufficientIncidents,
}

/// Audit record emitted on each cross-request evaluation (§10.5).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct BehavioralDecision {
    pub identity: ClientIdentity,
    pub decayed_risk: f64,
    pub distinct_incident_count: u32,
    pub candidate_action: BehavioralAction,
    pub actual_action: BehavioralAction,
    pub budget_status: ActionBudgetStatus,
    pub evicted_entries: usize,
}

/// Configuration for [`DecayingWindowRiskPolicy`].
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct BehavioralPolicyConfig {
    /// Exponential risk half-life in milliseconds (`risk *= 0.5^(dt / half_life_ms)`).
    pub half_life_ms: u64,
    /// Maximum tracked distinct identities held in bounded memory.
    pub max_tracked_identities: usize,
    /// Idle TTL in milliseconds after which inactive near-zero records are pruned first.
    pub idle_ttl_ms: u64,
    /// Ceiling for accumulated identity risk score.
    pub max_risk: f64,
    /// Multiplier `[0, 1]` applied to risk accumulation when identity is `SharedNatIp` / `shared_egress`.
    pub shared_nat_dampening: f64,
    /// Minimum distinct attack/abuse incidents required before ANY `TempBlock` or `LongTermBan`.
    pub min_incidents_for_block: u32,
    /// Minimum distinct attack/abuse incidents required specifically before `LongTermBan`.
    pub min_incidents_for_long_term_ban: u32,
    /// Action thresholds (`decayed_risk >= threshold`).
    pub challenge_threshold: f64,
    pub throttle_threshold: f64,
    pub temp_block_threshold: f64,
    pub long_term_ban_threshold: f64,
    /// Rolling window duration (ms) for global mitigation action budgets.
    pub action_budget_window_ms: u64,
    /// Maximum `TempBlock` issuances per window across the node/policy.
    pub max_temp_blocks_per_window: u32,
    /// Maximum `LongTermBan` issuances per window across the node/policy.
    pub max_long_term_bans_per_window: u32,
}

impl Default for BehavioralPolicyConfig {
    fn default() -> Self {
        Self {
            half_life_ms: 120_000,
            max_tracked_identities: 10_000,
            idle_ttl_ms: 900_000,
            max_risk: 200.0,
            shared_nat_dampening: 0.35,
            min_incidents_for_block: 3,
            min_incidents_for_long_term_ban: 6,
            challenge_threshold: 25.0,
            throttle_threshold: 50.0,
            temp_block_threshold: 80.0,
            long_term_ban_threshold: 140.0,
            action_budget_window_ms: 300_000,
            max_temp_blocks_per_window: 200,
            max_long_term_bans_per_window: 25,
        }
    }
}

impl BehavioralPolicyConfig {
    pub fn validate(&self) -> Result<(), SecurityError> {
        if self.half_life_ms == 0 || self.action_budget_window_ms == 0 {
            return Err(SecurityError::InvalidConfig(
                "half_life_ms and action_budget_window_ms must be > 0".into(),
            ));
        }
        if self.max_tracked_identities == 0 {
            return Err(SecurityError::InvalidConfig(
                "max_tracked_identities must be > 0".into(),
            ));
        }
        if !(0.0..=1.0).contains(&self.shared_nat_dampening)
            || !self.shared_nat_dampening.is_finite()
        {
            return Err(SecurityError::InvalidConfig(
                "shared_nat_dampening must lie in [0, 1]".into(),
            ));
        }
        if !self.max_risk.is_finite()
            || self.max_risk <= 0.0
            || self.challenge_threshold <= 0.0
            || self.challenge_threshold > self.throttle_threshold
            || self.throttle_threshold > self.temp_block_threshold
            || self.temp_block_threshold > self.long_term_ban_threshold
        {
            return Err(SecurityError::InvalidConfig(
                "behavioral action thresholds must be positive and non-decreasing".into(),
            ));
        }
        if self.min_incidents_for_block == 0
            || self.min_incidents_for_long_term_ban < self.min_incidents_for_block
        {
            return Err(SecurityError::InvalidConfig(
                "min_incidents_for_long_term_ban must be >= min_incidents_for_block >= 1".into(),
            ));
        }
        Ok(())
    }
}

/// Pluggable strategy trait for cross-request behavioral risk state & mitigation (§10.5).
pub trait BehavioralRiskPolicy: Send + Sync {
    fn observe(&mut self, observation: &BehaviorObservation)
        -> Result<BehavioralDecision, SecurityError>;

    fn inspect_identity(
        &mut self,
        identity: &ClientIdentity,
        now_ms: u64,
    ) -> Result<BehavioralDecision, SecurityError>;

    fn tracked_identities(&self) -> usize;
}

#[derive(Debug, Clone)]
struct IdentityRiskEntry {
    risk: f64,
    incident_count: u32,
    last_updated_ms: u64,
    recent_correlations: VecDeque<String>,
    window_temp_blocked: bool,
    window_long_banned: bool,
    budget_epoch: u64,
}

impl IdentityRiskEntry {
    fn decayed_risk(&self, now_ms: u64, half_life_ms: u64) -> f64 {
        let dt = now_ms.saturating_sub(self.last_updated_ms);
        if dt == 0 {
            return self.risk;
        }
        let decay = 0.5_f64.powf((dt as f64) / (half_life_ms as f64));
        (self.risk * decay).max(0.0)
    }
}

#[derive(Debug, Clone, Default)]
struct ActionBudgetTracker {
    window_index: u64,
    temp_blocks_issued: u32,
    long_term_bans_issued: u32,
}

impl ActionBudgetTracker {
    fn sync_window(&mut self, now_ms: u64, window_ms: u64) -> u64 {
        let current = now_ms / window_ms;
        if current > self.window_index {
            self.window_index = current;
            self.temp_blocks_issued = 0;
            self.long_term_bans_issued = 0;
        }
        current
    }

    fn issued_in_epoch(&self, epoch: u64) -> (u32, u32) {
        if epoch > self.window_index {
            (0, 0)
        } else {
            (self.temp_blocks_issued, self.long_term_bans_issued)
        }
    }
}

/// Default time-decaying bounded-capacity behavioral risk engine (§10.5).
#[derive(Debug, Clone)]
pub struct DecayingWindowRiskPolicy {
    config: BehavioralPolicyConfig,
    entries: HashMap<ClientIdentity, IdentityRiskEntry>,
    budget: ActionBudgetTracker,
}

impl DecayingWindowRiskPolicy {
    pub fn new(config: BehavioralPolicyConfig) -> Result<Self, SecurityError> {
        config.validate()?;
        Ok(Self {
            config,
            entries: HashMap::new(),
            budget: ActionBudgetTracker::default(),
        })
    }

    pub fn config(&self) -> &BehavioralPolicyConfig {
        &self.config
    }

    fn base_signal_delta(signal: BehaviorSignalKind) -> f64 {
        match signal {
            BehaviorSignalKind::HardBlockIncident => 45.0,
            BehaviorSignalKind::ConfirmedAttackBlock => 30.0,
            BehaviorSignalKind::ChallengeFailure => 20.0,
            BehaviorSignalKind::RateAbuse => 18.0,
            BehaviorSignalKind::SuspiciousProbe => 8.0,
            BehaviorSignalKind::BenignVerified => -4.0,
        }
    }

    fn classify_candidate(&self, decayed_risk: f64) -> BehavioralAction {
        if decayed_risk >= self.config.long_term_ban_threshold {
            BehavioralAction::LongTermBan
        } else if decayed_risk >= self.config.temp_block_threshold {
            BehavioralAction::TempBlock
        } else if decayed_risk >= self.config.throttle_threshold {
            BehavioralAction::RateThrottle
        } else if decayed_risk >= self.config.challenge_threshold {
            BehavioralAction::Challenge
        } else if decayed_risk > 0.0 {
            BehavioralAction::ObserveOnly
        } else {
            BehavioralAction::None
        }
    }

    fn gate_action(
        &mut self,
        identity: &ClientIdentity,
        risk: f64,
        incident_count: u32,
        now_ms: u64,
        consume_budget: bool,
    ) -> (BehavioralAction, BehavioralAction, ActionBudgetStatus) {
        let candidate = self.classify_candidate(risk);
        let shared_nat = identity.is_shared_nat();
        let current_epoch = if consume_budget {
            self.budget
                .sync_window(now_ms, self.config.action_budget_window_ms)
        } else {
            now_ms / self.config.action_budget_window_ms
        };
        let (temp_blocks_in_window, long_bans_in_window) =
            self.budget.issued_in_epoch(current_epoch);

        // Shared NAT / CGNAT must never emit collateral node-wide LongTermBan or unmitigated TempBlock.
        if shared_nat && matches!(candidate, BehavioralAction::LongTermBan | BehavioralAction::TempBlock) {
            return (
                candidate,
                BehavioralAction::Challenge,
                ActionBudgetStatus::SuppressedSharedNat,
            );
        }

        // Long-term ban / TempBlock requires multiple independent incidents, never one spike.
        if candidate == BehavioralAction::LongTermBan
            && incident_count < self.config.min_incidents_for_long_term_ban
        {
            let downgraded = if incident_count >= self.config.min_incidents_for_block {
                BehavioralAction::TempBlock
            } else {
                BehavioralAction::Challenge
            };
            return (
                candidate,
                downgraded,
                ActionBudgetStatus::InsufficientIncidents,
            );
        }
        if candidate == BehavioralAction::TempBlock
            && incident_count < self.config.min_incidents_for_block
        {
            return (
                candidate,
                BehavioralAction::Challenge,
                ActionBudgetStatus::InsufficientIncidents,
            );
        }

        match candidate {
            BehavioralAction::LongTermBan => {
                let already_accounted = self.entries.get(identity).is_some_and(|e| {
                    e.budget_epoch == current_epoch && e.window_long_banned
                });
                if !already_accounted
                    && long_bans_in_window >= self.config.max_long_term_bans_per_window
                {
                    return (
                        candidate,
                        BehavioralAction::Challenge,
                        ActionBudgetStatus::ExhaustedDegraded,
                    );
                }
                if consume_budget
                    && current_epoch >= self.budget.window_index
                    && !already_accounted
                {
                    self.budget.long_term_bans_issued += 1;
                    if let Some(entry) = self.entries.get_mut(identity) {
                        entry.budget_epoch = current_epoch;
                        entry.window_long_banned = true;
                    }
                }
                (candidate, candidate, ActionBudgetStatus::WithinBudget)
            }
            BehavioralAction::TempBlock => {
                let already_accounted = self.entries.get(identity).is_some_and(|e| {
                    e.budget_epoch == current_epoch && e.window_temp_blocked
                });
                if !already_accounted
                    && temp_blocks_in_window >= self.config.max_temp_blocks_per_window
                {
                    return (
                        candidate,
                        BehavioralAction::RateThrottle,
                        ActionBudgetStatus::ExhaustedDegraded,
                    );
                }
                if consume_budget
                    && current_epoch >= self.budget.window_index
                    && !already_accounted
                {
                    self.budget.temp_blocks_issued += 1;
                    if let Some(entry) = self.entries.get_mut(identity) {
                        entry.budget_epoch = current_epoch;
                        entry.window_temp_blocked = true;
                    }
                }
                (candidate, candidate, ActionBudgetStatus::WithinBudget)
            }
            other => (other, other, ActionBudgetStatus::WithinBudget),
        }
    }

    fn evict_if_full(&mut self, incoming: &ClientIdentity, now_ms: u64) -> usize {
        if self.entries.contains_key(incoming)
            || self.entries.len() < self.config.max_tracked_identities
        {
            return 0;
        }
        let half_life = self.config.half_life_ms;
        let idle_ttl = self.config.idle_ttl_ms;
        let mut evicted = 0_usize;

        if self.entries.len() <= EVICTION_PROBE_SAMPLE {
            let before = self.entries.len();
            self.entries.retain(|_, entry| {
                let idle = now_ms.saturating_sub(entry.last_updated_ms);
                !(idle >= idle_ttl && entry.decayed_risk(now_ms, half_life) < 1.0)
            });
            evicted += before - self.entries.len();
        } else {
            // Bounded O(1) sample probe avoids scanning huge tracked-identity maps per insert.
            let stale_keys: Vec<ClientIdentity> = self
                .entries
                .iter()
                .take(EVICTION_PROBE_SAMPLE)
                .filter_map(|(k, entry)| {
                    let idle = now_ms.saturating_sub(entry.last_updated_ms);
                    (idle >= idle_ttl && entry.decayed_risk(now_ms, half_life) < 1.0)
                        .then(|| k.clone())
                })
                .collect();
            for k in stale_keys {
                if self.entries.remove(&k).is_some() {
                    evicted += 1;
                }
            }
        }

        if self.entries.len() >= self.config.max_tracked_identities {
            if let Some(victim_key) = self
                .entries
                .iter()
                .take(EVICTION_PROBE_SAMPLE)
                .min_by(|(ka, a), (kb, b)| {
                    a.decayed_risk(now_ms, half_life)
                        .total_cmp(&b.decayed_risk(now_ms, half_life))
                        .then_with(|| a.last_updated_ms.cmp(&b.last_updated_ms))
                        .then_with(|| ka.cmp(kb))
                })
                .map(|(k, _)| k.clone())
            {
                self.entries.remove(&victim_key);
                evicted += 1;
            }
        }
        evicted
    }
}

impl BehavioralRiskPolicy for DecayingWindowRiskPolicy {
    fn observe(
        &mut self,
        observation: &BehaviorObservation,
    ) -> Result<BehavioralDecision, SecurityError> {
        observation.identity.validate()?;
        let evicted_entries = self.evict_if_full(&observation.identity, observation.observed_at_ms);

        let shared_nat = observation.identity.is_shared_nat();
        let delta = Self::base_signal_delta(observation.signal);
        let effective_delta = if delta > 0.0 && shared_nat {
            delta * self.config.shared_nat_dampening
        } else {
            delta
        };

        let half_life = self.config.half_life_ms;
        let max_risk = self.config.max_risk;
        let current_epoch = self
            .budget
            .sync_window(observation.observed_at_ms, self.config.action_budget_window_ms);

        let entry = self
            .entries
            .entry(observation.identity.clone())
            .or_insert_with(|| IdentityRiskEntry {
                risk: 0.0,
                incident_count: 0,
                last_updated_ms: observation.observed_at_ms,
                recent_correlations: VecDeque::with_capacity(4),
                window_temp_blocked: false,
                window_long_banned: false,
                budget_epoch: current_epoch,
            });

        if current_epoch > entry.budget_epoch {
            entry.budget_epoch = current_epoch;
            entry.window_temp_blocked = false;
            entry.window_long_banned = false;
        }

        let decayed = entry.decayed_risk(observation.observed_at_ms, half_life);
        let has_corr = !observation.correlation_id.is_empty();
        let same_corr = has_corr
            && entry
                .recent_correlations
                .iter()
                .any(|existing| existing == &observation.correlation_id);

        if same_corr {
            entry.risk = decayed;
        } else {
            if decayed <= 0.5 {
                entry.incident_count = 0;
            }
            entry.risk = (decayed + effective_delta).clamp(0.0, max_risk);
            if has_corr {
                if entry.recent_correlations.len() >= MAX_RECENT_CORRELATIONS {
                    entry.recent_correlations.pop_front();
                }
                entry
                    .recent_correlations
                    .push_back(observation.correlation_id.clone());
            }
            if delta > 0.0 {
                entry.incident_count = entry.incident_count.saturating_add(1);
            } else if entry.risk <= 0.5 {
                entry.incident_count = 0;
            }
        }
        entry.last_updated_ms = entry.last_updated_ms.max(observation.observed_at_ms);

        let updated_risk = entry.risk;
        let incident_count = entry.incident_count;

        let (candidate_action, actual_action, budget_status) = self.gate_action(
            &observation.identity,
            updated_risk,
            incident_count,
            observation.observed_at_ms,
            true,
        );

        Ok(BehavioralDecision {
            identity: observation.identity.clone(),
            decayed_risk: updated_risk,
            distinct_incident_count: incident_count,
            candidate_action,
            actual_action,
            budget_status,
            evicted_entries,
        })
    }

    fn inspect_identity(
        &mut self,
        identity: &ClientIdentity,
        now_ms: u64,
    ) -> Result<BehavioralDecision, SecurityError> {
        identity.validate()?;
        let (risk, incidents) = self
            .entries
            .get(identity)
            .map(|e| (e.decayed_risk(now_ms, self.config.half_life_ms), e.incident_count))
            .unwrap_or((0.0, 0));

        let (candidate_action, actual_action, budget_status) =
            self.gate_action(identity, risk, incidents, now_ms, false);

        Ok(BehavioralDecision {
            identity: identity.clone(),
            decayed_risk: risk,
            distinct_incident_count: incidents,
            candidate_action,
            actual_action,
            budget_status,
            evicted_entries: 0,
        })
    }

    fn tracked_identities(&self) -> usize {
        self.entries.len()
    }
}
