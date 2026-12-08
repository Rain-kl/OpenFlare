use super::*;
use openssl::{
    asn1::Asn1Time,
    hash::MessageDigest,
    pkey::PKey,
    rsa::Rsa,
    x509::{extension::SubjectAlternativeName, X509NameBuilder, X509},
};
use sha2::Digest;

#[tokio::test]
async fn upgrade_stops_quic_admission_without_waiting_for_drain() -> Result<()> {
    let (stop_tx, stop_rx) = oneshot::channel();
    let (admission_tx, admission_rx) = watch::channel(false);
    let (done_tx, done_rx) = watch::channel(false);
    let control = DrainControl {
        stop: Arc::new(Mutex::new(Some(stop_tx))),
        admission_stopped: admission_rx,
        done: done_rx,
        fast: Arc::new(std::sync::atomic::AtomicBool::new(false)),
    };
    let mut upgrade = tokio::spawn(control.clone().stop_admission());
    tokio::time::timeout(Duration::from_secs(1), stop_rx).await??;
    // Signal delivery cannot be mistaken for acceptance-loop shutdown.
    assert!(
        tokio::time::timeout(Duration::from_millis(30), &mut upgrade)
            .await
            .is_err()
    );
    admission_tx.send(true)?;
    upgrade.await??;
    assert!(!*control.done.borrow());
    control.begin_drain(); // repeat signalling is harmless
    let mut draining = Box::pin(control.drain());
    // Poll in this task instead of assuming Tokio schedules a spawned task
    // before a short timeout (which could conceal a regression to immediate
    // drain completion).
    assert!(futures_util::poll!(draining.as_mut()).is_pending());
    done_tx.send(true)?;
    tokio::time::timeout(Duration::from_secs(1), draining).await?;
    Ok(())
}

#[tokio::test]
async fn upgrade_rejects_quic_admission_without_acknowledgement() -> Result<()> {
    let (stop_tx, stop_rx) = oneshot::channel();
    let (admission_tx, admission_rx) = watch::channel(false);
    let (_, done_rx) = watch::channel(false);
    let control = DrainControl {
        stop: Arc::new(Mutex::new(Some(stop_tx))),
        admission_stopped: admission_rx,
        done: done_rx,
        fast: Arc::new(std::sync::atomic::AtomicBool::new(false)),
    };
    drop(admission_tx);
    assert!(control.stop_admission().await.is_err());
    tokio::time::timeout(Duration::from_secs(1), stop_rx).await??;
    Ok(())
}

#[test]
fn relay_capability_rotates_on_fresh_boot_and_survives_upgrade() -> Result<()> {
    let state = tempfile::tempdir()?;
    let initial = relay_secret(state.path(), false)?;
    assert_eq!(initial.len(), 64);
    assert_eq!(relay_secret(state.path(), true)?, initial);
    let fresh = relay_secret(state.path(), false)?;
    assert_ne!(fresh, initial);
    assert_eq!(relay_secret(state.path(), true)?, fresh);
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let file = std::fs::metadata(state.path().join("http3-relay-capability.json"))?;
        assert_eq!(file.permissions().mode() & 0o077, 0);
    }
    Ok(())
}

#[test]
fn upgrade_rejects_untrusted_relay_capability_files() -> Result<()> {
    let state = tempfile::tempdir()?;
    let file = state.path().join("http3-relay-capability.json");
    relay_secret(state.path(), false)?;
    std::fs::write(&file, br#""invalid""#)?;
    assert!(relay_secret(state.path(), true).is_err());
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        // Restore a valid capability before testing file permissions. An
        // invalid payload must not mask a missing 0600 ownership check.
        let valid = relay_secret(state.path(), false)?;
        assert_eq!(relay_secret(state.path(), true)?, valid);
        std::fs::set_permissions(&file, std::fs::Permissions::from_mode(0o644))?;
        assert!(relay_secret(state.path(), true).is_err());
    }
    Ok(())
}

