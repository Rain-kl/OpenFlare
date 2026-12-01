use super::{serve_connection, Managed, CONNECTION_TIMEOUT, MAX_CONNECTIONS};
use anyhow::{Context, Result};
use openflare_compute_call::Verifier;
use rustls::{
    pki_types::{pem::PemObject, CertificateDer, PrivateKeyDer},
    ServerConfig,
};
use std::{net::SocketAddr, path::PathBuf, sync::Arc, time::Duration};
use tokio::{net::TcpListener, sync::Semaphore};
use tokio_rustls::TlsAcceptor;

const HANDSHAKE_TIMEOUT: Duration = Duration::from_secs(3);

#[derive(clap::Args)]
pub(crate) struct DirectOptions {
    /// Listen address for authorized direct Edge HTTP(S) requests.
    #[arg(long, requires = "token_file")]
    pub(crate) direct_listen: Option<SocketAddr>,
    /// Public HTTP(S) base URL advertised to the controller for direct Edge reachability checks.
    #[arg(long, requires = "direct_listen")]
    pub(crate) direct_url: Option<String>,
    /// PEM certificate chain for HTTPS on --direct-listen. Omit both --tls-cert and --tls-key to serve plain HTTP.
    #[arg(long, requires_all = ["direct_listen", "tls_key"])]
    pub(crate) tls_cert: Option<PathBuf>,
    /// PEM private key matching --tls-cert.
    #[arg(long, requires_all = ["direct_listen", "tls_cert"])]
    pub(crate) tls_key: Option<PathBuf>,
}

pub(crate) struct Listener {
    listener: TcpListener,
    addr: SocketAddr,
    tls: Option<TlsAcceptor>,
}

impl Listener {
    pub(crate) async fn bind(options: &DirectOptions) -> Result<Option<Self>> {
        let Some(address) = options.direct_listen else {
            return Ok(None);
        };
        let tls = match (&options.tls_cert, &options.tls_key) {
            (Some(cert_path), Some(key_path)) => {
                let certificates = CertificateDer::pem_file_iter(cert_path)?
                    .collect::<Result<Vec<_>, _>>()
                    .context("read Compute HTTPS certificate chain")?;
                let key = PrivateKeyDer::from_pem_file(key_path)
                    .context("read Compute HTTPS private key")?;
                let mut config = ServerConfig::builder()
                    .with_no_client_auth()
                    .with_single_cert(certificates, key)
                    .context("configure Compute HTTPS certificate")?;
                config.alpn_protocols = vec![b"http/1.1".to_vec()];
                Some(TlsAcceptor::from(Arc::new(config)))
            }
            (None, None) => None,
            _ => unreachable!("clap enforces --tls-cert and --tls-key pairing"),
        };
        let listener = TcpListener::bind(address)
            .await
            .context("bind Compute direct HTTP(S) listener")?;
        let addr = listener
            .local_addr()
            .context("inspect Compute direct listener address")?;
        tracing::info!(%addr, tls = tls.is_some(), "Compute direct listener ready");
        Ok(Some(Self {
            listener,
            addr,
            tls,
        }))
    }

    pub(crate) fn local_addr(&self) -> SocketAddr {
        self.addr
    }

    pub(crate) fn is_tls(&self) -> bool {
        self.tls.is_some()
    }

    pub(crate) async fn run(self, state: Arc<Managed>, verifier: Verifier) -> Result<()> {
        let connections = Arc::new(Semaphore::new(MAX_CONNECTIONS));
        let verifier = Arc::new(verifier);
        loop {
            let (client, _) = self
                .listener
                .accept()
                .await
                .context("accept Compute direct connection")?;
            let Ok(permit) = connections.clone().try_acquire_owned() else {
                continue;
            };
            let (tls, state, verifier) = (self.tls.clone(), state.clone(), verifier.clone());
            tokio::spawn(async move {
                let _permit = permit;
                match tls {
                    Some(tls) => {
                        let Ok(Ok(stream)) =
                            tokio::time::timeout(HANDSHAKE_TIMEOUT, tls.accept(client)).await
                        else {
                            return;
                        };
                        serve_connection(stream, CONNECTION_TIMEOUT, move |request| {
                            let (state, verifier) = (state.clone(), verifier.clone());
                            async move { state.dispatch(request, Some(&verifier)).await }
                        })
                        .await;
                    }
                    None => {
                        serve_connection(client, CONNECTION_TIMEOUT, move |request| {
                            let (state, verifier) = (state.clone(), verifier.clone());
                            async move { state.dispatch(request, Some(&verifier)).await }
                        })
                        .await;
                    }
                }
            });
        }
    }
}
