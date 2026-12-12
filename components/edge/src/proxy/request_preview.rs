//! Projection of already observed request data for the optional short-lived
//! attachment. Never copy the request target, raw HTTP message, or a prefix of
//! a partially observed body.
use crate::telemetry::detail::{BodyState, HeaderField, Projection};
use http::{header, HeaderMap};
use pingora_http::RequestHeader;
use serde_json::{Map, Value};

const MAX_HEADERS: usize = 128;
const MAX_HEADER_BYTES: usize = 16 * 1024;
const MAX_BODY_BYTES: usize = 8 * 1024;
const MAX_FIELD_BYTES: usize = 1024;
const OMITTED: &str = "[REDACTED]";

pub(super) fn capture(
    req: &RequestHeader,
    body: &[u8],
    has_body: bool,
    truncated: bool,
) -> Projection {
    let mut headers = Vec::new();
    let mut remaining = MAX_HEADER_BYTES;
    let mut headers_truncated = false;
    for (name, value) in &req.headers {
        let size = name.as_str().len() + value.len() + 4;
        if size > remaining || headers.len() == MAX_HEADERS {
            headers_truncated = true;
            break;
        }
        remaining -= size;
        let visible = value.to_str().ok().and_then(|s| header_value(name, s));
        headers.push(HeaderField {
            name: name.as_str().to_owned(),
            value: visible,
        });
    }
    let (body_state, body) = safe_body(&req.headers, body, has_body, truncated);
    Projection {
        headers,
        headers_truncated,
        body_state,
        body,
    }
}

// All observed names remain in HeaderMap iteration order, including
// repeated values. Custom fields and credentials have no value on the wire.
fn header_value(name: &header::HeaderName, value: &str) -> Option<String> {
    if value.len() > MAX_FIELD_BYTES {
        return None;
    }
    match *name {
        header::CONTENT_LENGTH => value.parse::<u64>().ok().map(|n| n.to_string()),
        header::CONTENT_TYPE => media_type(value).map(str::to_owned),
        header::ACCEPT_ENCODING | header::CONTENT_ENCODING | header::TRANSFER_ENCODING
            if value.split(',').all(|token| {
                matches!(
                    token.trim(),
                    "gzip" | "deflate" | "br" | "zstd" | "identity" | "chunked"
                )
            }) =>
        {
            Some(value.to_owned())
        }
        header::DNT if matches!(value, "0" | "1") => Some(value.to_owned()),
        _ => None,
    }
}

fn media_type(value: &str) -> Option<&'static str> {
    let main = value.split(';').next()?.trim();
    [
        "application/json",
        "application/x-www-form-urlencoded",
        "application/octet-stream",
        "multipart/form-data",
        "text/plain",
        "text/html",
        "application/problem+json",
    ]
    .into_iter()
    .find(|candidate| main.eq_ignore_ascii_case(candidate))
}

// Keep only a small typed set of operational parameters. Unknown field
// names, nested objects and arbitrary user text do not leave the node.
fn safe_field(key: &str, value: &Value) -> Option<String> {
    let raw = value
        .as_str()
        .map(str::to_owned)
        .or_else(|| value.as_u64().map(|n| n.to_string()))?;
    match key {
        "page" | "limit" | "offset" | "size" | "per_page" => raw
            .parse::<u32>()
            .ok()
            .filter(|v| *v <= 1_000_000)
            .map(|n| n.to_string()),
        "order" if matches!(raw.as_str(), "asc" | "desc") => Some(raw),
        "format" if matches!(raw.as_str(), "json" | "xml" | "csv" | "html") => Some(raw),
        _ => None,
    }
}

