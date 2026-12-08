//! SCEF v2.1 evidence topology definition, validation, and dense ID compilation (§6, §11.2).

use super::evidence::{RuleAction, RuleSpec, MAX_RULE_WEIGHT, SCOPE_REQUEST};
use crate::error::SecurityError;
use serde::{Deserialize, Serialize};
use std::collections::{HashMap, HashSet};

/// Second-layer correlation family aggregation function (§6.2).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum Aggregation {
    Max,
    CappedSum {
        cap: u64,
        #[serde(default = "default_true")]
        cap_limits_stacking_only: bool,
    },
    Sum,
}

fn default_true() -> bool {
    true
}

/// Correlation family configuration forming a non-overlapping partition of semantic groups (§6.2).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct FamilySpec {
    pub id: String,
    pub aggregation: Aggregation,
    #[serde(default)]
    pub is_weak_signal: bool,
}

/// Fourth-layer positive combination relation constraint (§6.4; P2 readiness).
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum CombinationRelation {
    RequestCooccurrence,
    SameLogicalField,
    CompatibleView,
    OrderedPosition,
}

/// Declarative positive-only combination rule (§6.4; disabled in P0/P1 when `combinations_enabled = false`).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct CombinationRuleSpec {
    pub id: String,
    pub combination_family: String,
    pub required_semantic_groups: Vec<String>,
    pub relation: CombinationRelation,
    pub boost: u64,
}

/// Serializable SCEF v2.1 scoring topology manifest.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct TopologyManifest {
    pub schema_version: u32,
    pub group_and_family_version: String,
    pub weight_version: String,
    pub weak_signal_budget: u64,
    #[serde(default)]
    pub combinations_enabled: bool,
    #[serde(default = "default_approved_scopes")]
    pub approved_scopes: Vec<String>,
    pub families: Vec<FamilySpec>,
    pub rules: Vec<RuleSpec>,
    #[serde(default)]
    pub combinations: Vec<CombinationRuleSpec>,
}

fn default_approved_scopes() -> Vec<String> {
    vec![SCOPE_REQUEST.to_owned()]
}

#[derive(Debug, Clone)]
pub(crate) struct CompiledSlot {
    pub family_idx: usize,
}

#[derive(Debug, Clone)]
pub(crate) struct CompiledFamily {
    pub id: String,
    pub aggregation: Aggregation,
    pub is_weak_signal: bool,
}

#[derive(Debug, Clone)]
pub(crate) struct CompiledRule {
    pub spec: RuleSpec,
    pub slot_idx: usize,
}

/// Validated, immutable dense-indexed scoring topology for O(1) runtime aggregation (§11.2).
#[derive(Debug, Clone)]
pub struct CompiledTopology {
    pub schema_version: u32,
    pub group_and_family_version: String,
    pub weight_version: String,
    pub weak_signal_budget: u64,
    pub combinations_enabled: bool,
    pub(crate) slots: Vec<CompiledSlot>,
    pub(crate) slot_lookup: HashMap<(String, String), usize>,
    pub(crate) families: Vec<CompiledFamily>,
    pub(crate) rule_map: HashMap<u32, CompiledRule>,
}

