//! Request-body bounded decompression, binary detection, and truncated prefix repair.

use std::{borrow::Cow, io::Read};

/// Maximum body prefix bytes inspected after bounded decompression (§10.3 / P0 parity).
pub const MAX_DECOMPRESSED_BODY_BYTES: usize = 64 * 1024;
/// Maximum stacked `Content-Encoding` layers decoded on the inspection path.
pub const MAX_CONTENT_ENCODINGS: usize = 2;

/// Outcome of preparing an HTTP request body for signature / anomaly inspection.
#[derive(Debug, Clone, Default)]
pub struct BodyPreparation<'a> {
    pub payload: Option<Cow<'a, [u8]>>,
    pub decompressed_truncated: bool,
    pub decompression_failed: bool,
    pub unsupported_encoding: bool,
    pub skipped_binary: bool,
    pub repaired_truncated: bool,
}

/// Prepares the request body according to headers, content type, and bounded decompression rules.
pub fn prepare_body<'a>(
    headers: &http::HeaderMap,
    raw_body: Option<&'a [u8]>,
    limit: usize,
    proxy_truncated: bool,
) -> BodyPreparation<'a> {
    let mut prep = BodyPreparation::default();
    if skips_body_for_content_type(headers) {
        if raw_body.is_some_and(|b| !b.is_empty()) {
            prep.skipped_binary = true;
        }
        return prep;
    }
    let Some(body) = raw_body.filter(|body| !body.is_empty()) else {
        return prep;
    };

    let mut inspected = decode_body_for_inspection(headers, body, limit, &mut prep);
    if inspected.len() > limit {
        prep.decompressed_truncated = true;
        match &mut inspected {
            Cow::Borrowed(slice) => inspected = Cow::Borrowed(&slice[..limit]),
            Cow::Owned(vec) => vec.truncate(limit),
        }
    }
    let truncated_input = proxy_truncated || prep.decompressed_truncated;
    if truncated_input {
        if is_json_content_type(headers) {
            if let Err(err) = serde_json::from_slice::<serde::de::IgnoredAny>(&inspected) {
                if err.is_eof() {
                    if let Some(repaired) = repair_truncated_json(&inspected) {
                        prep.repaired_truncated = true;
                        inspected = Cow::Owned(repaired);
                    }
                }
            }
        } else if is_xml_content_type(headers) {
            if let Some(repaired) = repair_truncated_xml(&inspected) {
                prep.repaired_truncated = true;
                inspected = Cow::Owned(repaired);
            }
        } else if is_plain_text_content_type(headers) {
            if let Some(trimmed) = trim_truncated_plain_text(&inspected) {
                prep.repaired_truncated = true;
                inspected = Cow::Owned(trimmed);
            }
        }
    }

    if has_no_content_type(headers) && is_binary_bytes(&inspected) {
        prep.skipped_binary = true;
        prep.payload = None;
        return prep;
    }

    prep.payload = Some(inspected);
    prep
}

