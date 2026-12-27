use crate::geo::{ClientProfile, GeoLookup, haversine_km};
use crate::policy_context::{BranchRouting, PolicyContext};
use crate::protocol::{
    CandidateTrace, SelectedAnswerTrace, SelectionTrace, SimulateClientContext, SimulateResult,
    SimulateWsRequest, SnapshotEnvelope, SnapshotNode, SnapshotPolicy,
};
use crate::quality::QualityOracle;
use crate::snapshot::CompiledSnapshot;
use anyhow::{Context, Result, ensure};
use moka::sync::Cache;
use serde_json::Value;
use sha2::{Digest, Sha256};
use std::collections::HashSet;
use std::net::IpAddr;
use std::sync::{Arc, OnceLock};
use std::time::{Duration, Instant};
use tokio::sync::{Mutex, mpsc, oneshot};
use zen_engine::Decision;
use zen_engine::DecisionEngine;
use zen_engine::EvaluationOptions;
use zen_engine::EvaluationTrace;
use zen_engine::Variable;
use zen_engine::model::DecisionContent;

const OVERLOAD_THRESHOLD: f64 = 0.92;
const OVERFLOW_THRESHOLD: f64 = 0.80;
const HYSTERESIS_MARGIN: f64 = 1.05;
const HYSTERESIS_TTL: Duration = Duration::from_secs(600);
const MAX_P95_TAIL_WEIGHT: f64 = 0.35;
const MAX_EXPLORE_BUDGET: f64 = 0.03;
const MIN_EXPLORE_BUDGET: f64 = 0.005;
const EXPLORE_TIME_BUCKET_SECS: u64 = 900;
const EXPLORATION_MAX_TTL: u32 = 25;
const COLD_START_EXPLORE_PRIORITY: f64 = 0.35;
const COLD_START_EXPLORE_MAX_RATIO: f64 = 1.25;
const COLD_START_EXPLORE_OVERHEAD_MS: f64 = 15.0;

#[derive(Clone)]
pub struct CompiledPolicy {
    pub raw: SnapshotPolicy,
    decision: Result<Option<Arc<Decision>>, String>,
    pub context: PolicyContext,
    pub has_cname: bool,
}

impl CompiledPolicy {
    pub fn compile(policy: SnapshotPolicy) -> Self {
        let mut context = PolicyContext::default();
        let trimmed = policy.jdm_json.trim();
        let decision = if !trimmed.is_empty() && trimmed != "{}" {
            (|| -> Result<_> {
                let mut doc: Value = serde_json::from_str(trimmed)?;
                if let Some(fields) = doc
                    .as_object_mut()
                    .and_then(|doc| doc.remove("smartdns_request"))
                {
                    context = serde_json::from_value(fields)?;
                }
                let content = serde_json::from_value::<DecisionContent>(doc)?;
                let decision = DecisionEngine::default().create_decision(Arc::new(content))?;
                Ok(Some(Arc::new(decision)))
            })()
            .map_err(|error| format!("invalid SmartDNS decision: {error}"))
        } else {
            Ok(None)
        };
        Self {
            raw: policy,
            decision,
            has_cname: context.has_cname(),
            context,
        }
    }
}

pub struct PolicyParams {
    pub mode: String,
    pub w_lat: f64,
    pub w_load: f64,
    pub w_geo: f64,
    pub use_tag_weights: bool,
    pub filter_node_ids: Vec<String>,
    pub filter_countries: Vec<String>,
    pub filter_tags: Vec<String>,
    pub filter_network_groups: Vec<String>,
    pub max_answers: usize,
    pub ttl: u32,
    explicit_ttl: bool,
    routing: Option<BranchRouting>,
}

impl PolicyParams {
    fn from_policy(policy: &SnapshotPolicy) -> Self {
        let is_lb = policy.strategy_type.eq_ignore_ascii_case("load_balance");
        Self {
            mode: if is_lb {
                "load_balance".to_string()
            } else {
                "smart".to_string()
            },
            w_lat: if is_lb { 0.0 } else { 0.55 },
            w_load: if is_lb { 1.0 } else { 0.30 },
            w_geo: if is_lb { 0.0 } else { 0.15 },
            use_tag_weights: true,
            filter_node_ids: Vec::new(),
            filter_countries: Vec::new(),
            filter_tags: Vec::new(),
            filter_network_groups: Vec::new(),
            max_answers: policy.max_answers.max(1) as usize,
            ttl: policy.ttl.clamp(10, 86400) as u32,
            explicit_ttl: false,
            routing: None,
        }
    }

    fn apply_jdm_result(&mut self, mut val: Value) -> Result<()> {
        if let Some(m) = val.get("mode").and_then(|v| v.as_str())
            && (m == "smart" || m == "load_balance")
        {
            self.mode = m.to_string();
        }
        if let Some(weights) = val.get("weights") {
            if let Some(w) = weights.get("latency").and_then(|v| v.as_f64()) {
                self.w_lat = w.max(0.0);
            }
            if let Some(w) = weights.get("load").and_then(|v| v.as_f64()) {
                self.w_load = w.max(0.0);
            }
            if let Some(w) = weights.get("geo").and_then(|v| v.as_f64()) {
                self.w_geo = w.max(0.0);
            }
        }
        if let Some(u) = val.get("use_tag_weights").and_then(|v| v.as_bool()) {
            self.use_tag_weights = u;
        }
        if let Some(filters) = val.get("filters") {
            if let Some(arr) = parse_str_array(filters.get("node_ids")) {
                self.filter_node_ids = arr;
            }
            if let Some(arr) = parse_str_array(filters.get("countries")) {
                self.filter_countries = arr;
            }
            if let Some(arr) = parse_str_array(filters.get("tags")) {
                self.filter_tags = arr;
            }
            if let Some(arr) = parse_str_array(filters.get("network_groups")) {
                self.filter_network_groups = arr;
            }
        }
        if let Some(ma) = val.get("max_answers").and_then(|v| v.as_i64())
            && (1..=16).contains(&ma)
        {
            self.max_answers = ma as usize;
        }
        if let Some(ttl) = val.get("ttl").and_then(|v| v.as_i64())
            && (10..=86400).contains(&ttl)
        {
            self.ttl = ttl as u32;
            self.explicit_ttl = true;
        }
        if let Some(routing) = val.as_object_mut().and_then(|val| val.remove("routing")) {
            self.routing =
                Some(serde_json::from_value(routing).context("invalid SmartDNS branch routing")?);
        }
        Ok(())
    }
}

