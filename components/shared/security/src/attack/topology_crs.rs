//! Audited SCEF v2.1 semantic topology (`crs_topology_v1`) covering all 256 active WAF rules.

use crate::engine::EngineRuleMetadata;
use crate::scoring::{
    Aggregation, Confidence, Decision, FamilySpec, PatternRelation, ProtectedPattern,
    RequiredGroup, RuleAction, RuleSource, RuleSpec, Severity, TopologyManifest, SCOPE_REQUEST,
};

pub const CRS_TOPOLOGY_VERSION: &str = "crs-4.30.0-topology-v1";
pub const CRS_WEIGHT_VERSION: &str = "scef-v2.1-weights-v1";
pub const CRS_PROTECTION_CONTRACT_VERSION: &str = "approved-patterns-v1";
pub const DEFAULT_RAW_BLOCK_BOUNDARY: u64 = 70;
pub const DEFAULT_WEAK_SIGNAL_BUDGET: u64 = 20;

/// Returns all SCEF correlation families forming a disjoint partition of CRS semantic groups (§6.2).
pub fn crs_families() -> Vec<FamilySpec> {
    vec![
        // Protocol anomalies & smuggling
        FamilySpec {
            id: "http.protocol.smuggling".into(),
            aggregation: Aggregation::CappedSum {
                cap: 110,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "http.protocol.framing".into(),
            aggregation: Aggregation::CappedSum {
                cap: 100,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "http.protocol.headers".into(),
            aggregation: Aggregation::CappedSum {
                cap: 100,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "http.protocol.encoding".into(),
            aggregation: Aggregation::CappedSum {
                cap: 95,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "http.protocol.range".into(),
            aggregation: Aggregation::CappedSum {
                cap: 75,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "bg.protocol.range_noise".into(),
            aggregation: Aggregation::Max,
            is_weak_signal: true,
        },
        // CRLF / header splitting
        FamilySpec {
            id: "http.crlf_injection".into(),
            aggregation: Aggregation::CappedSum {
                cap: 105,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        // Multipart / malicious upload
        FamilySpec {
            id: "upload.multipart_evasion".into(),
            aggregation: Aggregation::CappedSum {
                cap: 105,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "upload.executable_artifact".into(),
            aggregation: Aggregation::CappedSum {
                cap: 110,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        // Path traversal & file inclusion
        FamilySpec {
            id: "path.traversal".into(),
            aggregation: Aggregation::Max,
            is_weak_signal: false,
        },
        FamilySpec {
            id: "file.lfi".into(),
            aggregation: Aggregation::CappedSum {
                cap: 110,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "file.rfi".into(),
            aggregation: Aggregation::CappedSum {
                cap: 105,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        // Command injection
        FamilySpec {
            id: "rce.shell_execution".into(),
            aggregation: Aggregation::CappedSum {
                cap: 120,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "rce.windows".into(),
            aggregation: Aggregation::CappedSum {
                cap: 105,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "rce.mail_protocol".into(),
            aggregation: Aggregation::Max,
            is_weak_signal: false,
        },
        // SQL injection
        FamilySpec {
            id: "sqli.syntax".into(),
            aggregation: Aggregation::CappedSum {
                cap: 120,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "sqli.evasion".into(),
            aggregation: Aggregation::CappedSum {
                cap: 105,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "sqli.char_anomaly".into(),
            aggregation: Aggregation::CappedSum {
                cap: 55,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        // XSS
        FamilySpec {
            id: "xss.syntax".into(),
            aggregation: Aggregation::CappedSum {
                cap: 115,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "xss.filter_heuristics".into(),
            aggregation: Aggregation::Max,
            is_weak_signal: false,
        },
        // PHP / Java / Generic / SSTI / SSRF / XXE / CSRF
        FamilySpec {
            id: "php.execution".into(),
            aggregation: Aggregation::CappedSum {
                cap: 110,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "php.deserialization".into(),
            aggregation: Aggregation::Max,
            is_weak_signal: false,
        },
        FamilySpec {
            id: "java.execution".into(),
            aggregation: Aggregation::CappedSum {
                cap: 115,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "java.deserialization".into(),
            aggregation: Aggregation::CappedSum {
                cap: 110,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "runtime.generic_injection".into(),
            aggregation: Aggregation::CappedSum {
                cap: 110,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "ssti.template".into(),
            aggregation: Aggregation::CappedSum {
                cap: 105,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "ssrf.network_target".into(),
            aggregation: Aggregation::CappedSum {
                cap: 105,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "xml.xxe".into(),
            aggregation: Aggregation::CappedSum {
                cap: 100,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
        FamilySpec {
            id: "csrf.origin_validation".into(),
            aggregation: Aggregation::CappedSum {
                cap: 100,
                cap_limits_stacking_only: true,
            },
            is_weak_signal: false,
        },
    ]
}

/// Baseline approved protected evidence patterns enforced under full-catalog snapshots (§6.7).
pub fn crs_default_protected_patterns() -> Vec<ProtectedPattern> {
    let single = |id: &str, semantic_id: &str, min_units: u64| ProtectedPattern {
        id: id.to_owned(),
        policy_id: "default".to_owned(),
        required_groups: vec![RequiredGroup {
            semantic_id: semantic_id.to_owned(),
            scope_id: SCOPE_REQUEST.to_owned(),
            min_units,
        }],
        required_relation: PatternRelation::RequestCooccurrence,
        required_action: Decision::Block,
    };
    vec![
        single("protect.sqli.libinjection", "sqli.libinjection", 75),
        single("protect.xss.libinjection", "xss.libinjection", 75),
        single("protect.rce.shellshock", "rce.shellshock", 80),
        single("protect.path.traversal", "path.traversal.dotdot", 75),
        single("protect.xxe.system_dtd", "xml.xxe.entity_or_system_dtd", 75),
        single("protect.ssrf.cloud_metadata", "ssrf.cloud_metadata", 75),
        single("protect.ssti.expression", "ssti.template_expression", 70),
        single("protect.java.log4shell", "java.log4shell_jndi", 75),
        single("protect.http.smuggling", "http.smuggling.request", 80),
    ]
}

/// Maps any catalog rule metadata into its SCEF v2.1 [`RuleSpec`] with semantic group, family, confidence, and weight.
pub fn rule_spec_from_metadata(meta: &EngineRuleMetadata, action: RuleAction) -> RuleSpec {
    let severity = match meta.severity.as_str() {
        "critical" => Severity::Critical,
        "error" => Severity::Error,
        "warning" => Severity::Warning,
        _ => Severity::Notice,
    };
    let (semantic_group, family, confidence, weight) =
        classify_rule_topology(meta.id, &meta.category, severity, meta.essential);

    RuleSpec {
        id: meta.id,
        revision: 1,
        category: meta.category.clone(),
        message: meta.message.clone(),
        paranoia: meta.paranoia,
        essential: meta.essential,
        balanced: meta.balanced,
        severity,
        confidence,
        weight,
        semantic_group: semantic_group.to_owned(),
        family: family.to_owned(),
        scope: SCOPE_REQUEST.to_owned(),
        action,
        source: RuleSource::Managed,
    }
}

/// Builds a validated [`TopologyManifest`] from a slice of [`RuleSpec`] entries.
pub fn build_topology_manifest(rules: Vec<RuleSpec>) -> TopologyManifest {
    TopologyManifest {
        schema_version: 1,
        group_and_family_version: CRS_TOPOLOGY_VERSION.to_owned(),
        weight_version: CRS_WEIGHT_VERSION.to_owned(),
        weak_signal_budget: DEFAULT_WEAK_SIGNAL_BUDGET,
        combinations_enabled: false,
        approved_scopes: vec![SCOPE_REQUEST.to_owned()],
        families: crs_families(),
        rules,
        combinations: Vec::new(),
        combination_family_caps: Default::default(),
        compatible_view_groups: Vec::new(),
    }
}

fn classify_rule_topology(
    id: u32,
    category: &str,
    severity: Severity,
    essential: bool,
) -> (&'static str, &'static str, Confidence, u64) {
    match id {
        // XXE
        11071 => (
            "xml.xxe.entity_or_system_dtd",
            "xml.xxe",
            Confidence::VeryHigh,
            80,
        ),
        11072 => (
            "xml.xxe.nonstandard_public_dtd",
            "xml.xxe",
            Confidence::High,
            70,
        ),
        // CSRF
        11151 => (
            "csrf.cross_origin_cookie",
            "csrf.origin_validation",
            Confidence::VeryHigh,
            80,
        ),
        11152 => (
            "csrf.missing_origin_cookie",
            "csrf.origin_validation",
            Confidence::High,
            70,
        ),
        // Malformed HTTP & smuggling
        920100 => (
            "http.request_line.invalid",
            "http.protocol.framing",
            Confidence::Medium,
            40,
        ),
        920160 => (
            "http.framing.non_numeric_cl",
            "http.protocol.framing",
            Confidence::VeryHigh,
            80,
        ),
        920170 => (
            "http.framing.get_head_body",
            "http.protocol.framing",
            Confidence::VeryHigh,
            80,
        ),
        920171 => (
            "http.framing.get_head_te",
            "http.protocol.framing",
            Confidence::VeryHigh,
            80,
        ),
        920180 => (
            "http.framing.post_missing_len",
            "http.protocol.framing",
            Confidence::Medium,
            35,
        ),
        920181 => (
            "http.framing.cl_and_te",
            "http.protocol.framing",
            Confidence::Medium,
            40,
        ),
        920190 => (
            "http.range.invalid_bounds",
            "http.protocol.range",
            Confidence::Medium,
            40,
        ),
        920200..=920202 => (
            "http.range.too_many_fields",
            "bg.protocol.range_noise",
            Confidence::Background,
            10,
        ),
        920210 => (
            "http.headers.conflicting_connection",
            "http.protocol.headers",
            Confidence::Medium,
            35,
        ),
        920230 | 920240 => (
            "http.encoding.url_abuse",
            "http.protocol.encoding",
            Confidence::Medium,
            40,
        ),
        920250 | 920260 => (
            "http.encoding.unicode_abuse",
            "http.protocol.encoding",
            Confidence::Medium,
            35,
        ),
        920270 => (
            "http.chars.null_byte",
            "http.protocol.headers",
            Confidence::VeryHigh,
            80,
        ),
        920271 | 920275 => (
            "http.chars.restricted",
            "http.protocol.headers",
            Confidence::High,
            70,
        ),
        920280 | 920290 => (
            "http.headers.host_invalid",
            "http.protocol.headers",
            Confidence::High,
            70,
        ),
        920460 | 920540 => (
            "http.encoding.abnormal_escape",
            "http.protocol.encoding",
            Confidence::High,
            70,
        ),
        920470 | 920530 | 920620 | 921421 | 921422 => (
            "http.headers.content_type_anomaly",
            "http.protocol.headers",
            Confidence::High,
            70,
        ),
        920510 | 920521 => (
            "http.headers.transport_invalid",
            "http.protocol.headers",
            Confidence::High,
            70,
        ),
        920610 => (
            "http.uri.raw_fragment",
            "http.protocol.framing",
            Confidence::High,
            70,
        ),
        920660 => (
            "http.range.obsolete_header",
            "http.protocol.range",
            Confidence::Medium,
            35,
        ),
        921110 => (
            "http.smuggling.request",
            "http.protocol.smuggling",
            Confidence::VeryHigh,
            85,
        ),
        921180 | 921210 | 921220 => (
            "http.smuggling.parameter_pollution",
            "http.protocol.smuggling",
            Confidence::High,
            70,
        ),
        921240 => (
            "http.smuggling.mod_proxy_unix",
            "http.protocol.smuggling",
            Confidence::High,
            70,
        ),
        921250 => (
            "http.smuggling.cookie_v1",
            "http.protocol.smuggling",
            Confidence::VeryHigh,
            75,
        ),

        // CRLF injection
        921120 | 921130 => (
            "http.crlf.response_splitting",
            "http.crlf_injection",
            Confidence::VeryHigh,
            80,
        ),
        921140 | 921150 | 921151 => (
            "http.crlf.header_injection",
            "http.crlf_injection",
            Confidence::High,
            75,
        ),
        921160 | 921190 => (
            "http.crlf.path_or_header_split",
            "http.crlf_injection",
            Confidence::VeryHigh,
            80,
        ),

        // Malicious upload & multipart
        920120 | 920121 => (
            "upload.multipart.bypass",
            "upload.multipart_evasion",
            Confidence::VeryHigh,
            80,
        ),
        922100 | 922110 | 922120 | 922130 => (
            "upload.multipart.header_violation",
            "upload.multipart_evasion",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 75 } else { 70 },
        ),
        932180 => (
            "upload.restricted_dotfile",
            "upload.executable_artifact",
            Confidence::VeryHigh,
            80,
        ),
        933110 | 933111 | 933220 => (
            "upload.php_script_or_session",
            "upload.executable_artifact",
            Confidence::VeryHigh,
            80,
        ),
        944140 => (
            "upload.java_jsp_script",
            "upload.executable_artifact",
            Confidence::VeryHigh,
            80,
        ),

        // Path traversal & file inclusion
        930100 | 930110 => (
            "path.traversal.dotdot",
            "path.traversal",
            Confidence::VeryHigh,
            80,
        ),
        930120 | 930121 => (
            "file.lfi.os_sensitive",
            "file.lfi",
            Confidence::VeryHigh,
            80,
        ),
        930130 | 930140 => (
            "file.lfi.restricted_artifact",
            "file.lfi",
            Confidence::VeryHigh,
            80,
        ),
        931100 | 931110 | 931120 | 931130 | 931131 => (
            "file.rfi.external_url",
            "file.rfi",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 75 } else { 70 },
        ),

        // Command injection
        932120 | 932125 | 932140 | 932370 | 932371 | 932380 => (
            "rce.windows.command",
            "rce.windows",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 75 } else { 70 },
        ),
        932170 | 932171 => (
            "rce.shellshock",
            "rce.shell_execution",
            Confidence::VeryHigh,
            85,
        ),
        932130 | 932131 | 932270 | 932271 | 932280 | 932281 => (
            "rce.unix.shell_expansion",
            "rce.shell_execution",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 75 } else { 70 },
        ),
        932160 | 932161 | 932175 | 932230 | 932231 | 932232 | 932235 | 932236 | 932237 | 932238
        | 932239 | 932250 | 932260 | 932330 | 932331 | 932340 | 932350 | 932390 => (
            "rce.unix.direct_command",
            "rce.shell_execution",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 80 } else { 70 },
        ),
        932190 | 932200 | 932205 | 932206 | 932207 | 932210 | 932220 | 932240 | 932290 => (
            "rce.unix.evasion_or_pipe",
            "rce.shell_execution",
            Confidence::High,
            70,
        ),
        932300 | 932301 | 932310 | 932311 | 932320 | 932321 => (
            "rce.mail.protocol_injection",
            "rce.mail_protocol",
            Confidence::High,
            70,
        ),

        // PHP injection & deserialization
        933170 => (
            "php.serialized_object",
            "php.deserialization",
            Confidence::VeryHigh,
            80,
        ),
        933100 | 933190 => (
            "php.code_tag",
            "php.execution",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 75 } else { 70 },
        ),
        933120 | 933130 | 933131 | 933135 => {
            ("php.variable_or_ini", "php.execution", Confidence::High, 70)
        }
        933140 | 933200 => (
            "php.stream_wrapper",
            "php.execution",
            Confidence::VeryHigh,
            75,
        ),
        933150 | 933151 | 933152 | 933153 | 933160 | 933161 | 933180 | 933210 | 933211 => (
            "php.function_invocation",
            "php.execution",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 80 } else { 70 },
        ),

        // SSRF / SSTI / Generic injection
        934110 => (
            "ssrf.cloud_metadata",
            "ssrf.network_target",
            Confidence::VeryHigh,
            80,
        ),
        934120 | 934170 | 934190 => (
            "ssrf.internal_or_scheme",
            "ssrf.network_target",
            Confidence::High,
            70,
        ),
        934180 | 934200 => (
            "ssti.template_expression",
            "ssti.template",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 80 } else { 70 },
        ),
        921200 => (
            "generic.ldap_injection",
            "runtime.generic_injection",
            Confidence::VeryHigh,
            75,
        ),
        934100 | 934101 | 934160 => (
            "generic.nodejs_injection",
            "runtime.generic_injection",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 75 } else { 70 },
        ),
        934130 => (
            "generic.prototype_pollution",
            "runtime.generic_injection",
            Confidence::VeryHigh,
            80,
        ),
        934140 | 934150 => (
            "generic.perl_or_ruby_exec",
            "runtime.generic_injection",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 75 } else { 70 },
        ),
        934210 | 934220 => (
            "generic.orm_operator",
            "runtime.generic_injection",
            Confidence::High,
            70,
        ),

        // XSS
        941100 | 941101 => (
            "xss.libinjection",
            "xss.syntax",
            Confidence::VeryHigh,
            if id == 941100 { 80 } else { 75 },
        ),
        941110 | 941120 | 941130 | 941140 | 941150 | 941160 | 941170 => (
            "xss.html_tag_or_attr",
            "xss.syntax",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 75 } else { 70 },
        ),
        941180 | 941181 | 941210 | 941310 | 941320 | 941350 | 941360 | 941370 | 941380 | 941390
        | 941400 => (
            "xss.script_or_obfuscation",
            "xss.syntax",
            Confidence::High,
            70,
        ),
        941190 | 941200 | 941220..=941300 | 941330 | 941340 => (
            "xss.ie_filter_family",
            "xss.filter_heuristics",
            Confidence::High,
            70,
        ),

        // SQL Injection
        942100 | 942101 => (
            "sqli.libinjection",
            "sqli.syntax",
            Confidence::VeryHigh,
            if id == 942100 { 80 } else { 75 },
        ),
        942420 | 942421 => (
            "sqli.special_chars.cookies",
            "sqli.char_anomaly",
            Confidence::Medium,
            35,
        ),
        942430..=942432 => (
            "sqli.special_chars.args",
            "sqli.char_anomaly",
            Confidence::Medium,
            35,
        ),
        942460 => (
            "sqli.meta_chars.repetitive",
            "sqli.char_anomaly",
            Confidence::Medium,
            25,
        ),
        942160 | 942170 | 942280 => (
            "sqli.timing_delay",
            "sqli.syntax",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 80 } else { 70 },
        ),
        942180 | 942260 | 942270 | 942340 | 942520..=942522 | 942540 => (
            "sqli.auth_bypass_or_union",
            "sqli.syntax",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 80 } else { 70 },
        ),
        942200 | 942300 | 942440 | 942450 | 942500 | 942510 | 942511 | 942550 | 942560 => (
            "sqli.obfuscation_evasion",
            "sqli.evasion",
            Confidence::High,
            70,
        ),
        942120..=942530 => (
            "sqli.keyword_or_operator",
            "sqli.syntax",
            Confidence::High,
            70,
        ),

        // Java injection & deserialization
        944120 | 944200 | 944210 | 944240 => (
            "java.serialization_gadget",
            "java.deserialization",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 80 } else { 70 },
        ),
        944150..=944152 => (
            "java.log4shell_jndi",
            "java.execution",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 85 } else { 75 },
        ),
        944100 | 944110 | 944130 | 944250 | 944260 | 944300 => (
            "java.runtime_class_or_call",
            "java.execution",
            if essential {
                Confidence::VeryHigh
            } else {
                Confidence::High
            },
            if essential { 80 } else { 70 },
        ),

        // Safety fallback mapped unambiguously by category/severity (never ungrouped)
        _ => {
            let w = match severity {
                Severity::Critical if essential => 75,
                Severity::Critical => 70,
                Severity::Error => 50,
                Severity::Warning => 35,
                Severity::Notice => 15,
            };
            let conf = match severity {
                Severity::Critical => Confidence::High,
                Severity::Error => Confidence::Medium,
                Severity::Warning => Confidence::Medium,
                Severity::Notice => Confidence::Low,
            };
            match category {
                "sql_injection" => ("sqli.keyword_or_operator", "sqli.syntax", conf, w),
                "xss" => ("xss.script_or_obfuscation", "xss.syntax", conf, w),
                "command_injection" => ("rce.unix.direct_command", "rce.shell_execution", conf, w),
                "path_traversal" => ("path.traversal.dotdot", "path.traversal", conf, w),
                "file_inclusion" => ("file.lfi.os_sensitive", "file.lfi", conf, w),
                "malicious_upload" => (
                    "upload.restricted_dotfile",
                    "upload.executable_artifact",
                    conf,
                    w,
                ),
                "ssrf" => ("ssrf.internal_or_scheme", "ssrf.network_target", conf, w),
                "xxe" => ("xml.xxe.nonstandard_public_dtd", "xml.xxe", conf, w),
                "csrf" => (
                    "csrf.missing_origin_cookie",
                    "csrf.origin_validation",
                    conf,
                    w,
                ),
                "crlf_injection" => ("http.crlf.header_injection", "http.crlf_injection", conf, w),
                "php_deserialization" => ("php.serialized_object", "php.deserialization", conf, w),
                "php_injection" => ("php.function_invocation", "php.execution", conf, w),
                "java_deserialization" => {
                    ("java.serialization_gadget", "java.deserialization", conf, w)
                }
                "java_injection" => ("java.runtime_class_or_call", "java.execution", conf, w),
                "template_injection" => ("ssti.template_expression", "ssti.template", conf, w),
                "generic_injection" => (
                    "generic.nodejs_injection",
                    "runtime.generic_injection",
                    conf,
                    w,
                ),
                _ => (
                    "http.headers.content_type_anomaly",
                    "http.protocol.headers",
                    conf,
                    w,
                ),
            }
        }
    }
}
