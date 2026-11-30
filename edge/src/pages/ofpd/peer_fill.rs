use super::{
    fail_fills, format, peer, BlockKey, Object, Part, Read, Reader, ReaderState, Release, Root,
};
use anyhow::{ensure, Context, Result};
use bytes::Bytes;
use std::collections::VecDeque;
use tokio::{sync::mpsc, time::timeout};

impl Reader {
    pub(super) async fn serve_peer_fill(
        &self,
        object: Object,
        parts: &[Part],
        output: mpsc::Sender<Option<Bytes>>,
    ) -> Result<()> {
        let release = self
            .peer_release(object)
            .context("OFPD deployment is unavailable")?;
        let state = &self.0;
        let blocks = state.checked_fill_blocks(&release, object, parts).await?;
        let mut reads = Vec::with_capacity(blocks.len());
        let mut fills = VecDeque::with_capacity(blocks.len());
        let can_fill = state.can_fill_for_peer();
        for block in blocks {
            let key = BlockKey {
                namespace: object.project,
                sha256: block.span.digest,
                length: block.decoded,
            };
            if let Some(bytes) = state.cached_peer_block(object, &block, key).await {
                reads.push(Some(Read::Ready(bytes)));
            } else if can_fill {
                let (read, fill) = state.payloads.reserve(key)?;
                if let Some(fill) = fill {
                    fills.push_back((block, fill));
                }
                reads.push(Some(read));
            } else {
                reads.push(state.payloads.join_origin(key));
            }
        }

        if !fills.is_empty() {
            let permits = state
                .peer_fills
                .clone()
                .try_acquire_owned()
                .and_then(|peer| {
                    state
                        .origin_reads
                        .clone()
                        .try_acquire_owned()
                        .map(|origin| (peer, origin))
                });
            match permits {
                Ok(permits) => {
                    for (_, fill) in &fills {
                        fill.mark_origin();
                    }
                    let state = state.clone();
                    tokio::spawn(async move {
                        let _permits = permits;
                        tracing::debug!(
                            project = object.project,
                            deployment = object.deployment,
                            blocks = fills.len(),
                            "OFPD regional owner filling from origin"
                        );
                        match timeout(
                            peer::fill::FILL_SERVER_BUDGET,
                            state.fill_origin(&release, &mut fills),
                        )
                        .await
                        {
                            Ok(Ok(())) => {}
                            Ok(Err(error)) => fail_fills(fills, error.to_string()),
                            Err(_) => fail_fills(fills, "OFPD regional owner fill expired"),
                        }
                    });
                }
                Err(_) => fail_fills(fills, "OFPD regional owner is busy"),
            }
        }

        for read in reads {
            let bytes = match read {
                Some(read) => read.bytes().await.ok(),
                None => None,
            };
            if output.send(bytes).await.is_err() {
                break;
            }
        }
        Ok(())
    }
}

impl ReaderState {
    fn can_fill_for_peer(&self) -> bool {
        self.admission.available_permits() >= super::CONCURRENT_REQUESTS / 2
            && self.payloads.can_prefetch()
    }

    async fn checked_fill_blocks(
        &self,
        release: &Release,
        object: Object,
        parts: &[Part],
    ) -> Result<Vec<format::Block>> {
        let bytes = self
            .fill_index(release, object, release.descriptor.root()?)
            .await?;
        let root = Root::parse(&bytes, &release.descriptor)?;
        let mut page = None;
        let mut result = Vec::with_capacity(parts.len());
        for part in parts {
            let span = root.block_page(part.position)?;
            if page.as_ref().is_none_or(|(loaded, _)| *loaded != span) {
                page = Some((span, self.fill_index(release, object, span).await?));
            }
            let (_, data) = page.as_ref().expect("OFPD block page was loaded");
            let block = root
                .blocks(data, part.position, part.position + 1)?
                .pop()
                .context("OFPD requested block is missing")?;
            ensure!(
                block.span.digest == part.digest && block.decoded == part.length,
                "OFPD requested block does not match the deployment"
            );
            result.push(block);
        }
        Ok(result)
    }

    async fn fill_index(
        &self,
        release: &Release,
        object: Object,
        span: format::Span,
    ) -> Result<Bytes> {
        if let Some(bytes) = self.local_index(&object, span).await {
            return Ok(bytes);
        }
        ensure!(
            self.can_fill_for_peer(),
            "OFPD owner cannot admit remote index reads"
        );
        let _permit = self
            .peer_fills
            .try_acquire()
            .context("OFPD owner index capacity exhausted")?;
        self.metadata
            .read(&self.origin, release, span, None, &self.payloads)
            .await
    }
}