fn parse_str_array(v: Option<&Value>) -> Option<Vec<String>> {
    let arr = v?.as_array()?;
    Some(
        arr.iter()
            .filter_map(|item| item.as_str().map(|s| s.trim().to_string()))
            .filter(|s| !s.is_empty())
            .collect(),
    )
}

#[derive(Debug, Clone)]
struct StickyNode {
    node_id: String,
    updated_at: Instant,
}

pub struct HysteresisTracker {
    cache: Cache<String, StickyNode>,
}

impl HysteresisTracker {
    pub fn new(capacity: u64) -> Self {
        Self {
            cache: Cache::builder()
                .max_capacity(capacity)
                .time_to_live(HYSTERESIS_TTL)
                .build(),
        }
    }

    pub fn get(&self, key: &str, now: Instant) -> Option<String> {
        let entry = self.cache.get(key)?;
        if now.saturating_duration_since(entry.updated_at) <= HYSTERESIS_TTL {
            Some(entry.node_id)
        } else {
            None
        }
    }

    pub fn set(&self, key: String, node_id: String, now: Instant) {
        self.cache.insert(
            key,
            StickyNode {
                node_id,
                updated_at: now,
            },
        );
    }
}

#[derive(Debug, Clone)]
pub struct SelectedIp {
    #[allow(dead_code)]
    pub node_id: String,
    pub ip: IpAddr,
    #[allow(dead_code)]
    pub score: f64,
}

#[derive(Debug, Clone)]
pub struct SelectionOutput {
    pub cname_target: Option<String>,
    pub answers: Vec<SelectedIp>,
    pub ttl: u32,
    #[allow(dead_code)]
    pub exploration_used: bool,
    pub branch_scoped: bool,
}

pub fn match_policy<'a>(
    env: &SnapshotEnvelope,
    policies: &'a [CompiledPolicy],
    qname: &str,
) -> Option<&'a CompiledPolicy> {
    if policies.is_empty() {
        return None;
    }
    let clean_q = normalize_domain(qname);

    for route in &env.domain_routes {
        if normalize_domain(&route.target_host) == clean_q
            || route
                .member_domains
                .iter()
                .any(|pat| match_domain_pattern(pat, &clean_q))
        {
            if let Some(p) = policies.iter().find(|p| p.raw.id == route.policy_id) {
                return Some(p);
            }
        }
    }

    for p in policies {
        if p.raw.scope_type.eq_ignore_ascii_case("domains")
            && p.raw
                .scope_domains
                .iter()
                .any(|pat| match_domain_pattern(pat, &clean_q))
        {
            return Some(p);
        }
    }

    if let Some(def) = policies.iter().find(|p| p.raw.is_default) {
        return Some(def);
    }
    if let Some(all_p) = policies
        .iter()
        .find(|p| p.raw.scope_type.eq_ignore_ascii_case("all") || p.raw.scope_type.is_empty())
    {
        return Some(all_p);
    }
    policies.first()
}

pub fn normalize_domain(raw: &str) -> String {
    raw.trim()
        .trim_start_matches('.')
        .trim_end_matches('.')
        .to_ascii_lowercase()
}

pub fn match_domain_pattern(pattern: &str, domain: &str) -> bool {
    let pat = normalize_domain(pattern);
    let dom = normalize_domain(domain);
    if pat.is_empty() || dom.is_empty() {
        return false;
    }
    if pat == dom {
        return true;
    }
    if let Some(suffix) = pat.strip_prefix("*.") {
        return dom == suffix
            || (dom.len() > suffix.len()
                && dom.ends_with(suffix)
                && dom.as_bytes()[dom.len() - suffix.len() - 1] == b'.');
    }
    false
}

#[derive(Clone)]
struct ScoredCandidate<'a> {
    node: &'a SnapshotNode,
    ip: IpAddr,
    load_index: f64,
    peak_utilization: f64,
    effective_rtt_ms: f64,
    rtt_p95_ms: f64,
    p95_weight: f64,
    loss_rate: f64,
    confidence: f64,
    quality_state: Option<String>,
    source_tier: &'static str,
    explore_priority: f64,
    s_lat: f64,
    s_load: f64,
    s_geo: f64,
    tag_mult: f64,
    final_score: f64,
    sort_rank: f64,
}

#[derive(Debug)]
pub struct SimulateError {
    pub status: u16,
    pub message: String,
}

impl SimulateError {
    fn new(status: u16, message: impl Into<String>) -> Self {
        Self {
            status,
            message: message.into(),
        }
    }
}

struct SelectionRun {
    output: SelectionOutput,
    trace: Option<SelectionTrace>,
}

fn round4(value: f64) -> f64 {
    if !value.is_finite() {
        return 0.0;
    }
    (value * 10_000.0).round() / 10_000.0
}

