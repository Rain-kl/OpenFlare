use crate::runtime_logs::RuntimeLogs;
use anyhow::{anyhow, Context, Result};
use http::{Request, Response};
use http_body_util::BodyExt;
use hyper::body::Incoming;
use openflare_compute_call::stream::Stream;
use std::future::Future;
use std::sync::mpsc;
use std::thread::{self, JoinHandle};
use std::time::Duration;
use tokio::{sync::oneshot, time::Instant};
use tokio_util::task::AbortOnDropHandle;
use wasmtime::component::{Component, Linker, ResourceTable};
use wasmtime::{Config, Engine, Store, StoreLimits, StoreLimitsBuilder};
use wasmtime_wasi::cli::{WasiCli, WasiCliView};
use wasmtime_wasi::p2::bindings::cli;
use wasmtime_wasi::{WasiCtx, WasiCtxView, WasiView};
use wasmtime_wasi_http::p2::bindings::http::types::{ErrorCode, Scheme};
use wasmtime_wasi_http::p2::bindings::ProxyPre;
use wasmtime_wasi_http::{
    Error as WasiHttpError, RequestOptions, WasiBody, WasiHttpCtx, WasiHttpCtxView, WasiHttpHooks,
    WasiHttpView,
};

const LINEAR_MEMORY_BYTES: usize = 32 << 20;
const FUEL_PER_CALL: u64 = 100_000_000;
const EPOCH_INTERVAL: Duration = Duration::from_millis(10);
const MAX_BODY_WRITE_BYTES: usize = 64 << 10;

pub(crate) use openflare_compute_call::MAX_BODY_BYTES;
pub(crate) const EXECUTION_TIMEOUT: Duration = Duration::from_secs(1);

pub(crate) struct Runtime {
    engine: Engine,
    linker: Linker<Invocation>,
    _ticker: EpochTicker,
}

impl Runtime {
    pub(crate) fn new() -> Result<Self> {
        let mut config = Config::new();
        config.consume_fuel(true).epoch_interruption(true);
        let engine = Engine::new(&config)?;
        let mut linker = Linker::new(&engine);
        wasmtime_wasi_http::p2::add_to_linker_async(&mut linker)?;
        add_cli_interfaces(&mut linker)?;
        let ticker = EpochTicker::start(engine.clone())?;
        Ok(Self {
            engine,
            linker,
            _ticker: ticker,
        })
    }

    pub(crate) fn compile(&self, wasm: &[u8]) -> Result<Function> {
        let component = Component::from_binary(&self.engine, wasm)
            .map_err(|error| error.context("compile WASI component"))?;
        let instance = self
            .linker
            .instantiate_pre(&component)
            .map_err(|error| error.context("resolve WASI HTTP imports"))?;
        let pre =
            ProxyPre::new(instance).map_err(|error| error.context("link WASI HTTP export"))?;
        Ok(Function {
            pre,
            runtime_logs: None,
        })
    }
}

pub(crate) struct Function {
    pre: ProxyPre<Invocation>,
    runtime_logs: Option<(u64, RuntimeLogs)>,
}

pub(crate) struct StreamingResponse {
    pub(crate) response: Response<wasmtime_wasi_http::p2::body::HyperOutgoingBody>,
    pub(crate) guest: AbortOnDropHandle<Result<()>>,
}

impl Function {
    pub(crate) fn capture_runtime_logs(&mut self, deployment_id: u64, logs: RuntimeLogs) {
        self.runtime_logs = Some((deployment_id, logs));
    }

    pub(crate) async fn verify_instance(&self) -> Result<()> {
        let mut store = self.store()?;
        tokio::time::timeout(EXECUTION_TIMEOUT, self.pre.instantiate_async(&mut store))
            .await
            .context("initialize WASI instance within its deadline")??;
        Ok(())
    }

    pub(crate) async fn invoke(
        &self,
        request: Request<Incoming>,
        deadline: Instant,
        metrics: Option<(&crate::metrics::Metrics, u64)>,
    ) -> Result<StreamingResponse> {
        let mut store = self.store()?;
        let (sender, receiver) = oneshot::channel();
        let scheme = if request
            .headers()
            .get("x-forwarded-proto")
            .is_some_and(|value| value.as_bytes() == b"https")
        {
            Scheme::Https
        } else {
            Scheme::Http
        };
        let request = request.map(|body| {
            Stream::new(body, MAX_BODY_BYTES, deadline, ()).map_err(|error| {
                if error.is::<http_body_util::LengthLimitError>() {
                    WasiHttpError::HttpRequestBodySize(Some(MAX_BODY_BYTES as u64))
                } else if error
                    .downcast_ref::<std::io::Error>()
                    .is_some_and(|io| io.kind() == std::io::ErrorKind::TimedOut)
                {
                    WasiHttpError::ConnectionReadTimeout
                } else {
                    WasiHttpError::ConnectionTerminated
                }
            })
        });
        let incoming = store
            .data_mut()
            .http()
            .new_incoming_request(scheme, request)?;
        let response = store.data_mut().http().new_response_outparam(sender)?;
        let pre = self.pre.clone();
        let metrics = metrics.map(|(metrics, id)| metrics.start(id));
        let guest = AbortOnDropHandle::new(tokio::spawn(async move {
            let run = async {
                let proxy = pre.instantiate_async(&mut store).await?;
                proxy
                    .wasi_http_incoming_handler()
                    .call_handle(store, incoming, response)
                    .await?;
                Ok::<(), anyhow::Error>(())
            };
            let run = async { tokio::time::timeout_at(deadline, run).await? };
            match metrics {
                Some(mut execution) => execution.measure(run).await,
                None => run.await,
            }
        }));
        let response = match receiver.await {
            Ok(response) => {
                response.map_err(|code| anyhow!("function returned WASI HTTP error: {code:?}"))?
            }
            Err(_) => {
                guest.await??;
                anyhow::bail!("function returned without an HTTP response");
            }
        };
        Ok(StreamingResponse { response, guest })
    }

