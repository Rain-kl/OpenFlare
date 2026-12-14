use super::pow::pow_policy_required;
use super::{parse_normalized_ip, RequestContext};
use crate::protocol::config::{
    PoWConfig, Route, WafDocument, WafIPGroup, WafPathMatch, WafRuleGroup,
};
use openflare_security::{
    attack::{
        AttackDetector, AttackEnginePool, AttackGroupConfig, AttackInspectionResult,
        LegacyAttackConfig,
    },
    audit::{RequestPreview, RuleMatch, SecurityAudit},
    engine::InspectionBudget,
    features::{CompiledIpSet, CompiledUaCheck, UaCheckConfig},
    normalize::skips_body_for_content_type,
    request::{InspectionCapability, InspectionPhase, SecurityRequest},
    scoring::{Decision, DecisionBranch},
    InspectionFailureReason, InspectionStatus, SnapshotRegistry, SnapshotVerifyKeyRing,
};
use regex::Regex;
use serde::{Deserialize, Serialize};
use std::{collections::HashMap, sync::Arc};

#[derive(Debug, PartialEq, Eq)]
pub enum WafDecision {
    Allow,
    Block { status: u16, body: String },
    Takeover(Box<PoWConfig>),
}

#[derive(Debug, PartialEq)]
pub enum WafPrecheck {
    Complete(WafDecision, Option<Box<WafAudit>>),
    NeedsBody,
}

enum GraphOutcome {
    Decided(WafDecision, Option<WafAudit>),
    AllowNeedsBody(Option<WafAudit>),
    NeedsBody,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct WafAudit {
    pub action: String,
    pub reason: String,
    pub method: String,
    pub https: bool,
    pub flow_id: u64,
    pub flow_name: String,
    pub flow_node_id: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub attack_group_id: Option<u64>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub attack_group_name: String,
    #[serde(default, skip_serializing_if = "is_zero_u32")]
    pub anomaly_score: u32,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub rules: Vec<RuleMatch>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub request: Option<WafRequestPreview>,
    #[serde(flatten, default, skip_serializing_if = "Option::is_none")]
    pub scef: Option<SecurityAudit>,
    // Transferred once to the log envelope, independent of the legacy primary audit.
    #[serde(skip)]
    pub(crate) detections: DetectionBatch,
}

const MAX_DETECTIONS: usize = 32;

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
struct DetectionEvent {
    event_id: String,
    flow_id: u64,
    flow_node_id: Box<str>,
    reason: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    attack_group_id: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    rule_id: Option<u32>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    rule_level: String,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    effective_attack_rule: bool,
}

#[derive(Debug, Clone, PartialEq, Default, Serialize, Deserialize)]
pub(crate) struct DetectionBatch {
    events: Vec<DetectionEvent>,
    truncated: bool,
}

impl DetectionBatch {
    pub(crate) fn heap_bytes(&self) -> usize {
        self.events.capacity() * std::mem::size_of::<DetectionEvent>()
            + self
                .events
                .iter()
                .map(|event| {
                    event.event_id.capacity()
                        + event.flow_node_id.len()
                        + event.reason.capacity()
                        + event.rule_level.capacity()
                })
                .sum::<usize>()
    }
}

fn is_zero_u32(value: &u32) -> bool {
    *value == 0
}

pub type WafRequestPreview = RequestPreview;

impl WafAudit {
    pub(crate) fn heap_bytes(&self) -> usize {
        self.action.capacity()
            + self.reason.capacity()
            + self.method.capacity()
            + self.flow_name.capacity()
            + self.flow_node_id.capacity()
            + self.attack_group_name.capacity()
            + self.rules.capacity() * std::mem::size_of::<RuleMatch>()
            + self
                .rules
                .iter()
                .map(|rule| {
                    rule.category.capacity() + rule.message.capacity() + rule.level.capacity()
                })
                .sum::<usize>()
            + self
                .request
                .as_ref()
                .map_or(0, |request| request.message.capacity())
            + self.scef.as_ref().map_or(0, SecurityAudit::heap_bytes)
    }

    // Keep the primary audit first, not the sequence of execution. An observation
    // is evidence, not an independent assertion that the request was blocked.
    fn collect_detections(&mut self) {
        if !self.detections.events.is_empty() {
            return;
        }
        let node = &self.flow_node_id;
        // A user-defined graph key may be large. Never alias it with a valid prefix.
        let node = if node.len() <= 128 {
            node.as_str()
        } else {
            self.detections.truncated = true;
            ""
        };
        let count = self.rules.len().max(1);
        self.detections.truncated |= count > MAX_DETECTIONS;
        self.detections.events.reserve(count.min(MAX_DETECTIONS));
        for index in 0..count.min(MAX_DETECTIONS) {
            let rule = self.rules.get(index);
            self.detections.events.push(DetectionEvent {
                event_id: crate::telemetry::new_log_id(),
                flow_id: self.flow_id,
                flow_node_id: node.into(),
                reason: self.reason.clone(),
                attack_group_id: self.attack_group_id,
                rule_id: rule.map(|r| r.id),
                rule_level: rule.map(|r| r.level.clone()).unwrap_or_default(),
                effective_attack_rule: false,
            });
        }
    }

