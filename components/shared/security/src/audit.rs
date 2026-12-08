//! Structured security audit records and redacted HTTP request previews (§11.5).

use http::{header, HeaderMap, Method, Uri, Version};
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::borrow::Cow;
use std::fmt::Write as _;

const MAX_PREVIEW_BYTES: usize = 8 * 1024;
const REDACTED: &str = "[REDACTED]";

/// Matched rule summary included in security audits and access logs.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RuleMatch {
    pub id: u32,
    pub category: String,
    pub message: String,
    pub level: String,
}

/// Non-zero SCEF correlation family contribution recorded in an audit (§11.5).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct FamilyContribution {
    pub family_id: String,
    pub units: u64,
}

/// Bounded, credential-redacted HTTP request reconstruction for attack-log inspection.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct RequestPreview {
    pub message: String,
    pub truncated: bool,
    pub body_omitted: bool,
}

/// Complete §11.5 SCEF v2.1 audit payload produced by policy evaluation.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct SecurityAudit {
    pub snapshot_id: String,
    pub policy_id: String,
    pub scale_id: String,
    pub inspection_status: String,
    pub calibration_status: String,
    pub raw_units: u64,
    pub raw_block_boundary: u64,
    pub protection_contract_version: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub protected_patterns_matched: Vec<String>,
    pub inspection_capability: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub inspection_failure_reason: Option<String>,
    pub decision_branch: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub display_score: Option<f64>,
    pub max_evidence_weight: u64,
    pub group_count: u32,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub family_contributions: Vec<FamilyContribution>,
    pub candidate_decision: String,
    pub actual_action: String,
    pub decision_reason: String,
    pub score_complete: bool,
}

impl SecurityAudit {
    /// Estimates heap allocation bytes owned by this audit struct for bounded spool admission.
    pub fn heap_bytes(&self) -> usize {
        self.snapshot_id.capacity()
            + self.policy_id.capacity()
            + self.scale_id.capacity()
            + self.inspection_status.capacity()
            + self.calibration_status.capacity()
            + self.protection_contract_version.capacity()
            + self.inspection_capability.capacity()
            + self
                .inspection_failure_reason
                .as_ref()
                .map_or(0, String::capacity)
            + self.decision_branch.capacity()
            + self.candidate_decision.capacity()
            + self.actual_action.capacity()
            + self.decision_reason.capacity()
            + self.protected_patterns_matched.capacity() * std::mem::size_of::<String>()
            + self
                .protected_patterns_matched
                .iter()
                .map(String::capacity)
                .sum::<usize>()
            + self.family_contributions.capacity() * std::mem::size_of::<FamilyContribution>()
            + self
                .family_contributions
                .iter()
                .map(|c| c.family_id.capacity())
                .sum::<usize>()
    }
}

/// Captures a bounded HTTP request preview while redacting sensitive query, header, and body secrets.
pub fn capture_request_preview(
    method: &Method,
    uri: &Uri,
    version: Version,
    headers: &HeaderMap,
    body: &[u8],
    has_body: bool,
) -> RequestPreview {
    let target = uri.path_and_query().map_or_else(
        || uri.authority().map_or("/", |authority| authority.as_str()),
        |target| target.as_str(),
    );
    let mut message = format!("{method} {} {version:?}\r\n", redact_target(target));
    // HTTP/2 carries the host in :authority instead of a Host header.
    if let Some(authority) = uri
        .authority()
        .filter(|_| !headers.contains_key(header::HOST))
    {
        let _ = write!(message, "host: {authority}\r\n");
    }
    for (name, value) in headers {
        let value = if sensitive_name(name.as_str().trim_start_matches("x-")) {
            Cow::Borrowed(REDACTED)
        } else if name == header::REFERER {
            redact_target(value.to_str().unwrap_or("[NON-TEXT]"))
        } else {
            Cow::Borrowed(value.to_str().unwrap_or("[NON-TEXT]"))
        };
        let _ = write!(message, "{name}: {value}\r\n");
    }
    message.push_str("\r\n");
    let body = text_body(headers, body);
    let body_omitted = has_body && body.is_none();
    if let Some(body) = body {
        message.push_str(&body);
    }
    let truncated = message.len() > MAX_PREVIEW_BYTES;
    if truncated {
        message.truncate(message.floor_char_boundary(MAX_PREVIEW_BYTES));
    }
    RequestPreview {
        message,
        truncated,
        body_omitted,
    }
}

