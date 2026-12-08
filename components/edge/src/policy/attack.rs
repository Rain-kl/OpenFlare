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
use zentinel_modsec::{variables::Collection, CompiledRuleset, ModSecurity};

const MAX_DECOMPRESSED_BODY_BYTES: usize = 64 * 1024;
const MAX_CONTENT_ENCODINGS: usize = 2;
const ANOMALY_BLOCK_THRESHOLD: u32 = 5;
const INBOUND_ANOMALY_SCORE_KEYS: [&str; 4] = [
    "inbound_anomaly_score_pl1",
    "inbound_anomaly_score_pl2",
    "inbound_anomaly_score_pl3",
    "inbound_anomaly_score_pl4",
];

const CATEGORIES: [&str; 15] = [
    "sql_injection",
    "xss",
    "malicious_upload",
    "path_traversal",
    "file_inclusion",
    "command_injection",
    "ssrf",
    "crlf_injection",
    "java_injection",
    "java_deserialization",
    "php_injection",
    "php_deserialization",
    "template_injection",
    "generic_injection",
    "malformed_http",
];

// Preserved across upgrades from releases that carried custom OpenFlare categories/rules.
pub(super) const RETIRED_CATEGORIES: [&str; 3] = ["xxe", "asp_injection", "csrf"];
pub(super) const RETIRED_RULE_IDS: &[u32] = &[11071, 11072, 11131, 11132, 11151, 11152];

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

#[derive(Debug, Clone, Default)]
pub struct InspectionResult {
    pub matches: Vec<RuleMatch>,
    pub blocked: bool,
    #[cfg_attr(not(test), allow(dead_code))]
    pub score: u32,
}

struct CompiledRuleEntry {
    rule: RuleMatch,
    score: u16,
}

struct Engine {
    modsec: ModSecurity,
    rules: HashMap<String, CompiledRuleEntry>,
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
        mut rule_overrides: RuleOverrides,
    ) -> Result<Detector> {
        ensure!(
            levels.keys().all(|key| CATEGORIES.contains(&key.as_str())
                || RETIRED_CATEGORIES.contains(&key.as_str())),
            "unknown attack protection category"
        );
        rule_overrides.retain(|id, _| !RETIRED_RULE_IDS.contains(id));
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
                    can_block: rules.values().any(|entry| entry.rule.level != "observe"),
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
        _https: bool,
    ) -> Result<InspectionResult> {
        self.inspect_phase(context, headers, version, Some(&context.body))
    }

    pub fn inspect_headers(
        &self,
        context: &RequestContext,
        headers: &http::HeaderMap,
        version: http::Version,
        _https: bool,
    ) -> Result<InspectionResult> {
        self.inspect_phase(context, headers, version, None)
    }

    fn inspect_phase(
        &self,
        context: &RequestContext,
        headers: &http::HeaderMap,
        version: http::Version,
        body: Option<&[u8]>,
    ) -> Result<InspectionResult> {
        if !self.active() {
            return Ok(InspectionResult::default());
        }
        let mut tx = self.compiled.modsec.new_transaction();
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
        if !skips_body_for_content_type(headers) {
            if let Some(body) = body.filter(|body| !body.is_empty()) {
                let mut inspected = decode_body_for_inspection(headers, body);
                if is_json_content_type(headers) {
                    if let Err(err) = serde_json::from_slice::<serde::de::IgnoredAny>(&inspected) {
                        if err.is_eof() {
                            if let Some(repaired) = repair_truncated_json(&inspected) {
                                inspected = Cow::Owned(repaired);
                            }
                        }
                    }
                }
                if !(has_no_content_type(headers) && is_binary_bytes(&inspected)) {
                    tx.append_request_body(&inspected)?;
                }
            }
        }
        tx.process_request_body()?;
        let score: u32 = INBOUND_ANOMALY_SCORE_KEYS
            .iter()
            .filter_map(|key| {
                tx.tx()
                    .get(key)
                    .and_then(|values| values.first().copied())
                    .and_then(|value| value.parse::<u32>().ok())
            })
            .sum();
        let mut entries: Vec<_> = tx
            .matched_rules()
            .iter()
            .filter_map(|id| self.compiled.rules.get(id))
            .collect();
        entries.sort_unstable_by_key(|entry| {
            (
                entry.rule.level == "observe",
                std::cmp::Reverse(entry.score),
                entry.rule.id,
            )
        });
        entries.dedup_by_key(|entry| entry.rule.id);
        entries.truncate(16);
        let matches: Vec<RuleMatch> = entries.into_iter().map(|entry| entry.rule.clone()).collect();
        let blocked = score >= ANOMALY_BLOCK_THRESHOLD
            && matches.iter().any(|matched| matched.level != "observe");
        Ok(InspectionResult {
            matches,
            blocked,
            score,
        })
    }
}