    pub(crate) fn take_detections(&mut self) -> DetectionBatch {
        self.collect_detections();
        let mut batch = std::mem::take(&mut self.detections);
        // Only the final primary can attest a preset block. An earlier match
        // can still be observed, superseded, or truncated while merging.
        if let (Some(first), Some(score)) = (batch.events.first_mut(), &self.scef) {
            first.effective_attack_rule = !batch.truncated
                && self.action == "blocked"
                && first.reason == "attack_protection"
                && first.rule_id.is_some_and(|id| id != 0)
                && matches!(
                    first.rule_level.as_str(),
                    "essential" | "balanced" | "strict"
                )
                && score.score_complete
                && score.inspection_status == InspectionStatus::Complete.as_str()
                && score.inspection_failure_reason.is_none()
                && score.decision_branch == DecisionBranch::Scoring.as_str()
                && score.candidate_decision == Decision::Block.as_str()
                && score.actual_action == Decision::Block.as_str();
        }
        batch
    }

    fn include(&mut self, mut other: Self) {
        self.collect_detections();
        let remaining = MAX_DETECTIONS - self.detections.events.len();
        if remaining == 0 {
            self.detections.truncated = true;
            return;
        }
        other.collect_detections();
        let batch = other.detections;
        self.detections.truncated |= batch.truncated || batch.events.len() > remaining;
        self.detections
            .events
            .extend(batch.events.into_iter().take(remaining));
    }

    fn mark_observed(&mut self) {
        self.action = "observed".into();
    }
}

#[derive(Clone)]
pub struct CompiledWaf {
    nodes: HashMap<u64, HashMap<String, CompiledNode>>,
    whitelist: RequestWhitelist,
    ip_groups: Arc<HashMap<u64, CompiledIpSet>>,
    shadow_detector: Option<AttackDetector>,
    policy_snapshot_detector: Option<AttackDetector>,
    budget: InspectionBudget,
    policy_budget: InspectionBudget,
    shadow_budget: InspectionBudget,
}

fn unix_now_i64() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map_or(0, |d| d.as_secs() as i64)
}

fn verify_key_ring(document: &WafDocument) -> SnapshotVerifyKeyRing {
    let mut ring = SnapshotVerifyKeyRing::new();
    for (key_id, key) in &document.snapshot_verify_keys {
        ring.insert(key_id.clone(), key.clone());
    }
    ring
}

pub(crate) fn sync_snapshot_registry(
    registry: &SnapshotRegistry,
    document: &WafDocument,
    commit: bool,
) -> anyhow::Result<()> {
    if document.policy_snapshot.is_none() && document.shadow_snapshot.is_none() {
        return Ok(());
    }
    let ring = verify_key_ring(document);
    let now_unix = unix_now_i64();
    if let Some(signed_policy) = &document.policy_snapshot {
        let unchanged = registry.current().is_some_and(|curr| {
            curr.snapshot_id() == signed_policy.payload.snapshot_id
                && curr.sequence() == signed_policy.payload.sequence
                && curr.signed.payload_sha256 == signed_policy.payload_sha256
        });
        if unchanged {
            signed_policy
                .verify_and_compile(&ring, now_unix)
                .map_err(|err| anyhow::anyhow!("invalid signed policy_snapshot: {err}"))?;
        } else if !commit {
            let compiled = signed_policy
                .verify_and_compile(&ring, now_unix)
                .map_err(|err| anyhow::anyhow!("invalid signed policy_snapshot: {err}"))?;
            let highest = registry.highest_sequence();
            anyhow::ensure!(
                compiled.sequence() > highest,
                "stale or downgraded policy_snapshot sequence {} <= active sequence {}",
                compiled.sequence(),
                highest
            );
        } else {
            registry
                .switch(signed_policy, &ring, now_unix)
                .map_err(|err| anyhow::anyhow!("invalid signed policy_snapshot: {err}"))?;
        }
    }
    if let Some(signed_shadow) = &document.shadow_snapshot {
        if commit {
            registry
                .stage_shadow(signed_shadow, &ring, now_unix)
                .map_err(|err| anyhow::anyhow!("invalid signed shadow_snapshot: {err}"))?;
        } else {
            let compiled = signed_shadow
                .verify_and_compile(&ring, now_unix)
                .map_err(|err| anyhow::anyhow!("invalid signed shadow_snapshot: {err}"))?;
            anyhow::ensure!(
                compiled.policy.mode == openflare_security::scoring::Mode::Monitor,
                "invalid signed shadow_snapshot: shadow candidate must carry Mode::Monitor"
            );
        }
    }
    Ok(())
}

#[derive(Clone)]
struct CompiledIpMatch {
    inline: CompiledIpSet,
    ip_group_ids: Vec<u64>,
}

impl CompiledIpMatch {
    fn compile(config: &IpMatchConfig) -> Self {
        let inline =
            CompiledIpSet::from_entries(config.ips.iter().chain(&config.cidrs).map(String::as_str));
        Self {
            inline,
            ip_group_ids: config.ip_group_ids.clone(),
        }
    }
}

fn compile_ip_groups(groups: &[WafIPGroup]) -> HashMap<u64, CompiledIpSet> {
    groups
        .iter()
        .filter(|group| group.enabled)
        .map(|group| {
            (
                group.id,
                CompiledIpSet::from_entries(group.ip_list.iter().map(String::as_str)),
            )
        })
        .collect()
}

#[derive(Clone)]
enum CompiledNode {
    Start,
    Allow,
    Block(BlockConfig),
    IpMatch(CompiledIpMatch),
    GeoMatch(GeoMatchConfig),
    UaCheck(CompiledUaCheck),
    Attack(AttackDetector),
    Pow(Box<PoWConfig>),
}

#[derive(Clone, Default)]
struct RequestWhitelist {
    domains: HashMap<String, Vec<WhitelistPath>>,
    wildcard_suffixes: HashMap<String, Vec<WhitelistPath>>,
}

