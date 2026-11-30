use crate::ofc::peer::archive::Archive;
use lru::LruCache;
use std::{
    num::NonZeroUsize,
    ops::Range,
    sync::Mutex,
    time::{Duration, Instant},
};

const WINDOW: Duration = Duration::from_secs(300);
const MAX_DEPLOYMENTS: usize = 128;
const MAX_RANGES: usize = 64;

type Deployment = (u64, u64, [u8; 32]);

pub(super) struct Demand(Mutex<LruCache<Deployment, Sample>>);

struct Sample {
    start: Instant,
    ranges: Vec<Range<u64>>,
    reads: u8,
    covered: u64,
}

impl Default for Demand {
    fn default() -> Self {
        Self(Mutex::new(LruCache::new(
            NonZeroUsize::new(MAX_DEPLOYMENTS).unwrap(),
        )))
    }
}

impl Demand {
    pub(super) fn observe(
        &self,
        archive: Archive,
        mut range: Range<u64>,
        logical_size: u64,
    ) -> bool {
        let Ok(mut samples) = self.0.try_lock() else {
            return false;
        };
        let sample = samples.get_or_insert_mut(
            (archive.project, archive.deployment, archive.digest),
            Sample::new,
        );
        if sample.start.elapsed() >= WINDOW {
            *sample = Sample::new();
        }
        let first = sample
            .ranges
            .partition_point(|existing| existing.end < range.start);
        let last = sample
            .ranges
            .partition_point(|existing| existing.start <= range.end);
        if first != last || sample.ranges.len() < MAX_RANGES {
            let mut replaced = 0;
            for previous in sample.ranges.drain(first..last) {
                range.start = range.start.min(previous.start);
                range.end = range.end.max(previous.end);
                replaced += previous.end - previous.start;
            }
            let new_bytes = range.end - range.start - replaced;
            sample.covered += new_bytes;
            sample.reads = sample.reads.saturating_add(u8::from(new_bytes > 0));
            sample.ranges.insert(first, range);
        }
        sample.reads >= 3 && sample.covered >= logical_size.div_ceil(4)
    }
}

impl Sample {
    fn new() -> Self {
        Self {
            start: Instant::now(),
            ranges: Vec::new(),
            reads: 0,
            covered: 0,
        }
    }
}
