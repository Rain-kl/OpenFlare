use anyhow::{ensure, Context, Result};
use serde::Deserialize;
use sha2::{Digest, Sha256};
use std::collections::BTreeMap;
use std::fs::File;
use std::io::{Cursor, Read};
use std::path::Path;
use zip::{CompressionMethod, ZipArchive};

pub(crate) const MAX_PACKAGE_BYTES: usize = 8 << 20;
const MAX_COMPONENT_BYTES: u64 = 8 << 20;
const MAX_MANIFEST_BYTES: u64 = 16 << 10;
const COMPONENT_HEADER: &[u8] = b"\0asm\x0d\0\x01\0";
pub(crate) const RUNTIME: &str = "wasi-http@0.2";
const MANIFEST: &str = "openflare.json";

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Manifest {
    schema_version: u32,
    runtime: String,
    entry: String,
    files: BTreeMap<String, Member>,
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Member {
    size: u64,
    sha256: String,
}

pub(crate) fn load(path: &Path, expected: &[u8; 32]) -> Result<Vec<u8>> {
    let file = File::open(path).with_context(|| format!("open package {}", path.display()))?;
    ensure!(
        file.metadata()?.is_file(),
        "expected a regular deployment package"
    );
    decode(read_bounded(file, MAX_PACKAGE_BYTES as u64)?, expected)
}

pub(crate) fn decode(data: Vec<u8>, expected: &[u8; 32]) -> Result<Vec<u8>> {
    ensure!(
        data.len() <= MAX_PACKAGE_BYTES,
        "deployment ZIP exceeds 8 MiB"
    );
    let actual: [u8; 32] = Sha256::digest(&data).into();
    ensure!(&actual == expected, "deployment package SHA-256 mismatch");

    let mut archive = ZipArchive::new(Cursor::new(data)).context("read deployment ZIP")?;
    ensure!(archive.len() == 2, "expected two deployment members");
    let manifest: Manifest = {
        let file = archive.by_name(MANIFEST)?;
        validate_member(&file, MAX_MANIFEST_BYTES)?;
        serde_json::from_slice(&read_bounded(file, MAX_MANIFEST_BYTES)?)
            .context("parse deployment manifest")?
    };
    ensure!(
        manifest.schema_version == 1 && manifest.runtime == RUNTIME,
        "unsupported deployment format or runtime"
    );
    ensure!(
        manifest.files.len() == 1 && valid_entry(&manifest.entry),
        "invalid deployment entry"
    );
    let expected = manifest
        .files
        .get(&manifest.entry)
        .context("missing component description")?;
    let file = archive.by_name(&manifest.entry)?;
    validate_member(&file, MAX_COMPONENT_BYTES)?;
    ensure!(
        file.size() == expected.size,
        "component size differs from manifest"
    );
    let wasm = read_bounded(file, MAX_COMPONENT_BYTES)?;
    ensure!(
        wasm.starts_with(COMPONENT_HEADER),
        "expected a Wasm Component"
    );
    ensure!(
        wasm.len() as u64 == expected.size && hex::encode(Sha256::digest(&wasm)) == expected.sha256,
        "component size or SHA-256 differs from manifest"
    );
    Ok(wasm)
}

fn validate_member(file: &zip::read::ZipFile<'_, Cursor<Vec<u8>>>, limit: u64) -> Result<()> {
    ensure!(
        file.is_file()
            && !file.encrypted()
            && file.size() <= limit
            && matches!(
                file.compression(),
                CompressionMethod::Stored | CompressionMethod::Deflated
            ),
        "unexpected ZIP member type, compression, or size"
    );
    Ok(())
}

fn valid_entry(name: &str) -> bool {
    name.len() <= 128
        && name.ends_with(".wasm")
        && !name
            .chars()
            .any(|character| matches!(character, '/' | '\\' | ':') || character.is_control())
}

fn read_bounded(reader: impl Read, limit: u64) -> Result<Vec<u8>> {
    let mut data = Vec::new();
    reader.take(limit + 1).read_to_end(&mut data)?;
    ensure!(
        data.len() as u64 <= limit,
        "deployment body exceeds its size limit"
    );
    Ok(data)
}
