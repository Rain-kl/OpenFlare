pub(crate) mod ofpd;
mod releases;
mod serving;
pub use releases::PagesReleases;
pub(crate) use serving::content_entry;
#[cfg(test)]
pub use serving::pages_resolve;
pub use serving::{pages_api_target, serve_pages, validate};

use crate::protocol::config::PagesDeployment;
use anyhow::{bail, Context, Result};
use reqwest::Client;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::fs::{self, File};
use std::io::{Read, Write};
use std::path::{Path, PathBuf};
use tokio::io::AsyncWriteExt;
use zip::ZipArchive;

const MAX_PACKAGE_BYTES: u64 = 2 * 1024 * 1024 * 1024;
const MAX_FILES: usize = 1000;
const MAX_FILE_BYTES: u64 = 8 * 1024 * 1024 * 1024;
const MAX_TOTAL_BYTES: u64 = 8 * 1024 * 1024 * 1024;

#[derive(Debug, Clone, Deserialize)]
struct ApiResponse<T> {
    #[serde(default)]
    error_msg: String,
    data: Option<T>,
}

#[derive(Debug, Clone, Deserialize, Serialize, PartialEq, Eq)]
pub struct PagesLatest {
    pub project_id: u64,
    pub deployment_id: u64,
    pub hash: String,
    pub package_size: i64,
    pub file_count: i64,
    pub total_size: i64,
    #[serde(default)]
    pub release_sequence: i64,
    #[serde(default)]
    pub modified_unix: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    ofpd: Option<ofpd::Descriptor>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    ofpd_release: Option<ofpd::Release>,
}

impl PagesLatest {
    pub(crate) fn validate(&self, project: u64) -> Result<()> {
        validate_latest(project, self)
    }

    pub(crate) fn delivery(&self) -> Result<Option<ofpd::Release>> {
        if let Some(release) = &self.ofpd_release {
            anyhow::ensure!(
                release.project_id == self.project_id,
                "OFPD release project mismatch"
            );
            release.validate()?;
            return Ok(Some(release.clone()));
        }
        let Some(descriptor) = self.ofpd.clone() else {
            return Ok(None);
        };
        let release = ofpd::Release {
            project_id: self.project_id,
            deployment_id: self.deployment_id,
            release_sequence: self.release_sequence,
            modified_unix: self.modified_unix,
            descriptor,
            content: None,
            read_until: None,
            catalog_managed: false,
        };
        release.validate()?;
        Ok(Some(release))
    }
}
pub struct PagesSyncer {
    base_url: String,
    token: String,
    client: Client,
    pages_dir: PathBuf,
}

impl PagesSyncer {
    pub fn new(base_url: String, token: String, client: Client, pages_dir: PathBuf) -> Self {
        Self {
            base_url,
            token,
            client,
            pages_dir,
        }
    }

    pub async fn ensure_project(
        &self,
        deployment: &PagesDeployment,
        latest: PagesLatest,
        verify_latest: bool,
    ) -> Result<String> {
        let hash = latest.hash.trim().to_owned();
        let release = self.release_dir(deployment.project_id, &hash);
        if release_ready(&release, &latest, &content_entry(deployment)).await {
            return Ok(hash);
        }

        let package = self
            .download_package(deployment.project_id, &latest)
            .await?;
        let project_id = deployment.project_id;
        let deployment = deployment.clone();
        let latest = tokio::task::spawn_blocking(move || -> Result<PagesLatest> {
            Self::prepare_release(&package, &release, &latest, &deployment)?;
            Ok(latest)
        })
        .await??;
        if verify_latest {
            let verify = self.fetch_latest(project_id).await?;
            anyhow::ensure!(latest == verify, "Pages latest metadata changed while preparing the release");
        }
        Ok(hash)
    }

    fn prepare_release(
        package: &Path,
        release: &Path,
        latest: &PagesLatest,
        deployment: &PagesDeployment,
    ) -> Result<()> {
        let parent = release.parent().context("release has a parent")?;
        let staging = tempfile::Builder::new()
            .prefix(".release-")
            .tempdir_in(parent)?;
        extract_package(package, staging.path(), latest)?;
        if !staging.path().join(content_entry(deployment)).is_file() {
            bail!("Pages package has no entry file {}", deployment.entry_file);
        }
        write_marker(staging.path(), latest)?;
        if release.exists() {
            let _ = fs::remove_dir_all(release);
        }
        fs::rename(staging.path(), release).with_context(|| {
            format!(
                "promote Pages release {} to {}",
                staging.path().display(),
                release.display()
            )
        })
    }

