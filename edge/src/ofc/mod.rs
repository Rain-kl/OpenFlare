mod memory;

use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use memory::Memory;
use serde::{Deserialize, Serialize};
use std::{
    collections::HashMap,
    sync::{Arc, Mutex, Weak},
};
use tokio::sync::watch;

pub(crate) const BLOCK_SIZE: usize = 64 << 10;
const MAX_PENDING: usize = 512;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Deserialize, Serialize)]
pub(crate) struct Settings {
    #[serde(default)]
    pub(crate) ofc_memory_capacity_mib: usize,
}

impl Settings {
    pub(crate) fn is_valid(&self) -> bool {
        self.ofc_memory_capacity_mib <= 512
    }
}

#[derive(Clone, Copy, Hash, PartialEq, Eq)]
pub(crate) struct BlockKey {
    pub(crate) namespace: u64,
    pub(crate) sha256: [u8; 32],
    pub(crate) length: u32,
}

pub(crate) struct Cache {
    memory: Option<Memory>,
    pending: Mutex<HashMap<BlockKey, Weak<Receiver>>>,
}

type FlightResult = Option<Result<Bytes, Arc<str>>>;
type Receiver = watch::Receiver<FlightResult>;

pub(crate) enum Read {
    Ready(Bytes),
    Pending(Arc<Receiver>),
}

pub(crate) struct Fill {
    key: BlockKey,
    result: watch::Sender<FlightResult>,
    // The pending lookup must stay joinable even if the first client disconnects.
    _receiver: Arc<Receiver>,
}

impl Cache {
    pub(crate) fn new(settings: Settings) -> Self {
        Self {
            memory: Memory::new(settings.ofc_memory_capacity_mib << 20),
            pending: Mutex::new(HashMap::new()),
        }
    }

    pub(crate) fn retains_blocks(&self) -> bool {
        self.memory.is_some()
    }

    pub(crate) fn reserve(&self, key: BlockKey) -> Result<(Read, Option<Fill>)> {
        if let Some(bytes) = self.memory.as_ref().and_then(|memory| memory.get(&key)) {
            return Ok((Read::Ready(bytes), None));
        }
        let mut pending = self.pending.lock().expect("OFC pending lock poisoned");
        if let Some(receiver) = pending.get(&key).and_then(Weak::upgrade) {
            return Ok((Read::Pending(receiver), None));
        }
        if let Some(bytes) = self.memory.as_ref().and_then(|memory| memory.get(&key)) {
            return Ok((Read::Ready(bytes), None));
        }
        if pending.len() >= MAX_PENDING {
            pending.retain(|_, receiver| receiver.strong_count() != 0);
        }
        ensure!(
            pending.len() < MAX_PENDING,
            "OFC block read capacity exhausted"
        );
        let (result, receiver) = watch::channel(None);
        let receiver = Arc::new(receiver);
        pending.insert(key, Arc::downgrade(&receiver));
        let fill = Fill {
            key,
            result,
            _receiver: receiver.clone(),
        };
        Ok((Read::Pending(receiver), Some(fill)))
    }
}

impl Read {
    pub(crate) async fn bytes(self) -> Result<Bytes> {
        match self {
            Self::Ready(bytes) => Ok(bytes),
            Self::Pending(receiver) => {
                let mut receiver = (*receiver).clone();
                let result = receiver
                    .wait_for(Option::is_some)
                    .await
                    .context("OFC block read was interrupted")?;
                match result.as_ref().expect("nonempty OFC block result") {
                    Ok(bytes) => Ok(bytes.clone()),
                    Err(error) => Err(anyhow::anyhow!("{error}")),
                }
            }
        }
    }
}

impl Fill {
    /// The source must verify this block against its trusted descriptor before publishing.
    pub(crate) fn publish_verified(self, cache: &Cache, bytes: Bytes) {
        let retained = cache
            .memory
            .as_ref()
            .and_then(|memory| memory.insert(self.key, &bytes))
            .unwrap_or(bytes);
        self.result.send_replace(Some(Ok(retained)));
    }

    pub(crate) fn fail(self, error: Arc<str>) {
        self.result.send_replace(Some(Err(error)));
    }
}
