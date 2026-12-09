use anyhow::{ensure, Context, Result};
use base64::{engine::general_purpose::STANDARD, Engine};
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
use serde::Deserialize;
use sha2::{Digest, Sha256};
use std::{
    collections::{HashMap, HashSet},
    net::{IpAddr, SocketAddr},
    sync::{Arc, RwLock},
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

use crate::transport::ChannelKind;

pub const SERVER_NAME: &str = "ofc.openflare.internal";
pub const MAX_CERTIFICATE_BYTES: usize = 768;
const NOT_BEFORE_GRACE_SECS: u64 = 300;
const CERT_ROTATION_AGE: Duration = Duration::from_secs(300 * 24 * 60 * 60);
const QUIC_MAX_CONCURRENT_BIDI: u32 = 64;
const QUIC_STREAM_RWND: u32 = 512 << 10;
const QUIC_CONN_RWND: u32 = 16 << 20;
const QUIC_SEND_WINDOW: u64 = 16 << 20;

/// Ed25519 self-signed identity for a mesh node, shared by gRPC and QUIC mTLS.
pub struct NodeIdentity {
    node_id: String,
    certificate: CertificateDer<'static>,
    certificate_base64: String,
    certificate_sha256: String,
    signing_key: PKey<Private>,
    key: PrivateKeyDer<'static>,
    generated_at: Instant,
}

impl NodeIdentity {
    /// Generates an Ed25519 identity certificate with 5-minute NotBefore backdating.
    pub fn generate(node_id: &str) -> Result<Self> {
        ensure!(
            !node_id.is_empty() && node_id.len() <= 64,
            "invalid Edge mesh node ID"
        );
        let key = PKey::generate_ed25519()?;
        let mut name = X509NameBuilder::new()?;
        name.append_entry_by_text("CN", node_id)?;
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
        let now_unix = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs();
        let valid_from =
            Asn1Time::from_unix(i64::try_from(now_unix.saturating_sub(NOT_BEFORE_GRACE_SECS))?)?;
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
        let der = certificate.build().to_der()?;
        let certificate_base64 = STANDARD.encode(&der);
        let certificate_sha256 = hex::encode(Sha256::digest(certificate_base64.as_bytes()));
        Ok(Self {
            node_id: node_id.to_owned(),
            certificate: der.into(),
            certificate_base64,
            certificate_sha256,
            key: PrivateKeyDer::try_from(key.private_key_to_pkcs8()?)
                .map_err(anyhow::Error::msg)?,
            signing_key: key,
            generated_at: Instant::now(),
        })
    }

    pub fn node_id(&self) -> &str {
        &self.node_id
    }

    pub fn cert_der(&self) -> &[u8] {
        self.certificate.as_ref()
    }

    pub fn cert_base64(&self) -> &str {
        &self.certificate_base64
    }

    pub fn cert_sha256(&self) -> &str {
        &self.certificate_sha256
    }

    pub fn needs_rotation(&self) -> bool {
        self.generated_at.elapsed() >= CERT_ROTATION_AGE
    }

    pub fn sign(&self, message: &[u8]) -> Result<Vec<u8>> {
        Ok(Signer::new_without_digest(&self.signing_key)?.sign_oneshot_to_vec(message)?)
    }

    pub fn verify_cert_signature(
        certificate_der: &[u8],
        expected_node_id: &str,
        message: &[u8],
        signature: &[u8],
    ) -> Result<()> {
        ensure!(
            certificate_der.len() <= MAX_CERTIFICATE_BYTES,
            "oversized mesh route certificate"
        );
        let x509 = X509::from_der(certificate_der)?;
        let common_name = x509
            .subject_name()
            .entries_by_nid(openssl::nid::Nid::COMMONNAME)
            .next()
            .and_then(|entry| std::str::from_utf8(entry.data().as_slice()).ok())
            .map(str::to_owned);
        ensure!(
            common_name.as_deref() == Some(expected_node_id),
            "route certificate CN does not match origin"
        );
        let key = x509.public_key()?;
        let mut verifier = Verifier::new_without_digest(&key)?;
        ensure!(
            verifier.verify_oneshot(signature, message)?,
            "mesh route signature is invalid"
        );
        Ok(())
    }

    pub(crate) fn quic_transport_config() -> Result<Arc<quinn::TransportConfig>> {
        let mut config = quinn::TransportConfig::default();
        let idle = Duration::from_secs(15)
            .try_into()
            .context("invalid QUIC idle timeout")?;
        config
            .max_concurrent_bidi_streams(QUIC_MAX_CONCURRENT_BIDI.into())
            .max_concurrent_uni_streams(0u32.into())
            .stream_receive_window(QUIC_STREAM_RWND.into())
            .receive_window(QUIC_CONN_RWND.into())
            .send_window(QUIC_SEND_WINDOW)
            .keep_alive_interval(Some(Duration::from_secs(5)))
            .max_idle_timeout(Some(idle));
        Ok(Arc::new(config))
    }

    pub(crate) fn quic_server_config<'a>(
        &self,
        certificates: impl Iterator<Item = CertificateDer<'a>>,
    ) -> Result<quinn::ServerConfig> {
        let mut roots = RootCertStore::empty();
        for certificate in certificates {
            roots.add(certificate.into_owned())?;
        }
        #[allow(deprecated)]
        let provider = Arc::new(ring::default_provider());
        let verifier =
            WebPkiClientVerifier::builder_with_provider(Arc::new(roots), provider.clone())
                .build()
                .context("configure Edge QUIC client authentication")?;
        let mut tls = rustls::ServerConfig::builder_with_provider(provider)
            .with_safe_default_protocol_versions()?
            .with_client_cert_verifier(verifier)
            .with_single_cert(vec![self.certificate.clone()], self.key.clone_key())?;
        tls.alpn_protocols = ChannelKind::all()
            .iter()
            .map(|ch| ch.alpn().to_vec())
            .collect();
        tls.send_tls13_tickets = 0;
        let mut config =
            quinn::ServerConfig::with_crypto(Arc::new(QuicServerConfig::try_from(tls)?));
        config.transport_config(Self::quic_transport_config()?);
        Ok(config)
    }

    pub(crate) fn quic_client_config(
        &self,
        certificate_der: &[u8],
        channel: ChannelKind,
    ) -> Result<quinn::ClientConfig> {
        let mut roots = RootCertStore::empty();
        roots.add(CertificateDer::from(certificate_der.to_vec()))?;
        #[allow(deprecated)]
        let provider = Arc::new(ring::default_provider());
        let mut tls =
            rustls::ClientConfig::builder_with_provider(provider)
                .with_safe_default_protocol_versions()?
                .with_root_certificates(roots)
                .with_client_auth_cert(vec![self.certificate.clone()], self.key.clone_key())?;
        tls.alpn_protocols = vec![channel.alpn().to_vec()];
        tls.resumption = rustls::client::Resumption::disabled();
        let mut config = quinn::ClientConfig::new(Arc::new(QuicClientConfig::try_from(tls)?));
        config.transport_config(Self::quic_transport_config()?);
        Ok(config)
    }

    pub(crate) fn grpc_server_config<'a>(
        &self,
        certificates: impl Iterator<Item = CertificateDer<'a>>,
    ) -> Result<rustls::ServerConfig> {
        let mut roots = RootCertStore::empty();
        for certificate in certificates {
            roots.add(certificate.into_owned())?;
        }
        #[allow(deprecated)]
        let provider = Arc::new(ring::default_provider());
        let verifier =
            WebPkiClientVerifier::builder_with_provider(Arc::new(roots), provider.clone())
                .build()
                .context("configure Edge gRPC client authentication")?;
        let mut tls = rustls::ServerConfig::builder_with_provider(provider)
            .with_safe_default_protocol_versions()?
            .with_client_cert_verifier(verifier)
            .with_single_cert(vec![self.certificate.clone()], self.key.clone_key())?;
        tls.alpn_protocols = vec![b"h2".to_vec()];
        tls.send_tls13_tickets = 0;
        Ok(tls)
    }

    pub(crate) fn grpc_client_config(
        &self,
        certificate_der: &[u8],
    ) -> Result<rustls::ClientConfig> {
        let mut roots = RootCertStore::empty();
        roots.add(CertificateDer::from(certificate_der.to_vec()))?;
        #[allow(deprecated)]
        let provider = Arc::new(ring::default_provider());
        let mut tls =
            rustls::ClientConfig::builder_with_provider(provider)
                .with_safe_default_protocol_versions()?
                .with_root_certificates(roots)
                .with_client_auth_cert(vec![self.certificate.clone()], self.key.clone_key())?;
        tls.alpn_protocols = vec![b"h2".to_vec()];
        tls.resumption = rustls::client::Resumption::disabled();
        Ok(tls)
    }
}

