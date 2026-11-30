mod engine;
mod package;

use anyhow::{bail, ensure, Context, Result};
use bytes::Bytes;
use clap::Parser;
use engine::{Function, EXECUTION_TIMEOUT, MAX_BODY_BYTES};
use http::{header, Method, Request, Response, StatusCode};
use http_body_util::{BodyExt, Full, LengthLimitError, Limited};
use hyper::{body::Incoming, server::conn::http1, service::service_fn};
use std::convert::Infallible;
use std::fs;
use std::os::unix::fs::{FileTypeExt, MetadataExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;
use tokio::net::UnixListener;
use tokio::signal::unix::{signal, SignalKind};
use tokio::sync::Semaphore;
use wasmtime_wasi_http::io::TokioIo;

const MAX_CONNECTIONS: usize = 32;
const MAX_HEADER_BYTES: usize = 16 << 10;
const CONNECTION_TIMEOUT: Duration = Duration::from_secs(10);
const INPUT_TIMEOUT: Duration = Duration::from_secs(2);

#[derive(Parser)]
#[command(about = "Serve one verified WASI HTTP component on a private Unix socket")]
struct Options {
    /// Deployment package created by openflare compute pack.
    #[arg(long)]
    package: PathBuf,
    /// SHA-256 of the exact authorized package bytes.
    #[arg(long, value_parser = parse_digest)]
    sha256: [u8; 32],
    /// Absolute socket path under an existing private directory.
    #[arg(long)]
    socket: PathBuf,
    #[arg(long, default_value_t = 4, value_parser = clap::value_parser!(u8).range(1..=16))]
    concurrency: u8,
}

struct Server {
    function: Function,
    slots: Semaphore,
}

#[tokio::main(flavor = "multi_thread", worker_threads = 2)]
async fn main() -> Result<()> {
    tracing_subscriber::fmt()
        .with_writer(std::io::stderr)
        .init();
    let options = Options::parse();
    let wasm = package::load(&options.package, &options.sha256)?;
    let function = Function::compile(&wasm)?;
    function.verify_instance().await?;
    let server = Arc::new(Server {
        function,
        slots: Semaphore::new(usize::from(options.concurrency)),
    });
    let mut terminate = signal(SignalKind::terminate())?;
    let (listener, _socket) = bind_socket(&options.socket)?;
    let connections = Arc::new(Semaphore::new(MAX_CONNECTIONS));
    tracing::info!(socket = %options.socket.display(), "WASI HTTP component loaded");
    loop {
        let (client, _) = tokio::select! {
            result = listener.accept() => result.context("accept compute connection")?,
            _ = terminate.recv() => return Ok(()),
            result = tokio::signal::ctrl_c() => return result.context("wait for interrupt"),
        };
        let Ok(permit) = connections.clone().try_acquire_owned() else {
            continue;
        };
        let server = server.clone();
        tokio::spawn(async move {
            let _permit = permit;
            let conn = http1::Builder::new()
                .keep_alive(true)
                .header_read_timeout(None)
                .max_buf_size(MAX_HEADER_BYTES)
                .serve_connection(
                    TokioIo::new(client),
                    service_fn(move |request| {
                        let server = server.clone();
                        async move { Ok::<_, Infallible>(server.serve(request).await) }
                    }),
                );
            if let Ok(Err(error)) = tokio::time::timeout(CONNECTION_TIMEOUT, conn).await {
                tracing::debug!(%error, "compute connection closed");
            }
        });
    }
}

impl Server {
    async fn serve(&self, request: Request<Incoming>) -> Response<Full<Bytes>> {
        if request.method() == Method::CONNECT || request.headers().contains_key(header::UPGRADE) {
            return reject(StatusCode::BAD_REQUEST);
        }
        let Ok(_permit) = self.slots.try_acquire() else {
            return reject(StatusCode::SERVICE_UNAVAILABLE);
        };
        let (parts, body) = request.into_parts();
        let body =
            match tokio::time::timeout(INPUT_TIMEOUT, Limited::new(body, MAX_BODY_BYTES).collect())
                .await
            {
                Ok(Ok(body)) => body.to_bytes(),
                Ok(Err(error)) if error.is::<LengthLimitError>() => {
                    return reject(StatusCode::PAYLOAD_TOO_LARGE)
                }
                Ok(Err(_)) => return reject(StatusCode::BAD_REQUEST),
                Err(_) => return reject(StatusCode::REQUEST_TIMEOUT),
            };
        let request = Request::from_parts(parts, Full::new(body));
        match tokio::time::timeout(EXECUTION_TIMEOUT, self.function.invoke(request)).await {
            Ok(Ok(response)) => {
                let headers_len = response
                    .headers()
                    .iter()
                    .map(|(key, value)| key.as_str().len() + value.len() + 4)
                    .sum::<usize>();
                if headers_len > MAX_HEADER_BYTES || response.status().is_informational() {
                    return reject(StatusCode::BAD_GATEWAY);
                }
                response.map(Full::new)
            }
            Ok(Err(error)) => {
                tracing::debug!(%error, "compute invocation failed");
                match error.downcast_ref::<wasmtime::Trap>() {
                    Some(wasmtime::Trap::Interrupt | wasmtime::Trap::OutOfFuel) => {
                        reject(StatusCode::GATEWAY_TIMEOUT)
                    }
                    _ => reject(StatusCode::BAD_GATEWAY),
                }
            }
            Err(_) => reject(StatusCode::GATEWAY_TIMEOUT),
        }
    }
}

fn reject(status: StatusCode) -> Response<Full<Bytes>> {
    Response::builder()
        .status(status)
        .header(header::CONNECTION, "close")
        .header(header::CACHE_CONTROL, "no-store")
        .body(Full::new(Bytes::new()))
        .expect("static response headers are valid")
}

fn parse_digest(value: &str) -> Result<[u8; 32], &'static str> {
    let mut digest = [0; 32];
    hex::decode_to_slice(value, &mut digest).map_err(|_| "expected a 64-character SHA-256")?;
    Ok(digest)
}

struct SocketFile {
    path: PathBuf,
    device: u64,
    inode: u64,
}

impl Drop for SocketFile {
    fn drop(&mut self) {
        if let Ok(metadata) = fs::symlink_metadata(&self.path) {
            if metadata.file_type().is_socket()
                && metadata.dev() == self.device
                && metadata.ino() == self.inode
            {
                if let Err(error) = fs::remove_file(&self.path) {
                    tracing::warn!(%error, "cannot remove compute socket");
                }
            }
        }
    }
}

fn bind_socket(path: &Path) -> Result<(UnixListener, SocketFile)> {
    ensure!(path.is_absolute(), "compute socket path must be absolute");
    let Some(parent) = path.parent() else {
        bail!("compute socket directory is required");
    };
    let metadata = fs::symlink_metadata(parent).context("inspect compute socket directory")?;
    ensure!(
        metadata.is_dir() && metadata.permissions().mode() & 0o077 == 0,
        "compute socket directory must be private (0700)"
    );
    let listener = UnixListener::bind(path).with_context(|| format!("bind {}", path.display()))?;
    let metadata = fs::symlink_metadata(path)?;
    let socket = SocketFile {
        path: path.to_owned(),
        device: metadata.dev(),
        inode: metadata.ino(),
    };
    fs::set_permissions(path, fs::Permissions::from_mode(0o600))?;
    Ok((listener, socket))
}
