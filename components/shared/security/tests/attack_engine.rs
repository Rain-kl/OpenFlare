#![cfg(feature = "engine-zentinel")]

use flate2::{
    write::{DeflateEncoder, GzEncoder, ZlibEncoder},
    Compression,
};
use http::{
    header::{CONTENT_ENCODING, CONTENT_TYPE, COOKIE, ORIGIN},
    HeaderMap, HeaderValue, Version,
};
use openflare_security::attack::{
    attack_rule_catalog,
    topology_crs::{
        build_topology_manifest, crs_default_protected_patterns, rule_spec_from_metadata,
        DEFAULT_RAW_BLOCK_BOUNDARY,
    },
    AttackEnginePool, AttackRuleCatalog, LegacyAttackConfig, Level, RuleOverride, CATEGORIES,
};
use openflare_security::engine::zentinel::ZentinelEngine;
use openflare_security::engine::DetectionEngine;
use openflare_security::normalize::{prepare_body, MAX_DECOMPRESSED_BODY_BYTES};
use openflare_security::request::{InspectionPhase, SecurityRequest};
use openflare_security::scoring::{
    CompiledTopology, ProtectionCompiler, RuleAction, ScefAggregator,
};
use std::collections::{BTreeMap, HashMap};
use std::io::Write;
use zentinel_modsec::parser::XmlArgsMode;
use zentinel_modsec::variables::{Collection, RequestData};

struct TestRequest {
    method: String,
    host: String,
    authority: String,
    path: String,
    query: String,
    remote_addr: String,
    body: Vec<u8>,
    body_truncated_by_proxy: bool,
    trusted_https: bool,
    ignored_cookies: Vec<&'static str>,
}

impl Default for TestRequest {
    fn default() -> Self {
        Self {
            method: "GET".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            path: "/".into(),
            query: String::new(),
            remote_addr: "192.0.2.1".into(),
            body: Vec::new(),
            body_truncated_by_proxy: false,
            trusted_https: false,
            ignored_cookies: vec!["__openflare_pow", "__Host-openflare_site_auth"],
        }
    }
}

impl TestRequest {
    fn as_security_request<'a>(
        &'a self,
        headers: &'a HeaderMap,
        version: Version,
        https: bool,
    ) -> SecurityRequest<'a> {
        SecurityRequest {
            method: &self.method,
            host: &self.host,
            authority: &self.authority,
            path: &self.path,
            query: &self.query,
            remote_addr: &self.remote_addr,
            headers,
            version,
            https,
            trusted_https: self.trusted_https,
            body: (!self.body.is_empty()).then_some(self.body.as_slice()),
            body_truncated_by_proxy: self.body_truncated_by_proxy,
            ignored_cookie_names: &self.ignored_cookies,
        }
    }
}

fn inspect(
    detector: &openflare_security::attack::AttackDetector,
    req: &TestRequest,
    headers: &HeaderMap,
    version: Version,
    https: bool,
) -> openflare_security::attack::AttackInspectionResult {
    let sec_req = req.as_security_request(headers, version, https);
    detector
        .inspect(&sec_req, InspectionPhase::FullRequest)
        .unwrap()
}

fn inspect_headers(
    detector: &openflare_security::attack::AttackDetector,
    req: &TestRequest,
    headers: &HeaderMap,
    version: Version,
    https: bool,
) -> openflare_security::attack::AttackInspectionResult {
    let sec_req = req.as_security_request(headers, version, https);
    detector
        .inspect(&sec_req, InspectionPhase::HeadersOnly)
        .unwrap()
}

#[test]
fn full_256_rule_crs_topology_and_protected_patterns_verify_cleanly() {
    let engine = ZentinelEngine::new();
    let raw_catalog = engine.catalog().unwrap().unwrap();
    assert_eq!(raw_catalog.rules.len(), 256);

    let rule_specs: Vec<_> = raw_catalog
        .rules
        .iter()
        .map(|meta| rule_spec_from_metadata(meta, RuleAction::Score))
        .collect();
    let topo = CompiledTopology::compile(build_topology_manifest(rule_specs)).unwrap();
    let patterns = crs_default_protected_patterns();

    let report = ProtectionCompiler::compile_and_verify(
        &topo,
        &patterns,
        Some(DEFAULT_RAW_BLOCK_BOUNDARY),
        Some(DEFAULT_RAW_BLOCK_BOUNDARY),
    )
    .unwrap();

    assert_eq!(report.standalone_contributions.len(), 256);
    assert!(report.b_protect.unwrap() >= DEFAULT_RAW_BLOCK_BOUNDARY);
    for item in &report.standalone_contributions {
        let mut agg = ScefAggregator::new(&topo, 1);
        assert!(item.effective_standalone_units <= item.raw_weight);
        agg.record_finding(&openflare_security::engine::RawFinding {
            engine_id: "zentinel-modsec".into(),
            rule_id: item.rule_id,
            logical_field: None,
            view_id: None,
            position: None,
            summary: None,
            phase: InspectionPhase::FullRequest,
        })
        .unwrap();
        assert_eq!(item.effective_standalone_units, agg.raw_units().unwrap());
    }

    let catalog = attack_rule_catalog().unwrap();
    assert_eq!(catalog.crs_version, "4.30.0");
    assert_eq!(catalog.scoring_model, "scef_v2_1");
    assert_eq!(catalog.default_block_boundary, 70);
    assert_eq!(catalog.rules.len(), 256);
}