fn redact_target(target: &str) -> Cow<'_, str> {
    let Some((path, query)) = target.split_once('?') else {
        return Cow::Borrowed(target);
    };
    match redact_parameters(query) {
        Cow::Borrowed(_) => Cow::Borrowed(target),
        Cow::Owned(query) => Cow::Owned(format!("{path}?{query}")),
    }
}

fn redact_parameters(input: &str) -> Cow<'_, str> {
    let mut result = String::new();
    let mut copied = 0;
    let mut end = 0;
    for pair in input.split_inclusive(['&', ';']) {
        let start = end;
        end += pair.len();
        let parameter = pair.trim_end_matches(['&', ';']);
        let Some((key, _)) = parameter.split_once('=') else {
            continue;
        };
        if url::form_urlencoded::parse(parameter.as_bytes())
            .next()
            .is_some_and(|(name, _)| sensitive_name(&name))
        {
            result.push_str(&input[copied..start + key.len() + 1]);
            result.push_str(REDACTED);
            copied = start + parameter.len();
        }
    }
    if copied == 0 {
        return Cow::Borrowed(input);
    }
    result.push_str(&input[copied..]);
    Cow::Owned(result)
}

fn text_body<'a>(headers: &HeaderMap, body: &'a [u8]) -> Option<Cow<'a, str>> {
    if body.is_empty()
        || headers
            .get_all(header::CONTENT_ENCODING)
            .iter()
            .any(|value| {
                !value
                    .to_str()
                    .is_ok_and(|value| value.trim().eq_ignore_ascii_case("identity"))
            })
    {
        return None;
    }
    let text = std::str::from_utf8(body).ok()?;
    if text
        .chars()
        .any(|ch| ch.is_control() && !matches!(ch, '\t' | '\r' | '\n'))
    {
        return None;
    }
    let media_type = headers
        .get(header::CONTENT_TYPE)?
        .to_str()
        .ok()?
        .split(';')
        .next()?
        .trim()
        .to_ascii_lowercase();
    match media_type.as_str() {
        "application/json" => redacted_json(text),
        "application/x-www-form-urlencoded" | "text/plain" => Some(redact_parameters(text)),
        media_type if media_type.ends_with("+json") => redacted_json(text),
        _ => None,
    }
}

fn redacted_json(text: &str) -> Option<Cow<'_, str>> {
    let mut value = serde_json::from_str(text).ok()?;
    redact_json_value(&mut value);
    serde_json::to_string(&value).ok().map(Cow::Owned)
}

fn redact_json_value(value: &mut Value) {
    match value {
        Value::Object(fields) => {
            for (key, value) in fields {
                if sensitive_name(key) {
                    *value = Value::String(REDACTED.into());
                } else {
                    redact_json_value(value);
                }
            }
        }
        Value::Array(items) => items.iter_mut().for_each(redact_json_value),
        _ => {}
    }
}

fn sensitive_name(name: &str) -> bool {
    name.split(['[', ']']).any(|part| {
        let normalized = part.trim().to_ascii_lowercase().replace(['-', '_'], "");
        matches!(
            normalized.as_str(),
            "authorization"
                | "proxyauthorization"
                | "cookie"
                | "setcookie"
                | "password"
                | "passwd"
                | "pwd"
                | "secret"
                | "auth"
                | "session"
                | "sessionid"
                | "csrf"
        ) || ["token", "apikey", "secret", "signature"]
            .iter()
            .any(|suffix| normalized.ends_with(suffix))
    })
}
