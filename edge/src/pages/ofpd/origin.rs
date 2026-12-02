use super::{format::Span, Release};
use anyhow::{ensure, Context, Result};
use bytes::{Bytes, BytesMut};
use lru::LruCache;
use reqwest::{header, Client, Response, StatusCode, Url};
use serde::Deserialize;
use std::{
    num::NonZeroUsize,
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc, Mutex, RwLock,
    },
    time::Duration,
};

pub(super) const MAX_RANGE_BYTES: u32 = 8 << 20;

#[derive(Deserialize)]
struct SeedLease {
    granted: bool,
}

#[derive(Deserialize)]
struct SeedEnvelope {
    data: SeedLease,
}

#[derive(Deserialize)]
struct OriginEnvelope {
    data: OriginGrant,
}

#[derive(Deserialize)]
struct OriginGrant {
    url: String,
    expires_at: u64,
}

type OriginKey = (u64, u64, [u8; 32]);
type GrantSlot = Arc<tokio::sync::Mutex<Option<OriginGrant>>>;

pub(super) struct Origin {
    base_url: String,
    client: Client,
    token: RwLock<Option<Arc<str>>>,
    direct: AtomicBool,
    grants: Mutex<LruCache<OriginKey, GrantSlot>>,
}

impl Origin {
    pub(super) fn new(base_url: String, client: Client) -> Self {
        Self {
            base_url,
            client,
            token: RwLock::new(None),
            direct: AtomicBool::new(false),
            grants: Mutex::new(LruCache::new(NonZeroUsize::new(128).unwrap())),
        }
    }

    pub(super) fn authorize(&self, token: &str) {
        *self
            .token
            .write()
            .expect("Pages origin token lock poisoned") = Some(Arc::from(token));
    }

    pub(super) fn enable_direct(&self) {
        self.direct.store(true, Ordering::Relaxed);
    }

    async fn direct_url(&self, release: &Release, token: &str, etag: &str) -> Result<Option<Url>> {
        if !self.direct.load(Ordering::Relaxed) {
            return Ok(None);
        }
        let key = (
            release.project_id,
            release.deployment_id,
            release.descriptor.digest()?,
        );
        let slot = self
            .grants
            .lock()
            .expect("OFPD origin grants lock poisoned")
            .get_or_insert(key, || Arc::new(tokio::sync::Mutex::new(None)))
            .clone();
        let mut grant = slot.lock().await;
        if grant
            .as_ref()
            .is_none_or(|grant| grant.expires_at <= super::unix_seconds() + 5)
        {
            let refreshed: Result<OriginGrant> = async {
                let response = self
                    .client
                    .get(self.endpoint(release))
                    .query(&[("origin", "1")])
                    .header("X-Agent-Token", token)
                    .header(header::IF_MATCH, etag)
                    .timeout(Duration::from_millis(500))
                    .send()
                    .await?;
                let data =
                    crate::control::read_control_body(response.error_for_status()?, 16 * 1024)
                        .await?;
                Ok(serde_json::from_slice::<OriginEnvelope>(&data)?.data)
            }
            .await;
            *grant = Some(refreshed.unwrap_or_else(|_| OriginGrant {
                url: String::new(),
                expires_at: super::unix_seconds() + 10,
            }));
        }
        let Some(grant) = grant.as_ref().filter(|grant| !grant.url.is_empty()) else {
            return Ok(None);
        };
        ensure!(
            grant.expires_at > super::unix_seconds(),
            "OFPD origin grant expired"
        );
        let url = Url::parse(&grant.url).context("invalid OFPD origin URL")?;
        ensure!(
            matches!(url.scheme(), "http" | "https")
                && url.host().is_some()
                && url.username().is_empty()
                && url.password().is_none()
                && url.fragment().is_none(),
            "invalid OFPD origin URL"
        );
        Ok(Some(url))
    }

    fn token(&self) -> Result<Arc<str>> {
        self.token
            .read()
            .expect("Pages origin token lock poisoned")
            .clone()
            .context("Pages origin credentials are unavailable")
    }

    fn endpoint(&self, release: &Release) -> String {
        format!(
            "{}/api/v1/agent/pages/projects/{}/deployments/{}/ofpd",
            self.base_url, release.project_id, release.deployment_id
        )
    }

