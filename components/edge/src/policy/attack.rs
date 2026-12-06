mod crs;

use super::RequestContext;
use anyhow::{ensure, Result};
use serde::{Deserialize, Serialize};
use std::{
    borrow::Cow,
    collections::{BTreeMap, HashMap},
    io::Read,
    sync::Arc,
};
use zentinel_modsec::{variables::MutableCollection, CompiledRuleset, ModSecurity};

const MAX_DECOMPRESSED_BODY_BYTES: usize = 64 * 1024;
const MAX_CONTENT_ENCODINGS: usize = 2;

const CATEGORIES: [&str; 17] = [
    "sql_injection",
    "xss",
    "malicious_upload",
    "path_traversal",
    "file_inclusion",
    "command_injection",
    "ssrf",
    "xxe",
    "crlf_injection",
    "java_injection",
    "java_deserialization",
    "php_injection",
    "php_deserialization",
    "asp_injection",
    "template_injection",
    "csrf",
    "malformed_http",
];

#[derive(Debug, Clone, Copy, Default, Deserialize, Eq, Hash, PartialEq)]
#[serde(rename_all = "snake_case")]
pub enum Level {
    #[default]
    Off,
    Observe,
    Essential,
    Balanced,
    Strict,
}

type Levels = [Level; CATEGORIES.len()];

#[derive(Clone, Copy, Deserialize, Eq, Hash, PartialEq)]
#[serde(rename_all = "snake_case")]
pub enum RuleOverride {
    Off,
    Enabled,
    Observe,
}

type RuleOverrides = BTreeMap<u32, RuleOverride>;
type EngineKey = (Levels, RuleOverrides);

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub struct AttackGroup {
    pub id: u64,
    pub name: String,
    pub levels: HashMap<String, Level>,
    #[serde(default)]
    pub rule_overrides: RuleOverrides,
}

#[derive(Deserialize, Default)]
pub struct LegacyConfig {
    #[serde(default)]
    sql_injection: bool,
    #[serde(default)]
    xss: bool,
    #[serde(default)]
    malicious_upload: bool,
    #[serde(default)]
    path_traversal: bool,
    #[serde(default)]
    file_inclusion: bool,
    #[serde(default)]
    command_injection: bool,
    #[serde(default)]
    ssrf: bool,
    #[serde(default)]
    xxe: bool,
    #[serde(default)]
    crlf_injection: bool,
}

impl LegacyConfig {
    pub fn levels(&self) -> HashMap<String, Level> {
        [
            ("sql_injection", self.sql_injection),
            ("xss", self.xss),
            ("malicious_upload", self.malicious_upload),
            ("path_traversal", self.path_traversal),
            ("file_inclusion", self.file_inclusion),
            ("command_injection", self.command_injection),
            ("ssrf", self.ssrf),
            ("xxe", self.xxe),
            ("crlf_injection", self.crlf_injection),
        ]
        .into_iter()
        .filter(|(_, enabled)| *enabled)
        .map(|(category, _)| (category.to_owned(), Level::Strict))
        .collect()
    }
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RuleMatch {
    pub id: u32,
    pub category: String,
    pub message: String,
    pub level: String,
}

struct Engine {
    modsec: ModSecurity,
    rules: HashMap<String, RuleMatch>,
    checks_csrf: bool,
    can_block: bool,
}

pub(crate) fn attack_rule_catalog() -> Result<serde_json::Value> {
    Ok(serde_json::to_value(crs::Rules::load()?.catalog()?)?)
}

#[derive(Clone)]
pub struct Detector {
    pub group: Option<(u64, String)>,
    compiled: Arc<Engine>,
}

#[derive(Default)]
pub struct EnginePool {
    source: Option<crs::Rules>,
    engines: HashMap<EngineKey, Arc<Engine>>,
}

impl EnginePool {
    pub fn compile(
        &mut self,
        group: Option<(u64, String)>,
        levels: HashMap<String, Level>,
        rule_overrides: RuleOverrides,
    ) -> Result<Detector> {
        ensure!(
            levels.keys().all(|key| CATEGORIES.contains(&key.as_str())),
            "unknown attack protection category"
        );
        let key = (
            CATEGORIES.map(|category| levels.get(category).copied().unwrap_or_default()),
            rule_overrides,
        );
        let engine = match self.engines.get(&key) {
            Some(engine) => Arc::clone(engine),
            None => {
                let (ruleset, rules) =
                    if key.0.iter().all(|level| *level == Level::Off) && key.1.is_empty() {
                        (CompiledRuleset::new(), HashMap::new())
                    } else {
                        let source = match &mut self.source {
                            Some(source) => source,
                            None => self.source.insert(crs::Rules::load()?),
                        };
                        source.compile(key.0, &key.1)?
                    };
                let engine = Arc::new(Engine {
                    modsec: ModSecurity::new(ruleset),
                    checks_csrf: rules.contains_key("11151") || rules.contains_key("11152"),
                    can_block: rules.values().any(|rule| rule.level != "observe"),
                    rules,
                });
                self.engines.insert(key, Arc::clone(&engine));
                engine
            }
        };
        Ok(Detector {
            group,
            compiled: engine,
        })
    }
}

impl Detector {
    pub fn active(&self) -> bool {
        !self.compiled.rules.is_empty()
    }

