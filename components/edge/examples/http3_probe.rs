//! Local integration probe for the real OpenFlare Edge HTTP/3 listener.
//! This test client is not bundled into the Edge service or Docker image.
use anyhow::{Context, Result};
use bytes::{Buf, Bytes};
use clap::Parser;
use h3_quinn::Connection;
use quinn::{crypto::rustls::QuicClientConfig, Endpoint};
use rustls::{
    pki_types::{pem::PemObject, CertificateDer},
    RootCertStore,
};
use serde::Serialize;
use std::{
    net::SocketAddr,
    path::PathBuf,
    sync::Arc,
    time::{Duration, Instant},
};

#[derive(Parser)]
struct Options {
    #[arg(long)]
    listen: SocketAddr,
    /// Optional source address for verifying that Edge preserves the real QUIC peer IP.
    #[arg(long)]
    bind: Option<std::net::IpAddr>,
    #[arg(long)]
    sni: String,
    #[arg(long)]
    host: String,
    #[arg(long)]
    ca: PathBuf,
    #[arg(long, default_value = "GET")]
    method: String,
    #[arg(long, default_value = "/")]
    path: String,
    #[arg(long)]
    body: Option<String>,
    /// Optional file to exercise streaming bodies larger than shell argument limits.
    #[arg(long)]
    body_file: Option<PathBuf>,
    /// Reuse one QUIC connection for multiple sequential H3 streams.
    #[arg(long, default_value_t = 1)]
    repeat: usize,
    /// Absolute deadline for this finite test process, in seconds.
    #[arg(long, default_value_t = 8)]
    timeout_seconds: u64,
    #[arg(long)]
    header: Vec<String>,
    /// Send request trailers after the final DATA chunk.
    #[arg(long)]
    trailer: Vec<String>,
    /// Wait for the server response while the request send-side is still open.
    #[arg(long)]
    response_before_finish: bool,
    /// Exercise a legal zero-length DATA frame before a nonempty payload.
    #[arg(long)]
    empty_data_before_body: bool,
    /// Wait for final response HEADERS on the client before resuming the upload.
    #[arg(long, conflicts_with_all = ["response_before_finish", "resume_body_after_marker"])]
    resume_body_after_headers: bool,
    #[arg(long)]
    before_finish_marker: Option<PathBuf>,
    #[arg(long)]
    before_finish_release_marker: Option<PathBuf>,
    /// Pause a streamed upload after the WAF inspection prefix until origin HEADERS are sent.
    #[arg(long)]
    resume_body_after_marker: Option<PathBuf>,
    /// Send request trailers only after the origin has emitted its response HEADERS.
    #[arg(long)]
    trailers_after_marker: Option<PathBuf>,
    /// Pause response reads until the test harness observes the completed H3 response.
    #[arg(long)]
    before_response_read_marker: Option<PathBuf>,
    #[arg(long)]
    before_response_read_release_marker: Option<PathBuf>,
}

#[derive(Serialize)]
struct Reply {
    status: u16,
    version: &'static str,
    headers: std::collections::BTreeMap<String, String>,
    set_cookies: Vec<String>,
    body: String,
    repeat: usize,
    handshake_ms: f64,
    request_ms: Vec<f64>,
}

