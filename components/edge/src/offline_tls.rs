use crate::config::{self, AppliedConfig, CertificateKeyRing, LoadedCertificate};
use anyhow::{ensure, Context, Result};
use openssl::{
    asn1::Asn1Time,
    rand::rand_bytes,
    symm::{decrypt_aead, encrypt_aead, Cipher},
};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    cmp::Ordering as CmpOrdering,
    collections::HashMap,
    fs::{self, OpenOptions},
    os::unix::fs::{DirBuilderExt, MetadataExt, OpenOptionsExt, PermissionsExt},
    path::{Path, PathBuf},
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc, RwLock,
    },
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};
use zeroize::{Zeroize, Zeroizing};

const FORMAT: u8 = 1;
const DEFAULT_LEASE_SECS: u64 = 3600;
const MAX_LEASE_SECS: u64 = 7 * 24 * 3600;
const MAX_BUNDLE_BYTES: u64 = 16 * 1024 * 1024;
const AAD: &[u8] = b"openflare-offline-tls-v1";

#[derive(Clone)]
pub(crate) struct OfflineTls(Arc<Inner>);

struct Inner {
    directory: PathBuf,
    key: Zeroizing<Vec<u8>>,
    controller: String,
    lease_secs: u64,
    grant: RwLock<Option<Grant>>,
    revoked: AtomicBool,
}

#[derive(Clone)]
pub(crate) struct Grant {
    sequence: i64,
    digest: String,
    authorized_at: u64,
    expires_at: u64,
    monotonic_until: Instant,
    refreshed_at: Instant,
}

#[derive(Serialize, Deserialize)]
struct Bundle {
    format: u8,
    node_id: String,
    controller: String,
    sequence: i64,
    digest: String,
    authorized_at: u64,
    expires_at: u64,
    keys: HashMap<u64, KeyMaterial>,
}

#[derive(Serialize, Deserialize)]
struct KeyMaterial {
    digest: String,
    private_key_pem: String,
}

impl Drop for Bundle {
    fn drop(&mut self) {
        for key in self.keys.values_mut() {
            key.private_key_pem.zeroize();
        }
    }
}

#[derive(Serialize, Deserialize)]
struct Envelope {
    format: u8,
    nonce: String,
    tag: String,
    ciphertext: String,
}

impl OfflineTls {
    pub(crate) fn open(
        state_dir: &Path,
        key_file: Option<&Path>,
        lease_secs: u64,
        controller_url: &str,
    ) -> Result<Option<Self>> {
        ensure!(
            (1..=MAX_LEASE_SECS).contains(&lease_secs),
            "offline TLS lease must be between 1 and 604800 seconds"
        );
        let Some(key_file) = key_file else {
            ensure!(
                lease_secs == DEFAULT_LEASE_SECS,
                "offline TLS lease requires --offline-tls-key-file"
            );
            return Ok(None);
        };
        let state_dir = state_dir.canonicalize()?;
        let key_path = key_file.canonicalize()?;
        ensure!(
            !key_path.starts_with(&state_dir),
            "offline TLS key must be provisioned outside the Edge state directory"
        );
        ensure!(
            !fs::symlink_metadata(key_file)?.file_type().is_symlink(),
            "offline TLS key path must not be a symlink"
        );
        let file = OpenOptions::new()
            .read(true)
            .custom_flags(libc::O_NOFOLLOW)
            .open(&key_path)?;
        let metadata = file.metadata()?;
        ensure!(metadata.is_file(), "offline TLS key must be a regular file");
        ensure!(
            metadata.permissions().mode() & 0o077 == 0,
            "offline TLS key must not be readable by group or others"
        );
        use std::io::Read;
        let mut key = Zeroizing::new(Vec::new());
        file.take(33).read_to_end(&mut key)?;
        ensure!(
            key.len() == 32,
            "offline TLS key must be exactly 32 raw bytes"
        );
        let controller = hex::encode(Sha256::digest(
            controller_url.trim_end_matches('/').as_bytes(),
        ));
        Ok(Some(Self(Arc::new(Inner {
            directory: state_dir.join("offline-tls"),
            key,
            controller,
            lease_secs,
            grant: RwLock::new(None),
            revoked: AtomicBool::new(false),
        }))))
    }