    pub(crate) async fn fetch_latest(&self, project_id: u64) -> Result<PagesLatest> {
        let response = self
            .client
            .get(format!(
                "{}/api/v1/agent/pages/projects/{project_id}/latest/hash",
                self.base_url
            ))
            .header("X-Agent-Token", &self.token)
            .send()
            .await?;
        let latest = decode_json(response).await?;
        validate_latest(project_id, &latest)?;
        Ok(latest)
    }

    async fn download_package(
        &self,
        project_id: u64,
        latest: &PagesLatest,
    ) -> Result<tempfile::TempPath> {
        let response = self
            .client
            .get(format!(
                "{}/api/v1/agent/pages/projects/{project_id}/latest/package",
                self.base_url
            ))
            .timeout(std::time::Duration::from_secs(300))
            .header("X-Agent-Token", &self.token)
            .header(reqwest::header::ACCEPT_ENCODING, "identity")
            .header(
                reqwest::header::IF_MATCH,
                format!("\"{}\"", latest.hash.trim()),
            )
            .send()
            .await?;
        let response = response.error_for_status()?;
        let releases = self
            .pages_dir
            .join("projects")
            .join(project_id.to_string())
            .join("releases");
        let package = tokio::task::spawn_blocking(move || -> Result<tempfile::TempPath> {
            fs::create_dir_all(&releases)?;
            Ok(tempfile::Builder::new()
                .prefix(".package-")
                .tempfile_in(&releases)?
                .into_temp_path())
        })
        .await??;
        stream_package(response, &package, latest).await?;
        Ok(package)
    }

    fn release_dir(&self, project_id: u64, hash: &str) -> PathBuf {
        self.pages_dir
            .join("projects")
            .join(project_id.to_string())
            .join("releases")
            .join(hash)
    }

    pub(crate) async fn reclaim_legacy_release(&self, project: u64) -> Result<bool> {
        let pages = self.pages_dir.clone();
        tokio::task::spawn_blocking(move || reclaim_legacy_release(&pages, project)).await?
    }

    pub(crate) async fn prune_legacy_releases(&self, project: u64, keep_hash: &str) -> Result<()> {
        let pages = self.pages_dir.clone();
        let keep = keep_hash.trim().to_owned();
        tokio::task::spawn_blocking(move || prune_legacy_releases(&pages, project, &keep)).await?
    }
}

fn open_legacy_releases_dir(pages: &Path, project: u64) -> Result<Option<PathBuf>> {
    let mut directory = pages.to_path_buf();
    for component in [
        None,
        Some("projects"),
        Some(&project.to_string()),
        Some("releases"),
    ] {
        if let Some(component) = component {
            directory.push(component);
        }
        match fs::symlink_metadata(&directory) {
            Ok(metadata) if metadata.is_dir() => (),
            Ok(_) => bail!("Pages legacy cache directory is not a directory"),
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok(None),
            Err(error) => return Err(error.into()),
        }
    }
    Ok(Some(directory))
}

fn prune_legacy_releases(pages: &Path, project: u64, keep_hash: &str) -> Result<()> {
    let Some(directory) = open_legacy_releases_dir(pages, project)? else {
        return Ok(());
    };
    for entry in fs::read_dir(directory)? {
        let entry = entry?;
        let name = entry.file_name();
        let Some(name) = name.to_str() else {
            continue;
        };
        if entry.file_type()?.is_dir() && releases::valid_hash(name) && name != keep_hash {
            fs::remove_dir_all(entry.path())?;
        }
    }
    Ok(())
}

