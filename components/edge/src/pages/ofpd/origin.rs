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
use tokio::time::Instant;

pub(super) const MAX_RANGE_BYTES: u32 = 8 << 20;
const DIRECT_FAILURE_BACKOFF: Duration = Duration::from_secs(30);

#[derive(Deserialize)]
struct OriginEnvelope {
    data: OriginGrant,
}

#[derive(Deserialize)]
struct OriginGrant {
    url: String,
    expires_at: u64,
    #[serde(default)]
    ttl_sec: Option<u64>,
}

struct CachedGrant {
    url: String,
    expires_at: Instant,
    direct_failed_until: Option<Instant>,
}

type OriginKey = (u64, u64, [u8; 32]);
type GrantSlot = Arc<tokio::sync::Mutex<Option<CachedGrant>>>;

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

    fn grant_slot(&self, key: OriginKey) -> GrantSlot {
        self.grants
            .lock()
            .expect("OFPD origin grants lock poisoned")
            .get_or_insert(key, || Arc::new(tokio::sync::Mutex::new(None)))
            .clone()
    }

    async fn mark_direct_failed(&self, release: &Release, backoff: Duration) {
        let Ok(digest) = release.descriptor.digest() else {
            return;
        };
        let key = (release.project_id, release.deployment_id, digest);
        let slot = self.grant_slot(key);
        let mut grant = slot.lock().await;
        if let Some(existing) = grant.as_mut() {
            existing.direct_failed_until = Some(Instant::now() + backoff);
        } else {
            let now = Instant::now();
            *grant = Some(CachedGrant {
                url: String::new(),
                expires_at: now + backoff,
                direct_failed_until: Some(now + backoff),
            });
        }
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
        let slot = self.grant_slot(key);
        let mut grant = slot.lock().await;
        if grant
            .as_ref()
            .and_then(|cached| cached.direct_failed_until)
            .is_some_and(|until| Instant::now() < until)
        {
            return Ok(None);
        }
        if grant
            .as_ref()
            .is_none_or(|grant| grant.expires_at <= Instant::now() + Duration::from_secs(5))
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
            let now = Instant::now();
            *grant = Some(match refreshed {
                Ok(fresh) => {
                    let ttl = fresh
                        .ttl_sec
                        .unwrap_or_else(|| fresh.expires_at.saturating_sub(super::unix_seconds()));
                    CachedGrant {
                        url: fresh.url,
                        expires_at: now + Duration::from_secs(ttl),
                        direct_failed_until: None,
                    }
                }
                Err(_) => CachedGrant {
                    url: String::new(),
                    expires_at: now + Duration::from_secs(10),
                    direct_failed_until: Some(now + DIRECT_FAILURE_BACKOFF),
                },
            });
        }
        let Some(grant) = grant.as_ref().filter(|grant| !grant.url.is_empty()) else {
            return Ok(None);
        };
        ensure!(grant.expires_at > Instant::now(), "OFPD origin grant expired");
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
            match tokio::time::timeout(Duration::from_millis(500), direct).await {
                Ok(Ok(response)) => {
                    if let Ok(reader) = Self::range_reader(response, &expected_range, length, None)
                    {
                        return Ok(reader);
                    }
                    self.mark_direct_failed(release, DIRECT_FAILURE_BACKOFF)
                        .await;
                }
                _ => {
                    self.mark_direct_failed(release, DIRECT_FAILURE_BACKOFF)
                        .await;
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

#[cfg(test)]
mod tests {
    use super::*;
    use crate::pages::ofpd::format::Descriptor;

    #[tokio::test]
    async fn direct_url_failure_triggers_backoff_before_retrying_presign() {
        let origin = Origin::new("http://127.0.0.1:1".into(), Client::new());
        origin.enable_direct();
        let descriptor: Descriptor = serde_json::from_value(serde_json::json!({
            "version": 1,
            "sha256": "a".repeat(64),
            "size": 100,
            "root_offset": 72,
            "root_length": 28,
            "root_sha256": "b".repeat(64),
        }))
        .unwrap();
        let release = Release {
            project_id: 11,
            deployment_id: 22,
            release_sequence: 1,
            modified_unix: 0,
            descriptor,
            content: None,
            read_until: None,
            catalog_managed: false,
        };
        origin
            .mark_direct_failed(&release, Duration::from_secs(30))
            .await;
        // Must return Ok(None) immediately from backoff without dialing 127.0.0.1:1.
        assert!(origin
            .direct_url(&release, "tok", "\"tag\"")
            .await
            .unwrap()
            .is_none());
    }

    #[tokio::test]
    async fn direct_url_prefers_monotonic_ttl_sec_over_wall_clock_expires_at() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};
        use tokio::net::TcpListener;

        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let addr = listener.local_addr().unwrap();
        let server = tokio::spawn(async move {
            let (mut stream, _) = listener.accept().await.unwrap();
            let mut req_buf = [0u8; 2048];
            let _ = stream.read(&mut req_buf).await.unwrap();
            let body = r#"{"data":{"url":"https://origin.example/blob","expires_at":1,"ttl_sec":60}}"#;
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                body.len(),
                body
            );
            stream.write_all(resp.as_bytes()).await.unwrap();
        });

        let origin = Origin::new(format!("http://{addr}"), Client::new());
        origin.enable_direct();
        let descriptor: Descriptor = serde_json::from_value(serde_json::json!({
            "version": 1,
            "sha256": "c".repeat(64),
            "size": 100,
            "root_offset": 72,
            "root_length": 28,
            "root_sha256": "d".repeat(64),
        }))
        .unwrap();
        let release = Release {
            project_id: 12,
            deployment_id: 23,
            release_sequence: 1,
            modified_unix: 0,
            descriptor,
            content: None,
            read_until: None,
            catalog_managed: false,
        };

        let first = origin
            .direct_url(&release, "tok", "\"tag\"")
            .await
            .unwrap()
            .expect("monotonic ttl_sec keeps grant active");
        assert_eq!(first.as_str(), "https://origin.example/blob");
        server.await.unwrap();

        // Second lookup must reuse cached monotonic grant without hitting closed server.
        let cached = origin
            .direct_url(&release, "tok", "\"tag\"")
            .await
            .unwrap()
            .expect("cached grant remains active");
        assert_eq!(cached.as_str(), "https://origin.example/blob");
    }
}