#[tokio::main]
async fn main() -> Result<()> {
    let opt = Options::parse();
    anyhow::ensure!((1..=64).contains(&opt.repeat), "repeat must be 1..64");
    anyhow::ensure!(
        (1..=60).contains(&opt.timeout_seconds),
        "timeout must be 1..60 seconds"
    );
    anyhow::ensure!(
        opt.trailers_after_marker.is_none() || !opt.trailer.is_empty(),
        "--trailers-after-marker requires --trailer"
    );
    anyhow::ensure!(
        opt.body.is_none() || opt.body_file.is_none(),
        "--body and --body-file are mutually exclusive"
    );
    if opt.resume_body_after_marker.is_some() || opt.resume_body_after_headers {
        let path = opt
            .body_file
            .as_ref()
            .context("pausing an upload requires a nonempty --body-file")?;
        anyhow::ensure!(
            std::fs::metadata(path)?.len() > 64 * 1024,
            "pausing an upload requires more than 64 KiB for the WAF inspection prefix"
        );
    }
    anyhow::ensure!(
        opt.before_finish_marker.is_some() == opt.before_finish_release_marker.is_some(),
        "before-finish marker and release marker must be supplied together"
    );
    anyhow::ensure!(
        opt.before_response_read_marker.is_some()
            == opt.before_response_read_release_marker.is_some(),
        "before-response-read marker and release marker must be supplied together"
    );
    anyhow::ensure!(
        opt.repeat == 1 || opt.before_response_read_marker.is_none(),
        "--before-response-read-marker cannot be combined with --repeat > 1"
    );
    let deadline = Duration::from_secs(opt.timeout_seconds);
    let result = tokio::time::timeout(deadline, run(opt))
        .await
        .context("HTTP/3 test client timed out")??;
    println!("{}", serde_json::to_string(&result)?);
    Ok(())
}