#[test]
fn remote_client_ip_is_trusted_only_from_authenticated_loopback() {
    let check = |secret, remote, token, ip| authenticated_client_ip(secret, remote, token, ip);
    assert_eq!(
        check(
            Some("secret"),
            "127.0.0.1",
            Some("secret"),
            Some("198.51.100.8")
        ),
        Some("198.51.100.8".into())
    );
    assert_eq!(
        check(
            Some("secret"),
            "127.0.0.1",
            Some("forged"),
            Some("198.51.100.8")
        ),
        None
    );
    assert_eq!(
        check(
            Some("secret"),
            "192.0.2.1",
            Some("secret"),
            Some("198.51.100.8")
        ),
        None
    );
    assert_eq!(
        check(Some("secret"), "127.0.0.1", Some("secret"), Some("invalid")),
        None
    );
    assert_eq!(
        check(None, "127.0.0.1", Some("secret"), Some("198.51.100.8")),
        None
    );
}

#[test]
fn strips_hop_headers_and_internal_identity_from_external_requests() {
    for name in [
        "connection",
        "proxy-connection",
        "transfer-encoding",
        "host",
        "cf-connecting-ip",
        "x-forwarded-for",
        AUTH_HEADER,
        IP_HEADER,
        RAW_TARGET_HEADER,
    ] {
        assert!(hop_by_hop(
            &http::header::HeaderName::from_bytes(name.as_bytes()).unwrap()
        ));
    }
    assert!(!hop_by_hop(&http::header::AUTHORIZATION));
    assert!(!hop_by_hop(&http::header::COOKIE));
}

fn test_h2_tls(cert: &X509, key: &PKey<openssl::pkey::Private>) -> Result<rustls::ServerConfig> {
    let mut tls = rustls::ServerConfig::builder()
        .with_no_client_auth()
        .with_single_cert(
            vec![CertificateDer::from(cert.to_der()?)],
            PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(key.private_key_to_pkcs8()?)),
        )?;
    tls.alpn_protocols = vec![b"h2".to_vec()];
    Ok(tls)
}

fn fixture_certificate() -> Result<(X509, PKey<openssl::pkey::Private>)> {
    let key = PKey::from_rsa(Rsa::generate(2048)?)?;
    let mut name = X509NameBuilder::new()?;
    name.append_entry_by_text("CN", "example.test")?;
    let name = name.build();
    let mut builder = X509::builder()?;
    builder.set_version(2)?;
    builder.set_subject_name(&name)?;
    builder.set_issuer_name(&name)?;
    builder.set_pubkey(&key)?;
    builder.set_not_before(Asn1Time::days_from_now(0)?.as_ref())?;
    builder.set_not_after(Asn1Time::days_from_now(1)?.as_ref())?;
    let san = SubjectAlternativeName::new()
        .dns("example.test")
        .build(&builder.x509v3_context(None, None))?;
    builder.append_extension(san)?;
    builder.sign(&key, MessageDigest::sha256())?;
    Ok((builder.build(), key))
}

fn ca_signed_leaf(
    ca_key: &PKey<openssl::pkey::Private>,
    issuer: &openssl::x509::X509NameRef,
) -> Result<(X509, PKey<openssl::pkey::Private>)> {
    let key = PKey::from_rsa(Rsa::generate(2048)?)?;
    let mut name = X509NameBuilder::new()?;
    name.append_entry_by_text("CN", "example.test")?;
    let mut builder = X509::builder()?;
    builder.set_version(2)?;
    builder.set_subject_name(&name.build())?;
    builder.set_issuer_name(issuer)?;
    builder.set_pubkey(&key)?;
    builder.set_not_before(Asn1Time::days_from_now(0)?.as_ref())?;
    builder.set_not_after(Asn1Time::days_from_now(1)?.as_ref())?;
    let san = SubjectAlternativeName::new()
        .dns("example.test")
        .build(&builder.x509v3_context(None, None))?;
    builder.append_extension(san)?;
    builder.sign(ca_key, MessageDigest::sha256())?;
    let cert = builder.build();
    anyhow::ensure!(cert.verify(ca_key)?, "CA did not sign test certificate");
    Ok((cert, key))
}