fn candidate_trace_from_scored(
    scored: &ScoredCandidate<'_>,
    eligible: bool,
    overloaded: bool,
    exclusion_reason: &str,
) -> CandidateTrace {
    CandidateTrace {
        node_id: scored.node.node_id.clone(),
        name: scored.node.name.clone(),
        ip: scored.ip.to_string(),
        eligible,
        overloaded,
        selected: false,
        exclusion_reason: exclusion_reason.to_string(),
        source_tier: scored.source_tier.to_string(),
        effective_rtt_ms: round4(scored.effective_rtt_ms),
        rtt_p95_ms: round4(scored.rtt_p95_ms),
        p95_weight: round4(scored.p95_weight),
        loss_rate: round4(scored.loss_rate),
        confidence: round4(scored.confidence.clamp(0.0, 1.0)),
        quality_state: scored.quality_state.clone().unwrap_or_default(),
        explore_priority: round4(scored.explore_priority.clamp(0.0, 1.0)),
        load_index: round4(scored.load_index),
        latency_score: round4(scored.s_lat),
        load_score: round4(scored.s_load),
        geo_score: round4(scored.s_geo),
        tag_multiplier: round4(scored.tag_mult),
        final_score: round4(scored.final_score),
    }
}

fn empty_candidate_trace(
    node: &SnapshotNode,
    ip: Option<IpAddr>,
    reason: &str,
) -> CandidateTrace {
    CandidateTrace {
        node_id: node.node_id.clone(),
        name: node.name.clone(),
        ip: ip.map(|addr| addr.to_string()).unwrap_or_default(),
        eligible: false,
        overloaded: false,
        selected: false,
        exclusion_reason: reason.to_string(),
        source_tier: String::new(),
        effective_rtt_ms: 0.0,
        rtt_p95_ms: 0.0,
        p95_weight: 0.0,
        loss_rate: 0.0,
        confidence: 0.0,
        quality_state: String::new(),
        explore_priority: 0.0,
        load_index: 0.0,
        latency_score: 0.0,
        load_score: 0.0,
        geo_score: 0.0,
        tag_multiplier: 0.0,
        final_score: 0.0,
    }
}

fn pool_filter_exclusion_reason(
    node: &SnapshotNode,
    params: &PolicyParams,
) -> Option<&'static str> {
    if !params.filter_node_ids.is_empty()
        && !params
            .filter_node_ids
            .iter()
            .any(|id| id.eq_ignore_ascii_case(&node.node_id))
    {
        return Some("filtered_node_id");
    }
    if !params.filter_countries.is_empty()
        && !params
            .filter_countries
            .iter()
            .any(|c| c.eq_ignore_ascii_case(&node.country))
    {
        return Some("filtered_country");
    }
    if !params.filter_network_groups.is_empty()
        && !params
            .filter_network_groups
            .iter()
            .any(|g| g.eq_ignore_ascii_case(&node.network_group))
    {
        return Some("filtered_network_group");
    }
    None
}

pub async fn simulate_resolution(
    snap: &CompiledSnapshot,
    geo: &GeoLookup,
    req: SimulateWsRequest,
    now_unix_secs: u64,
) -> Result<SimulateResult, SimulateError> {
    let now_unix_secs = req.at_unix.unwrap_or(now_unix_secs);
    let mut domain = normalize_domain(&req.domain);
    if let Some(route) = snap.raw.domain_routes.iter().find(|route| {
        route
            .member_domains
            .iter()
            .any(|pattern| match_domain_pattern(pattern, &domain))
    }) {
        domain = normalize_domain(&route.target_host);
    }
    if domain.is_empty() {
        return Err(SimulateError::new(
            400,
            "valid domain is required for DNS resolution simulation",
        ));
    }
    let client_ip: IpAddr = req
        .client_ip
        .trim()
        .parse()
        .map_err(|_| SimulateError::new(400, "valid IPv4 or IPv6 client address is required"))?;
    let qtype = {
        let trimmed = req.qtype.trim().to_ascii_uppercase();
        if trimmed.is_empty() {
            "A".to_string()
        } else {
            trimmed
        }
    };
    if !matches!(qtype.as_str(), "A" | "AAAA" | "CNAME") {
        return Err(SimulateError::new(
            400,
            "only A, AAAA and CNAME record types are supported for simulation",
        ));
    }

    let compiled_override: Option<CompiledPolicy>;
    let policy = if let Some(raw_policy) = req.policy {
        compiled_override = Some(CompiledPolicy::compile(raw_policy));
        compiled_override.as_ref().expect("compiled override")
    } else if let Some(policy_id) = req.policy_id.filter(|id| *id > 0) {
        snap.policies
            .iter()
            .find(|p| p.raw.id == policy_id)
            .ok_or_else(|| SimulateError::new(404, "DNS routing policy not found"))?
    } else {
        match_policy(&snap.raw, &snap.policies, &domain)
            .ok_or_else(|| SimulateError::new(404, "DNS routing policy not found"))?
    };
    if let Err(err) = &policy.decision {
        return Err(SimulateError::new(400, err.clone()));
    }

    let answer_family = if qtype == "AAAA" { "ipv6" } else { "ipv4" };
    let mut client = geo.lookup_client(client_ip, answer_family);
    client.from_ecs = req.has_ecs.unwrap_or(false);
    let geo_source = if client.latitude.is_some() && client.longitude.is_some() {
        "city"
    } else if !client.country_iso.is_empty() {
        "country"
    } else {
        "unknown"
    };
    let client_ctx = SimulateClientContext {
        client_ip: client.client_ip.clone(),
        client_prefix: client.client_prefix.clone(),
        ip_family: client.ip_family.clone(),
        asn: client.asn,
        asn_name: client.asn_name.clone(),
        country_iso: client.country_iso.clone(),
        region_code: client.region_code.clone(),
        city_name: String::new(),
        latitude: client.latitude,
        longitude: client.longitude,
        geo_accuracy_km: 0.0,
        geo_source: geo_source.to_string(),
        anycast_status: String::new(),
    };

    let run = evaluate_and_select_inner(
        &snap.oracle,
        &snap.raw.nodes,
        policy,
        &client,
        &domain,
        &qtype,
        None,
        Instant::now(),
        now_unix_secs,
        true,
    )
    .await
    .map_err(|err| SimulateError::new(500, err.to_string()))?;

    let mut selection = run.trace.expect("simulation trace requested");
    if selection.cname_target.is_some() && domain == normalize_domain(&snap.raw.delegation_domain) {
        selection.cname_target = None;
        selection.record_type.clear();
    }
    if selection.record_type.is_empty() {
        let plain_negative = qtype == "CNAME"
            && (!policy.has_cname || domain == normalize_domain(&snap.raw.delegation_domain));
        selection.ttl = if run.output.branch_scoped && !plain_negative {
            0
        } else {
            snap.raw.default_ttl.max(60) as u32
        };
    }
    Ok(SimulateResult {
        domain,
        qtype,
        client: client_ctx,
        selection,
    })
}

