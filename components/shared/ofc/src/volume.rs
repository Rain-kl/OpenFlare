use std::{
    collections::HashMap,
    os::unix::fs::MetadataExt,
    path::Path,
    sync::{Arc, Mutex, Weak},
};

type Pending = Mutex<u64>;

/// Tracks in-flight disk allocations across all [`Cache`](crate::Cache) stores sharing a mount.
#[derive(Clone, Default)]
pub struct VolumeLedger(Arc<Mutex<HashMap<u64, Weak<Pending>>>>);

#[derive(Clone)]
pub(crate) struct Volume(Arc<Pending>);

pub(crate) struct Reservation {
    volume: Volume,
    remaining: u64,
}

pub(crate) enum Admission {
    Reserved(Reservation),
    Busy,
    LowSpace,
}

impl VolumeLedger {
    pub(crate) fn volume(&self, directory: &Path) -> std::io::Result<Volume> {
        let device = directory.metadata()?.dev();
        let mut devices = self.0.lock().expect("OFC volume directory lock poisoned");
        let entry = devices.entry(device).or_default();
        let pending = entry.upgrade().unwrap_or_else(|| {
            let pending = Arc::new(Mutex::new(0));
            *entry = Arc::downgrade(&pending);
            pending
        });
        Ok(Volume(pending))
    }
}

impl Volume {
    pub(crate) fn reserve(
        &self,
        directory: &Path,
        floor: u64,
        cost: usize,
    ) -> rustix::io::Result<Admission> {
        let mut pending = self.0.lock().expect("OFC volume budget lock poisoned");
        let stats = rustix::fs::statvfs(directory)?;
        let available = stats.f_bavail.saturating_mul(stats.f_frsize);
        let cost = cost as u64;
        let minimum = floor.saturating_add(cost);
        if available < minimum {
            return Ok(Admission::LowSpace);
        }
        if available - minimum < *pending {
            return Ok(Admission::Busy);
        }
        *pending += cost;
        Ok(Admission::Reserved(Reservation {
            volume: self.clone(),
            remaining: cost,
        }))
    }
}

impl Reservation {
    pub(crate) fn consume(&mut self, bytes: u64) {
        let mut pending = self
            .volume
            .0
            .lock()
            .expect("OFC volume budget lock poisoned");
        *pending -= bytes;
        self.remaining -= bytes;
    }
}

impl Drop for Reservation {
    fn drop(&mut self) {
        self.consume(self.remaining);
    }
}