#[tokio::test]
async fn relay_pins_ca_issued_leaf_not_other_certificates_for_same_host() -> Result<()> {
    let ca = PKey::from_rsa(Rsa::generate(2048)?)?;
    let mut issuer = X509NameBuilder::new()?;
    issuer.append_entry_by_text("CN", "Test Intermediate CA")?;
    let issuer = issuer.build();
    let (pinned, private) = ca_signed_leaf(&ca, &issuer)?;
    let (rogue, rogue_key) = ca_signed_leaf(&ca, &issuer)?;
    let tls_config = relay_tls_config(&pinned)?;
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await?;
    let target = listener.local_addr()?;
    let (done_tx, done_rx) = tokio::sync::oneshot::channel::<()>();
    let backend = tokio::spawn(async move {
        let tls = tokio_rustls::TlsAcceptor::from(Arc::new(test_h2_tls(&pinned, &private)?));
        let (tcp, _) = listener.accept().await?;
        let tls = tls.accept(tcp).await?;
        let mut h2 = h2::server::handshake(tls).await?;
        let (_request, mut response) = h2.accept().await.context("missing H2 request")??;
        response.send_response(http::Response::builder().status(200).body(())?, true)?;
        tokio::select! {
            _ = done_rx => (),
            _ = h2.accept() => (),
        }
        let rogue_tls = tokio_rustls::TlsAcceptor::from(Arc::new(test_h2_tls(&rogue, &rogue_key)?));
        let (tcp, _) = tokio::time::timeout(Duration::from_secs(8), listener.accept()).await??;
        anyhow::ensure!(
            rogue_tls.accept(tcp).await.is_err(),
            "non-pinned CA-issued leaf accepted"
        );
        Ok::<_, anyhow::Error>(())
    });
    let connect = || {
        reqwest::Client::builder()
            .use_preconfigured_tls(tls_config.clone())
            .resolve("example.test", target)
            .no_proxy()
            .http2_prior_knowledge()
            .build()
    };
    let response = tokio::time::timeout(
        Duration::from_secs(8),
        connect()?.get("https://example.test/").send(),
    )
    .await??;
    anyhow::ensure!(response.status() == 200, "pinned CA-issued leaf rejected");
    let _ = done_tx.send(());
    let result = tokio::time::timeout(
        Duration::from_secs(8),
        connect()?.get("https://example.test/").send(),
    )
    .await?;
    anyhow::ensure!(
        result.is_err(),
        "other CA-issued certificate for the same host was trusted"
    );
    backend.await??;
    Ok(())
}