#[derive(Clone)]
enum WhitelistPath {
    Prefix(String),
    Suffix(String),
    Regex(Regex),
    Exact(String),
}

impl WhitelistPath {
    fn matches(&self, path: &str) -> bool {
        match self {
            Self::Prefix(prefix) => path.starts_with(prefix),
            Self::Suffix(suffix) => path.ends_with(suffix),
            Self::Regex(regex) => regex.is_match(path),
            Self::Exact(exact) => path == exact,
        }
    }
}

impl std::fmt::Debug for CompiledWaf {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        formatter
            .debug_struct("CompiledWaf")
            .field("graphs", &self.nodes.len())
            .finish()
    }
}

pub(crate) fn compile(document: &WafDocument) -> anyhow::Result<CompiledWaf> {
    let mut compiled_nodes = HashMap::<u64, HashMap<String, CompiledNode>>::new();
    let mut engines = AttackEnginePool::with_default_zentinel();
    let group_ids: std::collections::HashSet<_> =
        document.rule_groups.iter().map(|group| group.id).collect();
    for binding in &document.bindings {
        anyhow::ensure!(
            binding
                .rule_group_ids
                .iter()
                .all(|id| group_ids.contains(id)),
            "WAF binding references an unknown rule group"
        );
    }
    for group in document.rule_groups.iter().filter(|group| group.enabled) {
        let graph = &group.graph;
        anyhow::ensure!(
            graph.nodes.contains_key(&graph.entry),
            "WAF rule {} has no entry node",
            group.id
        );
        for (id, node) in &graph.nodes {
            let decode = |error: serde_json::Error| {
                anyhow::anyhow!("WAF rule {} node {}: {error}", group.id, id)
            };
            let (compiled, edges): (CompiledNode, &[&str]) = match node.node_type.as_str() {
                "start" => (CompiledNode::Start, &["next"]),
                "allow" => (CompiledNode::Allow, &[]),
                "block" => {
                    let block: BlockConfig =
                        serde_json::from_value(node.config.clone()).map_err(decode)?;
                    anyhow::ensure!(
                        (400..=599).contains(&block.status_code),
                        "invalid WAF block status"
                    );
                    (CompiledNode::Block(block), &[])
                }
                "ip_match" => {
                    let cfg = serde_json::from_value::<IpMatchConfig>(node.config.clone())
                        .map_err(decode)?;
                    (
                        CompiledNode::IpMatch(CompiledIpMatch::compile(&cfg)),
                        &["true", "false"],
                    )
                }
                "geo_match" => {
                    let cfg = serde_json::from_value::<GeoMatchConfig>(node.config.clone())
                        .map_err(decode)?;
                    (CompiledNode::GeoMatch(cfg), &["true", "false"])
                }
                "ua_check" => {
                    let cfg = serde_json::from_value::<UaCheckConfig>(node.config.clone())
                        .map_err(decode)?;
                    let compiled = CompiledUaCheck::compile(cfg).map_err(|error| {
                        anyhow::anyhow!(
                            "WAF rule {} node {}: invalid custom UA regex: {error}",
                            group.id,
                            id
                        )
                    })?;
                    (CompiledNode::UaCheck(compiled), &["true", "false"])
                }
                "security_check" => {
                    let config: LegacyAttackConfig =
                        serde_json::from_value(node.config.clone()).map_err(decode)?;
                    let detector = engines.compile(None, config.levels(), Default::default())?;
                    (CompiledNode::Attack(detector), &["true", "false"])
                }
                "attack_protection" => {
                    let config: AttackGroupConfig =
                        serde_json::from_value(node.config.clone()).map_err(decode)?;
                    anyhow::ensure!(
                        config.id != 0
                            && !config.name.trim().is_empty()
                            && config.block_threshold > 0,
                        "invalid attack protection group"
                    );
                    let detector = engines.compile_with_threshold(
                        Some((config.id, config.name)),
                        config.levels,
                        config.rule_overrides,
                        config.block_threshold,
                    )?;
                    (CompiledNode::Attack(detector), &["true", "false"])
                }
                "pow" => {
                    let policy: PoWConfig =
                        serde_json::from_value(node.config.clone()).map_err(decode)?;
                    super::pow::validate(&policy)?;
                    (CompiledNode::Pow(Box::new(policy)), &["next"])
                }
                kind => anyhow::bail!("unsupported WAF node type {kind}"),
            };
            compiled_nodes
                .entry(group.id)
                .or_default()
                .insert(id.clone(), compiled);
            for edge in edges {
                anyhow::ensure!(
                    node.next
                        .get(*edge)
                        .is_some_and(|next| graph.nodes.contains_key(next)),
                    "WAF rule {} node {} has an invalid {edge} edge",
                    group.id,
                    id
                );
            }
        }
    }
    let mut whitelist = RequestWhitelist::default();
    for entry in &document.request_whitelist {
        let domain = entry.domain.trim().to_ascii_lowercase();
        anyhow::ensure!(
            !domain.is_empty() && !entry.path.is_empty(),
            "empty WAF whitelist domain or path"
        );
        let path = match entry.path_match {
            WafPathMatch::Prefix => WhitelistPath::Prefix(entry.path.clone()),
            WafPathMatch::Suffix => WhitelistPath::Suffix(entry.path.clone()),
            WafPathMatch::Regex => WhitelistPath::Regex(Regex::new(&format!(r"\A(?:{})\z", entry.path))?),
            WafPathMatch::Exact => WhitelistPath::Exact(entry.path.clone()),
        };
        let paths = if let Some(suffix) = domain.strip_prefix("*.") {
            whitelist.wildcard_suffixes.entry(suffix.to_owned())
        } else {
            whitelist.domains.entry(domain)
        };
        paths.or_default().push(path);
    }
    let mut shadow_detector = None;
    let mut policy_snapshot_detector = None;
    let mut policy_budget = InspectionBudget::default();
    let mut shadow_budget = InspectionBudget::default();
    if document.policy_snapshot.is_some() || document.shadow_snapshot.is_some() {
        let ring = verify_key_ring(document);
        let now_unix = unix_now_i64();
        let registry = SnapshotRegistry::new();
        if let Some(signed_policy) = &document.policy_snapshot {
            let compiled = registry
                .switch(signed_policy, &ring, now_unix)
                .map_err(|err| anyhow::anyhow!("invalid signed policy_snapshot: {err}"))?;
            policy_budget = compiled.resource_limits.to_inspection_budget();
            policy_snapshot_detector = Some(engines.compile_verified_snapshot(&compiled, None)?);
        }
        if let Some(signed_shadow) = &document.shadow_snapshot {
            let compiled = registry
                .stage_shadow(signed_shadow, &ring, now_unix)
                .map_err(|err| anyhow::anyhow!("invalid signed shadow_snapshot: {err}"))?;
            shadow_budget = compiled.resource_limits.to_inspection_budget();
            shadow_detector = Some(engines.compile_verified_snapshot(&compiled, None)?);
        }
    }
    Ok(CompiledWaf {
        nodes: compiled_nodes,
        whitelist,
        ip_groups: Arc::new(compile_ip_groups(&document.ip_groups)),
        shadow_detector,
        policy_snapshot_detector,
        budget: InspectionBudget::default(),
        policy_budget,
        shadow_budget,
    })
}