impl CompiledTopology {
    /// Validates and compiles a [`TopologyManifest`] into dense IDs, rejecting partition, weight, or cap violations.
    pub fn compile(manifest: TopologyManifest) -> Result<Self, SecurityError> {
        let scopes: HashSet<String> = if manifest.approved_scopes.is_empty() {
            default_approved_scopes().into_iter().collect()
        } else {
            manifest.approved_scopes.into_iter().collect()
        };

        let mut families = Vec::with_capacity(manifest.families.len());
        let mut family_indices = HashMap::with_capacity(manifest.families.len());
        for fam in manifest.families {
            let idx = families.len();
            if family_indices.insert(fam.id.clone(), idx).is_some() {
                return Err(SecurityError::InvalidConfig(format!(
                    "duplicate family id '{}'",
                    fam.id
                )));
            }
            families.push(CompiledFamily {
                id: fam.id,
                aggregation: fam.aggregation,
                is_weak_signal: fam.is_weak_signal,
            });
        }

        let mut group_to_family: HashMap<String, String> = HashMap::new();
        let mut slot_lookup: HashMap<(String, String), usize> = HashMap::new();
        let mut slots = Vec::new();
        let mut rule_map = HashMap::with_capacity(manifest.rules.len());
        let mut family_max_active_weight: HashMap<usize, u64> = HashMap::new();

        for rule in manifest.rules {
            if rule.weight > MAX_RULE_WEIGHT {
                return Err(SecurityError::WeightOutOfRange {
                    rule_id: rule.id,
                    weight: rule.weight,
                    max: MAX_RULE_WEIGHT,
                });
            }
            if !scopes.contains(&rule.scope) {
                return Err(SecurityError::UnapprovedScope {
                    rule_id: rule.id,
                    scope: rule.scope.clone(),
                });
            }
            let Some(&family_idx) = family_indices.get(&rule.family) else {
                return Err(SecurityError::UnknownFamily {
                    rule_id: rule.id,
                    family: rule.family.clone(),
                });
            };
            if let Some(prev_family) = group_to_family.get(&rule.semantic_group) {
                if prev_family != &rule.family {
                    return Err(SecurityError::ConflictingSemanticGroupFamily {
                        group: rule.semantic_group.clone(),
                        first: prev_family.clone(),
                        second: rule.family.clone(),
                    });
                }
            } else {
                group_to_family.insert(rule.semantic_group.clone(), rule.family.clone());
            }

            if rule.action == RuleAction::Score {
                let entry = family_max_active_weight.entry(family_idx).or_insert(0);
                *entry = (*entry).max(rule.weight);
            }

            let key = (rule.semantic_group.clone(), rule.scope.clone());
            let slot_idx = match slot_lookup.get(&key) {
                Some(&idx) => idx,
                None => {
                    let idx = slots.len();
                    slots.push(CompiledSlot { family_idx });
                    slot_lookup.insert(key, idx);
                    idx
                }
            };

            let rule_id = rule.id;
            if rule_map
                .insert(
                    rule_id,
                    CompiledRule {
                        spec: rule,
                        slot_idx,
                    },
                )
                .is_some()
            {
                return Err(SecurityError::DuplicateRuleId(rule_id));
            }
        }

        // Enforce §6.2: when a family declares `cap_limits_stacking_only`, cap >= max active rule weight.
        for (idx, fam) in families.iter().enumerate() {
            if let Aggregation::CappedSum {
                cap,
                cap_limits_stacking_only: true,
            } = fam.aggregation
            {
                let max_w = family_max_active_weight.get(&idx).copied().unwrap_or(0);
                if cap < max_w {
                    return Err(SecurityError::FamilyCapBelowRuleWeight {
                        family: fam.id.clone(),
                        cap,
                        max_rule_weight: max_w,
                    });
                }
            }
        }

        // Validate combination declarations (§6.4): positive non-empty semantic groups only.
        let mut combo_ids = HashSet::new();
        for combo in &manifest.combinations {
            if !combo_ids.insert(&combo.id) {
                return Err(SecurityError::InvalidCombination {
                    id: combo.id.clone(),
                    reason: "duplicate combination ID".into(),
                });
            }
            if combo.required_semantic_groups.is_empty() {
                return Err(SecurityError::InvalidCombination {
                    id: combo.id.clone(),
                    reason: "required_semantic_groups must not be empty".into(),
                });
            }
            for group in &combo.required_semantic_groups {
                if !group_to_family.contains_key(group) {
                    return Err(SecurityError::InvalidCombination {
                        id: combo.id.clone(),
                        reason: format!("unknown semantic group '{group}'"),
                    });
                }
            }
        }

        Ok(Self {
            schema_version: manifest.schema_version,
            group_and_family_version: manifest.group_and_family_version,
            weight_version: manifest.weight_version,
            weak_signal_budget: manifest.weak_signal_budget,
            combinations_enabled: manifest.combinations_enabled,
            slots,
            slot_lookup,
            families,
            rule_map,
        })
    }

    pub fn rule(&self, rule_id: u32) -> Option<&RuleSpec> {
        self.rule_map.get(&rule_id).map(|compiled| &compiled.spec)
    }

    pub fn scoring_rule_ids(&self) -> Vec<u32> {
        let mut ids: Vec<u32> = self
            .rule_map
            .values()
            .filter(|r| r.spec.action == RuleAction::Score)
            .map(|r| r.spec.id)
            .collect();
        ids.sort_unstable();
        ids
    }

    pub fn all_rule_ids(&self) -> Vec<u32> {
        let mut ids: Vec<u32> = self.rule_map.keys().copied().collect();
        ids.sort_unstable();
        ids
    }

    pub(crate) fn slot_index(&self, semantic_group: &str, scope: &str) -> Option<usize> {
        self.slot_lookup
            .get(&(semantic_group.to_owned(), scope.to_owned()))
            .copied()
    }
}
