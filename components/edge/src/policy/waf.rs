use super::pow::pow_policy_required;
use super::{
    attack::{AttackGroup, Detector, EnginePool, LegacyConfig, RuleMatch},
    parse_normalized_ip, IpCidr, RequestContext,
};
use crate::protocol::config::{
    PoWConfig, Route, WafDocument, WafIPGroup, WafPathMatch, WafRuleGroup,
};
use regex::{Regex, RegexSet};
use serde::{Deserialize, Serialize};
use std::{
    collections::{HashMap, HashSet},
    net::IpAddr,
    sync::Arc,
};

#[derive(Debug, PartialEq, Eq)]
pub enum WafDecision {
    Allow,
    Block { status: u16, body: String },
    Takeover(Box<PoWConfig>),
}

#[derive(Debug, PartialEq, Eq)]
pub enum WafPrecheck {
    Complete(WafDecision, Option<Box<WafAudit>>),
    NeedsBody,
}

enum GraphOutcome {
    Decided(WafDecision, Option<WafAudit>),
    AllowNeedsBody(Option<WafAudit>),
    NeedsBody,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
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
}

fn is_zero_u32(value: &u32) -> bool {
    *value == 0
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct WafRequestPreview {
    pub message: String,
    pub truncated: bool,
    pub body_omitted: bool,
}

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
}

#[derive(Clone, Default)]
struct CompiledIpSet {
    exact: HashSet<IpAddr>,
    cidrs: Vec<IpCidr>,
}