fn waf_groups<'a>(
    document: &'a WafDocument,
    route: &Route,
) -> impl Iterator<Item = &'a crate::protocol::config::WafRuleGroup> {
    let global = document
        .rule_groups
        .iter()
        .filter(|group| group.enabled && group.is_global);
    let bound = document
        .bindings
        .iter()
        .find(|binding| binding.route_id == route.id)
        .into_iter()
        .flat_map(|binding| &binding.rule_group_ids)
        .filter_map(|id| {
            document
                .rule_groups
                .iter()
                .find(|group| group.id == *id && group.enabled && !group.is_global)
        });
    global.chain(bound)
}

pub fn has_waf_pow(document: &WafDocument, route: &Route) -> bool {
    route.pow.is_none()
        && waf_groups(document, route).any(|group| {
            group
                .graph
                .nodes
                .values()
                .any(|node| node.node_type == "pow")
        })
}

impl CompiledWaf {
    pub fn sync_ip_groups(&mut self, groups: &[WafIPGroup]) {
        self.ip_groups = Arc::new(compile_ip_groups(groups));
    }

    pub fn is_whitelisted(&self, host: &str, path: &str) -> bool {
        if (self.whitelist.domains.is_empty() && self.whitelist.wildcard_suffixes.is_empty())
            || !super::is_safe_whitelist_path(path)
        {
            return false;
        }
        let host = host.to_ascii_lowercase();
        let matches = |paths: &Vec<WhitelistPath>| paths.iter().any(|rule| rule.matches(path));
        self.whitelist.domains.get(&host).is_some_and(matches)
            || (!self.whitelist.wildcard_suffixes.is_empty()
                && host.split_once('.').is_some_and(|(label, suffix)| {
                    !label.is_empty()
                        && self
                            .whitelist
                            .wildcard_suffixes
                            .get(suffix)
                            .is_some_and(matches)
                }))
    }

    pub fn has_attack_nodes(&self, document: &WafDocument, route: &Route) -> bool {
        self.policy_snapshot_detector.is_some()
            || waf_groups(document, route).any(|group| {
                self.nodes.get(&group.id).is_some_and(|nodes| {
                    nodes
                        .values()
                        .any(|node| matches!(node, CompiledNode::Attack(detector) if detector.active()))
                })
            })
    }

    pub fn has_shadow_detector(&self) -> bool {
        self.shadow_detector.is_some()
    }

    /// Evaluates a verified staged shadow candidate detector strictly in non-blocking monitor semantics (§13.2).
    pub fn evaluate_shadow(
        &self,
        request: &WafRequest<'_>,
        phase: InspectionPhase,
        capability: InspectionCapability,
    ) -> Result<Option<(AttackInspectionResult, String)>, String> {
        let Some(detector) = &self.shadow_detector else {
            return Ok(None);
        };
        let sec_req = to_security_request(request, phase == InspectionPhase::FullRequest);
        let res = detector
            .inspect_with_capability(&sec_req, phase, capability, &self.shadow_budget)
            .map_err(|e| format!("shadow inspection failed: {e}"))?;
        let candidate_action = res.audit.candidate_decision.clone();
        Ok(Some((res, candidate_action)))
    }

    #[cfg(test)]
    pub fn precheck(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
    ) -> Result<WafPrecheck, String> {
        self.evaluate(
            document,
            route,
            request,
            pow_valid,
            InspectionPhase::HeadersOnly,
            InspectionCapability::BufferedFull,
        )
    }

    #[cfg(test)]
    pub fn execute(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
    ) -> Result<(WafDecision, Option<WafAudit>), String> {
        self.execute_with_capability(
            document,
            route,
            request,
            pow_valid,
            InspectionCapability::BufferedFull,
        )
    }