#[test]
fn compiles_every_category_and_accepts_ordinary_requests() {
    let mut pool = AttackEnginePool::with_default_zentinel();
    let essential = pool
        .compile(
            None,
            CATEGORIES
                .into_iter()
                .map(|category| (category.into(), Level::Essential))
                .collect(),
            Default::default(),
        )
        .unwrap();
    let strict = pool
        .compile(
            None,
            CATEGORIES
                .into_iter()
                .map(|category| (category.into(), Level::Strict))
                .collect(),
            Default::default(),
        )
        .unwrap();
    assert!(essential.active() && essential.can_block());
    assert!(strict.active() && strict.can_block());

    let mut headers = HeaderMap::new();
    headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
    let request = TestRequest {
        method: "POST".into(),
        path: "/v1/notes".into(),
        query: "page=2&order=recent".into(),
        body: br#"{"title":"Quarterly plan","items":["design","review"]}"#.to_vec(),
        ..TestRequest::default()
    };
    let result = inspect(&strict, &request, &headers, Version::HTTP_2, true);
    assert!(result.matches.is_empty());
    assert!(!result.blocked);
    assert_eq!(result.raw_units, 0);
    assert_eq!(result.display_score, Some(0.0));
}

#[test]
fn applies_levels_to_parsed_json_fields() {
    let mut headers = HeaderMap::new();
    headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
    let request = TestRequest {
        method: "POST".into(),
        path: "/preview".into(),
        body: br#"{"template":"{% sample %}"}"#.to_vec(),
        ..TestRequest::default()
    };
    let mut pool = AttackEnginePool::with_default_zentinel();
    for (level, expected, blocked) in [
        (Level::Off, None, false),
        (Level::Essential, None, false),
        (Level::Balanced, None, false),
        (Level::Observe, Some("observe"), false),
        (Level::Strict, Some("strict"), true),
    ] {
        let detector = pool
            .compile(
                None,
                HashMap::from([("template_injection".into(), level)]),
                Default::default(),
            )
            .unwrap();
        let result = inspect(&detector, &request, &headers, Version::HTTP_11, true);
        assert_eq!(result.blocked, blocked);
        assert_eq!(
            result.matches.first().map(|matched| (
                matched.id,
                matched.message.as_str(),
                matched.level.as_str()
            )),
            expected.map(|name| (934180, "SSTI Attack", name))
        );
    }
    for (level, action, expected, blocked) in [
        (Level::Strict, RuleOverride::Off, None, false),
        (Level::Strict, RuleOverride::Observe, Some("observe"), false),
        (Level::Off, RuleOverride::Enabled, Some("enabled"), true),
    ] {
        let detector = pool
            .compile(
                None,
                HashMap::from([("template_injection".into(), level)]),
                BTreeMap::from([(934180, action)]),
            )
            .unwrap();
        let result = inspect(&detector, &request, &headers, Version::HTTP_11, true);
        assert_eq!(result.blocked, blocked);
        assert_eq!(
            result
                .matches
                .first()
                .map(|rule| (rule.id, rule.level.as_str())),
            expected.map(|level| (934180, level))
        );
    }
    assert!(pool
        .compile(
            None,
            HashMap::new(),
            BTreeMap::from([(1, RuleOverride::Enabled)])
        )
        .is_err());
}

#[test]
fn reports_complete_crs_chains_and_prioritizes_blocking_matches() {
    let detector = AttackEnginePool::with_default_zentinel()
        .compile(
            None,
            HashMap::from([
                ("php_injection".into(), Level::Observe),
                ("template_injection".into(), Level::Strict),
            ]),
            Default::default(),
        )
        .unwrap();
    let mut headers = HeaderMap::new();
    headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
    let mut request = TestRequest {
        method: "POST".into(),
        path: "/preview".into(),
        body: br#"{"reference":"array_push"}"#.to_vec(),
        ..TestRequest::default()
    };
    let result = inspect(&detector, &request, &headers, Version::HTTP_11, true);
    assert!(!result.matches.iter().any(|rule| rule.id == 933150));

    request.body = br#"{"reference":"array_push()","template":"{% sample %}"}"#.to_vec();
    let result = inspect(&detector, &request, &headers, Version::HTTP_11, true);
    assert!(result.blocked);
    assert!(result.raw_units >= 70);
    assert!(result.display_score.unwrap() >= 70.0);
    assert_eq!(
        result
            .matches
            .first()
            .map(|rule| (rule.id, rule.level.as_str())),
        Some((934180, "strict"))
    );
    assert!(result.matches.iter().any(|rule| rule.id == 933150
        && rule.level == "observe"
        && rule.message == "PHP Injection Attack: High-Risk PHP Function Name Found"));
}

