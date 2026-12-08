//! Composite detection engine merging outputs across multiple independent strategy detectors.

use super::{
    CompiledDetector, CompiledEngineSpec, DetectionEngine, EngineCapabilities,
    EngineInspectionOutput, InspectionBudget, InspectionStatus,
};
use crate::error::SecurityError;
use crate::normalize::NormalizedRequest;
use crate::request::InspectionPhase;
use std::sync::Arc;

/// Composite [`DetectionEngine`] that compiles and merges multiple child strategies.
pub struct CompositeEngine {
    engines: Vec<Arc<dyn DetectionEngine>>,
}

impl CompositeEngine {
    pub fn new(engines: Vec<Arc<dyn DetectionEngine>>) -> Self {
        Self { engines }
    }
}

impl DetectionEngine for CompositeEngine {
    fn engine_id(&self) -> &'static str {
        "composite"
    }

    fn capabilities(&self) -> EngineCapabilities {
        let caps: Vec<_> = self.engines.iter().map(|e| e.capabilities()).collect();
        EngineCapabilities {
            engine_id: "composite",
            engine_version: "1.0.0",
            supports_body_inspection: caps.iter().any(|c| c.supports_body_inspection),
            supports_cooperative_cancel: !caps.is_empty()
                && caps.iter().all(|c| c.supports_cooperative_cancel),
            supports_matched_data: caps.iter().any(|c| c.supports_matched_data),
        }
    }

    fn compile(
        &self,
        spec: &CompiledEngineSpec,
    ) -> Result<Arc<dyn CompiledDetector>, SecurityError> {
        let mut detectors = Vec::with_capacity(self.engines.len());
        for engine in &self.engines {
            detectors.push(engine.compile(spec)?);
        }
        Ok(Arc::new(CompositeDetector::new(detectors)))
    }
}

/// Composite [`CompiledDetector`] combining raw findings and statuses from child detectors.
pub struct CompositeDetector {
    detectors: Vec<Arc<dyn CompiledDetector>>,
}

impl CompositeDetector {
    pub fn new(detectors: Vec<Arc<dyn CompiledDetector>>) -> Self {
        Self { detectors }
    }
}

impl CompiledDetector for CompositeDetector {
    fn engine_id(&self) -> &'static str {
        "composite"
    }

    fn inspect(
        &self,
        request: &NormalizedRequest<'_>,
        phase: InspectionPhase,
        budget: &InspectionBudget,
    ) -> Result<EngineInspectionOutput, SecurityError> {
        let mut combined = EngineInspectionOutput::complete();
        for detector in &self.detectors {
            let output = detector.inspect(request, phase, budget)?;
            combined.status = combined.status.combine(output.status);
            if combined.failure_reason.is_none() {
                combined.failure_reason = output.failure_reason;
            }
            combined.findings_truncated |= output.findings_truncated;
            for rule_id in output.hard_block_rule_ids {
                if !combined.hard_block_rule_ids.contains(&rule_id) {
                    combined.hard_block_rule_ids.push(rule_id);
                }
            }
            for finding in output.findings {
                if combined.findings.len() < budget.max_findings {
                    combined.findings.push(finding);
                } else {
                    combined.findings_truncated = true;
                    break;
                }
            }
        }
        if combined.findings_truncated && combined.status == InspectionStatus::Complete {
            combined.status = InspectionStatus::Partial;
            combined
                .failure_reason
                .get_or_insert(super::InspectionFailureReason::TruncatedInstances);
        }
        Ok(combined)
    }
}
