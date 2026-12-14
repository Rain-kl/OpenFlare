//! High-level WAF attack-protection adapter compiling `AttackGroupConfig` into SCEF v2.1 policies.

pub mod topology_crs;

use crate::audit::{RuleMatch, SecurityAudit};
use crate::engine::{
    CompiledDetector, CompiledEngineSpec, DetectionEngine, EngineRuleCatalog, EngineRuleMetadata,
    InspectionBudget,
};
use crate::error::SecurityError;
use crate::normalize::NormalizedRequest;
use crate::request::{InspectionCapability, InspectionPhase, SecurityRequest};
use crate::scoring::{
    CalibrationStatus, CompiledTopology, Decision, DisplayScale, FailureAction, FailurePolicy,
    Mode, PolicyEvaluator, PolicySnapshot, PolicySnapshotSpec, ProtectedPattern, RuleAction,
    RuleSpec,
};
use serde::{Deserialize, Serialize};
use std::collections::{BTreeMap, BTreeSet, HashMap};
use std::sync::Arc;
use topology_crs::{
    build_topology_manifest, crs_default_protected_patterns, rule_spec_from_metadata,
    CRS_PROTECTION_CONTRACT_VERSION, DEFAULT_RAW_BLOCK_BOUNDARY,
};

/// Active OpenFlare WAF attack-protection categories (OWASP CRS 4.30 + supplemental XXE/CSRF).
pub const CATEGORIES: [&str; 17] = [
    "sql_injection",
    "xss",
    "malicious_upload",
    "path_traversal",
    "file_inclusion",
    "command_injection",
    "ssrf",
    "xxe",
    "crlf_injection",
    "java_injection",
    "java_deserialization",
    "php_injection",
    "php_deserialization",
    "template_injection",
    "generic_injection",
    "csrf",
    "malformed_http",
];

/// Preserved across upgrades from releases that carried retired custom OpenFlare categories/rules.
pub const RETIRED_CATEGORIES: [&str; 1] = ["asp_injection"];
pub const RETIRED_RULE_IDS: &[u32] = &[11131, 11132];

/// Category-level protection preset.
#[derive(Debug, Clone, Copy, Default, Deserialize, Serialize, Eq, Hash, PartialEq)]
#[serde(rename_all = "snake_case")]
pub enum Level {
    #[default]
    Off,
    Observe,
    Essential,
    Balanced,
    Strict,
}

pub type Levels = [Level; CATEGORIES.len()];

/// Per-rule action override taking precedence over category level.
#[derive(Debug, Clone, Copy, Deserialize, Serialize, Eq, Hash, PartialEq)]
#[serde(rename_all = "snake_case")]
pub enum RuleOverride {
    Off,
    Enabled,
    Observe,
}

pub type RuleOverrides = BTreeMap<u32, RuleOverride>;
type PoolKey = (Levels, RuleOverrides, u64);

const fn default_block_threshold() -> u64 {
    DEFAULT_RAW_BLOCK_BOUNDARY
}

/// Deserialized runtime configuration for an `attack_protection` WAF graph node.
#[derive(Debug, Clone, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct AttackGroupConfig {
    pub id: u64,
    pub name: String,
    pub levels: HashMap<String, Level>,
    #[serde(default)]
    pub rule_overrides: RuleOverrides,
    #[serde(default = "default_block_threshold")]
    pub block_threshold: u64,
}

/// Legacy `security_check` boolean configuration migrated to `Level::Balanced`.
#[derive(Debug, Clone, Deserialize, Default)]
pub struct LegacyAttackConfig {
    #[serde(default)]
    pub sql_injection: bool,
    #[serde(default)]
    pub xss: bool,
    #[serde(default)]
    pub malicious_upload: bool,
    #[serde(default)]
    pub path_traversal: bool,
    #[serde(default)]
    pub file_inclusion: bool,
    #[serde(default)]
    pub command_injection: bool,
    #[serde(default)]
    pub ssrf: bool,
    #[serde(default)]
    pub xxe: bool,
    #[serde(default)]
    pub crlf_injection: bool,
}

