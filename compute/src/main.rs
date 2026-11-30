mod agent;
mod benchmark;
mod direct;
mod engine;
mod managed;
mod package;
mod resources;

use anyhow::{bail, ensure, Context, Result};
use bytes::Bytes;
use clap::{Parser, Subcommand};
use engine::{Function, Runtime, EXECUTION_TIMEOUT, MAX_BODY_BYTES};
use http::{header, Method, Request, Response, StatusCode};
use http_body_util::{BodyExt, Full, LengthLimitError, Limited};
use hyper::{body::Incoming, server::conn::http1, service::service_fn};
use managed::Managed;
use openflare_compute_call::Verifier;
use std::convert::Infallible;
use std::fs;
use std::future::Future;
use std::os::unix::fs::{FileTypeExt, MetadataExt, PermissionsExt};
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;
use tokio::io::{AsyncRead, AsyncWrite};
use tokio::net::UnixListener;
use tokio::signal::unix::{signal, SignalKind};
use tokio::sync::{OwnedSemaphorePermit, Semaphore};
use wasmtime_wasi_http::io::TokioIo;

const MAX_CONNECTIONS: usize = 32;
const MAX_HEADER_BYTES: usize = 16 << 10;
const PREPARATION_TIMEOUT: Duration = Duration::from_secs(45);
const CONNECTION_TIMEOUT: Duration = Duration::from_secs(10);
const INPUT_TIMEOUT: Duration = Duration::from_secs(2);
const VERSION: &str = match option_env!("OPENFLARE_COMPUTE_VERSION") {
    Some(version) => version,
    None => env!("CARGO_PKG_VERSION"),
};

#[derive(Parser)]
#[command(
    name = "openflare-compute",
    version = VERSION,
    about = "Host verified WASI HTTP applications",
    args_conflicts_with_subcommands = true,
    subcommand_negates_reqs = true
)]
struct Options {
    #[command(subcommand)]
    command: Option<Command>,

    /// Deployment package created by openflare compute pack.
    #[arg(
        long,
        required_unless_present = "control_socket",
        conflicts_with = "control_socket"
    )]
    package: Option<PathBuf>,
    /// SHA-256 of the exact authorized package bytes.
    #[arg(long, value_parser = parse_digest, requires = "package", required_unless_present = "control_socket")]
    sha256: Option<[u8; 32]>,
    /// Absolute socket path under an existing private directory.
    #[arg(long)]
    socket: Option<PathBuf>,
    #[arg(long, default_value_t = 4, value_parser = clap::value_parser!(u8).range(1..=16))]
    concurrency: u8,
    /// Separate authorized control socket for a managed set of deployments.
    #[arg(long)]
    control_socket: Option<PathBuf>,
    /// Master URL for standalone nodes. Omit when a local Edge Agent manages deployments.
    #[arg(long, requires_all = ["control_socket", "token_file"])]
    server_url: Option<String>,
    /// Path to this Compute node's Agent token.
    #[arg(long, requires = "server_url")]
    token_file: Option<PathBuf>,
    /// Local CoreMark report to include in capacity samples.
    #[arg(long, requires = "control_socket")]
    benchmark_report: Option<PathBuf>,
    /// Dedicated tunnel using this managed invocation socket.
    #[arg(long, requires_all = ["control_socket", "socket", "tunnel_call_key"])]
    tunnel_id: Option<u64>,
    /// Unpadded base64url public key for validating tunnel invocation grants.
    #[arg(long, requires = "tunnel_id")]
    tunnel_call_key: Option<String>,
    #[arg(long, default_value_t = 4, value_parser = clap::value_parser!(u8).range(2..=16))]
    max_deployments: u8,
    #[command(flatten)]
    direct: direct::DirectOptions,
}

#[derive(Subcommand)]
enum Command {
    /// Measure the fixed single-threaded Wasm CPU workload on this node.
    Benchmark {
        #[arg(long)]
        component: PathBuf,
        /// Atomically save a capacity-bound report for the managed executor.
        #[arg(long)]
        output: Option<PathBuf>,
    },
}

type Reply = Response<Full<Bytes>>;

#[tokio::main(flavor = "multi_thread", worker_threads = 2)]
async fn main() -> Result<()> {
    tracing_subscriber::fmt()
        .with_writer(std::io::stderr)
        .init();
    let mut options = Options::parse();
    let command = options.command.take();
    let mut terminate = signal(SignalKind::terminate())?;
    tokio::select! {
        result = async {
            match command {
                Some(Command::Benchmark { component, output }) => benchmark::run(&component, output.as_deref()).await,
                None => run(options).await,
            }
        } => result,
        _ = terminate.recv() => Ok(()),
        result = tokio::signal::ctrl_c() => result.context("wait for interrupt"),
    }
}