#[allow(clippy::too_many_arguments)]
pub async fn evaluate_and_select(
    oracle: &dyn QualityOracle,
    nodes: &[SnapshotNode],
    policy: &CompiledPolicy,
    client: &ClientProfile,
    domain: &str,
    qtype: &str,
    hysteresis: Option<&HysteresisTracker>,
    now: Instant,
    now_unix_secs: u64,
) -> Result<SelectionOutput> {
    Ok(evaluate_and_select_inner(
        oracle,
        nodes,
        policy,
        client,
        domain,
        qtype,
        hysteresis,
        now,
        now_unix_secs,
        false,
    )
    .await?
    .output)
}

#[allow(clippy::too_many_arguments)]
async fn evaluate_and_select_inner(
    oracle: &dyn QualityOracle,
    nodes: &[SnapshotNode],
    policy: &CompiledPolicy,
    client: &ClientProfile,
    domain: &str,
    qtype: &str,
    hysteresis: Option<&HysteresisTracker>,
    now: Instant,
    now_unix_secs: u64,
    collect_trace: bool,
) -> Result<SelectionRun> {
    let mut params = PolicyParams::from_policy(&policy.raw);
    let clean_domain = normalize_domain(domain);
    let upper_qtype = qtype.to_ascii_uppercase();
    let mut matched_nodes = Vec::new();
    let mut matched_conditions = Vec::new();

    if let Some(decision) = policy
        .decision
        .as_ref()
        .map_err(|error| anyhow::anyhow!("{error}"))?
    {
        let decision = decision.clone();
        let ctx_val = policy
            .context
            .request(client, &clean_domain, &upper_qtype, now_unix_secs)?;
        let eval = evaluate_decision(decision, ctx_val, collect_trace).await?;
        matched_nodes = eval.matched_nodes;
        matched_conditions = eval.matched_conditions;
        ensure!(
            !eval.value.is_null(),
            "SmartDNS decision did not reach an output"
        );
        params.apply_jdm_result(eval.value)?;
    }
    let cname = params
        .routing
        .as_ref()
        .and_then(|route| route.cname.as_deref());
    if cname.is_some()
        || params.routing.as_ref().is_some_and(|route| route.no_data)
        || !matches!(upper_qtype.as_str(), "A" | "AAAA")
    {
        let cname_target = cname
            .map(normalize_domain)
            .filter(|target| !target.is_empty() && target != &clean_domain);
        let output = SelectionOutput {
            cname_target: cname_target.clone(),
            answers: Vec::new(),
            ttl: params.ttl,
            exploration_used: false,
            branch_scoped: true,
        };
        let trace = collect_trace.then(|| SelectionTrace {
            record_type: if cname_target.is_some() {
                "CNAME".into()
            } else {
                String::new()
            },
            cname_target,
            rcode: "NOERROR",
            policy_id: policy.raw.id,
            policy_name: policy.raw.name.clone(),
            mode: params.mode.clone(),
            ttl: params.ttl,
            fallback_used: false,
            fallback_reason: String::new(),
            hysteresis_applied: false,
            exploration_used: false,
            explored_node_id: String::new(),
            matched_nodes,
            matched_conditions,
            answers: Vec::new(),
            candidates: Vec::new(),
        });
        return Ok(SelectionRun { output, trace });
    }

    let is_v6 = upper_qtype == "AAAA";
    let mut primary: Vec<ScoredCandidate<'_>> = Vec::new();
    let mut overloaded: Vec<ScoredCandidate<'_>> = Vec::new();
    let mut unfiltered_online: Vec<ScoredCandidate<'_>> = Vec::new();
    let mut any_non_quarantined: Vec<ScoredCandidate<'_>> = Vec::new();
    let mut backup = Vec::new();
    let mut candidate_traces = if collect_trace {
        Vec::with_capacity(nodes.len())
    } else {
        Vec::new()
    };

    for node in nodes {
        if node.quarantined {
            if collect_trace {
                let ip = pick_node_ip(node, is_v6);
                candidate_traces.push(empty_candidate_trace(node, ip, "quarantined"));
            }
            continue;
        }
        let Some(ip) = pick_node_ip(node, is_v6) else {
            if collect_trace {
                let reason = match is_v6 {
                    true if !node.ipv6_issue.is_empty() => node.ipv6_issue.as_str(),
                    false if !node.ipv4_issue.is_empty() => node.ipv4_issue.as_str(),
                    true => "missing_aaaa",
                    false => "missing_a",
                };
                candidate_traces.push(empty_candidate_trace(node, None, reason));
            }
            continue;
        };
        if let Some(routing) = &params.routing {
            if !node.status.eq_ignore_ascii_case("online") {
                if collect_trace {
                    candidate_traces.push(empty_candidate_trace(node, Some(ip), "offline"));
                }
                continue;
            }
            let in_primary = routing.primary.matches(node);
            let in_backup = routing
                .backup
                .as_ref()
                .is_some_and(|pool| pool.filters.matches(node));
            if !in_primary && !in_backup {
                if collect_trace {
                    candidate_traces.push(empty_candidate_trace(
                        node,
                        Some(ip),
                        "filtered_by_pool",
                    ));
                }
                continue;
            }
            let scored = score_candidate(oracle, node, ip, &params, client, &clean_domain, collect_trace);
            if routing.backup.as_ref().is_some_and(|pool| pool.overflow)
                && scored.peak_utilization > OVERFLOW_THRESHOLD
            {
                if collect_trace {
                    candidate_traces.push(candidate_trace_from_scored(
                        &scored,
                        true,
                        true,
                        "load_above_0.80",
                    ));
                }
                continue;
            }
            if scored.load_index > OVERLOAD_THRESHOLD {
                if collect_trace {
                    candidate_traces.push(candidate_trace_from_scored(
                        &scored,
                        true,
                        true,
                        "load_above_0.92",
                    ));
                }
                continue;
            }
            if collect_trace {
                candidate_traces.push(candidate_trace_from_scored(&scored, true, false, ""));
            }
            if in_primary {
                primary.push(scored);
            } else {
                backup.push(scored);
            }
            continue;
        }
        if !params.filter_tags.is_empty()
            && !node.tags.iter().any(|tag| {
                params
                    .filter_tags
                    .iter()
                    .any(|requested| requested.eq_ignore_ascii_case(&tag.slug))
            })
        {
            if collect_trace {
                candidate_traces.push(empty_candidate_trace(node, Some(ip), "filtered_tag"));
            }
            continue;
        }
        let scored = score_candidate(oracle, node, ip, &params, client, &clean_domain, collect_trace);
        any_non_quarantined.push(scored.clone());

        if !node.status.eq_ignore_ascii_case("online") {
            if collect_trace {
                candidate_traces.push(candidate_trace_from_scored(
                    &scored, false, false, "offline",
                ));
            }
            continue;
        }
        unfiltered_online.push(scored.clone());

        if let Some(reason) = pool_filter_exclusion_reason(node, &params) {
            if collect_trace {
                candidate_traces.push(candidate_trace_from_scored(&scored, false, false, reason));
            }
            continue;
        }
        if scored.load_index > OVERLOAD_THRESHOLD {
            if collect_trace {
                candidate_traces.push(candidate_trace_from_scored(
                    &scored,
                    true,
                    true,
                    "load_above_0.92",
                ));
            }
            overloaded.push(scored);
        } else {
            if collect_trace {
                candidate_traces.push(candidate_trace_from_scored(&scored, true, false, ""));
            }
            primary.push(scored);
        }
    }

    sort_candidates(&mut primary);

    let mut fallback_used = false;
    let mut fallback_reason = String::new();
    let mut hysteresis_applied = false;
    let mut explored_node_id = String::new();

    let (chosen, exploration_used, out_ttl) = if !primary.is_empty() {
        if params.mode == "smart"
            && primary.len() >= 2
            && client.from_ecs
            && (params.routing.is_none() || !params.explicit_ttl)
        {
            if let Some(explored_idx) = select_exploration_candidate(
                &client.client_prefix,
                &clean_domain,
                &primary,
                now_unix_secs,
            ) {
                let explored = primary.remove(explored_idx);
                explored_node_id = explored.node.node_id.clone();
                primary.insert(0, explored);
                let out_ans = primary.into_iter().take(params.max_answers).collect();
                (out_ans, true, params.ttl.min(EXPLORATION_MAX_TTL))
            } else {
                let (ans, applied, ttl) = apply_hysteresis_and_take(
                    primary,
                    hysteresis,
                    policy.raw.id,
                    &client.client_prefix,
                    &upper_qtype,
                    now,
                    params.max_answers,
                    params.ttl,
                );
                hysteresis_applied = applied;
                (ans, false, ttl)
            }
        } else if params.mode == "smart" {
            let (ans, applied, ttl) = apply_hysteresis_and_take(
                primary,
                hysteresis,
                policy.raw.id,
                &client.client_prefix,
                &upper_qtype,
                now,
                params.max_answers,
                params.ttl,
            );
            hysteresis_applied = applied;
            (ans, false, ttl)
        } else {
            (
                primary.into_iter().take(params.max_answers).collect(),
                false,
                params.ttl,
            )
        }
    } else if let Some(routing) = &params.routing {
        let mut ttl = params.ttl;
        let mut max_answers = params.max_answers;
        if !backup.is_empty()
            && let Some(pool) = &routing.backup
        {
            fallback_used = true;
            fallback_reason = "branch_backup_pool".to_string();
            ttl = pool
                .ttl
                .filter(|ttl| (10..=86400).contains(ttl))
                .unwrap_or(ttl);
            max_answers = pool
                .max_answers
                .filter(|limit| (1..=16).contains(limit))
                .unwrap_or(max_answers);
        } else if backup.is_empty() {
            fallback_reason = "no_eligible_nodes".to_string();
        }
        sort_candidates(&mut backup);
        (backup.into_iter().take(max_answers).collect(), false, ttl)
    } else {
        fallback_used = true;
        let (ans, reason) = select_fallback(
            &policy.raw,
            &params,
            overloaded,
            unfiltered_online,
            any_non_quarantined,
        );
        fallback_reason = reason.to_string();
        (ans, false, params.ttl)
    };

    let selected_ids: HashSet<&str> = if collect_trace {
        chosen.iter().map(|c| c.node.node_id.as_str()).collect()
    } else {
        HashSet::new()
    };
    let trace_answers = if collect_trace {
        chosen
            .iter()
            .map(|c| SelectedAnswerTrace {
                node_id: c.node.node_id.clone(),
                name: c.node.name.clone(),
                ip: c.ip.to_string(),
                score: round4(c.final_score),
            })
            .collect()
    } else {
        Vec::new()
    };

    let answers = chosen
        .into_iter()
        .map(|c| SelectedIp {
            node_id: c.node.node_id.clone(),
            ip: c.ip,
            score: c.final_score,
        })
        .collect();

    let output = SelectionOutput {
        cname_target: None,
        answers,
        ttl: out_ttl,
        exploration_used,
        branch_scoped: params.routing.is_some(),
    };

    let trace = collect_trace.then(|| {
        for cand in &mut candidate_traces {
            if selected_ids.contains(cand.node_id.as_str()) {
                cand.selected = true;
            }
        }
        SelectionTrace {
            record_type: if output.answers.is_empty() {
                String::new()
            } else {
                upper_qtype
            },
            cname_target: None,
            rcode: "NOERROR",
            policy_id: policy.raw.id,
            policy_name: policy.raw.name.clone(),
            mode: params.mode,
            ttl: out_ttl,
            fallback_used,
            fallback_reason,
            hysteresis_applied,
            exploration_used,
            explored_node_id,
            matched_nodes,
            matched_conditions,
            answers: trace_answers,
            candidates: candidate_traces,
        }
    });

    Ok(SelectionRun { output, trace })
}