async fn wait_for_test_marker(path: &std::path::Path, timeout: Duration) -> Result<()> {
    tokio::time::timeout(timeout, async {
        while !path.exists() {
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    })
    .await
    .with_context(|| format!("test marker not received: {}", path.display()))?;
    Ok(())
}

async fn run(opt: Options) -> Result<Reply> {
    let cert = CertificateDer::from_pem_file(&opt.ca).context("read test certificate")?;
    let mut store = RootCertStore::empty();
    store.add(cert)?;
    let mut crypto = rustls::ClientConfig::builder()
        .with_root_certificates(store)
        .with_no_client_auth();
    crypto.alpn_protocols = vec![b"h3".to_vec()];
    crypto.enable_early_data = false;
    let source = opt.bind.unwrap_or(if opt.listen.is_ipv4() {
        std::net::IpAddr::V4(std::net::Ipv4Addr::LOCALHOST)
    } else {
        std::net::IpAddr::V6(std::net::Ipv6Addr::LOCALHOST)
    });
    anyhow::ensure!(
        source.is_ipv4() == opt.listen.is_ipv4(),
        "client source and destination IP families differ"
    );
    let socket = SocketAddr::new(source, 0);
    let endpoint = Endpoint::client(socket)?;
    let tls = QuicClientConfig::try_from(crypto)?;
    let started = Instant::now();
    let connection = endpoint
        .connect_with(
            quinn::ClientConfig::new(Arc::new(tls)),
            opt.listen,
            &opt.sni,
        )?
        .await
        .context("HTTP/3 TLS connection")?;
    let (mut driver, mut client) = h3::client::new(Connection::new(connection)).await?;
    let handshake_ms = started.elapsed().as_secs_f64() * 1000.0;
    let driver = tokio::spawn(async move {
        let _ = std::future::poll_fn(|cx| driver.poll_close(cx)).await;
    });
    let path = if opt.path.starts_with('/') {
        opt.path
    } else {
        format!("/{}", opt.path)
    };
    let mut last = None;
    let mut request_ms = Vec::with_capacity(opt.repeat);
    for _ in 0..opt.repeat {
        let started = Instant::now();
        let mut request = http::Request::builder()
            .method(opt.method.as_str())
            .uri(format!("https://{}{path}", opt.host));
        for value in &opt.header {
            let (key, value) = value
                .split_once(':')
                .context("--header must use Name: Value")?;
            request = request.header(key, value.trim());
        }
        let mut stream = client.send_request(request.body(())?).await?;
        if opt.empty_data_before_body {
            stream.send_data(Bytes::new()).await?;
        }
        let mut early_response = None;
        if let Some(body) = &opt.body {
            stream
                .send_data(Bytes::copy_from_slice(body.as_bytes()))
                .await?;
        } else if let Some(path) = &opt.body_file {
            let data = std::fs::read(path)?;
            anyhow::ensure!(data.len() <= 16 * 1024 * 1024, "test body file too large");
            for (index, chunk) in data.chunks(16 * 1024).enumerate() {
                stream.send_data(Bytes::copy_from_slice(chunk)).await?;
                // Pingora's WAF inspects up to 64 KiB before opening the
                // origin request. Pausing after only one 16 KiB DATA chunk
                // waits on an origin that has intentionally not been called.
                // Five chunks cross that boundary while keeping FIN pending.
                if index == 4 {
                    if opt.resume_body_after_headers {
                        loop {
                            let response = stream.recv_response().await?;
                            if !response.status().is_informational() {
                                early_response = Some(response);
                                break;
                            }
                        }
                    }
                    if let Some(marker) = &opt.resume_body_after_marker {
                        wait_for_test_marker(marker, Duration::from_secs(opt.timeout_seconds))
                            .await?;
                    }
                }
            }
        }
        if let (Some(marker), Some(release)) =
            (&opt.before_finish_marker, &opt.before_finish_release_marker)
        {
            std::fs::write(marker, b"DATA sent; request FIN pending")?;
            // Explicit release occurs only after the Edge accepted this
            // stream and emitted the QUIC drain notification on SIGTERM.
            wait_for_test_marker(release, Duration::from_secs(opt.timeout_seconds)).await?;
        }
        if opt.response_before_finish {
            anyhow::ensure!(
                opt.trailer.is_empty(),
                "early response cannot include trailers"
            );
        } else if opt.trailer.is_empty() {
            stream.finish().await?;
        } else {
            let mut trailer_fields = http::HeaderMap::new();
            for field in &opt.trailer {
                let (name, value) = field
                    .split_once(':')
                    .context("--trailer must use Name: Value")?;
                trailer_fields.append(
                    http::header::HeaderName::from_bytes(name.as_bytes())?,
                    http::header::HeaderValue::from_str(value.trim())?,
                );
            }
            if let Some(marker) = &opt.trailers_after_marker {
                wait_for_test_marker(marker, Duration::from_secs(opt.timeout_seconds)).await?;
            }
            stream.send_trailers(trailer_fields).await?;
            stream.finish().await?;
        }
        if let (Some(marker), Some(release)) = (
            &opt.before_response_read_marker,
            &opt.before_response_read_release_marker,
        ) {
            std::fs::write(marker, b"request finished; client response read pending")?;
            wait_for_test_marker(release, Duration::from_secs(opt.timeout_seconds)).await?;
        }
        let response = loop {
            let response = if let Some(response) = early_response.take() {
                response
            } else if opt.response_before_finish {
                tokio::time::timeout(Duration::from_secs(3), stream.recv_response())
                    .await
                    .context("HTTP/3 error response did not arrive before request FIN")??
            } else {
                stream.recv_response().await?
            };
            if !response.status().is_informational() {
                break response;
            }
        };
        let status = response.status().as_u16();
        let set_cookies = response
            .headers()
            .get_all(http::header::SET_COOKIE)
            .iter()
            .map(|value| String::from_utf8_lossy(value.as_bytes()).into_owned())
            .collect();
        let headers = response
            .headers()
            .iter()
            .map(|(name, value)| {
                (
                    name.as_str().to_string(),
                    String::from_utf8_lossy(value.as_bytes()).into_owned(),
                )
            })
            .collect();
        let mut body = Vec::new();
        while let Some(mut chunk) = stream.recv_data().await? {
            anyhow::ensure!(
                body.len() + chunk.remaining() < 40 * 1_048_576,
                "test response too large"
            );
            let len = chunk.remaining();
            body.extend_from_slice(&chunk.copy_to_bytes(len));
        }
        request_ms.push(started.elapsed().as_secs_f64() * 1000.0);
        last = Some(Reply {
            status,
            version: "h3",
            headers,
            set_cookies,
            body: String::from_utf8(body)?,
            repeat: opt.repeat,
            handshake_ms,
            request_ms: Vec::new(),
        });
    }
    drop(client);
    driver.abort();
    endpoint.close(0_u32.into(), b"test finished");
    let mut result = last.context("no HTTP/3 response received")?;
    result.request_ms = request_ms;
    Ok(result)
}
