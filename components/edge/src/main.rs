use anyhow::Result;
use clap::{Parser, Subcommand};
use std::path::PathBuf;
use tracing_subscriber::{filter::dynamic_filter_fn, prelude::*};

mod compute;
mod config;
mod control;
mod geoip;
mod offline_tls;
mod pages;
mod policy;
mod protocol;
mod proxy;
mod runtime;
mod telemetry;
mod tunnel;

const EDGE_VERSION: &str = match option_env!("OPENFLARE_EDGE_VERSION") {
    Some(version) => version,
    None => "dev",
};

fn edge_user_agent() -> String {
    format!("openflare-edge/{EDGE_VERSION}")
}

#[derive(Debug, Parser)]
#[command(name = "openflare-edge", version = EDGE_VERSION)]
struct Cli {
    #[command(subcommand)]
    command: Command,
}

#[derive(Debug, Subcommand)]
enum Command {
    /// Print the supported controller configuration sync protocol version.
    ConfigSyncVersion,
    /// Print the supported managed update protocol version.
    SelfUpdateVersion,
    /// Print the attack rules available for configuring protection groups.
    AttackRuleCatalog,
    /// Run isolated network probing worker loop (stdin/stdout NDJSON IPC).
    ProbeWorker {
        #[arg(long, default_value_t = 300)]
        idle_timeout_secs: u64,
    },
    Run {
        #[arg(long)]
        upgrade: bool,
        /// Keep legacy wildcard HTTP and HTTPS listeners on IPv4.
        #[arg(long)]
        keep_ipv4_listeners: bool,
        /// Try dual-stack sockets for wildcard ports behind a port mapping.
        #[arg(long, conflicts_with = "keep_ipv4_listeners")]
        auto_dual_stack: bool,

        #[arg(long)]
        server_url: String,
        #[arg(long, default_value = "discovery")]
        token_type: String,
        #[arg(long)]
        token_file: PathBuf,
        #[arg(long)]
        state_dir: PathBuf,
        #[arg(long, default_value = "127.0.0.1:8080")]
        http_listen: String,
        #[arg(long)]
        tls_listen: Option<String>,
        /// Opt-in HTTP/3 UDP socket, normally the same port as HTTPS/TCP.
        #[arg(long)]
        http3_listen: Option<String>,
        /// Externally advertised UDP port when NAT maps HTTP/3 to a container port.
        #[arg(long)]
        http3_advertise_port: Option<u16>,
        /// Independently provisioned 32-byte encryption key for optional offline TLS.
        #[arg(long)]
        offline_tls_key_file: Option<PathBuf>,
        /// Maximum offline trust interval in seconds (default: one hour).
        #[arg(long, default_value_t = 3600)]
        offline_tls_lease_secs: u64,
        /// Initial Edge mesh UDP port before the controller sends the node policy.
        #[arg(long, default_value_t = 19943)]
        ofc_peer_port: u16,
        /// Local compute executor control socket. Unset on proxy-only nodes.
        #[arg(long)]
        compute_control_socket: Option<PathBuf>,
        /// Local compute executor invocation socket for compute site traffic.
        #[arg(long)]
        compute_invoke_socket: Option<PathBuf>,
        /// Optional host fingerprint override matching a local Compute daemon on this machine.
        #[arg(long)]
        host_fingerprint: Option<String>,
    },
}