fn reclaim_legacy_release(pages: &Path, project: u64) -> Result<bool> {
    let Some(directory) = open_legacy_releases_dir(pages, project)? else {
        return Ok(false);
    };
    for entry in fs::read_dir(directory)? {
        let entry = entry?;
        let name = entry.file_name();
        let Some(name) = name.to_str() else {
            continue;
        };
        let kind = entry.file_type()?;
        if kind.is_dir() && (releases::valid_hash(name) || name.starts_with(".release-")) {
            fs::remove_dir_all(entry.path())?;
            return Ok(true);
        }
        if kind.is_file() && name.starts_with(".package-") {
            fs::remove_file(entry.path())?;
            return Ok(true);
        }
    }
    Ok(false)
}

async fn decode_json<T: for<'de> Deserialize<'de>>(response: reqwest::Response) -> Result<T> {
    let body = crate::control::read_control_body(response.error_for_status()?, 1024 * 1024).await?;
    let decoded: ApiResponse<T> = serde_json::from_slice(&body)?;
    if !decoded.error_msg.is_empty() {
        bail!("server returned error: {}", decoded.error_msg);
    }
    decoded
        .data
        .ok_or_else(|| anyhow::anyhow!("server response has no data"))
}

fn validate_latest(project_id: u64, latest: &PagesLatest) -> Result<()> {
    if latest.project_id != project_id
        || latest.deployment_id == 0
        || !releases::valid_hash(latest.hash.trim())
        || latest.package_size <= 0
        || latest.file_count <= 0
        || latest.total_size < 0
        || latest.package_size as u64 > MAX_PACKAGE_BYTES
        || latest.file_count as usize > MAX_FILES
        || latest.total_size as u64 > MAX_TOTAL_BYTES
    {
        bail!("invalid Pages latest metadata");
    }
    Ok(())
}

async fn stream_package(
    response: reqwest::Response,
    package: &Path,
    latest: &PagesLatest,
) -> Result<()> {
    let mut file = tokio::fs::File::create(package).await?;
    let mut hasher = Sha256::new();
    let mut written = 0u64;
    let mut stream = response;
    while let Some(chunk) = stream.chunk().await? {
        if chunk.len() as u64 > MAX_PACKAGE_BYTES.saturating_sub(written) {
            bail!("Pages package exceeds the 2 GiB limit");
        }
        file.write_all(&chunk).await?;
        hasher.update(&chunk);
        written += chunk.len() as u64;
    }
    file.flush().await?;
    if written != latest.package_size.unsigned_abs() {
        bail!("Pages package size does not match metadata");
    }
    let digest = format!("{:x}", hasher.finalize());
    if digest != latest.hash.trim() {
        bail!("Pages package SHA-256 mismatch");
    }
    Ok(())
}

async fn release_ready(release: &Path, latest: &PagesLatest, entry: &Path) -> bool {
    let Ok(marker) = tokio::fs::read_to_string(release.join(".openflare-pages.json")).await else {
        return false;
    };
    let Ok(marker) = serde_json::from_str::<PagesLatest>(&marker) else {
        return false;
    };
    marker.hash == latest.hash
        && marker.package_size == latest.package_size
        && marker.file_count == latest.file_count
        && tokio::fs::metadata(release.join(entry))
            .await
            .is_ok_and(|metadata| metadata.is_file())
}