    fn ensure_private_dir(&self, create: bool) -> Result<()> {
        if create {
            match fs::DirBuilder::new().mode(0o700).create(&self.0.directory) {
                Ok(()) => (),
                Err(error) if error.kind() == std::io::ErrorKind::AlreadyExists => (),
                Err(error) => return Err(error.into()),
            }
        }
        let metadata = fs::symlink_metadata(&self.0.directory)?;
        ensure!(
            metadata.is_dir()
                && !metadata.file_type().is_symlink()
                && metadata.uid() == unsafe { libc::geteuid() },
            "offline TLS directory must be a real directory owned by Edge"
        );
        fs::set_permissions(&self.0.directory, fs::Permissions::from_mode(0o700))?;
        Ok(())
    }

    fn read_bundle_file(path: &Path) -> Result<Vec<u8>> {
        use std::io::Read;

        let file = OpenOptions::new()
            .read(true)
            .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
            .open(path)?;
        let metadata = file.metadata()?;
        ensure!(
            metadata.is_file()
                && metadata.uid() == unsafe { libc::geteuid() }
                && metadata.permissions().mode() & 0o077 == 0,
            "offline TLS bundle must be a private regular file owned by Edge"
        );
        let max_size = MAX_BUNDLE_BYTES * 3;
        ensure!(
            metadata.len() <= max_size,
            "offline TLS ciphertext too large"
        );
        let mut data = Vec::new();
        file.take(max_size + 1).read_to_end(&mut data)?;
        ensure!(
            data.len() as u64 <= max_size,
            "offline TLS ciphertext too large"
        );
        Ok(data)
    }

    fn bundle_path(&self, config: &AppliedConfig) -> PathBuf {
        self.0.directory.join(format!(
            "{}-{}.json",
            config.release_sequence, config.payload_checksum
        ))
    }

    fn grant(
        &self,
        sequence: i64,
        digest: &str,
        authorized_at: u64,
        expires_at: u64,
    ) -> Result<Grant> {
        let now = now_secs()?;
        ensure!(
            now >= authorized_at,
            "offline TLS clock precedes authorization"
        );
        let until = expires_at.min(authorized_at.saturating_add(self.0.lease_secs));
        ensure!(until > now, "offline TLS authorization expired");
        Ok(Grant {
            sequence,
            digest: digest.to_owned(),
            authorized_at,
            expires_at: until,
            monotonic_until: Instant::now() + Duration::from_secs(until - now),
            refreshed_at: Instant::now(),
        })
    }

    /// Authorize only the current authenticated Controller snapshot and the
    /// memory-resident keys. Used when disk pressure prevents sealing the
    /// offline copy; an online configuration must not depend on writable disk.
    pub(crate) fn authorize_online(
        &self,
        config: &AppliedConfig,
        keys: &CertificateKeyRing,
    ) -> Result<Grant> {
        ensure!(
            !self.0.revoked.load(Ordering::Acquire),
            "offline TLS authorization was revoked"
        );
        let generation = keys.generation()?;
        let now = now_secs()?;
        for (cert_id, digest) in config.certificate_digests() {
            let cert = config
                .certificate_by_id(cert_id)
                .context("offline TLS certificate missing")?;
            if certificate_valid(cert, now) {
                keys.get(cert_id, &digest)
                    .context("online TLS certificate key is not hydrated")?;
            }
        }
        ensure!(
            keys.generation()? == generation && !self.0.revoked.load(Ordering::Acquire),
            "online TLS key generation changed"
        );
        self.grant(
            config.release_sequence,
            &config.payload_checksum,
            now,
            now.saturating_add(self.0.lease_secs),
        )
    }