fn main() -> Result<()> {
    let cli = Cli::parse();
    if let Command::ProbeWorker { idle_timeout_secs } = cli.command {
        tracing_subscriber::registry()
            .with(
                tracing_subscriber::EnvFilter::try_from_default_env()
                    .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info")),
            )
            .with(
                tracing_subscriber::fmt::layer()
                    .with_ansi(false)
                    .with_writer(std::io::stderr),
            )
            .init();
        return openflare_probe::run_probe_worker(openflare_probe::ProbeWorkerConfig {
            user_agent: edge_user_agent(),
            idle_timeout: std::time::Duration::from_secs(idle_timeout_secs),
            ..Default::default()
        })
        .map_err(|err| anyhow::anyhow!("{err}"));
    }

    tracing_subscriber::registry()
        .with(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info")),
        )
        .with(tracing_subscriber::fmt::layer())
        .with(
            tracing_subscriber::fmt::layer()
                .with_ansi(false)
                .with_writer(telemetry::runtime_logs::LiveLogWriter::default)
                .with_filter(dynamic_filter_fn(|_, _| {
                    telemetry::runtime_logs::has_subscribers()
                })),
        )
        .init();

    match cli.command {
        Command::ProbeWorker { .. } => unreachable!(),
        Command::ConfigSyncVersion => {
            println!("{}", control::config_sync::VERSION);
            Ok(())
        }
        Command::SelfUpdateVersion => {
            println!("{}", control::update::VERSION);
            Ok(())
        }
        Command::AttackRuleCatalog => {
            println!(
                "{}",
                serde_json::to_string_pretty(&policy::attack_rule_catalog()?)?
            );
            Ok(())
        }
        Command::Run {
            upgrade,
            keep_ipv4_listeners,
            auto_dual_stack,
            server_url,
            token_type,
            token_file,
            state_dir,
            http_listen,
            tls_listen,
            http3_listen,
            http3_advertise_port,
            offline_tls_key_file,
            offline_tls_lease_secs,
            ofc_peer_port,
            compute_control_socket,
            compute_invoke_socket,
            host_fingerprint,
        } => {
            #[cfg(target_os = "linux")]
            harden_process();
            std::fs::create_dir_all(&state_dir)?;
            control::update::launch(&state_dir)?;
            let shared = config::SnapshotStore::open(&state_dir);
            if upgrade && state_dir.join("snapshot.json").exists() && shared.current().is_none() {
                anyhow::bail!("cannot upgrade without restoring an active configuration");
            }
            let keys = config::CertificateKeyRing::new();
            let offline_tls = offline_tls::OfflineTls::open(
                &state_dir,
                offline_tls_key_file.as_deref(),
                offline_tls_lease_secs,
                &server_url,
            )?;
            let mut listeners = runtime::Listeners::new(&http_listen, tls_listen.as_deref())?;
            if let Some(address) = http3_listen.as_deref() {
                anyhow::ensure!(
                    listeners.tls.is_some(),
                    "HTTP/3 requires an HTTPS/TCP listener"
                );
                listeners.http3 = Some(runtime::parse_listener(address)?);
                listeners.http3_ready = Some(std::sync::Arc::new(
                    std::sync::atomic::AtomicBool::new(false),
                ));
                anyhow::ensure!(
                    http3_advertise_port != Some(0),
                    "invalid HTTP/3 advertised port"
                );
                listeners.http3_advertise_port = http3_advertise_port;
            } else {
                anyhow::ensure!(
                    http3_advertise_port.is_none(),
                    "HTTP/3 advertise port requires --http3-listen"
                );
            }
            let try_dual_stack =
                !upgrade && !keep_ipv4_listeners && listeners.auto_dual_stack(auto_dual_stack);
            let spool = telemetry::AccessLogSpool::persistent(&state_dir);
            let mut control = control::Runtime::new(
                server_url,
                token_type,
                token_file,
                state_dir.clone(),
                shared.clone(),
                spool.clone(),
                listeners,
            )?
            .with_key_ring(keys.clone())
            .with_offline_tls(offline_tls)
            .with_initial_ofc_port(ofc_peer_port)
            .with_host_fingerprint(host_fingerprint)
            .with_compute_executor(compute_control_socket, compute_invoke_socket)?;
            let listeners = control.startup_listeners(try_dual_stack).clone();
            let (access_logs, log_writer) = telemetry::AccessLogBuffer::start(spool)?;
            let reload = proxy::run_server(
                proxy::DataPlaneState {
                    shared,
                    keys,
                    state_dir: state_dir.clone(),
                    listeners,
                    access_logs,
                },
                control,
                upgrade,
            )?;
            drop(log_writer);
            if reload && !control::update::restart_pending(&state_dir) {
                use std::os::unix::process::CommandExt;
                let mut args = std::env::args_os();
                let executable = std::env::current_exe()?;
                args.next();
                // An inherited listener retains its old socket options. Rebind it on reload.
                let error = std::process::Command::new(executable)
                    .args(args.filter(|arg| arg != "--upgrade"))
                    .exec();
                return Err(error.into());
            }
            Ok(())
        }
    }
}

#[cfg(target_os = "linux")]
fn harden_process() {
    // SAFETY: prctl(PR_SET_DUMPABLE, 0) sets the process dumpable flag without pointers.
    let rc = unsafe { libc::prctl(libc::PR_SET_DUMPABLE, 0, 0, 0, 0) };
    if rc != 0 {
        let err = std::io::Error::last_os_error();
        tracing::warn!(%err, "failed to mark process non-dumpable");
    }
    let limit = libc::rlimit {
        rlim_cur: 0,
        rlim_max: 0,
    };
    // SAFETY: `limit` is a valid initialized struct passed by shared pointer to setrlimit.
    let rlimit_rc = unsafe { libc::setrlimit(libc::RLIMIT_CORE, &limit) };
    if rlimit_rc != 0 {
        let err = std::io::Error::last_os_error();
        tracing::warn!(%err, "failed to disable core dumps via RLIMIT_CORE");
    }
}
