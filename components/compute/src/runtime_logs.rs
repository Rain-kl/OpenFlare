use bytes::Bytes;
use serde::Serialize;
use std::collections::VecDeque;
use std::pin::Pin;
use std::sync::{Arc, Mutex};
use std::task::{Context, Poll};
use std::time::{SystemTime, UNIX_EPOCH};
use tokio::io::AsyncWrite;
use wasmtime_wasi::async_trait;
use wasmtime_wasi::cli::{IsTerminal, StdoutStream};
use wasmtime_wasi::p2::{OutputStream, Pollable, StreamResult};

const LINE_BYTES: usize = 1024;
const STREAM_BYTES: usize = 16 << 10;
const MAX_BUFFERED: usize = 128;
const MAX_BATCH: usize = 16;

#[derive(Clone, Default)]
pub(crate) struct RuntimeLogs(Arc<Mutex<VecDeque<Entry>>>);

#[derive(Serialize)]
pub(crate) struct Entry {
    deployment_id: u64,
    time_ms: u64,
    stream: &'static str,
    message: String,
}

impl RuntimeLogs {
    pub(crate) fn take(&self) -> Vec<Entry> {
        let mut entries = self.0.lock().expect("compute log queue");
        let count = entries.len().min(MAX_BATCH);
        entries.drain(..count).collect()
    }

    pub(crate) fn output(&self, deployment_id: u64, stream: &'static str) -> GuestOutput {
        GuestOutput(Arc::new(Mutex::new(GuestBuffer {
            logs: self.clone(),
            deployment_id,
            stream,
            remaining: STREAM_BYTES,
            partial: Vec::new(),
        })))
    }
}

struct GuestBuffer {
    logs: RuntimeLogs,
    deployment_id: u64,
    stream: &'static str,
    remaining: usize,
    partial: Vec<u8>,
}

impl GuestBuffer {
    fn append(&mut self, bytes: &[u8]) {
        let count = bytes.len().min(self.remaining);
        self.remaining -= count;
        for &byte in &bytes[..count] {
            if byte == b'\n' {
                self.emit();
            } else {
                self.partial.push(byte);
                if self.partial.len() == LINE_BYTES {
                    self.emit();
                }
            }
        }
    }

    fn emit(&mut self) {
        if self.partial.is_empty() {
            return;
        }
        let bytes = self.partial.strip_suffix(b"\r").unwrap_or(&self.partial);
        let message = String::from_utf8_lossy(bytes).into_owned();
        self.partial.clear();
        let time_ms = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_millis() as u64;
        let mut entries = self.logs.0.lock().expect("compute log queue");
        if entries.len() == MAX_BUFFERED {
            entries.pop_front();
        }
        entries.push_back(Entry {
            deployment_id: self.deployment_id,
            time_ms,
            stream: self.stream,
            message,
        });
    }
}

impl Drop for GuestBuffer {
    fn drop(&mut self) {
        self.emit();
    }
}

#[derive(Clone)]
pub(crate) struct GuestOutput(Arc<Mutex<GuestBuffer>>);

impl IsTerminal for GuestOutput {
    fn is_terminal(&self) -> bool {
        false
    }
}

impl StdoutStream for GuestOutput {
    fn async_stream(&self) -> Box<dyn AsyncWrite + Send + Sync> {
        Box::new(self.clone())
    }

    fn p2_stream(&self) -> Box<dyn OutputStream> {
        Box::new(self.clone())
    }
}

#[async_trait]
impl Pollable for GuestOutput {
    async fn ready(&mut self) {}
}

impl OutputStream for GuestOutput {
    fn write(&mut self, bytes: Bytes) -> StreamResult<()> {
        self.0.lock().expect("guest output buffer").append(&bytes);
        Ok(())
    }

    fn flush(&mut self) -> StreamResult<()> {
        self.0.lock().expect("guest output buffer").emit();
        Ok(())
    }

    fn check_write(&mut self) -> StreamResult<usize> {
        Ok(8192)
    }
}

impl AsyncWrite for GuestOutput {
    fn poll_write(
        self: Pin<&mut Self>,
        _cx: &mut Context<'_>,
        bytes: &[u8],
    ) -> Poll<std::io::Result<usize>> {
        self.0.lock().expect("guest output buffer").append(bytes);
        Poll::Ready(Ok(bytes.len()))
    }

    fn poll_flush(self: Pin<&mut Self>, _cx: &mut Context<'_>) -> Poll<std::io::Result<()>> {
        self.0.lock().expect("guest output buffer").emit();
        Poll::Ready(Ok(()))
    }

    fn poll_shutdown(self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<std::io::Result<()>> {
        self.poll_flush(cx)
    }
}