    /// The caller must have obtained a successful authenticated controller response.
    /// Stage a generation before committing its corresponding public snapshot.
    pub(crate) fn stage(
        &self,
        config: &AppliedConfig,
        node_id: &str,
        keys: &CertificateKeyRing,
    ) -> Result<Grant> {
        ensure!(
            config.payload_checksum.len() == 64
                && config
                    .payload_checksum
                    .bytes()
                    .all(|byte| byte.is_ascii_hexdigit()),
            "offline TLS snapshot digest is invalid"
        );
        ensure!(
            !node_id.is_empty(),
            "offline TLS requires an enrolled node identity"
        );
        let generation = keys.generation()?;
        let now = now_secs()?;
        let mut material = HashMap::new();
        for (cert_id, digest) in config.certificate_digests() {
            let cert = config
                .certificate_by_id(cert_id)
                .context("missing snapshot certificate")?;
            if !certificate_valid(cert, now) {
                // An expired or not-yet-valid certificate must not disable
                // offline TLS renewal for unrelated, still-valid sites.
                continue;
            }
            let key = keys
                .get(cert_id, &digest)
                .context("offline TLS certificate key is not hydrated")?;
            material.insert(
                cert_id,
                KeyMaterial {
                    digest,
                    private_key_pem: String::from_utf8(key.openssl.private_key_to_pem_pkcs8()?)?,
                },
            );
        }
        let deadline = now.saturating_add(self.0.lease_secs);
        let bundle = Bundle {
            format: FORMAT,
            node_id: node_id.to_owned(),
            controller: self.0.controller.clone(),
            sequence: config.release_sequence,
            digest: config.payload_checksum.clone(),
            authorized_at: now,
            expires_at: deadline,
            keys: material,
        };
        let plaintext = Zeroizing::new(serde_json::to_vec(&bundle)?);
        ensure!(
            plaintext.len() as u64 <= MAX_BUNDLE_BYTES,
            "offline TLS bundle exceeds size limit"
        );
        let mut nonce = [0u8; 12];
        rand_bytes(&mut nonce)?;
        let mut tag = [0u8; 16];
        let ciphertext = encrypt_aead(
            Cipher::aes_256_gcm(),
            &self.0.key,
            Some(&nonce),
            AAD,
            &plaintext,
            &mut tag,
        )?;
        let envelope = Envelope {
            format: FORMAT,
            nonce: hex::encode(nonce),
            tag: hex::encode(tag),
            ciphertext: hex::encode(ciphertext),
        };
        ensure!(
            keys.generation()? == generation && !self.0.revoked.load(Ordering::Acquire),
            "offline TLS authorization was revoked during staging"
        );
        self.ensure_private_dir(true)?;
        config::persist_private_json(&self.bundle_path(config), &envelope)?;
        ensure!(
            keys.generation()? == generation && !self.0.revoked.load(Ordering::Acquire),
            "offline TLS authorization was revoked during persistence"
        );
        self.grant(
            config.release_sequence,
            &config.payload_checksum,
            now,
            deadline,
        )
    }

    pub(crate) fn activate(&self, grant: Grant) -> Result<()> {
        ensure!(
            !self.0.revoked.load(Ordering::Acquire),
            "offline TLS authorization revoked"
        );
        let mut active = self
            .0
            .grant
            .write()
            .map_err(|_| anyhow::anyhow!("offline TLS grant lock poisoned"))?;
        if self.0.directory.join("revoked.json").exists() {
            // Only a new authenticated key generation may re-authorize this node.
            fs::remove_file(self.0.directory.join("revoked.json"))?;
            fs::File::open(&self.0.directory)?.sync_all()?;
        }
        *active = Some(grant);
        Ok(())
    }

    pub(crate) fn due(&self, config: &AppliedConfig) -> bool {
        let Ok(current) = self.0.grant.read() else {
            return true;
        };
        let Some(grant) = current.as_ref() else {
            return true;
        };
        let matching =
            grant.sequence == config.release_sequence && grant.digest == config.payload_checksum;
        !matching
            || grant.refreshed_at.elapsed()
                >= Duration::from_secs((self.0.lease_secs / 4).clamp(1, 60))
    }