/// JSON/wire representation of an authorized mesh peer from the control plane.
#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct PeerEntry {
    pub node_id: String,
    pub address: SocketAddr,
    pub certificate: String,
    /// Optional explicit gRPC address used by tests when TCP and UDP bind ephemeral ports separately.
    #[serde(default)]
    pub grpc_address: Option<SocketAddr>,
}

/// Validated peer metadata stored in [`PeerDirectory`].
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct PeerDescriptor {
    pub node_id: String,
    pub quic_addr: SocketAddr,
    pub grpc_addr: SocketAddr,
    pub certificate_der: Vec<u8>,
    pub cert_base64: String,
    /// Hex SHA-256 of the base64 certificate (matches Go `resourceDigest(node.OFCPeerCertificate)`).
    pub cert_sha256: String,
}

impl PeerDescriptor {
    pub fn from_entry(entry: PeerEntry) -> Result<Self> {
        ensure!(
            !entry.node_id.is_empty()
                && entry.node_id.len() <= 64
                && entry.address.port() != 0
                && !entry.address.ip().is_unspecified()
                && !entry.address.ip().is_multicast(),
            "invalid Edge mesh neighbor"
        );
        let grpc_addr = entry.grpc_address.unwrap_or(entry.address);
        ensure!(
            grpc_addr.port() != 0
                && !grpc_addr.ip().is_unspecified()
                && !grpc_addr.ip().is_multicast(),
            "invalid Edge mesh gRPC neighbor address"
        );
        ensure!(
            entry.certificate.len() <= MAX_CERTIFICATE_BYTES.div_ceil(3) * 4,
            "oversized Edge mesh certificate"
        );
        let der = STANDARD.decode(&entry.certificate)?;
        ensure!(
            der.len() <= MAX_CERTIFICATE_BYTES,
            "oversized Edge mesh certificate DER"
        );
        let cert_sha256 = hex::encode(Sha256::digest(entry.certificate.as_bytes()));
        Ok(Self {
            node_id: entry.node_id,
            quic_addr: entry.address,
            grpc_addr,
            certificate_der: der,
            cert_base64: entry.certificate,
            cert_sha256,
        })
    }
}