impl LegacyAttackConfig {
    pub fn levels(&self) -> HashMap<String, Level> {
        [
            ("sql_injection", self.sql_injection),
            ("xss", self.xss),
            ("malicious_upload", self.malicious_upload),
            ("path_traversal", self.path_traversal),
            ("file_inclusion", self.file_inclusion),
            ("command_injection", self.command_injection),
            ("ssrf", self.ssrf),
            ("xxe", self.xxe),
            ("crlf_injection", self.crlf_injection),
        ]
        .into_iter()
        .filter(|(_, enabled)| *enabled)
        .map(|(category, _)| (category.to_owned(), Level::Balanced))
        .collect()
    }
}

/// Public attack-rule catalog entry consumed by control plane & frontend.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct CatalogRuleInfo {
    pub id: u32,
    pub category: String,
    pub message: String,
    pub paranoia: Option<u8>,
    pub essential: bool,
    pub balanced: bool,
    pub severity: String,
    pub confidence: String,
    pub score: u64,
    pub semantic_group: String,
    pub family: String,
}

/// Public attack-rule catalog exported by `openflare-edge attack-rule-catalog`.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AttackRuleCatalog {
    pub crs_version: String,
    pub scoring_model: String,
    pub default_block_boundary: u64,
    pub rules: Vec<CatalogRuleInfo>,
}

/// Result returned from evaluating one HTTP request against an [`AttackDetector`].
#[derive(Debug, Clone)]
pub struct AttackInspectionResult {
    pub matches: Vec<RuleMatch>,
    pub matches_truncated: bool,
    pub blocked: bool,
    pub raw_units: u64,
    pub raw_block_boundary: u64,
    pub display_score: Option<f64>,
    pub audit: SecurityAudit,
}

struct CompiledPolicyBundle {
    detector: Arc<dyn CompiledDetector>,
    snapshot: PolicySnapshot,
    rule_entries: HashMap<u32, (RuleMatch, u64)>,
    checks_csrf: bool,
    can_block: bool,
    active: bool,
}

/// Compiled attack-protection detector backed by a pluggable [`DetectionEngine`] and SCEF v2.1 policy snapshot.
#[derive(Clone)]
pub struct AttackDetector {
    pub group: Option<(u64, String)>,
    bundle: Arc<CompiledPolicyBundle>,
}

impl AttackDetector {
    pub fn active(&self) -> bool {
        self.bundle.active
    }

    pub fn can_block(&self) -> bool {
        self.bundle.can_block
    }

    pub fn inspect(
        &self,
        request: &SecurityRequest<'_>,
        phase: InspectionPhase,
    ) -> Result<AttackInspectionResult, SecurityError> {
        self.inspect_with_budget(request, phase, &InspectionBudget::default())
    }

    /// Evaluates one request under explicit [`InspectionBudget`] resource caps.
    pub fn inspect_with_budget(
        &self,
        request: &SecurityRequest<'_>,
        phase: InspectionPhase,
        budget: &InspectionBudget,
    ) -> Result<AttackInspectionResult, SecurityError> {
        self.inspect_with_capability(
            request,
            phase,
            self.bundle.snapshot.inspection_capability,
            budget,
        )
    }

    /// Evaluates one request under explicit declared inspection capability and [`InspectionBudget`].
    pub fn inspect_with_capability(
        &self,
        request: &SecurityRequest<'_>,
        phase: InspectionPhase,
        capability: crate::InspectionCapability,
        budget: &InspectionBudget,
    ) -> Result<AttackInspectionResult, SecurityError> {
        let effective_body_limit = budget.max_body_bytes.min(budget.max_decompressed_bytes);
        let normalized = NormalizedRequest::prepare(
            request,
            phase,
            effective_body_limit,
            self.bundle.checks_csrf,
        );
        let engine_output = self.bundle.detector.inspect(&normalized, phase, budget)?;
        self.finalize_assessment(&engine_output, capability)
    }