#[test]
fn lighter_profiles_block_real_attacks_and_avoid_keyword_false_positives() {
    let mut pool = AttackEnginePool::with_default_zentinel();
    let mut headers = HeaderMap::new();
    headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
    let compile = |pool: &mut AttackEnginePool, level| {
        pool.compile(
            None,
            CATEGORIES
                .into_iter()
                .map(|category| (category.into(), level))
                .collect(),
            Default::default(),
        )
        .unwrap()
    };
    let essential = compile(&mut pool, Level::Essential);
    let balanced = compile(&mut pool, Level::Balanced);
    let strict = compile(&mut pool, Level::Strict);
    let observe = compile(&mut pool, Level::Observe);

    for body in [
        br#"{"message":"Where is the order from and what is in the package?"}"#.as_slice(),
        br#"{"note":"We should act as admin from home before the HTTP/2 rollout"}"#.as_slice(),
        br#"{"ui":"<img src=logo.png>","cmd":"Get-Date","path":"/bin/assets/app.js"}"#.as_slice(),
    ] {
        let clean = TestRequest {
            method: "POST".into(),
            path: "/v1/notes".into(),
            body: body.to_vec(),
            ..TestRequest::default()
        };
        for detector in [&essential, &balanced] {
            let res = inspect(detector, &clean, &headers, Version::HTTP_2, true);
            assert!(res.matches.is_empty(), "FP for {body:?}: {:?}", res.matches);
        }
    }

    for (query, expected_cat) in [
        ("id=' OR '1'='1", "sql_injection"),
        ("q=1' UNION SELECT 1,2,3--", "sql_injection"),
        ("x=<script>alert(1)</script>", "xss"),
        ("cmd=;whoami", "command_injection"),
        ("sh=$(id)", "command_injection"),
        ("file=..\\..\\etc\\passwd", "path_traversal"),
        ("t={{''.__class__}}", "template_injection"),
        ("u=http://169.254.169.254/latest/meta-data/", "ssrf"),
        ("p=__proto__", "generic_injection"),
    ] {
        let req = TestRequest {
            method: "GET".into(),
            path: "/search".into(),
            query: query.into(),
            ..TestRequest::default()
        };
        let res = inspect(&essential, &req, &HeaderMap::new(), Version::HTTP_2, true);
        assert!(
            res.blocked && res.matches.iter().any(|rule| rule.category == expected_cat),
            "essential failed {expected_cat} ({query}): {res:?}"
        );
    }

    let strict_only_req = TestRequest {
        method: "POST".into(),
        path: "/v1/notes".into(),
        body: br#"{"note":"act as admin from home"}"#.to_vec(),
        ..TestRequest::default()
    };
    let strict_res = inspect(&strict, &strict_only_req, &headers, Version::HTTP_2, true);
    assert!(strict_res.blocked && strict_res.matches.iter().any(|rule| rule.id == 942360));
    let obs_res = inspect(&observe, &strict_only_req, &headers, Version::HTTP_2, true);
    assert!(!obs_res.blocked && obs_res.raw_units == 0);
    assert!(obs_res
        .matches
        .iter()
        .any(|rule| rule.id == 942360 && rule.level == "observe"));
}

#[test]
fn scef_scoring_correlates_signals_dedups_same_group_and_isolates_observe_rules() {
    let mut pool = AttackEnginePool::with_default_zentinel();
    let detector = pool
        .compile(
            None,
            HashMap::from([
                ("malformed_http".into(), Level::Balanced),
                ("sql_injection".into(), Level::Observe),
            ]),
            Default::default(),
        )
        .unwrap();
    let request = TestRequest {
        method: "GET".into(),
        path: "/fixture".into(),
        query: "id=1'%20OR%20'1'%3D'1".into(),
        ..TestRequest::default()
    };

    let mut headers = HeaderMap::new();
    headers.insert("range", HeaderValue::from_static("bytes=0-9"));
    let obs_only = inspect(&detector, &request, &headers, Version::HTTP_2, true);
    assert!(!obs_only.blocked);
    assert_eq!(obs_only.raw_units, 0);
    assert!(obs_only.matches.iter().any(|rule| rule.level == "observe"));

    // Single WARNING (920190, 40 units < 70) remains observed despite Observe SQLi hit.
    headers.insert("range", HeaderValue::from_static("bytes=9-0"));
    let single_warning = inspect(&detector, &request, &headers, Version::HTTP_2, true);
    assert!(!single_warning.blocked);
    assert_eq!(single_warning.raw_units, 40);
    assert_eq!(single_warning.matches.first().map(|r| r.id), Some(920190));

    // Correlating two WARNING rules in http.protocol.range (920190 + 920660 = 40 + 35 = 75 >= 70) blocks!
    headers.insert("request-range", HeaderValue::from_static("bytes=0-1"));
    let correlated = inspect(&detector, &request, &headers, Version::HTTP_2, true);
    assert!(correlated.blocked);
    assert_eq!(correlated.raw_units, 75);
    assert!(correlated.matches.iter().any(|r| r.id == 920190));
    assert!(correlated.matches.iter().any(|r| r.id == 920660));
}