#[derive(Default)]
struct PeerDirectoryInner {
    by_id: HashMap<String, PeerDescriptor>,
    by_cert: HashMap<Vec<u8>, String>,
    allowed_ips: HashSet<IpAddr>,
    ordered: Arc<[PeerDescriptor]>,
    version: u64,
}

/// Thread-safe directory of authorized mTLS mesh peers.
#[derive(Default)]
pub struct PeerDirectory {
    inner: RwLock<PeerDirectoryInner>,
}

impl PeerDirectory {
    pub fn replace(&self, self_id: &str, entries: Vec<PeerEntry>) -> Result<Option<u64>> {
        let mut parsed = Vec::with_capacity(entries.len());
        let mut seen_ids = HashSet::with_capacity(entries.len());
        let mut seen_certs = HashSet::with_capacity(entries.len());
        for entry in entries {
            let desc = PeerDescriptor::from_entry(entry)?;
            ensure!(desc.node_id != self_id, "peer list cannot include self");
            ensure!(
                seen_ids.insert(desc.node_id.clone()),
                "duplicate Edge mesh peer id {}",
                desc.node_id
            );
            ensure!(
                seen_certs.insert(desc.certificate_der.clone()),
                "duplicate Edge mesh peer certificate for {}",
                desc.node_id
            );
            parsed.push(desc);
        }
        parsed.sort_unstable_by(|a, b| a.node_id.cmp(&b.node_id));

        let mut inner = self.inner.write().expect("mesh peer directory lock poisoned");
        if inner.ordered.as_ref() == parsed.as_slice() && inner.version > 0 {
            return Ok(None);
        }
        inner.by_id.clear();
        inner.by_cert.clear();
        inner.allowed_ips.clear();
        for peer in &parsed {
            inner.by_id.insert(peer.node_id.clone(), peer.clone());
            inner
                .by_cert
                .insert(peer.certificate_der.clone(), peer.node_id.clone());
            inner.allowed_ips.insert(peer.quic_addr.ip().to_canonical());
            inner.allowed_ips.insert(peer.grpc_addr.ip().to_canonical());
        }
        inner.ordered = Arc::from(parsed);
        inner.version = inner.version.wrapping_add(1);
        Ok(Some(inner.version))
    }