    /// Produces an explicit non-passing failure/timeout/rejection assessment (§10.2, §11.3).
    pub fn failure_result(
        &self,
        status: crate::InspectionStatus,
        reason: crate::InspectionFailureReason,
        capability: crate::InspectionCapability,
    ) -> Result<AttackInspectionResult, SecurityError> {
        let mut engine_output = crate::engine::EngineInspectionOutput::complete();
        engine_output.status = status;
        engine_output.failure_reason = Some(reason);
        self.finalize_assessment(&engine_output, capability)
    }

    fn finalize_assessment(
        &self,
        engine_output: &crate::engine::EngineInspectionOutput,
        capability: crate::InspectionCapability,
    ) -> Result<AttackInspectionResult, SecurityError> {
        let mut assessment = PolicyEvaluator::evaluate(&self.bundle.snapshot, engine_output, None)?;
        assessment.audit.inspection_capability = capability.as_str().to_owned();

        let mut seen = BTreeSet::new();
        let mut entries: Vec<(RuleMatch, u64)> = engine_output
            .findings
            .iter()
            .filter_map(|f| {
                if !seen.insert(f.rule_id) {
                    return None;
                }
                self.bundle.rule_entries.get(&f.rule_id).cloned()
            })
            .collect();
        entries.sort_unstable_by(|(a, wa), (b, wb)| {
            (a.level == "observe", std::cmp::Reverse(*wa), a.id).cmp(&(
                b.level == "observe",
                std::cmp::Reverse(*wb),
                b.id,
            ))
        });
        const MATCH_LIMIT: usize = 16;
        let matches_truncated = entries.len() > MATCH_LIMIT;
        entries.truncate(MATCH_LIMIT);
        let matches = entries.into_iter().map(|(rule, _)| rule).collect();

        Ok(AttackInspectionResult {
            matches,
            matches_truncated,
            blocked: assessment.actual_action == Decision::Block,
            raw_units: assessment.raw_units,
            raw_block_boundary: assessment.raw_block_boundary,
            display_score: assessment.display_score,
            audit: assessment.audit,
        })
    }
}

/// Pool compiling and caching [`AttackDetector`] instances over a chosen [`DetectionEngine`] strategy.
pub struct AttackEnginePool {
    engine: Arc<dyn DetectionEngine>,
    catalog: Option<EngineRuleCatalog>,
    compiled: HashMap<PoolKey, Arc<CompiledPolicyBundle>>,
}

impl AttackEnginePool {
    /// Creates a pool backed by any [`DetectionEngine`] strategy (e.g. `ZentinelEngine`, `FixtureEngine`, `CompositeEngine`).
    pub fn new(engine: Arc<dyn DetectionEngine>) -> Self {
        Self {
            engine,
            catalog: None,
            compiled: HashMap::new(),
        }
    }

    /// Creates a pool backed by the default `zentinel-modsec` strategy engine.
    #[cfg(feature = "engine-zentinel")]
    pub fn with_default_zentinel() -> Self {
        Self::new(crate::engine::zentinel::ZentinelEngine::shared())
    }

    pub fn engine(&self) -> &Arc<dyn DetectionEngine> {
        &self.engine
    }

    fn ensure_catalog(&mut self) -> Result<&EngineRuleCatalog, SecurityError> {
        if self.catalog.is_none() {
            let catalog = self
                .engine
                .catalog()?
                .ok_or_else(|| SecurityError::Engine {
                    engine: self.engine.engine_id(),
                    message: "detection engine did not provide a rule catalog".into(),
                })?;
            self.catalog = Some(catalog);
        }
        Ok(self.catalog.as_ref().expect("catalog initialized"))
    }

    /// Compiles category levels and per-rule overrides into a cached SCEF v2.1 [`AttackDetector`] using the default threshold (`70`).
    pub fn compile(
        &mut self,
        group: Option<(u64, String)>,
        levels: HashMap<String, Level>,
        rule_overrides: RuleOverrides,
    ) -> Result<AttackDetector, SecurityError> {
        self.compile_with_threshold(group, levels, rule_overrides, DEFAULT_RAW_BLOCK_BOUNDARY)
    }