    pub fn can_block(&self) -> bool {
        self.compiled.can_block
    }

    pub fn inspect(
        &self,
        context: &RequestContext,
        headers: &http::HeaderMap,
        version: http::Version,
        https: bool,
    ) -> Result<Vec<RuleMatch>> {
        self.inspect_phase(context, headers, version, https, Some(&context.body))
    }

    pub fn inspect_headers(
        &self,
        context: &RequestContext,
        headers: &http::HeaderMap,
        version: http::Version,
        https: bool,
    ) -> Result<Vec<RuleMatch>> {
        self.inspect_phase(context, headers, version, https, None)
    }

    fn inspect_phase(
        &self,
        context: &RequestContext,
        headers: &http::HeaderMap,
        version: http::Version,
        https: bool,
        body: Option<&[u8]>,
    ) -> Result<Vec<RuleMatch>> {
        if !self.active() {
            return Ok(Vec::new());
        }
        let mut tx = self.compiled.modsec.new_transaction();
        if let Some(source) = self
            .compiled
            .checks_csrf
            .then(|| csrf_context(context, headers, https))
            .flatten()
        {
            tx.tx_mut()
                .set("openflare_csrf_context".into(), source.into());
        }
        tx.set_client_addr(&context.remote_addr, 0);
        tx.set_server_name(&context.host);
        let uri = format!("{}{}", context.path, super::query_suffix(&context.query));
        tx.process_uri(
            &uri,
            &context.method,
            match version {
                http::Version::HTTP_2 => "HTTP/2.0",
                http::Version::HTTP_10 => "HTTP/1.0",
                _ => "HTTP/1.1",
            },
        )?;
        for (name, value) in headers {
            if let Ok(value) = value.to_str() {
                tx.add_request_header(name.as_str(), value)?;
            }
        }
        if !headers.contains_key(http::header::HOST) && !context.authority.is_empty() {
            tx.add_request_header("host", &context.authority)?;
        }
        tx.process_request_headers()?;
        if let Some(body) = body.filter(|body| !body.is_empty()) {
            let inspected = decode_body_for_inspection(headers, body);
            tx.append_request_body(&inspected)?;
        }
        tx.process_request_body()?;
        let mut matches: Vec<_> = tx
            .matched_rules()
            .iter()
            .filter_map(|id| self.compiled.rules.get(id))
            .collect();
        matches.sort_unstable_by_key(|matched| (matched.level == "observe", matched.id));
        matches.dedup_by_key(|matched| matched.id);
        matches.truncate(16);
        Ok(matches.into_iter().cloned().collect())
    }
}

fn read_bounded(mut reader: impl Read, limit: usize) -> Vec<u8> {
    let mut out = Vec::new();
    let mut buf = [0u8; 4096];
    while out.len() < limit {
        let remaining = limit - out.len();
        let to_read = buf.len().min(remaining);
        match reader.read(&mut buf[..to_read]) {
            Ok(0) => break,
            Ok(n) => out.extend_from_slice(&buf[..n]),
            Err(err) if err.kind() == std::io::ErrorKind::Interrupted => continue,
            Err(_) => break,
        }
    }
    out
}

fn decode_body_for_inspection<'a>(headers: &http::HeaderMap, body: &'a [u8]) -> Cow<'a, [u8]> {
    if body.is_empty() {
        return Cow::Borrowed(body);
    }
    let encodings: Vec<String> = headers
        .get_all(http::header::CONTENT_ENCODING)
        .iter()
        .filter_map(|value| value.to_str().ok())
        .flat_map(|value| value.split(','))
        .map(|token| token.trim().to_ascii_lowercase())
        .filter(|token| !token.is_empty() && token != "identity")
        .collect();
    if encodings.is_empty() || encodings.len() > MAX_CONTENT_ENCODINGS {
        return Cow::Borrowed(body);
    }
    let mut current = Cow::Borrowed(body);
    for encoding in encodings.iter().rev() {
        let decoded = match encoding.as_str() {
            "gzip" | "x-gzip" => read_bounded(
                flate2::read::MultiGzDecoder::new(current.as_ref()),
                MAX_DECOMPRESSED_BODY_BYTES,
            ),
            "deflate" => {
                let zlib = read_bounded(
                    flate2::read::ZlibDecoder::new(current.as_ref()),
                    MAX_DECOMPRESSED_BODY_BYTES,
                );
                if zlib.is_empty() {
                    read_bounded(
                        flate2::read::DeflateDecoder::new(current.as_ref()),
                        MAX_DECOMPRESSED_BODY_BYTES,
                    )
                } else {
                    zlib
                }
            }
            "zstd" => match zstd::stream::read::Decoder::new(current.as_ref()) {
                Ok(decoder) => read_bounded(decoder, MAX_DECOMPRESSED_BODY_BYTES),
                Err(_) => Vec::new(),
            },
            _ => break,
        };
        if decoded.is_empty() {
            break;
        }
        current = Cow::Owned(decoded);
    }
    current
}

