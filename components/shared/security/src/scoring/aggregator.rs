//! Four-layer SCEF v2.1 online evidence aggregator (§6, §11.2).

use super::evidence::{EvidenceInstance, RuleAction};
use super::topology::{Aggregation, CompiledTopology};
use crate::audit::FamilyContribution;
use crate::engine::RawFinding;
use crate::error::SecurityError;
use std::cmp::Reverse;

/// Fixed-capacity runtime evidence aggregator computing raw evidence units `U`.
#[derive(Debug, Clone)]
pub struct ScefAggregator<'a> {
    topology: &'a CompiledTopology,
    slot_max: Vec<u64>,
    slot_instance_counts: Vec<usize>,
    family_raw_sum: Vec<u64>,
    family_value: Vec<u64>,
    non_weak_total: u64,
    weak_raw_total: u64,
    combination_boost: u64,
    max_evidence_weight: u64,
    group_count: u32,
    max_instances_per_group: usize,
    instances: Vec<EvidenceInstance>,
    instances_truncated: bool,
    observed_rule_ids: Vec<u32>,
}

impl<'a> ScefAggregator<'a> {
    /// Allocates a bounded aggregator matching `topology` slot and family counts.
    pub fn new(topology: &'a CompiledTopology, max_instances_per_group: usize) -> Self {
        Self {
            topology,
            slot_max: vec![0; topology.slots.len()],
            slot_instance_counts: vec![0; topology.slots.len()],
            family_raw_sum: vec![0; topology.families.len()],
            family_value: vec![0; topology.families.len()],
            non_weak_total: 0,
            weak_raw_total: 0,
            combination_boost: 0,
            max_evidence_weight: 0,
            group_count: 0,
            max_instances_per_group: max_instances_per_group.max(1),
            instances: Vec::new(),
            instances_truncated: false,
            observed_rule_ids: Vec::new(),
        }
    }

    /// Records a single [`RawFinding`] from a detection engine in O(1) incremental time.
    pub fn record_finding(&mut self, finding: &RawFinding) -> Result<(), SecurityError> {
        let Some(compiled_rule) = self.topology.rule_map.get(&finding.rule_id) else {
            return Ok(());
        };
        if compiled_rule.spec.action == RuleAction::Monitor {
            self.observed_rule_ids.push(finding.rule_id);
            return Ok(());
        }
        // HardBlock rules still contribute their weight if non-zero for auditability unless zero-weighted.
        let slot_idx = compiled_rule.slot_idx;
        if self.slot_instance_counts[slot_idx] < self.max_instances_per_group {
            self.slot_instance_counts[slot_idx] += 1;
            self.instances.push(EvidenceInstance {
                rule_id: finding.rule_id,
                logical_field: finding.logical_field.clone(),
                view_id: finding.view_id.clone(),
            });
        } else {
            self.instances_truncated = true;
        }

        if compiled_rule.spec.action == RuleAction::Score {
            self.record_slot_units(slot_idx, compiled_rule.spec.weight)?;
        }
        Ok(())
    }

    /// Records explicit evidence units directly into a compiled `(semantic_group, scope)` slot (L1 `MAX` idempotence).
    pub fn record_slot_units(&mut self, slot_idx: usize, units: u64) -> Result<(), SecurityError> {
        let old_max = self.slot_max[slot_idx];
        if units <= old_max {
            return Ok(());
        }
        if old_max == 0 {
            self.group_count = self.group_count.saturating_add(1);
        }
        self.max_evidence_weight = self.max_evidence_weight.max(units);
        self.slot_max[slot_idx] = units;

        let delta = units - old_max;
        let family_idx = self.topology.slots[slot_idx].family_idx;
        let fam = &self.topology.families[family_idx];
        let old_fam_val = self.family_value[family_idx];

        let new_fam_raw = self.family_raw_sum[family_idx]
            .checked_add(delta)
            .ok_or(SecurityError::ScoreOverflow)?;
        self.family_raw_sum[family_idx] = new_fam_raw;

        let new_fam_val = match fam.aggregation {
            Aggregation::Max => old_fam_val.max(units),
            Aggregation::CappedSum { cap, .. } => new_fam_raw.min(cap),
            Aggregation::Sum => new_fam_raw,
        };
        self.family_value[family_idx] = new_fam_val;

        let fam_delta = new_fam_val - old_fam_val;
        if fam.is_weak_signal {
            self.weak_raw_total = self
                .weak_raw_total
                .checked_add(fam_delta)
                .ok_or(SecurityError::ScoreOverflow)?;
        } else {
            self.non_weak_total = self
                .non_weak_total
                .checked_add(fam_delta)
                .ok_or(SecurityError::ScoreOverflow)?;
        }
        Ok(())
    }

