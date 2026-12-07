use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use serde::{Deserialize, Serialize};
use sha2::{Digest as _, Sha256};

pub(super) const BLOCK_SIZE: u64 = 64 << 10;
pub(super) const BLOCKS_PER_PAGE: u64 = 512;
const HEADER_SIZE: u64 = 72;
const BLOCK_RECORD_BYTES: u32 = 56;
const MAX_LOGICAL_SIZE: u64 = (8 << 30) + 1_000 * (BLOCK_SIZE - 1);
const MAX_ARTIFACT_SIZE: u64 = MAX_LOGICAL_SIZE + (32 << 20);
const MAX_ROOT_BYTES: u32 = 1 << 20;
const MAX_PATH_PAGE_BYTES: u32 = 32 << 10;
const MAX_PATHS: u32 = 8192;
const MAX_PATH_BYTES: usize = 2048;
pub(super) type Digest = [u8; 32];

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub(crate) struct Descriptor {
    version: u16,
    sha256: String,
    pub(super) size: u64,
    root_offset: u64,
    root_length: u32,
    root_sha256: String,
}

impl Descriptor {
    pub(super) fn root(&self) -> Result<Span> {
        ensure!(self.version == 1, "unsupported OFPD format");
        ensure!(self.size <= MAX_ARTIFACT_SIZE, "OFPD artifact is too large");
        ensure!(
            self.root_offset >= HEADER_SIZE && (20..=MAX_ROOT_BYTES).contains(&self.root_length),
            "invalid OFPD root bounds"
        );
        ensure!(
            self.root_offset.checked_add(u64::from(self.root_length)) == Some(self.size),
            "OFPD root must terminate the artifact"
        );
        self.digest()?;
        Ok(Span {
            offset: self.root_offset,
            size: self.root_length,
            digest: decode_digest(&self.root_sha256)?,
        })
    }

    pub(super) fn digest(&self) -> Result<Digest> {
        decode_digest(&self.sha256)
    }

    pub(super) fn etag(&self) -> String {
        format!("\"{}\"", self.sha256)
    }
}

