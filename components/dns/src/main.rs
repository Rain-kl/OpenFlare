mod bench;
mod cache;
mod config;
mod control;
mod engine;
mod geo;
mod metrics;
mod policy_context;
mod protocol;
mod quality;
mod server;
mod snapshot;
mod update;

use anyhow::Result;
use clap::Parser;
use config::{Cli, Command};
use tracing_subscriber::EnvFilter;

#[tokio::main]
async fn main() -> Result<()> {
    let filter = EnvFilter::try_from_default_env()
        .unwrap_or_else(|_| EnvFilter::new("info,hickory_server=warn"));
    tracing_subscriber::fmt().with_env_filter(filter).init();

    let cli = Cli::parse();
    match cli.command {
        Command::Serve(args) => server::run_serve(args).await,
        Command::Bench(args) => bench::run_bench(args).await,
    }
}

#[cfg(test)]
mod tests {
    use crate::bench::build_bench_snapshot;
    use crate::cache::PrefixRrl;
    use crate::engine::{HysteresisTracker, evaluate_and_select, match_policy};
    use crate::geo::{ClientProfile, GeoLookup};
    use crate::metrics::DnsMetrics;
    use crate::protocol::{
        CompactQualityEntry, CompactQualitySnapshot, SnapshotEnvelope, SnapshotNode,
        SnapshotPolicy, SnapshotTag,
    };
    use crate::quality::SnapshotQualityOracle;
    use crate::server::SmartDnsHandler;
    use crate::snapshot::{CompiledSnapshot, SnapshotStore};
    use hickory_proto::op::{Edns, Message, MessageType, OpCode, Query, ResponseCode};
    use hickory_proto::rr::rdata::opt::{ClientSubnet, EdnsCode, EdnsOption};
    use hickory_proto::rr::{Name, RData, RecordType};
    use hickory_proto::serialize::binary::{BinDecodable, BinEncodable, BinEncoder};
    use hickory_server::Server;
    use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};
    use std::str::FromStr;
    use std::sync::Arc;
    use std::sync::atomic::Ordering;
    use std::time::{Duration, Instant};
    use tokio::net::UdpSocket;

    fn test_node(
        id: &str,
        ipv4: &str,
        ipv6: &str,
        country: &str,
        cpu: f64,
        quarantined: bool,
    ) -> SnapshotNode {
        SnapshotNode {
            node_id: id.to_string(),
            name: id.to_string(),
            ipv4_issue: String::new(),
            ipv6_issue: String::new(),
            ipv4: ipv4.to_string(),
            ipv6: ipv6.to_string(),
            status: "online".to_string(),
            quarantined,
            network_group: "edge".to_string(),
            asn: 13335,
            country: country.to_string(),
            geo_latitude: Some(1.35),
            geo_longitude: Some(103.8),
            capacity_bandwidth_mbps: 10000,
            capacity_connections: 50000,
            capacity_weight: 100,
            cpu_usage_percent: cpu,
            memory_usage_percent: cpu,
            bandwidth_mbps: 1000.0,
            active_connections: 500,
            tags: Vec::new(),
        }
    }

    #[tokio::test]
    async fn jdm_switch_overload_and_hysteresis() {
        let mut env = build_bench_snapshot();
        env.nodes = vec![
            test_node("node-hot", "203.0.113.10", "", "US", 96.0, false),
            test_node("node-good-1", "203.0.113.11", "", "US", 20.0, false),
            test_node("node-good-2", "203.0.113.12", "", "US", 22.0, false),
            test_node("node-cn-1", "203.0.113.13", "", "CN", 18.0, false),
            test_node("node-cn-2", "203.0.113.14", "", "CN", 20.0, false),
            test_node("node-cn-3", "203.0.113.15", "", "CN", 22.0, false),
        ];
        env.quality = Some(CompactQualitySnapshot {
            schema_version: 1,
            generation: 1,
            generated_at: "2026-11-27T00:00:00Z".to_string(),
            provider_name: "test".to_string(),
            entries: vec![
                CompactQualityEntry {
                    node_id: "node-good-1".to_string(),
                    client_asn: 0,
                    client_country: "US".to_string(),
                    client_region: String::new(),
                    ip_family: "ipv4".to_string(),
                    level: "country".to_string(),
                    effective_rtt_ms: 25.0,
                    observed_rtt_ms: 25.0,
                    predicted_rtt_ms: 25.0,
                    rtt_p95_ms: 30.0,
                    p95_weight: 0.0,
                    dispersion_ms: 3.0,
                    loss_rate: 0.0,
                    confidence: 0.9,
                    quality_state: "healthy".to_string(),
                    explore_priority: 0.0,
                    geo_base_rtt_ms: 20.0,
                    geo_base_known: true,
                    source_tier: "asn_country".to_string(),
                },
                CompactQualityEntry {
                    node_id: "node-good-2".to_string(),
                    client_asn: 0,
                    client_country: "US".to_string(),
                    client_region: String::new(),
                    ip_family: "ipv4".to_string(),
                    level: "country".to_string(),
                    effective_rtt_ms: 26.0,
                    observed_rtt_ms: 26.0,
                    predicted_rtt_ms: 26.0,
                    rtt_p95_ms: 31.0,
                    p95_weight: 0.0,
                    dispersion_ms: 3.0,
                    loss_rate: 0.0,
                    confidence: 0.9,
                    quality_state: "healthy".to_string(),
                    explore_priority: 0.0,
                    geo_base_rtt_ms: 20.0,
                    geo_base_known: true,
                    source_tier: "asn_country".to_string(),
                },
            ],
            node_defaults: Default::default(),
        });
        env.nodes.iter_mut().for_each(|n| {
            n.tags = vec![crate::protocol::SnapshotTag {
                slug: "edge".to_string(),
                name: "Edge".to_string(),
                effective_weight: 1.0,
            }]
        });

        let policy = &mut env.policies[0];
        policy.max_answers = 2;
        policy.ttl = 45;
        let mut jdm: serde_json::Value = serde_json::from_str(&policy.jdm_json).unwrap();
        for node in jdm["nodes"].as_array_mut().unwrap() {
            match node["id"].as_str() {
                Some("expr_cn") => {
                    let expressions = node["content"]["expressions"].as_array_mut().unwrap();
                    for expression in expressions {
                        match expression["key"].as_str() {
                            Some("max_answers") => expression["value"] = "3".into(),
                            Some("ttl") => expression["value"] = "120".into(),
                            _ => {}
                        }
                    }
                }
                Some("expr_def") => node["content"]["expressions"]
                    .as_array_mut()
                    .unwrap()
                    .retain(|expression| expression["key"] != "ttl"),
                _ => {}
            }
        }
        policy.jdm_json = jdm.to_string();
        let compiled = CompiledSnapshot::from_envelope(env);
        let client_us = ClientProfile {
            client_ip: "8.8.8.8".to_string(),
            client_prefix: "8.8.8.0/24".to_string(),
            asn: 15169,
            country_iso: "US".to_string(),
            region_code: String::new(),
            ip_family: "ipv4".to_string(),
            latitude: None,
            longitude: None,
            from_ecs: false,
            ..ClientProfile::default()
        };
        let policy = match_policy(&compiled.raw, &compiled.policies, "bench.sdns.example.com")
            .expect("policy matches");
        let hyst = HysteresisTracker::new(64);
        let now = Instant::now();

        let res1 = evaluate_and_select(
            &compiled.oracle,
            &compiled.raw.nodes,
            policy,
            &client_us,
            "bench.sdns.example.com",
            "A",
            Some(&hyst),
            now,
            1_700_000_000,
        )
        .await
        .expect("select ok");
        assert_eq!(res1.answers.len(), 1);
        assert_eq!(res1.ttl, 45);
        assert_eq!(res1.answers[0].node_id, "node-good-1");
        assert_ne!(res1.answers[0].node_id, "node-hot");

        let mut unmatched = compiled.raw.nodes.clone();
        unmatched.iter_mut().for_each(|node| node.tags.clear());
        let excluded = evaluate_and_select(
            &compiled.oracle,
            &unmatched,
            policy,
            &client_us,
            "bench.sdns.example.com",
            "A",
            None,
            now,
            1_700_000_000,
        )
        .await
        .expect("tag-filtered selection");
        assert!(excluded.answers.is_empty());

        // CN client hits switchNode `c_cn` -> `expressionNode` filters `filters.countries = ["CN"]`.
        let client_cn = ClientProfile {
            client_ip: "223.5.5.5".to_string(),
            client_prefix: "223.5.5.0/24".to_string(),
            asn: 4134,
            country_iso: "CN".to_string(),
            region_code: String::new(),
            ip_family: "ipv4".to_string(),
            latitude: None,
            longitude: None,
            from_ecs: false,
            ..ClientProfile::default()
        };
        let res_cn = evaluate_and_select(
            &compiled.oracle,
            &compiled.raw.nodes,
            policy,
            &client_cn,
            "bench.sdns.example.com",
            "A",
            Some(&hyst),
            now,
            1_700_000_000,
        )
        .await
        .expect("cn select ok");
        assert_eq!(res_cn.answers.len(), 3);
        assert_eq!(res_cn.ttl, 120);
        assert!(
            res_cn
                .answers
                .iter()
                .all(|answer| answer.node_id.starts_with("node-cn-"))
        );

        // Mandatory fallback: even if all nodes are overloaded (>0.92), must still return an answer.
        let mut all_hot = build_bench_snapshot();
        all_hot.nodes = vec![test_node("node-hot", "203.0.113.99", "", "US", 99.0, false)];
        all_hot.policies = vec![SnapshotPolicy {
            id: 2,
            name: "AllHot".to_string(),
            scope_type: "all".to_string(),
            scope_domains: Vec::new(),
            strategy_type: "smart".to_string(),
            priority: 100,
            ttl: 30,
            max_answers: 1,
            is_default: true,
            fallback_strategy: "lowest_load".to_string(),
            fallback_node_ids: Vec::new(),
            jdm_json: String::new(),
            revision: 1,
        }];
        let comp_hot = CompiledSnapshot::from_envelope(all_hot);
        let res_hot = evaluate_and_select(
            &comp_hot.oracle,
            &comp_hot.raw.nodes,
            &comp_hot.policies[0],
            &client_us,
            "bench.sdns.example.com",
            "A",
            None,
            now,
            1_700_000_000,
        )
        .await
        .expect("fallback select ok");
        assert_eq!(res_hot.answers.len(), 1);
        assert_eq!(
            res_hot.answers[0].ip,
            IpAddr::V4(Ipv4Addr::new(203, 0, 113, 99))
        );
    }

    #[tokio::test]
    async fn visual_branch_routing_from_go_compiler() {
        let mut env = build_bench_snapshot();
        let policy = &mut env.policies[0];
        policy.jdm_json = include_str!("testdata/branch-routing.jdm.json").to_owned();
        policy.ttl = 45;
        env.nodes = [
            ("hk-1", "192.0.2.1", "hk-cn2"),
            ("hk-2", "192.0.2.2", "hk-cn2"),
            ("hk-3", "192.0.2.3", "hk-cn2"),
            ("us-cn2", "192.0.2.4", "us-cn2"),
            ("intl", "192.0.2.5", ""),
            ("pinned", "192.0.2.6", ""),
        ]
        .into_iter()
        .map(|(id, ip, tag)| {
            let mut node = test_node(id, ip, "", "", 20.0, false);
            if !tag.is_empty() {
                node.tags.push(SnapshotTag {
                    slug: tag.into(),
                    name: tag.into(),
                    effective_weight: 1.0,
                });
            }
            node
        })
        .collect();
        env.nodes[0].cpu_usage_percent = 80.0;
        env.nodes[1].bandwidth_mbps = 80.0;
        env.nodes[1].capacity_bandwidth_mbps = 100;
        env.nodes[2].active_connections = 80;
        env.nodes[2].capacity_connections = 100;
        env.nodes[4].ipv6 = "2001:db8::5".into();

        let mut compiled = CompiledSnapshot::from_envelope(env);
        let policy = &compiled.policies[0];
        let client = ClientProfile {
            client_ip: "223.5.5.5".into(),
            client_prefix: "223.5.5.0/24".into(),
            country_iso: "CN".into(),
            asn: 4134,
            asn_name: "CHINANET Network".into(),
            ..ClientProfile::default()
        };
        let now = Instant::now();
        let today = |hour, minute| {
            chrono::NaiveDate::from_ymd_opt(2026, 12, 3)
                .unwrap()
                .and_hms_opt(hour, minute, 0)
                .unwrap()
                .and_utc()
                .timestamp() as u64
        };
        let select = |nodes, qtype, time| {
            evaluate_and_select(
                &compiled.oracle,
                nodes,
                policy,
                &client,
                "bench.sdns.example.com",
                qtype,
                None,
                now,
                time,
            )
        };
        let main = select(&compiled.raw.nodes, "A", today(11, 59))
            .await
            .unwrap();
        assert_eq!(main.answers.len(), 3);
        assert_eq!(main.ttl, 60);
        let peak = select(&compiled.raw.nodes, "A", today(12, 0))
            .await
            .unwrap();
        assert_eq!(peak.answers[0].node_id, "us-cn2");
        assert_eq!(peak.ttl, 30);

        let mut nodes = compiled.raw.nodes.clone();
        nodes[0].cpu_usage_percent = 81.0;
        nodes[1].bandwidth_mbps = 81.0;
        nodes[2].active_connections = 81;
        let overflow = select(&nodes, "A", today(16, 0)).await.unwrap();
        assert_eq!(overflow.answers.len(), 1);
        assert_eq!(overflow.answers[0].node_id, "us-cn2");
        assert_eq!(overflow.ttl, 30);
        let mut drained = nodes.clone();
        drained[3].status = "offline".into();
        assert!(
            select(&drained, "A", today(16, 0))
                .await
                .unwrap()
                .answers
                .is_empty()
        );
        assert!(
            select(&drained, "AAAA", today(16, 0))
                .await
                .unwrap()
                .answers
                .is_empty()
        );
        compiled.raw.nodes = drained;

        let simulated = crate::engine::simulate_resolution(
            &compiled,
            &GeoLookup::empty(),
            crate::protocol::SimulateWsRequest {
                request_id: "alias".into(),
                domain: "bench.example.com".into(),
                qtype: "AAAA".into(),
                client_ip: "203.0.113.5".into(),
                policy_id: None,
                policy: None,
                at_unix: Some(today(16, 0)),
                has_ecs: Some(true),
            },
            0,
        )
        .await
        .unwrap();
        assert_eq!(simulated.domain, "bench.sdns.example.com");
        assert_eq!(simulated.qtype, "AAAA");
        assert_eq!(simulated.selection.record_type, "CNAME");
        assert_eq!(
            simulated.selection.cname_target.as_deref(),
            Some("abc.cdn.example.net")
        );
        assert_eq!(simulated.selection.ttl, 90);
        assert!(simulated.selection.candidates.is_empty());
        assert!(simulated.selection.answers.is_empty());

        let metrics = Arc::new(DnsMetrics::new());
        let handler = SmartDnsHandler::new(
            Arc::new(SnapshotStore::with_snapshot(compiled)),
            Arc::new(GeoLookup::empty()),
            Arc::new(PrefixRrl::new(1000, 2000)),
            Arc::new(HysteresisTracker::new(1024)),
            metrics.clone(),
        );
        let socket = UdpSocket::bind("127.0.0.1:0").await.unwrap();
        let addr = socket.local_addr().unwrap();
        let mut server = Server::new(handler);
        server.register_socket(socket);

        let name = "bench.sdns.example.com.";
        let exact = "203.0.113.4".parse().unwrap();
        let coarse = "203.0.113.0".parse().unwrap();
        let prefix = udp_query(addr, name, RecordType::A, Some((coarse, 24))).await;
        let subnet = prefix
            .edns
            .as_ref()
            .unwrap()
            .option(EdnsCode::Subnet)
            .unwrap();
        assert!(matches!(subnet, EdnsOption::Subnet(subnet) if subnet.scope_prefix() == 32));
        assert_eq!(prefix.answers[0].data.to_string(), "192.0.2.5");
        let cdn = "203.0.113.5".parse().unwrap();
        for kind in [
            RecordType::A,
            RecordType::AAAA,
            RecordType::CNAME,
            RecordType::HTTPS,
        ] {
            let reply = udp_query(addr, name, kind, Some((cdn, 32))).await;
            assert_eq!(reply.answers.len(), 1);
            assert!(matches!(reply.answers[0].data, RData::CNAME(_)));
            assert_eq!(reply.answers[0].data.to_string(), "abc.cdn.example.net.");
            assert_eq!(reply.answers[0].ttl, simulated.selection.ttl);
        }
        let apex = udp_query(addr, "sdns.example.com.", RecordType::A, Some((cdn, 32))).await;
        assert!(apex.answers.is_empty());
        let direct = udp_query(addr, name, RecordType::CNAME, Some((exact, 32))).await;
        assert_eq!(direct.metadata.response_code, ResponseCode::NoError);
        assert!(direct.answers.is_empty());
        let pinned = udp_query(addr, name, RecordType::A, Some((exact, 32))).await;
        assert_eq!(pinned.answers[0].data.to_string(), "192.0.2.6");
        let nodata = udp_query(addr, name, RecordType::AAAA, Some((exact, 32))).await;
        assert_eq!(nodata.metadata.response_code, ResponseCode::NoError);
        assert!(nodata.answers.is_empty());
        assert_eq!(nodata.authorities[0].ttl, 0);
        assert_eq!(metrics.cache_lookups.load(Ordering::Relaxed), 0);
        assert_eq!(metrics.cache_hits.load(Ordering::Relaxed), 0);
        server.shutdown_gracefully().await.unwrap();
    }

    #[test]
    fn offline_snapshot_disk_persistence() {
        let dir =
            std::env::temp_dir().join(format!("openflare-dns-snap-test-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let store1 = SnapshotStore::new(dir.to_str());
        let env: SnapshotEnvelope = build_bench_snapshot();
        store1.update_from_envelope(env);

        let store2 = SnapshotStore::new(dir.to_str());
        let loaded = store2.load();
        assert_eq!(loaded.raw.version, 1);
        assert_eq!(loaded.raw.delegation_domain, "sdns.example.com");
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn quality_oracle_4_tier_lookup() {
        let snap = CompactQualitySnapshot {
            entries: vec![
                CompactQualityEntry {
                    node_id: "n1".to_string(),
                    client_asn: 4134,
                    client_country: "CN".to_string(),
                    client_region: "SH".to_string(),
                    ip_family: "ipv4".to_string(),
                    level: "region".to_string(),
                    effective_rtt_ms: 12.0,
                    observed_rtt_ms: 12.0,
                    predicted_rtt_ms: 12.0,
                    rtt_p95_ms: 18.0,
                    p95_weight: 0.35,
                    dispersion_ms: 2.0,
                    loss_rate: 0.0,
                    confidence: 0.95,
                    quality_state: "healthy".to_string(),
                    explore_priority: 0.0,
                    geo_base_rtt_ms: 10.0,
                    geo_base_known: true,
                    source_tier: "real_region".to_string(),
                },
                CompactQualityEntry {
                    node_id: "n1".to_string(),
                    client_asn: 4134,
                    client_country: "CN".to_string(),
                    client_region: String::new(),
                    ip_family: "ipv4".to_string(),
                    level: "country".to_string(),
                    effective_rtt_ms: 25.0,
                    observed_rtt_ms: 25.0,
                    predicted_rtt_ms: 25.0,
                    rtt_p95_ms: 35.0,
                    p95_weight: 0.25,
                    dispersion_ms: 5.0,
                    loss_rate: 0.0,
                    confidence: 0.7,
                    quality_state: "healthy".to_string(),
                    explore_priority: 0.0,
                    geo_base_rtt_ms: 10.0,
                    geo_base_known: true,
                    source_tier: "asn_country".to_string(),
                },
            ],
            node_defaults: [(
                "n1".to_string(),
                crate::protocol::CompactNodePrior {
                    network_group: "edge".to_string(),
                    asn: 13335,
                    lat: Some(1.35),
                    lon: Some(103.8),
                    median_extra: 4.0,
                },
            )]
            .into_iter()
            .collect(),
            ..Default::default()
        };
        let oracle = SnapshotQualityOracle::from_snapshot(Some(&snap));
        use crate::quality::QualityOracle;

        // Tier 1: measured_region
        let q1 = oracle.evaluate_node(
            "n1",
            &ClientProfile {
                asn: 4134,
                country_iso: "CN".to_string(),
                region_code: "SH".to_string(),
                ip_family: "ipv4".to_string(),
                ..Default::default()
            },
        );
        assert_eq!(q1.source_tier, "measured_region");
        assert!((q1.effective_rtt_ms - 12.0).abs() < 1e-6);

        // Tier 2: measured_country (same ASN/country, different region)
        let q2 = oracle.evaluate_node(
            "n1",
            &ClientProfile {
                asn: 4134,
                country_iso: "CN".to_string(),
                region_code: "BJ".to_string(),
                ip_family: "ipv4".to_string(),
                ..Default::default()
            },
        );
        assert_eq!(q2.source_tier, "measured_country");
        assert!((q2.effective_rtt_ms - 25.0).abs() < 1e-6);

        // Tier 3: inferred country any-ASN fallback (keeps highest-confidence CN entry: 12.0 ms)
        // and clears direct-only p95_weight / explore_priority.
        let q3 = oracle.evaluate_node(
            "n1",
            &ClientProfile {
                asn: 9999,
                country_iso: "CN".to_string(),
                region_code: String::new(),
                ip_family: "ipv4".to_string(),
                ..Default::default()
            },
        );
        assert_eq!(q3.source_tier, "inferred");
        assert!(q3.quality_score > 0.0);
        assert!((q3.effective_rtt_ms - 12.0).abs() < 1e-6);
        assert!((q3.p95_weight - 0.0).abs() < 1e-6);
        assert!((q3.explore_priority - 0.0).abs() < 1e-6);

        // Tier 4: geo_prior when no matching country/ASN entry exists
        let q4 = oracle.evaluate_node(
            "n1",
            &ClientProfile {
                asn: 9999,
                country_iso: "JP".to_string(),
                region_code: String::new(),
                ip_family: "ipv4".to_string(),
                latitude: Some(35.68),
                longitude: Some(139.69),
                ..Default::default()
            },
        );
        assert_eq!(q4.source_tier, "geo_prior");
        assert!(q4.effective_rtt_ms > 5.0);
    }

    async fn udp_query(
        addr: std::net::SocketAddr,
        qname: &str,
        qtype: RecordType,
        ecs: Option<(IpAddr, u8)>,
    ) -> Message {
        let mut msg = Message::new(4242, MessageType::Query, OpCode::Query);
        msg.add_query(Query::query(Name::from_str(qname).unwrap(), qtype));
        if let Some((ip, src_len)) = ecs {
            let mut edns = Edns::new();
            edns.set_max_payload(1232);
            edns.options_mut()
                .insert(EdnsOption::Subnet(ClientSubnet::new(ip, src_len, 0)));
            msg.set_edns(edns);
        }
        let mut wire = Vec::new();
        msg.emit(&mut BinEncoder::new(&mut wire)).unwrap();

        let sock = UdpSocket::bind("127.0.0.1:0").await.unwrap();
        sock.connect(addr).await.unwrap();
        sock.send(&wire).await.unwrap();
        let mut buf = [0u8; 2048];
        let n = tokio::time::timeout(Duration::from_secs(2), sock.recv(&mut buf))
            .await
            .expect("recv timeout")
            .expect("recv ok");
        Message::from_bytes(&buf[..n]).expect("valid DNS reply")
    }

    #[tokio::test]
    async fn udp_server_a_aaaa_ecs_ns_soa_refused_and_cache() {
        let mut env = build_bench_snapshot();
        env.nodes[0].ipv6 = "2001:db8:1::10".to_string();
        let compiled = CompiledSnapshot::from_envelope(env);
        let store = Arc::new(SnapshotStore::with_snapshot(compiled));
        let geo = Arc::new(GeoLookup::empty());
        let rrl = Arc::new(PrefixRrl::new(1000, 2000));
        let hysteresis = Arc::new(HysteresisTracker::new(1024));
        let metrics = Arc::new(DnsMetrics::new());

        let handler = SmartDnsHandler::new(store.clone(), geo, rrl, hysteresis, metrics.clone());
        let sock = UdpSocket::bind("127.0.0.1:0").await.unwrap();
        let addr = sock.local_addr().unwrap();
        let mut server = Server::new(handler);
        server.register_socket(sock);

        // 1. A query with IPv4 ECS -> replies with /24 scope_prefix
        let reply_a = udp_query(
            addr,
            "bench.sdns.example.com.",
            RecordType::A,
            Some((IpAddr::V4(Ipv4Addr::new(198, 51, 100, 7)), 24)),
        )
        .await;
        assert_eq!(reply_a.metadata.response_code, ResponseCode::NoError);
        assert_eq!(reply_a.answers.len(), 1);
        let EdnsOption::Subnet(ecs_a) = reply_a
            .edns
            .as_ref()
            .expect("edns in reply")
            .option(EdnsCode::Subnet)
            .expect("ecs option in reply")
        else {
            panic!("expected Subnet option");
        };
        assert_eq!(ecs_a.scope_prefix(), 24);

        // 2. Second query with same /24 prefix hits L1 AnswerCache
        let reply_a2 = udp_query(
            addr,
            "bench.sdns.example.com.",
            RecordType::A,
            Some((IpAddr::V4(Ipv4Addr::new(198, 51, 100, 99)), 24)),
        )
        .await;
        assert_eq!(reply_a2.answers.len(), 1);
        assert_eq!(metrics.cache_hits.load(Ordering::Relaxed), 1);

        // 3. AAAA query with IPv6 ECS -> replies with /48 scope_prefix
        let reply_aaaa = udp_query(
            addr,
            "bench.sdns.example.com.",
            RecordType::AAAA,
            Some((
                IpAddr::V6(Ipv6Addr::new(0x2001, 0xdb8, 0xabcd, 1, 0, 0, 0, 1)),
                56,
            )),
        )
        .await;
        assert_eq!(reply_aaaa.metadata.response_code, ResponseCode::NoError);
        assert!(matches!(reply_aaaa.answers[0].data, RData::AAAA(_)));
        let EdnsOption::Subnet(ecs_v6) = reply_aaaa
            .edns
            .as_ref()
            .unwrap()
            .option(EdnsCode::Subnet)
            .unwrap()
        else {
            panic!("expected v6 Subnet");
        };
        assert_eq!(ecs_v6.scope_prefix(), 48);

        // 4. NS & SOA queries
        let reply_ns = udp_query(addr, "sdns.example.com.", RecordType::NS, None).await;
        assert_eq!(reply_ns.metadata.response_code, ResponseCode::NoError);
        assert_eq!(reply_ns.answers.len(), 1);

        let reply_soa = udp_query(addr, "sdns.example.com.", RecordType::SOA, None).await;
        assert_eq!(reply_soa.metadata.response_code, ResponseCode::NoError);
        assert!(matches!(reply_soa.answers[0].data, RData::SOA(_)));

        // 5. Out-of-zone query -> REFUSED
        let reply_refused = udp_query(addr, "outside.invalid.", RecordType::A, None).await;
        assert_eq!(reply_refused.metadata.response_code, ResponseCode::Refused);

        // A restarted controller can publish different contents under the same version.
        let mut replacement = build_bench_snapshot();
        replacement.etag = "replacement".into();
        for node in &mut replacement.nodes {
            node.ipv4 = "192.0.2.42".into();
        }
        store.update_from_envelope(replacement);
        let updated = udp_query(
            addr,
            "bench.sdns.example.com.",
            RecordType::A,
            Some((IpAddr::V4(Ipv4Addr::new(198, 51, 100, 7)), 24)),
        )
        .await;
        assert_eq!(updated.answers[0].data.to_string(), "192.0.2.42");
        assert_eq!(metrics.cache_hits.load(Ordering::Relaxed), 1);

        // A mixed fleet still has four physical nodes and one capacity per node.
        let mut mixed = build_bench_snapshot();
        mixed.etag = "mixed".into();
        mixed.policies[0].jdm_json.clear();
        mixed.policies[0].max_answers = 4;
        mixed.nodes = vec![
            test_node("one", "192.0.2.1", "2001:db8::1", "", 20.0, false),
            test_node("two", "192.0.2.2", "2001:db8::2", "", 20.0, false),
            test_node("three", "192.0.2.3", "", "", 20.0, false),
            test_node("four", "192.0.2.4", "", "", 20.0, false),
        ];
        store.update_from_envelope(mixed);
        let name = "bench.sdns.example.com.";
        for (kind, count) in [(RecordType::A, 4), (RecordType::AAAA, 2)] {
            let reply = udp_query(addr, name, kind, None).await;
            assert_eq!(reply.answers.len(), count);
            assert!(reply.answers.iter().all(|rr| rr.data.record_type() == kind));
        }

        server.shutdown_gracefully().await.unwrap();
    }

    #[test]
    fn token_file_identity_and_ready_file_lifecycle() {
        use crate::config::{DNS_VERSION, ServeArgs};
        use crate::control::{
            BootstrapToken, PersistedIdentity, load_saved_identity, resolve_bootstrap_token,
            save_identity,
        };
        use crate::server::write_ready_file;

        let dir =
            std::env::temp_dir().join(format!("openflare-dns-state-test-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).unwrap();

        let tok_file = dir.join("bootstrap-token");
        std::fs::write(&tok_file, "  secret-token-value\n").unwrap();

        let mut args = ServeArgs {
            controller_url: "https://panel.example.com".to_string(),
            token: None,
            discovery_token: None,
            token_file: Some(tok_file.to_string_lossy().to_string()),
            token_type: "discovery".to_string(),
            instance_id: None,
            name: "test".to_string(),
            listen: "127.0.0.1:5353".to_string(),
            public_addr: String::new(),
            geoip_dir: String::new(),
            cache_dir: dir.to_string_lossy().to_string(),
            workers: 1,
            rrl_qps: 1000,
            rrl_burst: 2000,
            snapshot_interval_secs: 10,
        };
        assert_eq!(
            resolve_bootstrap_token(&args).unwrap(),
            BootstrapToken::Discovery("secret-token-value".to_string())
        );

        args.token_type = "instance".to_string();
        assert_eq!(
            resolve_bootstrap_token(&args).unwrap(),
            BootstrapToken::Instance("secret-token-value".to_string())
        );

        args.token_type = "invalid".to_string();
        assert!(resolve_bootstrap_token(&args).is_err());

        let id = PersistedIdentity {
            instance_id: "dns-abc123".to_string(),
            access_token: "tok-xyz".to_string(),
        };
        save_identity(&args.cache_dir, &id).unwrap();
        assert_eq!(load_saved_identity(&args.cache_dir), Some(id));

        let ready_path = dir.join("ready.json");
        {
            let guard = write_ready_file(&args.cache_dir, "127.0.0.1:5353".parse().unwrap())
                .unwrap()
                .unwrap();
            assert_eq!(guard.path(), ready_path.as_path());
            let body = std::fs::read_to_string(&ready_path).unwrap();
            assert!(body.contains(DNS_VERSION));
            assert!(body.contains(&std::process::id().to_string()));
        }
        assert!(!ready_path.exists());

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn p95_weight_tail_penalty_and_ecs_only_exploration() {
        let mut env = build_bench_snapshot();
        env.nodes = vec![
            test_node("hk-a", "203.0.113.1", "", "CN", 20.0, false),
            test_node("jp-b", "203.0.113.2", "", "JP", 20.0, false),
            test_node("us-d", "203.0.113.4", "", "US", 20.0, false),
        ];
        for n in &mut env.nodes {
            n.geo_latitude = None;
            n.geo_longitude = None;
        }
        env.policies = vec![SnapshotPolicy {
            id: 10,
            name: "SmartP95".to_string(),
            scope_type: "all".to_string(),
            scope_domains: Vec::new(),
            strategy_type: "smart".to_string(),
            priority: 100,
            ttl: 60,
            max_answers: 1,
            is_default: true,
            fallback_strategy: "lowest_load".to_string(),
            fallback_node_ids: Vec::new(),
            jdm_json: String::new(),
            revision: 1,
        }];
        env.quality = Some(CompactQualitySnapshot {
            entries: vec![
                CompactQualityEntry {
                    node_id: "hk-a".to_string(),
                    client_asn: 9808,
                    client_country: "CN".to_string(),
                    client_region: String::new(),
                    ip_family: "ipv4".to_string(),
                    level: "country".to_string(),
                    effective_rtt_ms: 30.0,
                    observed_rtt_ms: 30.0,
                    predicted_rtt_ms: 30.0,
                    rtt_p95_ms: 220.0,
                    p95_weight: 0.35,
                    dispersion_ms: 0.0,
                    loss_rate: 0.0,
                    confidence: 0.9,
                    quality_state: "healthy".to_string(),
                    explore_priority: 0.0,
                    geo_base_rtt_ms: 0.0,
                    geo_base_known: false,
                    source_tier: "measured_country".to_string(),
                },
                CompactQualityEntry {
                    node_id: "jp-b".to_string(),
                    client_asn: 9808,
                    client_country: "CN".to_string(),
                    client_region: String::new(),
                    ip_family: "ipv4".to_string(),
                    level: "country".to_string(),
                    effective_rtt_ms: 65.0,
                    observed_rtt_ms: 65.0,
                    predicted_rtt_ms: 65.0,
                    rtt_p95_ms: 80.0,
                    p95_weight: 0.35,
                    dispersion_ms: 0.0,
                    loss_rate: 0.0,
                    confidence: 0.9,
                    quality_state: "healthy".to_string(),
                    explore_priority: 0.0,
                    geo_base_rtt_ms: 0.0,
                    geo_base_known: false,
                    source_tier: "measured_country".to_string(),
                },
            ],
            ..Default::default()
        });

        let compiled = CompiledSnapshot::from_envelope(env.clone());
        let policy = &compiled.policies[0];
        let mut client = ClientProfile {
            client_ip: "113.108.1.1".to_string(),
            client_prefix: "113.108.1.0/24".to_string(),
            asn: 9808,
            country_iso: "CN".to_string(),
            region_code: String::new(),
            ip_family: "ipv4".to_string(),
            latitude: None,
            longitude: None,
            from_ecs: false,
            ..ClientProfile::default()
        };
        let now = Instant::now();
        let res_p95 = evaluate_and_select(
            &compiled.oracle,
            &compiled.raw.nodes,
            policy,
            &client,
            "app.example.com",
            "A",
            None,
            now,
            1_700_000_000,
        )
        .await
        .expect("select ok");
        assert_eq!(res_p95.answers[0].node_id, "jp-b");

        // Now mark hk-a stale with high explore_priority and verify ECS-only exploration.
        let mut exp_env = env;
        exp_env.quality = Some(CompactQualitySnapshot {
            entries: vec![
                CompactQualityEntry {
                    node_id: "hk-a".to_string(),
                    client_asn: 9808,
                    client_country: "CN".to_string(),
                    client_region: String::new(),
                    ip_family: "ipv4".to_string(),
                    level: "country".to_string(),
                    effective_rtt_ms: 180.0,
                    observed_rtt_ms: 180.0,
                    predicted_rtt_ms: 30.0,
                    rtt_p95_ms: 210.0,
                    p95_weight: 0.25,
                    dispersion_ms: 0.0,
                    loss_rate: 0.0,
                    confidence: 0.2,
                    quality_state: "stale".to_string(),
                    explore_priority: 0.9,
                    geo_base_rtt_ms: 0.0,
                    geo_base_known: false,
                    source_tier: "measured_country".to_string(),
                },
                CompactQualityEntry {
                    node_id: "jp-b".to_string(),
                    client_asn: 9808,
                    client_country: "CN".to_string(),
                    client_region: String::new(),
                    ip_family: "ipv4".to_string(),
                    level: "country".to_string(),
                    effective_rtt_ms: 65.0,
                    observed_rtt_ms: 65.0,
                    predicted_rtt_ms: 65.0,
                    rtt_p95_ms: 80.0,
                    p95_weight: 0.35,
                    dispersion_ms: 0.0,
                    loss_rate: 0.0,
                    confidence: 0.9,
                    quality_state: "healthy".to_string(),
                    explore_priority: 0.0,
                    geo_base_rtt_ms: 0.0,
                    geo_base_known: false,
                    source_tier: "measured_country".to_string(),
                },
                CompactQualityEntry {
                    node_id: "us-d".to_string(),
                    client_asn: 9808,
                    client_country: "CN".to_string(),
                    client_region: String::new(),
                    ip_family: "ipv4".to_string(),
                    level: "country".to_string(),
                    effective_rtt_ms: 220.0,
                    observed_rtt_ms: 220.0,
                    predicted_rtt_ms: 210.0,
                    rtt_p95_ms: 250.0,
                    p95_weight: 0.35,
                    dispersion_ms: 0.0,
                    loss_rate: 0.0,
                    confidence: 0.8,
                    quality_state: "healthy".to_string(),
                    explore_priority: 0.0,
                    geo_base_rtt_ms: 0.0,
                    geo_base_known: false,
                    source_tier: "measured_country".to_string(),
                },
            ],
            ..Default::default()
        });
        let exp_compiled = CompiledSnapshot::from_envelope(exp_env);
        let hyst = HysteresisTracker::new(1024);

        // Without ECS: never explores.
        for i in 0..500u32 {
            client.from_ecs = false;
            client.client_prefix = format!("113.{}.{}.0/24", (i / 250) + 1, i % 250);
            let out = evaluate_and_select(
                &exp_compiled.oracle,
                &exp_compiled.raw.nodes,
                &exp_compiled.policies[0],
                &client,
                "app.example.com",
                "A",
                Some(&hyst),
                now,
                1_700_000_000,
            )
            .await
            .expect("select ok");
            assert!(!out.exploration_used);
            assert_eq!(out.answers[0].node_id, "jp-b");
        }

        // With ECS: explores hk-a for a small budget, clamps TTL <= 25, skips hysteresis.
        let hyst_ecs = HysteresisTracker::new(1024);
        let mut explored = 0usize;
        let mut explored_prefix = String::new();
        for i in 0..500u32 {
            client.from_ecs = true;
            client.client_prefix = format!("113.{}.{}.0/24", (i / 250) + 1, i % 250);
            let out = evaluate_and_select(
                &exp_compiled.oracle,
                &exp_compiled.raw.nodes,
                &exp_compiled.policies[0],
                &client,
                "app.example.com",
                "A",
                Some(&hyst_ecs),
                now,
                1_700_000_000,
            )
            .await
            .expect("select ok");
            if out.exploration_used {
                explored += 1;
                explored_prefix = client.client_prefix.clone();
                assert_eq!(out.answers[0].node_id, "hk-a");
                assert!(out.ttl <= 25);
            } else {
                assert_eq!(out.answers[0].node_id, "jp-b");
            }
        }
        assert!(explored > 0 && explored < 30, "explored={explored}");
        assert_eq!(hyst_ecs.get(&format!("10:{explored_prefix}:A"), now), None);
    }

    #[tokio::test]
    async fn simulate_resolution_returns_trace_policy_override_and_errors() {
        let mut policy = SnapshotPolicy {
            id: 42,
            name: "Visual Branch Policy".to_string(),
            scope_type: "all".to_string(),
            scope_domains: vec![],
            strategy_type: "custom".to_string(),
            priority: 1,
            ttl: 45,
            max_answers: 2,
            is_default: true,
            fallback_strategy: "smart".to_string(),
            fallback_node_ids: vec![],
            jdm_json: include_str!("testdata/branch-routing.jdm.json").to_owned(),
            revision: 1,
        };
        let mut hk = test_node("hk-1", "192.0.2.1", "", "HK", 10.0, false);
        hk.ipv6_issue = "ipv6_not_listening".into();
        hk.tags.push(SnapshotTag {
            slug: "hk-cn2".to_string(),
            name: "HK CN2".to_string(),
            effective_weight: 1.0,
        });
        let env = SnapshotEnvelope {
            version: 1,
            etag: "v1".to_string(),
            generated_at: String::new(),
            delegation_domain: "sdns.example.com".to_string(),
            ns_hosts: vec!["ns1.example.com".to_string()],
            default_ttl: 60,
            nodes: vec![
                hk,
                test_node("intl", "192.0.2.5", "2001:db8::5", "US", 20.0, false),
                test_node("pinned", "192.0.2.6", "", "SG", 5.0, false),
            ],
            policies: vec![policy.clone()],
            domain_routes: vec![],
            quality: None,
        };
        let snap = crate::snapshot::CompiledSnapshot::from_envelope(env);
        let geo = GeoLookup::empty();

        // Pinned IP matches the branch rule and populates node/condition traces.
        let ok = crate::engine::simulate_resolution(
            &snap,
            &geo,
            crate::protocol::SimulateWsRequest {
                at_unix: None,
                request_id: "req-1".to_string(),
                domain: "app.example.com".to_string(),
                qtype: "A".to_string(),
                client_ip: "203.0.113.4".to_string(),
                policy_id: None,
                has_ecs: None,
                policy: None,
            },
            1_700_000_000,
        )
        .await
        .expect("simulate ok");
        assert_eq!(ok.domain, "app.example.com");
        assert_eq!(ok.qtype, "A");
        assert_eq!(ok.client.client_prefix, "203.0.113.0/24");
        assert_eq!(ok.selection.policy_id, 42);
        assert_eq!(ok.selection.answers.len(), 1);
        assert_eq!(ok.selection.answers[0].node_id, "pinned");
        assert!(!ok.selection.matched_nodes.is_empty());
        assert!(!ok.selection.matched_conditions.is_empty());
        assert!(ok.selection.candidates.iter().any(|c| c.node_id == "pinned" && c.selected));
        assert!(ok.selection.candidates.iter().any(|c| c.node_id == "hk-1" && !c.eligible));

        // Explicit policy override works even when the policy is not part of the snapshot.
        policy.id = 99;
        policy.name = "Override Policy".to_string();
        policy.strategy_type = "smart".to_string();
        policy.jdm_json.clear();
        let override_res = crate::engine::simulate_resolution(
            &snap,
            &geo,
            crate::protocol::SimulateWsRequest {
                at_unix: None,
                request_id: "req-2".to_string(),
                domain: "app.example.com".to_string(),
                qtype: "AAAA".to_string(),
                client_ip: "2001:db8::1".to_string(),
                policy_id: Some(99),
                has_ecs: Some(true),
                policy: Some(policy),
            },
            1_700_000_000,
        )
        .await
        .expect("override ok");
        let candidates = &override_res.selection.candidates;
        assert!(candidates.iter().any(|c| {
            c.node_id == "hk-1" && c.exclusion_reason == "ipv6_not_listening"
        }));
        assert!(candidates.iter().any(|c| {
            c.node_id == "pinned" && c.exclusion_reason == "missing_aaaa"
        }));
        assert_eq!(override_res.selection.policy_id, 99);
        assert_eq!(override_res.selection.answers[0].node_id, "intl");
        assert_eq!(override_res.client.client_prefix, "2001:db8:0::/48");

        // Validation and missing-policy errors preserve status codes.
        let bad_qtype = crate::engine::simulate_resolution(
            &snap,
            &geo,
            crate::protocol::SimulateWsRequest {
                at_unix: None,
                request_id: "req-3".to_string(),
                domain: "app.example.com".to_string(),
                qtype: "TXT".to_string(),
                client_ip: "203.0.113.4".to_string(),
                policy_id: None,
                has_ecs: None,
                policy: None,
            },
            1_700_000_000,
        )
        .await
        .unwrap_err();
        assert_eq!(bad_qtype.status, 400);

        let missing_policy = crate::engine::simulate_resolution(
            &snap,
            &geo,
            crate::protocol::SimulateWsRequest {
                at_unix: None,
                request_id: "req-4".to_string(),
                domain: "app.example.com".to_string(),
                qtype: "A".to_string(),
                client_ip: "203.0.113.4".to_string(),
                policy_id: Some(777),
                has_ecs: None,
                policy: None,
            },
            1_700_000_000,
        )
        .await
        .unwrap_err();
        assert_eq!(missing_policy.status, 404);

        let mut broken_policy = policy_override_fixture();
        broken_policy.jdm_json = "{not-json".to_string();
        let bad_jdm = crate::engine::simulate_resolution(
            &snap,
            &geo,
            crate::protocol::SimulateWsRequest {
                at_unix: None,
                request_id: "req-5".to_string(),
                domain: "app.example.com".to_string(),
                qtype: "A".to_string(),
                client_ip: "203.0.113.4".to_string(),
                policy_id: Some(broken_policy.id),
                has_ecs: None,
                policy: Some(broken_policy),
            },
            1_700_000_000,
        )
        .await
        .unwrap_err();
        assert_eq!(bad_jdm.status, 400);
    }

    fn policy_override_fixture() -> SnapshotPolicy {
        SnapshotPolicy {
            id: 100,
            name: "Broken".to_string(),
            scope_type: "all".to_string(),
            scope_domains: vec![],
            strategy_type: "smart".to_string(),
            priority: 1,
            ttl: 60,
            max_answers: 1,
            is_default: false,
            fallback_strategy: "smart".to_string(),
            fallback_node_ids: vec![],
            jdm_json: String::new(),
            revision: 1,
        }
    }
}