#[test]
fn single_warning_rule_does_not_self_accumulate_across_parameters() {
    let mut pool = AttackEnginePool::with_default_zentinel();
    let strict = pool
        .compile(
            None,
            CATEGORIES
                .into_iter()
                .map(|category| (category.into(), Level::Strict))
                .collect(),
            Default::default(),
        )
        .unwrap();

    // 942432 matching multiple args deduplicates via L1 MAX to 35 units (< 70).
    let multi_param_req = TestRequest {
        method: "GET".into(),
        path: "/search".into(),
        query: "start=10:20:30&end=11:30:40".into(),
        ..TestRequest::default()
    };
    let empty = HeaderMap::new();
    let single_warning = inspect(&strict, &multi_param_req, &empty, Version::HTTP_2, true);
    assert!(!single_warning.blocked);
    assert_eq!(single_warning.raw_units, 35);
    assert_eq!(
        single_warning
            .matches
            .iter()
            .map(|rule| rule.id)
            .collect::<Vec<_>>(),
        vec![942432]
    );

    // Independent cross-family correlation: 942432 (35) + 920190 (40) = 75 >= 70 -> block.
    let mut range_headers = HeaderMap::new();
    range_headers.insert("range", HeaderValue::from_static("bytes=9-0"));
    let correlated = inspect(
        &strict,
        &multi_param_req,
        &range_headers,
        Version::HTTP_2,
        true,
    );
    assert!(correlated.blocked);
    assert_eq!(correlated.raw_units, 75);
}