/// Returns true for known binary or opaque media types whose bodies should not be scanned as text.
pub fn skips_body_for_content_type(headers: &http::HeaderMap) -> bool {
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

fn is_xml_content_type(headers: &http::HeaderMap) -> bool {
    let Some(media_type) = single_media_type(headers) else {
        return false;
    };
    media_type == "application/xml" || media_type == "text/xml" || media_type.ends_with("+xml")
}

fn is_plain_text_content_type(headers: &http::HeaderMap) -> bool {
    single_media_type(headers).as_deref() == Some("text/plain")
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

fn is_binary_bytes(bytes: &[u8]) -> bool {
    if bytes
        .iter()
        .any(|&b| (b < 0x20 && !matches!(b, b'\t' | b'\r' | b'\n')) || b == 0x7f)
    {
        return true;
    }
    matches!(std::str::from_utf8(bytes), Err(err) if err.error_len().is_some())
}

fn valid_utf8_prefix(bytes: &[u8]) -> Option<&[u8]> {
    let valid_len = match std::str::from_utf8(bytes) {
        Ok(_) => bytes.len(),
        Err(err) if err.error_len().is_none() => err.valid_up_to(),
        Err(_) => return None,
    };
    (!bytes[..valid_len].is_empty()).then_some(&bytes[..valid_len])
}

fn read_bounded(mut reader: impl Read, limit: usize) -> (Vec<u8>, bool, bool) {
    let mut out = Vec::new();
    let mut buf = [0u8; 4096];
    let probe_limit = limit.saturating_add(1);
    let mut failed = false;
    while out.len() < probe_limit {
        let remaining = probe_limit - out.len();
        let to_read = buf.len().min(remaining);
        match reader.read(&mut buf[..to_read]) {
            Ok(0) => break,
            Ok(n) => out.extend_from_slice(&buf[..n]),
            Err(err) if err.kind() == std::io::ErrorKind::Interrupted => continue,
            Err(_) => {
                failed = true;
                break;
            }
        }
    }
    let truncated = out.len() > limit;
    if truncated {
        out.truncate(limit);
    }
    (out, truncated, failed)
}

fn decode_body_for_inspection<'a>(
    headers: &http::HeaderMap,
    body: &'a [u8],
    limit: usize,
    prep: &mut BodyPreparation<'a>,
) -> Cow<'a, [u8]> {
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
    if encodings.is_empty() {
        return Cow::Borrowed(body);
    }
    if encodings.len() > MAX_CONTENT_ENCODINGS {
        prep.unsupported_encoding = true;
        return Cow::Borrowed(body);
    }
    let mut current = Cow::Borrowed(body);
    for encoding in encodings.iter().rev() {
        let (decoded, truncated, failed) = match encoding.as_str() {
            "gzip" | "x-gzip" => {
                read_bounded(flate2::read::MultiGzDecoder::new(current.as_ref()), limit)
            }
            "deflate" => {
                let (zlib, zlib_trunc, zlib_err) =
                    read_bounded(flate2::read::ZlibDecoder::new(current.as_ref()), limit);
                if zlib.is_empty() {
                    read_bounded(flate2::read::DeflateDecoder::new(current.as_ref()), limit)
                } else {
                    (zlib, zlib_trunc, zlib_err)
                }
            }
            "zstd" => match zstd::stream::read::Decoder::new(current.as_ref()) {
                Ok(decoder) => read_bounded(decoder, limit),
                Err(_) => (Vec::new(), false, true),
            },
            "br" => read_bounded(brotli::Decompressor::new(current.as_ref(), 4096), limit),
            _ => {
                prep.unsupported_encoding = true;
                break;
            }
        };
        if truncated {
            prep.decompressed_truncated = true;
        }
        if decoded.is_empty() {
            prep.decompression_failed = true;
            break;
        }
        if failed && !truncated {
            prep.decompression_failed = true;
        }
        current = Cow::Owned(decoded);
    }
    current
}