fn write_marker(release: &Path, latest: &PagesLatest) -> Result<()> {
    fs::write(
        release.join(".openflare-pages.json"),
        serde_json::to_vec(latest)?,
    )?;
    Ok(())
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum ArchiveFormat {
    Zip,
    Tar,
    TarGz,
    TarXz,
    TarBz2,
    SevenZip,
}

fn detect_format(package: &Path) -> Result<ArchiveFormat> {
    let mut file = File::open(package)?;
    let mut head = vec![0u8; 512];
    let read = file.read(&mut head)?;
    head.truncate(read);
    if head.starts_with(b"PK\x03\x04") {
        return Ok(ArchiveFormat::Zip);
    }
    if head.starts_with(b"7z\xbc\xaf\x27\x1c") {
        return Ok(ArchiveFormat::SevenZip);
    }
    if head.starts_with(b"\xfd7zXZ\x00") {
        return Ok(ArchiveFormat::TarXz);
    }
    if head.starts_with(b"\x1f\x8b") {
        return Ok(ArchiveFormat::TarGz);
    }
    if head.starts_with(b"BZh") {
        return Ok(ArchiveFormat::TarBz2);
    }
    if head.len() >= 262 && &head[257..262] == b"ustar" {
        return Ok(ArchiveFormat::Tar);
    }
    bail!("unsupported Pages package format")
}

fn extract_package(package: &Path, destination: &Path, latest: &PagesLatest) -> Result<()> {
    match detect_format(package)? {
        ArchiveFormat::Zip => extract_zip(package, destination, latest),
        ArchiveFormat::Tar => extract_tar(|| File::open(package), destination, latest),
        ArchiveFormat::TarGz => extract_tar(
            || File::open(package).map(flate2::read::GzDecoder::new),
            destination,
            latest,
        ),
        ArchiveFormat::TarXz => extract_tar(
            || File::open(package).map(xz2::read::XzDecoder::new),
            destination,
            latest,
        ),
        ArchiveFormat::TarBz2 => extract_tar(
            || File::open(package).map(bzip2::read::BzDecoder::new),
            destination,
            latest,
        ),
        ArchiveFormat::SevenZip => extract_7z(package, destination, latest),
    }
}

fn extract_zip(package: &Path, destination: &Path, latest: &PagesLatest) -> Result<()> {
    let file = File::open(package)?;
    let mut archive = ZipArchive::new(file)?;
    anyhow::ensure!(
        archive.len() <= MAX_FILES * 8,
        "Pages zip archive exceeds entry scan limit"
    );
    let mut names = Vec::new();
    for index in 0..archive.len() {
        let entry = archive.by_index(index)?;
        if entry.is_symlink() {
            bail!("Pages ZIP archive contains a symbolic link");
        }
        if !entry.is_dir() {
            names.push(
                entry
                    .name()
                    .context("read Pages ZIP entry name")?
                    .into_owned(),
            );
        }
    }
    let metadata_file_count = latest.file_count.unsigned_abs() as usize;
    if names.len() != metadata_file_count {
        bail!(
            "Pages archive file count {} does not match metadata {}",
            names.len(),
            metadata_file_count
        );
    }
    let common_root = common_root(&names)?;
    let mut measured = MeasuredFiles::default();
    for index in 0..archive.len() {
        let mut entry = archive.by_index(index)?;
        if entry.is_dir() {
            continue;
        }
        let name = entry.name().context("read Pages ZIP entry name")?;
        let relative = strip_common_root(&name, &common_root)?;
        if let Some(parent) = Path::new(&relative).parent() {
            fs::create_dir_all(destination.join(parent))?;
        }
        let mut output = File::options()
            .write(true)
            .create_new(true)
            .open(destination.join(&relative))?;
        let remaining_total = latest.total_size.unsigned_abs().saturating_sub(measured.total);
        let written = copy_limited(&mut entry, &mut output, remaining_total)?;
        measured.record(&relative, written)?;
    }
    measured.finish(latest)
}

fn extract_tar<R: Read>(
    open: impl Fn() -> std::io::Result<R>,
    destination: &Path,
    latest: &PagesLatest,
) -> Result<()> {
    let mut names = Vec::new();
    let mut scanned_entries = 0usize;
    let mut scanned_bytes = 0u64;
    let total_limit = latest.total_size.unsigned_abs().min(MAX_TOTAL_BYTES);
    let metadata_file_count = latest.file_count.unsigned_abs() as usize;
    let mut scan = tar::Archive::new(open()?);
    for entry in scan.entries()? {
        scanned_entries += 1;
        anyhow::ensure!(
            scanned_entries <= MAX_FILES * 8,
            "Pages tar archive exceeds entry scan limit"
        );
        let entry = entry?;
        let kind = entry.header().entry_type();
        if kind.is_dir() {
            continue;
        }
        anyhow::ensure!(
            kind.is_file(),
            "Pages tar archive contains a non-regular file"
        );
        let entry_size = entry.header().size()?;
        scanned_bytes = scanned_bytes.saturating_add(entry_size);
        anyhow::ensure!(
            entry_size <= MAX_FILE_BYTES && scanned_bytes <= total_limit,
            "Pages tar archive exceeds byte limits"
        );
        let name = entry
            .path()?
            .to_string_lossy()
            .trim_start_matches("./")
            .to_owned();
        safe_relative(&name)?;
        names.push(name);
        anyhow::ensure!(
            names.len() <= MAX_FILES,
            "Pages archive exceeds file count limit"
        );
    }
    anyhow::ensure!(
        names.len() == metadata_file_count,
        "Pages archive file count {} does not match metadata {}",
        names.len(),
        metadata_file_count
    );
    let common_root = common_root(&names)?;
    let mut archive = tar::Archive::new(open()?);
    let mut measured = MeasuredFiles::default();
    for entry in archive.entries()? {
        let mut entry = entry?;
        if entry.header().entry_type().is_dir() {
            continue;
        }
        let name = entry
            .path()?
            .to_string_lossy()
            .trim_start_matches("./")
            .to_owned();
        let relative = strip_common_root(&name, &common_root)?;
        if let Some(parent) = Path::new(&relative).parent() {
            fs::create_dir_all(destination.join(parent))?;
        }
        let mut output = File::options()
            .write(true)
            .create_new(true)
            .open(destination.join(&relative))?;
        let remaining_total = latest.total_size.unsigned_abs().saturating_sub(measured.total);
        let written = copy_limited(&mut entry, &mut output, remaining_total)?;
        measured.record(&relative, written)?;
    }
    measured.finish(latest)
}

fn is_allowed_7z_regular_file(entry: &sevenz_rust::SevenZArchiveEntry) -> bool {
    if entry.has_windows_attributes {
        const FILE_ATTRIBUTE_REPARSE_POINT: u32 = 0x0400;
        if (entry.windows_attributes & FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
            return false;
        }
        let unix_type = (entry.windows_attributes >> 16) & 0o170000;
        if unix_type != 0 && unix_type != 0o100000 {
            return false;
        }
    }
    true
}

fn extract_7z(package: &Path, destination: &Path, latest: &PagesLatest) -> Result<()> {
    let mut reader = sevenz_rust::SevenZReader::open(package, sevenz_rust::Password::empty())
        .map_err(|error| anyhow::anyhow!("open 7z Pages package: {error}"))?;
    let mut measured = MeasuredFiles::default();
    let mut names = Vec::new();
    let archive = reader.archive().clone();
    let metadata_file_count = latest.file_count.unsigned_abs() as usize;
    for entry in archive.files {
        if !entry.is_directory() && !entry.is_anti_item {
            anyhow::ensure!(
                is_allowed_7z_regular_file(&entry),
                "Pages 7z archive contains a symlink or non-regular file"
            );
            names.push(entry.name);
            anyhow::ensure!(
                names.len() <= MAX_FILES,
                "Pages archive exceeds file count limit"
            );
        }
    }
    anyhow::ensure!(
        names.len() == metadata_file_count,
        "Pages archive file count {} does not match metadata {}",
        names.len(),
        metadata_file_count
    );
    let common_root = common_root(&names)?;
    reader
        .for_each_entries(|entry, input| {
            let result: anyhow::Result<bool> = (|| {
                if entry.is_directory() || entry.is_anti_item {
                    return Ok(true);
                }
                anyhow::ensure!(
                    is_allowed_7z_regular_file(entry),
                    "Pages 7z archive contains a symlink or non-regular file"
                );
                let relative = strip_common_root(&entry.name, &common_root)?;
                if let Some(parent) = Path::new(&relative).parent() {
                    if let Err(error) = fs::create_dir_all(destination.join(parent)) {
                        return Err(error.into());
                    }
                }
                let mut output = File::options()
                    .write(true)
                    .create_new(true)
                    .open(destination.join(&relative))?;
                let remaining_total =
                    latest.total_size.unsigned_abs().saturating_sub(measured.total);
                let written = copy_limited(input, &mut output, remaining_total)?;
                measured.record(&relative, written)?;
                Ok(true)
            })();
            result.map_err(|error| sevenz_rust::Error::other(error.to_string()))
        })
        .map_err(|error| anyhow::anyhow!("extract 7z Pages package: {error}"))?;
    measured.finish(latest)
}

#[derive(Default)]
struct MeasuredFiles {
    count: usize,
    total: u64,
}

impl MeasuredFiles {
    fn record(&mut self, relative: &str, written: u64) -> Result<()> {
        if written > MAX_FILE_BYTES || self.total.saturating_add(written) > MAX_TOTAL_BYTES {
            bail!("Pages archive exceeds byte limits");
        }
        self.count += 1;
        self.total += written;
        if self.count > MAX_FILES {
            bail!("Pages archive exceeds file count limit");
        }
        if relative == ".openflare-pages.json" {
            bail!("Pages archive contains the reserved marker file");
        }
        Ok(())
    }

    fn finish(&self, latest: &PagesLatest) -> Result<()> {
        if self.count as i64 != latest.file_count || self.total as i64 != latest.total_size {
            bail!("Pages archive metadata does not match extracted files");
        }
        Ok(())
    }
}

fn copy_limited<R: Read + ?Sized, W: Write>(
    source: &mut R,
    output: &mut W,
    remaining_total: u64,
) -> Result<u64> {
    let mut buffer = vec![0u8; 64 * 1024];
    let mut written = 0u64;
    let cap = MAX_FILE_BYTES.min(remaining_total);
    loop {
        let read = source.read(&mut buffer)?;
        if read == 0 {
            break;
        }
        written += read as u64;
        if written > cap {
            bail!("Pages archive file exceeds size limits");
        }
        output.write_all(&buffer[..read])?;
    }
    Ok(written)
}

fn common_root(names: &[String]) -> Result<String> {
    let Some(first) = names
        .first()
        .and_then(|name| name.split_once('/').map(|(first, _)| first))
    else {
        return Ok(String::new());
    };
    if first.is_empty()
        || !names.iter().all(|name| {
            name.split_once('/')
                .is_some_and(|(prefix, _)| prefix == first)
        })
    {
        return Ok(String::new());
    }
    Ok(format!("{first}/"))
}

fn strip_common_root(name: &str, common_root: &str) -> Result<String> {
    let value = if common_root.is_empty() {
        name
    } else {
        name.strip_prefix(common_root)
            .context("archive path lost its common directory")?
    };
    let relative = safe_relative(value)?;
    if relative.is_empty() {
        bail!("Pages archive contains an empty file path");
    }
    Ok(relative.to_owned())
}

fn safe_relative(value: &str) -> Result<&str> {
    if value.contains('\\') || value.contains('\0') || value.starts_with('/') {
        bail!("unsafe Pages archive path");
    }
    for segment in value.split('/') {
        if segment == ".." || segment.is_empty() && value.len() > 1 {
            bail!("unsafe Pages archive path");
        }
    }
    Ok(value)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reclaim_removes_only_materialized_pages_artifacts() {
        let state = tempfile::tempdir().unwrap();
        let pages = state.path().join("pages");
        let releases = pages.join("projects/17/releases");
        fs::create_dir_all(&releases).unwrap();
        let old = releases.join("a".repeat(64));
        fs::create_dir(&old).unwrap();
        fs::write(old.join("index.html"), "old").unwrap();
        let part = releases.join(".package-partial");
        fs::write(&part, "partial").unwrap();
        let staging = releases.join(".release-partial");
        fs::create_dir(&staging).unwrap();
        let other = releases.join("b".repeat(64));
        let outside = state.path().join("preserved");
        fs::create_dir(&outside).unwrap();
        std::os::unix::fs::symlink(&outside, &other).unwrap();
        fs::write(pages.join("ofpd-releases.json"), b"{}").unwrap();

        for _ in 0..3 {
            assert!(reclaim_legacy_release(&pages, 17).unwrap());
        }
        assert!(!reclaim_legacy_release(&pages, 17).unwrap());
        assert!(!old.exists() && !part.exists() && !staging.exists());
        assert!(other.is_symlink() && outside.is_dir());
        assert!(pages.join("ofpd-releases.json").is_file());
    }

    #[test]
    fn safe_relative_rejects_traversal_and_absolute_paths() {
        assert_eq!(safe_relative("assets/app.js").unwrap(), "assets/app.js");
        assert!(safe_relative("../escape").is_err());
        assert!(safe_relative("/etc/passwd").is_err());
        assert!(safe_relative("a\\b").is_err());
    }

    #[test]
    fn validates_latest_metadata_bounds() {
        let latest = PagesLatest {
            project_id: 7,
            deployment_id: 1,
            hash: "a".repeat(64),
            package_size: 10,
            file_count: 1,
            total_size: 5,
            release_sequence: 0,
            modified_unix: 0,
            ofpd: None,
            ofpd_release: None,
        };
        assert!(validate_latest(7, &latest).is_ok());
        assert!(validate_latest(8, &latest).is_err());
    }

    #[test]
    fn extracts_zip_directories_without_counting_them_as_files() {
        let root = tempfile::tempdir().unwrap();
        let package = root.path().join("site.zip");
        let destination = root.path().join("site");
        fs::create_dir_all(&destination).unwrap();

        let mut archive = zip::ZipWriter::new(File::create(&package).unwrap());
        archive
            .add_directory::<_, ()>("site/assets/", Default::default())
            .unwrap();
        archive
            .start_file(
                "site/index.html",
                zip::write::SimpleFileOptions::default()
                    .compression_method(zip::CompressionMethod::Deflated),
            )
            .unwrap();
        archive.write_all(b"site").unwrap();
        archive.finish().unwrap();

        let latest = PagesLatest {
            project_id: 7,
            deployment_id: 1,
            hash: "a".repeat(64),
            package_size: 0,
            file_count: 1,
            total_size: 4,
            release_sequence: 0,
            modified_unix: 0,
            ofpd: None,
            ofpd_release: None,
        };
        extract_zip(&package, &destination, &latest).unwrap();
        assert_eq!(fs::read(destination.join("index.html")).unwrap(), b"site");
    }

    #[test]
    fn enforces_cumulative_copy_limits_tar_bounds_and_7z_regular_file_checks() {
        let mut output = Vec::new();
        let mut src = std::io::Cursor::new(b"0123456789".as_slice());
        assert_eq!(copy_limited(&mut src, &mut output, 10).unwrap(), 10);
        let mut over = std::io::Cursor::new(b"0123456789!".as_slice());
        assert!(copy_limited(&mut over, &mut Vec::new(), 10).is_err());

        let mut regular_win = sevenz_rust::SevenZArchiveEntry::new();
        regular_win.has_windows_attributes = true;
        regular_win.windows_attributes = 0x20; // ARCHIVE, no POSIX mode
        assert!(is_allowed_7z_regular_file(&regular_win));

        let mut regular_unix = sevenz_rust::SevenZArchiveEntry::new();
        regular_unix.has_windows_attributes = true;
        regular_unix.windows_attributes = (0o100644 << 16) | 0x20;
        assert!(is_allowed_7z_regular_file(&regular_unix));

        let mut symlink_unix = sevenz_rust::SevenZArchiveEntry::new();
        symlink_unix.has_windows_attributes = true;
        symlink_unix.windows_attributes = 0o120777 << 16;
        assert!(!is_allowed_7z_regular_file(&symlink_unix));

        let mut reparse = sevenz_rust::SevenZArchiveEntry::new();
        reparse.has_windows_attributes = true;
        reparse.windows_attributes = 0x0400;
        assert!(!is_allowed_7z_regular_file(&reparse));

        // Tar extraction enforces exact metadata file count & total size limits.
        let dir = tempfile::tempdir().unwrap();
        let tar_path = dir.path().join("bad.tar");
        {
            let mut builder = tar::Builder::new(File::create(&tar_path).unwrap());
            let payload = b"hello world";
            let mut header = tar::Header::new_gnu();
            header.set_size(payload.len() as u64);
            header.set_mode(0o644);
            header.set_cksum();
            builder
                .append_data(&mut header, "index.html", &payload[..])
                .unwrap();
            builder.finish().unwrap();
        }
        let wrong_total = PagesLatest {
            project_id: 1,
            deployment_id: 1,
            hash: "b".repeat(64),
            package_size: 100,
            file_count: 1,
            total_size: 4,
            release_sequence: 1,
            modified_unix: 0,
            ofpd: None,
            ofpd_release: None,
        };
        let out_dir = dir.path().join("out");
        fs::create_dir_all(&out_dir).unwrap();
        assert!(extract_tar(|| File::open(&tar_path), &out_dir, &wrong_total).is_err());
    }
}
