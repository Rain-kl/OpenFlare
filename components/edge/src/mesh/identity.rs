use anyhow::{Context, Result};
use openssl::{
    asn1::Asn1Time,
    bn::{BigNum, MsbOption},
    hash::MessageDigest,
    pkey::{PKey, Private},
    sign::{Signer, Verifier},
    x509::{
        extension::{BasicConstraints, ExtendedKeyUsage, KeyUsage, SubjectAlternativeName},
        X509NameBuilder, X509,
    },
};
use quinn::crypto::rustls::{QuicClientConfig, QuicServerConfig};
use rustls::{
    crypto::ring,
    pki_types::{CertificateDer, PrivateKeyDer},
    server::WebPkiClientVerifier,
    RootCertStore,
};
use std::sync::Arc;

const ALPN: &[u8] = b"openflare-ofc/1";
const PROBE_ALPN: &[u8] = b"openflare-ofc-probe/1";
pub(super) const SERVER_NAME: &str = "ofc.openflare.internal";

pub(super) struct Identity {
    pub(super) certificate: CertificateDer<'static>,
    signing_key: PKey<Private>,
    key: PrivateKeyDer<'static>,
}

impl Identity {
    pub(super) fn new(node: &str) -> Result<Self> {
        let key = PKey::generate_ed25519()?;
        let mut name = X509NameBuilder::new()?;
        name.append_entry_by_text("CN", node)?;
        let name = name.build();
        let mut certificate = X509::builder()?;
        certificate.set_version(2)?;
        let mut serial = BigNum::new()?;
        serial.rand(128, MsbOption::MAYBE_ZERO, false)?;
        let serial = serial.to_asn1_integer()?;
        certificate.set_serial_number(&serial)?;
        certificate.set_subject_name(&name)?;
        certificate.set_issuer_name(&name)?;
        certificate.set_pubkey(&key)?;
        let valid_from = Asn1Time::days_from_now(0)?;
        let valid_until = Asn1Time::days_from_now(365)?;
        certificate.set_not_before(&valid_from)?;
        certificate.set_not_after(&valid_until)?;
        certificate.append_extension(BasicConstraints::new().critical().build()?)?;
        certificate.append_extension(KeyUsage::new().critical().digital_signature().build()?)?;
        certificate.append_extension(
            ExtendedKeyUsage::new()
                .server_auth()
                .client_auth()
                .build()?,
        )?;
        let san = SubjectAlternativeName::new()
            .dns(SERVER_NAME)
            .build(&certificate.x509v3_context(None, None))?;
        certificate.append_extension(san)?;
        certificate.sign(&key, MessageDigest::null())?;
        Ok(Self {
            certificate: certificate.build().to_der()?.into(),
            key: PrivateKeyDer::try_from(key.private_key_to_pkcs8()?)
                .map_err(anyhow::Error::msg)?,
            signing_key: key,
        })
    }

    pub(super) fn sign_route(&self, message: &[u8]) -> Result<Vec<u8>> {
        Ok(Signer::new_without_digest(&self.signing_key)?.sign_oneshot_to_vec(message)?)
    }

    pub(super) fn verify_route(
        certificate: &[u8],
        message: &[u8],
        signature: &[u8],
    ) -> Result<bool> {
        let key = X509::from_der(certificate)?.public_key()?;
        let mut verifier = Verifier::new_without_digest(&key)?;
        Ok(verifier.verify_oneshot(signature, message)?)
    }

    fn transport() -> Arc<quinn::TransportConfig> {
        let mut config = quinn::TransportConfig::default();
        config
            // A peer must still be able to open short streams while Tunnel uses all 32
            // of its forwarding slots. The three service limits allow 32 + 8 + 16.
            .max_concurrent_bidi_streams(64u32.into())
            .max_concurrent_uni_streams(0u32.into())
            .stream_receive_window((2u32 << 20).into())
            .receive_window((2u32 << 20).into())
            .send_window(2 << 20)
            .keep_alive_interval(Some(std::time::Duration::from_secs(5)));
        Arc::new(config)
    }

    pub(super) fn server(
        &self,
        certificates: impl Iterator<Item = CertificateDer<'static>>,
        probe: bool,
    ) -> Result<quinn::ServerConfig> {
        let mut roots = RootCertStore::empty();
        for certificate in certificates {
            roots.add(certificate)?;
        }
        let provider = Arc::new(ring::default_provider());
        let verifier =
            WebPkiClientVerifier::builder_with_provider(Arc::new(roots), provider.clone())
                .build()
                .context("configure Edge mesh client authentication")?;
        let mut tls = rustls::ServerConfig::builder_with_provider(provider)
            .with_safe_default_protocol_versions()?
            .with_client_cert_verifier(verifier)
            .with_single_cert(vec![self.certificate.clone()], self.key.clone_key())?;
        tls.alpn_protocols = vec![ALPN.to_vec()];
        if probe {
            tls.alpn_protocols.push(PROBE_ALPN.to_vec());
        }
        tls.send_tls13_tickets = 0;
        let mut config =
            quinn::ServerConfig::with_crypto(Arc::new(QuicServerConfig::try_from(tls)?));
        config.transport_config(Self::transport());
        Ok(config)
    }

    pub(super) fn client(
        &self,
        certificate: CertificateDer<'static>,
        probe: bool,
    ) -> Result<quinn::ClientConfig> {
        let mut roots = RootCertStore::empty();
        roots.add(certificate)?;
        let mut tls =
            rustls::ClientConfig::builder_with_provider(Arc::new(ring::default_provider()))
                .with_safe_default_protocol_versions()?
                .with_root_certificates(roots)
                .with_client_auth_cert(vec![self.certificate.clone()], self.key.clone_key())?;
        tls.alpn_protocols = vec![if probe { PROBE_ALPN } else { ALPN }.to_vec()];
        tls.resumption = rustls::client::Resumption::disabled();
        let mut config = quinn::ClientConfig::new(Arc::new(QuicClientConfig::try_from(tls)?));
        config.transport_config(Self::transport());
        Ok(config)
    }
}

pub(super) fn is_probe(connection: &quinn::Connection) -> Option<bool> {
    let handshake = connection
        .handshake_data()?
        .downcast::<quinn::crypto::rustls::HandshakeData>()
        .ok()?;
    match handshake.protocol.as_deref()? {
        ALPN => Some(false),
        PROBE_ALPN => Some(true),
        _ => None,
    }
}