    #[cfg(test)]
    pub fn execute_with_capability(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
        capability: InspectionCapability,
    ) -> Result<(WafDecision, Option<WafAudit>), String> {
        match self.evaluate(
            document,
            route,
            request,
            pow_valid,
            InspectionPhase::FullRequest,
            capability,
        )? {
            WafPrecheck::Complete(decision, audit) => Ok((decision, audit.map(|b| *b))),
            WafPrecheck::NeedsBody => {
                unreachable!("full WAF execution must produce a decision");
            }
        }
    }

    /// Evaluates explicit failure policy across all active attack detectors when runtime admission
    /// or bounded execution times out or rejects a request (§10.2, §11.3).
    /// Any FailClosed detector (`Block`) takes precedence over earlier FailOpen detectors.
    pub fn failure_decision(
        &self,
        document: &WafDocument,
        route: &Route,
        request: &WafRequest<'_>,
        capability: InspectionCapability,
        status: InspectionStatus,
        reason: InspectionFailureReason,
    ) -> Result<(WafDecision, Option<WafAudit>), String> {
        let mut observation = None;
        for group in waf_groups(document, route) {
            let Some(nodes) = self.nodes.get(&group.id) else {
                continue;
            };
            for (node_id, node) in nodes {
                let CompiledNode::Attack(detector) = node else {
                    continue;
                };
                if !detector.active() {
                    continue;
                }
                let (decision, audit) = detector_failure_decision(
                    request, group, node_id, detector, status, reason, capability,
                )?;
                if matches!(decision, WafDecision::Block { .. }) {
                    return Ok((decision, terminal_audit(audit, observation)));
                }
                merge_audit(&mut observation, audit);
            }
        }
        if let Some(detector) = self.policy_snapshot_detector.as_ref().filter(|d| d.active()) {
            let synthetic_group = signed_snapshot_group();
            let (decision, audit) = detector_failure_decision(
                request,
                &synthetic_group,
                "signed_snapshot",
                detector,
                status,
                reason,
                capability,
            )?;
            if matches!(decision, WafDecision::Block { .. }) {
                return Ok((decision, terminal_audit(audit, observation)));
            }
            merge_audit(&mut observation, audit);
        }
        Ok((WafDecision::Allow, observation))
    }

    pub(crate) fn evaluate(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
        phase: InspectionPhase,
        capability: InspectionCapability,
    ) -> Result<WafPrecheck, String> {
        let inspect_body = phase == InspectionPhase::FullRequest;
        // Request whitelist only bypasses attack-signature inspection, keeping
        // IP/Geo/UA controls and PoW challenges enforced on every path.
        let attack_whitelisted = self.is_whitelisted(&request.context.host, &request.context.path);
        let mut observation = None;
        let mut needs_body = false;
        for group in waf_groups(document, route) {
            match execute_graph(
                group,
                self.ip_groups.as_ref(),
                self.nodes.get(&group.id),
                &request,
                &self.budget,
                GraphEvalFlags {
                    pow_valid,
                    independent_pow: route.pow.is_some(),
                    inspect_body,
                    attack_whitelisted,
                    capability,
                },
            )? {
                GraphOutcome::Decided(WafDecision::Allow, audit) => {
                    merge_audit(&mut observation, audit);
                }
                GraphOutcome::Decided(decision, audit) => {
                    let chosen = terminal_audit(audit, observation);
                    return Ok(WafPrecheck::Complete(decision, chosen.map(Box::new)));
                }
                GraphOutcome::AllowNeedsBody(audit) => {
                    needs_body = true;
                    merge_audit(&mut observation, audit);
                }
                GraphOutcome::NeedsBody => {
                    needs_body = true;
                }
            }
        }
        if let Some(detector) = self
            .policy_snapshot_detector
            .as_ref()
            .filter(|d| d.active() && !attack_whitelisted)
        {
            match inspect_signed_policy_snapshot(
                detector,
                &request,
                inspect_body,
                capability,
                &self.policy_budget,
            )? {
                GraphOutcome::Decided(decision @ WafDecision::Block { .. }, audit) => {
                    return Ok(WafPrecheck::Complete(
                        decision,
                        terminal_audit(audit, observation).map(Box::new),
                    ));
                }
                GraphOutcome::Decided(_, audit) => {
                    merge_audit(&mut observation, audit);
                }
                GraphOutcome::AllowNeedsBody(audit) => {
                    needs_body = true;
                    merge_audit(&mut observation, audit);
                }
                GraphOutcome::NeedsBody => {
                    needs_body = true;
                }
            }
        }
        if needs_body {
            Ok(WafPrecheck::NeedsBody)
        } else {
            Ok(WafPrecheck::Complete(
                WafDecision::Allow,
                observation.map(Box::new),
            ))
        }
    }
}

fn signed_snapshot_group() -> WafRuleGroup {
    WafRuleGroup {
        id: 0,
        name: "signed_policy_snapshot".into(),
        enabled: true,
        is_global: true,
        graph: Default::default(),
    }
}

fn detector_failure_decision(
    request: &WafRequest<'_>,
    group: &WafRuleGroup,
    node_id: &str,
    detector: &AttackDetector,
    status: InspectionStatus,
    reason: InspectionFailureReason,
    capability: InspectionCapability,
) -> Result<(WafDecision, Option<WafAudit>), String> {
    let result = detector
        .failure_result(status, reason, capability)
        .map_err(|error| format!("attack failure evaluation failed: {error}"))?;
    let blocked = result.blocked;
    let audit = attack_audit(request, group, node_id, detector, result);
    if blocked {
        return Ok((
            WafDecision::Block {
                status: 503,
                body: "service unavailable".into(),
            },
            Some(audit),
        ));
    }
    Ok((WafDecision::Allow, Some(audit)))
}

