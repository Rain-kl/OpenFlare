//! `zentinel-modsec` implementation of the [`DetectionEngine`] strategy interface.

mod crs;

use super::{
    CompiledDetector, CompiledEngineSpec, DetectionEngine, EngineCapabilities,
    EngineInspectionOutput, EngineRuleCatalog, InspectionBudget, InspectionFailureReason,
    InspectionStatus, RawFinding,
};
use crate::error::SecurityError;
use crate::normalize::NormalizedRequest;
use crate::request::InspectionPhase;
use crs::CrsRuleSource;
use std::collections::{BTreeSet, HashMap, HashSet};
use std::sync::{Arc, Mutex, OnceLock};
use zentinel_modsec::{variables::MutableCollection, ModSecurity};

type DetectorCacheKey = (BTreeSet<u32>, BTreeSet<u32>);

const MAX_CACHED_DETECTORS: usize = 64;

static SHARED_CRS_SOURCE: OnceLock<Result<Arc<CrsRuleSource>, String>> = OnceLock::new();
static SHARED_CATALOG: OnceLock<Result<EngineRuleCatalog, String>> = OnceLock::new();
static SHARED_ZENTINEL_ENGINE: OnceLock<Arc<ZentinelEngine>> = OnceLock::new();

fn shared_crs_source() -> Result<&'static Arc<CrsRuleSource>, SecurityError> {
    let entry = SHARED_CRS_SOURCE.get_or_init(|| {
        CrsRuleSource::load()
            .map(Arc::new)
            .map_err(|err| err.to_string())
    });
    entry.as_ref().map_err(|msg| SecurityError::Engine {
        engine: "zentinel-modsec",
        message: msg.clone(),
    })
}

fn shared_crs_catalog() -> Result<EngineRuleCatalog, SecurityError> {
    let entry = SHARED_CATALOG.get_or_init(|| {
        let source = shared_crs_source().map_err(|err| err.to_string())?;
        source.catalog().map_err(|err| err.to_string())
    });
    entry.clone().map_err(|msg| SecurityError::Engine {
        engine: "zentinel-modsec",
        message: msg,
    })
}

/// [`DetectionEngine`] adapter wrapping `zentinel-modsec` and vendored OWASP CRS 4.30.
#[derive(Default)]
pub struct ZentinelEngine {
    cache: Mutex<HashMap<DetectorCacheKey, Arc<ZentinelDetector>>>,
}

impl ZentinelEngine {
    pub fn new() -> Self {
        Self::default()
    }

    /// Returns the process-wide shared `ZentinelEngine` reusing compiled rulesets across reloads.
    pub fn shared() -> Arc<Self> {
        Arc::clone(SHARED_ZENTINEL_ENGINE.get_or_init(|| Arc::new(Self::new())))
    }

    fn rule_source(&self) -> Result<&'static Arc<CrsRuleSource>, SecurityError> {
        shared_crs_source()
    }
}

impl DetectionEngine for ZentinelEngine {
    fn engine_id(&self) -> &'static str {
        "zentinel-modsec"
    }

    fn capabilities(&self) -> EngineCapabilities {
        EngineCapabilities {
            engine_id: "zentinel-modsec",
            engine_version: crs::CRS_VERSION,
            supports_body_inspection: true,
            supports_cooperative_cancel: false,
            supports_matched_data: true,
        }
    }

    fn catalog(&self) -> Result<Option<EngineRuleCatalog>, SecurityError> {
        Ok(Some(shared_crs_catalog()?))
    }

    fn compile(
        &self,
        spec: &CompiledEngineSpec,
    ) -> Result<Arc<dyn CompiledDetector>, SecurityError> {
        let cache_key = (
            spec.active_rule_ids.clone(),
            spec.hard_block_rule_ids.clone(),
        );
        if let Ok(guard) = self.cache.lock() {
            if let Some(cached) = guard.get(&cache_key) {
                return Ok(Arc::clone(cached) as Arc<dyn CompiledDetector>);
            }
        }
        let ruleset = self
            .rule_source()?
            .compile_rule_ids(&spec.active_rule_ids)?;
        let detector = Arc::new(ZentinelDetector {
            modsec: ModSecurity::new(ruleset),
            active_rule_ids: spec.active_rule_ids.clone(),
            hard_block_rule_ids: spec.hard_block_rule_ids.clone(),
            checks_csrf: spec.active_rule_ids.contains(&11151)
                || spec.active_rule_ids.contains(&11152),
        });
        if let Ok(mut guard) = self.cache.lock() {
            if guard.len() >= MAX_CACHED_DETECTORS && !guard.contains_key(&cache_key) {
                guard.clear();
            }
            guard.insert(cache_key, Arc::clone(&detector));
        }
        Ok(detector)
    }
}

struct ZentinelDetector {
    modsec: ModSecurity,
    active_rule_ids: BTreeSet<u32>,
    hard_block_rule_ids: BTreeSet<u32>,
    checks_csrf: bool,
}