#[allow(clippy::too_many_arguments)]
fn apply_hysteresis_and_take<'a>(
    mut primary: Vec<ScoredCandidate<'a>>,
    hysteresis: Option<&HysteresisTracker>,
    policy_id: u64,
    client_prefix: &str,
    upper_qtype: &str,
    now: Instant,
    max_answers: usize,
    ttl: u32,
) -> (Vec<ScoredCandidate<'a>>, bool, u32) {
    let mut applied = false;
    if let Some(hyst) = hysteresis {
        let key = format!("{policy_id}:{client_prefix}:{upper_qtype}");
        if let Some(prev_id) = hyst.get(&key, now) {
            if primary[0].node.node_id != prev_id {
                if let Some(idx) = primary.iter().position(|c| c.node.node_id == prev_id) {
                    if primary[0].final_score <= primary[idx].final_score * HYSTERESIS_MARGIN {
                        let promoted = primary.remove(idx);
                        primary.insert(0, promoted);
                        applied = true;
                    }
                }
            }
        }
        hyst.set(key, primary[0].node.node_id.clone(), now);
    }
    (primary.into_iter().take(max_answers).collect(), applied, ttl)
}

fn select_exploration_candidate(
    client_prefix: &str,
    domain: &str,
    primary: &[ScoredCandidate<'_>],
    now_unix_secs: u64,
) -> Option<usize> {
    if primary.len() < 2 {
        return None;
    }
    let primary_rtt = primary[0].effective_rtt_ms;
    let mut priorities = vec![0.0; primary.len()];
    let mut sum_priority = 0.0;
    let mut max_priority = 0.0f64;

    for (idx, cand) in primary.iter().enumerate().skip(1) {
        let prio = effective_explore_priority(cand, primary_rtt);
        if prio > 0.0 {
            priorities[idx] = prio;
            sum_priority += prio;
            if prio > max_priority {
                max_priority = prio;
            }
        }
    }
    if sum_priority <= 0.0 || max_priority <= 0.0 {
        return None;
    }

    let budget = (MAX_EXPLORE_BUDGET * max_priority).clamp(MIN_EXPLORE_BUDGET, MAX_EXPLORE_BUDGET);
    let bucket = now_unix_secs / EXPLORE_TIME_BUCKET_SECS;
    let u = deterministic_explore_unit_float(client_prefix, domain, bucket);
    if u >= budget {
        return None;
    }

    let target = (u / budget) * sum_priority;
    let mut cum = 0.0;
    let mut last_valid = None;
    for (idx, &prio) in priorities.iter().enumerate().skip(1) {
        if prio <= 0.0 {
            continue;
        }
        last_valid = Some(idx);
        cum += prio;
        if cum >= target {
            return Some(idx);
        }
    }
    last_valid
}

fn effective_explore_priority(cand: &ScoredCandidate<'_>, primary_rtt: f64) -> f64 {
    let prio = cand.explore_priority.clamp(0.0, 1.0);
    if prio > 0.0 {
        return prio;
    }
    let is_cold_start = cand.source_tier == "geo_prior" || cand.source_tier == "inferred";
    if !is_cold_start || cand.effective_rtt_ms <= 0.0 {
        return 0.0;
    }
    if primary_rtt <= 0.0
        || cand.effective_rtt_ms
            <= primary_rtt * COLD_START_EXPLORE_MAX_RATIO + COLD_START_EXPLORE_OVERHEAD_MS
    {
        return COLD_START_EXPLORE_PRIORITY;
    }
    0.0
}

fn select_fallback<'a>(
    policy: &SnapshotPolicy,
    params: &PolicyParams,
    mut overloaded: Vec<ScoredCandidate<'a>>,
    mut unfiltered_online: Vec<ScoredCandidate<'a>>,
    mut any_non_quarantined: Vec<ScoredCandidate<'a>>,
) -> (Vec<ScoredCandidate<'a>>, &'static str) {
    if policy
        .fallback_strategy
        .eq_ignore_ascii_case("static_nodes")
        && !policy.fallback_node_ids.is_empty()
    {
        let allowed: HashSet<&str> = policy
            .fallback_node_ids
            .iter()
            .map(String::as_str)
            .collect();
        let mut static_list: Vec<ScoredCandidate<'a>> = unfiltered_online
            .iter()
            .filter(|c| allowed.contains(c.node.node_id.as_str()))
            .cloned()
            .collect();
        sort_candidates(&mut static_list);
        if !static_list.is_empty() {
            return (
                static_list.into_iter().take(params.max_answers).collect(),
                "static_nodes",
            );
        }
    }
    if !overloaded.is_empty() {
        sort_candidates(&mut overloaded);
        return (
            overloaded.into_iter().take(params.max_answers).collect(),
            "overloaded_filtered_pool",
        );
    }
    if !unfiltered_online.is_empty() {
        sort_candidates(&mut unfiltered_online);
        let reason = match policy.fallback_strategy.trim().to_ascii_lowercase().as_str() {
            "load_balance" => "load_balance",
            "all_healthy" => "all_healthy",
            "static_nodes" => "static_nodes",
            _ => "smart",
        };
        return (
            unfiltered_online
                .into_iter()
                .take(params.max_answers)
                .collect(),
            reason,
        );
    }
    sort_candidates(&mut any_non_quarantined);
    if !any_non_quarantined.is_empty() {
        return (
            any_non_quarantined
                .into_iter()
                .take(params.max_answers)
                .collect(),
            "non_quarantined_safety_net",
        );
    }
    (Vec::new(), "no_eligible_nodes")
}