fn single_media_type(headers: &http::HeaderMap) -> Option<String> {
    let mut values = headers.get_all(http::header::CONTENT_TYPE).iter();
    let raw = values.next()?.to_str().ok()?.trim();
    if values.next().is_some() || raw.is_empty() {
        return None;
    }
    let media_type = raw.split(';').next()?.trim();
    if media_type.is_empty() || media_type.contains(',') {
        return None;
    }
    Some(media_type.to_ascii_lowercase())
}

fn is_json_content_type(headers: &http::HeaderMap) -> bool {
    let Some(media_type) = single_media_type(headers) else {
        return false;
    };
    media_type == "application/json" || media_type == "text/json" || media_type.ends_with("+json")
}

fn repair_truncated_json(bytes: &[u8]) -> Option<Vec<u8>> {
    let valid_len = match std::str::from_utf8(bytes) {
        Ok(_) => bytes.len(),
        Err(err) if err.error_len().is_none() => err.valid_up_to(),
        Err(_) => return None,
    };
    let slice = &bytes[..valid_len];
    if slice.is_empty() {
        return None;
    }

    #[derive(Clone, Copy)]
    struct Frame {
        kind: u8,
        safe_len: usize,
        expect_key: bool,
    }

    let mut stack: Vec<Frame> = Vec::new();
    let mut in_string = false;
    let mut string_is_key = false;
    let mut string_start = 0usize;
    let mut escape = false;
    let mut unicode_rem = 0u8;

    for (i, &b) in slice.iter().enumerate() {
        if in_string {
            if escape {
                escape = false;
                if b == b'u' {
                    unicode_rem = 4;
                }
                continue;
            }
            if unicode_rem > 0 {
                if b.is_ascii_hexdigit() {
                    unicode_rem -= 1;
                    continue;
                }
                return None;
            }
            match b {
                b'\\' => escape = true,
                b'"' => in_string = false,
                _ => {}
            }
            continue;
        }
        match b {
            b' ' | b'\t' | b'\r' | b'\n' => {}
            b'{' => {
                if let Some(top) = stack.last_mut() {
                    if top.kind == b'{' {
                        top.expect_key = false;
                    }
                }
                stack.push(Frame {
                    kind: b'{',
                    safe_len: i + 1,
                    expect_key: true,
                });
            }
            b'[' => {
                if let Some(top) = stack.last_mut() {
                    if top.kind == b'{' {
                        top.expect_key = false;
                    }
                }
                stack.push(Frame {
                    kind: b'[',
                    safe_len: i + 1,
                    expect_key: false,
                });
            }
            b'}' | b']' => {
                let expected = if b == b'}' { b'{' } else { b'[' };
                let top = stack.pop()?;
                if top.kind != expected {
                    return None;
                }
            }
            b'"' => {
                in_string = true;
                string_start = i;
                string_is_key = stack
                    .last()
                    .is_some_and(|top| top.kind == b'{' && top.expect_key);
                if let Some(top) = stack.last_mut() {
                    if top.kind == b'{' {
                        top.expect_key = false;
                    }
                }
            }
            b':' => {
                if let Some(top) = stack.last_mut() {
                    if top.kind == b'{' {
                        top.expect_key = false;
                    }
                }
            }
            b',' => {
                let top = stack.last_mut()?;
                top.safe_len = i;
                if top.kind == b'{' {
                    top.expect_key = true;
                }
            }
            _ => {
                if let Some(top) = stack.last_mut() {
                    if top.kind == b'{' {
                        top.expect_key = false;
                    }
                }
            }
        }
    }

    if stack.is_empty() && !in_string {
        return None;
    }

    let close_stack = |buf: &mut Vec<u8>, frames: &[Frame]| {
        for frame in frames.iter().rev() {
            buf.push(if frame.kind == b'{' { b'}' } else { b']' });
        }
    };

    if !in_string || !string_is_key {
        let mut cut = slice.len();
        if in_string {
            if escape {
                cut -= 1;
            } else if unicode_rem > 0 {
                if let Some(pos) = slice[string_start..].iter().rposition(|&b| b == b'\\') {
                    cut = string_start + pos;
                }
            }
        }
        let mut candidate = slice[..cut].to_vec();
        if in_string {
            candidate.push(b'"');
        }
        close_stack(&mut candidate, &stack);
        if serde_json::from_slice::<serde::de::IgnoredAny>(&candidate).is_ok() {
            return Some(candidate);
        }
    }

    let safe_len = stack.last()?.safe_len;
    let mut candidate = slice[..safe_len].to_vec();
    close_stack(&mut candidate, &stack);
    serde_json::from_slice::<serde::de::IgnoredAny>(&candidate)
        .is_ok()
        .then_some(candidate)
}