fn decode_digest(encoded: &str) -> Result<Digest> {
    let mut digest = [0; 32];
    hex::decode_to_slice(encoded, &mut digest).context("invalid OFPD digest")?;
    Ok(digest)
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(super) struct Span {
    pub(super) offset: u64,
    pub(super) size: u32,
    pub(super) digest: Digest,
}

impl Span {
    pub(super) fn verify(&self, bytes: &[u8]) -> Result<()> {
        ensure!(
            bytes.len() == self.size as usize,
            "unexpected OFPD span length"
        );
        ensure!(
            matches_digest(bytes, &self.digest),
            "OFPD span digest mismatch"
        );
        Ok(())
    }
}

struct PathPage {
    first: String,
    span: Span,
}

pub(super) struct Root {
    logical_size: u64,
    block_count: u64,
    data_end: u64,
    paths: Vec<PathPage>,
    block_pages: Vec<Span>,
}

#[derive(Debug)]
pub(in crate::pages) enum Entry {
    Directory,
    File {
        offset: u64,
        size: u64,
        digest: Digest,
    },
}

impl Root {
    pub(super) fn contains_index(&self, span: Span) -> bool {
        self.paths
            .binary_search_by_key(&span.offset, |page| page.span.offset)
            .is_ok_and(|index| self.paths[index].span == span)
            || self
                .block_pages
                .binary_search_by_key(&span.offset, |page| page.offset)
                .is_ok_and(|index| self.block_pages[index] == span)
    }

    pub(super) fn parse(data: &[u8], descriptor: &Descriptor) -> Result<Self> {
        let mut reader = Reader(data);
        let logical_size = reader.u64()?;
        let block_count = u64::from(reader.u32()?);
        let path_pages = reader.u32()?;
        let block_pages = u64::from(reader.u32()?);
        ensure!(
            logical_size <= MAX_LOGICAL_SIZE
                && logical_size.div_ceil(BLOCK_SIZE) == block_count
                && block_count.div_ceil(BLOCKS_PER_PAGE) == block_pages
                && (1..=MAX_PATHS).contains(&path_pages),
            "invalid OFPD root counts"
        );
        let mut paths: Vec<PathPage> = Vec::new();
        let mut end = None;
        for _ in 0..path_pages {
            let span = reader.span()?;
            let first = reader.path()?;
            ensure!(
                span.size <= MAX_PATH_PAGE_BYTES
                    && paths
                        .last()
                        .is_none_or(|previous| previous.first.as_str() < first),
                "invalid OFPD path page directory"
            );
            end = Some(check_index_span(span, end, descriptor.root_offset)?);
            paths.push(PathPage {
                first: first.to_owned(),
                span,
            });
        }
        let data_end = paths[0].span.offset;
        ensure!(
            (logical_size == 0) == (data_end == HEADER_SIZE),
            "inconsistent OFPD data section"
        );
        let mut pages = Vec::new();
        for page in 0..block_pages {
            let span = reader.span()?;
            let records = (block_count - page * BLOCKS_PER_PAGE).min(BLOCKS_PER_PAGE);
            ensure!(
                u64::from(span.size) == records * u64::from(BLOCK_RECORD_BYTES),
                "invalid OFPD block table size"
            );
            end = Some(check_index_span(span, end, descriptor.root_offset)?);
            pages.push(span);
        }
        ensure!(
            end == Some(descriptor.root_offset) && reader.0.is_empty(),
            "unexpected bytes in OFPD index directory"
        );
        Ok(Self {
            logical_size,
            block_count,
            data_end,
            paths,
            block_pages: pages,
        })
    }

    pub(super) fn path_page(&self, path: &str) -> Option<(usize, Span)> {
        let pos = self
            .paths
            .partition_point(|page| page.first.as_str() <= path);
        pos.checked_sub(1).map(|idx| (idx, self.paths[idx].span))
    }

    pub(super) fn find(&self, data: &[u8], page: usize, name: &str) -> Result<Option<Entry>> {
        let mut reader = Reader(data);
        let first = self.paths[page].first.as_str();
        let upper = self.paths.get(page + 1).map(|page| page.first.as_str());
        let mut previous = None;
        let mut found = None;
        while !reader.0.is_empty() {
            let size = usize::from(reader.u16()?);
            let [kind, reserved] = reader.array::<2>()?;
            let offset = reader.u64()?;
            let length = reader.u64()?;
            let digest = reader.array::<32>()?;
            let path = reader.path_bytes(size)?;
            ensure!(
                reserved == 0
                    && upper.is_none_or(|upper| path < upper)
                    && previous.map_or(path == first, |previous| previous < path),
                "unsorted OFPD path index"
            );
            previous = Some(path);
            let entry = match kind {
                0 => {
                    ensure!(
                        offset
                            .checked_add(length)
                            .is_some_and(|end| end <= self.logical_size),
                        "OFPD file lies outside logical space"
                    );
                    Entry::File {
                        offset,
                        size: length,
                        digest,
                    }
                }
                1 if offset == 0 && length == 0 && digest == [0; 32] => Entry::Directory,
                _ => anyhow::bail!("invalid OFPD path record"),
            };
            if path == name {
                found = Some(entry);
            }
        }
        ensure!(previous.is_some(), "empty OFPD path page");
        Ok(found)
    }

    pub(super) fn block_page(&self, block: u64) -> Result<Span> {
        self.block_pages
            .get((block / BLOCKS_PER_PAGE) as usize)
            .copied()
            .context("OFPD block table page missing")
    }

    pub(super) fn blocks(&self, data: &[u8], begin: u64, end: u64) -> Result<Vec<Block>> {
        ensure!(
            begin < end
                && end <= self.block_count
                && begin / BLOCKS_PER_PAGE == (end - 1) / BLOCKS_PER_PAGE,
            "invalid OFPD block interval"
        );
        let start = (begin % BLOCKS_PER_PAGE) as usize * BLOCK_RECORD_BYTES as usize;
        let tail = data.get(start..).context("OFPD block record missing")?;
        let mut reader = Reader(tail);
        let mut blocks: Vec<Block> = Vec::new();
        for index in begin..end {
            let span = reader.span()?;
            let decoded = reader.u32()?;
            let [codec, padding @ ..] = reader.array::<8>()?;
            let decoded_size = (self.logical_size - index * BLOCK_SIZE).min(BLOCK_SIZE);
            let end = span.offset.checked_add(u64::from(span.size));
            ensure!(
                padding == [0; 7]
                    && u64::from(decoded) == decoded_size
                    && span.offset >= HEADER_SIZE
                    && span.size > 0
                    && end.is_some_and(|end| end <= self.data_end)
                    && (index != 0 || span.offset == HEADER_SIZE)
                    && (index + 1 != self.block_count || end == Some(self.data_end))
                    && blocks.last().is_none_or(|last| last.end() == span.offset),
                "invalid OFPD physical block bounds"
            );
            let compressed = match codec {
                0 if span.size == decoded => false,
                1 if span.size < decoded => true,
                _ => anyhow::bail!("invalid OFPD block encoding"),
            };
            blocks.push(Block {
                span,
                decoded,
                compressed,
            });
        }
        Ok(blocks)
    }
}

fn check_index_span(span: Span, previous: Option<u64>, root_offset: u64) -> Result<u64> {
    let end = span
        .offset
        .checked_add(u64::from(span.size))
        .context("OFPD index overflow")?;
    ensure!(
        span.offset >= HEADER_SIZE
            && span.size > 0
            && end <= root_offset
            && previous.is_none_or(|expected| span.offset == expected),
        "invalid OFPD index span"
    );
    Ok(end)
}

#[derive(Clone, Copy)]
pub(super) struct Block {
    pub(super) span: Span,
    pub(super) decoded: u32,
    compressed: bool,
}

thread_local! {
    static ZSTD_DECOMPRESSOR: std::cell::RefCell<Option<zstd::bulk::Decompressor<'static>>> =
        const { std::cell::RefCell::new(None) };
}

fn decompress_block(bytes: &[u8], expected_len: usize) -> Result<Vec<u8>> {
    ZSTD_DECOMPRESSOR.with(|cell| {
        let mut slot = cell.borrow_mut();
        if slot.is_none() {
            let mut decoder = zstd::bulk::Decompressor::new()?;
            decoder.set_parameter(zstd::zstd_safe::DParameter::WindowLogMax(16))?;
            *slot = Some(decoder);
        }
        let result = slot
            .as_mut()
            .expect("initialized OFPD zstd decompressor")
            .decompress(bytes, expected_len);
        match result {
            Ok(out) => Ok(out),
            Err(error) => {
                // Reset on failure so any corrupted decoder state does not poison future blocks.
                *slot = None;
                Err(error.into())
            }
        }
    })
}

impl Block {
    pub(super) fn end(&self) -> u64 {
        self.span.offset + u64::from(self.span.size)
    }

    pub(super) fn decode(&self, bytes: Bytes) -> Result<Bytes> {
        ensure!(bytes.len() == self.span.size as usize, "short OFPD block");
        let decoded = if self.compressed {
            let frame_len = zstd::zstd_safe::find_frame_compressed_size(&bytes)
                .map_err(|_| anyhow::anyhow!("invalid OFPD Zstd frame"))?;
            ensure!(
                frame_len == bytes.len(),
                "OFPD block must contain exactly one frame"
            );
            Bytes::from(decompress_block(&bytes, self.decoded as usize)?)
        } else {
            bytes
        };
        ensure!(
            decoded.len() == self.decoded as usize && matches_digest(&decoded, &self.span.digest),
            "OFPD decoded block digest or length mismatch"
        );
        Ok(decoded)
    }
}

fn matches_digest(data: &[u8], expected: &Digest) -> bool {
    let calculated: Digest = Sha256::digest(data).into();
    calculated == *expected
}

struct Reader<'a>(&'a [u8]);