    fn store(&self) -> Result<Store<Invocation>> {
        let mut wasi = WasiCtx::builder();
        if let Some((deployment_id, logs)) = &self.runtime_logs {
            wasi.stdout(logs.output(*deployment_id, "stdout"))
                .stderr(logs.output(*deployment_id, "stderr"));
        }
        let mut store = Store::new(self.pre.engine(), Invocation::new(wasi.build()));
        store.limiter(|state| &mut state.limits);
        store.set_fuel(FUEL_PER_CALL)?;
        store.set_epoch_deadline(EpochTicker::ticks_for(EXECUTION_TIMEOUT));
        Ok(store)
    }
}

fn add_cli_interfaces(linker: &mut Linker<Invocation>) -> wasmtime::Result<()> {
    // The Rust standard library imports these interfaces. The store starts with
    // empty environment and terminal state, and an exit traps the current call.
    let cli_context = Invocation::cli;
    cli::environment::add_to_linker::<_, WasiCli>(linker, cli_context)?;
    cli::exit::add_to_linker::<_, WasiCli>(linker, cli_context)?;
    cli::terminal_input::add_to_linker::<_, WasiCli>(linker, cli_context)?;
    cli::terminal_output::add_to_linker::<_, WasiCli>(linker, cli_context)?;
    cli::terminal_stdin::add_to_linker::<_, WasiCli>(linker, cli_context)?;
    cli::terminal_stdout::add_to_linker::<_, WasiCli>(linker, cli_context)?;
    cli::terminal_stderr::add_to_linker::<_, WasiCli>(linker, cli_context)
}

struct Invocation {
    wasi: WasiCtx,
    http: WasiHttpCtx,
    table: ResourceTable,
    hooks: PrivateHttp,
    limits: StoreLimits,
}

impl Invocation {
    fn new(wasi: WasiCtx) -> Self {
        Self {
            wasi,
            http: WasiHttpCtx::new(),
            table: ResourceTable::new(),
            hooks: PrivateHttp,
            limits: StoreLimitsBuilder::new()
                .memory_size(LINEAR_MEMORY_BYTES)
                .memories(1)
                .instances(16)
                .tables(16)
                .table_elements(16_384)
                .build(),
        }
    }
}

impl WasiView for Invocation {
    fn ctx(&mut self) -> WasiCtxView<'_> {
        WasiCtxView {
            ctx: &mut self.wasi,
            table: &mut self.table,
        }
    }
}

impl WasiHttpView for Invocation {
    fn http(&mut self) -> WasiHttpCtxView<'_> {
        WasiHttpCtxView {
            ctx: &mut self.http,
            table: &mut self.table,
            hooks: &mut self.hooks,
        }
    }
}

struct PrivateHttp;

type HttpCompletion = Box<dyn Future<Output = Result<(), WasiHttpError>> + Send>;
type OutgoingHttp =
    Box<dyn Future<Output = Result<(Response<WasiBody>, HttpCompletion), WasiHttpError>> + Send>;

impl WasiHttpHooks for PrivateHttp {
    fn send_request(
        &mut self,
        _request: Request<WasiBody>,
        _options: Option<RequestOptions>,
        _completed: HttpCompletion,
    ) -> OutgoingHttp {
        Box::new(async { Err(ErrorCode::HttpRequestDenied.into()) })
    }

    fn p2_outgoing_body_chunk_size(&mut self) -> usize {
        MAX_BODY_WRITE_BYTES
    }
}

pub(crate) struct EpochTicker {
    stop: mpsc::Sender<()>,
    thread: Option<JoinHandle<()>>,
}

impl EpochTicker {
    pub(crate) fn start(engine: Engine) -> Result<Self> {
        let (stop, receiver) = mpsc::channel();
        let thread = thread::Builder::new()
            .name("compute-wasm-epoch".into())
            .spawn(move || {
                while receiver.recv_timeout(EPOCH_INTERVAL) == Err(mpsc::RecvTimeoutError::Timeout)
                {
                    engine.increment_epoch();
                }
            })?;
        Ok(Self {
            stop,
            thread: Some(thread),
        })
    }

    pub(crate) fn ticks_for(duration: Duration) -> u64 {
        (duration.as_millis() / EPOCH_INTERVAL.as_millis()) as u64 + 1
    }
}

impl Drop for EpochTicker {
    fn drop(&mut self) {
        let _ = self.stop.send(());
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}
