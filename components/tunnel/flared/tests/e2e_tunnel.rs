use base64::{engine::general_purpose::STANDARD, Engine};
use bytes::Bytes;
use http::{Request, Response, StatusCode};
use http_body_util::{BodyExt, Empty, Full};
use hyper::body::Incoming;
use hyper::service::service_fn;
use hyper_util::rt::{TokioExecutor, TokioIo};
use hyper_util::server::conn::auto::Builder as ServerBuilder;
use openflare_relay::attachments::Attachments;
use openflare_relay::rathole_mgr::RatholeRelayManager;
use openflare_tunnel_common::protocol::{
    RelayServiceSpec, TunnelConnectorAttachmentGrant, TunnelConnectorConfigResponse,
    TunnelHTTPRouteRule, TunnelRelayCandidate,
};
use openflared::discovery::probe_candidates;
use openflared::ingress::spawn_ingress_server;
use openflared::rathole_pool::RatholeClientPool;
use std::net::TcpListener as StdTcpListener;
use std::sync::Arc;
use std::time::Duration;
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::broadcast;

const TEST_NOISE_PRIV: &str = "dwdtCnMYpX08FsFyUbJmRd9ML4frwJkqsXf7pR25LCo=";
const TEST_NOISE_PUB: &str = "hSDwCYkwp1R0i33ctD73Wg2/Og0mOBr066SpjqqbTmo=";

fn free_port() -> u16 {
    StdTcpListener::bind("127.0.0.1:0")
        .unwrap()
        .local_addr()
        .unwrap()
        .port()
}

