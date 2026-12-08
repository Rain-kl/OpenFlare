//! Four-layer SCEF v2.1 online evidence aggregator (§6, §11.2).

use super::evidence::{EvidenceInstance, RuleAction};
use super::topology::{Aggregation, CombinationRelation, CompiledTopology};
use crate::audit::FamilyContribution;
use crate::engine::RawFinding;
use crate::error::SecurityError;
use std::cmp::Reverse;

#[derive(Debug, Clone, PartialEq, Eq)]
enum ViewBucket<'a> {
    ImplicitDefault,
    Exact(&'a str),
    Group(usize),
}

/// Fixed-capacity runtime evidence aggregator computing raw evidence units `U`.
#[derive(Debug, Clone)]
pub struct ScefAggregator<'a> {
    topology: &'a CompiledTopology,
    slot_max: Vec<u64>,
    slot_instance_counts: Vec<usize>,
    slot_instances: Vec<Vec<EvidenceInstance>>,
    family_raw_sum: Vec<u64>,
    family_value: Vec<u64>,
    non_weak_total: u64,
    weak_raw_total: u64,
    combination_boost: u64,
    max_evidence_weight: u64,
    group_count: u32,
    max_instances_per_group: usize,
    instances_truncated: bool,
    boost_dirty: bool,
    observed_rule_ids: Vec<u32>,
}

impl<'a> ScefAggregator<'a> {
    /// Allocates a bounded aggregator matching `topology` slot and family counts.
    pub fn new(topology: &'a CompiledTopology, max_instances_per_group: usize) -> Self {
        Self {
            topology,
            slot_max: vec![0; topology.slots.len()],
            slot_instance_counts: vec![0; topology.slots.len()],
            slot_instances: vec![Vec::new(); topology.slots.len()],
            family_raw_sum: vec![0; topology.families.len()],
            family_value: vec![0; topology.families.len()],
            non_weak_total: 0,
            weak_raw_total: 0,
            combination_boost: 0,
            max_evidence_weight: 0,
            group_count: 0,
            max_instances_per_group: max_instances_per_group.max(1),
            instances_truncated: false,
            boost_dirty: false,
            observed_rule_ids: Vec::new(),
        }
    }

    /// Records a single [`RawFinding`] and updates L4 combinations immediately.
    pub fn record_finding(&mut self, finding: &RawFinding) -> Result<(), SecurityError> {
        self.record_finding_deferred(finding)?;
        self.finalize()
    }

    /// Records a single [`RawFinding`] without recomputing L4 combinations until [`Self::finalize`].
    pub(crate) fn record_finding_deferred(
        &mut self,
        finding: &RawFinding,
    ) -> Result<(), SecurityError> {
        let Some(compiled_rule) = self.topology.rule_map.get(&finding.rule_id) else {
            return Ok(());
        };
        if compiled_rule.spec.action == RuleAction::Monitor {
            self.observed_rule_ids.push(finding.rule_id);
            return Ok(());
        }
        let slot_idx = compiled_rule.slot_idx;
        if compiled_rule.spec.action == RuleAction::Score {
            let instance = EvidenceInstance {
                rule_id: finding.rule_id,
                logical_field: finding
                    .logical_field
                    .as_deref()
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .map(str::to_owned),
                view_id: finding
                    .view_id
                    .as_deref()
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                    .map(str::to_owned),
                position: finding.position,
            };
            // Deduplicate identical instances BEFORE enforcing `max_instances_per_group` so
            // repeated hits on the same `(rule_id, logical_field, view_id, position)` cannot
            // exhaust distinct instance capacity or mark truncation spuriously.
            if !self.slot_instances[slot_idx].contains(&instance) {
                if self.slot_instance_counts[slot_idx] < self.max_instances_per_group {
                    self.slot_instances[slot_idx].push(instance);
                    self.slot_instance_counts[slot_idx] = self.slot_instances[slot_idx].len();
                    self.boost_dirty = true;
                } else {
                    if !self.instances_truncated {
                        self.instances_truncated = true;
                        self.boost_dirty = true;
                    }
                }
            }
            self.record_slot_units_internal(slot_idx, compiled_rule.spec.weight)?;
        }
        Ok(())
    }

    /// Flushes deferred L4 combination boost recomputation once after a finding batch.
    pub(crate) fn finalize(&mut self) -> Result<(), SecurityError> {
        if self.boost_dirty {
            self.recompute_combination_boost()?;
            self.boost_dirty = false;
        }
        Ok(())
    }