impl<'a> Reader<'a> {
    fn take(&mut self, size: usize) -> Result<&'a [u8]> {
        let (data, tail) = self
            .0
            .split_at_checked(size)
            .context("truncated OFPD index")?;
        self.0 = tail;
        Ok(data)
    }

    fn array<const N: usize>(&mut self) -> Result<[u8; N]> {
        self.take(N)?.try_into().context("invalid OFPD field")
    }

    fn u16(&mut self) -> Result<u16> {
        Ok(u16::from_le_bytes(self.array()?))
    }
    fn u32(&mut self) -> Result<u32> {
        Ok(u32::from_le_bytes(self.array()?))
    }
    fn u64(&mut self) -> Result<u64> {
        Ok(u64::from_le_bytes(self.array()?))
    }

    fn span(&mut self) -> Result<Span> {
        Ok(Span {
            offset: self.u64()?,
            size: self.u32()?,
            digest: self.array()?,
        })
    }

    fn path(&mut self) -> Result<&'a str> {
        let size = usize::from(self.u16()?);
        self.path_bytes(size)
    }

    fn path_bytes(&mut self, size: usize) -> Result<&'a str> {
        ensure!(
            (1..=MAX_PATH_BYTES).contains(&size),
            "invalid OFPD path length"
        );
        let path = std::str::from_utf8(self.take(size)?)?;
        ensure!(
            !path.split('/').any(|part| matches!(part, "" | "." | ".."))
                && !path.chars().any(|ch| ch.is_control() || ch == '\\'),
            "invalid OFPD path"
        );
        Ok(path)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn decodes_exactly_one_controller_zstd_frame() {
        // klauspost/compress EncodeAll, the OFPD writer's 64 KiB, no-CRC settings.
        let data = b"openflare".repeat(100);
        let frame =
            hex::decode("28b52ffd400084028d0000486f70656e666c617265015409032d7819").unwrap();
        let mut block = Block {
            span: Span {
                offset: HEADER_SIZE,
                size: frame.len() as u32,
                digest: Sha256::digest(&data).into(),
            },
            decoded: data.len() as u32,
            compressed: true,
        };
        assert_eq!(
            block.decode(Bytes::from(frame.clone())).unwrap().as_ref(),
            data
        );
        let doubled = [frame.as_slice(), frame.as_slice()].concat();
        block.span.size = doubled.len() as u32;
        assert!(block.decode(Bytes::from(doubled)).is_err());

        // Thread-local decoder must recover after a corrupt frame and decode subsequent valid blocks.
        let mut corrupt = frame.clone();
        corrupt[8] ^= 0xff;
        let bad = Block {
            span: Span {
                offset: HEADER_SIZE,
                size: corrupt.len() as u32,
                digest: Sha256::digest(&data).into(),
            },
            decoded: data.len() as u32,
            compressed: true,
        };
        assert!(bad.decode(Bytes::from(corrupt)).is_err());

        block.span.size = frame.len() as u32;
        assert_eq!(block.decode(Bytes::from(frame)).unwrap().as_ref(), data);
    }
}
