use super::*;
use openssl::{
    asn1::Asn1Time,
    hash::MessageDigest,
    pkey::PKey,
    rsa::Rsa,
    ssl::{SslAcceptor, SslMethod},
    x509::{extension::SubjectAlternativeName, X509NameBuilder, X509},
};
use sha2::Digest;
use std::{
    io::{Read, Write},
    net::TcpListener,
};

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
    ] {
        assert!(hop_by_hop(
            &http::header::HeaderName::from_bytes(name.as_bytes()).unwrap()
        ));
    }
    assert!(!hop_by_hop(&http::header::AUTHORIZATION));
    assert!(!hop_by_hop(&http::header::COOKIE));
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

#[tokio::test]
async fn h3_get_roundtrips_to_local_tls_without_leaking_internal_headers() -> Result<()> {
    let (certificate, private) = fixture_certificate()?;
    let listen = TcpListener::bind("127.0.0.1:0")?;
    let target = listen.local_addr()?;
    let secret = Arc::<str>::from("local-test-capability");
    let expected_secret = secret.clone();
    let backend_cert = certificate.clone();
    let backend_key = private.clone();
    let origin = thread::spawn(move || -> Result<()> {
        let mut acceptor = SslAcceptor::mozilla_intermediate(SslMethod::tls())?;
        acceptor.set_private_key(&backend_key)?;
        acceptor.set_certificate(&backend_cert)?;
        acceptor.check_private_key()?;
        let acceptor = acceptor.build();
        for request_index in 0..2 {
            let (socket, _) = listen.accept()?;
            socket.set_read_timeout(Some(Duration::from_secs(6)))?;
            let mut stream = acceptor.accept(socket).map_err(|e| anyhow!("{e}"))?;
            let mut input = Vec::new();
            while !input.ends_with(b"\r\n\r\n") {
                let mut byte = [0];
                stream.read_exact(&mut byte)?;
                input.extend_from_slice(&byte);
                anyhow::ensure!(input.len() < 8192, "unbounded relay headers");
            }
            let request = String::from_utf8(input)?;
            anyhow::ensure!(
                request
                    .to_ascii_lowercase()
                    .contains("host: example.test\r\n"),
                "wrong host"
            );
            anyhow::ensure!(
                request.contains(expected_secret.as_ref()),
                "missing authenticated capability"
            );
            anyhow::ensure!(
                request.contains("x-openflare-internal-h3-ip: 127.0.0.1"),
                "wrong remote IP"
            );
            match request_index {
                0 => {
                    anyhow::ensure!(
                        request.starts_with("GET /hello?x=1 HTTP/1.1\r\n"),
                        "wrong GET path: {request}"
                    );
                    stream.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 5\r\nContent-Type: text/plain\r\nX-Openflare-Internal-H3-Auth: should-not-leak\r\nConnection: close\r\n\r\nhello")?;
                }
                _ => {
                    anyhow::ensure!(
                        request.starts_with("POST /submit HTTP/1.1\r\n"),
                        "wrong POST path: {request}"
                    );
                    anyhow::ensure!(
                        !request.to_ascii_lowercase().contains("\r\ncontent-length:"),
                        "content length must be removed when reframing H3 body as chunked"
                    );
                    let mut bytes = Vec::new();
                    while !bytes.ends_with(b"0\r\n\r\n") {
                        let mut byte = [0];
                        stream.read_exact(&mut byte)?;
                        bytes.extend_from_slice(&byte);
                        anyhow::ensure!(bytes.len() < 8192, "unbounded POST body");
                    }
                    anyhow::ensure!(
                        bytes
                            .windows(b"hello-body".len())
                            .any(|w| w == b"hello-body"),
                        "POST data was not streamed"
                    );
                    stream.write_all(
                        b"HTTP/1.1 201 Created\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok",
                    )?;
                }
            }
            stream.flush()?;
        }
        // A different local process must not be able to impersonate
        // Pingora's HTTPS listener and steal the internal capability.
        let (rogue_cert, rogue_key) = fixture_certificate()?;
        let mut rogue = SslAcceptor::mozilla_intermediate(SslMethod::tls())?;
        rogue.set_private_key(&rogue_key)?;
        rogue.set_certificate(&rogue_cert)?;
        rogue.check_private_key()?;
        let (socket, _) = listen.accept()?;
        socket.set_read_timeout(Some(Duration::from_secs(6)))?;
        anyhow::ensure!(
            rogue.build().accept(socket).is_err(),
            "untrusted local TLS certificate was accepted by relay"
        );
        Ok(())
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
    let h3_server = start(h3_addr, target, state, keys, None, secret)?;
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
    drop(h3_server);
    origin
        .join()
        .map_err(|_| anyhow!("local HTTPS fixture panicked"))??;
    driver_task.abort();
    client.close(0_u32.into(), b"test complete");
    Ok(())
}
