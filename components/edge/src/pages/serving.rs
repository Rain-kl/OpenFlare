use super::{PagesReleases, ofpd};
use crate::protocol::config::{PagesDeployment, Route};
use crate::proxy::write_local_body;
use bytes::Bytes;
use http::{Method, header};
use pingora::{Error, Result, proxy::Session};
use pingora_error::ErrorType::InternalError;
use pingora_http::{RequestHeader, ResponseHeader};
use std::{
    ffi::OsStr,
    path::{Path, PathBuf},
    sync::Arc,
    time::{Duration, SystemTime},
};
use tokio::io::{AsyncReadExt, AsyncSeekExt};
use tokio::time::{Instant, timeout, timeout_at};
use url::Url;

fn entry_file(deployment: &PagesDeployment) -> &str {
    if deployment.entry_file.trim().is_empty() {
        "index.html"
    } else {
        deployment.entry_file.trim_start_matches('/')
    }
}

pub(crate) fn content_entry(deployment: &PagesDeployment) -> PathBuf {
    Path::new(content_root(deployment)).join(entry_file(deployment))
}

fn content_root(deployment: &PagesDeployment) -> &str {
    deployment
        .local_root
        .strip_prefix("__OPENFLARE_PAGES_DIR__/projects/")
        .and_then(|root| root.split_once("/current/"))
        .filter(|(project, _)| project.parse::<u64>().ok() == Some(deployment.project_id))
        .map_or("", |(_, root)| root)
}

pub fn pages_resolve(deployment: &PagesDeployment, root: &Path, path: &str) -> Option<PathBuf> {
    let path = decode_path(path)?;
    let trailing = path.ends_with('/') || path == "/." || path.ends_with("/.");
    let parts: Vec<&str> = path
        .split('/')
        .filter(|segment| !segment.is_empty() && *segment != ".")
        .collect();
    let root = root.join(content_root(deployment));
    let mut candidate = root;
    for part in &parts {
        candidate = candidate.join(part);
    }
    if parts.is_empty() || trailing {
        candidate = candidate.join(entry_file(deployment));
    }
    Some(candidate)
}

fn decode_path(path: &str) -> Option<String> {
    // URI paths preserve '+' and use percent escapes for encoded bytes.
    let path = crate::policy::percent_decode(&path.replace('+', "%2B"));
    (!path.split('/').any(|segment| {
        matches!(segment, ".." | ".openflare-pages.json")
            || segment.contains('\\')
            || segment.contains('\0')
    }))
    .then_some(path)
}

fn pages_fallback(deployment: &PagesDeployment) -> &str {
    let path = deployment.spa_fallback_path.trim().trim_start_matches('/');
    if path.is_empty() { "index.html" } else { path }
}

pub fn pages_api_target(deployment: &PagesDeployment, path: &str) -> Option<Url> {
    if !deployment.api_proxy_enabled {
        return None;
    }
    let raw_prefix = deployment.api_proxy_path.trim();
    if raw_prefix.is_empty() || deployment.api_proxy_pass.trim().is_empty() {
        return None;
    }
    let prefix = format!("/{}", raw_prefix.trim_matches('/'));
    let (path, query) = path
        .split_once('?')
        .map_or((path, None), |(path, query)| (path, Some(query)));
    decode_path(path)?;
    let tail = if prefix == "/" {
        if path == "/" { "" } else { path }
    } else {
        let tail = path.strip_prefix(&prefix)?;
        if !tail.is_empty() && !tail.starts_with('/') {
            return None;
        }
        tail
    };
    let mut target = Url::parse(&deployment.api_proxy_pass).ok()?;
    let rewrite = deployment.api_proxy_rewrite.trim();
    let uri = if !rewrite.is_empty() {
        let base = rewrite.trim_matches('/');
        if base.is_empty() {
            if tail.is_empty() {
                "/".to_owned()
            } else {
                tail.to_owned()
            }
        } else {
            format!("/{base}{tail}")
        }
    } else if let Some(raw) = deployment
        .api_proxy_pass
        .split_once("://")
        .map(|(_, raw)| raw)
    {
        if raw.contains('/') {
            let base = target.path().trim_end_matches('/');
            let joined = format!("{base}{tail}");
            if joined.is_empty() {
                "/".to_owned()
            } else {
                joined
            }
        } else {
            path.to_owned()
        }
    } else {
        path.to_owned()
    };
    target.set_path(&uri);
    if query.is_some() {
        target.set_query(query);
    }
    Some(target)
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum ContentEncoding {
    Brotli,
    Gzip,
}

impl ContentEncoding {
    fn header_value(self) -> &'static str {
        match self {
            Self::Brotli => "br",
            Self::Gzip => "gzip",
        }
    }

    fn file_suffix(self) -> &'static str {
        match self {
            Self::Brotli => ".br",
            Self::Gzip => ".gz",
        }
    }

    fn etag_suffix(self) -> &'static str {
        match self {
            Self::Brotli => "-br",
            Self::Gzip => "-gz",
        }
    }
}

