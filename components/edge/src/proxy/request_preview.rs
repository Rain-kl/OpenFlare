//! Unredacted, bounded capture of already observed request data for the
//! optional short-lived attachment. Never blocks to read an unobserved body.
use crate::telemetry::detail::{BodyState, HeaderField, Projection};
use base64::Engine as _;
use pingora_http::RequestHeader;

const MAX_QUERY_BYTES: usize = 16 * 1024;
const MAX_HEADERS: usize = 128;
const MAX_HEADER_BYTES: usize = 24 * 1024;
const MAX_BODY_BYTES: usize = 64 * 1024;
const MAX_PROJECTION_JSON_BYTES: usize = 96_000;

pub(super) fn capture(
    req: &RequestHeader,
    body: &[u8],
    has_body: bool,
    truncated: bool,
) -> Projection {
    let (query, query_truncated) = capture_query(req.uri.query());
    let (headers, headers_truncated) = capture_headers(req);
    let (body_state, raw_body, body_encoding, body_truncated) =
        capture_body(body, has_body, truncated);

    let mut projection = Projection {
        query,
        query_truncated,
        headers,
        headers_truncated,
        body_state,
        body: raw_body
            .as_ref()
            .map(|slice| encode_body_slice(slice, body_encoding)),
        body_encoding,
        body_truncated,
    };
    fit_projection_budget(&mut projection, raw_body);
    projection
}

fn capture_query(query: Option<&str>) -> (Option<String>, bool) {
    let Some(query) = query.filter(|q| !q.is_empty()) else {
        return (None, false);
    };
    if query.len() <= MAX_QUERY_BYTES {
        return (Some(query.to_owned()), false);
    }
    let end = query.floor_char_boundary(MAX_QUERY_BYTES);
    (Some(query[..end].to_owned()), true)
}

// Keep all observed headers in HeaderMap iteration order without redacting or
// filtering any header name or value.
fn capture_headers(req: &RequestHeader) -> (Vec<HeaderField>, bool) {
    let mut headers = Vec::new();
    let mut remaining = MAX_HEADER_BYTES;
    let mut headers_truncated = false;
    for (name, value) in &req.headers {
        let name_str = name.as_str();
        if headers.len() == MAX_HEADERS || remaining <= name_str.len() + 4 {
            headers_truncated = true;
            break;
        }
        let val_str = String::from_utf8_lossy(value.as_bytes());
        let size = name_str.len() + val_str.len() + 4;
        if size > remaining {
            let budget = remaining - name_str.len() - 4;
            let prefix_len = val_str.floor_char_boundary(budget);
            headers.push(HeaderField {
                name: name_str.to_owned(),
                value: Some(val_str[..prefix_len].to_owned()),
            });
            headers_truncated = true;
            break;
        }
        remaining -= size;
        headers.push(HeaderField {
            name: name_str.to_owned(),
            value: Some(val_str.into_owned()),
        });
    }
    (headers, headers_truncated)
}

fn capture_body<'a>(
    body: &'a [u8],
    has_body: bool,
    truncated: bool,
) -> (BodyState, Option<&'a [u8]>, Option<&'static str>, bool) {
    if !has_body && body.is_empty() {
        return (BodyState::Absent, None, None, false);
    }
    if body.is_empty() {
        if truncated {
            return (BodyState::OverLimit, None, None, true);
        }
        return (BodyState::NotObserved, None, None, false);
    }
    let body_truncated = truncated || body.len() > MAX_BODY_BYTES;
    let slice = &body[..body.len().min(MAX_BODY_BYTES)];
    match std::str::from_utf8(slice) {
        Ok(_) => (BodyState::Projected, Some(slice), None, body_truncated),
        Err(err) if body_truncated && err.error_len().is_none() && err.valid_up_to() > 0 => (
            BodyState::Projected,
            Some(&slice[..err.valid_up_to()]),
            None,
            true,
        ),
        Err(_) => (
            BodyState::Projected,
            Some(slice),
            Some("base64"),
            body_truncated,
        ),
    }
}

fn encode_body_slice(slice: &[u8], encoding: Option<&'static str>) -> String {
    if encoding == Some("base64") {
        base64::engine::general_purpose::STANDARD.encode(slice)
    } else {
        // UTF-8 validity was checked in capture_body and any trim respects UTF-8 boundaries.
        String::from_utf8_lossy(slice).into_owned()
    }
}

fn encoded_len(projection: &Projection) -> usize {
    serde_json::to_vec(projection).map_or(usize::MAX, |v| v.len())
}

fn fit_projection_budget(projection: &mut Projection, raw_body: Option<&[u8]>) {
    if encoded_len(projection) <= MAX_PROJECTION_JSON_BYTES {
        return;
    }
    if let Some(raw) = raw_body {
        let mut lo = 0_usize;
        let mut hi = raw.len();
        while lo < hi {
            let mid = lo + (hi - lo).div_ceil(2);
            let candidate = trim_raw_slice(&raw[..mid], projection.body_encoding);
            projection.body = Some(encode_body_slice(candidate, projection.body_encoding));
            if encoded_len(projection) <= MAX_PROJECTION_JSON_BYTES {
                lo = mid;
            } else {
                hi = mid - 1;
            }
        }
        if lo == 0 {
            projection.body = None;
            projection.body_state = BodyState::OverLimit;
            projection.body_encoding = None;
            projection.body_truncated = true;
        } else {
            let candidate = trim_raw_slice(&raw[..lo], projection.body_encoding);
            projection.body = Some(encode_body_slice(candidate, projection.body_encoding));
            projection.body_truncated = true;
        }
    }
    while encoded_len(projection) > MAX_PROJECTION_JSON_BYTES && !projection.headers.is_empty() {
        projection.headers.pop();
        projection.headers_truncated = true;
    }
    if encoded_len(projection) > MAX_PROJECTION_JSON_BYTES {
        if let Some(ref query) = projection.query {
            let mut lo = 0_usize;
            let mut hi = query.len();
            let orig = query.clone();
            while lo < hi {
                let mid = lo + (hi - lo).div_ceil(2);
                let end = orig.floor_char_boundary(mid);
                projection.query = Some(orig[..end].to_owned());
                if encoded_len(projection) <= MAX_PROJECTION_JSON_BYTES {
                    lo = mid;
                } else {
                    hi = mid - 1;
                }
            }
            let end = orig.floor_char_boundary(lo);
            projection.query = if end == 0 {
                None
            } else {
                Some(orig[..end].to_owned())
            };
            projection.query_truncated = true;
        }
    }
}

