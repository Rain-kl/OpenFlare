use super::Source;
use anyhow::{ensure, Result};
use bytes::Bytes;
use quinn::{Connection, RecvStream, SendStream};
use serde::{Deserialize, Serialize};
use std::{sync::Arc, time::Duration};
use tokio::{sync::Semaphore, time::timeout};

pub(crate) const MAX_BYTES: u32 = 1 << 20;
const TRANSFER_BUDGET: Duration = Duration::from_secs(2);
const OFFER_BUDGET: Duration = Duration::from_millis(150);

#[derive(Clone, Copy, Deserialize, Serialize)]
pub(crate) struct Archive {
    pub(crate) project: u64,
    pub(crate) deployment: u64,
    pub(crate) digest: [u8; 32],
    pub(crate) size: u32,
}

#[derive(Deserialize, Serialize)]
pub(super) struct Request {
    op: Operation,
    archive: Archive,
}

#[derive(Deserialize, Serialize)]
#[serde(rename_all = "snake_case")]
enum Operation {
    Offer,
    Pull,
}

pub(super) async fn offer(connection: &Connection, archive: Archive) {
    let result = timeout(OFFER_BUDGET, async {
        let request = Request {
            op: Operation::Offer,
            archive,
        };
        round_trip(connection, &request)
            .await?
            .read_to_end(0)
            .await?;
        Ok::<_, anyhow::Error>(())
    })
    .await;
    if let Ok(Err(error)) = result {
        tracing::debug!(%error, "OFC archive offer failed");
    }
}

pub(crate) async fn pull(connection: Connection, archive: Archive) -> Result<Bytes> {
    timeout(TRANSFER_BUDGET, async {
        let request = Request {
            op: Operation::Pull,
            archive,
        };
        let data = round_trip(&connection, &request)
            .await?
            .read_to_end(archive.size as usize)
            .await?;
        ensure!(
            data.len() == archive.size as usize,
            "incomplete OFC archive transfer"
        );
        Ok(Bytes::from(data))
    })
    .await?
}

async fn round_trip(connection: &Connection, request: &Request) -> Result<RecvStream> {
    let (mut send, receive) = connection.open_bi().await?;
    send.write_all(&serde_json::to_vec(request)?).await?;
    send.finish()?;
    Ok(receive)
}

pub(super) async fn serve(
    request: Request,
    source: Arc<dyn Source>,
    connection: Connection,
    mut send: SendStream,
    uploads: Arc<Semaphore>,
) -> Result<()> {
    let archive = request.archive;
    ensure!(
        archive.project > 0 && archive.deployment > 0 && (1..=MAX_BYTES).contains(&archive.size),
        "invalid OFC archive request"
    );
    match request.op {
        Operation::Offer => source.receive_archive_offer(archive, connection),
        Operation::Pull => {
            if let Ok(_permit) = uploads.try_acquire_owned() {
                send.set_priority(-1)?;
                timeout(TRANSFER_BUDGET, async {
                    if let Some(data) = source.read_cached_archive(archive).await {
                        send.write_chunk(data).await?;
                    }
                    Ok::<_, quinn::WriteError>(())
                })
                .await??;
            }
        }
    }
    send.finish()?;
    Ok(())
}