    /// Compiles category levels, per-rule overrides, and an explicit raw block threshold into a cached SCEF v2.1 [`AttackDetector`].
    pub fn compile_with_threshold(
        &mut self,
        group: Option<(u64, String)>,
        levels: HashMap<String, Level>,
        mut rule_overrides: RuleOverrides,
        block_threshold: u64,
    ) -> Result<AttackDetector, SecurityError> {
        if block_threshold == 0 {
            return Err(SecurityError::ZeroBlockBoundary);
        }
        for key in levels.keys() {
            if !CATEGORIES.contains(&key.as_str()) && !RETIRED_CATEGORIES.contains(&key.as_str()) {
                return Err(SecurityError::UnknownCategory(key.clone()));
            }
        }
        rule_overrides.retain(|id, _| !RETIRED_RULE_IDS.contains(id));

        let key = (
            CATEGORIES.map(|category| levels.get(category).copied().unwrap_or_default()),
            rule_overrides,
            block_threshold,
        );
        if let Some(bundle) = self.compiled.get(&key) {
            return Ok(AttackDetector {
                group,
                bundle: Arc::clone(bundle),
            });
        }

        let bundle = if key.0.iter().all(|level| *level == Level::Off) && key.1.is_empty() {
            let detector = self.engine.compile(&CompiledEngineSpec::default())?;
            let topology = Arc::new(CompiledTopology::compile(build_topology_manifest(
                Vec::new(),
            ))?);
            let snapshot = PolicySnapshot::compile(PolicySnapshotSpec {
                snapshot_id: "preset-off-v1".into(),
                policy_id: "attack-group-off".into(),
                protection_contract_version: CRS_PROTECTION_CONTRACT_VERSION.into(),
                mode: Mode::Monitor,
                calibration_status: CalibrationStatus::UncalibratedPreset,
                require_validated_snapshot_for_enforce: false,
                raw_block_boundary: None,
                min_np_boundary: None,
                display_scale: DisplayScale::Disabled,
                failure_policy: FailurePolicy::bounded_partial_degradation(),
                inspection_capability: InspectionCapability::BufferedFull,
                max_instances_per_group: 16,
                topology,
                protected_patterns: Vec::new(),
            })?;
            Arc::new(CompiledPolicyBundle {
                detector,
                snapshot,
                rule_entries: HashMap::new(),
                checks_csrf: false,
                can_block: false,
                active: false,
            })
        } else {
            let catalog_rules: Vec<EngineRuleMetadata> = self.ensure_catalog()?.rules.clone();
            let mut active_rule_ids = BTreeSet::new();
            let mut unmatched_overrides = key.1.clone();
            let mut rule_specs: Vec<RuleSpec> = Vec::new();
            let mut rule_entries: HashMap<u32, (RuleMatch, u64)> = HashMap::new();
            let mut active_scoring_groups: BTreeSet<String> = BTreeSet::new();

            for meta in &catalog_rules {
                let level_label = match unmatched_overrides.remove(&meta.id) {
                    Some(RuleOverride::Off) => None,
                    Some(RuleOverride::Enabled) => Some("enabled"),
                    Some(RuleOverride::Observe) => Some("observe"),
                    None => {
                        let cat_idx = CATEGORIES
                            .iter()
                            .position(|name| *name == meta.category.as_str())
                            .ok_or_else(|| SecurityError::UnknownCategory(meta.category.clone()))?;
                        match key.0[cat_idx] {
                            Level::Off => None,
                            Level::Essential if !meta.essential => None,
                            Level::Essential => Some("essential"),
                            Level::Balanced if !meta.balanced => None,
                            Level::Balanced => Some("balanced"),
                            Level::Strict => Some("strict"),
                            Level::Observe => Some("observe"),
                        }
                    }
                };

                let Some(level_label) = level_label else {
                    continue;
                };
                active_rule_ids.insert(meta.id);
                let action = if level_label == "observe" {
                    RuleAction::Monitor
                } else {
                    RuleAction::Score
                };
                let spec = rule_spec_from_metadata(meta, action);
                let weight = spec.weight;
                if action == RuleAction::Score {
                    active_scoring_groups.insert(spec.semantic_group.clone());
                }
                rule_entries.insert(
                    meta.id,
                    (
                        RuleMatch {
                            id: meta.id,
                            category: meta.category.clone(),
                            message: meta.message.clone(),
                            level: level_label.to_owned(),
                        },
                        weight,
                    ),
                );
                rule_specs.push(spec);
            }

            if !unmatched_overrides.is_empty() {
                return Err(SecurityError::UnknownRuleIds(
                    unmatched_overrides.keys().copied().collect(),
                ));
            }

            let detector = self.engine.compile(&CompiledEngineSpec {
                active_rule_ids: active_rule_ids.clone(),
                hard_block_rule_ids: BTreeSet::new(),
                engine_options: BTreeMap::new(),
            })?;

            let can_block = rule_specs.iter().any(|r| r.action != RuleAction::Monitor);
            let active = !rule_specs.is_empty();
            let checks_csrf = active_rule_ids.contains(&11151) || active_rule_ids.contains(&11152);
            let topology = Arc::new(CompiledTopology::compile(build_topology_manifest(
                rule_specs,
            ))?);

            // Preserve §6.7 pattern enforcement up to the preset boundary (70); explicit higher
            // thresholds intentionally require stronger or correlated evidence before blocking.
            let protected_patterns: Vec<ProtectedPattern> =
                if can_block && block_threshold <= DEFAULT_RAW_BLOCK_BOUNDARY {
                    crs_default_protected_patterns()
                        .into_iter()
                        .filter(|pattern| {
                            pattern
                                .required_groups
                                .iter()
                                .all(|rg| active_scoring_groups.contains(&rg.semantic_id))
                        })
                        .collect()
                } else {
                    Vec::new()
                };

            let (mode, raw_block_boundary, display_scale) = if can_block {
                let scale_id = if block_threshold == DEFAULT_RAW_BLOCK_BOUNDARY {
                    "anchor-70-crs430-v1".to_owned()
                } else {
                    format!("anchor-70-b{block_threshold}-crs430-v1")
                };
                (
                    Mode::Enforce,
                    Some(block_threshold),
                    DisplayScale::ThresholdAnchor {
                        anchor_score: 70.0,
                        raw_block_boundary: block_threshold,
                        scale_id,
                    },
                )
            } else {
                (Mode::Monitor, None, DisplayScale::Disabled)
            };

            let snapshot = PolicySnapshot::compile(PolicySnapshotSpec {
                snapshot_id: format!("preset-{}", topology_crs::CRS_TOPOLOGY_VERSION),
                policy_id: group.as_ref().map_or_else(
                    || "attack-group".into(),
                    |(id, _)| format!("attack-group-{id}"),
                ),
                protection_contract_version: CRS_PROTECTION_CONTRACT_VERSION.into(),
                mode,
                calibration_status: CalibrationStatus::UncalibratedPreset,
                require_validated_snapshot_for_enforce: false,
                raw_block_boundary,
                min_np_boundary: None,
                display_scale,
                failure_policy: FailurePolicy {
                    partial: FailureAction::EvaluatePartialThenAllow,
                    unsupported: FailureAction::EvaluatePartialThenAllow,
                    timeout: FailureAction::FailOpen,
                    failed: FailureAction::FailOpen,
                },
                inspection_capability: InspectionCapability::BufferedFull,
                max_instances_per_group: 16,
                topology,
                protected_patterns,
            })?;

            Arc::new(CompiledPolicyBundle {
                detector,
                snapshot,
                rule_entries,
                checks_csrf,
                can_block,
                active,
            })
        };

        self.compiled.insert(key, Arc::clone(&bundle));
        Ok(AttackDetector { group, bundle })
    }

