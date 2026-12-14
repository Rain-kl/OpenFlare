//! Optional data is never part of the immutable Edge spool or batch digest.
//! Deliver at most once; a failed upload leaves the ordinary batch untouched.
use super::access_log::AccessBatch;
use serde::{Deserialize, Serialize};
use std::{
    collections::HashMap,
    sync::{
        atomic::{AtomicBool, Ordering},
        Mutex,
    },
    time::{Duration, Instant},
};

const MAX_ITEMS: usize = 128;
const MAX_ATTACHMENTS: usize = 32;
const MAX_UPLOAD_BYTES: usize = 512 * 1024;
const LEASE: Duration = Duration::from_secs(30);

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub(crate) enum DetailState {
    Disabled,
    NotObserved,
    Collected,
    OverLimit,
}

#[derive(Debug, PartialEq, Eq, Serialize)]
#[serde(rename_all = "snake_case")]
pub(crate) enum BodyState {
    Absent,
    NotObserved,
    OverLimit,
    Projected,
}

#[derive(Serialize)]
pub(crate) struct HeaderField {
    pub name: String,
    pub value: Option<String>,
}

#[derive(Serialize)]
pub(crate) struct Projection {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub query: Option<String>,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub query_truncated: bool,
    pub headers: Vec<HeaderField>,
    pub headers_truncated: bool,
    pub body_state: BodyState,
    pub body: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub body_encoding: Option<&'static str>,
    #[serde(skip_serializing_if = "std::ops::Not::not")]
    pub body_truncated: bool,
}

#[derive(Serialize)]
pub(crate) struct Attachment {
    batch_id: String,
    request_id: String,
    #[serde(flatten)]
    content: Projection,
}

struct Entry {
    observed: Instant,
    content: Projection,
}

#[derive(Default)]
struct Pending {
    lease: Option<Instant>,
    entries: HashMap<String, Entry>,
}

pub(crate) struct DetailCache {
    builders: tokio::sync::Semaphore,
    enabled: AtomicBool,
    pending: Mutex<Pending>,
}

impl Default for DetailCache {
    fn default() -> Self {
        Self {
            builders: tokio::sync::Semaphore::new(8),
            enabled: AtomicBool::default(),
            pending: Mutex::default(),
        }
    }
}

impl DetailCache {
    // Only a fresh authenticated controller response may opt in. Missing,
    // unknown or malformed grants revoke the lease without affecting ACKs.
    pub(crate) fn refresh(&self, scope: Option<&str>) {
        let enabled = scope == Some("security_v1");
        if !enabled {
            self.enabled.store(false, Ordering::Release);
        }
        if let Ok(mut pending) = self.pending.lock() {
            let now = Instant::now();
            if !enabled || pending.lease.is_none_or(|end| end <= now) {
                pending.entries.clear();
            }
            pending.lease = enabled.then(|| now + LEASE);
            self.enabled.store(enabled, Ordering::Release);
        } else {
            self.enabled.store(false, Ordering::Release);
        }
    }

    // Sweep even while disconnected. An expired grant must not pin
    // attachments when the heartbeat path is not running.
    pub(super) fn expire(&self) {
        if !self.enabled.load(Ordering::Acquire) {
            return;
        }
        if let Ok(mut pending) = self.pending.lock() {
            let now = Instant::now();
            if pending.lease.is_some_and(|end| end > now) {
                pending
                    .entries
                    .retain(|_, entry| now.duration_since(entry.observed) < LEASE);
            } else {
                pending.entries.clear();
                self.enabled.store(false, Ordering::Release);
            }
        }
    }

    pub(crate) fn inactive_state(&self) -> DetailState {
        if self.enabled.load(Ordering::Acquire) {
            DetailState::NotObserved
        } else {
            DetailState::Disabled
        }
    }

