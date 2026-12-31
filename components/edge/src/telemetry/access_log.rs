use super::detail::{DetailCache, DetailState};
use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};
use std::{
    borrow::Cow,
    collections::HashSet,
    fs::{File, OpenOptions, Permissions},
    io::{ErrorKind, Write},
    os::{
        fd::AsRawFd,
        unix::fs::{FileExt, OpenOptionsExt, PermissionsExt},
    },
    path::PathBuf,
    sync::{
        atomic::{AtomicUsize, Ordering},
        Arc,
    },
    thread::{self, JoinHandle},
    time::{Duration, SystemTime, UNIX_EPOCH},
};
use tokio::{
    sync::{mpsc, oneshot, OwnedSemaphorePermit, Semaphore},
    time::{Instant, MissedTickBehavior},
};

const MAX_ENTRIES: usize = 2048;
const MAX_BYTES: u64 = 4 * 1024 * 1024;
// Reserve bounded disk space for recent unacknowledged security decisions
// so ordinary traffic does not crowd WAF audits out during compaction.
const RESERVED_WAF_ENTRIES: usize = 128;
const QUEUE_CAPACITY: usize = 2048;
const QUEUE_BYTES: usize = 16 * 1024 * 1024;
const WAF_QUEUE_CAPACITY: usize = 256;
const WAF_QUEUE_BYTES: usize = 2 * 1024 * 1024;
const BATCH_SIZE: usize = 256;
const HEARTBEAT_BATCHES: usize = 64;
// Leave room for the controller to add site and region fields.
const BATCH_TARGET_BYTES: usize = 128 * 1024;
const FLUSH_INTERVAL: Duration = Duration::from_millis(100);
const REPORT_INTERVAL: Duration = Duration::from_secs(5);

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SiteMatch {
    pub route_id: u64,
    pub release_sequence: i64,
    pub payload_checksum: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub(crate) struct RequestFailure {
    pub reason: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub origin: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub attempts: Option<u32>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct NodeAccessLog {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) failure: Option<Box<RequestFailure>>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub request_id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub http_method: String,
    // A factual state only. The projection itself is never persisted here.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) detail_state: Option<DetailState>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub site_match: Option<SiteMatch>,
    pub logged_at_unix: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub logged_at_unix_us: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub started_at_unix_us: Option<i64>,
    pub remote_addr: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub peer_addr: Option<std::net::IpAddr>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub forwarded_client_ip: bool,
    pub host: String,
    pub path: String,
    pub user_agent: String,
    #[serde(default)]
    pub origin_fetched: bool,
    #[serde(default)]
    pub origin_bytes: u64,
    pub cache_status: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub cache_reason: Option<Cow<'static, str>>,
    pub status_code: i32,
    pub bytes_sent: i64,
    pub request_length: i64,
    pub request_time_ms: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tcp_rtt_us: Option<u32>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub origin_tcp_rtt_us: Option<u32>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tcp_min_rtt_us: Option<u32>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tcp_rtt_var_us: Option<u32>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tcp_retrans: Option<u32>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tcp_segs_out: Option<u32>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tls_handshake_ms: Option<u32>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub waf: Option<crate::policy::WafAudit>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub detections: Option<crate::policy::DetectionBatch>,
}

impl NodeAccessLog {
    fn heap_bytes(&self) -> usize {
        self.request_id.capacity()
            + self.http_method.capacity()
            + self.failure.as_ref().map_or(0, |f| {
                size_of::<RequestFailure>()
                    + f.reason.capacity()
                    + f.origin.as_ref().map_or(0, String::capacity)
            })
            + self
                .site_match
                .as_ref()
                .map_or(0, |site| site.payload_checksum.capacity())
            + self.remote_addr.capacity()
            + self.host.capacity()
            + self.path.capacity()
            + self.user_agent.capacity()
            + self.cache_status.capacity()
            + match &self.cache_reason {
                Some(Cow::Owned(code)) => code.capacity(),
                _ => 0,
            }
            + self.waf.as_ref().map_or(0, |waf| waf.heap_bytes())
            + self
                .detections
                .as_ref()
                .map_or(0, |batch| batch.heap_bytes())
    }
}

pub struct AccessLogBuffer {
    pub(crate) details: Arc<DetailCache>,
    sender: mpsc::Sender<QueuedLog>,
    budget: Arc<Semaphore>,
    waf_sender: mpsc::Sender<QueuedLog>,
    waf_budget: Arc<Semaphore>,
    dropped: Arc<AtomicUsize>,
    dropped_waf: Arc<AtomicUsize>,
}

struct QueuedLog {
    log: NodeAccessLog,
    _budget: OwnedSemaphorePermit,
}

pub struct AccessLogWriter {
    shutdown: Option<(oneshot::Sender<()>, JoinHandle<()>)>,
}

#[derive(Clone)]
pub struct AccessLogSpool {
    pub(crate) details: Arc<DetailCache>,
    state_dir: PathBuf,
}

#[derive(Serialize, Deserialize)]
pub struct LogEntry<Log = NodeAccessLog> {
    pub id: u128,
    pub log: Log,
}

/// Frozen before transmission: neither new records nor WAF-first compaction
/// may change a batch's identity, order or membership on retry.
#[derive(Serialize, Deserialize)]
pub struct AccessBatch {
    pub batch_id: String,
    pub issued_at: u64,
    pub entries: Vec<LogEntry>,
}

impl AccessLogBuffer {
    pub fn start(spool: AccessLogSpool) -> Result<(Self, AccessLogWriter)> {
        let (mut buffer, receiver, waf_receiver) = Self::channel(QUEUE_CAPACITY, QUEUE_BYTES);
        buffer.details = spool.details.clone();
        let (stop, shutdown) = oneshot::channel();
        let dropped = buffer.dropped.clone();
        let dropped_waf = buffer.dropped_waf.clone();
        let runtime = tokio::runtime::Builder::new_current_thread()
            .enable_time()
            .build()?;
        let thread = thread::Builder::new()
            .name("edge-access-log".into())
            .spawn(move || {
                runtime.block_on(write_logs(
                    spool,
                    receiver,
                    waf_receiver,
                    shutdown,
                    dropped,
                    dropped_waf,
                ))
            })
            .context("start access log writer")?;
        Ok((
            buffer,
            AccessLogWriter {
                shutdown: Some((stop, thread)),
            },
        ))
    }

    fn channel(
        capacity: usize,
        bytes: usize,
    ) -> (Self, mpsc::Receiver<QueuedLog>, mpsc::Receiver<QueuedLog>) {
        let (sender, receiver) = mpsc::channel(capacity);
        let (waf_sender, waf_receiver) = mpsc::channel(WAF_QUEUE_CAPACITY);
        let buffer = Self {
            details: Arc::default(),
            sender,
            budget: Arc::new(Semaphore::new(bytes)),
            waf_sender,
            waf_budget: Arc::new(Semaphore::new(WAF_QUEUE_BYTES)),
            dropped: Arc::new(AtomicUsize::new(0)),
            dropped_waf: Arc::new(AtomicUsize::new(0)),
        };
        (buffer, receiver, waf_receiver)
    }

    pub fn has_capacity(&self) -> bool {
        self.sender.capacity() > 0
    }

    pub fn push(&self, mut log: NodeAccessLog) {
        // Sanitize only new admissions. Existing frozen batches must replay
        // byte-for-byte, even if produced by a previous version.
        if let Some(i) = log.path.find(['?', '#']) {
            log.path.truncate(i);
        }
        if let Some(audit) = &mut log.waf {
            audit.request = None;
        }
        // Security decisions have a separately bounded queue so a burst of
        // routine access logs cannot silently evict an active WAF audit.
        let security = log.waf.is_some();
        let (sender, budget, dropped) = if security {
            (&self.waf_sender, &self.waf_budget, &self.dropped_waf)
        } else {
            (&self.sender, &self.budget, &self.dropped)
        };
        let queued = u32::try_from(log.heap_bytes()).ok().is_some_and(|bytes| {
            budget
                .clone()
                .try_acquire_many_owned(bytes)
                .is_ok_and(|permit| {
                    sender
                        .try_send(QueuedLog {
                            log,
                            _budget: permit,
                        })
                        .is_ok()
                })
        });
        if !queued {
            dropped.fetch_add(1, Ordering::Relaxed);
        }
    }
}

impl Drop for AccessLogWriter {
    fn drop(&mut self) {
        if let Some((stop, thread)) = self.shutdown.take() {
            let _ = stop.send(());
            if thread.join().is_err() {
                tracing::error!("access log writer stopped unexpectedly");
            }
        }
    }
}

async fn write_logs(
    spool: AccessLogSpool,
    mut receiver: mpsc::Receiver<QueuedLog>,
    mut waf_receiver: mpsc::Receiver<QueuedLog>,
    mut shutdown: oneshot::Receiver<()>,
    dropped: Arc<AtomicUsize>,
    dropped_waf: Arc<AtomicUsize>,
) {
    let mut batch = Vec::with_capacity(BATCH_SIZE);
    let mut flush_clock = tokio::time::interval_at(Instant::now() + FLUSH_INTERVAL, FLUSH_INTERVAL);
    flush_clock.set_missed_tick_behavior(MissedTickBehavior::Skip);
    let mut report_clock =
        tokio::time::interval_at(Instant::now() + REPORT_INTERVAL, REPORT_INTERVAL);
    report_clock.set_missed_tick_behavior(MissedTickBehavior::Skip);
    let mut disk_failures = DiskFailures::default();
    let mut ordinary_open = true;
    let mut waf_open = true;
    while ordinary_open || waf_open {
        tokio::select! {
            biased;
            _ = &mut shutdown => {
                receiver.close();
                waf_receiver.close();
                break;
            }
            // Report queue saturation even during continuous WAF traffic;
            // prioritizing reads over this clock would starve error reports.
            _ = report_clock.tick() => {
                spool.details.expire();
                disk_failures.report(&dropped, &dropped_waf);
            },
            log = waf_receiver.recv(), if waf_open => {
                match log {
                    Some(log) => batch.push(log),
                    None => waf_open = false,
                }
                if batch.len() >= BATCH_SIZE {
                    flush(&spool, &mut batch, &mut disk_failures);
                }
            }
            _ = flush_clock.tick() => flush(&spool, &mut batch, &mut disk_failures),
            log = receiver.recv(), if ordinary_open => {
                match log {
                    Some(log) => batch.push(log),
                    None => ordinary_open = false,
                }
                if batch.len() >= BATCH_SIZE {
                    flush(&spool, &mut batch, &mut disk_failures);
                }
            }
        }
    }
    while let Some(log) = waf_receiver.recv().await {
        batch.push(log);
        if batch.len() >= BATCH_SIZE {
            flush(&spool, &mut batch, &mut disk_failures);
        }
    }
    while let Some(log) = receiver.recv().await {
        batch.push(log);
        if batch.len() >= BATCH_SIZE {
            flush(&spool, &mut batch, &mut disk_failures);
        }
    }
    flush(&spool, &mut batch, &mut disk_failures);
    disk_failures.report(&dropped, &dropped_waf);
}

#[derive(Default)]
struct DiskFailures {
    entries: usize,
    last_error: Option<anyhow::Error>,
}

impl DiskFailures {
    fn report(&mut self, dropped: &AtomicUsize, dropped_waf: &AtomicUsize) {
        let security_rejected = dropped_waf.swap(0, Ordering::Relaxed);
        if security_rejected > 0 {
            tracing::error!(security_rejected, "WAF audit queue admission exhausted");
        }
        let rejected = dropped.swap(0, Ordering::Relaxed);
        if rejected > 0 {
            tracing::warn!(rejected, "access logs dropped at memory queue admission");
        }
        if let Some(error) = self.last_error.take() {
            let entries = std::mem::take(&mut self.entries);
            tracing::warn!(entries, error = %format_args!("{error:#}"), "access log batches could not be persisted");
        }
    }
}

fn flush(spool: &AccessLogSpool, batch: &mut Vec<QueuedLog>, failures: &mut DiskFailures) {
    if !batch.is_empty() {
        let entries = batch.len();
        if let Err(error) = spool.write_batch(batch.iter().map(|entry| &entry.log)) {
            failures.entries += entries;
            failures.last_error = Some(error);
        }
        batch.clear();
    }
}

impl AccessLogSpool {
    pub fn persistent(state_dir: impl Into<PathBuf>) -> Self {
        Self {
            details: Arc::default(),
            state_dir: state_dir.into(),
        }
    }

    fn lock(&self) -> Result<File> {
        let file = OpenOptions::new()
            .create(true)
            .truncate(false)
            .read(true)
            .write(true)
            .open(self.state_dir.join("access-logs.lock"))?;
        // The lock also serializes writes while old and new processes overlap during FD handoff.
        if unsafe { libc::flock(file.as_raw_fd(), libc::LOCK_EX) } != 0 {
            return Err(std::io::Error::last_os_error()).context("lock access log spool");
        }
        Ok(file)
    }

    fn path(&self) -> PathBuf {
        self.state_dir.join("access-logs.jsonl")
    }

    fn read(&self) -> Result<Vec<u8>> {
        match std::fs::read(self.path()) {
            Ok(bytes) => Ok(bytes),
            Err(error) if error.kind() == ErrorKind::NotFound => Ok(vec![]),
            Err(error) => Err(error.into()),
        }
    }

    fn replace_lines<'a>(&self, lines: impl Iterator<Item = &'a [u8]>) -> Result<()> {
        let mut file = tempfile::NamedTempFile::new_in(&self.state_dir)?;
        {
            let mut writer = std::io::BufWriter::new(file.as_file_mut());
            for line in lines {
                writer.write_all(line)?;
                writer.write_all(b"\n")?;
            }
            writer.flush()?;
        }
        file.as_file().sync_data()?;
        file.persist(self.path())?;
        Ok(())
    }

    fn write_batch<'a>(&self, logs: impl IntoIterator<Item = &'a NodeAccessLog>) -> Result<()> {
        let mut encoded = Vec::new();
        for log in logs {
            serde_json::to_writer(
                &mut encoded,
                &LogEntry {
                    id: rand::random(),
                    log,
                },
            )?;
            encoded.push(b'\n');
        }
        let _lock = self.lock()?;
        let file = OpenOptions::new()
            .create(true)
            .read(true)
            .append(true)
            .mode(0o600)
            .open(self.path())?;
        let metadata = file.metadata()?;
        if metadata.permissions().mode() & 0o077 != 0 {
            file.set_permissions(Permissions::from_mode(0o600))?;
        }
        let previous_len = metadata.len();
        let mut last_byte = [b'\n'];
        if previous_len > 0 {
            file.read_exact_at(&mut last_byte, previous_len - 1)?;
        }
        let separator = last_byte != [b'\n'];
        if previous_len + encoded.len() as u64 + u64::from(separator) > MAX_BYTES {
            let previous = self.read()?;
            let entries = lines(&previous).chain(lines(&encoded)).collect::<Vec<_>>();
            let mut selected = vec![false; entries.len()];
            let mut used = 0u64;
            let mut count = 0usize;
            let mut reserved = 0usize;
            for (index, line) in entries.iter().enumerate().rev() {
                let size = line.len() as u64 + 1;
                if reserved < RESERVED_WAF_ENTRIES && is_waf_entry(line) && size <= MAX_BYTES - used
                {
                    selected[index] = true;
                    used += size;
                    count += 1;
                    reserved += 1;
                }
            }
            for (index, line) in entries.iter().enumerate().rev() {
                let size = line.len() as u64 + 1;
                if count >= MAX_ENTRIES || used >= MAX_BYTES {
                    break;
                }
                if !selected[index] && size <= MAX_BYTES - used {
                    selected[index] = true;
                    used += size;
                    count += 1;
                }
            }
            return self.replace_lines(
                entries
                    .into_iter()
                    .zip(selected)
                    .filter_map(|(line, keep)| keep.then_some(line)),
            );
        }
        let append = |mut file: &File| {
            if separator {
                file.write_all(b"\n")?;
            }
            file.write_all(&encoded)?;
            file.sync_data()
        };
        for attempt in 0..2 {
            if let Err(error) = append(&file) {
                file.set_len(previous_len)
                    .with_context(|| format!("roll back access log append after {error}"))?;
                if attempt == 1 {
                    return Err(error).context("persist access log batch");
                }
            } else {
                break;
            }
        }
        Ok(())
    }

    #[cfg(test)]
    fn peek(&self, limit: usize) -> Result<Vec<LogEntry>> {
        Ok(self
            .selected(limit, &HashSet::new())?
            .into_iter()
            .map(|(entry, _)| entry)
            .collect())
    }

    fn selected(&self, limit: usize, frozen: &HashSet<u128>) -> Result<Vec<(LogEntry, usize)>> {
        let bytes = self.read()?;
        let mut security = Vec::new();
        let mut routine = Vec::new();
        for line in lines(&bytes) {
            let Ok(entry) = serde_json::from_slice::<LogEntry>(line) else {
                continue;
            };
            if frozen.contains(&entry.id) {
                continue;
            }
            if entry.log.waf.is_some() {
                security.push((entry, line.len()));
                if security.len() == limit {
                    break;
                }
            } else if routine.len() < limit {
                routine.push((entry, line.len()));
            }
        }
        Ok(security.into_iter().chain(routine).take(limit).collect())
    }

    fn inflight(&self) -> PathBuf {
        self.state_dir.join("access-logs.inflight.json")
    }

    fn pending(&self) -> Result<(Vec<AccessBatch>, usize)> {
        let bytes = match std::fs::read(self.inflight()) {
            Ok(bytes) => bytes,
            Err(error) if error.kind() == ErrorKind::NotFound => return Ok((Vec::new(), 0)),
            Err(error) => return Err(error.into()),
        };
        let batches: Vec<AccessBatch> =
            serde_json::from_slice(&bytes).context("decode frozen access log batches")?;
        let mut ids = HashSet::new();
        anyhow::ensure!(
            batches.len() <= HEARTBEAT_BATCHES
                && batches.iter().all(|batch| !batch.batch_id.is_empty()
                    && ids.insert(&batch.batch_id)
                    && !batch.entries.is_empty()
                    && batch.entries.len() <= BATCH_SIZE),
            "invalid frozen access log batches"
        );
        Ok((batches, bytes.len()))
    }

    pub fn deliveries(&self, limit: usize) -> Result<Vec<AccessBatch>> {
        let _lock = self.lock()?;
        let (mut pending, snapshot_bytes) = self.pending()?;
        // A missing receipt holds its own batch, not every later log. Disk
        // compaction may have evicted frozen entries from the main spool.
        let frozen: HashSet<_> = pending
            .iter()
            .flat_map(|b| b.entries.iter().map(|e| e.id))
            .collect();
        let mut room = (MAX_BYTES as usize).saturating_sub(snapshot_bytes);
        if frozen.len() >= limit || pending.len() == HEARTBEAT_BATCHES || room == 0 {
            return Ok(pending);
        }
        let mut selected = self
            .selected(limit - frozen.len(), &frozen)?
            .into_iter()
            .filter(|(_, size)| {
                if *size >= room {
                    return false;
                }
                room -= *size + 1;
                true
            })
            .peekable();
        if selected.peek().is_none() {
            return Ok(pending);
        }
        let issued_at = SystemTime::now().duration_since(UNIX_EPOCH)?.as_secs();
        while pending.len() < HEARTBEAT_BATCHES && selected.peek().is_some() {
            let mut entries = Vec::new();
            let mut bytes = 0;
            // A single long record travels alone. Splitting it would break
            // request identity; an unsuccessful delivery stays in the spool.
            while let Some((entry, size)) = selected.next_if(|(_, size)| {
                entries.len() < BATCH_SIZE && (bytes == 0 || bytes + size <= BATCH_TARGET_BYTES)
            }) {
                entries.push(entry);
                bytes += size;
            }
            pending.push(AccessBatch {
                batch_id: crate::telemetry::new_log_id(),
                issued_at,
                entries,
            });
        }
        crate::config::persist_private_json(&self.inflight(), &pending)?;
        Ok(pending)
    }

    pub fn commit(&self, batch_ids: Vec<String>) -> Result<()> {
        #[derive(Deserialize)]
        struct EntryId {
            id: u128,
        }
        let _lock = self.lock()?;
        let (mut pending, _) = self.pending()?;
        let mut acknowledged = HashSet::new();
        pending.retain(|batch| {
            if !batch_ids.contains(&batch.batch_id) {
                return true;
            }
            acknowledged.extend(batch.entries.iter().map(|entry| entry.id));
            false
        });
        if acknowledged.is_empty() {
            return Ok(());
        }
        let bytes = self.read()?;
        self.replace_lines(lines(&bytes).filter(|line| {
            serde_json::from_slice::<EntryId>(line)
                .is_ok_and(|entry| !acknowledged.contains(&entry.id))
        }))?;
        // Persist the spool rename first. A crash between renames will replay
        // the old batch ID, never resubmit its entries under a new identity.
        File::open(&self.state_dir)?.sync_all()?;
        crate::config::persist_private_json(&self.inflight(), &pending)
    }
}