fn score_candidate<'a>(
    oracle: &dyn QualityOracle,
    node: &'a SnapshotNode,
    ip: IpAddr,
    params: &PolicyParams,
    client: &ClientProfile,
    domain: &str,
    collect_trace: bool,
) -> ScoredCandidate<'a> {
    let link = oracle.evaluate_node(&node.node_id, client);

    let bw_util = if node.capacity_bandwidth_mbps > 0 && node.bandwidth_mbps > 0.0 {
        (node.bandwidth_mbps / node.capacity_bandwidth_mbps as f64).clamp(0.0, 1.5)
    } else {
        0.0
    };
    let conn_util = if node.capacity_connections > 0 && node.active_connections > 0 {
        (node.active_connections as f64 / node.capacity_connections as f64).clamp(0.0, 1.5)
    } else {
        0.0
    };
    let cap_util = bw_util.max(conn_util);
    let cpu_ratio = node.cpu_usage_percent.clamp(0.0, 100.0) / 100.0;
    let mem_ratio = node.memory_usage_percent.clamp(0.0, 100.0) / 100.0;
    let load_index = 0.45 * cpu_ratio + 0.25 * mem_ratio + 0.30 * cap_util;
    let s_load = (1.0 - load_index.clamp(0.0, 1.5).powf(1.8)).max(0.0);

    let s_geo = match (
        client.latitude,
        client.longitude,
        node.geo_latitude,
        node.geo_longitude,
    ) {
        (Some(clat), Some(clon), Some(nlat), Some(nlon)) => {
            let dist = haversine_km(clat, clon, nlat, nlon);
            1.0 / (1.0 + dist / 2000.0)
        }
        _ => 0.5,
    };

    let eff_rtt = link.effective_rtt_ms;
    let p95_w = link.p95_weight.clamp(0.0, MAX_P95_TAIL_WEIGHT);
    let scored_rtt = if eff_rtt > 0.0 && link.rtt_p95_ms > eff_rtt && p95_w > 0.0 {
        eff_rtt + p95_w * (link.rtt_p95_ms - eff_rtt)
    } else {
        eff_rtt
    };

    let s_lat = if scored_rtt > 0.0 {
        ((1.0 / (1.0 + scored_rtt / 80.0)) * (1.0 - link.loss_rate.clamp(0.0, 1.0))).clamp(0.0, 1.0)
    } else {
        (link.quality_score / 100.0).clamp(0.0, 1.0)
    };

    let tag_mult = if params.use_tag_weights && !node.tags.is_empty() {
        let mut prod = 1.0;
        for t in &node.tags {
            if t.effective_weight > 0.0 {
                prod *= t.effective_weight;
            }
        }
        prod.clamp(0.25, 4.0)
    } else {
        1.0
    };

    let cap_wt = (node.capacity_weight.max(1)) as f64;
    let (final_score, sort_rank) = if params.mode == "load_balance" {
        let g = (cap_wt / 100.0) * s_load.max(0.05) * tag_mult;
        let u = deterministic_unit_float(&client.client_prefix, domain, &node.node_id);
        let rank = g / (-u.ln()).max(1e-6);
        (g, rank)
    } else {
        let sum = params.w_lat + params.w_load + params.w_geo;
        let (wl, wlo, wg) = if sum <= 0.0 {
            (0.55, 0.30, 0.15)
        } else {
            (params.w_lat / sum, params.w_load / sum, params.w_geo / sum)
        };
        let score =
            (wl * s_lat + wlo * s_load + wg * s_geo) * tag_mult * (cap_wt / 100.0).powf(0.15);
        (score, score)
    };

    ScoredCandidate {
        node,
        ip,
        load_index,
        peak_utilization: cpu_ratio.max(cap_util),
        effective_rtt_ms: eff_rtt,
        rtt_p95_ms: link.rtt_p95_ms,
        p95_weight: p95_w,
        loss_rate: link.loss_rate.clamp(0.0, 1.0),
        confidence: link.confidence,
        quality_state: collect_trace.then_some(link.quality_state),
        source_tier: link.source_tier,
        explore_priority: link.explore_priority.clamp(0.0, 1.0),
        s_lat,
        s_load,
        s_geo,
        tag_mult,
        final_score,
        sort_rank,
    }
}