    pub(crate) fn allowed(&self, config: &AppliedConfig, cert: &LoadedCertificate) -> bool {
        if self.0.revoked.load(Ordering::Acquire) {
            return false;
        }
        let Ok(now) = now_secs() else { return false };
        let Ok(grant) = self.0.grant.read() else {
            return false;
        };
        let Some(grant) = grant.as_ref() else {
            return false;
        };
        grant.sequence == config.release_sequence
            && grant.digest == config.payload_checksum
            && now >= grant.authorized_at
            && now < grant.expires_at
            && Instant::now() < grant.monotonic_until
            && certificate_valid(cert, now)
    }

    pub(crate) fn restore(
        &self,
        config: &AppliedConfig,
        node_id: &str,
        keys: &CertificateKeyRing,
    ) -> Result<()> {
        self.ensure_private_dir(false)?;
        ensure!(
            !self.0.directory.join("revoked.json").exists(),
            "offline TLS was revoked"
        );
        let data = Self::read_bundle_file(&self.bundle_path(config))?;
        let envelope: Envelope = serde_json::from_slice(&data)?;
        ensure!(
            envelope.format == FORMAT,
            "unsupported offline TLS ciphertext"
        );
        let nonce = hex::decode(envelope.nonce)?;
        let tag = hex::decode(envelope.tag)?;
        ensure!(
            nonce.len() == 12 && tag.len() == 16,
            "invalid offline TLS envelope"
        );
        let ciphertext = hex::decode(envelope.ciphertext)?;
        let plaintext = Zeroizing::new(decrypt_aead(
            Cipher::aes_256_gcm(),
            &self.0.key,
            Some(&nonce),
            AAD,
            &ciphertext,
            &tag,
        )?);
        ensure!(
            plaintext.len() as u64 <= MAX_BUNDLE_BYTES,
            "offline TLS plaintext too large"
        );
        let mut bundle: Bundle = serde_json::from_slice(&plaintext)?;
        ensure!(
            bundle.format == FORMAT
                && bundle.node_id == node_id
                && bundle.controller == self.0.controller
                && bundle.sequence == config.release_sequence
                && bundle.digest == config.payload_checksum,
            "offline TLS bundle does not match enrolled node or snapshot"
        );
        let grant = self.grant(
            bundle.sequence,
            &bundle.digest,
            bundle.authorized_at,
            bundle.expires_at,
        )?;
        let digests: HashMap<_, _> = config.certificate_digests().into_iter().collect();
        for (cert_id, item) in &bundle.keys {
            ensure!(
                digests.get(cert_id) == Some(&item.digest),
                "offline TLS certificate digest mismatch"
            );
        }
        let generation = keys.generation()?;
        let now = now_secs()?;
        for (cert_id, digest) in &digests {
            let cert = config
                .certificate_by_id(*cert_id)
                .context("offline TLS certificate missing")?;
            if !certificate_valid(cert, now) {
                continue;
            }
            // Some certificates may not have been valid when the authenticated
            // bundle was issued. Their absent keys cannot block valid sites.
            let Some(mut item) = bundle.keys.remove(cert_id) else {
                continue;
            };
            ensure!(
                item.digest == *digest,
                "offline TLS certificate digest mismatch"
            );
            let pem = Zeroizing::new(std::mem::take(&mut item.private_key_pem));
            keys.install(generation, *cert_id, cert, pem)?;
        }
        self.activate(grant)?;
        Ok(())
    }

