mod agent;
mod benchmark;
mod direct;
mod engine;
mod managed;
mod metrics;
mod package;
mod relay;
mod resources;

use anyhow::{bail, ensure, Context, Result};
use bytes::Bytes;
use clap::{Parser, Subcommand};
use engine::{Function, Runtime, EXECUTION_TIMEOUT, MAX_BODY_BYTES};
use http::{header, Method, Request, Response, StatusCode};
use http_body_util::{combinators::UnsyncBoxBody, BodyExt, Full};
use hyper::{body::Incoming, server::conn::http1, service::service_fn};
use managed::Managed;
use openflare_compute_call::{
    stream::{declared_body_too_large, BodyError, Stream},
    Verifier,
};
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
use tokio::sync::Semaphore;
use tokio::time::Instant;
use wasmtime_wasi_http::io::TokioIo;

const MAX_CONNECTIONS: usize = 32;
const MAX_HEADER_BYTES: usize = 16 << 10;
const PREPARATION_TIMEOUT: Duration = Duration::from_secs(45);
const CONNECTION_TIMEOUT: Duration = Duration::from_secs(10);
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
    /// Absolute invocation socket path under an existing private directory.
    #[arg(long, alias = "invoke-socket")]
    socket: Option<PathBuf>,
    #[arg(long, default_value_t = 4, value_parser = clap::value_parser!(u8).range(1..=16))]
    concurrency: u8,
    /// Separate authorized control socket for a managed set of deployments.
    #[arg(long)]
    control_socket: Option<PathBuf>,
    /// Master URL for standalone nodes. Omit when a local Edge Agent manages deployments.
    #[arg(long, requires_all = ["control_socket", "token_file"])]
    server_url: Option<String>,
    /// Registered node token for deployment sync, UDS auth, direct listener, or Relay onboarding.
    #[arg(long, requires = "control_socket")]
    token_file: Option<PathBuf>,
    /// Local CoreMark report to include in capacity samples.
    #[arg(long, requires = "control_socket")]
    benchmark_report: Option<PathBuf>,
    /// Optional host fingerprint override matching an Edge on the same machine.
    #[arg(long)]
    host_fingerprint: Option<String>,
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