fn safe_body(
    headers: &HeaderMap,
    body: &[u8],
    has_body: bool,
    truncated: bool,
) -> (BodyState, Option<String>) {
    if truncated || body.len() > MAX_BODY_BYTES {
        return (BodyState::OverLimit, None);
    }
    if !has_body {
        return (BodyState::Absent, None);
    }
    if body.is_empty() {
        return (BodyState::NotObserved, None);
    }
    if headers.get_all(header::CONTENT_TYPE).iter().count() != 1
        || headers
            .get_all(header::CONTENT_ENCODING)
            .iter()
            .any(|v| !v.as_bytes().eq_ignore_ascii_case(b"identity"))
        || std::str::from_utf8(body).is_err()
    {
        return (BodyState::Withheld, None);
    }
    let kind = headers
        .get(header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .and_then(media_type);
    let mut fields = Map::new();
    let mut hidden = false;
    let mut keep = |k: &str, v: &Value| {
        if let Some(visible) = safe_field(k, v) {
            fields.insert(k.to_owned(), Value::String(visible));
        } else {
            hidden = true;
        }
    };
    match kind {
        Some("application/json" | "application/problem+json") => {
            let Ok(Value::Object(values)) = serde_json::from_slice::<Value>(body) else {
                return (BodyState::Withheld, None);
            };
            for (k, v) in &values {
                keep(k, v)
            }
        }
        Some("application/x-www-form-urlencoded") => {
            for (k, v) in url::form_urlencoded::parse(body) {
                keep(k.as_ref(), &Value::String(v.into_owned()))
            }
        }
        _ => return (BodyState::Withheld, None),
    }
    if fields.is_empty() {
        return (BodyState::Withheld, None);
    }
    if hidden {
        fields.insert("_omitted".to_owned(), Value::String(OMITTED.to_owned()));
    }
    (
        BodyState::Projected,
        Some(Value::Object(fields).to_string()),
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn retains_repeated_header_names_and_only_typed_values() {
        let mut request = RequestHeader::build("POST", b"/sample?name=PRIVATE", None).unwrap();
        request.append_header("cookie", "a=PRIVATE").unwrap();
        request.append_header("cookie", "b=PRIVATE").unwrap();
        request.insert_header("x-unlisted", "PRIVATE").unwrap();
        request
            .insert_header(header::CONTENT_TYPE, "application/json; charset=utf-8")
            .unwrap();
        let view = capture(
            &request,
            br#"{"page":3,"other":{"value":"PRIVATE"},"format":"json"}"#,
            true,
            false,
        );
        assert_eq!(
            view.headers
                .iter()
                .filter(|h| h.name == "cookie" && h.value.is_none())
                .count(),
            2
        );
        assert_eq!(view.body_state, BodyState::Projected);
        assert!(view.body.as_deref().unwrap().contains(r#""page":"3""#));
        let encoded = serde_json::to_string(&view).unwrap();
        assert!(!encoded.contains("PRIVATE"));
        assert!(encoded.contains("[REDACTED]"));
    }

    #[test]
    fn exact_body_budget_accepts_only_unambiguous_typed_input() {
        let mut request = RequestHeader::build("POST", b"/sample", None).unwrap();
        request
            .insert_header(header::CONTENT_TYPE, "application/json")
            .unwrap();
        let mut data = br#"{"page":2}"#.to_vec();
        data.resize(MAX_BODY_BYTES, b' ');
        assert_eq!(
            capture(&request, &data, true, false).body_state,
            BodyState::Projected
        );
        data[0] = 0xff;
        assert_eq!(
            capture(&request, &data, true, false).body_state,
            BodyState::Withheld
        );
        data[0] = b'{';
        request
            .append_header(header::CONTENT_TYPE, "application/json")
            .unwrap();
        assert_eq!(
            capture(&request, &data, true, false).body_state,
            BodyState::Withheld
        );
    }

    #[test]
    fn omits_unobserved_unsupported_or_partial_data() {
        let mut request = RequestHeader::build("POST", b"/sample", None).unwrap();
        request
            .insert_header(header::CONTENT_TYPE, "application/x-www-form-urlencoded")
            .unwrap();
        let form = b"offset=8&password=PRIVATE";
        let safe = capture(&request, form, true, false);
        assert_eq!(safe.body_state, BodyState::Projected);
        assert!(!safe.body.unwrap().contains("PRIVATE"));
        assert_eq!(
            capture(&request, &[], false, false).body_state,
            BodyState::Absent
        );
        assert_eq!(
            capture(&request, &[], true, false).body_state,
            BodyState::NotObserved
        );
        assert_eq!(
            capture(&request, form, true, true).body_state,
            BodyState::OverLimit
        );
        assert_eq!(
            capture(&request, &vec![b'a'; MAX_BODY_BYTES + 1], true, false).body_state,
            BodyState::OverLimit
        );
        request
            .insert_header(header::CONTENT_ENCODING, "gzip")
            .unwrap();
        assert_eq!(
            capture(&request, form, true, false).body_state,
            BodyState::Withheld
        );
        request
            .insert_header("x-bounded", "x".repeat(MAX_HEADER_BYTES))
            .unwrap();
        assert!(capture(&request, form, true, false).headers_truncated);
    }
}
