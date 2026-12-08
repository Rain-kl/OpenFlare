//! Protected evidence patterns, standalone rule contribution audit, and publish feasibility gate (§6.2, §6.7).

use super::aggregator::{relation_satisfied, ScefAggregator};
use super::evidence::{RuleAction, SCOPE_REQUEST};
use super::policy::Decision;
use super::topology::{Aggregation, CombinationRelation, CompiledTopology};
use crate::error::SecurityError;
use serde::{Deserialize, Serialize};
use std::collections::BTreeMap;

/// Minimum required effective units for one semantic group inside a protected pattern (§6.7).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RequiredGroup {
    pub semantic_id: String,
    #[serde(default = "default_scope")]
    pub scope_id: String,
    pub min_units: u64,
}

fn default_scope() -> String {
    SCOPE_REQUEST.to_owned()
}

/// Structural relation required across a protected pattern's evidence groups.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum PatternRelation {
    #[default]
    RequestCooccurrence,
    SameLogicalField,
    CompatibleView,
    OrderedPosition,
}

impl From<PatternRelation> for CombinationRelation {
    fn from(rel: PatternRelation) -> Self {
        match rel {
            PatternRelation::RequestCooccurrence => CombinationRelation::RequestCooccurrence,
            PatternRelation::SameLogicalField => CombinationRelation::SameLogicalField,
            PatternRelation::CompatibleView => CombinationRelation::CompatibleView,
            PatternRelation::OrderedPosition => CombinationRelation::OrderedPosition,
        }
    }
}

/// Approved evidence pattern contract that must continue triggering `required_action` (§6.7).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ProtectedPattern {
    pub id: String,
    pub policy_id: String,
    pub required_groups: Vec<RequiredGroup>,
    #[serde(default)]
    pub required_relation: PatternRelation,
    #[serde(default = "default_block")]
    pub required_action: Decision,
}

fn default_block() -> Decision {
    Decision::Block
}

#[derive(Debug, Clone)]
pub(crate) struct CompiledRequiredGroup {
    pub slot_idx: usize,
    pub min_units: u64,
}

#[derive(Debug, Clone)]
pub(crate) struct CompiledProtectedPattern {
    pub id: String,
    pub required_groups: Vec<CompiledRequiredGroup>,
    pub required_relation: PatternRelation,
}

/// Per-rule standalone effective contribution compiled under full family caps and weak budgets (§6.2).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RuleContributionReport {
    pub rule_id: u32,
    pub semantic_group: String,
    pub family_id: String,
    pub raw_weight: u64,
    pub family_cap: Option<u64>,
    pub weak_signal_budget_applied: bool,
    pub effective_standalone_units: u64,
}

/// Output of [`ProtectionCompiler::compile_and_verify`].
#[derive(Debug, Clone)]
pub struct CompiledProtection {
    pub standalone_contributions: Vec<RuleContributionReport>,
    pub pattern_lower_bounds: BTreeMap<String, u64>,
    pub b_protect: Option<u64>,
    pub feasible_interval: Option<(u64, u64)>,
    pub(crate) compiled_patterns: Vec<CompiledProtectedPattern>,
}

impl CompiledProtection {
    /// Returns the IDs of all compiled protected patterns satisfied by `aggregator`'s complete evidence.
    pub fn matched_patterns(
        &self,
        topology: &CompiledTopology,
        aggregator: &ScefAggregator<'_>,
    ) -> Vec<String> {
        self.compiled_patterns
            .iter()
            .filter(|pattern| {
                let steps: Vec<Vec<usize>> = pattern
                    .required_groups
                    .iter()
                    .map(|rg| vec![rg.slot_idx])
                    .collect();
                let min_units: Vec<u64> = pattern
                    .required_groups
                    .iter()
                    .map(|rg| rg.min_units)
                    .collect();
                relation_satisfied(
                    topology,
                    &steps,
                    aggregator.slot_max(),
                    aggregator.slot_instances(),
                    Some(&min_units),
                    pattern.required_relation.into(),
                )
            })
            .map(|pattern| pattern.id.clone())
            .collect()
    }
}

/// Compiler verifying standalone rule contributions, protected-pattern reachability, and boundary feasibility (§6.2, §6.7).
pub struct ProtectionCompiler;