fn is_waf_entry(line: &[u8]) -> bool {
    // Compaction runs only when the on-disk spool reaches its 4 MiB limit.
    serde_json::from_slice::<LogEntry>(line).is_ok_and(|entry| entry.log.waf.is_some())
}

fn lines(bytes: &[u8]) -> impl DoubleEndedIterator<Item = &[u8]> {
    bytes
        .split(|&byte| byte == b'\n')
        .filter(|line| !line.is_empty())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn log(path: &str) -> NodeAccessLog {
        NodeAccessLog {
            failure: None,
            request_id: String::new(),
            detail_state: None,
            http_method: String::new(),
            site_match: None,
            logged_at_unix: 100,
            logged_at_unix_us: None,
            started_at_unix_us: None,
            remote_addr: "192.0.2.1".into(),
            peer_addr: None,
            forwarded_client_ip: false,
            host: "example.com".into(),
            path: path.into(),
            user_agent: "curl/8".into(),
            origin_fetched: false,
            origin_bytes: 0,
            cache_status: "-".into(),
            cache_reason: None,
            status_code: 200,
            bytes_sent: 123,
            request_length: 45,
            request_time_ms: 6,
            tcp_rtt_us: None,
            origin_tcp_rtt_us: None,
            tcp_min_rtt_us: None,
            tcp_rtt_var_us: None,
            tcp_retrans: None,
            tcp_segs_out: None,
            tls_handshake_ms: None,
            waf: None,
            detections: None,
        }
    }

    #[test]
    fn request_id_survives_retry_and_coexists_with_legacy_logs() {
        let dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(dir.path());
        let mut identified = log("/current");
        identified.request_id = "000000000000000000000000000000ab".into();
        identified.started_at_unix_us = Some(99_999_999);
        identified.logged_at_unix_us = Some(100_000_123);
        identified.peer_addr = Some("2001:db8::1".parse().unwrap());
        identified.forwarded_client_ip = true;
        identified.http_method = "PATCH".into();
        let original_bytes = identified.heap_bytes();
        identified.site_match = Some(SiteMatch {
            route_id: 51,
            release_sequence: 101,
            payload_checksum: "af".repeat(32),
        });
        assert_eq!(identified.heap_bytes(), original_bytes + 64);
        spool.write_batch([&log("/legacy"), &identified]).unwrap();
        let batch = spool.peek(2).unwrap();
        assert_eq!(batch.len(), 2);
        assert!(serde_json::to_value(&batch[0].log)
            .unwrap()
            .get("request_id")
            .is_none());
        let reopened = AccessLogSpool::persistent(dir.path());
        let retry = reopened.peek(2).unwrap();
        assert_eq!(retry[1].id, batch[1].id);
        assert!(retry[0].log.site_match.is_none());
        assert!(retry[0].log.http_method.is_empty());
        assert!(serde_json::to_value(&retry[0].log)
            .unwrap()
            .get("http_method")
            .is_none());
        assert_eq!(retry[1].log.http_method, "PATCH");
        assert_eq!(retry[0].log.peer_addr, None);
        assert!(!retry[0].log.forwarded_client_ip);
        assert_eq!(retry[1].log.peer_addr, identified.peer_addr);
        assert!(retry[1].log.forwarded_client_ip);
        assert_eq!(retry[0].log.logged_at_unix_us, None);
        assert_eq!(retry[0].log.started_at_unix_us, None);
        assert_eq!(retry[1].log.started_at_unix_us, Some(99_999_999));
        assert_eq!(retry[1].log.logged_at_unix_us, Some(100_000_123));
        let site = retry[1].log.site_match.as_ref().unwrap();
        assert_eq!((site.route_id, site.release_sequence), (51, 101));
        assert_eq!(site.payload_checksum, "af".repeat(32));
        assert_eq!(
            serde_json::to_value(&retry[1].log).unwrap()["request_id"],
            identified.request_id
        );
        let delivery = reopened.deliveries(2).unwrap().pop().unwrap();
        assert_eq!(delivery.entries[1].id, batch[1].id);
        reopened.commit(vec![delivery.batch_id]).unwrap();
        assert!(reopened.peek(2).unwrap().is_empty());
    }

    #[test]
    fn writer_flushes_at_low_load_and_drains_on_shutdown() {
        let state_dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(state_dir.path());
        let (buffer, writer) = AccessLogBuffer::start(spool.clone()).unwrap();
        buffer.push(log("/first"));
        let deadline = std::time::Instant::now() + Duration::from_secs(3);
        let first = loop {
            if let Some(entry) = spool.deliveries(1).unwrap().pop() {
                break entry;
            }
            assert!(
                std::time::Instant::now() < deadline,
                "low-volume batch was not flushed"
            );
            thread::sleep(Duration::from_millis(10));
        };
        assert_eq!(first.entries[0].log.path, "/first");
        for index in 0..=BATCH_SIZE {
            buffer.push(log(&format!("/next-{index}")));
        }
        drop(writer);

        let reopened = AccessLogSpool::persistent(state_dir.path());
        reopened.commit(vec![first.batch_id]).unwrap();
        let remaining = reopened.peek(MAX_ENTRIES).unwrap();
        assert_eq!(remaining.len(), BATCH_SIZE + 1);
        for (index, entry) in remaining.iter().enumerate() {
            assert_eq!(entry.log.path, format!("/next-{index}"));
        }
        let deliveries = reopened.deliveries(MAX_ENTRIES).unwrap();
        assert_eq!(deliveries.len(), 2);
        reopened
            .commit(deliveries.into_iter().map(|batch| batch.batch_id).collect())
            .unwrap();
        assert!(reopened.peek(1).unwrap().is_empty());
    }

    #[test]
    fn unconfirmed_batch_does_not_hold_back_new_logs_or_take_their_receipts() {
        let dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(dir.path());
        spool.write_batch([&log("/pending")]).unwrap();
        let first = spool.deliveries(2).unwrap();
        let frozen = serde_json::to_vec(&first[0]).unwrap();
        spool
            .write_batch([&log("/later"), &blocked("/priority")])
            .unwrap();

        let retry = spool.deliveries(2).unwrap();
        assert_eq!(retry.len(), 2);
        assert_eq!(serde_json::to_vec(&retry[0]).unwrap(), frozen);
        assert_eq!(retry[1].entries.len(), 1);
        assert_eq!(retry[1].entries[0].log.path, "/priority");
        let reopened = AccessLogSpool::persistent(dir.path());
        assert_eq!(
            serde_json::to_vec(&reopened.deliveries(2).unwrap()).unwrap(),
            serde_json::to_vec(&retry).unwrap()
        );
        reopened.commit(vec![retry[1].batch_id.clone()]).unwrap();
        let next = reopened.deliveries(2).unwrap();
        assert_eq!(serde_json::to_vec(&next[0]).unwrap(), frozen);
        assert_eq!(next[1].entries[0].log.path, "/later");
        reopened.commit(vec![next[1].batch_id.clone()]).unwrap();
        assert_eq!(
            serde_json::to_vec(&reopened.deliveries(2).unwrap()).unwrap(),
            serde_json::to_vec(&first).unwrap()
        );
    }

    #[test]
    fn frozen_batches_survive_restart_partial_receipts_and_compaction() {
        let dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(dir.path());
        let row = log("/pending");
        spool
            .write_batch(std::iter::repeat_n(&row, BATCH_SIZE + 1))
            .unwrap();
        let sent = spool.deliveries(MAX_ENTRIES).unwrap();
        assert_eq!(sent.len(), 2);
        assert_ne!(sent[0].batch_id, sent[1].batch_id);
        let metadata = std::fs::metadata(spool.inflight()).unwrap();
        assert_eq!(metadata.permissions().mode() & 0o777, 0o600);
        let large = log(&"x".repeat(4096));
        for _ in 0..5 {
            spool
                .write_batch(std::iter::repeat_n(&large, BATCH_SIZE))
                .unwrap();
        }
        spool.write_batch([&blocked("/new")]).unwrap();
        let reopened = AccessLogSpool::persistent(dir.path());
        let retry = reopened.deliveries(MAX_ENTRIES).unwrap();
        assert_eq!(
            serde_json::to_vec(&sent).unwrap(),
            serde_json::to_vec(&retry[..sent.len()]).unwrap()
        );
        assert_eq!(retry[sent.len()].entries[0].log.path, "/new");
        let ack = sent[0].batch_id.clone();
        reopened.commit(vec![ack.clone(), ack.clone()]).unwrap();
        reopened.commit(vec![ack, "other".into()]).unwrap();
        let remaining = reopened.deliveries(MAX_ENTRIES).unwrap();
        assert_eq!(
            serde_json::to_vec(&sent[1..]).unwrap(),
            serde_json::to_vec(&remaining[..1]).unwrap()
        );
        reopened.commit(vec![sent[1].batch_id.clone()]).unwrap();
        let next = reopened.deliveries(MAX_ENTRIES).unwrap();
        assert_eq!(next[0].entries[0].log.path, "/new");
        assert!(next
            .iter()
            .flat_map(|b| &b.entries)
            .all(|e| e.log.path != "/pending"));
    }

    #[test]
    fn spool_sizes_batches_before_freezing_without_dropping_long_records() {
        let dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(dir.path());
        let normal = log(&"a".repeat(BATCH_TARGET_BYTES / 3));
        let long = log(&"b".repeat(BATCH_TARGET_BYTES));
        spool
            .write_batch([&normal, &normal, &normal, &long, &normal])
            .unwrap();
        let groups = spool.deliveries(5).unwrap();
        assert_eq!(
            groups.iter().map(|b| b.entries.len()).collect::<Vec<_>>(),
            [2, 1, 1, 1]
        );
        assert_eq!(groups[2].entries[0].log.path, long.path);
        spool
            .commit(groups.into_iter().map(|b| b.batch_id).collect())
            .unwrap();
        assert!(spool.peek(5).unwrap().is_empty());
    }

    #[test]
    fn corrupt_inflight_file_does_not_reissue_pending_records() {
        let dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(dir.path());
        spool.write_batch([&log("/original")]).unwrap();
        let sent = spool.deliveries(1).unwrap();
        std::fs::write(spool.inflight(), b"[").unwrap();
        assert!(spool.deliveries(1).is_err());
        assert!(spool.commit(vec![sent[0].batch_id.clone()]).is_err());
        assert_eq!(spool.peek(1).unwrap()[0].log.path, "/original");
    }

    #[test]
    fn queue_drops_new_entries_at_count_or_byte_limit() {
        let first = log("/first");
        let (buffer, mut receiver, _waf_receiver) = AccessLogBuffer::channel(1, QUEUE_BYTES);
        buffer.push(first.clone());
        buffer.push(log("/count-limited"));
        assert_eq!(buffer.dropped.load(Ordering::Relaxed), 1);
        assert_eq!(receiver.try_recv().unwrap().log.path, "/first");
        assert!(receiver.try_recv().is_err());

        let (buffer, mut receiver, _waf_receiver) = AccessLogBuffer::channel(2, first.heap_bytes());
        buffer.push(first.clone());
        let in_flight = receiver.try_recv().unwrap();
        buffer.push(first.clone());
        assert_eq!(buffer.dropped.load(Ordering::Relaxed), 1);
        assert!(receiver.try_recv().is_err());
        drop(in_flight);
        buffer.push(first);
        assert_eq!(receiver.try_recv().unwrap().log.path, "/first");
    }

    fn blocked(path: &str) -> NodeAccessLog {
        let mut entry = log(path);
        entry.waf = Some(crate::policy::WafAudit {
            action: "blocked".into(),
            reason: "injected WAF audit under load".into(),
            method: "POST".into(),
            https: true,
            flow_id: 1,
            flow_name: String::new(),
            flow_node_id: String::new(),
            attack_group_id: None,
            attack_group_name: String::new(),
            anomaly_score: 0,
            rules: Vec::new(),
            request: None,
            scef: None,
            detections: Default::default(),
        });
        entry
    }

    #[test]
    fn attachment_limits_apply_to_encoded_heartbeat_and_count() {
        use crate::telemetry::detail::{BodyState, HeaderField, Projection};
        for (fields, expected) in [(0, 32), (200, 0)] {
            let cache = DetailCache::default();
            cache.refresh(Some("security_v1"));
            let mut group = AccessBatch {
                batch_id: crate::telemetry::new_log_id(),
                issued_at: 100,
                entries: Vec::new(),
            };
            for id in 1..=45 {
                let mut row = blocked("/sample");
                row.request_id = format!("{id:032x}");
                row.detail_state = Some(cache.capture(&row.request_id, || {
                    Projection {
                        query: None,
                        query_truncated: false,
                        headers: (0..fields)
                            .map(|_| HeaderField {
                                name: "x".repeat(120),
                                value: None,
                            })
                            .collect(),
                        headers_truncated: false,
                        body_state: BodyState::Absent,
                        body: None,
                        body_encoding: None,
                        body_truncated: false,
                    }
                }));
                group.entries.push(LogEntry { id, log: row });
            }
            let pending = [group];
            let selected = cache.take(&pending);
            if expected > 0 {
                assert_eq!(selected.len(), expected);
            } else {
                assert!((1..32).contains(&selected.len()));
            }
            assert!(serde_json::to_vec(&selected).unwrap().len() <= 512 * 1024);
            assert!(cache.take(&pending).is_empty());
        }
    }

    #[test]
    fn attachment_is_volatile_and_never_changes_the_fixed_batch() {
        use crate::telemetry::detail::{BodyState, Projection};
        let dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(dir.path());
        let (buffer, writer) = AccessLogBuffer::start(spool.clone()).unwrap();
        spool.details.refresh(Some("security_v1"));
        let mut row = blocked("/sample?local=PRIVATE");
        row.request_id = crate::telemetry::new_log_id();
        row.waf.as_mut().unwrap().request = Some(openflare_security::audit::RequestPreview {
            message: "PRIVATE".into(),
            truncated: false,
            body_omitted: false,
        });
        row.detail_state = Some(buffer.details.capture(&row.request_id, || Projection {
            query: None,
            query_truncated: false,
            headers: vec![],
            headers_truncated: false,
            body_state: BodyState::Projected,
            body: Some(r#"{"page":"734"}"#.into()),
            body_encoding: None,
            body_truncated: false,
        }));
        buffer.push(row);
        drop(writer);
        let pending = spool.deliveries(1).unwrap();
        let before = serde_json::to_vec(&pending).unwrap();
        for file in [spool.path(), spool.inflight()] {
            let data = std::fs::read_to_string(file).unwrap();
            assert!(!data.contains("PRIVATE") && !data.contains("page"));
            assert!(data.contains("collected"));
        }
        let details = spool.details.take(&pending);
        assert_eq!(details.len(), 1);
        let wire = serde_json::to_value(&details[0]).unwrap();
        assert_eq!(wire["batch_id"], pending[0].batch_id);
        assert_eq!(wire["request_id"], pending[0].entries[0].log.request_id);
        assert!(wire["body"].as_str().unwrap().contains("734"));
        assert!(spool.details.take(&pending).is_empty());
        let restarted = AccessLogSpool::persistent(dir.path());
        let retry = restarted.deliveries(1).unwrap();
        assert_eq!(serde_json::to_vec(&retry).unwrap(), before);
        assert!(restarted.details.take(&retry).is_empty());
    }

    #[test]
    fn detection_events_share_one_request_and_survive_spool_replay() {
        let dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(dir.path());
        let mut record = blocked("/synthetic");
        record.request_id = crate::telemetry::new_log_id();
        let waf = record.waf.as_mut().unwrap();
        waf.rules = [1, 2]
            .into_iter()
            .map(|id| openflare_security::audit::RuleMatch {
                id,
                category: "fixture".into(),
                message: "fixture".into(),
                level: "observe".into(),
            })
            .collect();
        let events = waf.take_detections();
        let baseline = record.heap_bytes();
        record.detections = Some(events);
        assert!(record.heap_bytes() > baseline);
        spool.write_batch([&record]).unwrap();
        let reopened = AccessLogSpool::persistent(dir.path());
        let batch = reopened.peek(10).unwrap();
        assert_eq!(batch.len(), 1);
        let replay = &batch[0].log;
        assert_eq!(replay.request_id, record.request_id);
        assert_eq!(replay.detections, record.detections);
        let wire = serde_json::to_value(replay).unwrap();
        let events = wire["detections"]["events"].as_array().unwrap();
        assert_eq!(events.len(), 2);
        assert_ne!(events[0]["event_id"], events[1]["event_id"]);
        assert_ne!(events[0]["event_id"], wire["request_id"]);
        assert!(wire["waf"].get("detections").is_none());
    }

    #[test]
    fn waf_audit_is_admitted_when_routine_access_queue_is_full() {
        let (buffer, mut regular, mut security) = AccessLogBuffer::channel(1, QUEUE_BYTES);
        buffer.push(log("/first"));
        buffer.push(log("/ordinary-dropped"));
        buffer.push(blocked("/waf-priority"));
        assert_eq!(buffer.dropped.load(Ordering::Relaxed), 1);
        assert_eq!(buffer.dropped_waf.load(Ordering::Relaxed), 0);
        assert_eq!(regular.try_recv().unwrap().log.path, "/first");
        let priority = security.try_recv().unwrap().log;
        assert_eq!(priority.path, "/waf-priority");
        assert_eq!(priority.waf.unwrap().action, "blocked");
    }

    #[test]
    fn waf_audit_admission_is_bounded_and_reports_security_losses() {
        let (buffer, _regular, mut security) = AccessLogBuffer::channel(1, QUEUE_BYTES);
        for index in 0..=WAF_QUEUE_CAPACITY {
            buffer.push(blocked(&format!("/audit-{index}")));
        }
        assert_eq!(buffer.dropped_waf.load(Ordering::Relaxed), 1);
        assert_eq!(buffer.dropped.load(Ordering::Relaxed), 0);
        for index in 0..WAF_QUEUE_CAPACITY {
            assert_eq!(
                security.try_recv().unwrap().log.path,
                format!("/audit-{index}")
            );
        }
        assert!(security.try_recv().is_err());
    }

    #[test]
    fn compaction_retains_newest_entries_and_spool_permissions() {
        let state_dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(state_dir.path());
        let old = log(&"x".repeat(4096));
        for _ in 0..4 {
            spool
                .write_batch(std::iter::repeat_n(&old, BATCH_SIZE))
                .unwrap();
        }
        spool.write_batch([&log("/newest")]).unwrap();
        let retained = spool.peek(MAX_ENTRIES + 1).unwrap();
        let metadata = std::fs::metadata(spool.path()).unwrap();
        assert!(retained.len() < BATCH_SIZE * 4 + 1);
        assert_eq!(retained.last().unwrap().log.path, "/newest");
        assert!(metadata.len() <= MAX_BYTES);
        assert_eq!(metadata.permissions().mode() & 0o777, 0o600);
    }

    #[test]
    fn heartbeat_peek_prioritizes_waf_audit_over_earlier_routine_traffic() {
        let state_dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(state_dir.path());
        spool
            .write_batch([&log("/old-normal"), &blocked("/urgent-waf")])
            .unwrap();
        let delivery = spool.deliveries(1).unwrap().pop().unwrap();
        let first = delivery.entries;
        assert_eq!(first.len(), 1);
        assert_eq!(first[0].log.path, "/urgent-waf");
        spool.commit(vec![delivery.batch_id]).unwrap();
        let next = spool.peek(1).unwrap();
        assert_eq!(next.len(), 1);
        assert_eq!(next[0].log.path, "/old-normal");
    }

    #[test]
    fn waf_audit_survives_regular_spool_compaction_until_acknowledged() {
        let state_dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(state_dir.path());
        spool.write_batch([&blocked("/security-incident")]).unwrap();
        let routine = log(&"n".repeat(4096));
        for _ in 0..6 {
            spool
                .write_batch(std::iter::repeat_n(&routine, BATCH_SIZE))
                .unwrap();
        }
        let delivery = spool.deliveries(1).unwrap().pop().unwrap();
        let urgent = delivery.entries;
        assert_eq!(urgent.len(), 1);
        assert_eq!(urgent[0].log.path, "/security-incident");
        assert!(urgent[0].log.waf.is_some());
        spool.commit(vec![delivery.batch_id]).unwrap();
        assert!(spool
            .peek(MAX_ENTRIES)
            .unwrap()
            .iter()
            .all(|entry| entry.log.waf.is_none()));
    }

    #[test]
    fn oversized_line_does_not_evict_the_existing_spool() {
        let state_dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(state_dir.path());
        let oversized = log(&"x".repeat(MAX_BYTES as usize));
        spool.write_batch([&log("/first")]).unwrap();
        spool.write_batch([&oversized, &log("/last")]).unwrap();
        let batch = spool.peek(MAX_ENTRIES).unwrap();
        assert_eq!(batch.len(), 2);
        assert_eq!(batch[0].log.path, "/first");
        assert_eq!(batch[1].log.path, "/last");
    }

    #[test]
    fn append_does_not_join_legacy_incomplete_line() {
        let state_dir = tempfile::tempdir().unwrap();
        let spool = AccessLogSpool::persistent(state_dir.path());
        let old = LogEntry {
            id: 1,
            log: log("/old"),
        };
        let mut partial = serde_json::to_vec(&old).unwrap();
        partial.extend_from_slice(b"\n{\"id\":2,");
        std::fs::write(spool.path(), partial).unwrap();
        spool.write_batch([&log("/new")]).unwrap();
        let batch = spool.peek(2).unwrap();
        assert_eq!(batch.len(), 2);
        assert_eq!(batch[0].log.path, "/old");
        assert_eq!(batch[1].log.path, "/new");
    }
}