    /// Order-independent parallel merge of two aggregators over the same [`CompiledTopology`] (§6.5, §12.1).
    pub fn merge(&mut self, other: &ScefAggregator<'a>) -> Result<(), SecurityError> {
        if !std::ptr::eq(self.topology, other.topology) {
            return Err(SecurityError::InvalidConfig(
                "cannot merge aggregators from different topologies".into(),
            ));
        }
        for (idx, &other_val) in other.slot_max.iter().enumerate() {
            if other_val > self.slot_max[idx] {
                self.record_slot_units(idx, other_val)?;
            }
        }
        for (idx, &other_count) in other.slot_instance_counts.iter().enumerate() {
            if other_count == 0 {
                continue;
            }
            let combined = self.slot_instance_counts[idx].saturating_add(other_count);
            self.slot_instance_counts[idx] = combined.min(self.max_instances_per_group);
            if combined > self.max_instances_per_group {
                self.instances_truncated = true;
            }
        }
        self.instances_truncated |= other.instances_truncated;
        for id in &other.observed_rule_ids {
            self.observed_rule_ids.push(*id);
        }
        Ok(())
    }

    /// Returns total integer raw evidence units `U = U_base + B` (§6.3, §6.4).
    pub fn raw_units(&self) -> Result<u64, SecurityError> {
        let weak_capped = self.weak_raw_total.min(self.topology.weak_signal_budget);
        self.non_weak_total
            .checked_add(weak_capped)
            .and_then(|u_base| u_base.checked_add(self.combination_boost))
            .ok_or(SecurityError::ScoreOverflow)
    }

    pub fn slot_units(&self, slot_idx: usize) -> u64 {
        self.slot_max.get(slot_idx).copied().unwrap_or(0)
    }

    pub fn max_evidence_weight(&self) -> u64 {
        self.max_evidence_weight
    }

    pub fn group_count(&self) -> u32 {
        self.group_count
    }

    pub fn instances_truncated(&self) -> bool {
        self.instances_truncated
    }

    /// Returns non-zero family contributions ordered deterministically by `(Reverse(units), family_id)`.
    /// Note: weak-signal families reflect their capped effective share when the weak-signal budget binds.
    pub fn family_contributions(&self) -> Vec<FamilyContribution> {
        let mut out = Vec::new();
        let mut remaining_weak_budget = self.topology.weak_signal_budget;
        // Deterministic ordering across weak families before capping display breakdown
        let mut weak_entries: Vec<(usize, u64)> = self
            .topology
            .families
            .iter()
            .enumerate()
            .filter(|(idx, fam)| fam.is_weak_signal && self.family_value[*idx] > 0)
            .map(|(idx, _)| (idx, self.family_value[idx]))
            .collect();
        weak_entries.sort_by(|(ia, va), (ib, vb)| {
            Reverse(*va).cmp(&Reverse(*vb)).then_with(|| {
                self.topology.families[*ia]
                    .id
                    .cmp(&self.topology.families[*ib].id)
            })
        });

        for (idx, fam) in self.topology.families.iter().enumerate() {
            if !fam.is_weak_signal {
                let units = self.family_value[idx];
                if units > 0 {
                    out.push(FamilyContribution {
                        family_id: fam.id.clone(),
                        units,
                    });
                }
            }
        }
        for (idx, val) in weak_entries {
            let effective = val.min(remaining_weak_budget);
            remaining_weak_budget -= effective;
            if effective > 0 {
                out.push(FamilyContribution {
                    family_id: self.topology.families[idx].id.clone(),
                    units: effective,
                });
            }
        }
        out.sort_by(|a, b| {
            Reverse(a.units)
                .cmp(&Reverse(b.units))
                .then_with(|| a.family_id.cmp(&b.family_id))
        });
        out
    }
}
