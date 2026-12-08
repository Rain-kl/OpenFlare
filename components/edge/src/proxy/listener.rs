use super::{DataPlaneState, ProxyService};
use crate::{
    config::{CertificateKeyRing, SnapshotStore},
    control::Runtime,
    runtime::performance::seconds,
};
use async_trait::async_trait;
use pingora::{
    apps::HttpServerOptions,
    listeners::{tls::TlsSettings, TlsAccept},
    protocols::http::v2::server::default_h2_options,
    proxy::http_proxy_service,
    server::{
        configuration::{Opt, ServerConf},
        RunArgs, Server, ShutdownSignal, ShutdownSignalWatch,
    },
    tls::{
        ext,
        ssl::{NameType, SslRef},
    },
};
use std::sync::{
    atomic::{AtomicBool, Ordering},
    Arc,
};

struct DynamicCertificateCallback {
    state: SnapshotStore,
    keys: CertificateKeyRing,
    offline_tls: Option<crate::offline_tls::OfflineTls>,
}

#[async_trait]
impl TlsAccept for DynamicCertificateCallback {
    async fn certificate_callback(&self, ssl: &mut SslRef) {
        let sni = ssl
            .servername(NameType::HOST_NAME)
            .map(str::to_owned)
            .unwrap_or_default();
        if sni.is_empty() {
            tracing::warn!("TLS connection has no SNI; rejecting certificate selection");
            return;
        };
        let Some(config) = self.state.current() else {
            tracing::warn!(sni, "TLS handshake arrived before configuration was ready");
            return;
        };
        let Some((cert_id, certificate)) = config.certificate_for_host(&sni) else {
            tracing::warn!(sni, "no TLS certificate matches SNI");
            return;
        };
        if self
            .offline_tls
            .as_ref()
            .is_some_and(|offline| !offline.allowed(&config, certificate))
        {
            tracing::warn!(sni, "TLS authorization missing or expired");
            return;
        }
        let Some(private_key) = self.keys.get(cert_id, &certificate.cert_sha256) else {
            tracing::warn!(
                sni,
                cert_id,
                "TLS private key is not hydrated in memory; refusing handshake"
            );
            return;
        };
        if let Err(error) = ext::ssl_use_certificate(ssl, &certificate.cert) {
            tracing::error!(sni, error = %error, "failed to install TLS certificate");
            return;
        }
        for intermediate in &certificate.chain {
            if let Err(error) = ext::ssl_add_chain_cert(ssl, intermediate) {
                tracing::error!(sni, %error, "failed to install TLS intermediate");
            }
        }
        if let Err(error) = ext::ssl_use_private_key(ssl, &private_key) {
            tracing::error!(sni, error = %error, "failed to install TLS private key");
        }
    }
}

// Trigger HTTP/3 GOAWAY/draining while Pingora's HTTPS relay is still live.
struct EdgeShutdownWatch {
    inner: crate::runtime::performance::ReloadWatch,
    http3: Option<super::http3::DrainControl>,
}

#[async_trait]
impl ShutdownSignalWatch for EdgeShutdownWatch {
    async fn recv(&self) -> ShutdownSignal {
        loop {
            let signal = self.inner.recv().await;
            if let Some(control) = &self.http3 {
                match signal {
                    ShutdownSignal::GracefulTerminate => control.clone().drain().await,
                    ShutdownSignal::GracefulUpgrade => {
                        if let Err(error) = control.clone().stop_admission().await {
                            // A replacement running --upgrade is waiting for
                            // TCP FDs. Returning GracefulTerminate instead
                            // would kill both instances. Keep old TCP alive
                            // and handle another signal; the replacement can
                            // time out without causing downtime.
                            tracing::error!(%error, "HTTP/3 admission not stopped; retaining old TCP service instead of transferring FDs");
                            continue;
                        }
                    }
                    ShutdownSignal::FastShutdown => control.fast_shutdown(),
                }
            }
            return signal;
        }
    }
}