#[tokio::test]
async fn h3_get_roundtrips_to_local_tls_without_leaking_internal_headers() -> Result<()> {
    let (certificate, private) = fixture_certificate()?;
    let listen = tokio::net::TcpListener::bind("127.0.0.1:0").await?;
    let target = listen.local_addr()?;
    let secret = Arc::<str>::from("local-test-capability");
    let expected_secret = secret.clone();
    let (release_origin, release_rx) = tokio::sync::oneshot::channel::<()>();
    let backend_cert = certificate.clone();
    let backend_key = private.clone();
    let origin = tokio::spawn(async move {
        let backend_tls = test_h2_tls(&backend_cert, &backend_key)?;
        let acceptor = tokio_rustls::TlsAcceptor::from(Arc::new(backend_tls));
        let (tcp, _) = listen.accept().await?;
        let stream = acceptor.accept(tcp).await?;
        let mut h2 = h2::server::handshake(stream).await?;
        for request_index in 0..2 {
            let (request, mut response) = tokio::time::timeout(Duration::from_secs(8), h2.accept())
                .await
                .context("H2 request timeout")?
                .context("H2 request stream closed")??;
            anyhow::ensure!(
                request
                    .uri()
                    .authority()
                    .is_some_and(|authority| authority.host() == "example.test"),
                "H2 relay has wrong authority: {}",
                request.uri()
            );
            anyhow::ensure!(
                request
                    .headers()
                    .get(AUTH_HEADER)
                    .is_some_and(|value| value == expected_secret.as_ref()),
                "H2 relay authentication missing"
            );
            anyhow::ensure!(
                request
                    .headers()
                    .get(IP_HEADER)
                    .is_some_and(|value| value == "127.0.0.1"),
                "H2 relay identity missing"
            );
            match request_index {
                0 => {
                    anyhow::ensure!(
                        request.method() == http::Method::GET
                            && request
                                .uri()
                                .path_and_query()
                                .is_some_and(|path| path.as_str() == "/hello?x=1"),
                        "wrong request: {} {}",
                        request.method(),
                        request.uri()
                    );
                    let mut stream = response.send_response(
                        http::Response::builder()
                            .status(200)
                            .header(AUTH_HEADER, "should-not-leak")
                            .body(())?,
                        false,
                    )?;
                    stream.send_data(Bytes::from_static(b"hello"), true)?;
                }
                _ => {
                    anyhow::ensure!(
                        request.method() == http::Method::POST && request.uri().path() == "/submit",
                        "wrong request: {} {}",
                        request.method(),
                        request.uri()
                    );
                    let (done_tx, mut done_rx) = tokio::sync::oneshot::channel();
                    tokio::spawn(async move {
                        let result = async {
                            let mut body = request.into_body();
                            let mut bytes = Vec::new();
                            while let Some(chunk) = body.data().await {
                                bytes.extend_from_slice(&chunk?);
                                anyhow::ensure!(bytes.len() <= 8192, "unbounded H2 test payload");
                            }
                            anyhow::ensure!(bytes == b"hello-body", "POST body mismatch");
                            let mut stream = response.send_response(
                                http::Response::builder().status(201).body(())?,
                                false,
                            )?;
                            stream.send_data(Bytes::from_static(b"ok"), true)?;
                            Ok::<_, anyhow::Error>(())
                        }
                        .await;
                        let _ = done_tx.send(result);
                    });
                    // The H2 connection driver must keep running while the
                    // request handler consumes DATA on another task.
                    tokio::select! {
                        result = &mut done_rx => result??,
                        unexpected = h2.accept() => anyhow::bail!("unexpected third H2 request: {unexpected:?}"),
                    }
                }
            }
        }
        // Continue polling the H2 I/O driver until the H3 caller confirms
        // that every response DATA frame has been received and consumed.
        tokio::select! {
            _ = release_rx => (),
            unexpected = h2.accept() => anyhow::bail!("H2 mock closed before H3 drained: {unexpected:?}"),
        }
        drop(h2);
        // Next inbound attempt is serviced with a different certificate; the
        // H3 relay must reject it and never reveal its private token.
        let (rogue_cert, rogue_key) = fixture_certificate()?;
        let rogue =
            tokio_rustls::TlsAcceptor::from(Arc::new(test_h2_tls(&rogue_cert, &rogue_key)?));
        let (tcp, _) = tokio::time::timeout(Duration::from_secs(6), listen.accept()).await??;
        anyhow::ensure!(
            rogue.accept(tcp).await.is_err(),
            "rogue local TLS was trusted"
        );
        Ok::<_, anyhow::Error>(())
    });
    let certificate_der = CertificateDer::from(certificate.to_der()?);
    let cert_pem = String::from_utf8(certificate.to_pem()?)?;
    let payload = serde_json::json!({
        "schema_version": 1,
        "contract_version": crate::config::CONTRACT_VERSION,
        "required_capabilities": [
            "tls-sni-h2-v1", "policy-runtime-v1", "shared-snapshot-v1", "tls-memory-keys-v1"
        ],
        "snapshot": {
            "routes": [{
                "id": 1, "site_name": "example", "domains": ["example.test"],
                "domain_cert_ids": [10], "origin_url": "http://127.0.0.1:9080",
                "enabled": true, "enable_https": true, "enable_http2": true,
                "redirect_http": false
            }],
            "openresty_config": {}, "waf": {"rule_groups": [], "bindings": []}
        },
        "assets": {"certificates": {
            "10": {"cert_pem": cert_pem,
                   "cert_sha256": crate::config::certificate_pem_digest(&cert_pem)}
        }}
    })
    .to_string();
    let digest = hex::encode(sha2::Sha256::digest(payload.as_bytes()));
    let snapshot = crate::config::decode("test", "checksum", 1, &digest, &payload)?;
    let keys = CertificateKeyRing::new();
    keys.install(
        keys.generation()?,
        10,
        snapshot.certificate_by_id(10).unwrap(),
        zeroize::Zeroizing::new(String::from_utf8(private.private_key_to_pem_pkcs8()?)?),
    )?;
    let state = SnapshotStore::default();
    let state_dir = tempfile::tempdir()?;
    state.commit(state_dir.path(), snapshot)?;
    let socket = std::net::UdpSocket::bind("127.0.0.1:0")?;
    let h3_addr = socket.local_addr()?;
    drop(socket);
    let ready = Arc::new(std::sync::atomic::AtomicBool::new(false));
    let h3_server = start(h3_addr, target, state, keys, None, secret, ready.clone())?;
    anyhow::ensure!(
        ready.load(std::sync::atomic::Ordering::Acquire),
        "HTTP/3 readiness not published"
    );
    let mut root = rustls::RootCertStore::empty();
    root.add(certificate_der)?;
    let mut client_tls = rustls::ClientConfig::builder()
        .with_root_certificates(root)
        .with_no_client_auth();
    client_tls.alpn_protocols = vec![b"h3".to_vec()];
    let client = Endpoint::client("127.0.0.1:0".parse()?)?;
    let client_crypto = quinn::crypto::rustls::QuicClientConfig::try_from(client_tls)?;
    let conn = client
        .connect_with(
            quinn::ClientConfig::new(Arc::new(client_crypto)),
            h3_addr,
            "example.test",
        )?
        .await?;
    let (mut driver, mut send) = h3::client::new(H3Connection::new(conn)).await?;
    let driver_task = tokio::spawn(async move {
        let _ = std::future::poll_fn(|cx| driver.poll_close(cx)).await;
    });
    let outcome = tokio::time::timeout(Duration::from_secs(10), async {
        let req = http::Request::get("https://example.test/hello?x=1").body(())?;
        let mut req_stream = send.send_request(req).await?;
        req_stream.finish().await?;
        let response = req_stream.recv_response().await?;
        anyhow::ensure!(
            response.status() == 200,
            "unexpected H3 response {}",
            response.status()
        );
        anyhow::ensure!(
            !response.headers().contains_key(AUTH_HEADER),
            "internal token leaked to H3 client"
        );
        let mut body = Vec::new();
        while let Some(mut chunk) = req_stream.recv_data().await? {
            body.extend_from_slice(&chunk.copy_to_bytes(chunk.remaining()));
        }
        anyhow::ensure!(body == b"hello", "H3 response body mismatch");
        let wrong_host = http::Request::get("https://other.example.test/").body(())?;
        let mut other = send.send_request(wrong_host).await?;
        other.finish().await?;
        let result = other.recv_response().await?;
        anyhow::ensure!(
            result.status() == 421,
            "cross-origin stream must return HTTP 421, got {}",
            result.status()
        );
        let post = http::Request::post("https://example.test/submit")
            .header("content-type", "text/plain")
            .header("content-length", "10")
            .body(())?;
        let mut posted = send.send_request(post).await?;
        posted.send_data(Bytes::from_static(b"hello-body")).await?;
        posted.finish().await?;
        let response = posted.recv_response().await?;
        anyhow::ensure!(
            response.status() == 201,
            "POST over HTTP/3 failed with {}",
            response.status()
        );
        let mut body = Vec::new();
        while let Some(mut chunk) = posted.recv_data().await? {
            body.extend_from_slice(&chunk.copy_to_bytes(chunk.remaining()));
        }
        anyhow::ensure!(body == b"ok", "H3 POST response mismatch");
        let _ = release_origin.send(());
        tokio::time::sleep(Duration::from_millis(80)).await;
        let spoof = http::Request::get("https://example.test/rogue").body(())?;
        let mut attempted = send.send_request(spoof).await?;
        attempted.finish().await?;
        let response = attempted.recv_response().await?;
        anyhow::ensure!(
            response.status() == 502,
            "untrusted local TLS must fail closed, got {}",
            response.status()
        );
        Ok::<_, anyhow::Error>(())
    })
    .await
    .context("HTTP/3 roundtrip timed out")?;
    outcome?;
    h3_server.drainer().drain().await;
    anyhow::ensure!(
        !ready.load(std::sync::atomic::Ordering::Acquire),
        "HTTP/3 shutdown left stale readiness"
    );
    drop(h3_server);
    origin.await??;
    driver_task.abort();
    client.close(0_u32.into(), b"test complete");
    Ok(())
}