    /// Records explicit evidence units directly into a compiled `(semantic_group, scope)` slot (L1 `MAX` idempotence).
    pub fn record_slot_units(&mut self, slot_idx: usize, units: u64) -> Result<(), SecurityError> {
        self.record_slot_units_internal(slot_idx, units)?;
        self.finalize()
    }

    fn record_slot_units_internal(&mut self, slot_idx: usize, units: u64) -> Result<(), SecurityError> {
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
        self.boost_dirty = true;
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
                self.record_slot_units_internal(idx, other_val)?;
            }
        }
        for (idx, other_instances) in other.slot_instances.iter().enumerate() {
            for inst in other_instances {
                if !self.slot_instances[idx].contains(inst) {
                    if self.slot_instances[idx].len() < self.max_instances_per_group {
                        self.slot_instances[idx].push(inst.clone());
                        self.slot_instance_counts[idx] = self.slot_instances[idx].len();
                    } else {
                        self.instances_truncated = true;
                        break;
                    }
                }
            }
        }
        self.instances_truncated |= other.instances_truncated;
        for id in &other.observed_rule_ids {
            self.observed_rule_ids.push(*id);
        }
        self.boost_dirty = true;
        self.finalize()
    }

    fn recompute_combination_boost(&mut self) -> Result<(), SecurityError> {
        if !self.topology.combinations_enabled || self.topology.combinations.is_empty() {
            self.combination_boost = 0;
            return Ok(());
        }
        let mut family_raw_boost = vec![0u64; self.topology.combination_families.len()];
        for combo in &self.topology.combinations {
            if relation_satisfied(
                self.topology,
                &combo.required_step_slots,
                &self.slot_max,
                &self.slot_instances,
                None,
                combo.relation,
            ) {
                let entry = &mut family_raw_boost[combo.family_idx];
                *entry = entry
                    .checked_add(combo.boost)
                    .ok_or(SecurityError::ScoreOverflow)?;
            }
        }
        let mut total_boost = 0u64;
        for (idx, raw) in family_raw_boost.into_iter().enumerate() {
            let capped = match self.topology.combination_families[idx].cap {
                Some(cap) => raw.min(cap),
                None => raw,
            };
            total_boost = total_boost
                .checked_add(capped)
                .ok_or(SecurityError::ScoreOverflow)?;
        }
        self.combination_boost = total_boost;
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

    pub fn combination_boost(&self) -> u64 {
        self.combination_boost
    }

    pub(crate) fn slot_instances(&self) -> &[Vec<EvidenceInstance>] {
        &self.slot_instances
    }

    pub(crate) fn slot_max(&self) -> &[u64] {
        &self.slot_max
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

fn instance_meets_min(
    topology: &CompiledTopology,
    inst: &EvidenceInstance,
    min_weight: u64,
) -> bool {
    if min_weight == 0 {
        return true;
    }
    topology
        .rule(inst.rule_id)
        .is_some_and(|rule| rule.weight >= min_weight)
}

fn push_instance_view_buckets<'a>(
    topology: &'a CompiledTopology,
    inst: &'a EvidenceInstance,
    include_implicit_default: bool,
    out: &mut Vec<ViewBucket<'a>>,
) {
    match inst.view_id.as_deref() {
        Some(v) => {
            let exact = ViewBucket::Exact(v);
            if !out.contains(&exact) {
                out.push(exact);
            }
            if let Some(groups) = topology.compatible_views.get(v) {
                for &g in groups {
                    let b = ViewBucket::Group(g);
                    if !out.contains(&b) {
                        out.push(b);
                    }
                }
            }
        }
        None if include_implicit_default && !out.contains(&ViewBucket::ImplicitDefault) => {
            out.push(ViewBucket::ImplicitDefault);
        }
        None => {}
    }
}

fn instance_matches_view_bucket(
    topology: &CompiledTopology,
    inst: &EvidenceInstance,
    bucket: &ViewBucket<'_>,
) -> bool {
    match (inst.view_id.as_deref(), bucket) {
        (None, ViewBucket::ImplicitDefault) => true,
        (Some(v), ViewBucket::Exact(expected)) => v == *expected,
        (Some(v), ViewBucket::Group(g)) => topology
            .compatible_views
            .get(v)
            .is_some_and(|groups| groups.contains(g)),
        _ => false,
    }
}

fn collect_step0_view_buckets<'a>(
    topology: &'a CompiledTopology,
    step0_slots: &[usize],
    slot_instances: &'a [Vec<EvidenceInstance>],
    min_0: u64,
    include_implicit_default: bool,
    require_valid_position: bool,
) -> Vec<ViewBucket<'a>> {
    let mut candidates = Vec::new();
    for &slot_idx in step0_slots {
        for inst in &slot_instances[slot_idx] {
            if !instance_meets_min(topology, inst, min_0) {
                continue;
            }
            if require_valid_position && !matches!(inst.position, Some((s, e)) if s <= e) {
                continue;
            }
            push_instance_view_buckets(topology, inst, include_implicit_default, &mut candidates);
        }
    }
    candidates
}

