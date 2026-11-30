use super::{open_request, Regional};
use anyhow::{ensure, Context, Result};
use async_trait::async_trait;
use bytes::Bytes;
use quinn::SendStream;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::time::Duration;
use tokio::time::timeout;

pub(crate) const MAX_BODY: usize = 256 << 10;
pub(crate) const MAX_HEADER: usize = 8 << 10;
pub(crate) const LEASE: Duration = super::DIRECTORY_LEASE;
pub(crate) const BUDGET: Duration = Duration::from_millis(50);

#[derive(Clone, Debug, Deserialize, PartialEq, Eq)]
pub(crate) struct Directory {
    pub(crate) group: String,
    pub(crate) routes: Vec<u64>,
    pub(crate) generation: u64,
}

impl Directory {
    pub(crate) fn valid(&self) -> bool {
        self.generation != 0
            && (1..=64).contains(&self.group.len())
            && (1..=128).contains(&self.routes.len())
            && self.routes[0] != 0
            && self.routes.windows(2).all(|pair| pair[0] < pair[1])
    }
}

#[derive(Clone, Deserialize, Serialize)]
pub(crate) struct Key {
    pub(crate) route: u64,
    pub(crate) scope: [u8; 32],
    pub(crate) primary: [u8; 16],
    pub(crate) variance: Option<[u8; 16]>,
}

#[derive(Deserialize, Serialize)]
pub(super) struct Request {
    http_cache: Key,
}

pub(crate) struct Response {
    pub(crate) metadata: Vec<u8>,
    pub(crate) body: Bytes,
}

#[async_trait]
pub(crate) trait Source: Send + Sync {
    async fn fresh_http(&self, key: Key) -> Option<Response>;
    fn set_http_directory(&self, directory: Option<Directory>);
    fn set_http_snapshot(&self, snapshot: Option<&str>);
}

pub(super) async fn serve(
    request: Request,
    source: Option<&dyn Source>,
    mut send: SendStream,
) -> Result<()> {
    timeout(BUDGET, async {
        let response = match source {
            Some(source) => source.fresh_http(request.http_cache).await,
            None => None,
        };
        if let Some(response) = response {
            ensure!(
                (1..=MAX_HEADER).contains(&response.metadata.len())
                    && response.body.len() <= MAX_BODY,
                "invalid OFC HTTP cache response size"
            );
            send.write_all(&(response.metadata.len() as u32).to_be_bytes())
                .await?;
            send.write_all(&(response.body.len() as u32).to_be_bytes())
                .await?;
            send.write_all(&Sha256::digest(&response.body)).await?;
            send.write_all(&response.metadata).await?;
            if !response.body.is_empty() {
                send.write_chunk(response.body).await?;
            }
        } else {
            send.write_all(&0u32.to_be_bytes()).await?;
        }
        send.finish()?;
        Ok(())
    })
    .await?
}

impl Regional {
    pub(crate) async fn fetch_http(&self, key: Key) -> Option<Response> {
        let peer = {
            let state = self.state.lock().expect("OFC regional state lock poisoned");
            if !state.active() {
                return None;
            }
            state
                .connections
                .values()
                .filter(|peer| {
                    peer.usable() && !peer.backbone && peer.connection.rtt() < BUDGET / 2
                })
                .min_by_key(|peer| peer.connection.rtt())?
                .connection
                .clone()
        };
        let response = timeout(BUDGET, async {
            let message = serde_json::to_vec(&Request { http_cache: key })?;
            let mut stream = open_request(&peer, &message).await?;
            let mut len = [0; 4];
            stream.read_exact(&mut len).await?;
            let header = u32::from_be_bytes(len) as usize;
            if header == 0 {
                return Ok(None);
            }
            stream.read_exact(&mut len).await?;
            let body = u32::from_be_bytes(len) as usize;
            ensure!(
                header <= MAX_HEADER && body <= MAX_BODY,
                "oversized OFC HTTP cache reply"
            );
            let mut digest = [0; 32];
            stream.read_exact(&mut digest).await?;
            let mut metadata = vec![0; header];
            let mut bytes = vec![0; body];
            stream.read_exact(&mut metadata).await?;
            stream.read_exact(&mut bytes).await?;
            ensure!(
                Sha256::digest(&bytes)[..] == digest && stream.read(&mut [0]).await?.is_none(),
                "invalid OFC HTTP cache reply"
            );
            Ok::<_, anyhow::Error>(Some(Response {
                metadata,
                body: Bytes::from(bytes),
            }))
        })
        .await;
        match response
            .context("OFC HTTP cache read exceeded its budget")
            .and_then(|result| result)
        {
            Ok(result) => result,
            Err(error) => {
                tracing::debug!(%error, "OFC HTTP cache read failed");
                None
            }
        }
    }
}