fn sort_candidates(items: &mut [ScoredCandidate<'_>]) {
    items.sort_by(|a, b| {
        b.sort_rank
            .partial_cmp(&a.sort_rank)
            .unwrap_or(std::cmp::Ordering::Equal)
            .then_with(|| a.node.node_id.cmp(&b.node.node_id))
    });
}

fn pick_node_ip(node: &SnapshotNode, is_v6: bool) -> Option<IpAddr> {
    if is_v6 {
        let ip = node.ipv6.trim().parse::<IpAddr>().ok()?;
        if ip.is_ipv6() { Some(ip) } else { None }
    } else {
        let ip = node.ipv4.trim().parse::<IpAddr>().ok()?;
        if ip.is_ipv4() { Some(ip) } else { None }
    }
}

fn deterministic_unit_float(client_key: &str, domain: &str, node_id: &str) -> f64 {
    unit_float_from_seed(&format!("{client_key}|{domain}|{node_id}"))
}

fn deterministic_explore_unit_float(client_prefix: &str, domain: &str, time_bucket: u64) -> f64 {
    unit_float_from_seed(&format!("explore|{client_prefix}|{domain}|{time_bucket}"))
}

fn unit_float_from_seed(seed: &str) -> f64 {
    let mut hasher = Sha256::new();
    hasher.update(seed.as_bytes());
    let digest = hasher.finalize();
    let raw = u64::from_be_bytes(digest[..8].try_into().unwrap_or([0; 8]));
    ((raw % 1_000_000) as f64 + 1.0) / 1_000_002.0
}

struct JdmEvalOutput {
    value: Value,
    matched_nodes: Vec<String>,
    matched_conditions: Vec<String>,
}

struct JdmEvalJob {
    decision: Arc<Decision>,
    ctx_val: Value,
    trace: bool,
    reply: oneshot::Sender<Result<JdmEvalOutput, String>>,
}

static JDM_EVAL_POOL: OnceLock<Result<mpsc::Sender<JdmEvalJob>, String>> = OnceLock::new();

fn extract_zen_trace(trace: Option<EvaluationTrace>) -> (Vec<String>, Vec<String>) {
    let Some(EvaluationTrace::Graph(map)) = trace else {
        return (Vec::new(), Vec::new());
    };
    let mut ordered: Vec<_> = map.into_values().collect();
    ordered.sort_by_key(|entry| entry.order);
    let mut nodes = Vec::with_capacity(ordered.len());
    let mut conditions = Vec::new();
    for entry in ordered {
        let id = entry.id.to_string();
        if let Some(data) = entry.trace_data {
            let val = Value::from(data);
            if let Some(stmts) = val.get("statements").and_then(Value::as_array) {
                for stmt in stmts {
                    if let Some(stmt_id) = stmt.get("id").and_then(Value::as_str) {
                        conditions.push(format!("{id}:{stmt_id}"));
                    }
                }
            }
        }
        nodes.push(id);
    }
    (nodes, conditions)
}

fn jdm_eval_sender() -> Result<&'static mpsc::Sender<JdmEvalJob>, String> {
    match JDM_EVAL_POOL.get_or_init(|| {
        let workers = std::thread::available_parallelism().map_or(4, |n| n.get().clamp(2, 8));
        let (tx, rx) = mpsc::channel::<JdmEvalJob>(workers * 64);
        let shared_rx = Arc::new(Mutex::new(rx));
        for idx in 0..workers {
            let rx = Arc::clone(&shared_rx);
            let rt = tokio::runtime::Builder::new_current_thread()
                .build()
                .map_err(|err| format!("build zen-engine runtime: {err}"))?;
            std::thread::Builder::new()
                .name(format!("smartdns-jdm-{idx}"))
                .spawn(move || {
                    rt.block_on(async move {
                        loop {
                            let job = {
                                let mut guard = rx.lock().await;
                                guard.recv().await
                            };
                            let Some(job) = job else {
                                break;
                            };
                            let input = Variable::from(job.ctx_val);
                            let res = if job.trace {
                                job.decision
                                    .evaluate_with_opts(
                                        input,
                                        EvaluationOptions {
                                            trace: true,
                                            ..Default::default()
                                        },
                                    )
                                    .await
                                    .map(|resp| {
                                        let (matched_nodes, matched_conditions) =
                                            extract_zen_trace(resp.trace);
                                        JdmEvalOutput {
                                            value: Value::from(resp.result),
                                            matched_nodes,
                                            matched_conditions,
                                        }
                                    })
                            } else {
                                job.decision.evaluate(input).await.map(|resp| JdmEvalOutput {
                                    value: Value::from(resp.result),
                                    matched_nodes: Vec::new(),
                                    matched_conditions: Vec::new(),
                                })
                            }
                            .map_err(|error| format!("{error}"));
                            let _ = job.reply.send(res);
                        }
                    });
                })
                .map_err(|err| format!("spawn smartdns jdm worker: {err}"))?;
        }
        Ok(tx)
    }) {
        Ok(sender) => Ok(sender),
        Err(err) => Err(err.clone()),
    }
}

async fn evaluate_decision(
    decision: Arc<Decision>,
    ctx_val: Value,
    trace: bool,
) -> Result<JdmEvalOutput> {
    let sender = jdm_eval_sender().map_err(|err| anyhow::anyhow!("{err}"))?;
    let (reply_tx, reply_rx) = oneshot::channel();
    sender
        .send(JdmEvalJob {
            decision,
            ctx_val,
            trace,
            reply: reply_tx,
        })
        .await
        .map_err(|_| anyhow::anyhow!("SmartDNS decision evaluator channel closed"))?;
    let out = reply_rx
        .await
        .map_err(|_| anyhow::anyhow!("SmartDNS decision evaluator dropped response"))?
        .map_err(|err| anyhow::anyhow!("{err}"))?;
    Ok(out)
}