pub(crate) fn relation_satisfied(
    topology: &CompiledTopology,
    steps: &[Vec<usize>],
    slot_max: &[u64],
    slot_instances: &[Vec<EvidenceInstance>],
    min_units_per_step: Option<&[u64]>,
    relation: CombinationRelation,
) -> bool {
    if steps.is_empty() {
        return false;
    }
    let step_min = |i: usize| min_units_per_step.and_then(|m| m.get(i).copied()).unwrap_or(0);

    match relation {
        CombinationRelation::RequestCooccurrence => steps.iter().enumerate().all(|(i, slots)| {
            let min_w = step_min(i);
            slots.iter().any(|&slot_idx| {
                if min_w > 0 {
                    slot_max[slot_idx] >= min_w
                } else {
                    slot_max[slot_idx] > 0 || !slot_instances[slot_idx].is_empty()
                }
            })
        }),
        CombinationRelation::SameLogicalField => {
            let mut candidates: Vec<&str> = Vec::new();
            let min_0 = step_min(0);
            for &slot_idx in &steps[0] {
                for inst in &slot_instances[slot_idx] {
                    if !instance_meets_min(topology, inst, min_0) {
                        continue;
                    }
                    if let Some(field) = inst.logical_field.as_deref() {
                        if !candidates.contains(&field) {
                            candidates.push(field);
                        }
                    }
                }
            }
            candidates.into_iter().any(|field| {
                steps[1..].iter().enumerate().all(|(offset, slots)| {
                    let min_w = step_min(offset + 1);
                    slots.iter().any(|&slot_idx| {
                        slot_instances[slot_idx].iter().any(|inst| {
                            instance_meets_min(topology, inst, min_w)
                                && inst.logical_field.as_deref() == Some(field)
                        })
                    })
                })
            })
        }
        CombinationRelation::CompatibleView => {
            let candidates =
                collect_step0_view_buckets(topology, &steps[0], slot_instances, step_min(0), false, false);
            candidates.into_iter().any(|bucket| {
                steps[1..].iter().enumerate().all(|(offset, slots)| {
                    let min_w = step_min(offset + 1);
                    slots.iter().any(|&slot_idx| {
                        slot_instances[slot_idx].iter().any(|inst| {
                            instance_meets_min(topology, inst, min_w)
                                && instance_matches_view_bucket(topology, inst, &bucket)
                        })
                    })
                })
            })
        }
        CombinationRelation::OrderedPosition => {
            let candidates =
                collect_step0_view_buckets(topology, &steps[0], slot_instances, step_min(0), true, true);
            candidates.into_iter().any(|bucket| {
                let mut min_end: Option<usize> = None;
                for (step_idx, slots) in steps.iter().enumerate() {
                    let min_w = step_min(step_idx);
                    let mut next_min_end: Option<usize> = None;
                    for &slot_idx in slots {
                        for inst in &slot_instances[slot_idx] {
                            if !instance_meets_min(topology, inst, min_w) {
                                continue;
                            }
                            let Some((start, end)) = inst.position else {
                                continue;
                            };
                            if start > end
                                || !instance_matches_view_bucket(topology, inst, &bucket)
                            {
                                continue;
                            }
                            if let Some(prev_end) = min_end {
                                if start < prev_end {
                                    continue;
                                }
                            }
                            next_min_end = Some(match next_min_end {
                                Some(cur) => cur.min(end),
                                None => end,
                            });
                        }
                    }
                    let Some(resolved) = next_min_end else {
                        return false;
                    };
                    min_end = Some(resolved);
                }
                true
            })
        }
    }
}
