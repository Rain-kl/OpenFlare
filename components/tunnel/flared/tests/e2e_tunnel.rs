use base64::{
    engine::general_purpose::{STANDARD, URL_SAFE_NO_PAD},
    Engine,
};
use bytes::Bytes;
use http::{Request, Response, StatusCode};
use http_body_util::{BodyExt, Empty, Full};
use hyper::body::Incoming;
use hyper::service::service_fn;
use hyper_util::rt::{TokioExecutor, TokioIo};
use hyper_util::server::conn::auto::Builder as ServerBuilder;
use openflare_rathole_client::{
    RatholeClientPool as SharedRatholeClientPool, RatholeClientServiceSpec, RatholeRelaySpec,
};
use openflare_relay::gateway::{handle_request, serve_gateway_connection, RelayGatewayState};
use openflare_relay::rathole_mgr::RatholeRelayManager;
use openflare_tunnel_common::compute::{
    Verifier, DEPLOYMENT_HEADER, GRANT_HEADER, NODE_HEADER, PROBE_NOT_READY, PROBE_PATH,
    PROBE_READY, PROBE_REPLY_HEADER, RELAY_ERROR_HEADER, RELAY_ERR_UPSTREAM_CONNECT, SERVICE_TYPE,
};
use openflare_tunnel_common::protocol::{
    RelayRuntimeConfigResponse, RelayServiceSpec, TunnelConnectorAttachmentGrant,
    TunnelConnectorConfigResponse, TunnelHTTPRouteRule, TunnelRelayCandidate,
    HEADER_OPENFLARE_RELAY_AUTH, HEADER_OPENFLARE_ROUTE_ID, HEADER_OPENFLARE_TUNNEL_ID,
};
use openflared::discovery::probe_candidates;
use openflared::ingress::spawn_ingress_server;
use openflared::rathole_pool::RatholeClientPool;
use ring::signature::{Ed25519KeyPair, KeyPair};
use std::net::TcpListener as StdTcpListener;
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::{broadcast, Notify};

const TEST_NOISE_PRIV: &str = "dwdtCnMYpX08FsFyUbJmRd9ML4frwJkqsXf7pR25LCo=";
const TEST_NOISE_PUB: &str = "hSDwCYkwp1R0i33ctD73Wg2/Og0mOBr066SpjqqbTmo=";

fn free_port() -> u16 {
    StdTcpListener::bind("127.0.0.1:0")
        .unwrap()
        .local_addr()
        .unwrap()
        .port()
}

async fn internal_gateway_get(state: Arc<RelayGatewayState>, secret: &str) -> (StatusCode, Bytes) {
    let (client, server) = tokio::io::duplex(16 * 1024);
    tokio::spawn(async move { serve_gateway_connection(server, state).await.unwrap() });
    let (mut sender, connection) = hyper::client::conn::http1::handshake(TokioIo::new(client))
        .await
        .unwrap();
    tokio::spawn(connection);
    let response = sender
        .send_request(
            Request::get("/ping")
                .header(http::header::HOST, "private.example.com")
                .header(HEADER_OPENFLARE_TUNNEL_ID, "7")
                .header(HEADER_OPENFLARE_ROUTE_ID, "77")
                .header(HEADER_OPENFLARE_RELAY_AUTH, secret)
                .body(Empty::<Bytes>::new())
                .unwrap(),
        )
        .await
        .unwrap();
    (
        response.status(),
        response.into_body().collect().await.unwrap().to_bytes(),
    )
}

async fn spawn_test_connect_proxy(target_port: u16) -> (String, tokio::task::JoinHandle<()>) {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = listener.local_addr().unwrap();
    let handle = tokio::spawn(async move {
        while let Ok((mut client, _)) = listener.accept().await {
            tokio::spawn(async move {
                let mut request = BufReader::new(&mut client);
                let mut line = String::new();
                request.read_line(&mut line).await.unwrap();
                assert!(line.starts_with(&format!("CONNECT 127.0.0.1:{target_port} ")));
                loop {
                    line.clear();
                    if request.read_line(&mut line).await.unwrap() == 0 || line == "\r\n" {
                        break;
                    }
                }
                let mut upstream = TcpStream::connect(("127.0.0.1", target_port)).await.unwrap();
                client
                    .write_all(b"HTTP/1.1 200 Connection Established\r\n\r\n")
                    .await
                    .unwrap();
                let _ = tokio::io::copy_bidirectional(&mut client, &mut upstream).await;
            });
        }
    });
    (format!("http://{address}"), handle)
}