fn has_no_content_type(headers: &http::HeaderMap) -> bool {
    let mut values = headers.get_all(http::header::CONTENT_TYPE).iter();
    match values.next() {
        None => true,
        Some(value) => {
            values.next().is_none() && value.to_str().is_ok_and(|raw| raw.trim().is_empty())
        }
    }
}

pub(super) fn skips_body_for_content_type(headers: &http::HeaderMap) -> bool {
    let Some(media_type) = single_media_type(headers) else {
        return false;
    };
    if media_type.ends_with("+json") || media_type.ends_with("+xml") {
        return false;
    }
    media_type.starts_with("image/")
        || media_type.starts_with("audio/")
        || media_type.starts_with("video/")
        || media_type.starts_with("font/")
        || media_type.starts_with("model/")
        || media_type == "application/grpc"
        || media_type.starts_with("application/grpc+")
        || media_type.starts_with("application/grpc-")
        || media_type.starts_with("application/vnd.ms-")
        || media_type.starts_with("application/vnd.openxmlformats-officedocument.")
        || matches!(
            media_type.as_str(),
            "application/octet-stream"
                | "application/pdf"
                | "application/zip"
                | "application/x-zip-compressed"
                | "application/gzip"
                | "application/x-gzip"
                | "application/zstd"
                | "application/x-tar"
                | "application/x-bzip2"
                | "application/x-xz"
                | "application/x-7z-compressed"
                | "application/x-rar-compressed"
                | "application/vnd.rar"
                | "application/protobuf"
                | "application/x-protobuf"
                | "application/vnd.google.protobuf"
                | "application/msgpack"
                | "application/x-msgpack"
                | "application/cbor"
                | "application/bson"
                | "application/avro"
                | "application/wasm"
                | "application/java-archive"
                | "application/x-msdownload"
                | "application/x-executable"
                | "application/msword"
        )
}