pub fn run_server(
    state: DataPlaneState,
    mut control: Runtime,
    upgrade: bool,
) -> anyhow::Result<bool> {
    let DataPlaneState {
        shared,
        keys,
        state_dir,
        listeners,
        access_logs,
    } = state;
    let pid_file = state_dir.join("openflare-edge.pid");
    let offline_tls = control.offline_tls();
    let http3_relay_secret = if listeners.http3.is_some() {
        Some(super::http3::relay_secret(&state_dir, upgrade)?)
    } else {
        None
    };
    let geo_ip = control.geo_ip();
    let pages_releases = control.pages_releases();
    let performance = control.performance();
    let tunnel_routing = control.tunnel_routing();
    let active_policy = performance.current();
    let startup = active_policy.policy.settings.as_ref().map(|s| &s.startup);
    let mut conf = ServerConf {
        // Drain active requests briefly before re-executing the node for startup-only settings.
        grace_period_seconds: Some(2),
        daemon: false,
        working_directory: Some(state_dir.clone()),
        error_log: Some(
            state_dir
                .join("openflare-edge.log")
                .to_string_lossy()
                .into_owned(),
        ),
        pid_file: pid_file.to_string_lossy().into_owned(),
        upgrade_sock: state_dir
            .join("openflare-edge-upgrade.sock")
            .to_string_lossy()
            .into_owned(),
        ..ServerConf::default()
    };
    if let Some(startup) = startup {
        startup.configure_server(&mut conf);
    }
    tracing::info!(
        threads = conf.threads,
        upstream_keepalive_pool_size = conf.upstream_keepalive_pool_size,
        "starting Pingora workers"
    );
    let cache =
        super::cache::EdgeCache::new(control.block_cache(), control.mesh(), performance.clone());
    control.set_http_cache_rpc(cache.rpc_handler());
    let index_cleanup = cache.index_cleanup();
    let mut server = Server::new_with_opt_and_conf(
        Some(Opt {
            upgrade,
            ..Opt::default()
        }),
        conf,
    );
    let bootstrap = server.bootstrap_as_a_service();
    let mut service = http_proxy_service(
        &Arc::clone(&server.configuration),
        ProxyService {
            cache,
            state: shared.clone(),
            rate_limiter: Default::default(),
            login_limiter: Default::default(),
            connections: Default::default(),
            pages_releases,
            pages_ofpd: control.pages_ofpd(),
            mesh: control.mesh(),
            pow: Default::default(),
            geo_ip,
            access_logs,
            offline_tls: offline_tls.clone(),
            http3_relay_secret: http3_relay_secret.clone(),
            http3_port: listeners
                .http3
                .map(|address| listeners.http3_advertise_port.unwrap_or(address.port())),
            http3_ready: listeners.http3_ready.clone(),
            performance: performance.clone(),
            tunnel_routing,
            tunnel_ingress: control.tunnel_ingress(),
            compute_ingress: control.compute_ingress(),
            compute_routes: control.compute_routes(),
            compute_paths: control.compute_paths(),
            compute_observations: control.compute_observations(),
        },
    );
    if let Some(startup) = startup {
        let mut options = HttpServerOptions::default();
        options.h2c = startup.h2c;
        options.keepalive_request_limit =
            (startup.keepalive_request_limit != 0).then_some(startup.keepalive_request_limit);
        options.h2_idle_timeout = seconds(startup.h2_idle_timeout);

        let mut h2 = default_h2_options();
        h2.max_concurrent_streams(startup.max_concurrent_streams)
            .initial_window_size(startup.initial_window_size)
            .initial_connection_window_size(startup.initial_connection_window_size)
            .max_frame_size(startup.max_frame_size)
            .max_header_list_size(startup.max_header_list_size)
            .header_table_size(startup.header_table_size)
            .max_send_buffer_size(startup.max_send_buffer_size);

        let proxy = service
            .app_logic_mut()
            .expect("configure Pingora proxy before starting");
        proxy.server_options = Some(options);
        proxy.h2_options = Some(h2);
        service.add_tcp_with_settings(
            &listeners.http.to_string(),
            startup.socket_options(listeners.http.is_ipv6()),
        );
    } else {
        service.add_tcp(&listeners.http.to_string());
    }
    if let Some(listen) = listeners.tls {
        let mut settings = TlsSettings::with_callbacks(Box::new(DynamicCertificateCallback {
            state: shared.clone(),
            keys: keys.clone(),
            offline_tls: offline_tls.clone(),
        }))?;
        if offline_tls.is_some() {
            settings.set_session_cache_mode(pingora::tls::ssl::SslSessionCacheMode::OFF);
            settings.set_options(pingora::tls::ssl::SslOptions::NO_TICKET);
            settings.set_num_tickets(0)?;
        }
        let alpn_config = shared.clone();
        settings.set_alpn_select_callback(move |ssl, offered| {
            let allow_h2 = ssl.servername(NameType::HOST_NAME).is_some_and(|sni| {
                alpn_config
                    .current()
                    .is_some_and(|snapshot| snapshot.allows_http2(sni))
            });
            let supported: &[u8] = if allow_h2 {
                b"\x02h2\x08http/1.1"
            } else {
                b"\x08http/1.1"
            };
            pingora::tls::ssl::select_next_proto(supported, offered)
                .ok_or(pingora::tls::ssl::AlpnError::NOACK)
        });
        settings.set_offload_threadpool_from_server_conf(&server.configuration);
        service.add_tls_with_settings(
            &listen.to_string(),
            startup.map(|s| s.socket_options(listen.is_ipv6())),
            settings,
        );
    }
    let h3_server = match (listeners.http3, listeners.tls, http3_relay_secret) {
        (Some(udp), Some(tls), Some(secret)) => Some(super::http3::start(
            udp,
            tls,
            shared.clone(),
            keys.clone(),
            offline_tls.clone(),
            secret,
            listeners
                .http3_ready
                .clone()
                .expect("HTTP/3 listener readiness missing"),
        )?),
        _ => None,
    };
    server.add_service(pingora::services::background::background_service(
        "http-cache-index-cleanup",
        index_cleanup,
    ));
    let proxy = server.add_service(service);
    proxy.add_dependency(&bootstrap);
    let control = server.add_service(pingora::services::background::background_service(
        "control", control,
    ));
    control.add_dependency(&proxy);
    let reloading = Arc::new(AtomicBool::new(false));
    server.run(RunArgs {
        shutdown_signal: Box::new(EdgeShutdownWatch {
            inner: performance.shutdown_watch(reloading.clone()),
            http3: h3_server.as_ref().map(super::http3::ServerGuard::drainer),
        }),
    });
    drop(h3_server);
    Ok(reloading.load(Ordering::Acquire))
}