type Reply = Response<UnsyncBoxBody<Bytes, BodyError>>;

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
    let runtime = Arc::new(Runtime::new()?);
    match options.control_socket {
        Some(control_path) => {
            let direct_url = options.direct.direct_url.clone();
            let direct = direct::Listener::bind(&options.direct).await?;
            let direct_enabled = direct.is_some();
            let direct_listen = direct.as_ref().map(|d| d.local_addr());
            let direct_tls = direct.as_ref().is_some_and(|d| d.is_tls());
            let token = options
                .token_file
                .as_deref()
                .map(agent::read_token)
                .transpose()?;
            let node_verifier = token
                .as_deref()
                .map(|raw| Verifier::direct(raw).context("Compute token did not produce a valid verifier"))
                .transpose()?;
            ensure!(
                options.socket.is_some() || direct_enabled || options.server_url.is_some(),
                "configure a Compute Unix socket, direct listener, or server URL"
            );
            let direct = match direct {
                Some(listener) => {
                    let verifier = node_verifier
                        .clone()
                        .context("Compute direct listener requires a valid node token")?;
                    Some((listener, verifier))
                }
                None => None,
            };
            let agent = options.server_url.zip(token).zip(node_verifier.clone());
            let (control, _control_socket) = bind_socket(&control_path)?;
            let invoke_socket = options.socket.clone();
            let unix = invoke_socket.as_deref().map(bind_socket).transpose()?;
            let state = Arc::new(Managed::new(
                runtime,
                concurrency,
                usize::from(options.max_deployments),
                options.benchmark_report.map(Arc::new),
                direct_enabled,
            ));
            let control_state = state.clone();
            let unix_state = state.clone();
            let unix_verifier = Arc::new(node_verifier);
            let agent_state = state.clone();
            let host_fingerprint_override = options.host_fingerprint;
            tokio::try_join!(
                serve(control, PREPARATION_TIMEOUT, move |request| {
                    let state = control_state.clone();
                    async move { state.control(request).await }
                }),
                async {
                    if let Some((listener, _socket)) = unix {
                        serve(listener, CONNECTION_TIMEOUT, move |request| {
                            let (state, verifier) = (unix_state.clone(), unix_verifier.clone());
                            async move { state.dispatch(request, verifier.as_ref().as_ref()).await }
                        })
                        .await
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
                    if let Some(((url, token), verifier)) = agent {
                        agent::run(agent::OnboardingConfig {
                            server_url: url,
                            token,
                            control_socket: control_path,
                            invoke_socket,
                            direct_listen,
                            direct_url,
                            direct_tls,
                            host_fingerprint_override,
                            managed: agent_state,
                            verifier,
                        })
                        .await
                    } else {
                        std::future::pending().await
                    }
                },
            )?;
            Ok(())
        }
        None => {
            let socket_path = options
                .socket
                .context("compute executor socket is required")?;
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
                async move { invoke(request, &function, slots, None).await }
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

async fn invoke(
    request: Request<Incoming>,
    function: &Function,
    slots: Arc<Semaphore>,
    metrics: Option<(&metrics::Metrics, u64)>,
) -> Reply {
    if request.method() == Method::CONNECT || request.headers().contains_key(header::UPGRADE) {
        return reject(StatusCode::BAD_REQUEST);
    }
    if declared_body_too_large(request.headers(), MAX_BODY_BYTES) {
        return reject(StatusCode::PAYLOAD_TOO_LARGE);
    }
    let head = request.method() == Method::HEAD;
    let Ok(permit) = slots.try_acquire_owned() else {
        return reject(StatusCode::SERVICE_UNAVAILABLE);
    };
    let deadline = Instant::now() + EXECUTION_TIMEOUT;
    match tokio::time::timeout_at(deadline, function.invoke(request, deadline, metrics)).await {
        Ok(Ok(engine::StreamingResponse { response, guest })) => {
            let (mut parts, body) = response.into_parts();
            let headers_len = parts
                .headers
                .iter()
                .map(|(name, value)| name.as_str().len() + value.as_bytes().len() + 4)
                .sum::<usize>();
            if headers_len > MAX_HEADER_BYTES || parts.status.is_informational() {
                return reject(StatusCode::BAD_GATEWAY);
            }
            // Send the final HTTP frame only after the handler returns successfully.
            let body = body
                .map_err(|error| -> BodyError { Box::new(error) })
                .with_trailers(finish_guest(guest));
            let body = Stream::new(body, MAX_BODY_BYTES, deadline, permit).boxed_unsync();
            if head
                || matches!(
                    parts.status,
                    StatusCode::NO_CONTENT | StatusCode::RESET_CONTENT | StatusCode::NOT_MODIFIED
                )
            {
                return match body.collect().await {
                    Ok(_) => Response::from_parts(parts, full_body(Bytes::new())),
                    Err(error) => invocation_failure(anyhow::Error::from_boxed(error)),
                };
            }
            if declared_body_too_large(&parts.headers, MAX_BODY_BYTES) {
                return reject(StatusCode::BAD_GATEWAY);
            }
            // Chunked framing lets an interrupted handler terminate without a success marker.
            parts.headers.remove(header::CONTENT_LENGTH);
            Response::from_parts(parts, body)
        }
        Ok(Err(error)) => invocation_failure(error),
        Err(error) => invocation_failure(error.into()),
    }
}

async fn finish_guest(
    guest: tokio_util::task::AbortOnDropHandle<anyhow::Result<()>>,
) -> Option<Result<http::HeaderMap, BodyError>> {
    match guest.await {
        Ok(Ok(())) => None,
        Ok(Err(error)) => Some(Err(error.into_boxed_dyn_error())),
        Err(error) => Some(Err(Box::new(error))),
    }
}

fn invocation_failure(error: anyhow::Error) -> Reply {
    tracing::debug!(%error, "compute invocation failed");
    let timeout = matches!(
        error.downcast_ref::<wasmtime::Trap>(),
        Some(wasmtime::Trap::Interrupt | wasmtime::Trap::OutOfFuel)
    ) || error.is::<tokio::time::error::Elapsed>()
        || error
            .downcast_ref::<std::io::Error>()
            .is_some_and(|error| error.kind() == std::io::ErrorKind::TimedOut);
    reject(if timeout {
        StatusCode::GATEWAY_TIMEOUT
    } else {
        StatusCode::BAD_GATEWAY
    })
}

fn full_body(bytes: Bytes) -> UnsyncBoxBody<Bytes, BodyError> {
    Full::new(bytes)
        .map_err(|never| match never {})
        .boxed_unsync()
}

fn reject(status: StatusCode) -> Reply {
    Response::builder()
        .status(status)
        .header(header::CONNECTION, "close")
        .header(header::CACHE_CONTROL, "no-store")
        .body(full_body(Bytes::new()))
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