impl CompiledIpSet {
    fn from_entries<'a>(entries: impl IntoIterator<Item = &'a str>) -> Self {
        let mut set = Self::default();
        for entry in entries {
            if entry.contains('/') {
                if let Some(cidr) = IpCidr::parse(entry) {
                    set.cidrs.push(cidr);
                }
            } else if let Some(ip) = parse_normalized_ip(entry) {
                set.exact.insert(ip);
            }
        }
        set
    }

    fn contains(&self, ip: IpAddr) -> bool {
        self.exact.contains(&ip) || self.cidrs.iter().any(|cidr| cidr.contains(ip))
    }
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
    Attack(Detector),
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
    let mut engines = EnginePool::default();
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
                    let custom_patterns = (!cfg.custom_ua_patterns.is_empty())
                        .then(|| RegexSet::new(&cfg.custom_ua_patterns))
                        .transpose()
                        .map_err(|error| {
                            anyhow::anyhow!(
                                "WAF rule {} node {}: invalid custom UA regex: {error}",
                                group.id,
                                id
                            )
                        })?;
                    (
                        CompiledNode::UaCheck(CompiledUaCheck {
                            config: cfg,
                            custom_patterns,
                        }),
                        &["true", "false"],
                    )
                }
                "security_check" => {
                    let config: LegacyConfig =
                        serde_json::from_value(node.config.clone()).map_err(decode)?;
                    let detector = engines.compile(None, config.levels(), Default::default())?;
                    (CompiledNode::Attack(detector), &["true", "false"])
                }
                "attack_protection" => {
                    let config: AttackGroup =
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
    Ok(CompiledWaf {
        nodes: compiled_nodes,
        whitelist,
        ip_groups: Arc::new(compile_ip_groups(&document.ip_groups)),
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

    pub fn precheck(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
    ) -> Result<WafPrecheck, String> {
        self.evaluate(document, route, request, pow_valid, false)
    }

    pub fn execute(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
    ) -> Result<(WafDecision, Option<WafAudit>), String> {
        match self.evaluate(document, route, request, pow_valid, true)? {
            WafPrecheck::Complete(decision, audit) => Ok((decision, audit.map(|b| *b))),
            WafPrecheck::NeedsBody => {
                unreachable!("full WAF execution must produce a decision");
            }
        }
    }

    fn evaluate(
        &self,
        document: &WafDocument,
        route: &Route,
        request: WafRequest<'_>,
        pow_valid: bool,
        inspect_body: bool,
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
                GraphEvalFlags {
                    pow_valid,
                    independent_pow: route.pow.is_some(),
                    inspect_body,
                    attack_whitelisted,
                },
            )? {
                GraphOutcome::Decided(decision @ WafDecision::Block { .. }, audit) => {
                    return Ok(WafPrecheck::Complete(decision, audit.map(Box::new)));
                }
                GraphOutcome::Decided(decision @ WafDecision::Takeover(_), audit) => {
                    return Ok(WafPrecheck::Complete(
                        decision,
                        audit.or(observation).map(Box::new),
                    ));
                }
                GraphOutcome::Decided(WafDecision::Allow, audit) => {
                    observation = observation.or(audit);
                }
                GraphOutcome::AllowNeedsBody(audit) => {
                    needs_body = true;
                    observation = observation.or(audit);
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

pub struct WafRequest<'a> {
    pub context: &'a RequestContext,
    pub headers: &'a http::HeaderMap,
    pub version: http::Version,
    pub https: bool,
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
        }
    }
}

fn attack_audit(
    request: &WafRequest<'_>,
    group: &WafRuleGroup,
    node: &str,
    detector: &Detector,
    rules: Vec<super::attack::RuleMatch>,
    blocked: bool,
    anomaly_score: u32,
) -> WafAudit {
    let mut audit = request.audit(group, node, "attack_protection");
    if let Some((id, name)) = &detector.group {
        audit.attack_group_id = Some(*id);
        audit.attack_group_name.clone_from(name);
    }
    if !blocked {
        audit.mark_observed();
    }
    audit.anomaly_score = anomaly_score;
    audit.rules = rules;
    audit
}

#[derive(Clone, Copy)]
struct GraphEvalFlags {
    pow_valid: bool,
    independent_pow: bool,
    inspect_body: bool,
    attack_whitelisted: bool,
}

fn execute_graph(
    group: &WafRuleGroup,
    ip_groups: &HashMap<u64, CompiledIpSet>,
    compiled_nodes: Option<&HashMap<String, CompiledNode>>,
    request: &WafRequest<'_>,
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
                if ua_matches(config, &context.user_agent) {
                    "true"
                } else {
                    "false"
                }
            }
            CompiledNode::Attack(_) if flags.attack_whitelisted => "true",
            CompiledNode::Attack(detector) if !flags.inspect_body => {
                let skip_body = super::attack::skips_body_for_content_type(request.headers);
                if !detector.active() {
                    "true"
                } else {
                    let result = detector
                        .inspect_headers(context, request.headers, request.version, request.https)
                        .map_err(|error| format!("attack detection failed: {error}"))?;
                    let blocked = result.blocked;
                    if !result.matches.is_empty() && (blocked || detection.is_none()) {
                        detection = Some(attack_audit(
                            request,
                            group,
                            current,
                            detector,
                            result.matches,
                            blocked,
                            result.score,
                        ));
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
                    .inspect(context, request.headers, request.version, request.https)
                    .map_err(|error| format!("attack detection failed: {error}"))?;
                let blocked = result.blocked;
                if !result.matches.is_empty() && (blocked || detection.is_none()) {
                    detection = Some(attack_audit(
                        request,
                        group,
                        current,
                        detector,
                        result.matches,
                        blocked,
                        result.score,
                    ));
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
#[derive(Clone, Deserialize, Default)]
struct UaCheckConfig {
    #[serde(default)]
    require_ua: bool,
    #[serde(default)]
    browsers: Vec<String>,
    #[serde(default)]
    operating_systems: Vec<String>,
    #[serde(default)]
    match_mode: String,
    #[serde(default)]
    block_common_bots: bool,
    #[serde(default)]
    block_abnormal_ua: bool,
    #[serde(default)]
    block_custom_ua: bool,
    #[serde(default)]
    custom_ua_patterns: Vec<String>,
}

#[derive(Clone)]
struct CompiledUaCheck {
    config: UaCheckConfig,
    custom_patterns: Option<RegexSet>,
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
fn ua_matches(compiled: &CompiledUaCheck, user_agent: &str) -> bool {
    let config = &compiled.config;
    let ua = user_agent.trim();
    if config.require_ua && ua.is_empty() {
        return false;
    }
    let browser = classify_browser(ua);
    let os = classify_os(ua);
    if config.block_common_bots && (browser == "Bot" || os == "Bot") {
        return false;
    }
    if config.block_abnormal_ua && (browser == "Other" || browser == "Unknown") {
        return false;
    }
    if config.block_custom_ua
        && compiled
            .custom_patterns
            .as_ref()
            .is_some_and(|patterns| patterns.is_match(ua))
    {
        return false;
    }
    let browser_ok = config.browsers.iter().any(|v| v == browser);
    let os_ok = config.operating_systems.iter().any(|v| v == os);
    if config.browsers.is_empty() && config.operating_systems.is_empty() {
        return true;
    }
    if config.browsers.is_empty() {
        return os_ok;
    }
    if config.operating_systems.is_empty() {
        return browser_ok;
    }
    if config.match_mode == "and" {
        browser_ok && os_ok
    } else {
        browser_ok || os_ok
    }
}
fn is_bot_ua(ua_lower: &str) -> bool {
    ua_lower.contains("bot")
        || ua_lower.contains("spider")
        || ua_lower.contains("crawler")
        || ua_lower.contains("slurp")
}
fn classify_browser(ua: &str) -> &'static str {
    let ua = ua.to_ascii_lowercase();
    if is_bot_ua(&ua) {
        "Bot"
    } else if ua.contains("micromessenger") {
        "WeChat"
    } else if ua.contains("postman") {
        "Postman"
    } else if ua.contains("curl/") || ua.contains("wget/") {
        "CLI"
    } else if ua.contains("edg/") || ua.contains("edgios/") || ua.contains("edga/") {
        "Edge"
    } else if ua.contains("opr/") || ua.contains("opera") {
        "Opera"
    } else if ua.contains("firefox") || ua.contains("fxios") {
        "Firefox"
    } else if (ua.contains("crios") || ua.contains("chrome")) && !ua.contains("chromium") {
        "Chrome"
    } else if ua.contains("chromium") {
        "Chromium"
    } else if ua.contains("safari") {
        "Safari"
    } else if ua.is_empty() {
        "Unknown"
    } else {
        "Other"
    }
}
fn classify_os(ua: &str) -> &'static str {
    let ua = ua.to_ascii_lowercase();
    if is_bot_ua(&ua) {
        "Bot"
    } else if ua.contains("android") {
        "Android"
    } else if ua.contains("iphone")
        || ua.contains("ipad")
        || ua.contains("ipod")
        || ua.contains("ios")
    {
        "iOS"
    } else if ua.contains("windows") {
        "Windows"
    } else if ua.contains("mac os x") || ua.contains("macintosh") || ua.contains("macos") {
        "macOS"
    } else if ua.contains("cros") {
        "Chrome OS"
    } else if ua.contains("linux") {
        "Linux"
    } else {
        "Other"
    }
}
