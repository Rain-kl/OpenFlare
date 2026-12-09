//! In-memory deterministic strategy engine for tests, benchmarks, and engine-swap verification.

use super::{
    CompiledDetector, CompiledEngineSpec, DetectionEngine, EngineCapabilities,
    EngineInspectionOutput, InspectionBudget, InspectionFailureReason, InspectionStatus,
    RawFinding,
};
use crate::error::SecurityError;
use crate::normalize::NormalizedRequest;
use crate::request::InspectionPhase;
use std::collections::BTreeSet;
use std::sync::{Arc, RwLock};

/// Match rule for [`FixtureEngine`] triggered when `needle` appears in the request URI, headers, or body.
#[derive(Debug, Clone)]
pub struct FixturePattern {
    pub rule_id: u32,
    pub needle: String,
    pub logical_field: Option<String>,
    pub hard_block: bool,
}

/// Lightweight deterministic [`DetectionEngine`] without external WAF dependencies.
#[derive(Default)]
pub struct FixtureEngine {
    patterns: Vec<FixturePattern>,
    forced_status: RwLock<Option<(InspectionStatus, Option<InspectionFailureReason>)>>,
}

impl FixtureEngine {
    pub fn with_patterns(patterns: Vec<FixturePattern>) -> Self {
        Self {
            patterns,
            forced_status: RwLock::new(None),
        }
    }

    pub fn set_forced_status(
        &self,
        status: Option<(InspectionStatus, Option<InspectionFailureReason>)>,
    ) {
        if let Ok(mut guard) = self.forced_status.write() {
            *guard = status;
        }
    }
}

impl DetectionEngine for FixtureEngine {
    fn engine_id(&self) -> &'static str {
        "fixture"
    }

    fn capabilities(&self) -> EngineCapabilities {
        EngineCapabilities {
            engine_id: "fixture",
            engine_version: "1.0.0",
            supports_body_inspection: true,
            supports_cooperative_cancel: true,
            supports_matched_data: true,
        }
    }

    fn compile(
        &self,
        spec: &CompiledEngineSpec,
    ) -> Result<Arc<dyn CompiledDetector>, SecurityError> {
        let forced = self.forced_status.read().ok().and_then(|g| *g);
        let active: Vec<FixturePattern> = if spec.active_rule_ids.is_empty() {
            Vec::new()
        } else {
            self.patterns
                .iter()
                .filter(|p| spec.active_rule_ids.contains(&p.rule_id))
                .cloned()
                .collect()
        };
        Ok(Arc::new(FixtureDetector {
            active,
            hard_block_ids: spec.hard_block_rule_ids.clone(),
            forced_status: forced,
        }))
    }
}

struct FixtureDetector {
    active: Vec<FixturePattern>,
    hard_block_ids: BTreeSet<u32>,
    forced_status: Option<(InspectionStatus, Option<InspectionFailureReason>)>,
}

impl CompiledDetector for FixtureDetector {
    fn engine_id(&self) -> &'static str {
        "fixture"
    }

    fn inspect(
        &self,
        request: &NormalizedRequest<'_>,
        phase: InspectionPhase,
        budget: &InspectionBudget,
    ) -> Result<EngineInspectionOutput, SecurityError> {
        let mut output = EngineInspectionOutput::from_normalized(request, phase);
        if let Some((status, reason)) = self.forced_status {
            output.status = status;
            output.failure_reason = reason;
        }

        if matches!(
            output.status,
            InspectionStatus::Failed | InspectionStatus::Timeout
        ) {
            return Ok(output);
        }

        let body_text = request
            .body_prep
            .payload
            .as_deref()
            .map(|b| String::from_utf8_lossy(b))
            .unwrap_or_default();

        for pattern in &self.active {
            let match_loc = request
                .full_uri
                .find(&pattern.needle)
                .map(|start| ("uri", (start, start + pattern.needle.len())))
                .or_else(|| {
                    request.raw.headers.iter().find_map(|(_, v)| {
                        v.to_str().ok().and_then(|value| {
                            value
                                .find(&pattern.needle)
                                .map(|start| ("header", (start, start + pattern.needle.len())))
                        })
                    })
                })
                .or_else(|| {
                    (!body_text.is_empty())
                        .then(|| body_text.find(&pattern.needle))
                        .flatten()
                        .map(|start| ("body", (start, start + pattern.needle.len())))
                });
            if let Some((view, position)) = match_loc {
                if output.findings.len() < budget.max_findings {
                    output.findings.push(RawFinding {
                        engine_id: "fixture".into(),
                        rule_id: pattern.rule_id,
                        logical_field: pattern.logical_field.clone(),
                        view_id: Some(view.to_owned()),
                        position: Some(position),
                        summary: None,
                        phase,
                    });
                } else {
                    output.findings_truncated = true;
                }
                if (pattern.hard_block || self.hard_block_ids.contains(&pattern.rule_id))
                    && !output.hard_block_rule_ids.contains(&pattern.rule_id)
                {
                    output.hard_block_rule_ids.push(pattern.rule_id);
                }
            }
        }

        if output.findings_truncated && output.status == InspectionStatus::Complete {
            output.status = InspectionStatus::Partial;
            output.failure_reason = Some(InspectionFailureReason::TruncatedInstances);
        }
        Ok(output)
    }
}
