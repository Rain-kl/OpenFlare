//! Path-safety checks preventing traversal/null-byte whitelist bypasses.

fn has_unsafe_path_component(path: &str) -> bool {
    path.contains('\\')
        || path.contains('\0')
        || path.split('/').any(|segment| {
            let base = segment.split(';').next().unwrap_or(segment);
            base == "." || base == ".."
        })
}

fn percent_decode_path_once(input: &str) -> Option<String> {
    if !input.contains('%') {
        return None;
    }
    let bytes = input.as_bytes();
    let mut output = Vec::with_capacity(bytes.len());
    let mut decoded = false;
    let mut i = 0;
    while i < bytes.len() {
        if i + 2 < bytes.len()
            && bytes[i] == b'%'
            && bytes[i + 1..i + 3].iter().all(u8::is_ascii_hexdigit)
        {
            if let Ok(byte) = u8::from_str_radix(&input[i + 1..i + 3], 16) {
                output.push(byte);
                decoded = true;
                i += 3;
                continue;
            }
        }
        output.push(bytes[i]);
        i += 1;
    }
    decoded.then(|| String::from_utf8_lossy(&output).into_owned())
}

/// Returns true only when `path` remains free of `.`, `..`, `\`, and `\0` through two rounds of percent-decoding.
pub fn is_safe_whitelist_path(path: &str) -> bool {
    if has_unsafe_path_component(path) {
        return false;
    }
    let Some(once) = percent_decode_path_once(path) else {
        return true;
    };
    if has_unsafe_path_component(&once) {
        return false;
    }
    match percent_decode_path_once(&once) {
        Some(twice) => !has_unsafe_path_component(&twice),
        None => true,
    }
}