async fn get_through_edge_attachment(state: &Attachments) -> Option<(StatusCode, Bytes)> {
    openflare_relay::prober::probe_connectors(state).await;
    let address = state.tunnel_addresses(7).await.into_iter().next()?;
    let client = TcpStream::connect(address).await.ok()?;
    let (mut sender, connection) = hyper::client::conn::http1::handshake(TokioIo::new(client))
        .await
        .unwrap();
    tokio::spawn(connection);
    let response = sender
        .send_request(
            Request::get("/ping")
                .header(http::header::HOST, "private.example.com")
                .body(Empty::<Bytes>::new())
                .unwrap(),
        )
        .await
        .unwrap();
    Some((
        response.status(),
        response.into_body().collect().await.unwrap().to_bytes(),
    ))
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
                let mut upstream = TcpStream::connect(("127.0.0.1", target_port))
                    .await
                    .unwrap();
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
    let (ingress_state, ingress_addr) =
        spawn_ingress_server(shutdown_tx.subscribe()).await.unwrap();
    let route = TunnelHTTPRouteRule {
        route_id: 77,
        site_name: "private-app".into(),
        domains: vec!["private.example.com".into()],
        target_addr: origin_addr.to_string(),
        target_protocol: "http".into(),
        origin_host: String::new(),
        options_json: "{}".into(),
    };

    // 3. Edge Noise listener and verified attachment directory.
    let transport_port = free_port();
    let attachments = Arc::new(Attachments::default());
    let listener = RatholeRelayManager::new(temp.path().join("edge-state"), attachments.clone());
    listener
        .apply_config(
            transport_port,
            TEST_NOISE_PRIV,
            &[RelayServiceSpec {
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
        )
        .await
        .unwrap();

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
            probe_supported: true,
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
            let probes = probe_candidates(
                &probe_client,
                &conn_cfg.candidate_relays,
                "noise",
                &[],
                None,
            )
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
    // Legacy probe_supported=false fallback remains compatible during rolling upgrades.
    let mut legacy_candidate = conn_cfg.candidate_relays[0].clone();
    legacy_candidate.probe_supported = false;
    let legacy = probe_candidates(&probe_client, &[legacy_candidate], "noise", &[], None).await;
    assert!(legacy[0].healthy);
    let metrics = tokio::time::timeout(Duration::from_secs(2), async {
        loop {
            let metrics = listener.metrics();
            if metrics.explicit_probes >= 2
                && metrics.legacy_probes == 1
                && metrics.handshake_failures == 1
            {
                break metrics;
            }
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
    })
    .await
    .expect("noise ingress counters did not reflect explicit, legacy, and failed probes");
    assert_eq!(metrics.invalid_frames, 0);
    conn_cfg.client_proxy_url = proxy;
    ingress_state.update_config(&conn_cfg).await.unwrap();
    client_pool.reconcile(&conn_cfg).await.unwrap();

    let mut succeeded = false;
    for _ in 0..40 {
        if let Some((StatusCode::OK, body)) = get_through_edge_attachment(&attachments).await {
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

    conn_cfg.blocked_target_cidrs = vec!["127.0.0.0/8".into()];
    ingress_state.update_config(&conn_cfg).await.unwrap();
    let (blocked, _) = get_through_edge_attachment(&attachments).await.unwrap();
    assert_eq!(blocked, StatusCode::FORBIDDEN);

    let _ = shutdown_tx.send(true);
    client_pool.shutdown_all().await;
    proxy_task.abort();
    listener.shutdown().await;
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

    let (ingress_state, ingress_addr) =
        spawn_ingress_server(shutdown_tx.subscribe()).await.unwrap();

    // 2. Spin up 3 Edge Noise single-port ingresses (gateway_port = 0).
    let l4_tcp_port = free_port();
    let l4_udp_port = UdpSocket::bind("127.0.0.1:0")
        .await
        .unwrap()
        .local_addr()
        .unwrap()
        .port();
    let mut edge_ports = Vec::new();
    let mut edge_attachments = Vec::new();
    let mut edge_mgrs = Vec::new();
    for idx in 1..=3u64 {
        let port = free_port();
        let attachments = Arc::new(Attachments::default());
        let mgr = Arc::new(RatholeRelayManager::new(
            temp.path().join(format!("edge-{idx}-state")),
            attachments.clone(),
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
                token: openflare_tunnel_common::protocol::derive_l4_service_token(
                    "tun_3edge",
                    9,
                    31,
                ),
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
                token: openflare_tunnel_common::protocol::derive_l4_service_token(
                    "tun_3edge",
                    9,
                    32,
                ),
                transport: "noise".into(),
                listen_port: l4_udp_port,
                state: "active".into(),
                compute_call_key: String::new(),
            });
        }
        mgr.apply_config(port, TEST_NOISE_PRIV, &services)
            .await
            .unwrap();
        edge_ports.push(port);
        edge_attachments.push(attachments);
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
            probe_supported: true,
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
    let mut desired =
        tracker.decide_with_required(&probed, &HashMap::new(), &closest, 2, &required);
    let t0 = std::time::Instant::now();
    tracker.order_primary(&mut desired, |_| true, t0);
    assert_eq!(desired[0].relay_id, EDGE_TARGET_BASE + 1);
    let selected_ids: HashSet<u64> = desired.iter().map(|d| d.relay_id).collect();
    assert_eq!(selected_ids.len(), 2);
    assert!(
        selected_ids.contains(&(EDGE_TARGET_BASE + 3)),
        "pinned L4 Edge 3 must not be excluded by RTT Top-K"
    );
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
        openflare_relay::prober::probe_connectors(&edge_attachments[0]).await;
        if let Some(addr) = edge_attachments[0]
            .tunnel_addresses(9)
            .await
            .into_iter()
            .next()
        {
            if let Ok(mut tcp) = TcpStream::connect(addr).await {
                let _ = tcp
                    .write_all(
                        b"GET / HTTP/1.1\r\nHost: private.example.com\r\nConnection: close\r\n\r\n",
                    )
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
    assert!(
        http_ok,
        "Edge 1 did not serve HTTP over single Noise ingress"
    );

    // Verify L4 TCP and UDP work through pinned slower Edge 3.
    let mut tcp_ok = false;
    for _ in 0..40 {
        if let Ok(mut stream) = TcpStream::connect(("127.0.0.1", l4_tcp_port)).await {
            if stream.write_all(b"ping-l4-tcp").await.is_ok() {
                let mut buf = [0u8; 32];
                if let Ok(Ok(n)) =
                    tokio::time::timeout(Duration::from_millis(500), stream.read(&mut buf)).await
                {
                    if &buf[..n] == b"ping-l4-tcp" {
                        tcp_ok = true;
                        break;
                    }
                }
            }
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    assert!(
        tcp_ok,
        "Edge 3 L4 TCP takeover port did not forward traffic"
    );

    let udp_client = UdpSocket::bind("127.0.0.1:0").await.unwrap();
    let mut udp_ok = false;
    for _ in 0..40 {
        let _ = udp_client
            .send_to(b"ping-l4-udp", ("127.0.0.1", l4_udp_port))
            .await;
        let mut buf = [0u8; 32];
        if let Ok(Ok((n, _))) =
            tokio::time::timeout(Duration::from_millis(300), udp_client.recv_from(&mut buf)).await
        {
            if &buf[..n] == b"ping-l4-udp" {
                udp_ok = true;
                break;
            }
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    assert!(
        udp_ok,
        "Edge 3 L4 UDP takeover port did not forward traffic"
    );

    // Verify Edge 2 (not in desired set) has NO verified connector session (m=1 probe is handshake-only).
    openflare_relay::prober::probe_connectors(&edge_attachments[1]).await;
    assert!(edge_attachments[1].tunnel_addresses(9).await.is_empty());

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
    let mut desired_after = tracker.decide_with_required(
        &probed_after_loss,
        &current_attached,
        &closest_after,
        2,
        &required,
    );
    // Before Edge 2 session finishes establishing, immediate failover uses already-verified backup Edge 3 within <60s.
    let changed_immediately = tracker.order_primary(
        &mut desired_after,
        |id| id == EDGE_TARGET_BASE + 3,
        t0 + Duration::from_secs(5),
    );
    assert!(changed_immediately);
    assert_eq!(desired_after[0].relay_id, EDGE_TARGET_BASE + 3);
    assert!(desired_after
        .iter()
        .any(|d| d.relay_id == EDGE_TARGET_BASE + 2));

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
        openflare_relay::prober::probe_connectors(&edge_attachments[1]).await;
        if let Some(addr) = edge_attachments[1]
            .tunnel_addresses(9)
            .await
            .into_iter()
            .next()
        {
            if let Ok(mut tcp) = TcpStream::connect(addr).await {
                let _ = tcp
                    .write_all(
                        b"GET / HTTP/1.1\r\nHost: private.example.com\r\nConnection: close\r\n\r\n",
                    )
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
    assert!(
        failover_http_ok,
        "backup Edge 2 did not take over HTTP forwarding after primary Edge 1 failed"
    );

    let _ = shutdown_tx.send(true);
    client_pool.shutdown_all().await;
    for mgr in edge_mgrs {
        mgr.shutdown().await;
    }
}