fn parse_qvalue(param: &str) -> Option<u16> {
    let value = param.trim();
    let value = value.strip_prefix("q=").or_else(|| value.strip_prefix("Q="))?;
    let value = value.trim();
    if let Some((whole, frac)) = value.split_once('.') {
        if whole.len() != 1 || frac.len() > 3 || !frac.bytes().all(|b| b.is_ascii_digit()) {
            return None;
        }
        let whole_num = match whole {
            "0" => 0u16,
            "1" => 1000u16,
            _ => return None,
        };
        if whole_num == 1000 {
            return frac.bytes().all(|b| b == b'0').then_some(1000);
        }
        let mut frac_num = 0u16;
        let mut scale = 100u16;
        for b in frac.bytes() {
            frac_num += u16::from(b - b'0') * scale;
            scale /= 10;
        }
        Some(frac_num)
    } else {
        match value {
            "0" => Some(0),
            "1" => Some(1000),
            _ => None,
        }
    }
}

fn preferred_encodings(accept_encoding: Option<&str>) -> Vec<ContentEncoding> {
    let Some(header) = accept_encoding else {
        return Vec::new();
    };
    let mut br_q: Option<u16> = None;
    let mut gzip_q: Option<u16> = None;
    let mut identity_q: Option<u16> = None;
    let mut wildcard_q: Option<u16> = None;
    for item in header.split(',') {
        let mut parts = item.split(';');
        let Some(coding) = parts.next().map(str::trim).filter(|c| !c.is_empty()) else {
            continue;
        };
        let mut q = Some(1000u16);
        for param in parts {
            let param = param.trim();
            if param.is_empty() {
                continue;
            }
            if param.len() >= 2 && param[..2].eq_ignore_ascii_case("q=") {
                q = parse_qvalue(param);
                break;
            }
        }
        let Some(q) = q else {
            continue;
        };
        if coding.eq_ignore_ascii_case("br") {
            br_q = Some(q);
        } else if coding.eq_ignore_ascii_case("gzip") || coding.eq_ignore_ascii_case("x-gzip") {
            gzip_q = Some(gzip_q.map_or(q, |prev| prev.max(q)));
        } else if coding.eq_ignore_ascii_case("identity") {
            identity_q = Some(q);
        } else if coding == "*" {
            wildcard_q = Some(q);
        }
    }
    let min_for_precompress = identity_q.unwrap_or(0);
    let mut candidates: Vec<(ContentEncoding, u16, u8)> = Vec::new();
    if let Some(q) = br_q.or(wildcard_q) {
        if q > 0 && (identity_q.is_none() || q >= min_for_precompress) {
            candidates.push((ContentEncoding::Brotli, q, 0));
        }
    }
    if let Some(q) = gzip_q.or(wildcard_q) {
        if q > 0 && (identity_q.is_none() || q >= min_for_precompress) {
            candidates.push((ContentEncoding::Gzip, q, 1));
        }
    }
    candidates.sort_unstable_by(|a, b| b.1.cmp(&a.1).then_with(|| a.2.cmp(&b.2)));
    candidates.into_iter().map(|(enc, _, _)| enc).collect()
}

fn allows_precompressed_sidecar(file_name: Option<&OsStr>) -> bool {
    let Some(ext) = file_name
        .and_then(|value| value.to_str())
        .and_then(|name| name.rsplit_once('.'))
        .map(|(_, ext)| ext)
    else {
        return true;
    };
    ![
        "png", "jpg", "jpeg", "gif", "webp", "avif", "woff", "woff2", "zip", "gz", "br", "zst",
        "mp4", "webm", "mp3", "ogg", "pdf",
    ]
    .iter()
    .any(|skip| ext.eq_ignore_ascii_case(skip))
}

fn append_extension(path: &Path, suffix: &str) -> PathBuf {
    let mut os = path.as_os_str().to_os_string();
    os.push(suffix);
    PathBuf::from(os)
}

async fn pace_response_chunk(next_write: &mut Option<Instant>, bytes: usize, rate: u64) {
    if rate == 0 || bytes == 0 {
        return;
    }
    let now = Instant::now();
    let ready = next_write.unwrap_or(now).max(now);
    *next_write = ready.checked_add(Duration::from_secs_f64(bytes as f64 / rate as f64));
    let delay = ready.saturating_duration_since(now);
    if !delay.is_zero() {
        tokio::time::sleep(delay).await;
    }
}