fn repair_truncated_xml(bytes: &[u8]) -> Option<Vec<u8>> {
    let slice = valid_utf8_prefix(bytes)?;
    let n = slice.len();
    let mut i = 0usize;
    let mut stack: Vec<&[u8]> = Vec::new();
    let mut cut_len = n;
    let mut close_suffix: Vec<u8> = Vec::new();
    let mut truncated = false;

    while i < n {
        let Some(rel_lt) = slice[i..].iter().position(|&b| b == b'<') else {
            break;
        };
        let lt = i + rel_lt;
        let rest = &slice[lt + 1..];
        if rest.is_empty() {
            cut_len = lt;
            truncated = true;
            break;
        }
        if rest.starts_with(b"!--") {
            if let Some(off) = rest[3..].windows(3).position(|w| w == b"-->") {
                i = lt + 1 + 3 + off + 3;
                continue;
            }
            while cut_len > lt + 4 && slice[cut_len - 1] == b'-' {
                cut_len -= 1;
            }
            close_suffix.extend_from_slice(b"-->");
            truncated = true;
            break;
        }
        if rest.starts_with(b"![CDATA[") {
            if let Some(off) = rest[8..].windows(3).position(|w| w == b"]]>") {
                i = lt + 1 + 8 + off + 3;
                continue;
            }
            close_suffix.extend_from_slice(b"]]>");
            truncated = true;
            break;
        }
        if rest[0] == b'!' {
            let mut quote: Option<u8> = None;
            let mut bracket_depth = 0usize;
            let mut pos = lt + 2;
            let mut closed = false;
            while pos < n {
                let b = slice[pos];
                if let Some(q) = quote {
                    if b == q {
                        quote = None;
                    }
                } else {
                    match b {
                        b'"' | b'\'' => quote = Some(b),
                        b'[' => bracket_depth += 1,
                        b']' if bracket_depth > 0 => bracket_depth -= 1,
                        b'>' if bracket_depth == 0 => {
                            closed = true;
                            i = pos + 1;
                            break;
                        }
                        _ => {}
                    }
                }
                pos += 1;
            }
            if !closed {
                return None;
            }
            continue;
        }
        if rest[0] == b'?' {
            if let Some(off) = rest[1..].windows(2).position(|w| w == b"?>") {
                i = lt + 1 + 1 + off + 2;
                continue;
            }
            cut_len = lt;
            truncated = true;
            break;
        }
        if rest[0] == b'/' {
            if let Some(off) = rest[1..].iter().position(|&b| b == b'>') {
                let closing = slice[lt + 2..lt + 2 + off].trim_ascii();
                let name = closing.split(u8::is_ascii_whitespace).next().unwrap_or(&[]);
                if let Some(pos) = stack.iter().rposition(|open| *open == name) {
                    stack.truncate(pos);
                }
                i = lt + 2 + off + 1;
                continue;
            }
            cut_len = lt;
            truncated = true;
            break;
        }

        let name_start = lt + 1;
        let name_end = slice[name_start..]
            .iter()
            .position(|&b| b.is_ascii_whitespace() || matches!(b, b'/' | b'>' | b'<'))
            .map_or(n, |off| name_start + off);
        let name = &slice[name_start..name_end];
        if name.is_empty() {
            i = name_start;
            continue;
        }
        let mut pos = name_end;
        let mut quote: Option<u8> = None;
        let mut safe_attr_end = name_end;
        let mut closed = false;
        while pos < n {
            let b = slice[pos];
            if let Some(q) = quote {
                if b == q {
                    quote = None;
                    safe_attr_end = pos + 1;
                }
            } else {
                match b {
                    b'"' | b'\'' => quote = Some(b),
                    b'/' if pos + 1 < n && slice[pos + 1] == b'>' => {
                        closed = true;
                        i = pos + 2;
                        break;
                    }
                    b'>' => {
                        stack.push(name);
                        closed = true;
                        i = pos + 1;
                        break;
                    }
                    _ => {}
                }
            }
            pos += 1;
        }
        if !closed {
            stack.push(name);
            truncated = true;
            if let Some(q) = quote {
                close_suffix.push(q);
            } else {
                cut_len = safe_attr_end;
            }
            close_suffix.push(b'>');
            break;
        }
    }

    if close_suffix.is_empty() {
        let tail = &slice[..cut_len];
        let search_start = cut_len.saturating_sub(16);
        if let Some(off) = tail[search_start..].iter().rposition(|&b| b == b'&') {
            if !tail[search_start + off..].contains(&b';') {
                cut_len = search_start + off;
                truncated = true;
            }
        }
    }

    if !truncated && stack.is_empty() && n == bytes.len() {
        return None;
    }
    if !truncated && stack.is_empty() {
        return Some(slice[..cut_len].to_vec());
    }

    let mut out = Vec::with_capacity(cut_len + close_suffix.len() + stack.len() * 8);
    out.extend_from_slice(&slice[..cut_len]);
    out.extend_from_slice(&close_suffix);
    for tag in stack.iter().rev() {
        out.extend_from_slice(b"</");
        out.extend_from_slice(tag);
        out.push(b'>');
    }
    Some(out)
}

fn trim_truncated_plain_text(bytes: &[u8]) -> Option<Vec<u8>> {
    let slice = valid_utf8_prefix(bytes)?;
    let trimmed_end = slice
        .iter()
        .rposition(|b| b.is_ascii_whitespace())
        .filter(|&pos| {
            slice.len() - pos <= 64
                && slice[pos + 1..]
                    .iter()
                    .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-'))
        })
        .map_or(slice.len(), |pos| pos + 1);
    Some(slice[..trimmed_end].to_vec())
}

fn repair_truncated_json(bytes: &[u8]) -> Option<Vec<u8>> {
    let slice = valid_utf8_prefix(bytes)?;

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
