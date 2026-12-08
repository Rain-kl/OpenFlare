use crate::policy::WafRequestPreview;
use pingora_http::RequestHeader;

pub(super) fn capture(req: &RequestHeader, body: &[u8], has_body: bool) -> WafRequestPreview {
    openflare_security::audit::capture_request_preview(
        &req.method,
        &req.uri,
        req.version,
        &req.headers,
        body,
        has_body,
    )
}

#[cfg(test)]
mod tests {
    use super::capture;
    use http::header::{CONTENT_ENCODING, CONTENT_TYPE};
    use pingora_http::RequestHeader;

    const MAX_PREVIEW_BYTES: usize = 8 * 1024;

    #[test]
    fn captures_and_redacts_text_omits_binary_and_compressed_and_truncates_large_bodies() {
        let mut req = RequestHeader::build("POST", b"/v1/chat?api_key=secret-q", None).unwrap();
        req.insert_header(CONTENT_TYPE, "application/problem+json")
            .unwrap();
        let preview = capture(
            &req,
            br#"{"password":"top-secret","message":"hello"}"#,
            true,
        );
        assert!(!preview.body_omitted);
        assert!(!preview.truncated);
        assert!(preview.message.contains("api_key=[REDACTED]"));
        assert!(preview.message.contains("\"password\":\"[REDACTED]\""));

        let mut bin_req = RequestHeader::build("POST", b"/upload", None).unwrap();
        bin_req
            .insert_header(CONTENT_TYPE, "application/octet-stream")
            .unwrap();
        let bin_preview = capture(&bin_req, b"\x89PNG\r\n\x1a\n\x00\x00", true);
        assert!(bin_preview.body_omitted);
        assert!(!bin_preview.truncated);

        let mut gz_req = RequestHeader::build("POST", b"/v1/chat", None).unwrap();
        gz_req
            .insert_header(CONTENT_TYPE, "application/json")
            .unwrap();
        gz_req.insert_header(CONTENT_ENCODING, "gzip").unwrap();
        let gz_preview = capture(&gz_req, b"\x1f\x8b\x08\x00", true);
        assert!(gz_preview.body_omitted);

        let big = serde_json::json!({ "message": "a".repeat(12 * 1024) })
            .to_string()
            .into_bytes();
        let big_preview = capture(&req, &big, true);
        assert!(big_preview.truncated);
        assert!(!big_preview.body_omitted);
        assert!(big_preview.message.len() <= MAX_PREVIEW_BYTES);
    }
}