pub async fn serve_pages(
    session: &mut Session,
    route: &Route,
    releases: &PagesReleases,
    delivery: &ofpd::Reader,
    pow_cookie: Option<&str>,
    response_rate: u64,
    cache_status: &mut Option<&'static str>,
) -> Result<bool> {
    let Some(deployment) = route.pages.as_ref() else {
        return Ok(false);
    };
    if !matches!(session.req_header().method, Method::GET | Method::HEAD) {
        let response = build_method_not_allowed_header(pow_cookie)?;
        session
            .write_response_header(Box::new(response), true)
            .await?;
        return Ok(true);
    }
    if let Some(release) = delivery.release(deployment.project_id) {
        if !delivery.readable(&release) {
            session.respond_error(503).await?;
            return Ok(true);
        }
        return serve_ofpd(
            session,
            route,
            deployment,
            delivery,
            release,
            pow_cookie,
            response_rate,
            cache_status,
        )
        .await;
    }
    let req = session.req_header();
    let has_range = req.method == Method::GET && req.headers.contains_key(header::RANGE);
    let preferred = if has_range {
        Vec::new()
    } else {
        preferred_encodings(
            req.headers
                .get(header::ACCEPT_ENCODING)
                .and_then(|value| value.to_str().ok()),
        )
    };
    let path = req.uri.path();
    let Some(root) = releases.root(deployment.project_id) else {
        session.respond_error(503).await?;
        return Ok(true);
    };
    let Some(mut file_path) = pages_resolve(deployment, &root, path) else {
        return Ok(false);
    };
    if tokio::fs::metadata(&file_path)
        .await
        .is_ok_and(|metadata| metadata.is_dir())
    {
        return redirect_directory(session, pow_cookie).await;
    }
    let file = match tokio::fs::File::open(&file_path).await {
        Ok(file) => file,
        Err(error)
            if matches!(
                error.kind(),
                std::io::ErrorKind::NotFound | std::io::ErrorKind::NotADirectory
            ) && deployment.spa_fallback_enabled =>
        {
            file_path = root
                .join(content_root(deployment))
                .join(pages_fallback(deployment));
            match tokio::fs::File::open(&file_path).await {
                Ok(file) => file,
                Err(error) => return missing_file(session, &root, error).await,
            }
        }
        Err(error) => return missing_file(session, &root, error).await,
    };
    let metadata = file
        .metadata()
        .await
        .map_err(|error| Error::because(InternalError, "stat Pages file", error))?;
    if !metadata.is_file() {
        return Ok(false);
    }

    let precompress_allowed = allows_precompressed_sidecar(file_path.file_name());
    let sidecar = if precompress_allowed && !preferred.is_empty() {
        let mut found = None;
        for enc in preferred {
            let candidate = append_extension(&file_path, enc.file_suffix());
            let Ok(link_meta) = tokio::fs::symlink_metadata(&candidate).await else {
                continue;
            };
            if !link_meta.file_type().is_file() {
                continue;
            }
            if let Ok(sidecar_file) = tokio::fs::File::open(&candidate).await {
                if let Ok(opened_meta) = sidecar_file.metadata().await {
                    if opened_meta.is_file() {
                        found = Some((sidecar_file, opened_meta, enc));
                        break;
                    }
                }
            }
        }
        found
    } else {
        None
    };
    let (mut file, metadata, encoding) = match sidecar {
        Some((sidecar_file, sidecar_meta, enc)) => (sidecar_file, sidecar_meta, Some(enc)),
        None => (file, metadata, None),
    };

    let size = metadata.len();
    let modified = metadata.modified().unwrap_or(SystemTime::UNIX_EPOCH);
    let modified_seconds = modified
        .duration_since(SystemTime::UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs();
    let etag_suffix = encoding.map_or("", ContentEncoding::etag_suffix);
    let etag = format!("\"{modified_seconds:x}-{size:x}{etag_suffix}\"");
    let response = file_response(
        session,
        route,
        size,
        modified,
        &etag,
        content_type(file_path.file_name()),
        encoding,
        precompress_allowed,
        pow_cookie,
    )?;
    session
        .write_response_header(response.headers, !response.has_body)
        .await?;
    if response.has_body {
        file.seek(std::io::SeekFrom::Start(response.start))
            .await
            .map_err(|error| Error::because(InternalError, "seek Pages file", error))?;
        let mut length = response.length;
        let mut buffer = vec![0; 64 * 1024];
        let mut next_write = None;
        while length > 0 {
            let count = length.min(buffer.len() as u64) as usize;
            file.read_exact(&mut buffer[..count])
                .await
                .map_err(|error| Error::because(InternalError, "read Pages file", error))?;
            length -= count as u64;
            pace_response_chunk(&mut next_write, count, response_rate).await;
            write_local_body(session, Bytes::copy_from_slice(&buffer[..count]), length == 0).await?;
        }
    }
    *cache_status = Some("PAGES_HIT");
    Ok(true)
}

fn build_method_not_allowed_header(pow_cookie: Option<&str>) -> Result<ResponseHeader> {
    let mut response = ResponseHeader::build(405, None)?;
    response.insert_header(header::ALLOW, "GET, HEAD")?;
    response.insert_header(header::CONTENT_LENGTH, 0)?;
    if let Some(cookie) = pow_cookie {
        response.append_header(header::SET_COOKIE, cookie)?;
    }
    Ok(response)
}

fn build_directory_redirect_header(
    req: &RequestHeader,
    pow_cookie: Option<&str>,
) -> Result<ResponseHeader> {
    let path = req.uri.path();
    let uri = req
        .uri
        .path_and_query()
        .map_or(path, |value| value.as_str());
    let mut location = format!("/{}/", path.trim_start_matches('/'));
    location.push_str(&uri[path.len()..]);
    let mut response = ResponseHeader::build(301, None)?;
    response.insert_header(header::LOCATION, location)?;
    response.insert_header(header::CONTENT_LENGTH, 0)?;
    if let Some(cookie) = pow_cookie {
        response.append_header(header::SET_COOKIE, cookie)?;
    }
    Ok(response)
}

async fn redirect_directory(session: &mut Session, pow_cookie: Option<&str>) -> Result<bool> {
    let response = build_directory_redirect_header(session.req_header(), pow_cookie)?;
    session
        .write_response_header(Box::new(response), true)
        .await?;
    Ok(true)
}

struct FileResponse {
    headers: Box<ResponseHeader>,
    start: u64,
    length: u64,
    has_body: bool,
}

fn file_response(
    session: &Session,
    route: &Route,
    size: u64,
    modified: SystemTime,
    etag: &str,
    media: &str,
    encoding: Option<ContentEncoding>,
    vary_accept_encoding: bool,
    pow_cookie: Option<&str>,
) -> Result<FileResponse> {
    file_response_for_request(
        session.req_header(),
        route,
        size,
        modified,
        etag,
        media,
        encoding,
        vary_accept_encoding,
        pow_cookie,
    )
}

fn file_response_for_request(
    req: &RequestHeader,
    route: &Route,
    size: u64,
    modified: SystemTime,
    etag: &str,
    media: &str,
    encoding: Option<ContentEncoding>,
    vary_accept_encoding: bool,
    pow_cookie: Option<&str>,
) -> Result<FileResponse> {
    let http_date = httpdate::fmt_http_date(modified);
    let headers = &req.headers;
    let modified_seconds = modified
        .duration_since(SystemTime::UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs();
    let header_value = |name| headers.get(name).and_then(|value| value.to_str().ok());
    let not_modified = header_value(header::IF_NONE_MATCH).map_or_else(
        || {
            header_value(header::IF_MODIFIED_SINCE)
                .and_then(|value| httpdate::parse_http_date(value).ok())
                .is_some_and(|client_date| {
                    client_date
                        >= SystemTime::UNIX_EPOCH + std::time::Duration::from_secs(modified_seconds)
                })
        },
        |value| {
            value.split(',').any(|candidate| {
                candidate.trim() == "*" || candidate.trim().trim_start_matches("W/") == etag
            })
        },
    );
    let mut start = 0;
    let mut length = size;
    let mut status = if not_modified { 304 } else { 200 };
    if req.method == Method::GET
        && !not_modified
        && header_value(header::IF_RANGE).is_none_or(|value| value == etag || value == http_date)
    {
        if let Some(range) = header_value(header::RANGE).and_then(parse_range) {
            if let Some((first, last)) = range.apply(size) {
                start = first;
                length = last - first + 1;
                status = 206;
            } else {
                status = 416;
                length = 0;
            }
        }
    }
    let mut response = ResponseHeader::build(status, None)?;
    response.insert_header(header::ACCEPT_RANGES, "bytes")?;
    response.insert_header(header::LAST_MODIFIED, http_date)?;
    response.insert_header(header::ETAG, etag)?;
    if vary_accept_encoding {
        response.insert_header(header::VARY, "Accept-Encoding")?;
    }
    if let Some(cookie) = pow_cookie {
        response.append_header(header::SET_COOKIE, cookie)?;
    }
    if route.site_auth_ttl_hours != 0 || route.basic_auth_enabled {
        response.insert_header(header::CACHE_CONTROL, "private, no-store")?;
    }
    if status == 206 {
        response.insert_header(
            header::CONTENT_RANGE,
            format!("bytes {start}-{}/{size}", start + length - 1),
        )?;
    } else if status == 416 {
        response.insert_header(header::CONTENT_RANGE, format!("bytes */{size}"))?;
    }
    if status != 304 {
        response.insert_header(header::CONTENT_LENGTH, length)?;
        response.insert_header(header::CONTENT_TYPE, media)?;
        if let Some(encoding) = encoding {
            response.insert_header(header::CONTENT_ENCODING, encoding.header_value())?;
        }
    }
    let has_body = req.method != Method::HEAD && status != 304 && length != 0;
    Ok(FileResponse {
        headers: Box::new(response),
        start,
        length,
        has_body,
    })
}

const FIRST_BYTE_TIMEOUT: Duration = Duration::from_secs(8);
const NEXT_BLOCK_TIMEOUT: Duration = Duration::from_secs(10);
const CLIENT_WRITE_TIMEOUT: Duration = Duration::from_secs(15);

#[allow(clippy::too_many_arguments)]
async fn serve_ofpd(
    session: &mut Session,
    route: &Route,
    deployment: &PagesDeployment,
    reader: &ofpd::Reader,
    release: Arc<ofpd::Release>,
    pow_cookie: Option<&str>,
    response_rate: u64,
    cache_status: &mut Option<&'static str>,
) -> Result<bool> {
    let deployment = release.content.as_ref().unwrap_or(deployment);
    let req = session.req_header();
    let Some(path) = pages_resolve(deployment, Path::new(""), req.uri.path()) else {
        return Ok(false);
    };
    let has_range = req.method == Method::GET && req.headers.contains_key(header::RANGE);
    let preferred = if has_range {
        Vec::new()
    } else {
        preferred_encodings(
            req.headers
                .get(header::ACCEPT_ENCODING)
                .and_then(|value| value.to_str().ok()),
        )
    };
    let project_id = release.project_id;
    let modified = SystemTime::UNIX_EPOCH + Duration::from_secs(release.modified_unix);
    let deadline = Instant::now() + FIRST_BYTE_TIMEOUT;
    let prepared = timeout_at(deadline, async {
        let lookup = reader.open_release(release.clone()).await?;
        let (mut entry, path, key) = lookup_entry(&lookup, deployment, &path).await?;
        let precompress_allowed = allows_precompressed_sidecar(path.file_name());
        let mut encoding = None;
        if matches!(entry, Some(ofpd::Entry::File { .. }))
            && precompress_allowed
            && !preferred.is_empty()
        {
            for enc in preferred {
                if let Some(ofpd::Entry::File {
                    offset,
                    size,
                    digest,
                }) = lookup.find(&format!("{key}{}", enc.file_suffix())).await?
                {
                    entry = Some(ofpd::Entry::File {
                        offset,
                        size,
                        digest,
                    });
                    encoding = Some(enc);
                    break;
                }
            }
        }
        Ok::<_, anyhow::Error>((lookup, entry, path, encoding, precompress_allowed))
    })
    .await;
    let (lookup, entry, path, encoding, precompress_allowed) = match prepared {
        Ok(Ok(prepared)) => prepared,
        Ok(Err(error)) => return ofpd_unavailable(session, project_id, error).await,
        Err(error) => return ofpd_unavailable(session, project_id, error).await,
    };
    let (offset, size, digest) = match entry {
        Some(ofpd::Entry::Directory) => return redirect_directory(session, pow_cookie).await,
        Some(ofpd::Entry::File {
            offset,
            size,
            digest,
        }) => (offset, size, digest),
        None => return Ok(false),
    };
    let etag_suffix = encoding.map_or("", ContentEncoding::etag_suffix);
    let etag = format!("\"{}{}\"", hex::encode(digest), etag_suffix);
    let response = file_response(
        session,
        route,
        size,
        modified,
        &etag,
        content_type(path.file_name()),
        encoding,
        precompress_allowed,
        pow_cookie,
    )?;
    if !response.has_body {
        session
            .write_response_header(response.headers, true)
            .await?;
        *cache_status = Some(lookup.cache_status());
        return Ok(true);
    }
    let start = offset + response.start;
    let mut remaining = response.length;
    let mut body = lookup.body(start, start + remaining, offset + size);
    let first = match timeout_at(deadline, body.next()).await {
        Ok(Ok(Some(bytes))) => bytes,
        Ok(Ok(None)) => {
            return ofpd_unavailable(session, project_id, "missing first OFPD block").await;
        }
        Ok(Err(error)) => return ofpd_unavailable(session, project_id, error).await,
        Err(error) => return ofpd_unavailable(session, project_id, error).await,
    };
    session
        .write_response_header(response.headers, false)
        .await?;
    let mut next_write = None;
    remaining -= first.len() as u64;
    write_ofpd_block(
        session,
        first,
        remaining == 0,
        &mut next_write,
        response_rate,
    )
    .await?;
    while remaining > 0 {
        let chunk = timeout(NEXT_BLOCK_TIMEOUT, body.next())
            .await
            .map_err(|error| Error::because(InternalError, "OFPD body block timed out", error))?
            .map_err(|error| Error::explain(InternalError, format!("read OFPD body: {error}")))?
            .ok_or_else(|| Error::explain(InternalError, "OFPD body ended early"))?;
        remaining -= chunk.len() as u64;
        write_ofpd_block(
            session,
            chunk,
            remaining == 0,
            &mut next_write,
            response_rate,
        )
        .await?;
    }
    *cache_status = Some(lookup.cache_status());
    Ok(true)
}

fn ofpd_key(path: &Path) -> String {
    path.components()
        .filter_map(|part| match part {
            std::path::Component::Normal(part) => part.to_str(),
            _ => None,
        })
        .collect::<Vec<_>>()
        .join("/")
}

async fn lookup_entry(
    lookup: &ofpd::Lookup,
    deployment: &PagesDeployment,
    path: &Path,
) -> anyhow::Result<(Option<ofpd::Entry>, PathBuf, String)> {
    let key = ofpd_key(path);
    let entry = lookup.find(&key).await?;
    if entry.is_some() || !deployment.spa_fallback_enabled {
        return Ok((entry, path.to_owned(), key));
    }
    let fallback = Path::new(content_root(deployment)).join(pages_fallback(deployment));
    let fallback_key = ofpd_key(&fallback);
    let entry = lookup
        .find(&fallback_key)
        .await?
        .filter(|entry| matches!(entry, ofpd::Entry::File { .. }));
    Ok((entry, fallback, fallback_key))
}

async fn ofpd_unavailable(
    session: &mut Session,
    project_id: u64,
    error: impl std::fmt::Display,
) -> Result<bool> {
    tracing::warn!(project_id, %error, "Pages OFPD could not produce a response");
    session.respond_error(503).await?;
    Ok(true)
}

async fn write_ofpd_block(
    session: &mut Session,
    bytes: Bytes,
    end: bool,
    next_write: &mut Option<Instant>,
    response_rate: u64,
) -> Result<()> {
    pace_response_chunk(next_write, bytes.len(), response_rate).await;
    timeout(CLIENT_WRITE_TIMEOUT, write_local_body(session, bytes, end))
        .await
        .map_err(|error| {
            Error::because(
                pingora_error::ErrorType::WriteTimedout,
                "Pages client write timed out",
                error,
            )
            .into_down()
        })?
}

async fn missing_file(session: &mut Session, root: &Path, error: std::io::Error) -> Result<bool> {
    if matches!(
        error.kind(),
        std::io::ErrorKind::NotFound | std::io::ErrorKind::NotADirectory
    ) && tokio::fs::metadata(root)
        .await
        .is_ok_and(|meta| meta.is_dir())
    {
        return Ok(false);
    }
    tracing::warn!(%error, "Pages release could not be read");
    session.respond_error(503).await?;
    Ok(true)
}

enum ByteRange {
    Absolute(u64, Option<u64>),
    Suffix(u64),
}

impl ByteRange {
    fn apply(self, size: u64) -> Option<(u64, u64)> {
        let max = size.checked_sub(1)?;
        match self {
            Self::Absolute(start, end) if start <= max => {
                let end = end.unwrap_or(max).min(max);
                (start <= end).then_some((start, end))
            }
            Self::Suffix(length) if length > 0 => Some((size.saturating_sub(length), max)),
            _ => None,
        }
    }
}

fn parse_range(value: &str) -> Option<ByteRange> {
    let (start, end) = value.strip_prefix("bytes=")?.split_once('-')?;
    if start.is_empty() {
        Some(ByteRange::Suffix(end.parse().ok()?))
    } else {
        let end = if end.is_empty() {
            None
        } else {
            Some(end.parse().ok()?)
        };
        Some(ByteRange::Absolute(start.parse().ok()?, end))
    }
}

pub fn validate(deployment: &PagesDeployment) -> anyhow::Result<()> {
    let root = content_root(deployment);
    if !Path::new(root)
        .components()
        .all(|part| matches!(part, std::path::Component::Normal(_)))
    {
        anyhow::bail!("Pages deployment has an invalid content root");
    }
    for path in [root, entry_file(deployment), pages_fallback(deployment)] {
        if decode_path(path).is_none() || path.starts_with('/') {
            anyhow::bail!("Pages deployment has an invalid entry or fallback path");
        }
    }
    if deployment.api_proxy_enabled {
        let url = Url::parse(&deployment.api_proxy_pass)?;
        if !matches!(url.scheme(), "http" | "https") || url.host().is_none() {
            return Err(anyhow::anyhow!("Pages API target must be an HTTP(S) URL"));
        }
    }
    Ok(())
}

fn content_type(file_name: Option<&std::ffi::OsStr>) -> &'static str {
    let name = file_name
        .and_then(|value| value.to_str())
        .unwrap_or_default();
    match name
        .rsplit_once('.')
        .map(|(_, extension)| extension.to_ascii_lowercase())
    {
        Some(extension) => match extension.as_str() {
            "html" | "htm" => "text/html; charset=utf-8",
            "css" => "text/css; charset=utf-8",
            "js" | "mjs" => "text/javascript; charset=utf-8",
            "json" => "application/json; charset=utf-8",
            "svg" => "image/svg+xml",
            "png" => "image/png",
            "jpg" | "jpeg" => "image/jpeg",
            "webp" => "image/webp",
            "avif" => "image/avif",
            "ico" => "image/x-icon",
            "txt" => "text/plain; charset=utf-8",
            "xml" => "application/xml; charset=utf-8",
            "wasm" => "application/wasm",
            "woff" => "font/woff",
            "woff2" => "font/woff2",
            _ => "application/octet-stream",
        },
        None => "application/octet-stream",
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn negotiates_precompressed_encodings_per_rfc9110_qvalues() {
        assert_eq!(preferred_encodings(None), vec![]);
        assert_eq!(
            preferred_encodings(Some("gzip, br")),
            vec![ContentEncoding::Brotli, ContentEncoding::Gzip]
        );
        assert_eq!(
            preferred_encodings(Some("br;q=0.5, gzip;q=0.9")),
            vec![ContentEncoding::Gzip, ContentEncoding::Brotli]
        );
        assert_eq!(
            preferred_encodings(Some("x-gzip;q=0.8, br;q=0")),
            vec![ContentEncoding::Gzip]
        );
        assert_eq!(
            preferred_encodings(Some("*;q=0.7, br;q=0")),
            vec![ContentEncoding::Gzip]
        );
        assert_eq!(
            preferred_encodings(Some("identity;q=1.0, br;q=0.5, gzip;q=0.4")),
            vec![]
        );
        assert_eq!(
            preferred_encodings(Some("br;q=bad, gzip;q=0.3")),
            vec![ContentEncoding::Gzip]
        );
    }

    #[test]
    fn sidecar_extension_helpers_preserve_original_extension_and_skip_binary() {
        assert_eq!(
            append_extension(Path::new("/tmp/app.js"), ".br"),
            PathBuf::from("/tmp/app.js.br")
        );
        assert!(allows_precompressed_sidecar(Some(OsStr::new("app.js"))));
        assert!(allows_precompressed_sidecar(Some(OsStr::new("index.html"))));
        assert!(!allows_precompressed_sidecar(Some(OsStr::new("logo.png"))));
        assert!(!allows_precompressed_sidecar(Some(OsStr::new("font.woff2"))));
        assert!(!allows_precompressed_sidecar(Some(OsStr::new("app.js.br"))));
        assert!(!allows_precompressed_sidecar(Some(OsStr::new("app.js.gz"))));
    }

    #[test]
    fn pages_resolve_checks_entry_before_fallback_and_api_target_handles_root_prefix() {
        let mut deployment = PagesDeployment {
            entry_file: "main.html".into(),
            spa_fallback_enabled: true,
            spa_fallback_path: "/spa.html".into(),
            api_proxy_enabled: true,
            api_proxy_path: "/".into(),
            api_proxy_pass: "https://api.example.com/".into(),
            ..Default::default()
        };
        assert_eq!(
            pages_resolve(&deployment, Path::new("/srv"), "/").unwrap(),
            PathBuf::from("/srv/main.html")
        );
        assert_eq!(
            pages_resolve(&deployment, Path::new("/srv"), "/./assets/app.js").unwrap(),
            PathBuf::from("/srv/assets/app.js")
        );
        assert_eq!(
            pages_resolve(&deployment, Path::new("/srv"), "/docs/.").unwrap(),
            PathBuf::from("/srv/docs/main.html")
        );
        assert!(pages_resolve(&deployment, Path::new("/srv"), "/../secret").is_none());

        assert_eq!(
            pages_api_target(&deployment, "/users?page=2")
                .unwrap()
                .as_str(),
            "https://api.example.com/users?page=2"
        );
        assert_eq!(
            pages_api_target(&deployment, "/").unwrap().as_str(),
            "https://api.example.com/"
        );
        deployment.api_proxy_rewrite = "/v1".into();
        assert_eq!(
            pages_api_target(&deployment, "/users").unwrap().as_str(),
            "https://api.example.com/v1/users"
        );
    }

    #[test]
    fn file_response_respects_head_range_basic_auth_and_precompressed_headers() {
        let mut route = Route::default();
        route.basic_auth_enabled = true;

        let mut head_req = RequestHeader::build("HEAD", b"/app.js", None).unwrap();
        head_req.insert_header("Range", "bytes=0-3").unwrap();
        let head_resp = file_response_for_request(
            &head_req,
            &route,
            100,
            SystemTime::UNIX_EPOCH + Duration::from_secs(10),
            "\"a-64-br\"",
            "text/javascript; charset=utf-8",
            Some(ContentEncoding::Brotli),
            true,
            None,
        )
        .unwrap();
        assert_eq!(head_resp.headers.status.as_u16(), 200);
        assert!(!head_resp.has_body);
        assert_eq!(
            head_resp
                .headers
                .headers
                .get(header::CONTENT_LENGTH)
                .and_then(|v| v.to_str().ok()),
            Some("100")
        );
        assert_eq!(
            head_resp
                .headers
                .headers
                .get(header::CONTENT_ENCODING)
                .and_then(|v| v.to_str().ok()),
            Some("br")
        );
        assert_eq!(
            head_resp
                .headers
                .headers
                .get(header::VARY)
                .and_then(|v| v.to_str().ok()),
            Some("Accept-Encoding")
        );
        assert_eq!(
            head_resp
                .headers
                .headers
                .get(header::CACHE_CONTROL)
                .and_then(|v| v.to_str().ok()),
            Some("private, no-store")
        );

        let mut get_range = RequestHeader::build("GET", b"/app.js", None).unwrap();
        get_range.insert_header("Range", "bytes=10-19").unwrap();
        let part_resp = file_response_for_request(
            &get_range,
            &route,
            100,
            SystemTime::UNIX_EPOCH + Duration::from_secs(10),
            "\"a-64\"",
            "text/javascript; charset=utf-8",
            None,
            true,
            None,
        )
        .unwrap();
        assert_eq!(part_resp.headers.status.as_u16(), 206);
        assert!(part_resp.has_body);
        assert_eq!(
            part_resp
                .headers
                .headers
                .get(header::CONTENT_RANGE)
                .and_then(|v| v.to_str().ok()),
            Some("bytes 10-19/100")
        );
        assert!(part_resp.headers.headers.get(header::CONTENT_ENCODING).is_none());

        let mut cond_req = RequestHeader::build("GET", b"/app.js", None).unwrap();
        cond_req.insert_header("If-None-Match", "\"a-64-br\"").unwrap();
        let not_mod = file_response_for_request(
            &cond_req,
            &route,
            100,
            SystemTime::UNIX_EPOCH + Duration::from_secs(10),
            "\"a-64-br\"",
            "text/javascript; charset=utf-8",
            Some(ContentEncoding::Brotli),
            true,
            None,
        )
        .unwrap();
        assert_eq!(not_mod.headers.status.as_u16(), 304);
        assert!(!not_mod.has_body);
        assert_eq!(
            not_mod
                .headers
                .headers
                .get(header::VARY)
                .and_then(|v| v.to_str().ok()),
            Some("Accept-Encoding")
        );
    }

    #[test]
    fn method_not_allowed_and_directory_redirect_preserve_pow_cookie() {
        let cookie = "of_pow=refreshed; Path=/; HttpOnly";
        let resp_405 = build_method_not_allowed_header(Some(cookie)).unwrap();
        assert_eq!(resp_405.status.as_u16(), 405);
        assert_eq!(
            resp_405.headers.get(header::ALLOW).and_then(|v| v.to_str().ok()),
            Some("GET, HEAD")
        );
        assert_eq!(
            resp_405
                .headers
                .get(header::SET_COOKIE)
                .and_then(|v| v.to_str().ok()),
            Some(cookie)
        );

        let req = RequestHeader::build("GET", b"/docs?v=1", None).unwrap();
        let resp_301 = build_directory_redirect_header(&req, Some(cookie)).unwrap();
        assert_eq!(resp_301.status.as_u16(), 301);
        assert_eq!(
            resp_301
                .headers
                .get(header::LOCATION)
                .and_then(|v| v.to_str().ok()),
            Some("/docs/?v=1")
        );
        assert_eq!(
            resp_301
                .headers
                .get(header::SET_COOKIE)
                .and_then(|v| v.to_str().ok()),
            Some(cookie)
        );
    }
}