    // Never hold the lock while projecting a request. Do not perform any
    // body work for disabled nodes, subrequests or saturated buffers.
    pub(crate) fn capture(&self, id: &str, build: impl FnOnce() -> Projection) -> DetailState {
        if !self.enabled.load(Ordering::Acquire) {
            return DetailState::Disabled;
        }
        if id.is_empty() {
            return DetailState::NotObserved;
        }
        let Ok(_permit) = self.builders.try_acquire() else {
            return DetailState::OverLimit;
        };
        let observed = Instant::now();
        let Ok(pending) = self.pending.try_lock() else {
            return DetailState::OverLimit;
        };
        let Some(lease) = pending.lease.filter(|end| *end > observed) else {
            return DetailState::Disabled;
        };
        if pending.entries.len() >= MAX_ITEMS {
            return DetailState::OverLimit;
        }
        drop(pending);
        let content = build();
        let Ok(mut pending) = self.pending.try_lock() else {
            return DetailState::OverLimit;
        };
        if pending.lease != Some(lease) || Instant::now() >= lease {
            return DetailState::NotObserved;
        }
        if pending.entries.len() >= MAX_ITEMS {
            return DetailState::OverLimit;
        }
        pending
            .entries
            .insert(id.to_owned(), Entry { observed, content });
        DetailState::Collected
    }

    pub(crate) fn take(&self, batches: &[AccessBatch]) -> Vec<Attachment> {
        let Ok(mut pending) = self.pending.lock() else {
            return Vec::new();
        };
        let now = Instant::now();
        if pending.lease.is_none_or(|end| end <= now) {
            self.enabled.store(false, Ordering::Release);
            pending.entries.clear();
            return Vec::new();
        }
        pending
            .entries
            .retain(|_, e| now.duration_since(e.observed) < LEASE);
        let mut selected = Vec::new();
        for group in batches {
            for log in &group.entries {
                if log.log.detail_state != Some(DetailState::Collected) {
                    continue;
                }
                let id = &log.log.request_id;
                if let Some(entry) = pending.entries.remove(id) {
                    if selected.len() < MAX_ATTACHMENTS {
                        selected.push(Attachment {
                            batch_id: group.batch_id.clone(),
                            request_id: id.clone(),
                            content: entry.content,
                        });
                    }
                }
            }
        }
        drop(pending);
        // Bound encoded JSON as well as field bytes, including escaping.
        let mut remaining = MAX_UPLOAD_BYTES - 2;
        selected.retain(|item| {
            let Ok(value) = serde_json::to_vec(item) else {
                return false;
            };
            let Some(left) = remaining.checked_sub(value.len() + 1) else {
                return false;
            };
            remaining = left;
            true
        });
        selected
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    fn sample() -> Projection {
        Projection {
            query: None,
            query_truncated: false,
            headers: vec![],
            headers_truncated: false,
            body_state: BodyState::Absent,
            body: None,
            body_encoding: None,
            body_truncated: false,
        }
    }
    #[test]
    fn disabled_expired_revoked_and_saturated_grants_skip_projection() {
        let cache = DetailCache::default();
        assert_eq!(cache.capture("a", || panic!()), DetailState::Disabled);
        cache.refresh(Some("security_v1"));
        assert_eq!(cache.capture("", || panic!()), DetailState::NotObserved);
        let held = cache.builders.try_acquire_many(8).unwrap();
        assert_eq!(cache.capture("busy", || panic!()), DetailState::OverLimit);
        drop(held);
        for i in 0..MAX_ITEMS {
            assert_eq!(
                cache.capture(&format!("{i:032x}"), sample),
                DetailState::Collected
            );
        }
        assert_eq!(
            cache.capture("too-many", || panic!()),
            DetailState::OverLimit
        );
        cache.refresh(Some("unsupported"));
        assert!(cache.pending.lock().unwrap().entries.is_empty());
        cache.refresh(Some("security_v1"));
        assert_eq!(cache.capture("a", sample), DetailState::Collected);
        cache.pending.lock().unwrap().lease = Some(Instant::now());
        cache.expire();
        assert_eq!(cache.capture("a", || panic!()), DetailState::Disabled);
        assert!(cache.pending.lock().unwrap().entries.is_empty());
    }
}