    pub(crate) fn revoke(&self) {
        self.0.revoked.store(true, Ordering::Release);
        if let Ok(mut active) = self.0.grant.write() {
            *active = None;
        }
        if let Err(error) = self.ensure_private_dir(true) {
            tracing::error!(%error, "offline TLS directory cannot be verified during revocation");
            return;
        }
        if let Err(error) = config::persist_private_json(
            &self.0.directory.join("revoked.json"),
            &serde_json::json!({"revoked": true}),
        ) {
            tracing::error!(%error, "could not durably revoke offline TLS authorization");
        }
        // Keep no encrypted credentials on a quarantined node when writable.
        if let Ok(entries) = fs::read_dir(&self.0.directory) {
            for entry in entries.flatten() {
                if entry.path().extension().is_some_and(|ext| ext == "json")
                    && entry.file_name() != "revoked.json"
                    && entry.file_type().is_ok_and(|kind| kind.is_file())
                {
                    if let Err(error) = fs::remove_file(entry.path()) {
                        tracing::warn!(%error, "could not remove revoked offline TLS state");
                    }
                }
            }
        }
        if let Err(error) = fs::File::open(&self.0.directory).and_then(|dir| dir.sync_all()) {
            tracing::warn!(%error, "could not sync revoked offline TLS state");
        }
    }

    fn persisted_previous_bundle(&self) -> Result<Option<PathBuf>> {
        #[derive(Deserialize)]
        struct Revision {
            release_sequence: i64,
            payload_checksum: String,
        }

        let state_dir = self
            .0
            .directory
            .parent()
            .context("offline TLS storage has no state directory")?;
        let path = state_dir.join("snapshot.previous.json");
        let data = match Self::read_bundle_file(&path) {
            Ok(data) => data,
            Err(error)
                if error
                    .downcast_ref::<std::io::Error>()
                    .is_some_and(|err| err.kind() == std::io::ErrorKind::NotFound) =>
            {
                return Ok(None)
            }
            Err(error) => return Err(error),
        };
        let revision: Revision = serde_json::from_slice(&data)?;
        ensure!(
            revision.payload_checksum.len() == 64
                && revision
                    .payload_checksum
                    .bytes()
                    .all(|b| b.is_ascii_hexdigit()),
            "previous TLS snapshot checksum is invalid"
        );
        Ok(Some(self.0.directory.join(format!(
            "{}-{}.json",
            revision.release_sequence, revision.payload_checksum
        ))))
    }

    pub(crate) fn prune(&self, active: &AppliedConfig, previous: Option<&AppliedConfig>) {
        if let Err(error) = self.ensure_private_dir(false) {
            tracing::warn!(%error, "could not verify offline TLS storage before pruning");
            return;
        }
        let disk_previous = match self.persisted_previous_bundle() {
            Ok(previous) => previous,
            Err(error) => {
                // A missing, unreadable or damaged rollback snapshot must
                // never cause deletion of potentially required TLS keys.
                tracing::warn!(%error, "could not verify rollback snapshot before TLS pruning");
                return;
            }
        };
        let keep = [
            Some(self.bundle_path(active)),
            previous.map(|config| self.bundle_path(config)),
            disk_previous,
        ];
        if let Ok(entries) = fs::read_dir(&self.0.directory) {
            for entry in entries.flatten() {
                let path = entry.path();
                if path.extension().is_some_and(|ext| ext == "json")
                    && entry.file_name() != "revoked.json"
                    && !keep.iter().flatten().any(|keep| keep == &path)
                    && entry.file_type().is_ok_and(|kind| kind.is_file())
                {
                    if let Err(error) = fs::remove_file(path) {
                        tracing::warn!(%error, "could not prune retired offline TLS generation");
                    }
                }
            }
        }
    }
}

fn now_secs() -> Result<u64> {
    Ok(SystemTime::now().duration_since(UNIX_EPOCH)?.as_secs())
}