    pub(super) async fn claim_archive_seed(&self, release: &Release) -> Result<bool> {
        let token = self.token()?;
        let response = self
            .client
            .post(format!("{}/seed-lease", self.endpoint(release)))
            .header("X-Agent-Token", token.as_ref())
            .header(header::IF_MATCH, release.descriptor.etag())
            .timeout(Duration::from_secs(1))
            .send()
            .await?;
        if response.status() == StatusCode::NOT_FOUND {
            // Pre-lease controllers have no coordination endpoint.
            return Ok(false);
        }
        let data = crate::control::read_control_body(response.error_for_status()?, 1024).await?;
        Ok(serde_json::from_slice::<SeedEnvelope>(&data)?.data.granted)
    }

    pub(super) async fn read(
        &self,
        release: &Release,
        start: u64,
        length: u32,
    ) -> Result<RangeReader> {
        let token = self.token()?;
        let total = release.descriptor.size;
        let end = start
            .checked_add(u64::from(length))
            .context("OFPD range overflow")?;
        ensure!(
            (1..=MAX_RANGE_BYTES).contains(&length) && end <= total,
            "OFPD range exceeds its artifact"
        );
        let last = end - 1;
        let etag = release.descriptor.etag();
        let range = format!("bytes={start}-{last}");
        let expected_range = format!("bytes {start}-{last}/{total}");
        if let Ok(Some(url)) = self.direct_url(release, &token, &etag).await {
            let direct = self
                .client
                .get(url)
                .header(header::ACCEPT_ENCODING, "identity")
                .header(header::RANGE, &range)
                .send();
            if let Ok(Ok(response)) = tokio::time::timeout(Duration::from_millis(500), direct).await
            {
                if let Ok(reader) = Self::range_reader(response, &expected_range, length, None) {
                    return Ok(reader);
                }
            }
        }
        let response = self
            .client
            .get(self.endpoint(release))
            .header("X-Agent-Token", token.as_ref())
            .header(header::ACCEPT_ENCODING, "identity")
            .header(header::IF_MATCH, &etag)
            .header(header::RANGE, &range)
            .send()
            .await?;
        Self::range_reader(response, &expected_range, length, Some(&etag))
    }

    fn range_reader(
        response: Response,
        expected_range: &str,
        length: u32,
        etag: Option<&str>,
    ) -> Result<RangeReader> {
        ensure!(
            response.status() == StatusCode::PARTIAL_CONTENT,
            "OFPD origin status {}",
            response.status()
        );
        let headers = response.headers();
        ensure!(
            headers
                .get(header::CONTENT_RANGE)
                .and_then(|value| value.to_str().ok())
                == Some(expected_range)
                && etag.is_none_or(|etag| headers
                    .get(header::ETAG)
                    .and_then(|value| value.to_str().ok())
                    == Some(etag))
                && response.content_length() == Some(u64::from(length))
                && headers
                    .get(header::CONTENT_ENCODING)
                    .is_none_or(|value| value.as_bytes().eq_ignore_ascii_case(b"identity")),
            "unexpected OFPD origin range headers"
        );
        Ok(RangeReader {
            response,
            pending: Bytes::new(),
            remaining: length as usize,
        })
    }

    pub(super) async fn metadata(&self, release: &Release, span: Span) -> Result<Bytes> {
        let data = self
            .read(release, span.offset, span.size)
            .await?
            .take(span.size as usize)
            .await?;
        span.verify(&data)?;
        Ok(data)
    }
}

pub(super) struct RangeReader {
    response: Response,
    pending: Bytes,
    remaining: usize,
}

impl RangeReader {
    pub(super) async fn take(&mut self, size: usize) -> Result<Bytes> {
        ensure!(size <= self.remaining, "OFPD read exceeds its range");
        let mut output = BytesMut::new();
        while output.len() < size {
            if self.pending.is_empty() {
                self.pending = self
                    .response
                    .chunk()
                    .await
                    .map_err(reqwest::Error::without_url)?
                    .context("truncated OFPD origin body")?;
                ensure!(
                    self.pending.len() <= self.remaining,
                    "oversized OFPD origin body"
                );
            }
            let needed = size - output.len();
            if output.is_empty() && self.pending.len() >= needed {
                self.remaining -= needed;
                return Ok(self.pending.split_to(needed));
            }
            let available = needed.min(self.pending.len());
            output.extend_from_slice(&self.pending.split_to(available));
            self.remaining -= available;
        }
        Ok(output.freeze())
    }
}