fn trim_raw_slice<'a>(slice: &'a [u8], encoding: Option<&'static str>) -> &'a [u8] {
    if encoding == Some("base64") {
        return slice;
    }
    match std::str::from_utf8(slice) {
        Ok(_) => slice,
        Err(err) => &slice[..err.valid_up_to()],
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use http::header;

    #[test]
    fn retains_query_repeated_headers_and_arbitrary_bodies_without_redaction() {
        let mut request =
            RequestHeader::build("POST", b"/sample?token=SECRET_Q&id=1%20OR%201=1", None).unwrap();
        request.append_header("cookie", "sid=SECRET_A").unwrap();
        request.append_header("cookie", "csrf=SECRET_B").unwrap();
        request
            .insert_header("authorization", "Bearer SECRET_JWT")
            .unwrap();
        request.insert_header("x-unlisted", "CUSTOM_VALUE").unwrap();
        request
            .insert_header(header::CONTENT_TYPE, "application/json; charset=utf-8")
            .unwrap();
        let long_origin = format!("https://{}.example.test", "a".repeat(1500));
        request.insert_header("origin", &long_origin).unwrap();

        let raw_body =
            br#"{"username":"admin","password":"SECRET_PASSWORD","payload":"' OR 1=1--"}"#;
        let view = capture(&request, raw_body, true, false);
        assert_eq!(
            view.query.as_deref(),
            Some("token=SECRET_Q&id=1%20OR%201=1")
        );
        assert!(!view.query_truncated);
        assert_eq!(
            view.headers
                .iter()
                .filter(|h| h.name == "cookie")
                .filter_map(|h| h.value.as_deref())
                .collect::<Vec<_>>(),
            vec!["sid=SECRET_A", "csrf=SECRET_B"]
        );
        assert!(view
            .headers
            .iter()
            .any(|h| h.name == "authorization" && h.value.as_deref() == Some("Bearer SECRET_JWT")));
        assert!(view
            .headers
            .iter()
            .any(|h| h.name == "origin" && h.value.as_deref() == Some(long_origin.as_str())));
        assert_eq!(view.body_state, BodyState::Projected);
        assert_eq!(view.body_encoding, None);
        assert!(!view.body_truncated);
        assert_eq!(
            view.body.as_deref(),
            Some(std::str::from_utf8(raw_body).unwrap())
        );
        let encoded = serde_json::to_string(&view).unwrap();
        assert!(!encoded.contains("[REDACTED]"));
    }

    #[test]
    fn preserves_arbitrary_media_types_binary_and_truncated_prefixes_within_budget() {
        let mut request = RequestHeader::build("POST", b"/upload", None).unwrap();
        request
            .insert_header(header::CONTENT_TYPE, "text/xml")
            .unwrap();
        let xml = b"<root><secret>VALUE</secret></root>";
        let xml_view = capture(&request, xml, true, false);
        assert_eq!(xml_view.body_state, BodyState::Projected);
        assert_eq!(
            xml_view.body.as_deref(),
            Some("<root><secret>VALUE</secret></root>")
        );

        assert_eq!(
            capture(&request, &[], false, false).body_state,
            BodyState::Absent
        );
        assert_eq!(
            capture(&request, &[], true, false).body_state,
            BodyState::NotObserved
        );

        let oversized = vec![b'"'; MAX_BODY_BYTES];
        let over_view = capture(&request, &oversized, true, true);
        assert_eq!(over_view.body_state, BodyState::Projected);
        assert!(over_view.body_truncated);
        assert!(over_view.body.as_ref().is_some_and(|b| !b.is_empty()));
        assert!(serde_json::to_vec(&over_view).unwrap().len() <= MAX_PROJECTION_JSON_BYTES);

        request
            .insert_header(header::CONTENT_ENCODING, "gzip")
            .unwrap();
        let binary = [0x1f_u8, 0x8b, 0x08, 0x00, 0xff, 0x00, 0x01];
        let bin_view = capture(&request, &binary, true, false);
        assert_eq!(bin_view.body_state, BodyState::Projected);
        assert_eq!(bin_view.body_encoding, Some("base64"));
        assert_eq!(
            base64::engine::general_purpose::STANDARD
                .decode(bin_view.body.as_deref().unwrap())
                .unwrap(),
            binary
        );

        request
            .insert_header("x-bounded", "x".repeat(MAX_HEADER_BYTES + 200))
            .unwrap();
        let truncated_headers = capture(&request, b"ok", true, false);
        assert!(truncated_headers.headers_truncated);
        assert!(truncated_headers
            .headers
            .iter()
            .any(|h| h.name == "x-bounded" && h.value.as_ref().is_some_and(|v| !v.is_empty())));
    }
}