fn certificate_valid(certificate: &LoadedCertificate, now: u64) -> bool {
    let Ok(now) = i64::try_from(now) else {
        return false;
    };
    let Ok(now) = Asn1Time::from_unix(now) else {
        return false;
    };
    certificate
        .cert
        .not_before()
        .compare(&now)
        .is_ok_and(|order| order != CmpOrdering::Greater)
        && certificate
            .cert
            .not_after()
            .compare(&now)
            .is_ok_and(|order| order == CmpOrdering::Greater)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::{os::unix::fs::PermissionsExt, thread};

    fn fixture() -> (tempfile::TempDir, PathBuf) {
        let root = tempfile::tempdir().unwrap();
        let key = root.path().join("operator.key");
        fs::write(&key, [9u8; 32]).unwrap();
        fs::set_permissions(&key, fs::Permissions::from_mode(0o600)).unwrap();
        (root, key)
    }

    #[test]
    fn offline_tls_is_opt_in_and_requires_independent_key() {
        let (root, key) = fixture();
        let state = root.path().join("state");
        fs::create_dir(&state).unwrap();
        assert!(
            OfflineTls::open(&state, None, DEFAULT_LEASE_SECS, "https://panel.test")
                .unwrap()
                .is_none()
        );
        assert!(OfflineTls::open(&state, None, 2, "https://panel.test").is_err());
        assert!(OfflineTls::open(&state, Some(&key), 0, "https://panel.test").is_err());
        assert!(
            OfflineTls::open(&state, Some(&key), MAX_LEASE_SECS + 1, "https://panel.test").is_err()
        );
        assert!(
            OfflineTls::open(&state, Some(&key), DEFAULT_LEASE_SECS, "https://panel.test")
                .unwrap()
                .is_some()
        );
        fs::set_permissions(&key, fs::Permissions::from_mode(0o644)).unwrap();
        assert!(
            OfflineTls::open(&state, Some(&key), DEFAULT_LEASE_SECS, "https://panel.test").is_err()
        );
        fs::set_permissions(&key, fs::Permissions::from_mode(0o600)).unwrap();
        let inside = state.join("key");
        fs::write(&inside, [1u8; 32]).unwrap();
        fs::set_permissions(&inside, fs::Permissions::from_mode(0o600)).unwrap();
        assert!(OfflineTls::open(
            &state,
            Some(&inside),
            DEFAULT_LEASE_SECS,
            "https://panel.test"
        )
        .is_err());
    }

    #[test]
    fn rejects_oversized_bundle_before_reading_it_into_memory() {
        let root = tempfile::tempdir().unwrap();
        let oversized = root.path().join("oversized.json");
        let file = OpenOptions::new()
            .write(true)
            .create_new(true)
            .open(&oversized)
            .unwrap();
        file.set_permissions(fs::Permissions::from_mode(0o600)).unwrap();
        file.set_len(MAX_BUNDLE_BYTES * 3 + 1).unwrap();
        assert!(OfflineTls::read_bundle_file(&oversized).is_err());
    }

    #[test]
    fn rejects_symlinked_offline_bundle_at_open() {
        let root = tempfile::tempdir().unwrap();
        let regular = root.path().join("bundle.json");
        fs::write(&regular, b"private fixture").unwrap();
        fs::set_permissions(&regular, fs::Permissions::from_mode(0o600)).unwrap();
        assert_eq!(OfflineTls::read_bundle_file(&regular).unwrap(), b"private fixture");
        let link = root.path().join("bundle-link.json");
        std::os::unix::fs::symlink(&regular, &link).unwrap();
        assert!(OfflineTls::read_bundle_file(&link).is_err());
    }

    #[test]
    fn rejects_fifo_bundle_without_waiting_for_a_writer() {
        use std::os::unix::ffi::OsStrExt;

        let root = tempfile::tempdir().unwrap();
        let path = root.path().join("bundle-fifo.json");
        let name = std::ffi::CString::new(path.as_os_str().as_bytes()).unwrap();
        assert_eq!(unsafe { libc::mkfifo(name.as_ptr(), 0o600) }, 0);
        assert!(OfflineTls::read_bundle_file(&path).is_err());
    }

    #[test]
    fn rejects_symlinked_offline_storage_directory() {
        let (root, key) = fixture();
        let state = root.path().join("state");
        fs::create_dir(&state).unwrap();
        let store = OfflineTls::open(&state, Some(&key), 3600, "https://panel.test")
            .unwrap()
            .unwrap();
        std::os::unix::fs::symlink(root.path(), state.join("offline-tls")).unwrap();
        assert!(store.ensure_private_dir(true).is_err());
    }

    #[test]
    fn retained_tls_bundle_follows_persisted_previous_snapshot() {
        let (root, key) = fixture();
        let state = root.path().join("state");
        fs::create_dir(&state).unwrap();
        let store = OfflineTls::open(&state, Some(&key), 3600, "https://panel.test")
            .unwrap()
            .unwrap();
        let digest = "a".repeat(64);
        let backup = state.join("snapshot.previous.json");
        fs::write(
            &backup,
            serde_json::to_vec(&serde_json::json!({
                "release_sequence": 7, "payload_checksum": digest
            }))
            .unwrap(),
        )
        .unwrap();
        fs::set_permissions(&backup, fs::Permissions::from_mode(0o600)).unwrap();
        assert_eq!(
            store.persisted_previous_bundle().unwrap(),
            Some(
                state
                    .join("offline-tls")
                    .join(format!("7-{}.json", "a".repeat(64)))
            )
        );
        fs::write(&backup, "invalid JSON").unwrap();
        assert!(store.persisted_previous_bundle().is_err());
    }

    #[test]
    fn certificate_validity_bounds_offline_authorization() {
        use openssl::{
            asn1::Asn1Time,
            hash::MessageDigest,
            pkey::PKey,
            rsa::Rsa,
            x509::{X509NameBuilder, X509},
        };
        let key = PKey::from_rsa(Rsa::generate(2048).unwrap()).unwrap();
        let mut name = X509NameBuilder::new().unwrap();
        name.append_entry_by_text("CN", "edge.test").unwrap();
        let name = name.build();
        let now = now_secs().unwrap();
        for (start, end, expected) in [
            (now - 3600, now - 1, false),
            (now - 60, now + 60, true),
            (now + 60, now + 3600, false),
        ] {
            let mut cert = X509::builder().unwrap();
            cert.set_version(2).unwrap();
            cert.set_subject_name(&name).unwrap();
            cert.set_issuer_name(&name).unwrap();
            cert.set_pubkey(&key).unwrap();
            cert.set_not_before(&Asn1Time::from_unix(start as i64).unwrap())
                .unwrap();
            cert.set_not_after(&Asn1Time::from_unix(end as i64).unwrap())
                .unwrap();
            cert.sign(&key, MessageDigest::sha256()).unwrap();
            let certificate = LoadedCertificate {
                cert: cert.build(),
                chain: Vec::new(),
                cert_sha256: "fixture".into(),
            };
            assert_eq!(certificate_valid(&certificate, now), expected);
        }
    }

    #[test]
    fn shorter_local_policy_caps_persisted_authorization() {
        let (root, key) = fixture();
        let state = root.path().join("state");
        fs::create_dir(&state).unwrap();
        let short = OfflineTls::open(&state, Some(&key), 2, "https://panel.test")
            .unwrap()
            .unwrap();
        let long = OfflineTls::open(&state, Some(&key), 100, "https://panel.test")
            .unwrap()
            .unwrap();
        let now = now_secs().unwrap();
        assert_eq!(
            short.grant(1, "sha", now, now + 100).unwrap().expires_at,
            now + 2
        );
        assert_eq!(
            long.grant(1, "sha", now, now + 2).unwrap().expires_at,
            now + 2
        );
        assert!(short.grant(1, "sha", now + 4, now + 10).is_err());
        assert!(short.grant(1, "sha", now - 100, now - 1).is_err());
        let expiry = short.grant(1, "sha", now, now + 1).unwrap();
        thread::sleep(Duration::from_millis(1100));
        assert!(Instant::now() >= expiry.monotonic_until);
    }
}