#[tokio::test]
async fn end_to_end_http_tunnel_through_in_process_noise_rathole() {
    let temp = tempfile::tempdir().unwrap();
    let (shutdown_tx, _) = broadcast::channel(4);

    // 1. Private HTTP origin behind openflared
    let origin_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let origin_addr = origin_listener.local_addr().unwrap();
    let mut origin_shutdown = shutdown_tx.subscribe();
    tokio::spawn(async move {
        loop {
            tokio::select! {
                _ = origin_shutdown.recv() => break,
                res = origin_listener.accept() => {
                    if let Ok((stream, _)) = res {
                        tokio::spawn(async move {
                            let io = TokioIo::new(stream);
                            let _ = ServerBuilder::new(TokioExecutor::new())
                                .serve_connection(
                                    io,
                                    service_fn(|_req: Request<Incoming>| async move {
                                        Ok::<_, hyper::Error>(Response::new(
                                            Full::new(Bytes::from_static(b"hello-through-noise-rathole")),
                                        ))
                                    }),
                                )
                                .await;
                        });
                    }
                }
            }
        }
    });

    // 2. Embedded openflared HTTP ingress (strictly L4/L7 intranet tunnels)
    let (ingress_state, ingress_addr) = spawn_ingress_server(shutdown_tx.subscribe())
        .await
        .unwrap();
    let route = TunnelHTTPRouteRule {
        route_id: 77,
        site_name: "private-app".into(),
        domains: vec!["private.example.com".into()],
        target_addr: origin_addr.to_string(),
        target_protocol: "http".into(),
        origin_host: String::new(),
        options_json: "{}".into(),
    };

    // 3. OpenFlare Relay (Rathole Noise server + HTTP Gateway)
    let transport_port = free_port();
    let gw_secret = "test-gw-secret-e2e".to_owned();
    let gw_state = Arc::new(RelayGatewayState::new(
        "relay-e2e".to_owned(),
        gw_secret.clone(),
    ));
    let relay_mgr = Arc::new(RatholeRelayManager::new(
        temp.path().join("relay-state"),
        gw_state.clone(),
    ));

    let relay_cfg = RelayRuntimeConfigResponse {
        id: 1,
        relay_id: "relay-e2e".into(),
        pool_id: 1,
        name: "e2e-pop".into(),
        public_addr: "127.0.0.1".into(),
        transport_port,
        ws_port: 0,
        gateway_addr: "127.0.0.1".into(),
        gateway_port: 0,
        gateway_tls: false,
        gateway_secret: gw_secret.clone(),
        supported_transports: vec!["noise".into()],
        noise_private_key: TEST_NOISE_PRIV.into(),
        noise_public_key: TEST_NOISE_PUB.into(),
        draining: false,
        lease_ttl_seconds: 90,
        updated_at_unix: 1,
        services: vec![RelayServiceSpec {
            service_name: "http_t7_c1".into(),
            service_type: "http_ingress".into(),
            tunnel_id: 7,
            tunnel_public_id: "tun-e2e".into(),
            compute_node_id: 0,
            connector_id: "c1".into(),
            token: "ses_e2e_secret".into(),
            transport: "noise".into(),
            listen_port: 0,
            state: "active".into(),
            compute_call_key: String::new(),
        }],
    };
    relay_mgr.apply_config(&relay_cfg).await.unwrap();

    // 4. OpenFlared Client Pool (Rathole Noise client)
    let client_pool = Arc::new(RatholeClientPool::new(
        temp.path().join("flared-state"),
        ingress_addr,
        "tun_e2e_access".into(),
    ));
    let mut conn_cfg = TunnelConnectorConfigResponse {
        edge_ingress: false,
        tunnel_id: 7,
        tunnel_public_id: "tun-e2e".into(),
        name: "e2e-tun".into(),
        config_revision: 1,
        enabled: true,
        pool_id: 1,
        ha_relay_count: 1,
        preferred_transport: "noise".into(),
        fallback_transports: vec!["noise".into()],
        client_proxy_url: String::new(),
        allowed_target_cidrs: Vec::new(),
        blocked_target_cidrs: vec!["169.254.0.0/16".into()],
        candidate_relays: vec![TunnelRelayCandidate {
            id: 1,
            relay_id: "relay-e2e".into(),
            pool_id: 1,
            name: "e2e-pop".into(),
            public_addr: "127.0.0.1".into(),
            transport_port,
            ws_port: 0,
            gateway_addr: "127.0.0.1".into(),
            gateway_port: 0,
            gateway_tls: false,
            health_path: "/_openflare/health".into(),
            supported_transports: vec!["noise".into()],
            noise_public_key: TEST_NOISE_PUB.into(),
            geo_name: String::new(),
            geo_latitude: None,
            geo_longitude: None,
            zone_tag: String::new(),
            weight: 100,
            draining: false,
        }],
        attachments: vec![TunnelConnectorAttachmentGrant {
            relay_id: 1,
            relay_public_id: "relay-e2e".into(),
            service_name: "http_t7_c1".into(),
            session_token: "ses_e2e_secret".into(),
            transport: "noise".into(),
            state: "active".into(),
            lease_expires_at_unix: 9999999999,
        }],
        routes: vec![route],
        services: Vec::new(),
    };
    let probe_client = reqwest::Client::new();
    tokio::time::timeout(Duration::from_secs(5), async {
        loop {
            let probes =
                probe_candidates(&probe_client, &conn_cfg.candidate_relays, "noise", &[], None)
                    .await;
            if probes[0].healthy {
                assert_eq!(probes[0].picked_transport.as_deref(), Some("noise"));
                break;
            }
            tokio::time::sleep(Duration::from_millis(50)).await;
        }
    })
    .await
    .expect("the single port should accept the configured Noise key without a gateway");
    let mut wrong_key = conn_cfg.candidate_relays[0].clone();
    wrong_key.noise_public_key = STANDARD.encode([1_u8; 32]);
    let probes = probe_candidates(&probe_client, &[wrong_key], "noise", &[], None).await;
    assert!(!probes[0].healthy);

    let (proxy, proxy_task) = spawn_test_connect_proxy(transport_port).await;
    let proxied = probe_candidates(
        &probe_client,
        &conn_cfg.candidate_relays,
        "noise",
        &[],
        Some(&proxy),
    )
    .await;
    assert!(proxied[0].healthy);
    conn_cfg.client_proxy_url = proxy;
    ingress_state.update_config(&conn_cfg).await.unwrap();
    client_pool.reconcile(&conn_cfg).await.unwrap();

    let mut succeeded = false;
    for _ in 0..40 {
        let (status, body) = internal_gateway_get(gw_state.clone(), &gw_secret).await;
        if status == StatusCode::OK {
            assert_eq!(body.as_ref(), b"hello-through-noise-rathole");
            succeeded = true;
            break;
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    assert!(
        succeeded,
        "E2E HTTP request over in-process Noise Rathole tunnel did not succeed in time"
    );

    // Gateway auth rejection & CIDR block enforcement
    let (unauth, _) = internal_gateway_get(gw_state.clone(), "invalid").await;
    assert_eq!(unauth, StatusCode::FORBIDDEN);

    conn_cfg.blocked_target_cidrs = vec!["127.0.0.0/8".into()];
    ingress_state.update_config(&conn_cfg).await.unwrap();
    let (blocked, _) = internal_gateway_get(gw_state, &gw_secret).await;
    assert_eq!(blocked, StatusCode::FORBIDDEN);

    let _ = shutdown_tx.send(true);
    client_pool.shutdown_all().await;
    proxy_task.abort();
    relay_mgr.shutdown().await;
}

#[tokio::test]
async fn end_to_end_compute_through_direct_relay_noise() {
    let temp = tempfile::tempdir().unwrap();
    let (shutdown_tx, _) = broadcast::channel(4);

    let transport_port = free_port();
    let gw_secret = "test-gw-compute-e2e".to_owned();
    let gw_state = Arc::new(RelayGatewayState::new(
        "relay-cmp".to_owned(),
        gw_secret.clone(),
    ));
    let relay_mgr = Arc::new(RatholeRelayManager::new(
        temp.path().join("relay-cmp-state"),
        gw_state.clone(),
    ));

    let gw_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let gw_addr = gw_listener.local_addr().unwrap();
    let mut gw_shutdown = shutdown_tx.subscribe();
    let gw_state_clone = gw_state.clone();
    tokio::spawn(async move {
        loop {
            tokio::select! {
                _ = gw_shutdown.recv() => break,
                res = gw_listener.accept() => {
                    if let Ok((stream, _)) = res {
                        let st = gw_state_clone.clone();
                        tokio::spawn(async move {
                            let io = TokioIo::new(stream);
                            let _ = ServerBuilder::new(TokioExecutor::new())
                                .serve_connection_with_upgrades(
                                    io,
                                    service_fn(move |req| {
                                        let st = st.clone();
                                        async move { Ok::<_, hyper::Error>(handle_request(st, req).await) }
                                    }),
                                )
                                .await;
                        });
                    }
                }
            }
        }
    });

    // Missing Compute Noise session must return 502 + RELAY_ERR_UPSTREAM_CONNECT (not 403).
    let http_client = reqwest::Client::new();
    let now = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap()
        .as_secs();
    let key = Ed25519KeyPair::from_seed_unchecked(&[29; 32]).unwrap();
    let public_key = URL_SAFE_NO_PAD.encode(key.public_key());
    let grant = sign_node_grant(&key, 42, 77, now + 60);
    let probe_grant = sign_node_probe_grant(&key, 42, 77, now + 60);
    let node_probe_grant = sign_node_probe_grant(&key, 42, 0, now + 60);

    let missing_conn = http_client
        .head(format!("http://{gw_addr}{PROBE_PATH}"))
        .header(NODE_HEADER, "42")
        .header(DEPLOYMENT_HEADER, "0")
        .header(GRANT_HEADER, &node_probe_grant)
        .header(HEADER_OPENFLARE_RELAY_AUTH, &gw_secret)
        .send()
        .await
        .unwrap();
    assert_eq!(missing_conn.status(), StatusCode::BAD_GATEWAY);
    assert_eq!(
        missing_conn.headers()[RELAY_ERROR_HEADER],
        RELAY_ERR_UPSTREAM_CONNECT
    );

    // Spin up a Compute HTTP ingress server directly (no openflared).
    let verifier = Verifier::for_node(42, &public_key).unwrap();
    let compute_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let compute_addr = compute_listener.local_addr().unwrap();
    let ready = Arc::new(AtomicBool::new(true));
    let calls = Arc::new(AtomicUsize::new(0));
    let uploaded = Arc::new(Notify::new());
    let finish_response = Arc::new(Notify::new());
    let mut compute_shutdown = shutdown_tx.subscribe();
    tokio::spawn({
        let ready = ready.clone();
        let calls = calls.clone();
        let verifier = verifier.clone();
        let uploaded = uploaded.clone();
        let finish_response = finish_response.clone();
        async move {
            loop {
                tokio::select! {
                    _ = compute_shutdown.recv() => break,
                    res = compute_listener.accept() => {
                        let Ok((stream, _)) = res else { continue };
                        let ready = ready.clone();
                        let calls = calls.clone();
                        let verifier = verifier.clone();
                        let uploaded = uploaded.clone();
                        let finish_response = finish_response.clone();
                        tokio::spawn(async move {
                            let _ = hyper::server::conn::http1::Builder::new()
                                .serve_connection(
                                    TokioIo::new(stream),
                                    service_fn(move |req: Request<Incoming>| {
                                        let ready = ready.clone();
                                        let calls = calls.clone();
                                        let verifier = verifier.clone();
                                        let uploaded = uploaded.clone();
                                        let finish_response = finish_response.clone();
                                        async move {
                                            if matches!(verifier.authorize_probe(&req), Some(0 | 77)) {
                                                let mut reply = Response::new(Full::new(Bytes::new()).boxed());
                                                if ready.load(Ordering::Acquire) {
                                                    *reply.status_mut() = StatusCode::NO_CONTENT;
                                                    reply.headers_mut().insert(
                                                        PROBE_REPLY_HEADER,
                                                        PROBE_READY.parse().unwrap(),
                                                    );
                                                } else {
                                                    *reply.status_mut() = StatusCode::SERVICE_UNAVAILABLE;
                                                    reply.headers_mut().insert(
                                                        PROBE_REPLY_HEADER,
                                                        PROBE_NOT_READY.parse().unwrap(),
                                                    );
                                                }
                                                return Ok(reply);
                                            }
                                            assert_eq!(verifier.authorize(req.headers()), Some(77));
                                            assert!(!req.headers().contains_key(HEADER_OPENFLARE_RELAY_AUTH));
                                            assert_eq!(req.headers()[http::header::HOST], "app.example.test");
                                            let path = req.uri().to_string();
                                            let mut body = req.into_body();
                                            if path == "/stream" {
                                                assert_eq!(
                                                    body.frame().await.unwrap().unwrap().into_data().unwrap(),
                                                    "upload"
                                                );
                                                uploaded.notify_one();
                                                assert!(body.collect().await.unwrap().to_bytes().is_empty());
                                                let body = Full::new(Bytes::from_static(b"download"))
                                                    .with_trailers(async move {
                                                        finish_response.notified().await;
                                                        None
                                                    })
                                                    .boxed();
                                                return Ok(Response::builder()
                                                    .header(http::header::TRANSFER_ENCODING, "chunked")
                                                    .body(body)
                                                    .unwrap());
                                            }
                                            let body = body
                                                .collect()
                                                .await
                                                .map_err(std::io::Error::other)?
                                                .to_bytes();
                                            calls.fetch_add(1, Ordering::Relaxed);
                                            if path == "/drop" {
                                                return Err(std::io::Error::other("response lost"));
                                            }
                                            let mut response = Response::new(Full::new(body).boxed());
                                            response.headers_mut().insert("x-test-path", path.parse().unwrap());
                                            Ok(response)
                                        }
                                    }),
                                )
                                .await;
                        });
                    }
                }
            }
        }
    });

    // Register compute_ingress on Relay (compute_node_id = 42, zero tunnel_id) and connect directly.
    let relay_cfg = RelayRuntimeConfigResponse {
        id: 1,
        relay_id: "relay-cmp".into(),
        pool_id: 1,
        name: "cmp-pop".into(),
        public_addr: "127.0.0.1".into(),
        transport_port,
        ws_port: 0,
        gateway_addr: "127.0.0.1".into(),
        gateway_port: gw_addr.port(),
        gateway_tls: false,
        gateway_secret: gw_secret.clone(),
        supported_transports: vec!["noise".into()],
        noise_private_key: TEST_NOISE_PRIV.into(),
        noise_public_key: TEST_NOISE_PUB.into(),
        draining: false,
        lease_ttl_seconds: 90,
        updated_at_unix: 1,
        services: vec![RelayServiceSpec {
            service_name: "compute_node_42".into(),
            service_type: SERVICE_TYPE.into(),
            tunnel_id: 0,
            tunnel_public_id: String::new(),
            compute_node_id: 42,
            connector_id: "compute:42".into(),
            token: "cmp_e2e_secret".into(),
            transport: "noise".into(),
            listen_port: 0,
            state: "active".into(),
            compute_call_key: public_key.clone(),
        }],
    };
    relay_mgr.apply_config(&relay_cfg).await.unwrap();

    let compute_pool = SharedRatholeClientPool::new(temp.path().join("compute-rathole"));
    compute_pool
        .reconcile(vec![RatholeRelaySpec {
            relay_id: 1,
            relay_public_id: "relay-cmp".into(),
            remote_addr: format!("127.0.0.1:{transport_port}"),
            transport: "noise".into(),
            noise_public_key: TEST_NOISE_PUB.into(),
            proxy_url: None,
            primary_service_name: "compute_node_42".into(),
            services: vec![RatholeClientServiceSpec {
                service_name: "compute_node_42".into(),
                service_type: "tcp".into(),
                local_addr: compute_addr.to_string(),
                token: "cmp_e2e_secret".into(),
                nodelay: true,
            }],
        }])
        .await
        .unwrap();

    // Wait for Noise tunnel handshake and probe `ready`.
    let mut ready_seen = false;
    for _ in 0..40 {
        if let Ok(resp) = http_client
            .head(format!("http://{gw_addr}{PROBE_PATH}"))
            .header(NODE_HEADER, "42")
            .header(DEPLOYMENT_HEADER, "77")
            .header(GRANT_HEADER, &probe_grant)
            .header(HEADER_OPENFLARE_RELAY_AUTH, &gw_secret)
            .send()
            .await
        {
            if resp.status() == StatusCode::NO_CONTENT {
                assert_eq!(resp.headers()[PROBE_REPLY_HEADER], PROBE_READY);
                ready_seen = true;
                break;
            }
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    assert!(ready_seen, "direct compute-to-relay Noise path did not connect");
    assert_eq!(calls.load(Ordering::Relaxed), 0);

    // Executor not ready returns 503 + x-openflare-compute-probe: not-ready cleanly.
    ready.store(false, Ordering::Release);
    let not_ready = http_client
        .head(format!("http://{gw_addr}{PROBE_PATH}"))
        .header(NODE_HEADER, "42")
        .header(DEPLOYMENT_HEADER, "0")
        .header(GRANT_HEADER, &node_probe_grant)
        .header(HEADER_OPENFLARE_RELAY_AUTH, &gw_secret)
        .send()
        .await
        .unwrap();
    assert_eq!(not_ready.status(), StatusCode::SERVICE_UNAVAILABLE);
    assert_eq!(not_ready.headers()[PROBE_REPLY_HEADER], PROBE_NOT_READY);
    ready.store(true, Ordering::Release);

    // Auth rejections return 403.
    let expired = sign_node_grant(&key, 42, 77, now - 1);
    for (deployment, signature) in [
        ("78", &grant),
        ("77", &expired),
        ("77", &probe_grant),
        ("0", &node_probe_grant),
    ] {
        let resp = http_client
            .post(format!("http://{gw_addr}/app?q=1"))
            .header(NODE_HEADER, "42")
            .header("x-forwarded-host", "app.example.test")
            .header(HEADER_OPENFLARE_RELAY_AUTH, &gw_secret)
            .header(DEPLOYMENT_HEADER, deployment)
            .header(GRANT_HEADER, signature)
            .send()
            .await
            .unwrap();
        assert_eq!(resp.status(), StatusCode::FORBIDDEN);
    }

    // Normal HTTP POST preserves body and x-forwarded-host -> Host header.
    let ok = http_client
        .post(format!("http://{gw_addr}/app?q=1"))
        .header(NODE_HEADER, "42")
        .header("x-forwarded-host", "app.example.test")
        .header(HEADER_OPENFLARE_RELAY_AUTH, &gw_secret)
        .header(DEPLOYMENT_HEADER, "77")
        .header(GRANT_HEADER, &grant)
        .body("body preserved")
        .send()
        .await
        .unwrap();
    assert_eq!(ok.status(), StatusCode::OK);
    assert_eq!(ok.headers()["x-test-path"], "/app?q=1");
    assert_eq!(ok.text().await.unwrap(), "body preserved");

    // Dropped upstream response returns 502 + upstream_connect_failed.
    let dropped = http_client
        .post(format!("http://{gw_addr}/drop"))
        .header(NODE_HEADER, "42")
        .header("x-forwarded-host", "app.example.test")
        .header(HEADER_OPENFLARE_RELAY_AUTH, &gw_secret)
        .header(DEPLOYMENT_HEADER, "77")
        .header(GRANT_HEADER, &grant)
        .send()
        .await
        .unwrap();
    assert_eq!(dropped.status(), StatusCode::BAD_GATEWAY);
    assert_eq!(
        dropped.headers()[RELAY_ERROR_HEADER],
        RELAY_ERR_UPSTREAM_CONNECT
    );

    // Streaming chunked upload/download + concurrency semaphore enforcement.
    let mut client = TcpStream::connect(gw_addr).await.unwrap();
    let request = format!(
        "POST /stream HTTP/1.1\r\nHost: relay.local\r\nX-Forwarded-Host: app.example.test\r\nConnection: close\r\nTransfer-Encoding: chunked\r\n{NODE_HEADER}: 42\r\n{DEPLOYMENT_HEADER}: 77\r\n{GRANT_HEADER}: {grant}\r\n{HEADER_OPENFLARE_RELAY_AUTH}: {gw_secret}\r\n\r\n6\r\nupload\r\n"
    );
    client.write_all(request.as_bytes()).await.unwrap();
    tokio::time::timeout(Duration::from_secs(1), uploaded.notified())
        .await
        .unwrap();
    client.write_all(b"0\r\n\r\n").await.unwrap();
    let mut response = Vec::new();
    tokio::time::timeout(Duration::from_secs(1), async {
        while !response.windows(8).any(|chunk| chunk == b"download") {
            assert_ne!(client.read_buf(&mut response).await.unwrap(), 0);
        }
    })
    .await
    .unwrap();
    assert!(response.starts_with(b"HTTP/1.1 200"));
    finish_response.notify_one();
    client.read_to_end(&mut response).await.unwrap();
    assert!(response.ends_with(b"0\r\n\r\n"));

    let _ = shutdown_tx.send(true);
    compute_pool.shutdown_all().await;
    relay_mgr.shutdown().await;
}

fn sign_node_grant(key: &Ed25519KeyPair, node_id: u64, deployment_id: u64, expiry: u64) -> String {
    let payload = format!("of-compute-direct-v1:{node_id}:{deployment_id}:10:{expiry}");
    format!(
        "{payload}.{}",
        URL_SAFE_NO_PAD.encode(key.sign(payload.as_bytes()))
    )
}

fn sign_node_probe_grant(
    key: &Ed25519KeyPair,
    node_id: u64,
    deployment_id: u64,
    expiry: u64,
) -> String {
    let payload = format!("of-compute-direct-probe-v1:{node_id}:{deployment_id}:10:{expiry}");
    format!(
        "{payload}.{}",
        URL_SAFE_NO_PAD.encode(key.sign(payload.as_bytes()))
    )
}

#[tokio::test]
async fn end_to_end_three_edge_noise_single_port_n2_m1_l4_and_failover() {
    use openflare_tunnel_common::protocol::{TunnelL4ServiceRule, EDGE_TARGET_BASE};
    use openflared::discovery::{select_closest_k_with_required, RebalanceTracker};
    use std::collections::{HashMap, HashSet};
    use tokio::net::UdpSocket;

    let temp = tempfile::tempdir().unwrap();
    let (shutdown_tx, _) = broadcast::channel(8);

    // 1. Private HTTP, TCP, and UDP origins behind openflared.
    let http_listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let http_origin_addr = http_listener.local_addr().unwrap();
    let mut http_shutdown = shutdown_tx.subscribe();
    tokio::spawn(async move {
        loop {
            tokio::select! {
                _ = http_shutdown.recv() => break,
                res = http_listener.accept() => {
                    if let Ok((stream, _)) = res {
                        tokio::spawn(async move {
                            let _ = ServerBuilder::new(TokioExecutor::new())
                                .serve_connection(
                                    TokioIo::new(stream),
                                    service_fn(|_req: Request<Incoming>| async move {
                                        Ok::<_, hyper::Error>(Response::new(
                                            Full::new(Bytes::from_static(b"three-edge-http-ok")),
                                        ))
                                    }),
                                )
                                .await;
                        });
                    }
                }
            }
        }
    });

    let tcp_origin = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let tcp_origin_addr = tcp_origin.local_addr().unwrap();
    let mut tcp_shutdown = shutdown_tx.subscribe();
    tokio::spawn(async move {
        loop {
            tokio::select! {
                _ = tcp_shutdown.recv() => break,
                res = tcp_origin.accept() => {
                    if let Ok((mut s, _)) = res {
                        tokio::spawn(async move {
                            let mut buf = [0u8; 64];
                            if let Ok(n) = s.read(&mut buf).await {
                                let _ = s.write_all(&buf[..n]).await;
                            }
                        });
                    }
                }
            }
        }
    });

    let udp_origin = UdpSocket::bind("127.0.0.1:0").await.unwrap();
    let udp_origin_addr = udp_origin.local_addr().unwrap();
    let mut udp_shutdown = shutdown_tx.subscribe();
    tokio::spawn(async move {
        let mut buf = [0u8; 256];
        loop {
            tokio::select! {
                _ = udp_shutdown.recv() => break,
                res = udp_origin.recv_from(&mut buf) => {
                    if let Ok((n, peer)) = res {
                        let _ = udp_origin.send_to(&buf[..n], peer).await;
                    }
                }
            }
        }
    });

    let (ingress_state, ingress_addr) = spawn_ingress_server(shutdown_tx.subscribe())
        .await
        .unwrap();

    // 2. Spin up 3 Edge Noise single-port ingresses (gateway_port = 0).
    let l4_tcp_port = free_port();
    let l4_udp_port = UdpSocket::bind("127.0.0.1:0").await.unwrap().local_addr().unwrap().port();
    let mut edge_ports = Vec::new();
    let mut edge_gws = Vec::new();
    let mut edge_mgrs = Vec::new();
    for idx in 1..=3u64 {
        let port = free_port();
        let gw = Arc::new(RelayGatewayState::new(format!("edge-{idx}"), String::new()));
        let mgr = Arc::new(RatholeRelayManager::new(
            temp.path().join(format!("edge-{idx}-state")),
            gw.clone(),
        ));
        let mut services = vec![RelayServiceSpec {
            service_name: format!("http_t9_e{idx}"),
            service_type: "http_ingress".into(),
            tunnel_id: 9,
            tunnel_public_id: "tun-3edge".into(),
            compute_node_id: 0,
            connector_id: "conn-3edge".into(),
            token: format!("ses_edge_{idx}"),
            transport: "noise".into(),
            listen_port: 0,
            state: "active".into(),
            compute_call_key: String::new(),
        }];
        if idx == 3 {
            services.push(RelayServiceSpec {
                service_name: openflare_tunnel_common::protocol::derive_l4_service_name(9, 31),
                service_type: "tcp".into(),
                tunnel_id: 9,
                tunnel_public_id: "tun-3edge".into(),
                compute_node_id: 0,
                connector_id: String::new(),
                token: openflare_tunnel_common::protocol::derive_l4_service_token("tun_3edge", 9, 31),
                transport: "noise".into(),
                listen_port: l4_tcp_port,
                state: "active".into(),
                compute_call_key: String::new(),
            });
            services.push(RelayServiceSpec {
                service_name: openflare_tunnel_common::protocol::derive_l4_service_name(9, 32),
                service_type: "udp".into(),
                tunnel_id: 9,
                tunnel_public_id: "tun-3edge".into(),
                compute_node_id: 0,
                connector_id: String::new(),
                token: openflare_tunnel_common::protocol::derive_l4_service_token("tun_3edge", 9, 32),
                transport: "noise".into(),
                listen_port: l4_udp_port,
                state: "active".into(),
                compute_call_key: String::new(),
            });
        }
        mgr.apply_config(&RelayRuntimeConfigResponse {
            id: EDGE_TARGET_BASE + idx,
            relay_id: format!("edge-{idx}"),
            public_addr: "127.0.0.1".into(),
            transport_port: port,
            supported_transports: vec!["noise".into()],
            noise_private_key: TEST_NOISE_PRIV.into(),
            noise_public_key: TEST_NOISE_PUB.into(),
            services,
            ..Default::default()
        })
        .await
        .unwrap();
        edge_ports.push(port);
        edge_gws.push(gw);
        edge_mgrs.push(mgr);
    }

    let candidates: Vec<TunnelRelayCandidate> = (1..=3u64)
        .map(|idx| TunnelRelayCandidate {
            id: EDGE_TARGET_BASE + idx,
            relay_id: format!("edge-{idx}"),
            pool_id: 0,
            name: format!("Edge {idx}"),
            public_addr: "127.0.0.1".into(),
            transport_port: edge_ports[(idx - 1) as usize],
            ws_port: 0,
            gateway_addr: String::new(),
            gateway_port: 0,
            gateway_tls: false,
            health_path: "/_openflare/health".into(),
            supported_transports: vec!["noise".into()],
            noise_public_key: TEST_NOISE_PUB.into(),
            geo_name: String::new(),
            geo_latitude: None,
            geo_longitude: None,
            zone_tag: String::new(),
            weight: 100,
            draining: false,
        })
        .collect();

    // 3. Probe all 3 Noise single-port Edges (short handshake only, no gateway_port).
    let probe_client = reqwest::Client::new();
    let mut probed = tokio::time::timeout(Duration::from_secs(5), async {
        loop {
            let res = probe_candidates(&probe_client, &candidates, "noise", &[], None).await;
            if res.iter().all(|p| p.healthy) {
                break res;
            }
            tokio::time::sleep(Duration::from_millis(50)).await;
        }
    })
    .await
    .expect("all 3 Edge Noise ports accept probes without gateway");

    // Simulate Edge 1 fastest (10ms), Edge 2 medium (20ms), Edge 3 slowest (90ms) but pinned by L4!
    for sample in &mut probed {
        sample.rtt_ms = Some(match sample.relay.id - EDGE_TARGET_BASE {
            1 => 10,
            2 => 20,
            _ => 90,
        });
    }
    let required = HashSet::from([EDGE_TARGET_BASE + 3]);
    let mut tracker = RebalanceTracker::default();
    let closest = select_closest_k_with_required(&probed, 2, &required);
    let mut desired = tracker.decide_with_required(&probed, &HashMap::new(), &closest, 2, &required);
    let t0 = std::time::Instant::now();
    tracker.order_primary(&mut desired, |_| true, t0);
    assert_eq!(desired[0].relay_id, EDGE_TARGET_BASE + 1);
    let selected_ids: HashSet<u64> = desired.iter().map(|d| d.relay_id).collect();
    assert_eq!(selected_ids.len(), 2);
    assert!(selected_ids.contains(&(EDGE_TARGET_BASE + 3)), "pinned L4 Edge 3 must not be excluded by RTT Top-K");
    assert!(selected_ids.contains(&(EDGE_TARGET_BASE + 1)));
    assert!(!selected_ids.contains(&(EDGE_TARGET_BASE + 2)));

    let grants: Vec<TunnelConnectorAttachmentGrant> = desired
        .iter()
        .map(|d| {
            let idx = d.relay_id - EDGE_TARGET_BASE;
            TunnelConnectorAttachmentGrant {
                relay_id: d.relay_id,
                relay_public_id: format!("edge-{idx}"),
                service_name: format!("http_t9_e{idx}"),
                session_token: format!("ses_edge_{idx}"),
                transport: "noise".into(),
                state: "active".into(),
                lease_expires_at_unix: 9999999999,
            }
        })
        .collect();

    let cfg = TunnelConnectorConfigResponse {
        edge_ingress: true,
        tunnel_id: 9,
        tunnel_public_id: "tun-3edge".into(),
        name: "tun-3edge".into(),
        config_revision: 1,
        enabled: true,
        pool_id: 0,
        ha_relay_count: 2,
        preferred_transport: "noise".into(),
        fallback_transports: vec!["noise".into()],
        client_proxy_url: String::new(),
        allowed_target_cidrs: Vec::new(),
        blocked_target_cidrs: Vec::new(),
        candidate_relays: candidates.clone(),
        attachments: grants,
        routes: vec![TunnelHTTPRouteRule {
            route_id: 77,
            site_name: "app".into(),
            domains: vec!["private.example.com".into()],
            target_addr: http_origin_addr.to_string(),
            target_protocol: "http".into(),
            origin_host: String::new(),
            options_json: "{}".into(),
        }],
        services: vec![
            TunnelL4ServiceRule {
                id: 31,
                name: "l4-tcp".into(),
                service_type: "tcp".into(),
                relay_id: EDGE_TARGET_BASE + 3,
                listen_port: l4_tcp_port,
                target_addr: tcp_origin_addr.to_string(),
                options_json: "{}".into(),
            },
            TunnelL4ServiceRule {
                id: 32,
                name: "l4-udp".into(),
                service_type: "udp".into(),
                relay_id: EDGE_TARGET_BASE + 3,
                listen_port: l4_udp_port,
                target_addr: udp_origin_addr.to_string(),
                options_json: "{}".into(),
            },
        ],
    };

    // 4. Start openflared ingress & client pool; verify Edge 1 HTTP and Edge 3 L4 TCP/UDP without gateway.
    let client_pool = Arc::new(RatholeClientPool::new(
        temp.path().join("flared-3edge"),
        ingress_addr,
        "tun_3edge".into(),
    ));
    ingress_state.update_config(&cfg).await.unwrap();
    client_pool.reconcile(&cfg).await.unwrap();

    // Verify HTTP works through Edge 1's TunnelIngress loopback address without gateway listener.
    let mut http_ok = false;
    for _ in 0..40 {
        openflare_relay::prober::probe_connectors(&edge_gws[0]).await;
        if let Some(addr) = edge_gws[0].tunnel_addresses(9).await.into_iter().next() {
            if let Ok(mut tcp) = TcpStream::connect(addr).await {
                let _ = tcp
                    .write_all(b"GET / HTTP/1.1\r\nHost: private.example.com\r\nConnection: close\r\n\r\n")
                    .await;
                let mut resp = Vec::new();
                let _ = tcp.read_to_end(&mut resp).await;
                if String::from_utf8_lossy(&resp).contains("three-edge-http-ok") {
                    http_ok = true;
                    break;
                }
            }
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    assert!(http_ok, "Edge 1 did not serve HTTP over single Noise ingress");

    // Verify L4 TCP and UDP work through pinned slower Edge 3.
    let mut tcp_ok = false;
    for _ in 0..40 {
        if let Ok(mut stream) = TcpStream::connect(("127.0.0.1", l4_tcp_port)).await {
            if stream.write_all(b"ping-l4-tcp").await.is_ok() {
                let mut buf = [0u8; 32];
                if let Ok(Ok(n)) = tokio::time::timeout(Duration::from_millis(500), stream.read(&mut buf)).await {
                    if &buf[..n] == b"ping-l4-tcp" {
                        tcp_ok = true;
                        break;
                    }
                }
            }
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    assert!(tcp_ok, "Edge 3 L4 TCP takeover port did not forward traffic");

    let udp_client = UdpSocket::bind("127.0.0.1:0").await.unwrap();
    let mut udp_ok = false;
    for _ in 0..40 {
        let _ = udp_client.send_to(b"ping-l4-udp", ("127.0.0.1", l4_udp_port)).await;
        let mut buf = [0u8; 32];
        if let Ok(Ok((n, _))) = tokio::time::timeout(Duration::from_millis(300), udp_client.recv_from(&mut buf)).await {
            if &buf[..n] == b"ping-l4-udp" {
                udp_ok = true;
                break;
            }
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    assert!(udp_ok, "Edge 3 L4 UDP takeover port did not forward traffic");

    // Verify Edge 2 (not in desired set) has NO verified connector session (m=1 probe is handshake-only).
    openflare_relay::prober::probe_connectors(&edge_gws[1]).await;
    assert!(edge_gws[1].tunnel_addresses(9).await.is_empty());

    // 5. Simulate primary Edge 1 shutdown -> immediate failover to Edge 2 (unblocked) in n=2 without 60s wait.
    edge_mgrs[0].shutdown().await;
    let dead_probe = tokio::time::timeout(
        Duration::from_secs(2),
        probe_candidates(&probe_client, &candidates[0..1], "noise", &[], None),
    )
    .await
    .unwrap();
    assert!(!dead_probe[0].healthy);

    let mut probed_after_loss = vec![dead_probe[0].clone()];
    probed_after_loss.extend(
        probed
            .iter()
            .filter(|p| p.relay.id != EDGE_TARGET_BASE + 1)
            .cloned(),
    );
    let current_attached = HashMap::from([
        (EDGE_TARGET_BASE + 1, "noise".to_owned()),
        (EDGE_TARGET_BASE + 3, "noise".to_owned()),
    ]);
    let closest_after = select_closest_k_with_required(&probed_after_loss, 2, &required);
    let mut desired_after = tracker.decide_with_required(&probed_after_loss, &current_attached, &closest_after, 2, &required);
    // Before Edge 2 session finishes establishing, immediate failover uses already-verified backup Edge 3 within <60s.
    let changed_immediately = tracker.order_primary(
        &mut desired_after,
        |id| id == EDGE_TARGET_BASE + 3,
        t0 + Duration::from_secs(5),
    );
    assert!(changed_immediately);
    assert_eq!(desired_after[0].relay_id, EDGE_TARGET_BASE + 3);
    assert!(desired_after.iter().any(|d| d.relay_id == EDGE_TARGET_BASE + 2));

    let failover_cfg = TunnelConnectorConfigResponse {
        attachments: desired_after
            .iter()
            .map(|d| {
                let idx = d.relay_id - EDGE_TARGET_BASE;
                TunnelConnectorAttachmentGrant {
                    relay_id: d.relay_id,
                    relay_public_id: format!("edge-{idx}"),
                    service_name: format!("http_t9_e{idx}"),
                    session_token: format!("ses_edge_{idx}"),
                    transport: "noise".into(),
                    state: "active".into(),
                    lease_expires_at_unix: 9999999999,
                }
            })
            .collect(),
        ..cfg
    };
    client_pool.reconcile(&failover_cfg).await.unwrap();

    let mut failover_http_ok = false;
    for _ in 0..40 {
        openflare_relay::prober::probe_connectors(&edge_gws[1]).await;
        if let Some(addr) = edge_gws[1].tunnel_addresses(9).await.into_iter().next() {
            if let Ok(mut tcp) = TcpStream::connect(addr).await {
                let _ = tcp
                    .write_all(b"GET / HTTP/1.1\r\nHost: private.example.com\r\nConnection: close\r\n\r\n")
                    .await;
                let mut resp = Vec::new();
                let _ = tcp.read_to_end(&mut resp).await;
                if String::from_utf8_lossy(&resp).contains("three-edge-http-ok") {
                    failover_http_ok = true;
                    break;
                }
            }
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    assert!(failover_http_ok, "backup Edge 2 did not take over HTTP forwarding after primary Edge 1 failed");

    let _ = shutdown_tx.send(true);
    client_pool.shutdown_all().await;
    for mgr in edge_mgrs {
        mgr.shutdown().await;
    }
}