#[test]
fn retired_categories_and_legacy_config_remain_compatible() {
    let mut pool = AttackEnginePool::with_default_zentinel();
    let detector = pool
        .compile(
            None,
            HashMap::from([
                ("xxe".into(), Level::Essential),
                ("asp_injection".into(), Level::Strict),
                ("csrf".into(), Level::Balanced),
                ("sql_injection".into(), Level::Essential),
            ]),
            BTreeMap::from([
                (11071, RuleOverride::Enabled),
                (11131, RuleOverride::Enabled),
                (11151, RuleOverride::Observe),
            ]),
        )
        .unwrap();
    assert!(detector.active());
    assert!(detector.can_block());

    let legacy: LegacyAttackConfig =
        serde_json::from_str(r#"{"xxe":true,"sql_injection":true}"#).unwrap();
    assert_eq!(
        legacy.levels(),
        HashMap::from([
            ("xxe".into(), Level::Balanced),
            ("sql_injection".into(), Level::Balanced),
        ])
    );

    assert!(pool
        .compile(
            None,
            HashMap::from([("not_a_real_category".into(), Level::Essential)]),
            Default::default(),
        )
        .is_err());
}

#[test]
fn inspect_decompresses_bounded_compressed_bodies_and_marks_partial_when_truncated() {
    let detector = AttackEnginePool::with_default_zentinel()
        .compile(
            None,
            HashMap::from([("template_injection".into(), Level::Strict)]),
            Default::default(),
        )
        .unwrap();
    let payload = br#"{"template":"{% sample %}"}"#;

    let gz = |bytes: &[u8]| {
        let mut enc = GzEncoder::new(Vec::new(), Compression::default());
        enc.write_all(bytes).unwrap();
        enc.finish().unwrap()
    };
    let zlib = |bytes: &[u8]| {
        let mut enc = ZlibEncoder::new(Vec::new(), Compression::default());
        enc.write_all(bytes).unwrap();
        enc.finish().unwrap()
    };
    let raw_deflate = |bytes: &[u8]| {
        let mut enc = DeflateEncoder::new(Vec::new(), Compression::default());
        enc.write_all(bytes).unwrap();
        enc.finish().unwrap()
    };
    let zst = |bytes: &[u8]| zstd::stream::encode_all(bytes, 3).unwrap();
    let br = |bytes: &[u8]| {
        let mut out = Vec::new();
        {
            let mut enc = brotli::CompressorWriter::new(&mut out, 4096, 4, 22);
            enc.write_all(bytes).unwrap();
        }
        out
    };

    let mut multi_gz = gz(br#"{"ok":true,"#);
    multi_gz.extend_from_slice(&gz(br#""template":"{% sample %}"}"#));
    let stacked = zlib(&gz(payload));
    let br_gzip = br(&gz(payload));

    for (encoding, body) in [
        ("gzip", gz(payload)),
        ("x-gzip", gz(payload)),
        ("gzip", multi_gz),
        ("deflate", zlib(payload)),
        ("deflate", raw_deflate(payload)),
        ("zstd", zst(payload)),
        ("br", br(payload)),
        ("gzip, br", br_gzip),
        ("gzip, deflate", stacked),
        ("gzip", payload.to_vec()),
    ] {
        let mut headers = HeaderMap::new();
        headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
        headers.insert(CONTENT_ENCODING, HeaderValue::from_str(encoding).unwrap());
        let req = TestRequest {
            method: "POST".into(),
            path: "/preview".into(),
            body,
            ..TestRequest::default()
        };
        let res = inspect(&detector, &req, &headers, Version::HTTP_2, true);
        assert!(
            res.matches.iter().any(|rule| rule.id == 934180),
            "expected 934180 for {encoding}"
        );
    }

    // Gzip bomb expanding > 64 KiB marks inspection partial & omits complete display score.
    let mut bomb = br#"{"message":""#.to_vec();
    bomb.extend(std::iter::repeat_n(b'a', 1024 * 1024));
    bomb.extend_from_slice(br#""}"#);
    let mut headers = HeaderMap::new();
    headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
    headers.insert(CONTENT_ENCODING, HeaderValue::from_static("gzip"));
    let bomb_req = TestRequest {
        method: "POST".into(),
        path: "/preview".into(),
        body: gz(&bomb),
        ..TestRequest::default()
    };
    let bomb_res = inspect(&detector, &bomb_req, &headers, Version::HTTP_2, true);
    assert!(!bomb_res.blocked);
    assert_eq!(bomb_res.audit.inspection_status, "partial");
    assert!(!bomb_res.audit.score_complete);
    assert!(bomb_res.display_score.is_none());

    // Exact 64 KiB clean body is NOT truncated and stays complete.
    let mut exact = br#"{"msg":""#.to_vec();
    exact.extend(std::iter::repeat_n(
        b'b',
        MAX_DECOMPRESSED_BODY_BYTES - exact.len() - 2,
    ));
    exact.extend_from_slice(br#""}"#);
    assert_eq!(exact.len(), MAX_DECOMPRESSED_BODY_BYTES);
    let exact_req = TestRequest {
        method: "POST".into(),
        path: "/preview".into(),
        body: gz(&exact),
        ..TestRequest::default()
    };
    let exact_res = inspect(&detector, &exact_req, &headers, Version::HTTP_2, true);
    assert!(!exact_res.blocked);
    assert_eq!(exact_res.audit.inspection_status, "complete");
    assert!(exact_res.audit.score_complete);
}

#[test]
fn xxe_and_csrf_rules_and_binary_or_truncated_bodies_behave_cleanly() {
    let mut pool = AttackEnginePool::with_default_zentinel();
    let strict = pool
        .compile(
            None,
            CATEGORIES
                .into_iter()
                .map(|category| (category.into(), Level::Strict))
                .collect(),
            Default::default(),
        )
        .unwrap();

    // Binary body skips body inspection with Unsupported status while query attacks still block
    let mut bin_headers = HeaderMap::new();
    bin_headers.insert(
        CONTENT_TYPE,
        HeaderValue::from_static("application/octet-stream"),
    );
    let clean_bin = TestRequest {
        method: "POST".into(),
        path: "/upload".into(),
        body: b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\xff\xfe\xfd&k=v\x00tail".to_vec(),
        ..TestRequest::default()
    };
    let bin_res = inspect(&strict, &clean_bin, &bin_headers, Version::HTTP_2, true);
    assert!(!bin_res.blocked);
    assert_eq!(bin_res.audit.inspection_status, "unsupported");
    assert!(!bin_res.audit.score_complete);

    let bad_query_bin = TestRequest {
        query: "q=1'%20UNION%20SELECT%201,2--".into(),
        ..clean_bin
    };
    assert!(inspect(&strict, &bad_query_bin, &bin_headers, Version::HTTP_2, true).blocked);

    // Header-only precheck catches GET with body Content-Length
    let mut get_body_headers = HeaderMap::new();
    get_body_headers.insert(http::header::CONTENT_LENGTH, HeaderValue::from_static("12"));
    let get_res = inspect_headers(
        &strict,
        &TestRequest {
            method: "GET".into(),
            ..TestRequest::default()
        },
        &get_body_headers,
        Version::HTTP_11,
        true,
    );
    assert!(get_res.blocked && get_res.matches.iter().any(|r| r.id == 920170));

    // CSRF honors internal ignored cookies & trusted_https
    let base_post = TestRequest {
        method: "POST".into(),
        host: "app.example.test".into(),
        authority: "app.example.test".into(),
        path: "/api/submit".into(),
        ..TestRequest::default()
    };
    let mut internal_only = HeaderMap::new();
    internal_only.insert(
        COOKIE,
        HeaderValue::from_static("__openflare_pow=tok; __Host-openflare_site_auth=sig"),
    );
    assert!(!inspect(&strict, &base_post, &internal_only, Version::HTTP_2, true).blocked);

    let mut proxied_https = HeaderMap::new();
    proxied_https.insert(COOKIE, HeaderValue::from_static("sid=user123"));
    proxied_https.insert(ORIGIN, HeaderValue::from_static("https://app.example.test"));
    assert!(
        !inspect(
            &strict,
            &TestRequest {
                trusted_https: true,
                ..base_post
            },
            &proxied_https,
            Version::HTTP_11,
            false
        )
        .blocked
    );
}

#[test]
fn generated_attack_rule_catalog_matches_security_crate() {
    let expected: AttackRuleCatalog = serde_json::from_str(include_str!(
        "../../../../frontend/lib/openflare/attack-rule-catalog.generated.json"
    ))
    .unwrap();
    assert_eq!(attack_rule_catalog().unwrap(), expected);
}

#[test]
fn weak_signal_budget_caps_range_noise_below_blocking_boundary() {
    let mut pool = AttackEnginePool::with_default_zentinel();
    let strict = pool
        .compile(
            None,
            HashMap::from([("malformed_http".into(), Level::Strict)]),
            Default::default(),
        )
        .unwrap();

    let mut headers = HeaderMap::new();
    headers.insert(
        "range",
        HeaderValue::from_static("bytes=0-0,1-1,2-2,3-3,4-4,5-5,6-6,7-7"),
    );
    let req = TestRequest {
        method: "GET".into(),
        path: "/report.pdf".into(),
        ..TestRequest::default()
    };
    let res = inspect(&strict, &req, &headers, Version::HTTP_11, true);
    assert!(!res.blocked);
    assert_eq!(res.audit.inspection_status, "complete");
    assert!(res.audit.score_complete);
    assert!(
        res.raw_units > 0 && res.raw_units <= 20,
        "weak-signal Range noise must be capped at B_w <= 20, got {}",
        res.raw_units
    );
    assert!(res
        .audit
        .family_contributions
        .iter()
        .all(|c| c.family_id != "bg.protocol.range_noise" || c.units <= 20));
}

#[test]
fn proxy_truncated_body_marks_partial_and_omits_display_score_while_blocking_prefix_attack() {
    let mut pool = AttackEnginePool::with_default_zentinel();
    let detector = pool
        .compile(
            None,
            HashMap::from([("template_injection".into(), Level::Strict)]),
            Default::default(),
        )
        .unwrap();

    let mut headers = HeaderMap::new();
    headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));

    let clean_truncated = TestRequest {
        method: "POST".into(),
        path: "/v1/submit".into(),
        body: br#"{"note":"ordinary payload"}"#.to_vec(),
        body_truncated_by_proxy: true,
        ..TestRequest::default()
    };
    let clean_res = inspect(&detector, &clean_truncated, &headers, Version::HTTP_2, true);
    assert!(!clean_res.blocked);
    assert_eq!(clean_res.audit.inspection_status, "partial");
    assert_eq!(
        clean_res.audit.inspection_failure_reason.as_deref(),
        Some("body_truncated")
    );
    assert!(!clean_res.audit.score_complete);
    assert!(clean_res.display_score.is_none());

    let attack_truncated = TestRequest {
        method: "POST".into(),
        path: "/v1/submit".into(),
        body: br#"{"template":"{% sample %}"}"#.to_vec(),
        body_truncated_by_proxy: true,
        ..TestRequest::default()
    };
    let attack_res = inspect(
        &detector,
        &attack_truncated,
        &headers,
        Version::HTTP_2,
        true,
    );
    assert!(attack_res.blocked);
    assert!(attack_res.raw_units >= 70);
    assert_eq!(attack_res.audit.inspection_status, "partial");
    assert_eq!(
        attack_res.audit.inspection_failure_reason.as_deref(),
        Some("body_truncated")
    );
    assert!(!attack_res.audit.score_complete);
    assert!(attack_res.display_score.is_none());

    // Exact 64 KiB untruncated text/plain body must stay Complete and not trim trailing tokens.
    let mut text_headers = HeaderMap::new();
    text_headers.insert(CONTENT_TYPE, HeaderValue::from_static("text/plain"));
    let exact_text = TestRequest {
        method: "POST".into(),
        path: "/v1/notes".into(),
        body: vec![b'a'; MAX_DECOMPRESSED_BODY_BYTES],
        body_truncated_by_proxy: false,
        ..TestRequest::default()
    };
    let exact_text_res = inspect(&detector, &exact_text, &text_headers, Version::HTTP_2, true);
    assert!(!exact_text_res.blocked);
    assert_eq!(exact_text_res.audit.inspection_status, "complete");
    assert!(exact_text_res.audit.score_complete);
    assert_eq!(exact_text_res.display_score, Some(0.0));
}

#[test]
fn non_truncated_malformed_xml_and_json_are_not_repaired_and_oversized_uncompressed_clamps() {
    use openflare_security::engine::InspectionBudget;
    use openflare_security::InspectionCapability;

    // 1. Non-truncated malformed XML carrying trailing attack payload must NOT be truncated/repaired.
    let mut xml_headers = HeaderMap::new();
    xml_headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/xml"));
    let malformed_xml = b"<root attr=\"ok\" <script>alert(1)</script>";
    let prep = prepare_body(&xml_headers, Some(malformed_xml), 64 * 1024, false);
    assert!(!prep.repaired_truncated);
    assert!(!prep.decompressed_truncated);
    assert_eq!(prep.payload.as_deref(), Some(malformed_xml.as_slice()));
    assert!(
        prep.payload
            .as_deref()
            .unwrap()
            .windows(b"<script>".len())
            .any(|w| w == b"<script>"),
        "trailing tag must remain intact for full-body inspection"
    );

    // Same XML with proxy_truncated=true triggers prefix repair for bounded parsing.
    let xml_trunc = b"<root><item>x</item><tail attr=\"open";
    let prep_trunc = prepare_body(&xml_headers, Some(xml_trunc), 64 * 1024, true);
    assert!(prep_trunc.repaired_truncated);

    // 2. Non-truncated malformed JSON must not be mutated or marked repaired_truncated.
    let mut json_headers = HeaderMap::new();
    json_headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
    let malformed_json = br#"{"a":"ok","tail":"#;
    let json_prep = prepare_body(&json_headers, Some(malformed_json), 64 * 1024, false);
    assert!(!json_prep.repaired_truncated);
    assert_eq!(json_prep.payload.as_deref(), Some(malformed_json.as_slice()));

    let mut pool = AttackEnginePool::with_default_zentinel();
    let detector = pool
        .compile(
            None,
            HashMap::from([("xss".into(), Level::Strict)]),
            Default::default(),
        )
        .unwrap();
    let xml_query_attack = TestRequest {
        method: "POST".into(),
        path: "/xml".into(),
        query: "q=%3Cscript%3Ealert(1)%3C/script%3E".into(),
        body: malformed_xml.to_vec(),
        body_truncated_by_proxy: false,
        ..TestRequest::default()
    };
    let res = inspect(&detector, &xml_query_attack, &xml_headers, Version::HTTP_2, true);
    assert!(res.blocked);
    assert_eq!(res.audit.inspection_status, "complete");

    // 3. Uncompressed payload exceeding InspectionBudget limit is clamped and marked Partial.
    let oversized_clean = TestRequest {
        method: "POST".into(),
        path: "/large".into(),
        body: vec![b'a'; 1024],
        body_truncated_by_proxy: false,
        ..TestRequest::default()
    };
    let mut plain_headers = HeaderMap::new();
    plain_headers.insert(CONTENT_TYPE, HeaderValue::from_static("text/plain"));
    let tight_budget = InspectionBudget {
        max_body_bytes: 128,
        max_decompressed_bytes: 128,
        max_instances_per_group: 16,
        max_findings: 256,
    };
    let clamped = detector
        .inspect_with_capability(
            &oversized_clean.as_security_request(&plain_headers, Version::HTTP_2, true),
            InspectionPhase::FullRequest,
            InspectionCapability::BufferedFull,
            &tight_budget,
        )
        .unwrap();
    assert_eq!(clamped.audit.inspection_status, "partial");
    assert_eq!(
        clamped.audit.inspection_failure_reason.as_deref(),
        Some("decompression_truncated")
    );
}

#[test]
fn structured_prefix_preserves_complete_json_fields_without_rewriting_input() {
    let mut headers = HeaderMap::new();
    headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
    let document = br#"{"name":"tea","count":2,"unit":"box"}"#;
    let next_key = document.windows(4).position(|s| s == b"unit").unwrap();
    for end in [document.len(), next_key - 1, next_key + 2] {
        let prep = prepare_body(&headers, Some(document), end, false);
        assert!(!prep.repaired_truncated);
        assert_eq!(prep.payload.as_deref(), Some(&document[..end]));
        let mut data = RequestData::new();
        data.body = prep.payload.unwrap().into_owned();
        assert_eq!(data.parse_json_body().is_ok(), end == document.len());
        assert_eq!(data.args_post.get("json.name"), Some(vec!["tea"]));
        assert_eq!(data.args_post.get("json.count"), Some(vec!["2"]));
        assert_eq!(data.body_error.is_some(), end < document.len());
    }
}

#[test]
fn structured_prefix_keeps_only_the_read_portion_of_json_string_values() {
    let mut headers = HeaderMap::new();
    headers.insert(
        CONTENT_TYPE,
        HeaderValue::from_static("application/problem+json"),
    );
    let document = r#"{"tags":["tea","日\"a\u0062茶x"]}"#.as_bytes();
    let end = document.iter().position(|&b| b == b'x').unwrap();
    let escape = document.windows(2).position(|s| s == br"\u").unwrap();
    for (cut, expected) in [
        (end, "日\"ab茶"),
        (end - 1, "日\"ab"),
        (escape + 5, "日\"a"),
        (escape + 1, "日\"a"),
        (escape, "日\"a"),
    ] {
        let prep = prepare_body(&headers, Some(&document[..cut]), usize::MAX, true);
        assert!(prep.repaired_truncated, "cut {cut}");
        let mut data = RequestData::new();
        data.body = prep.payload.unwrap().into_owned();
        assert!(data.parse_json_body().is_err()); // The enclosing object and array are still incomplete.
        assert_eq!(data.args_post.get("json.tags.0"), Some(vec!["tea"]));
        assert_eq!(
            data.args_post.get("json.tags.1"),
            Some(vec![expected]),
            "cut {cut}"
        );
    }
}

#[test]
fn structured_prefix_keeps_open_xml_element_text_on_a_known_cut_only() {
    let mut headers = HeaderMap::new();
    headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/xml"));
    let document = br#"<order sku="A17">tea</order>"#;
    let prefix = &document[..document.len() - b"</order>".len()];
    for known_cut in [false, true] {
        let prep = prepare_body(&headers, Some(prefix), usize::MAX, known_cut);
        assert_eq!(prep.repaired_truncated, known_cut);
        let mut data = RequestData::new();
        data.body = prep.payload.unwrap().into_owned();
        assert_eq!(data.parse_xml_body(XmlArgsMode::Off).is_ok(), known_cut);
        assert_eq!(data.xml.get("xml.order.@sku"), Some(vec!["A17"]));
        assert_eq!(
            data.xml.get("xml.order"),
            known_cut.then(|| vec!["tea"])
        );
        assert_eq!(data.args_post.get("xml.order.@sku"), None);
        assert_eq!(data.args_post.get("xml.order"), None);
    }
}

#[test]
fn per_group_block_threshold_overrides_boundary_and_anchors_display_score() {
    let mut pool = AttackEnginePool::with_default_zentinel();
    let levels = HashMap::from([
        ("xxe".to_owned(), Level::Balanced),
        ("template_injection".to_owned(), Level::Balanced),
        ("command_injection".to_owned(), Level::Balanced),
    ]);

    assert!(matches!(
        pool.compile_with_threshold(Some((1, "zero".into())), levels.clone(), Default::default(), 0),
        Err(openflare_security::SecurityError::ZeroBlockBoundary)
    ));

    let relaxed = pool
        .compile_with_threshold(Some((2, "relaxed".into())), levels.clone(), Default::default(), 100)
        .unwrap();
    let default_group = pool
        .compile(Some((3, "default".into())), levels, Default::default())
        .unwrap();

    let mut headers = HeaderMap::new();
    headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/xml"));
    let xxe_req = TestRequest {
        method: "POST".into(),
        path: "/xml".into(),
        body: br#"<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg/>"#.to_vec(),
        ..TestRequest::default()
    };

    let default_res = inspect(&default_group, &xxe_req, &headers, Version::HTTP_2, true);
    assert!(default_res.blocked);
    assert_eq!(default_res.raw_block_boundary, 70);
    assert!(default_res.display_score.is_some_and(|s| s >= 70.0));

    let relaxed_single = inspect(&relaxed, &xxe_req, &headers, Version::HTTP_2, true);
    assert!(!relaxed_single.blocked);
    assert_eq!(relaxed_single.raw_units, 80);
    assert_eq!(relaxed_single.raw_block_boundary, 100);
    assert!(relaxed_single.display_score.is_some_and(|s| s < 70.0));
    assert_eq!(relaxed_single.audit.scale_id, "anchor-70-b100-crs430-v1");

    // Adding an independent command-injection signal exceeds threshold 100 and anchors display_score >= 70.
    let multi_req = TestRequest {
        method: "POST".into(),
        path: "/xml".into(),
        query: "cmd=echo%20pwned%7Csh".into(),
        body: br#"<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg/>"#.to_vec(),
        ..TestRequest::default()
    };
    let relaxed_multi = inspect(&relaxed, &multi_req, &headers, Version::HTTP_2, true);
    assert!(relaxed_multi.blocked);
    assert!(relaxed_multi.raw_units >= 100);
    assert_eq!(relaxed_multi.raw_block_boundary, 100);
    assert!(relaxed_multi.display_score.is_some_and(|s| s >= 70.0));
}
