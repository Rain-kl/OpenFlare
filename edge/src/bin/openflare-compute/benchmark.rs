use super::engine::EpochTicker;
use anyhow::{ensure, Context, Result};
use sha2::{Digest, Sha256};
use std::{
    fs::File,
    io::Read,
    path::Path,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};
use wasmtime::component::{Component, Linker, ResourceTable};
use wasmtime::{Config, Engine, Store, StoreLimits, StoreLimitsBuilder};
use wasmtime_wasi::p2::{bindings::CommandPre, pipe::MemoryOutputPipe};
use wasmtime_wasi::{WasiCtx, WasiCtxView, WasiView};

const COMPONENT_SHA256: &str = "6bd5c7841a17844a35a95b17726c49999bd200b53e94a72b9054840fbfc4caf0";
const PROFILE: &str = "coremark-v1.01-wasi-sdk34-wasmtime48.0.10-cranelift-fuel-v1";
const COMPONENT_BYTES: u64 = 128 << 10;
const DEADLINE: Duration = Duration::from_secs(120);

struct State {
    ctx: WasiCtx,
    table: ResourceTable,
    limits: StoreLimits,
}

impl WasiView for State {
    fn ctx(&mut self) -> WasiCtxView<'_> {
        WasiCtxView {
            ctx: &mut self.ctx,
            table: &mut self.table,
        }
    }
}

pub(crate) async fn run(path: &Path) -> Result<()> {
    let file = File::open(path).context("open benchmark component")?;
    ensure!(
        file.metadata()?.is_file(),
        "benchmark component must be a regular file"
    );
    let mut bytes = Vec::new();
    file.take(COMPONENT_BYTES + 1).read_to_end(&mut bytes)?;
    ensure!(
        hex::encode(Sha256::digest(&bytes)) == COMPONENT_SHA256,
        "benchmark component digest mismatch"
    );

    let start = Instant::now();
    let (engine, pre) = tokio::task::spawn_blocking(move || {
        let mut config = Config::new();
        config.consume_fuel(true).epoch_interruption(true);
        let engine = Engine::new(&config)?;
        let mut linker = Linker::new(&engine);
        wasmtime_wasi::p2::add_to_linker_async(&mut linker)?;
        let component = Component::from_binary(&engine, &bytes)?;
        let pre = CommandPre::new(linker.instantiate_pre(&component)?)?;
        Ok::<_, anyhow::Error>((engine, pre))
    })
    .await??;
    let compile_ms = start.elapsed().as_millis();
    let _ticker = EpochTicker::start(engine.clone())?;
    let performance = sample(&engine, &pre, "0", "0xe9f5").await?;
    let validation = sample(&engine, &pre, "0x3415", "0x18f2").await?;
    println!(
        "{}",
        serde_json::json!({
            "profile": PROFILE,
            "component_sha256": COMPONENT_SHA256,
            "iterations_per_second": performance.0,
            "performance_seconds": performance.1,
            "validation_seconds": validation.1,
            "compile_ms": compile_ms,
            "measured_at_unix": SystemTime::now().duration_since(UNIX_EPOCH)?.as_secs(),
        })
    );
    Ok(())
}

async fn sample(
    engine: &Engine,
    pre: &CommandPre<State>,
    seed: &str,
    crc: &str,
) -> Result<(f64, f64)> {
    let stdout = MemoryOutputPipe::new(4096);
    let mut store = Store::new(
        engine,
        State {
            ctx: WasiCtx::builder()
                .args(&["coremark", seed, seed, "0x66", "0"])
                .stdout(stdout.clone())
                .build(),
            table: ResourceTable::new(),
            limits: StoreLimitsBuilder::new().memory_size(32 << 20).build(),
        },
    );
    store.limiter(|state| &mut state.limits);
    store.set_fuel(u64::MAX)?;
    store.fuel_async_yield_interval(Some(10_000_000))?;
    store.set_epoch_deadline(EpochTicker::ticks_for(DEADLINE));
    let command = pre.instantiate_async(&mut store).await?;
    command
        .wasi_cli_run()
        .call_run(&mut store)
        .await?
        .map_err(|()| anyhow::anyhow!("CoreMark workload exited with an error"))?;
    let bytes = stdout.contents();
    let text = std::str::from_utf8(&bytes)?;
    let field = |name| {
        text.lines()
            .filter_map(|line| line.split_once(':'))
            .find(|(key, _)| key.trim() == name)
            .map(|(_, value)| value.trim())
    };
    ensure!(
        text.lines()
            .any(|line| line.starts_with("Correct operation validated."))
            && field("CoreMark Size") == Some("666")
            && field("seedcrc") == Some(crc),
        "CoreMark workload validation did not pass"
    );
    let seconds: f64 = field("Total time (secs)")
        .context("missing benchmark duration")?
        .parse()?;
    let score: f64 = field("Iterations/Sec")
        .context("missing benchmark score")?
        .parse()?;
    ensure!(
        seconds.is_finite() && seconds >= 10.0 && score.is_finite() && score > 0.0,
        "CoreMark sample must run for at least 10 seconds and report a positive score"
    );
    Ok((score, seconds))
}