fn is_binary_bytes(bytes: &[u8]) -> bool {
    if bytes
        .iter()
        .any(|&b| (b < 0x20 && !matches!(b, b'\t' | b'\r' | b'\n')) || b == 0x7f)
    {
        return true;
    }
    matches!(std::str::from_utf8(bytes), Err(err) if err.error_len().is_some())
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
        let mut pool = EnginePool::default();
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
        for (name, detector) in [("essential", &essential), ("strict", &strict)] {
            for category in CATEGORIES {
                assert!(
                    detector
                        .compiled
                        .rules
                        .values()
                        .any(|entry| entry.rule.category == category),
                    "category {category} has no rules in {name} preset"
                );
            }
        }
        assert!(strict.compiled.rules.len() > 100);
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
        let result = strict.inspect(&request, &headers, Version::HTTP_2, true).unwrap();
        assert!(result.matches.is_empty());
        assert!(!result.blocked);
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
            let result = detector
                .inspect(&request, &headers, Version::HTTP_11, true)
                .unwrap();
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
            let result = detector
                .inspect(&request, &headers, Version::HTTP_11, true)
                .unwrap();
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
        let result = detector
            .inspect(&request, &headers, Version::HTTP_11, true)
            .unwrap();
        assert!(!result.matches.iter().any(|rule| rule.id == 933150));

        request.body = br#"{"reference":"array_push()","template":"{% sample %}"}"#.to_vec();
        let result = detector
            .inspect(&request, &headers, Version::HTTP_11, true)
            .unwrap();
        assert!(result.blocked);
        assert_eq!(result.score, 5);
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
    fn checked_in_rule_catalog_matches_the_engine() {
        let checked_in: serde_json::Value = serde_json::from_str(include_str!(
            "../../../../frontend/lib/openflare/attack-rule-catalog.generated.json"
        ))
        .unwrap();
        assert_eq!(checked_in, attack_rule_catalog().unwrap());
    }

    #[test]
    fn lighter_profiles_block_real_attacks_and_avoid_keyword_false_positives() {
        let mut pool = EnginePool::default();
        let mut headers = HeaderMap::new();
        headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));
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

        // Ordinary English prose, UI markup, and non-attack JSON must not trigger Essential/Balanced.
        for body in [
            br#"{"message":"Where is the order from and what is in the package?"}"#.as_slice(),
            br#"{"note":"We should act as admin from home before the HTTP/2 rollout"}"#.as_slice(),
            br#"{"ui":"<img src=logo.png>","cmd":"Get-Date","path":"/bin/assets/app.js"}"#.as_slice(),
        ] {
            let clean = RequestContext {
                method: "POST".into(),
                host: "example.test".into(),
                authority: "example.test".into(),
                path: "/v1/notes".into(),
                body: body.to_vec(),
                ..RequestContext::default()
            };
            for detector in [&essential, &balanced] {
                let res = detector.inspect(&clean, &headers, Version::HTTP_2, true).unwrap();
                assert!(
                    res.matches.is_empty(),
                    "unexpected FP on lighter profile for {:?}: {:?}",
                    String::from_utf8_lossy(body),
                    res.matches
                );
            }
        }
        let mut text_headers = HeaderMap::new();
        text_headers.insert(CONTENT_TYPE, HeaderValue::from_static("text/plain"));
        let truncated_text = RequestContext {
            method: "POST".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            path: "/v1/notes".into(),
            body: b"Summary line.\n".repeat(4682)[..MAX_DECOMPRESSED_BODY_BYTES].to_vec(),
            ..RequestContext::default()
        };
        for detector in [&essential, &balanced] {
            let res = detector
                .inspect(&truncated_text, &text_headers, Version::HTTP_2, true)
                .unwrap();
            assert!(
                res.matches.is_empty(),
                "unexpected FP on multi-line text/plain for lighter profile: {:?}",
                res.matches
            );
        }

        // Essential itself detects real SQLi, XSS, shell RCE, backslash traversal, SSTI, and SSRF.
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
            let req = RequestContext {
                method: "GET".into(),
                host: "example.test".into(),
                authority: "example.test".into(),
                path: "/search".into(),
                query: query.into(),
                ..RequestContext::default()
            };
            let res = essential
                .inspect(&req, &HeaderMap::new(), Version::HTTP_2, true)
                .unwrap();
            assert!(
                res.blocked && res.matches.iter().any(|rule| rule.category == expected_cat),
                "essential failed to block {expected_cat} ({query}): {res:?}"
            );
        }

        // Strict catches noisy heuristics (e.g., 942360 / 932160) while Observe keeps score 0.
        let strict_only_req = RequestContext {
            method: "POST".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            path: "/v1/notes".into(),
            body: br#"{"note":"act as admin from home"}"#.to_vec(),
            ..RequestContext::default()
        };
        let strict_res = strict
            .inspect(&strict_only_req, &headers, Version::HTTP_2, true)
            .unwrap();
        assert!(strict_res.blocked && strict_res.matches.iter().any(|rule| rule.id == 942360));
        let obs_res = observe
            .inspect(&strict_only_req, &headers, Version::HTTP_2, true)
            .unwrap();
        assert!(!obs_res.blocked && obs_res.score == 0);
        assert!(obs_res
            .matches
            .iter()
            .any(|rule| rule.id == 942360 && rule.level == "observe"));
    }

    #[test]
    fn anomaly_scoring_correlates_signals_and_isolates_observe_rules() {
        let mut pool = EnginePool::default();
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
        let request = RequestContext {
            method: "GET".into(),
            path: "/fixture".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            query: "id=1'%20OR%20'1'%3D'1".into(),
            ..RequestContext::default()
        };

        // Observe-only SQLi adds 0 blocking score; valid Range header passes clean.
        let mut headers = HeaderMap::new();
        headers.insert("range", HeaderValue::from_static("bytes=0-9"));
        let obs_only = detector
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap();
        assert!(!obs_only.blocked);
        assert_eq!(obs_only.score, 0);
        assert!(obs_only.matches.iter().any(|rule| rule.level == "observe"));

        // Single WARNING (920190, score 3) stays non-blocking even alongside an Observe CRITICAL hit.
        headers.insert("range", HeaderValue::from_static("bytes=9-0"));
        let single_warning = detector
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap();
        assert!(!single_warning.blocked);
        assert_eq!(single_warning.score, 3);
        assert_eq!(single_warning.matches.first().map(|r| r.id), Some(920190));

        // Correlating two WARNING rules (920190 + 920660 = 6 >= 5) reaches the blocking threshold.
        headers.insert("request-range", HeaderValue::from_static("bytes=0-1"));
        let correlated = detector
            .inspect(&request, &headers, Version::HTTP_2, true)
            .unwrap();
        assert!(correlated.blocked);
        assert_eq!(correlated.score, 6);
        assert!(correlated.matches.iter().any(|r| r.id == 920190));
        assert!(correlated.matches.iter().any(|r| r.id == 920660));
    }

    #[test]
    fn retired_categories_and_rule_ids_remain_backward_compatible() {
        let mut pool = EnginePool::default();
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
                    (11151, RuleOverride::Observe),
                ]),
            )
            .unwrap();
        assert!(detector.active());
        assert!(detector.can_block());

        // Legacy security_check JSON containing removed `xxe` deserializes without error.
        let legacy: LegacyConfig =
            serde_json::from_str(r#"{"xxe":true,"sql_injection":true}"#).unwrap();
        assert_eq!(
            legacy.levels(),
            HashMap::from([("sql_injection".into(), Level::Strict)])
        );

        // Truly unknown category still fails compilation.
        assert!(pool
            .compile(
                None,
                HashMap::from([("not_a_real_category".into(), Level::Essential)]),
                Default::default(),
            )
            .is_err());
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
                ]),
                BTreeMap::from([(934180, RuleOverride::Enabled)]),
            )
            .unwrap();
        assert!(mixed.can_block());

        let mut headers = HeaderMap::new();
        headers.insert("range", HeaderValue::from_static("bytes=9-0"));
        let header_request = RequestContext {
            method: "POST".into(),
            path: "/v1/chat/completions".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            ..RequestContext::default()
        };
        let header_result = mixed
            .inspect_headers(&header_request, &headers, Version::HTTP_2, true)
            .unwrap();
        assert!(!header_result.blocked);
        assert_eq!(header_result.score, 3);
        assert!(header_result.matches.iter().any(|rule| rule.id == 920190));

        // Phase 1 CRITICAL rule (920170 GET with body Content-Length) blocks at threshold >= 5.
        let mut get_body_headers = HeaderMap::new();
        get_body_headers.insert(http::header::CONTENT_LENGTH, HeaderValue::from_static("12"));
        let get_body_req = RequestContext {
            method: "GET".into(),
            ..header_request.clone()
        };
        let get_body_res = mixed
            .inspect_headers(&get_body_req, &get_body_headers, Version::HTTP_11, true)
            .unwrap();
        assert!(get_body_res.blocked && get_body_res.score >= 5);
        assert!(get_body_res.matches.iter().any(|rule| rule.id == 920170));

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
            .matches
            .is_empty());

        // Attack payload inside an inspected 64 KiB XML prefix still triggers detection.
        let mut xml_headers = HeaderMap::new();
        xml_headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/xml"));
        let mut xml_prefix = br#"<root><note>{% sample %}</note><pad>"#.to_vec();
        xml_prefix.resize(64 * 1024, b'x');
        let xml_req = RequestContext {
            body: xml_prefix,
            ..truncated_req.clone()
        };
        assert!(mixed
            .inspect(&xml_req, &xml_headers, Version::HTTP_11, true)
            .unwrap()
            .blocked);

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
            .matches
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
            let result = strict
                .inspect_headers(&req, &empty, Version::HTTP_2, true)
                .unwrap();
            assert!(
                result.blocked && result.matches.iter().any(|rule| rule.level == "strict"),
                "expected Phase 2 block for query {query}, got {result:?}"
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
        let cookie_result = strict
            .inspect_headers(&cookie_req, &cookie_headers, Version::HTTP_2, true)
            .unwrap();
        assert!(
            cookie_result.blocked
                && cookie_result
                    .matches
                    .iter()
                    .any(|rule| rule.level == "strict"),
            "expected Phase 2 cookie block, got {cookie_result:?}"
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
                .unwrap()
                .matches;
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
                .unwrap()
                .matches;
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
                .unwrap()
                .matches;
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
            .matches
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
            .unwrap()
            .matches;
        assert!(matches.iter().any(|rule| rule.id == 934180));
    }

    #[test]
    fn binary_content_types_skip_body_without_disabling_header_or_text_checks() {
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

        let binary_payload =
            b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\xff\xfe\xfd&k=v\x00tail".to_vec();
        for content_type in [
            "application/octet-stream",
            "application/octet-stream; charset=binary",
            "image/png",
            "video/mp4",
            "audio/mpeg",
            "application/pdf",
            "application/zip",
            "application/grpc",
            "application/grpc+proto",
            "application/x-protobuf",
            "application/wasm",
        ] {
            let mut headers = HeaderMap::new();
            headers.insert(CONTENT_TYPE, HeaderValue::from_str(content_type).unwrap());
            let clean = RequestContext {
                method: "POST".into(),
                host: "example.test".into(),
                authority: "example.test".into(),
                path: "/upload".into(),
                body: binary_payload.clone(),
                ..RequestContext::default()
            };
            let matches = strict
                .inspect(&clean, &headers, Version::HTTP_2, true)
                .unwrap()
                .matches;
            assert!(
                matches.is_empty(),
                "binary Content-Type {content_type} should not trip body rules: {matches:?}"
            );

            // Header / query protections must remain active on binary uploads.
            let bad_query = RequestContext {
                query: "q=1'%20UNION%20SELECT%201,2--".into(),
                ..clean
            };
            let query_matches = strict
                .inspect(&bad_query, &headers, Version::HTTP_2, true)
                .unwrap()
                .matches;
            assert!(
                query_matches.iter().any(|rule| rule.level == "strict"),
                "query injection must still be caught for {content_type}"
            );
        }

        // Structured XML/JSON subtypes such as image/svg+xml and application/problem+json stay inspected.
        for (content_type, payload) in [
            (
                "image/svg+xml",
                br#"<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>"#.to_vec(),
            ),
            (
                "application/problem+json",
                br#"{"template":"{% sample %}"}"#.to_vec(),
            ),
        ] {
            let mut headers = HeaderMap::new();
            headers.insert(CONTENT_TYPE, HeaderValue::from_static(content_type));
            let req = RequestContext {
                method: "POST".into(),
                host: "example.test".into(),
                authority: "example.test".into(),
                path: "/upload".into(),
                body: payload,
                ..RequestContext::default()
            };
            let matches = strict
                .inspect(&req, &headers, Version::HTTP_2, true)
                .unwrap()
                .matches;
            assert!(
                !matches.is_empty(),
                "{content_type} must remain body-inspected"
            );
        }

        // Conflicting / duplicate Content-Type headers must never bypass body inspection.
        let mut duplicate = HeaderMap::new();
        duplicate.append(
            CONTENT_TYPE,
            HeaderValue::from_static("application/octet-stream"),
        );
        duplicate.append(
            CONTENT_TYPE,
            HeaderValue::from_static("application/x-www-form-urlencoded"),
        );
        let bypass_attempt = RequestContext {
            method: "POST".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            path: "/form".into(),
            body: b"template=%7B%25%20sample%20%25%7D".to_vec(),
            ..RequestContext::default()
        };
        assert!(!strict
            .inspect(&bypass_attempt, &duplicate, Version::HTTP_11, true)
            .unwrap()
            .matches
            .is_empty());

        // Missing Content-Type allows binary payloads, handles truncated UTF-8 safely, and blocks UTF-8 attacks.
        let no_ct = HeaderMap::new();
        let no_ct_binary = RequestContext {
            body: binary_payload,
            ..bypass_attempt.clone()
        };
        assert!(strict
            .inspect(&no_ct_binary, &no_ct, Version::HTTP_2, true)
            .unwrap()
            .matches
            .is_empty());

        // Valid UTF-8 text truncated mid-multibyte sequence at 64 KiB must still be inspected, not skipped.
        let mut truncated_utf8 = b"template=%7B%25%20sample%20%25%7D&text=".to_vec();
        while truncated_utf8.len() + 3 <= 64 * 1024 {
            truncated_utf8.extend_from_slice("中".as_bytes());
        }
        truncated_utf8.extend_from_slice(&"中".as_bytes()[..2]);
        let truncated_utf8_req = RequestContext {
            body: truncated_utf8,
            ..bypass_attempt.clone()
        };
        assert!(strict
            .inspect(&truncated_utf8_req, &no_ct, Version::HTTP_2, true)
            .unwrap()
            .matches
            .iter()
            .any(|rule| rule.id == 934180));

        // Explicit urlencoded null byte must still be blocked by 920270.
        let mut form_headers = HeaderMap::new();
        form_headers.insert(
            CONTENT_TYPE,
            HeaderValue::from_static("application/x-www-form-urlencoded"),
        );
        let form_nul = RequestContext {
            body: b"name=alice%00admin".to_vec(),
            ..bypass_attempt
        };
        assert!(strict
            .inspect(&form_nul, &form_headers, Version::HTTP_11, true)
            .unwrap()
            .matches
            .iter()
            .any(|rule| rule.id == 920270));
    }

    #[test]
    fn inspect_all_body_formats_and_multipart_binary_uploads() {
        let balanced = EnginePool::default()
            .compile(
                None,
                CATEGORIES
                    .into_iter()
                    .map(|category| (category.into(), Level::Balanced))
                    .collect(),
                BTreeMap::from([(934180, RuleOverride::Enabled)]),
            )
            .unwrap();

        // Large multipart upload containing NUL bytes in the file part must be allowed.
        let boundary = "----OpenFlareBoundary9876";
        let mut mp_headers = HeaderMap::new();
        mp_headers.insert(
            CONTENT_TYPE,
            HeaderValue::from_str(&format!("multipart/form-data; boundary={boundary}")).unwrap(),
        );
        mp_headers.insert(
            http::header::TRANSFER_ENCODING,
            HeaderValue::from_static("chunked"),
        );
        let mut mp_clean = format!(
            "--{boundary}\r\nContent-Disposition: form-data; name=\"title\"\r\n\r\nQuarterly report\r\n\
             --{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"blob.bin\"\r\n\
             Content-Type: application/octet-stream\r\n\r\n"
        )
        .into_bytes();
        mp_clean.extend_from_slice(b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR");
        mp_clean.resize(64 * 1024, 0);
        let mp_req = RequestContext {
            method: "POST".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            path: "/files".into(),
            body: mp_clean,
            ..RequestContext::default()
        };
        let mp_clean_res = balanced
            .inspect(&mp_req, &mp_headers, Version::HTTP_11, true)
            .unwrap();
        assert!(
            mp_clean_res.matches.is_empty(),
            "clean multipart binary upload should not match rules: {:?}",
            mp_clean_res.matches
        );

        // Malicious multipart MIME charset header must be caught by CRS 922110.
        let mp_bad_charset = format!(
            "--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"note.txt\"\r\n\
             Content-Type: text/plain; charset=utf-7\r\n\r\nhello\r\n--{boundary}--\r\n"
        )
        .into_bytes();
        let mp_bad_charset_req = RequestContext {
            body: mp_bad_charset,
            ..mp_req.clone()
        };
        assert!(balanced
            .inspect(&mp_bad_charset_req, &mp_headers, Version::HTTP_11, true)
            .unwrap()
            .matches
            .iter()
            .any(|rule| rule.id == 922110));

        // Malicious text field inside multipart form must still be blocked.
        let mp_attack = format!(
            "--{boundary}\r\nContent-Disposition: form-data; name=\"template\"\r\n\r\n{{% sample %}}\r\n\
             --{boundary}--\r\n"
        )
        .into_bytes();
        let mp_attack_req = RequestContext {
            body: mp_attack,
            ..mp_req.clone()
        };
        assert!(balanced
            .inspect(&mp_attack_req, &mp_headers, Version::HTTP_11, true)
            .unwrap()
            .matches
            .iter()
            .any(|rule| rule.id == 934180));

        // Large truncated XML document without entity declaration passes cleanly.
        let mut xml_headers = HeaderMap::new();
        xml_headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/xml"));
        let mut large_xml = br#"<?xml version="1.0"?><doc><text>"#.to_vec();
        large_xml.resize(64 * 1024, b'x');
        let xml_req = RequestContext {
            body: large_xml,
            ..mp_req.clone()
        };
        assert!(balanced
            .inspect(&xml_req, &xml_headers, Version::HTTP_2, true)
            .unwrap()
            .matches
            .is_empty());

        // Clean plain-text prompt passes cleanly, while template injection is caught.
        let mut text_headers = HeaderMap::new();
        text_headers.insert(CONTENT_TYPE, HeaderValue::from_static("text/plain"));
        let text_clean = RequestContext {
            body: b"Summarize this quarterly deployment document cleanly.".to_vec(),
            ..mp_req.clone()
        };
        assert!(balanced
            .inspect(&text_clean, &text_headers, Version::HTTP_2, true)
            .unwrap()
            .matches
            .is_empty());
        let text_attack = RequestContext {
            body: b"template={% sample %}".to_vec(),
            ..mp_req
        };
        assert!(balanced
            .inspect(&text_attack, &text_headers, Version::HTTP_2, true)
            .unwrap()
            .matches
            .iter()
            .any(|rule| rule.id == 934180));
    }

    #[test]
    fn truncated_json_prefix_repair_prevents_oversized_json_attack_bypass() {
        let balanced = EnginePool::default()
            .compile(
                None,
                CATEGORIES
                    .into_iter()
                    .map(|category| (category.into(), Level::Balanced))
                    .collect(),
                BTreeMap::from([(934180, RuleOverride::Enabled)]),
            )
            .unwrap();
        let mut headers = HeaderMap::new();
        headers.insert(CONTENT_TYPE, HeaderValue::from_static("application/json"));

        // Attack in earlier field followed by truncated 64 KiB trailing padding must still trigger.
        let mut ssti_padded = br#"{"template":"{% sample %}","pad":""#.to_vec();
        ssti_padded.resize(64 * 1024, b'a');
        let ssti_req = RequestContext {
            method: "POST".into(),
            host: "example.test".into(),
            authority: "example.test".into(),
            path: "/v1/chat/completions".into(),
            body: ssti_padded,
            ..RequestContext::default()
        };
        assert!(balanced
            .inspect(&ssti_req, &headers, Version::HTTP_2, true)
            .unwrap()
            .matches
            .iter()
            .any(|rule| rule.id == 934180));

        // Cut inside an incomplete key, after ':', or inside a '\u12' escape still preserves earlier fields.
        for suffix in [
            br#","incomplete_k"#.as_slice(),
            br#","next":"#.as_slice(),
            br#","text":"abc\u12"#.as_slice(),
            br#","text":"abc\"#.as_slice(),
        ] {
            let mut body = br#"{"template":"{% sample %}""#.to_vec();
            body.extend_from_slice(suffix);
            let req = RequestContext {
                body,
                ..ssti_req.clone()
            };
            assert!(
                balanced
                    .inspect(&req, &headers, Version::HTTP_11, true)
                    .unwrap()
                    .matches
                    .iter()
                    .any(|rule| rule.id == 934180),
                "expected 934180 for truncated JSON suffix {suffix:?}"
            );
        }

        // Clean truncated UTF-8 JSON remains clean with no false positives.
        let mut clean_utf8 = r#"{"messages":[{"role":"user","content":"中文内容"#
            .as_bytes()
            .to_vec();
        while clean_utf8.len() + 3 <= 64 * 1024 {
            clean_utf8.extend_from_slice("测试".as_bytes());
        }
        clean_utf8.extend_from_slice(&"测".as_bytes()[..2]);
        let clean_req = RequestContext {
            body: clean_utf8,
            ..ssti_req
        };
        assert!(balanced
            .inspect(&clean_req, &headers, Version::HTTP_2, true)
            .unwrap()
            .matches
            .is_empty());
    }
}