    /// Compiles a verified immutable [`crate::snapshot::CompiledSignedSnapshot`] into an
    /// active [`AttackDetector`] bound atomically to the snapshot's rules, topology, and policy (§13.1).
    pub fn compile_verified_snapshot(
        &mut self,
        verified: &crate::snapshot::CompiledSignedSnapshot,
        group: Option<(u64, String)>,
    ) -> Result<AttackDetector, SecurityError> {
        let mut active_rule_ids = BTreeSet::new();
        let mut hard_block_rule_ids = BTreeSet::new();
        let mut rule_entries: HashMap<u32, (RuleMatch, u64)> = HashMap::new();
        let mut checks_csrf = false;

        for rule in &verified.signed.payload.topology.rules {
            active_rule_ids.insert(rule.id);
            if rule.category == "csrf" || rule.id == 11151 || rule.id == 11152 {
                checks_csrf = true;
            }
            if rule.action == RuleAction::HardBlock {
                hard_block_rule_ids.insert(rule.id);
            }
            let level = match rule.action {
                RuleAction::Score => "enabled",
                RuleAction::Monitor => "observe",
                RuleAction::HardBlock => "hard_block",
            };
            rule_entries.insert(
                rule.id,
                (
                    RuleMatch {
                        id: rule.id,
                        category: rule.category.clone(),
                        message: rule.message.clone(),
                        level: level.to_owned(),
                    },
                    rule.weight,
                ),
            );
        }

        let engine_spec = CompiledEngineSpec {
            active_rule_ids,
            hard_block_rule_ids,
            engine_options: BTreeMap::new(),
        };
        let detector = self.engine.compile(&engine_spec)?;
        let can_block = verified.policy.mode == Mode::Enforce
            && (verified.policy.raw_block_boundary.is_some()
                || verified
                    .signed
                    .payload
                    .topology
                    .rules
                    .iter()
                    .any(|r| r.action == RuleAction::HardBlock));
        let active = !verified.signed.payload.topology.rules.is_empty();

        Ok(AttackDetector {
            group,
            bundle: Arc::new(CompiledPolicyBundle {
                detector,
                snapshot: (*verified.policy).clone(),
                rule_entries,
                checks_csrf,
                can_block,
                active,
            }),
        })
    }
}