impl CompiledDetector for ZentinelDetector {
    fn engine_id(&self) -> &'static str {
        "zentinel-modsec"
    }

    fn inspect(
        &self,
        request: &NormalizedRequest<'_>,
        phase: InspectionPhase,
        budget: &InspectionBudget,
    ) -> Result<EngineInspectionOutput, SecurityError> {
        let mut output = EngineInspectionOutput::from_normalized(request, phase);
        if self.active_rule_ids.is_empty() {
            return Ok(output);
        }

        let map_err = |err: zentinel_modsec::Error| SecurityError::Engine {
            engine: "zentinel-modsec",
            message: err.to_string(),
        };

        let mut tx = self.modsec.new_transaction();
        tx.set_client_addr(request.raw.remote_addr, 0);
        tx.set_server_name(request.raw.host);
        if self.checks_csrf {
            if let Some(signal) = request.csrf_signal {
                tx.tx_mut()
                    .set("openflare_csrf_context".to_string(), signal.to_string());
            }
        }
        tx.process_uri(
            &request.full_uri,
            request.raw.method,
            request.raw.protocol_str(),
        )
        .map_err(map_err)?;

        for (name, value) in request.raw.headers {
            tx.add_request_header_bytes(name.as_str().as_bytes(), value.as_bytes())
                .map_err(map_err)?;
        }
        if !request.raw.headers.contains_key(http::header::HOST)
            && !request.raw.authority.is_empty()
        {
            tx.add_request_header("host", request.raw.authority)
                .map_err(map_err)?;
        }
        tx.process_request_headers().map_err(map_err)?;
        if let Some(payload) = request.body_prep.payload.as_deref() {
            tx.append_request_body(payload).map_err(map_err)?;
        }
        tx.process_request_body().map_err(map_err)?;

        let matched_rule_ids: HashSet<u32> = tx
            .matched_rules()
            .iter()
            .filter_map(|id_str| id_str.parse::<u32>().ok())
            .filter(|id| self.active_rule_ids.contains(id))
            .collect();
        if matched_rule_ids.is_empty() {
            return Ok(output);
        }

        let mut emitted_rule_ids = HashSet::new();
        for data in tx.matched_data() {
            let Some(rule_id) = data
                .rule_id
                .as_deref()
                .and_then(|id| id.parse::<u32>().ok())
                .filter(|id| matched_rule_ids.contains(id))
            else {
                continue;
            };
            emitted_rule_ids.insert(rule_id);
            if output.findings.len() < budget.max_findings {
                output.findings.push(RawFinding {
                    engine_id: "zentinel-modsec".into(),
                    rule_id,
                    logical_field: Some(data.variable.clone()),
                    view_id: None,
                    position: None,
                    summary: None,
                    phase,
                });
            } else {
                output.findings_truncated = true;
            }
            if self.hard_block_rule_ids.contains(&rule_id)
                && !output.hard_block_rule_ids.contains(&rule_id)
            {
                output.hard_block_rule_ids.push(rule_id);
            }
        }

        let mut remaining_rule_ids: Vec<u32> = matched_rule_ids
            .into_iter()
            .filter(|id| !emitted_rule_ids.contains(id))
            .collect();
        remaining_rule_ids.sort_unstable();
        for rule_id in remaining_rule_ids {
            if self.hard_block_rule_ids.contains(&rule_id)
                && !output.hard_block_rule_ids.contains(&rule_id)
            {
                output.hard_block_rule_ids.push(rule_id);
            }
            if emitted_rule_ids.insert(rule_id) {
                if output.findings.len() < budget.max_findings {
                    output.findings.push(RawFinding {
                        engine_id: "zentinel-modsec".into(),
                        rule_id,
                        logical_field: None,
                        view_id: None,
                        position: None,
                        summary: None,
                        phase,
                    });
                } else {
                    output.findings_truncated = true;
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

#[cfg(test)]
mod request_metadata_tests {
    use super::*;
    use crate::request::SecurityRequest;
    use http::{HeaderMap, HeaderValue, Version};

    #[test]
    fn normal_requests_reach_the_engine_with_protocol_and_header_bytes_intact() {
        // These local, observation-only rules match normal metadata; no socket or origin is used.
        let mut headers = HeaderMap::new();
        headers.append("x-display-name", HeaderValue::from_static("Paris"));
        headers.append(
            "x-display-name",
            HeaderValue::from_bytes("Montréal".as_bytes()).unwrap(),
        );
        for (version, label) in [
            (Version::HTTP_10, "HTTP/1.0"),
            (Version::HTTP_11, "HTTP/1.1"),
            (Version::HTTP_2, "HTTP/2.0"),
            (Version::HTTP_3, "HTTP/3"),
        ] {
            let rules = format!(
                r#"SecRuleEngine DetectionOnly
SecRule REQUEST_PROTOCOL "@streq {label}" "id:101,phase:1,pass,log"
SecRule REQUEST_HEADERS:X-Display-Name "@contains Montréal" "id:102,phase:1,pass,log"
"#
            );
            let detector = ZentinelDetector {
                modsec: ModSecurity::from_string(&rules).unwrap(),
                active_rule_ids: BTreeSet::from([101, 102]),
                hard_block_rule_ids: BTreeSet::new(),
                checks_csrf: false,
            };
            let raw = SecurityRequest {
                method: "GET",
                host: "example.test",
                authority: "example.test",
                path: "/",
                query: "",
                remote_addr: "192.0.2.1",
                headers: &headers,
                version,
                https: true,
                trusted_https: false,
                body: None,
                body_truncated_by_proxy: false,
                ignored_cookie_names: &[],
            };
            let req = NormalizedRequest::prepare(&raw, InspectionPhase::HeadersOnly, 0, false);
            let observed = detector
                .inspect(
                    &req,
                    InspectionPhase::HeadersOnly,
                    &InspectionBudget::default(),
                )
                .unwrap();
            assert_eq!(observed.status, InspectionStatus::Complete);
            let ids = observed
                .findings
                .iter()
                .map(|finding| finding.rule_id)
                .collect::<BTreeSet<_>>();
            assert_eq!(ids, BTreeSet::from([101, 102]), "{label}");
        }
    }
}
