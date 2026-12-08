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
                        config.id != 0 && !config.name.trim().is_empty(),
                        "invalid attack protection group"
                    );
                    let detector = engines.compile(
                        Some((config.id, config.name)),
                        config.levels,
                        config.rule_overrides,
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
        self.precheck_with_capability(
            document,
            route,
            request,
            pow_valid,
            InspectionCapability::BufferedFull,
        )
    }

    pub fn precheck_with_capability(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
        capability: InspectionCapability,
    ) -> Result<WafPrecheck, String> {
        self.evaluate(document, route, request, pow_valid, false, capability)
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

    pub fn execute_with_capability(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
        capability: InspectionCapability,
    ) -> Result<(WafDecision, Option<WafAudit>), String> {
        match self.evaluate(document, route, request, pow_valid, true, capability)? {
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
                    return Ok((decision, audit));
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
                return Ok((decision, audit));
            }
            merge_audit(&mut observation, audit);
        }
        Ok((WafDecision::Allow, observation))
    }

    fn evaluate(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
        inspect_body: bool,
        capability: InspectionCapability,
    ) -> Result<WafPrecheck, String> {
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
                GraphOutcome::Decided(decision @ WafDecision::Block { .. }, audit) => {
                    return Ok(WafPrecheck::Complete(decision, audit.map(Box::new)));
                }
                GraphOutcome::Decided(decision @ WafDecision::Takeover(_), audit) => {
                    let chosen = audit.or(observation);
                    return Ok(WafPrecheck::Complete(decision, chosen.map(Box::new)));
                }
                GraphOutcome::Decided(WafDecision::Allow, audit) => {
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
                    return Ok(WafPrecheck::Complete(decision, audit.map(Box::new)));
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
    let Some(candidate) = candidate else {
        return;
    };
    let replace = slot
        .as_ref()
        .is_none_or(|existing| audit_priority(&candidate) > audit_priority(existing));
    if replace {
        *slot = Some(candidate);
    }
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
                let audit = detection
                    .filter(|audit| audit.action == "blocked")
                    .unwrap_or_else(|| {
                        let (id, reason) = previous_condition.unwrap_or((current, "block"));
                        request.audit(group, id, reason)
                    });
                return Ok(GraphOutcome::Decided(
                    WafDecision::Block {
                        status: config.status_code,
                        body: config.response_body.clone(),
                    },
                    Some(audit),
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