fn audit_priority(audit: &WafAudit) -> (bool, u64, usize) {
    (
        audit.action == "blocked",
        audit
            .scef
            .as_ref()
            .map_or(u64::from(audit.anomaly_score), |s| s.raw_units),
        audit.rules.len(),
    )
}

fn merge_audit(slot: &mut Option<WafAudit>, candidate: Option<WafAudit>) {
    let Some(mut secondary) = candidate else {
        return;
    };
    let Some(existing) = slot else {
        *slot = Some(secondary);
        return;
    };
    if audit_priority(&secondary) > audit_priority(existing) {
        std::mem::swap(existing, &mut secondary);
    }
    existing.include(secondary);
}

fn terminal_audit(mut primary: Option<WafAudit>, prior: Option<WafAudit>) -> Option<WafAudit> {
    let Some(winner) = primary.as_mut() else {
        return prior;
    };
    if let Some(earlier) = prior {
        winner.include(earlier);
    }
    primary
}

fn inspect_signed_policy_snapshot(
    detector: &AttackDetector,
    request: &WafRequest<'_>,
    inspect_body: bool,
    capability: InspectionCapability,
    budget: &InspectionBudget,
) -> Result<GraphOutcome, String> {
    let phase = if inspect_body {
        InspectionPhase::FullRequest
    } else {
        InspectionPhase::HeadersOnly
    };
    let result = detector
        .inspect_with_capability(
            &to_security_request(request, inspect_body),
            phase,
            capability,
            budget,
        )
        .map_err(|error| format!("signed snapshot detection failed: {error}"))?;
    let synthetic_group = signed_snapshot_group();
    if result.blocked {
        let audit = attack_audit(request, &synthetic_group, "signed_snapshot", detector, result);
        return Ok(GraphOutcome::Decided(
            WafDecision::Block {
                status: 403,
                body: "blocked by policy snapshot".into(),
            },
            Some(audit),
        ));
    }
    let audit = (!result.matches.is_empty())
        .then(|| attack_audit(request, &synthetic_group, "signed_snapshot", detector, result));
    if !inspect_body && !skips_body_for_content_type(request.headers) {
        Ok(GraphOutcome::AllowNeedsBody(audit))
    } else {
        Ok(GraphOutcome::Decided(WafDecision::Allow, audit))
    }
}

pub struct WafRequest<'a> {
    pub context: &'a RequestContext,
    pub headers: &'a http::HeaderMap,
    pub version: http::Version,
    pub https: bool,
    pub body_truncated: bool,
}

impl WafRequest<'_> {
    fn audit(&self, group: &WafRuleGroup, node: &str, reason: &str) -> WafAudit {
        WafAudit {
            action: "blocked".into(),
            reason: reason.into(),
            method: self.context.method.clone(),
            https: self.https,
            flow_id: group.id,
            flow_name: group.name.clone(),
            flow_node_id: node.into(),
            attack_group_id: None,
            attack_group_name: String::new(),
            anomaly_score: 0,
            rules: Vec::new(),
            request: None,
            scef: None,
            detections: DetectionBatch::default(),
        }
    }
}

fn to_security_request<'a>(request: &'a WafRequest<'a>, include_body: bool) -> SecurityRequest<'a> {
    let context = request.context;
    SecurityRequest {
        method: &context.method,
        host: &context.host,
        authority: &context.authority,
        path: &context.path,
        query: &context.query,
        remote_addr: &context.remote_addr,
        headers: request.headers,
        version: request.version,
        https: request.https,
        trusted_https: context.trusted_https,
        body: include_body.then_some(context.body.as_slice()),
        body_truncated_by_proxy: include_body && request.body_truncated,
        ignored_cookie_names: &super::EDGE_INTERNAL_COOKIES,
    }
}

fn attack_audit(
    request: &WafRequest<'_>,
    group: &WafRuleGroup,
    node: &str,
    detector: &AttackDetector,
    result: AttackInspectionResult,
) -> WafAudit {
    let mut audit = request.audit(group, node, "attack_protection");
    if let Some((id, name)) = &detector.group {
        audit.attack_group_id = Some(*id);
        audit.attack_group_name.clone_from(name);
    }
    if !result.blocked {
        audit.mark_observed();
    }
    audit.anomaly_score = u32::try_from(result.raw_units).unwrap_or(u32::MAX);
    audit.detections.truncated = result.matches_truncated;
    audit.rules = result.matches;
    audit.scef = Some(result.audit);
    audit
}

#[derive(Clone, Copy)]
struct GraphEvalFlags {
    pow_valid: bool,
    independent_pow: bool,
    inspect_body: bool,
    attack_whitelisted: bool,
    capability: InspectionCapability,
}