/// Builds the full SCEF-annotated CRS 4.30 rule catalog using the provided [`DetectionEngine`].
pub fn build_rule_catalog(
    engine: &dyn DetectionEngine,
) -> Result<AttackRuleCatalog, SecurityError> {
    let raw = engine.catalog()?.ok_or_else(|| SecurityError::Engine {
        engine: engine.engine_id(),
        message: "detection engine did not provide a rule catalog".into(),
    })?;
    let mut rules = Vec::with_capacity(raw.rules.len());
    for meta in &raw.rules {
        let spec = rule_spec_from_metadata(meta, RuleAction::Score);
        rules.push(CatalogRuleInfo {
            id: spec.id,
            category: spec.category,
            message: spec.message,
            paranoia: spec.paranoia,
            essential: spec.essential,
            balanced: spec.balanced,
            severity: spec.severity.as_str().to_owned(),
            confidence: spec.confidence.as_str().to_owned(),
            score: spec.weight,
            semantic_group: spec.semantic_group,
            family: spec.family,
        });
    }
    Ok(AttackRuleCatalog {
        crs_version: raw.ruleset_version,
        scoring_model: "scef_v2_1".into(),
        default_block_boundary: DEFAULT_RAW_BLOCK_BOUNDARY,
        rules,
    })
}

/// Exports the default CRS 4.30 rule catalog using `ZentinelEngine`.
#[cfg(feature = "engine-zentinel")]
pub fn attack_rule_catalog() -> Result<AttackRuleCatalog, SecurityError> {
    let engine = crate::engine::zentinel::ZentinelEngine::shared();
    build_rule_catalog(engine.as_ref())
}
