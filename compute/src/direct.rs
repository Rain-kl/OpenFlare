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
    /// HTTPS address for authorized Edge requests.
    #[arg(long, requires_all = ["tls_cert", "tls_key", "token_file"])]
    direct_listen: Option<SocketAddr>,
    /// PEM certificate chain for the configured HTTPS endpoint.
    #[arg(long, requires = "direct_listen")]
    tls_cert: Option<PathBuf>,
    /// PEM private key matching the certificate chain.
    #[arg(long, requires = "direct_listen")]
    tls_key: Option<PathBuf>,
}

pub(crate) struct Listener {
    listener: TcpListener,
    tls: TlsAcceptor,
}

impl Listener {
    pub(crate) async fn bind(options: DirectOptions) -> Result<Option<Self>> {
        let Some(address) = options.direct_listen else {
            return Ok(None);
        };
        let certificates = CertificateDer::pem_file_iter(
            options.tls_cert.context("TLS certificate is required")?,
        )?
        .collect::<Result<Vec<_>, _>>()
        .context("read Compute HTTPS certificate chain")?;
        let key = PrivateKeyDer::from_pem_file(options.tls_key.context("TLS key is required")?)
            .context("read Compute HTTPS private key")?;
        let mut config = ServerConfig::builder()
            .with_no_client_auth()
            .with_single_cert(certificates, key)
            .context("configure Compute HTTPS certificate")?;
        config.alpn_protocols = vec![b"http/1.1".to_vec()];
        let listener = TcpListener::bind(address)
            .await
            .context("bind Compute HTTPS listener")?;
        tracing::info!(%address, "Compute HTTPS listener ready");
        Ok(Some(Self {
            listener,
            tls: TlsAcceptor::from(Arc::new(config)),
        }))
    }

    pub(crate) async fn run(self, state: Arc<Managed>, verifier: Verifier) -> Result<()> {
        let connections = Arc::new(Semaphore::new(MAX_CONNECTIONS));
        let verifier = Arc::new(verifier);
        loop {
            let (client, _) = self
                .listener
                .accept()
                .await
                .context("accept Compute HTTPS connection")?;
            let Ok(permit) = connections.clone().try_acquire_owned() else {
                continue;
            };
            let (tls, state, verifier) = (self.tls.clone(), state.clone(), verifier.clone());
            tokio::spawn(async move {
                let _permit = permit;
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
            });
        }
    }
}