    pub fn clear(&self) -> u64 {
        let mut inner = self.inner.write().expect("mesh peer directory lock poisoned");
        inner.by_id.clear();
        inner.by_cert.clear();
        inner.allowed_ips.clear();
        inner.ordered = Arc::default();
        inner.version = inner.version.wrapping_add(1);
        inner.version
    }

    pub fn is_empty(&self) -> bool {
        self.inner
            .read()
            .expect("mesh peer directory lock poisoned")
            .ordered
            .is_empty()
    }

    pub fn is_allowed_ip(&self, ip: IpAddr) -> bool {
        self.inner
            .read()
            .expect("mesh peer directory lock poisoned")
            .allowed_ips
            .contains(&ip.to_canonical())
    }

    pub fn get(&self, node_id: &str) -> Option<PeerDescriptor> {
        self.inner
            .read()
            .expect("mesh peer directory lock poisoned")
            .by_id
            .get(node_id)
            .cloned()
    }

    pub fn peer_by_cert(&self, cert_der: &[u8]) -> Option<PeerDescriptor> {
        let inner = self.inner.read().expect("mesh peer directory lock poisoned");
        let id = inner.by_cert.get(cert_der)?;
        inner.by_id.get(id).cloned()
    }

    pub fn cert_sha256(&self, node_id: &str) -> Option<String> {
        self.inner
            .read()
            .expect("mesh peer directory lock poisoned")
            .by_id
            .get(node_id)
            .map(|peer| peer.cert_sha256.clone())
    }

    pub fn peers(&self) -> Vec<PeerDescriptor> {
        self.snapshot().to_vec()
    }

    /// Immutable snapshot for hot-path routing; no certificate buffers are cloned.
    pub(crate) fn snapshot(&self) -> Arc<[PeerDescriptor]> {
        self.inner
            .read()
            .expect("mesh peer directory lock poisoned")
            .ordered
            .clone()
    }

    pub fn certificates(&self) -> Vec<CertificateDer<'static>> {
        self.inner
            .read()
            .expect("mesh peer directory lock poisoned")
            .ordered
            .iter()
            .map(|peer| CertificateDer::from(peer.certificate_der.clone()))
            .collect()
    }
}