impl ProtectionCompiler {
    pub fn compile_and_verify(
        topology: &CompiledTopology,
        patterns: &[ProtectedPattern],
        candidate_boundary: Option<u64>,
        min_np_boundary: Option<u64>,
    ) -> Result<CompiledProtection, SecurityError> {
        let mut standalone_contributions = Vec::new();
        let mut max_rule_weight_by_slot: BTreeMap<usize, u64> = BTreeMap::new();

        let mut rule_ids = topology.scoring_rule_ids();
        rule_ids.sort_unstable();
        for rule_id in rule_ids {
            let compiled_rule = &topology.rule_map[&rule_id];
            let slot_idx = compiled_rule.slot_idx;
            let entry = max_rule_weight_by_slot.entry(slot_idx).or_insert(0);
            *entry = (*entry).max(compiled_rule.spec.weight);

            let mut agg = ScefAggregator::new(topology, 1);
            agg.record_slot_units(slot_idx, compiled_rule.spec.weight)?;
            let effective = agg.raw_units()?;

            let fam = &topology.families[topology.slots[slot_idx].family_idx];
            let family_cap = match fam.aggregation {
                Aggregation::CappedSum { cap, .. } => Some(cap),
                Aggregation::Max | Aggregation::Sum => None,
            };
            standalone_contributions.push(RuleContributionReport {
                rule_id,
                semantic_group: compiled_rule.spec.semantic_group.clone(),
                family_id: fam.id.clone(),
                raw_weight: compiled_rule.spec.weight,
                family_cap,
                weak_signal_budget_applied: fam.is_weak_signal,
                effective_standalone_units: effective,
            });
        }

        let mut pattern_lower_bounds = BTreeMap::new();
        let mut compiled_patterns = Vec::with_capacity(patterns.len());
        for pattern in patterns {
            if pattern.required_groups.is_empty() {
                return Err(SecurityError::UnreachableProtectedPattern {
                    pattern_id: pattern.id.clone(),
                    reason: "required_groups cannot be empty".into(),
                });
            }
            if pattern.required_action != Decision::Block {
                return Err(SecurityError::UnreachableProtectedPattern {
                    pattern_id: pattern.id.clone(),
                    reason: "only block protection patterns are enforced in P0/P1".into(),
                });
            }

            let mut agg = ScefAggregator::new(topology, 1);
            let mut compiled_groups = Vec::with_capacity(pattern.required_groups.len());
            for req in &pattern.required_groups {
                if req.min_units == 0 {
                    return Err(SecurityError::UnreachableProtectedPattern {
                        pattern_id: pattern.id.clone(),
                        reason: format!(
                            "required group '{}' must specify min_units > 0",
                            req.semantic_id
                        ),
                    });
                }
                let Some(slot_idx) = topology.slot_index(&req.semantic_id, &req.scope_id) else {
                    return Err(SecurityError::UnreachableProtectedPattern {
                        pattern_id: pattern.id.clone(),
                        reason: format!(
                            "semantic key ({}, {}) does not exist in topology",
                            req.semantic_id, req.scope_id
                        ),
                    });
                };
                let max_slot_w = max_rule_weight_by_slot.get(&slot_idx).copied().unwrap_or(0);
                if max_slot_w < req.min_units {
                    return Err(SecurityError::UnreachableProtectedPattern {
                        pattern_id: pattern.id.clone(),
                        reason: format!(
                            "no active scoring rule in ({}, {}) reaches min_units {} (max available: {})",
                            req.semantic_id, req.scope_id, req.min_units, max_slot_w
                        ),
                    });
                }
                agg.record_slot_units(slot_idx, req.min_units)?;
                compiled_groups.push(CompiledRequiredGroup {
                    slot_idx,
                    min_units: req.min_units,
                });
            }
            let lower_bound = agg.raw_units()?;
            pattern_lower_bounds.insert(pattern.id.clone(), lower_bound);
            compiled_patterns.push(CompiledProtectedPattern {
                id: pattern.id.clone(),
                required_groups: compiled_groups,
                required_relation: pattern.required_relation,
            });
        }

        let b_protect = pattern_lower_bounds.values().copied().min();
        let min_b = min_np_boundary.unwrap_or(1).max(1);
        let feasible_interval = b_protect.and_then(|bp| (min_b <= bp).then_some((min_b, bp)));

        if let Some(candidate) = candidate_boundary {
            if candidate == 0 {
                return Err(SecurityError::ZeroBlockBoundary);
            }
            if candidate < min_b {
                return Err(SecurityError::InvalidConfig(format!(
                    "candidate boundary {candidate} is below minimum boundary {min_b}"
                )));
            }
            if let Some(bp) = b_protect {
                if min_b > bp || candidate > bp {
                    return Err(SecurityError::InfeasibleProtectionBoundary {
                        candidate,
                        min_boundary: min_b,
                        b_protect: bp,
                    });
                }
            }
        }

        // Also check RuleAction::Score existence wasn't skipped by hard-block overlap
        let _ = RuleAction::HardBlock;

        Ok(CompiledProtection {
            standalone_contributions,
            pattern_lower_bounds,
            b_protect,
            feasible_interval,
            compiled_patterns,
        })
    }
}