async fn run(options: Options) -> Result<()> {
    let concurrency = usize::from(options.concurrency);
    let tunnel_verifier = options
        .tunnel_id
        .zip(options.tunnel_call_key)
        .map(|(id, key)| Verifier::new(id, &key).context("invalid compute tunnel ID or public key"))
        .transpose()?;
    let runtime = Arc::new(Runtime::new()?);
    match options.control_socket {
        Some(control_path) => {
            let direct = direct::Listener::bind(options.direct).await?;
            let direct_enabled = direct.is_some();
            ensure!(
                options.socket.is_some() || direct_enabled,
                "configure a Compute Unix socket or HTTPS listener"
            );
            let agent = options
                .server_url
                .zip(options.token_file)
                .map(|(url, file)| agent::read_token(&file).map(|token| (url, token)))
                .transpose()?;
            let direct = match direct {
                Some(listener) => {
                    let (_, token) = agent
                        .as_ref()
                        .context("Compute HTTPS requires a node token")?;
                    let verifier =
                        Verifier::direct(token).context("set up Compute HTTPS authorization")?;
                    Some((listener, verifier))
                }
                None => None,
            };
            let (control, _control_socket) = bind_socket(&control_path)?;
            let unix = options.socket.as_deref().map(bind_socket).transpose()?;
            let state = Arc::new(Managed::new(
                runtime,
                concurrency,
                usize::from(options.max_deployments),
                options.benchmark_report.map(Arc::new),
            ));
            let control_state = state.clone();
            let unix_state = state.clone();
            let tunnel_verifier = Arc::new(tunnel_verifier);
            tokio::try_join!(
                serve(control, PREPARATION_TIMEOUT, move |request| {
                    let state = control_state.clone();
                    async move { state.control(request).await }
                }),
                async {
                    if let Some((listener, _socket)) = unix {
                        serve(listener, CONNECTION_TIMEOUT, move |request| {
                            let (state, verifier) = (unix_state.clone(), tunnel_verifier.clone());
                            async move { state.dispatch(request, verifier.as_ref().as_ref()).await }
                        }).await
                    } else {
                        std::future::pending().await
                    }
                },
                async {
                    if let Some((listener, verifier)) = direct {
                        listener.run(state, verifier).await
                    } else {
                        std::future::pending().await
                    }
                },
                async {
                    if let Some((url, token)) = agent {
                        agent::run(&url, token, control_path, direct_enabled).await
                    } else {
                        std::future::pending().await
                    }
                },
            )?;
            Ok(())
        }
        None => {
            let socket_path = options.socket.context("compute executor socket is required")?;
            let package = options.package.context("deployment package is required")?;
            let sha256 = options.sha256.context("deployment SHA-256 is required")?;
            let compiler = runtime.clone();
            let function = tokio::task::spawn_blocking(move || {
                compiler.compile(&package::load(&package, &sha256)?)
            })
            .await??;
            function.verify_instance().await?;
            let (listener, _socket) = bind_socket(&socket_path)?;
            let function = Arc::new(function);
            let slots = Arc::new(Semaphore::new(concurrency));
            tracing::info!(socket = %socket_path.display(), "WASI HTTP component loaded");
            serve(listener, CONNECTION_TIMEOUT, move |request| {
                let function = function.clone();
                let slots = slots.clone();
                async move { invoke(request, &function, slots).await }
            })
            .await
        }
    }
}

async fn serve<F, R>(listener: UnixListener, timeout: Duration, handle: F) -> Result<()>
where
    F: Fn(Request<Incoming>) -> R + Send + Clone + 'static,
    R: Future<Output = Reply> + Send + 'static,
{
    let connections = Arc::new(Semaphore::new(MAX_CONNECTIONS));
    loop {
        let (client, _) = listener
            .accept()
            .await
            .context("accept compute connection")?;
        let Ok(permit) = connections.clone().try_acquire_owned() else {
            continue;
        };
        let handle = handle.clone();
        tokio::spawn(async move {
            let _permit = permit;
            serve_connection(client, timeout, handle).await;
        });
    }
}

async fn serve_connection<I, F, R>(client: I, timeout: Duration, handle: F)
where
    I: AsyncRead + AsyncWrite + Unpin + Send + 'static,
    F: Fn(Request<Incoming>) -> R + Send + 'static,
    R: Future<Output = Reply> + Send + 'static,
{
    let conn = http1::Builder::new()
        .keep_alive(true)
        // Keep leased response bytes in the write queue until they reach the socket.
        .writev(true)
        .header_read_timeout(None)
        .max_buf_size(MAX_HEADER_BYTES)
        .serve_connection(
            TokioIo::new(client),
            service_fn(move |request| {
                let result = handle(request);
                async move { Ok::<_, Infallible>(result.await) }
            }),
        );
    if let Ok(Err(error)) = tokio::time::timeout(timeout, conn).await {
        tracing::debug!(%error, "compute connection closed");
    }
}

async fn invoke(request: Request<Incoming>, function: &Function, slots: Arc<Semaphore>) -> Reply {
    if request.method() == Method::CONNECT || request.headers().contains_key(header::UPGRADE) {
        return reject(StatusCode::BAD_REQUEST);
    }
    let Ok(permit) = slots.try_acquire_owned() else {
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
    match tokio::time::timeout(EXECUTION_TIMEOUT, function.invoke(request)).await {
        Ok(Ok(response)) => {
            let headers_len = response
                .headers()
                .iter()
                .map(|(key, value)| key.as_str().len() + value.len() + 4)
                .sum::<usize>();
            if headers_len > MAX_HEADER_BYTES || response.status().is_informational() {
                return reject(StatusCode::BAD_GATEWAY);
            }
            response.map(|bytes| {
                Full::new(Bytes::from_owner(InvocationOutput {
                    bytes,
                    _permit: permit,
                }))
            })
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

struct InvocationOutput {
    bytes: Bytes,
    _permit: OwnedSemaphorePermit,
}

impl AsRef<[u8]> for InvocationOutput {
    fn as_ref(&self) -> &[u8] {
        self.bytes.as_ref()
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
