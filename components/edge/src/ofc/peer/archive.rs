use super::{
    super::{ArchiveWriter, BLOCK_SIZE},
    Source,
};
use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use quinn::{Connection, RecvStream, SendStream};
use serde::{Deserialize, Serialize};
use std::{sync::Arc, time::Duration};
use tokio::{sync::Semaphore, time::timeout};

pub(crate) const SMALL_BYTES: u32 = 1 << 20;
pub(crate) const MAX_BYTES: u32 = 16 << 20;
const OFFER_BUDGET: Duration = Duration::from_millis(150);
const BACKGROUND_BYTES_PER_SECOND: u32 = 4 << 20;

pub(crate) fn transfer_budget(size: u32) -> Duration {
    if size <= SMALL_BYTES {
        Duration::from_secs(2)
    } else {
        Duration::from_secs(8)
    }
}

pub(crate) async fn pace(started: tokio::time::Instant, bytes: u32) {
    let elapsed =
        Duration::from_secs_f64(f64::from(bytes) / f64::from(BACKGROUND_BYTES_PER_SECOND));
    tokio::time::sleep_until(started + elapsed).await;
}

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

pub(crate) async fn pull(
    connection: Connection,
    archive: Archive,
    mut writer: ArchiveWriter,
    admit: impl Fn() -> bool,
) -> Result<ArchiveWriter> {
    timeout(transfer_budget(archive.size), async {
        let request = Request {
            op: Operation::Pull,
            archive,
        };
        let mut receive = round_trip(&connection, &request).await?;
        let started = tokio::time::Instant::now();
        let mut remaining = archive.size as usize;
        while remaining != 0 {
            ensure!(admit(), "OFC archive receiver became busy");
            let size = remaining.min(BLOCK_SIZE);
            let mut chunk = vec![0; size];
            receive.read_exact(&mut chunk).await?;
            writer = writer.append(Bytes::from(chunk)).await?;
            remaining -= size;
            pace(started, archive.size - remaining as u32).await;
        }
        ensure!(
            receive.read(&mut [0]).await?.is_none(),
            "oversized OFC archive transfer"
        );
        Ok(writer)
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
                timeout(transfer_budget(archive.size), async {
                    if let Some(reader) = source.open_cached_archive(archive) {
                        let started = tokio::time::Instant::now();
                        let mut offset = 0;
                        while offset < archive.size {
                            ensure!(
                                source.allow_archive_transfer(archive),
                                "OFC archive sender became busy or lost the release"
                            );
                            let size = (archive.size - offset).min(BLOCK_SIZE as u32);
                            let data = reader
                                .read(u64::from(offset), size)
                                .await
                                .context("OFC archive read unavailable")?;
                            send.write_chunk(data).await?;
                            offset += size;
                            pace(started, offset).await;
                        }
                    }
                    Ok::<_, anyhow::Error>(())
                })
                .await??;
            }
        }
    }
    send.finish()?;
    Ok(())
}