fn execute_graph(
    group: &WafRuleGroup,
    ip_groups: &HashMap<u64, CompiledIpSet>,
    compiled_nodes: Option<&HashMap<String, CompiledNode>>,
    request: &WafRequest<'_>,
    budget: &InspectionBudget,
    flags: GraphEvalFlags,
) -> Result<GraphOutcome, String> {
    let graph = &group.graph;
    let context = request.context;
    let mut previous_condition = None;
    let mut detection: Option<WafAudit> = None;
    let mut observed_needs_body = false;
    if graph.entry.is_empty() || graph.nodes.is_empty() {
        return Err("WAF graph is empty".into());
    }
    let compiled_nodes =
        compiled_nodes.ok_or_else(|| format!("missing compiled WAF nodes for group {}", group.id))?;
    let mut current = graph.entry.as_str();
    for _ in 0..graph.nodes.len() {
        let node = graph
            .nodes
            .get(current)
            .ok_or_else(|| format!("missing WAF node {current}"))?;
        let compiled = compiled_nodes
            .get(current)
            .ok_or_else(|| format!("missing compiled WAF node {current}"))?;
        let handle = match compiled {
            CompiledNode::Start => "next",
            CompiledNode::Allow => {
                if let Some(audit) = &mut detection {
                    audit.mark_observed();
                }
                return Ok(if !flags.inspect_body && observed_needs_body {
                    GraphOutcome::AllowNeedsBody(detection)
                } else {
                    GraphOutcome::Decided(WafDecision::Allow, detection)
                });
            }
            CompiledNode::Block(config) => {
                let audit = if detection
                    .as_ref()
                    .is_some_and(|audit| audit.action == "blocked")
                {
                    detection
                } else {
                    let (id, reason) = previous_condition.unwrap_or((current, "block"));
                    terminal_audit(Some(request.audit(group, id, reason)), detection)
                };
                return Ok(GraphOutcome::Decided(
                    WafDecision::Block {
                        status: config.status_code,
                        body: config.response_body.clone(),
                    },
                    audit,
                ));
            }
            CompiledNode::IpMatch(config) => {
                previous_condition = Some((current, "ip_match"));
                if ip_matches(ip_groups, config, &context.remote_addr) {
                    "true"
                } else {
                    "false"
                }
            }
            CompiledNode::GeoMatch(config) => {
                previous_condition = Some((current, "geo_match"));
                if geo_matches(config, context) {
                    "true"
                } else {
                    "false"
                }
            }
            CompiledNode::UaCheck(config) => {
                previous_condition = Some((current, "ua_check"));
                if config.matches(&context.user_agent) {
                    "true"
                } else {
                    "false"
                }
            }
            CompiledNode::Attack(_) if flags.attack_whitelisted => "true",
            CompiledNode::Attack(detector) if !flags.inspect_body => {
                let skip_body = skips_body_for_content_type(request.headers);
                if !detector.active() {
                    "true"
                } else {
                    let result = detector
                        .inspect_with_capability(
                            &to_security_request(request, false),
                            InspectionPhase::HeadersOnly,
                            flags.capability,
                            budget,
                        )
                        .map_err(|error| format!("attack detection failed: {error}"))?;
                    let blocked = result.blocked;
                    if !result.matches.is_empty() || blocked {
                        merge_audit(
                            &mut detection,
                            Some(attack_audit(request, group, current, detector, result)),
                        );
                    }
                    if blocked {
                        "false"
                    } else if skip_body {
                        "true"
                    } else if !detector.can_block() {
                        observed_needs_body = true;
                        "true"
                    } else {
                        return Ok(GraphOutcome::NeedsBody);
                    }
                }
            }
            CompiledNode::Attack(detector) => {
                let result = detector
                    .inspect_with_capability(
                        &to_security_request(request, true),
                        InspectionPhase::FullRequest,
                        flags.capability,
                        budget,
                    )
                    .map_err(|error| format!("attack detection failed: {error}"))?;
                let blocked = result.blocked;
                if !result.matches.is_empty() || blocked {
                    merge_audit(
                        &mut detection,
                        Some(attack_audit(request, group, current, detector, result)),
                    );
                }
                if blocked {
                    "false"
                } else {
                    "true"
                }
            }
            CompiledNode::Pow(_) if flags.independent_pow || flags.pow_valid => "next",
            CompiledNode::Pow(policy) => {
                if pow_policy_required(policy, context) {
                    if let Some(audit) = &mut detection {
                        audit.mark_observed();
                    }
                    return Ok(GraphOutcome::Decided(
                        WafDecision::Takeover(policy.clone()),
                        detection,
                    ));
                }
                "next"
            }
        };
        let next = node
            .next
            .get(handle)
            .ok_or_else(|| format!("missing {handle} edge from node {current}"))?;
        current = next.as_str();
    }
    Err("WAF graph exceeded maximum steps".into())
}

#[derive(Clone, Deserialize)]
struct BlockConfig {
    #[serde(default = "default_status")]
    status_code: u16,
    #[serde(default)]
    response_body: String,
}
fn default_status() -> u16 {
    403
}
#[derive(Clone, Deserialize, Default)]
struct IpMatchConfig {
    #[serde(default)]
    ips: Vec<String>,
    #[serde(default)]
    cidrs: Vec<String>,
    #[serde(default)]
    ip_group_ids: Vec<u64>,
}
#[derive(Clone, Deserialize, Default)]
struct GeoMatchConfig {
    #[serde(default)]
    countries: Vec<String>,
    #[serde(default)]
    regions: Vec<String>,
}
fn ip_matches(
    ip_groups: &HashMap<u64, CompiledIpSet>,
    config: &CompiledIpMatch,
    ip: &str,
) -> bool {
    let Some(ip) = parse_normalized_ip(ip) else {
        return false;
    };
    config.inline.contains(ip)
        || config
            .ip_group_ids
            .iter()
            .any(|id| ip_groups.get(id).is_some_and(|group| group.contains(ip)))
}
fn geo_matches(config: &GeoMatchConfig, context: &RequestContext) -> bool {
    let Some(geo) = context.geo.as_ref() else {
        return false;
    };
    config.countries.iter().any(|v| {
        geo.country
            .as_deref()
            .is_some_and(|c| c.eq_ignore_ascii_case(v))
    }) || config.regions.iter().any(|v| {
        geo.region
            .as_deref()
            .is_some_and(|r| r.eq_ignore_ascii_case(v))
    })
}