fn csrf_context(
    context: &RequestContext,
    headers: &http::HeaderMap,
    https: bool,
) -> Option<&'static str> {
    if matches!(
        context.method.as_str(),
        "GET" | "HEAD" | "OPTIONS" | "TRACE"
    ) || !headers
        .get_all(http::header::COOKIE)
        .iter()
        .any(|value| !value.as_bytes().is_empty())
    {
        return None;
    }
    let scheme = if https { "https" } else { "http" };
    let authority = if context.authority.is_empty() {
        &context.host
    } else {
        &context.authority
    };
    let target = url::Url::parse(&format!("{scheme}://{authority}")).ok()?;
    if let Some(value) = headers.get(http::header::ORIGIN) {
        let origin = value
            .to_str()
            .ok()
            .and_then(|value| url::Url::parse(value).ok());
        return (!origin.is_some_and(|origin| origin.origin() == target.origin()))
            .then_some("cross_origin");
    }
    if let Some(referer) = headers
        .get(http::header::REFERER)
        .and_then(|value| value.to_str().ok())
        .and_then(|value| url::Url::parse(value).ok())
    {
        return (referer.origin() != target.origin()).then_some("cross_origin");
    }
    match headers
        .get("sec-fetch-site")
        .and_then(|value| value.to_str().ok())
    {
        Some("same-origin") => None,
        Some("cross-site" | "same-site") => Some("cross_origin"),
        _ => Some("missing_origin"),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use flate2::{
        write::{DeflateEncoder, GzEncoder, ZlibEncoder},
        Compression,
    };
    use http::{
        header::{CONTENT_ENCODING, CONTENT_TYPE, COOKIE, ORIGIN},
        HeaderMap, HeaderValue, Version,
    };
    use std::io::Write;

    #[test]
    fn compiles_every_category_and_accepts_ordinary_requests() {
        let detector = EnginePool::default()
            .compile(
                None,
                CATEGORIES
                    .into_iter()
                    .map(|category| (category.into(), Level::Strict))
                    .collect(),
                Default::default(),
            )
            .unwrap();
        assert!(CATEGORIES.iter().all(|category| detector
            .compiled
            .rules
            .values()
            .any(|rule| rule.category == *category)));
        assert!(detector.compiled.rules.len() > 100);
        let mut headers = HeaderMap::new();
        headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
        let request = RequestContext {
            method: "POST".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            path: "/v1/notes".into(),
            query: "page=2&order=recent".into(),
            body: br#"{"title":"Quarterly plan","items":["design","review"]}"#.to_vec(),
            ..RequestContext::default()
        };
        assert!(detector
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap()
            .is_empty());
    }

    #[test]
    fn applies_levels_to_parsed_json_fields() {
        let mut headers = HeaderMap::new();
        headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
        let request = RequestContext {
            method: "POST".into(),
            path: "/preview".into(),
            body: br#"{"template":"{% sample %}"}"#.to_vec(),
            ..RequestContext::default()
        };
        let mut pool = EnginePool::default();
        for (level, expected) in [
            (Level::Off, None),
            (Level::Essential, None),
            (Level::Balanced, None),
            (Level::Observe, Some("observe")),
            (Level::Strict, Some("strict")),
        ] {
            let detector = pool
                .compile(
                    None,
                    HashMap::from([("template_injection".into(), level)]),
                    Default::default(),
                )
                .unwrap();
            let matches = detector
                .inspect(&request, &headers, Version::HTTP_11, true)
                .unwrap();
            assert_eq!(
                matches.first().map(|matched| (
                    matched.id,
                    matched.message.as_str(),
                    matched.level.as_str()
                )),
                expected.map(|name| (934180, "SSTI Attack", name))
            );
        }
        for (level, action, expected) in [
            (Level::Strict, RuleOverride::Off, None),
            (Level::Strict, RuleOverride::Observe, Some("observe")),
            (Level::Off, RuleOverride::Enabled, Some("enabled")),
        ] {
            let detector = pool
                .compile(
                    None,
                    HashMap::from([("template_injection".into(), level)]),
                    BTreeMap::from([(934180, action)]),
                )
                .unwrap();
            let matches = detector
                .inspect(&request, &headers, Version::HTTP_11, true)
                .unwrap();
            assert_eq!(
                matches.first().map(|rule| (rule.id, rule.level.as_str())),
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
        let detector = EnginePool::default()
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
        let mut request = RequestContext {
            method: "POST".into(),
            path: "/preview".into(),
            body: br#"{"reference":"array_push"}"#.to_vec(),
            ..RequestContext::default()
        };
        let matches = detector
            .inspect(&request, &headers, Version::HTTP_11, true)
            .unwrap();
        assert!(!matches.iter().any(|rule| rule.id == 933150));

        request.body = br#"{"reference":"array_push()","template":"{% sample %}"}"#.to_vec();
        let matches = detector
            .inspect(&request, &headers, Version::HTTP_11, true)
            .unwrap();
        assert_eq!(
            matches.first().map(|rule| (rule.id, rule.level.as_str())),
            Some((934180, "strict"))
        );
        assert!(matches.iter().any(|rule| rule.id == 933150
            && rule.level == "observe"
            && rule.message == "PHP Injection Attack: High-Risk PHP Function Name Found"));
    }

    #[test]
    fn checked_in_rule_catalog_matches_the_engine() {
        let checked_in: serde_json::Value = serde_json::from_str(include_str!(
            "../../../../frontend/lib/openflare/attack-rule-catalog.generated.json"
        ))
        .unwrap();
        assert_eq!(checked_in, attack_rule_catalog().unwrap());
    }

    #[test]
    fn lighter_profiles_allow_ordinary_json_without_using_keyword_heuristics() {
        let mut pool = EnginePool::default();
        let mut headers = HeaderMap::new();
        headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
        let request = RequestContext {
            method: "POST".into(),
            path: "/v1/notes".into(),
            body: br#"{"message":"Where is the order from and what is in the package?"}"#.to_vec(),
            ..RequestContext::default()
        };
        let compile = |pool: &mut EnginePool, level| {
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
        assert!(essential.compiled.rules.len() < balanced.compiled.rules.len());
        assert!(balanced.compiled.rules.len() < strict.compiled.rules.len());
        assert_eq!(strict.compiled.rules.len(), observe.compiled.rules.len());
        assert!(essential
            .compiled
            .rules
            .keys()
            .all(|id| balanced.compiled.rules.contains_key(id)));
        for detector in [&essential, &balanced] {
            assert!(detector.compiled.rules.contains_key("942270"));
            assert!(detector
                .inspect(&request, &headers, Version::HTTP_2, true)
                .unwrap()
                .is_empty());
        }
        for (detector, level) in [(&strict, "strict"), (&observe, "observe")] {
            assert!(detector
                .inspect(&request, &headers, Version::HTTP_2, true)
                .unwrap()
                .iter()
                .any(|rule| rule.id == 942100 && rule.level == level));
        }
    }

    #[test]
    fn protocol_rules_report_the_crs_id() {
        let detector = EnginePool::default()
            .compile(
                None,
                HashMap::from([("malformed_http".into(), Level::Balanced)]),
                Default::default(),
            )
            .unwrap();
        let request = RequestContext {
            method: "GET".into(),
            path: "/fixture".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            ..RequestContext::default()
        };
        let mut headers = HeaderMap::new();
        headers.insert("range", HeaderValue::from_static("bytes=0-9"));
        assert!(detector
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap()
            .is_empty());
        headers.insert("range", HeaderValue::from_static("bytes=9-0"));
        let matched = detector
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap();
        assert!(matched
            .iter()
            .any(|rule| rule.id == 920190 && rule.category == "malformed_http"));
    }

    #[test]
    fn csrf_levels_check_credentialed_write_request_origins() {
        let mut pool = EnginePool::default();
        let balanced = pool
            .compile(
                None,
                HashMap::from([("csrf".into(), Level::Balanced)]),
                Default::default(),
            )
            .unwrap();
        let strict = pool
            .compile(
                None,
                HashMap::from([("csrf".into(), Level::Strict)]),
                Default::default(),
            )
            .unwrap();
        let missing_origin_only = pool
            .compile(
                None,
                HashMap::new(),
                BTreeMap::from([(11152, RuleOverride::Observe)]),
            )
            .unwrap();
        let mut request = RequestContext {
            method: "POST".into(),
            path: "/fixture".into(),
            host: "example.test".into(),
            authority: "example.test:443".into(),
            ..RequestContext::default()
        };
        let mut headers = HeaderMap::new();
        headers.insert("origin", HeaderValue::from_static("https://other.test"));
        assert!(balanced
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap()
            .is_empty());
        headers.insert("cookie", HeaderValue::from_static("fixture=guest"));
        let matched = balanced
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap();
        assert_eq!(
            matched.iter().map(|rule| rule.id).collect::<Vec<_>>(),
            [11151]
        );
        headers.insert("origin", HeaderValue::from_static("https://EXAMPLE.test"));
        assert!(strict
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap()
            .is_empty());
        headers.remove("origin");
        assert!(balanced
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap()
            .is_empty());
        let matched = strict
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap();
        assert_eq!(
            matched.iter().map(|rule| rule.id).collect::<Vec<_>>(),
            [11152]
        );
        let matched = missing_origin_only
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap();
        assert_eq!(
            matched
                .iter()
                .map(|rule| (rule.id, rule.level.as_str()))
                .collect::<Vec<_>>(),
            [(11152, "observe")]
        );
        headers.insert(
            "referer",
            HeaderValue::from_static("https://example.test/form"),
        );
        assert!(strict
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap()
            .is_empty());
        headers.remove("referer");
        request.method = "GET".into();
        assert!(strict
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap()
            .is_empty());
    }

    #[test]
    fn can_block_and_header_or_truncated_prefix_inspection_behave_safely() {
        let mut pool = EnginePool::default();
        let observe_only = pool
            .compile(
                None,
                CATEGORIES
                    .into_iter()
                    .map(|category| (category.into(), Level::Observe))
                    .collect(),
                Default::default(),
            )
            .unwrap();
        assert!(!observe_only.can_block());

        let mixed = pool
            .compile(
                None,
                HashMap::from([
                    ("sql_injection".into(), Level::Observe),
                    ("malformed_http".into(), Level::Balanced),
                    ("csrf".into(), Level::Balanced),
                    ("xxe".into(), Level::Essential),
                ]),
                BTreeMap::from([(934180, RuleOverride::Enabled)]),
            )
            .unwrap();
        assert!(mixed.can_block());

        let mut headers = HeaderMap::new();
        headers.insert("range", HeaderValue::from_static("bytes=9-0"));
        headers.insert("cookie", HeaderValue::from_static("session=abc"));
        headers.insert("origin", HeaderValue::from_static("https://other.test"));
        let header_request = RequestContext {
            method: "POST".into(),
            path: "/v1/chat/completions".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            ..RequestContext::default()
        };
        let header_matches = mixed
            .inspect_headers(&header_request, &headers, Version::HTTP_2, true)
            .unwrap();
        assert!(header_matches.iter().any(|rule| rule.id == 920190));
        assert!(header_matches.iter().any(|rule| rule.id == 11151));

        // Truncated >64 KiB JSON prefix (missing closing brace) must neither error nor false-positive.
        let mut json_headers = HeaderMap::new();
        json_headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
        let mut truncated_json = br#"{"messages":[{"role":"user","content":""#.to_vec();
        truncated_json.resize(64 * 1024, b'a');
        let truncated_req = RequestContext {
            method: "POST".into(),
            path: "/v1/chat/completions".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            body: truncated_json,
            ..RequestContext::default()
        };
        assert!(mixed
            .inspect(&truncated_req, &json_headers, Version::HTTP_2, true)
            .unwrap()
            .is_empty());

        // Attack payload inside an inspected 64 KiB prefix still triggers detection.
        let mut xxe_headers = HeaderMap::new();
        xxe_headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/xml"));
        let mut xxe_prefix = br#"<!DOCTYPE x [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><root>"#.to_vec();
        xxe_prefix.resize(64 * 1024, b'x');
        let xxe_req = RequestContext {
            body: xxe_prefix,
            ..truncated_req.clone()
        };
        assert!(mixed
            .inspect(&xxe_req, &xxe_headers, Version::HTTP_11, true)
            .unwrap()
            .iter()
            .any(|rule| rule.id == 11071));

        let mut form_headers = HeaderMap::new();
        form_headers.insert(
            CONTENT_TYPE,
            HeaderValue::from_static("application/x-www-form-urlencoded"),
        );
        let mut form_prefix = b"template=%7B%25%20sample%20%25%7D&pad=".to_vec();
        form_prefix.resize(64 * 1024, b'a');
        let form_req = RequestContext {
            body: form_prefix,
            ..truncated_req
        };
        assert!(mixed
            .inspect(&form_req, &form_headers, Version::HTTP_11, true)
            .unwrap()
            .iter()
            .any(|rule| rule.id == 934180));
    }

    #[test]
    fn inspect_headers_evaluates_phase2_query_and_allows_clean_empty_posts() {
        let strict = EnginePool::default()
            .compile(
                None,
                CATEGORIES
                    .into_iter()
                    .map(|category| (category.into(), Level::Strict))
                    .collect(),
                Default::default(),
            )
            .unwrap();

        let empty = HeaderMap::new();
        for query in [
            "q=1'%20UNION%20SELECT%201,2--",
            "t=%7B%25%20sample%20%25%7D",
        ] {
            let req = RequestContext {
                method: "POST".into(),
                host: "example.test".into(),
                authority: "example.test".into(),
                path: "/search".into(),
                query: query.into(),
                ..RequestContext::default()
            };
            let matches = strict
                .inspect_headers(&req, &empty, Version::HTTP_2, true)
                .unwrap();
            assert!(
                matches.iter().any(|rule| rule.level == "strict"),
                "expected Phase 2 block for query {query}, got {matches:?}"
            );
        }

        let mut cookie_headers = HeaderMap::new();
        cookie_headers.insert(COOKIE, HeaderValue::from_static("session=' OR '1'='1"));
        let cookie_req = RequestContext {
            method: "POST".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            path: "/v1/chat".into(),
            ..RequestContext::default()
        };
        let cookie_matches = strict
            .inspect_headers(&cookie_req, &cookie_headers, Version::HTTP_2, true)
            .unwrap();
        assert!(
            cookie_matches.iter().any(|rule| rule.level == "strict"),
            "expected Phase 2 cookie block, got {cookie_matches:?}"
        );

        for content_type in [
            "application/json",
            "application/xml",
            "multipart/form-data; boundary=---openflare-boundary",
            "application/x-www-form-urlencoded",
        ] {
            let mut headers = HeaderMap::new();
            headers.insert(CONTENT_TYPE, HeaderValue::from_static(content_type));
            let clean = RequestContext {
                method: "POST".into(),
                host: "example.test".into(),
                authority: "example.test".into(),
                path: "/v1/chat/completions".into(),
                query: "stream=true".into(),
                ..RequestContext::default()
            };
            let matches = strict
                .inspect_headers(&clean, &headers, Version::HTTP_2, true)
                .unwrap();
            assert!(
                matches.is_empty(),
                "unexpected empty-body Phase 2 matches for {content_type}: {matches:?}"
            );
        }

        let mut origin_headers = HeaderMap::new();
        origin_headers.insert(ORIGIN, HeaderValue::from_static("https://example.test"));
        for (method, path, query, headers) in [
            ("GET", "/.openflare/site-auth", "next=%2Fprivate", &empty),
            (
                "POST",
                "/.openflare/site-auth",
                "next=%2Fprivate",
                &origin_headers,
            ),
        ] {
            let req = RequestContext {
                method: method.into(),
                host: "example.test".into(),
                authority: "example.test".into(),
                path: path.into(),
                query: query.into(),
                ..RequestContext::default()
            };
            let matches = strict
                .inspect_headers(&req, headers, Version::HTTP_2, true)
                .unwrap();
            assert!(
                matches.is_empty(),
                "unexpected match on internal path {method} {path}: {matches:?}"
            );
        }
    }

    #[test]
    fn inspect_decompresses_bounded_compressed_bodies() {
        let detector = EnginePool::default()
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

        let mut multi_gz = gz(br#"{"ok":true,"#);
        multi_gz.extend_from_slice(&gz(br#""template":"{% sample %}"}"#));
        let stacked = zlib(&gz(payload));

        for (encoding, body) in [
            ("gzip", gz(payload)),
            ("x-gzip", gz(payload)),
            ("gzip", multi_gz),
            ("deflate", zlib(payload)),
            ("deflate", raw_deflate(payload)),
            ("zstd", zst(payload)),
            ("gzip, deflate", stacked),
            ("gzip", payload.to_vec()), // Spoofed header falls back safely.
        ] {
            let mut headers = HeaderMap::new();
            headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
            headers.insert(CONTENT_ENCODING, HeaderValue::from_str(encoding).unwrap());
            let req = RequestContext {
                method: "POST".into(),
                host: "example.test".into(),
                authority: "example.test".into(),
                path: "/preview".into(),
                body,
                ..RequestContext::default()
            };
            let matches = detector
                .inspect(&req, &headers, Version::HTTP_2, true)
                .unwrap();
            assert!(
                matches.iter().any(|rule| rule.id == 934180),
                "expected 934180 for Content-Encoding={encoding}, got {matches:?}"
            );
        }

        // Gzip bomb expanding well above 64 KiB stays bounded cleanly with no false positive.
        let mut bomb = br#"{"message":""#.to_vec();
        bomb.extend(std::iter::repeat_n(b'a', 1024 * 1024));
        bomb.extend_from_slice(br#""}"#);
        let mut headers = HeaderMap::new();
        headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
        headers.insert(CONTENT_ENCODING, HeaderValue::from_static("gzip"));
        let bomb_req = RequestContext {
            method: "POST".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            path: "/preview".into(),
            body: gz(&bomb),
            ..RequestContext::default()
        };
        assert!(detector
            .inspect(&bomb_req, &headers, Version::HTTP_2, true)
            .unwrap()
            .is_empty());

        // Truncated >64 KiB gzip stream still exposes its decompressed attack prefix.
        let mut big = b"template=%7B%25%20sample%20%25%7D&noise=".to_vec();
        let mut state: u32 = 0x1234_5678;
        for _ in 0..(128 * 1024) {
            state = state.wrapping_mul(1664525).wrapping_add(1013904223);
            big.push(b'a' + ((state >> 24) as u8 % 26));
        }
        let compressed = gz(&big);
        assert!(compressed.len() > MAX_DECOMPRESSED_BODY_BYTES);
        let mut truncated_headers = HeaderMap::new();
        truncated_headers.insert(
            CONTENT_TYPE,
            HeaderValue::from_static("application/x-www-form-urlencoded"),
        );
        truncated_headers.insert(CONTENT_ENCODING, HeaderValue::from_static("gzip"));
        let truncated_req = RequestContext {
            body: compressed[..MAX_DECOMPRESSED_BODY_BYTES].to_vec(),
            ..bomb_req
        };
        let matches = detector
            .inspect(&truncated_req, &truncated_headers, Version::HTTP_2, true)
            .unwrap();
        assert!(matches.iter().any(|rule| rule.id == 934180));
    }
}