#[cfg(test)]
mod detection_tests {
    use super::*;

    fn audit(flow_id: u64, rule_ids: &[u32]) -> WafAudit {
        let context = RequestContext::default();
        let headers = http::HeaderMap::new();
        let request = WafRequest {
            context: &context,
            headers: &headers,
            version: http::Version::HTTP_11,
            https: true,
            body_truncated: false,
        };
        let group = WafRuleGroup {
            id: flow_id,
            ..Default::default()
        };
        let mut audit = request.audit(&group, "node", "test");
        if !rule_ids.is_empty() {
            audit.mark_observed();
            audit.rules = rule_ids
                .iter()
                .map(|&id| RuleMatch {
                    id,
                    level: "observe".into(),
                    category: "test".into(),
                    message: "not copied".into(),
                })
                .collect();
        }
        audit
    }

    #[test]
    fn only_a_complete_final_preset_block_attests_the_primary_event() {
        let mut primary = audit(1, &[1, 2]);
        primary.action = "blocked".into();
        primary.reason = "attack_protection".into();
        primary.scef = Some(
            serde_json::from_value(serde_json::json!({
                "snapshot_id": "test", "policy_id": "test", "scale_id": "test",
                "inspection_status": "complete", "calibration_status": "uncalibrated_preset",
                "raw_units": 80, "raw_block_boundary": 70, "protection_contract_version": "test",
                "inspection_capability": "buffered_full", "decision_branch": "scoring",
                "max_evidence_weight": 80, "group_count": 1, "decision_reason": "threshold",
                "candidate_decision": "block", "actual_action": "block", "score_complete": true
            }))
            .unwrap(),
        );
        for level in ["essential", "strict", "balanced"] {
            primary.rules[0].level = level.into();
            let mut combined =
                terminal_audit(Some(primary.clone()), Some(primary.clone())).unwrap();
            let wire = serde_json::to_value(combined.take_detections()).unwrap();
            let events = wire["events"].as_array().unwrap();
            assert_eq!(events[0]["effective_attack_rule"], true);
            assert!(events[1..]
                .iter()
                .all(|e| e.get("effective_attack_rule").is_none()));
            let retry = serde_json::from_value::<DetectionBatch>(wire.clone()).unwrap();
            assert_eq!(serde_json::to_value(retry).unwrap(), wire);
        }

        let omit = |mut audit: WafAudit| {
            let wire = serde_json::to_string(&audit.take_detections()).unwrap();
            assert!(!wire.contains("effective_attack_rule"));
            let retry = serde_json::from_str::<DetectionBatch>(&wire).unwrap();
            assert_eq!(serde_json::to_string(&retry).unwrap(), wire);
        };
        for level in ["observe", "enabled", "hard_block"] {
            let mut other = primary.clone();
            other.rules[0].level = level.into();
            omit(other);
        }
        let mut late_allow = primary.clone();
        late_allow.include(primary.clone());
        late_allow.mark_observed();
        omit(late_allow);
        let mut truncated = primary.clone();
        truncated.include(audit(2, &[3; MAX_DETECTIONS]));
        omit(truncated);
        let mut partial = primary.clone();
        partial.scef.as_mut().unwrap().score_complete = false;
        omit(partial);
        let mut failed = primary.clone();
        failed.scef.as_mut().unwrap().decision_branch = "failure_policy".into();
        omit(failed);
        primary.rules.clear();
        omit(primary);
    }

    #[test]
    fn detection_events_retain_secondary_evidence_and_terminal_priority() {
        let mut prior = Some(audit(1, &[7]));
        merge_audit(&mut prior, Some(audit(2, &[7, 8])));
        assert_eq!(prior.as_ref().unwrap().flow_id, 2);
        let mut primary = terminal_audit(Some(audit(3, &[])), prior).unwrap();
        assert_eq!(primary.action, "blocked");
        let batch = primary.take_detections();
        assert!(!batch.truncated);
        let keys = batch
            .events
            .iter()
            .map(|e| (e.flow_id, e.rule_id))
            .collect::<Vec<_>>();
        assert_eq!(keys, [(3, None), (2, Some(7)), (2, Some(8)), (1, Some(7))]);
        let ids = batch
            .events
            .iter()
            .map(|e| &e.event_id)
            .collect::<std::collections::HashSet<_>>();
        assert_eq!(ids.len(), 4);
        assert!(ids
            .iter()
            .all(|id| id.len() == 32 && u128::from_str_radix(id, 16).is_ok()));
        let encoded = serde_json::to_string(&batch).unwrap();
        assert!(!encoded.contains("not copied"));
        assert_eq!(
            serde_json::from_str::<DetectionBatch>(&encoded).unwrap(),
            batch
        );
    }

    #[test]
    fn detection_events_keep_the_final_decision_when_the_budget_is_full() {
        let mut prior = None;
        for id in 1..=MAX_DETECTIONS as u64 {
            merge_audit(&mut prior, Some(audit(id, &[1])));
        }
        let mut winner = terminal_audit(Some(audit(42, &[])), prior).unwrap();
        let batch = winner.take_detections();
        assert_eq!(batch.events.len(), MAX_DETECTIONS);
        assert_eq!(batch.events[0].flow_id, 42);
        assert!(batch.truncated);
        let mut oversized = audit(1, &[2]);
        oversized.flow_node_id = "界".repeat(128);
        let batch = oversized.take_detections();
        assert!(batch.truncated);
        assert!(batch.events[0].flow_node_id.is_empty());
    }
}
