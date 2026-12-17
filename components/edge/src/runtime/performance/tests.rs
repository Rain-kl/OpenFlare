use super::super::{Cache, Compression};
use super::*;
use pingora::upstreams::peer::HttpPeer;
use std::net::{IpAddr, Ipv4Addr, SocketAddr};
use std::time::Duration;

fn make_req(method: &str, uri: &str, headers: &[(&str, &str)]) -> RequestHeader {
    let mut req = RequestHeader::build(method, uri.as_bytes(), None).unwrap();
    for (name, value) in headers {
        req.append_header((*name).to_owned(), (*value).to_owned())
            .unwrap();
    }
    req
}

fn make_resp(status: u16, headers: &[(&str, &str)]) -> ResponseHeader {
    let mut resp = ResponseHeader::build(status, None).unwrap();
    for (name, value) in headers {
        resp.append_header((*name).to_owned(), (*value).to_owned())
            .unwrap();
    }
    resp
}

fn parse_site(value: serde_json::Value) -> SitePerformance {
    serde_json::from_value(value).unwrap()
}

fn test_peer() -> HttpPeer {
    HttpPeer::new(
        SocketAddr::new(IpAddr::V4(Ipv4Addr::LOCALHOST), 8080),
        false,
        "origin.test".into(),
    )
}

#[test]
fn serde_and_root_validation() {
    let empty = parse_site(serde_json::json!({ "gzip_enabled": true }));
    assert!(!empty.has_rules());
    empty.validate().unwrap();
    assert!(serde_json::to_value(&empty).unwrap().get("rules").is_none());

    let site = parse_site(serde_json::json!({
        "gzip_enabled": true,
        "read_timeout": 30,
        "rules": [
            {
                "phase": "request",
                "match": { "method": "POST", "path_prefix": "/v1/" },
                "settings": { "response_header_timeout": 180, "write_timeout": 60, "cache_bypass": false }
            },
            {
                "phase": "response",
                "match": { "content_type": "text/event-stream", "status": 200 },
                "settings": {
                    "gzip_enabled": false,
                    "gzip_min_length": 0,
                    "response_body_timeout": 0,
                    "downstream_write_timeout": 0,
                    "cache_no_store": false,
                    "flush_immediately": false
                }
            }
        ]
    }));
    assert!(site.has_rules());
    site.validate().unwrap();
    let decoded: SitePerformance =
        serde_json::from_str(&serde_json::to_string(&site).unwrap()).unwrap();
    assert_eq!(decoded, site);
    assert_eq!(decoded.rules[0].settings.cache_bypass, Some(false));
    assert_eq!(decoded.rules[1].settings.gzip_enabled, Some(false));
    assert_eq!(decoded.rules[1].settings.gzip_min_length, Some(0));
    assert_eq!(decoded.rules[1].settings.response_body_timeout, Some(0));
    assert_eq!(decoded.rules[1].settings.downstream_write_timeout, Some(0));
    assert_eq!(decoded.rules[1].settings.cache_no_store, Some(false));
    assert_eq!(decoded.rules[1].settings.flush_immediately, Some(false));

    for bad_json in [
        serde_json::json!({ "unknown_site_field": 1 }),
        serde_json::json!({
            "rules": [{ "phase": "upstream", "match": { "path": "/a" }, "settings": { "gzip_enabled": false } }]
        }),
        serde_json::json!({
            "rules": [{ "phase": "request", "match": { "path": "/a" }, "settings": { "gzip_enabled": false }, "priority": 1 }]
        }),
        serde_json::json!({
            "rules": [{ "phase": "request", "match": { "query": "a=1" }, "settings": { "gzip_enabled": false } }]
        }),
    ] {
        assert!(
            serde_json::from_value::<SitePerformance>(bad_json.clone()).is_err(),
            "expected serde error for {bad_json}"
        );
    }

    // Rule-only conditional parameters must be rejected at site root.
    for root_only in [
        serde_json::json!({ "response_header_timeout": 180 }),
        serde_json::json!({ "response_body_timeout": 90 }),
        serde_json::json!({ "downstream_write_timeout": 60 }),
        serde_json::json!({ "cache_bypass": true }),
        serde_json::json!({ "cache_no_store": true }),
        serde_json::json!({ "upstream_identity": true }),
        serde_json::json!({ "flush_immediately": true }),
    ] {
        let parsed = parse_site(root_only.clone());
        assert!(
            parsed.validate().is_err(),
            "expected root validation rejection for {root_only}"
        );
    }
}

#[test]
fn rule_validation_and_phase_boundaries() {
    let make_rules = |n: usize| -> Vec<serde_json::Value> {
        (0..n)
            .map(|i| {
                serde_json::json!({
                    "phase": "request",
                    "match": { "path": format!("/r/{i}") },
                    "settings": { "cache_bypass": true }
                })
            })
            .collect()
    };
    assert!(parse_site(serde_json::json!({ "rules": make_rules(32) }))
        .validate()
        .is_ok());
    assert!(parse_site(serde_json::json!({ "rules": make_rules(33) }))
        .validate()
        .is_err());

    for status in [200, 599] {
        let valid_resp = parse_site(serde_json::json!({
            "rules": [{
                "phase": "response",
                "match": { "status": status, "content_type": "text/*" },
                "settings": {
                    "gzip_enabled": false,
                    "gzip_level": 9,
                    "gzip_min_length": 0,
                    "response_body_timeout": 90,
                    "downstream_write_timeout": 60,
                    "cache_no_store": true,
                    "flush_immediately": true
                }
            }]
        }));
        assert!(valid_resp.validate().is_ok());
    }

    let valid_req = parse_site(serde_json::json!({
        "rules": [{
            "phase": "request",
            "match": {
                "method": "POST",
                "path_prefix": "/v1/",
                "header_name": "Accept",
                "header_value": "text/event-stream"
            },
            "settings": {
                "response_header_timeout": 180,
                "response_body_timeout": 90,
                "downstream_write_timeout": 60,
                "cache_bypass": true,
                "cache_no_store": true,
                "upstream_identity": true,
                "flush_immediately": true,
                "write_timeout": 60,
                "read_timeout": 30
            }
        }]
    }));
    assert!(valid_req.validate().is_ok());

    let long_value = "a".repeat(1025);
    for invalid in [
        serde_json::json!({ "rules": [{ "phase": "request", "match": {}, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "path": "/a" }, "settings": {} }] }),
        serde_json::json!({ "rules": [{
            "phase": "request",
            "match": { "path": "/a" },
            "settings": {
                "cache_bypass": true,
                "rules": [{ "phase": "request", "match": { "path": "/b" }, "settings": { "cache_bypass": false } }]
            }
        }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "path": "/a", "path_prefix": "/a" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "path": "no-leading-slash" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "path": "/a?q=1" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "path_prefix": "/a#frag" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "path_prefix": "/a b" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "path": "/a\tb" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "path": "   " }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "method": "post" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "method": "BAD METHOD" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "header_name": "X-Test" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "header_value": "1" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "header_name": "bad header", "header_value": "1" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "header_name": "X-Test", "header_value": "   " }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "header_name": "X-Test", "header_value": long_value }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "status": 200 }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "content_type": "text/event-stream" }, "settings": { "cache_bypass": true } }] }),
        serde_json::json!({ "rules": [{ "phase": "response", "match": { "status": 199 }, "settings": { "gzip_enabled": false } }] }),
        serde_json::json!({ "rules": [{ "phase": "response", "match": { "status": 600 }, "settings": { "gzip_enabled": false } }] }),
        serde_json::json!({ "rules": [{ "phase": "response", "match": { "content_type": "text" }, "settings": { "gzip_enabled": false } }] }),
        serde_json::json!({ "rules": [{ "phase": "response", "match": { "content_type": "*/*" }, "settings": { "gzip_enabled": false } }] }),
        serde_json::json!({ "rules": [{ "phase": "response", "match": { "content_type": "*/json" }, "settings": { "gzip_enabled": false } }] }),
        serde_json::json!({ "rules": [{ "phase": "response", "match": { "content_type": "text/ev*" }, "settings": { "gzip_enabled": false } }] }),
        serde_json::json!({ "rules": [{ "phase": "response", "match": { "content_type": "text/event-stream; charset=utf-8" }, "settings": { "gzip_enabled": false } }] }),
        serde_json::json!({ "rules": [{ "phase": "request", "match": { "path": "/a" }, "settings": { "response_header_timeout": 86401 } }] }),
        serde_json::json!({ "rules": [{ "phase": "response", "match": { "status": 200 }, "settings": { "gzip_level": 0 } }] }),
    ] {
        assert!(
            parse_site(invalid.clone()).validate().is_err(),
            "expected validation failure for {invalid}"
        );
    }

    for request_only in [
        serde_json::json!({ "response_header_timeout": 180 }),
        serde_json::json!({ "cache_bypass": true }),
        serde_json::json!({ "upstream_identity": true }),
        serde_json::json!({ "write_timeout": 60 }),
        serde_json::json!({ "read_timeout": 60 }),
        serde_json::json!({ "connection_timeout": 5 }),
        serde_json::json!({ "total_connection_timeout": 10 }),
        serde_json::json!({ "idle_timeout": 30 }),
        serde_json::json!({ "max_retries": 2 }),
        serde_json::json!({ "verify_cert": true }),
        serde_json::json!({ "verify_hostname": true }),
        serde_json::json!({ "upstream_alpn": "h2" }),
        serde_json::json!({ "cache_distributed_enabled": false }),
        serde_json::json!({ "cache_max_object_mib": 8 }),
        serde_json::json!({ "cache_lock_wait_timeout": 5 }),
        serde_json::json!({ "cache_max_lock_retries": 2 }),
    ] {
        let parsed = parse_site(serde_json::json!({
            "rules": [{
                "phase": "response",
                "match": { "content_type": "text/event-stream" },
                "settings": request_only
            }]
        }));
        assert!(
            parsed.validate().is_err(),
            "expected response phase rejection for {request_only}"
        );
    }
}

#[test]
fn and_conditions_query_and_headers() {
    let site = parse_site(serde_json::json!({
        "rules": [
            {
                "phase": "request",
                "match": {
                    "method": "POST",
                    "path": "/v1/chat/completions",
                    "header_name": "X-Stream-Mode",
                    "header_value": "sse"
                },
                "settings": { "response_header_timeout": 180 }
            },
            {
                "phase": "response",
                "match": {
                    "method": "POST",
                    "path_prefix": "/v1/",
                    "header_name": "X-Stream-Mode",
                    "header_value": "sse",
                    "status": 200,
                    "content_type": "text/event-stream"
                },
                "settings": { "flush_immediately": true }
            }
        ]
    }));
    site.validate().unwrap();

    let matching_req = make_req(
        "POST",
        "/v1/chat/completions?stream=true&model=gpt",
        &[("x-stream-mode", "other"), ("X-STREAM-MODE", "sse")],
    );
    let matching_resp = make_resp(200, &[("Content-Type", "text/event-stream; charset=utf-8")]);
    let req_eff = site.request_settings(&matching_req);
    assert_eq!(req_eff.response_header_timeout, Some(180));
    assert_eq!(
        req_eff
            .response_settings(&matching_req, &matching_resp)
            .flush_immediately,
        Some(true)
    );

    for bad_req in [
        make_req(
            "GET",
            "/v1/chat/completions?stream=true",
            &[("x-stream-mode", "sse")],
        ),
        make_req("POST", "/v2/chat/completions", &[("x-stream-mode", "sse")]),
        make_req("POST", "/v1/chat/completions", &[("x-stream-mode", "json")]),
        make_req("POST", "/v1/chat/completions", &[]),
    ] {
        assert_eq!(
            site.request_settings(&bad_req).response_header_timeout,
            None
        );
        assert_eq!(
            site.request_settings(&bad_req)
                .response_settings(&bad_req, &matching_resp)
                .flush_immediately,
            None
        );
    }

    let subpath_req = make_req(
        "POST",
        "/v1/chat/completions/extra",
        &[("x-stream-mode", "sse")],
    );
    assert_eq!(
        site.request_settings(&subpath_req).response_header_timeout,
        None
    );
    assert_eq!(
        site.request_settings(&subpath_req)
            .response_settings(&subpath_req, &matching_resp)
            .flush_immediately,
        Some(true)
    );

    for bad_resp in [
        make_resp(500, &[("Content-Type", "text/event-stream")]),
        make_resp(200, &[("Content-Type", "application/json")]),
        make_resp(200, &[]),
    ] {
        assert_eq!(
            req_eff
                .response_settings(&matching_req, &bad_resp)
                .flush_immediately,
            None
        );
    }
}

#[test]
fn priority_per_field_override_and_node_inheritance() {
    let site = parse_site(serde_json::json!({
        "gzip_enabled": true,
        "gzip_level": 4,
        "read_timeout": 25,
        "rules": [
            {
                "phase": "request",
                "match": { "path_prefix": "/v1/" },
                "settings": {
                    "response_header_timeout": 180,
                    "response_body_timeout": 45,
                    "gzip_enabled": true,
                    "cache_bypass": false
                }
            },
            {
                "phase": "request",
                "match": { "path_prefix": "/" },
                "settings": {
                    "response_header_timeout": 30,
                    "response_body_timeout": 15,
                    "write_timeout": 60,
                    "cache_bypass": true,
                    "cache_max_object_mib": 4
                }
            },
            {
                "phase": "response",
                "match": { "status": 200 },
                "settings": {
                    "gzip_enabled": false,
                    "gzip_min_length": 0,
                    "response_body_timeout": 90,
                    "cache_no_store": true
                }
            },
            {
                "phase": "response",
                "match": { "status": 200 },
                "settings": {
                    "gzip_enabled": true,
                    "response_body_timeout": 10,
                    "downstream_write_timeout": 120
                }
            }
        ]
    }));
    site.validate().unwrap();

    let req = make_req("POST", "/v1/messages", &[]);
    let resp = make_resp(200, &[("Content-Type", "text/event-stream")]);

    let req_eff = site.request_settings(&req);
    assert_eq!(req_eff.response_header_timeout, Some(180));
    assert_eq!(req_eff.response_body_timeout, Some(45));
    assert_eq!(req_eff.write_timeout, Some(60));
    assert_eq!(req_eff.read_timeout, Some(25));
    assert_eq!(req_eff.cache_bypass, Some(false));
    assert_eq!(req_eff.gzip_enabled, Some(true));

    let resp_eff = req_eff.response_settings(&req, &resp);
    assert_eq!(resp_eff.response_header_timeout, Some(180));
    assert_eq!(resp_eff.write_timeout, Some(60));
    assert_eq!(resp_eff.read_timeout, Some(25));
    assert_eq!(resp_eff.response_body_timeout, Some(90));
    assert_eq!(resp_eff.downstream_write_timeout, Some(120));
    assert_eq!(resp_eff.gzip_enabled, Some(false));
    assert_eq!(resp_eff.gzip_level, Some(4));
    assert_eq!(resp_eff.gzip_min_length, Some(0));
    assert_eq!(resp_eff.cache_bypass, Some(false));
    assert_eq!(resp_eff.cache_no_store, Some(true));

    let merged_comp = resp_eff.compression(Compression {
        gzip_enabled: true,
        gzip_level: 7,
        gzip_min_length: 2048,
    });
    assert!(!merged_comp.gzip_enabled);
    assert_eq!(merged_comp.gzip_level, 4);
    assert_eq!(merged_comp.gzip_min_length, 0);

    let merged_cache = req_eff.cache(Some(&Cache::default()));
    assert_eq!(merged_cache.cache_max_object_mib, 4);
    assert_eq!(merged_cache.cache_lock_wait_timeout, 5);

    let mut peer = test_peer();
    peer.options.connection_timeout = Some(Duration::from_secs(3));
    req_eff.configure_peer(&mut peer);
    assert_eq!(
        peer.options.connection_timeout,
        Some(Duration::from_secs(3))
    );
    assert_eq!(peer.options.read_timeout, Some(Duration::from_secs(25)));
    assert_eq!(peer.options.write_timeout, Some(Duration::from_secs(60)));
}

#[test]
fn content_type_parameters_and_wildcards() {
    let req = make_req("GET", "/events", &[]);
    let exact = parse_site(serde_json::json!({
        "rules": [{
            "phase": "response",
            "match": { "content_type": "text/event-stream" },
            "settings": { "flush_immediately": true }
        }]
    }));
    exact.validate().unwrap();

    for hit in [
        "text/event-stream",
        "TEXT/EVENT-STREAM",
        "text/event-stream; charset=utf-8",
        "Text/Event-Stream ; charset=UTF-8",
    ] {
        let resp = make_resp(200, &[("Content-Type", hit)]);
        assert_eq!(
            exact.response_settings(&req, &resp).flush_immediately,
            Some(true),
            "expected match for {hit}"
        );
    }
    for miss in ["text/event-stream2", "text/plain", "application/json", ""] {
        let resp = if miss.is_empty() {
            make_resp(200, &[])
        } else {
            make_resp(200, &[("Content-Type", miss)])
        };
        assert_eq!(
            exact.response_settings(&req, &resp).flush_immediately,
            None,
            "expected miss for {miss}"
        );
    }

    let wildcard = parse_site(serde_json::json!({
        "rules": [{
            "phase": "response",
            "match": { "content_type": "text/*" },
            "settings": { "gzip_enabled": false }
        }]
    }));
    wildcard.validate().unwrap();

    for hit in [
        "text/plain",
        "TEXT/HTML; charset=utf-8",
        "text/event-stream",
    ] {
        let resp = make_resp(200, &[("Content-Type", hit)]);
        assert_eq!(
            wildcard.response_settings(&req, &resp).gzip_enabled,
            Some(false)
        );
    }
    for miss in ["application/json", "text/", "text"] {
        let resp = make_resp(200, &[("Content-Type", miss)]);
        assert_eq!(wildcard.response_settings(&req, &resp).gzip_enabled, None);
    }
}

#[test]
fn same_path_json_vs_sse_isolation_and_presets() {
    let llm_and_streaming = parse_site(serde_json::json!({
        "gzip_enabled": true,
        "read_timeout": 30,
        "rules": [
            {
                "phase": "request",
                "match": { "method": "POST", "path_prefix": "/v1/" },
                "settings": { "response_header_timeout": 180, "write_timeout": 60 }
            },
            {
                "phase": "request",
                "match": { "path_prefix": "/" },
                "settings": { "response_header_timeout": 30, "response_body_timeout": 30 }
            },
            {
                "phase": "response",
                "match": { "content_type": "text/event-stream" },
                "settings": {
                    "gzip_enabled": false,
                    "cache_no_store": true,
                    "flush_immediately": true,
                    "response_body_timeout": 90
                }
            }
        ]
    }));
    llm_and_streaming.validate().unwrap();

    let chat_req = make_req("POST", "/v1/chat/completions?alt=sse", &[]);
    let req_policy = llm_and_streaming.request_settings(&chat_req);
    assert_eq!(req_policy.response_header_timeout, Some(180));
    assert_eq!(req_policy.response_body_timeout, Some(30));
    assert_eq!(req_policy.write_timeout, Some(60));

    let mut peer = test_peer();
    peer.options.read_timeout = Some(Duration::from_secs(30));
    req_policy.configure_peer(&mut peer);
    assert_eq!(
        req_policy.transfer_timeouts(&mut peer, &chat_req),
        Some((
            Some(Duration::from_secs(180)),
            Some(Duration::from_secs(30))
        ))
    );
    assert_eq!(peer.options.read_timeout, Some(Duration::from_secs(180)));

    let sse_resp = make_resp(200, &[("Content-Type", "text/event-stream; charset=utf-8")]);
    let sse_eff = req_policy.response_settings(&chat_req, &sse_resp);
    assert_eq!(sse_eff.gzip_enabled, Some(false));
    assert_eq!(sse_eff.cache_no_store, Some(true));
    assert_eq!(sse_eff.flush_immediately, Some(true));
    assert_eq!(sse_eff.response_body_timeout, Some(90));
    assert_eq!(sse_eff.response_header_timeout, Some(180));
    assert_eq!(sse_eff.write_timeout, Some(60));

    let json_resp = make_resp(200, &[("Content-Type", "application/json")]);
    let json_eff = req_policy.response_settings(&chat_req, &json_resp);
    assert_eq!(json_eff.gzip_enabled, Some(true));
    assert_eq!(json_eff.cache_no_store, None);
    assert_eq!(json_eff.flush_immediately, None);
    assert_eq!(json_eff.response_body_timeout, Some(30));
    assert_eq!(json_eff.response_header_timeout, Some(180));
    assert_eq!(json_eff.write_timeout, Some(60));

    let other_req = make_req("GET", "/healthz", &[]);
    let other_req_eff = llm_and_streaming.request_settings(&other_req);
    assert_eq!(other_req_eff.response_header_timeout, Some(30));
    assert_eq!(other_req_eff.write_timeout, None);

    // Response rules whose request match does not apply do not force transfer_timeouts.
    let scoped = parse_site(serde_json::json!({
        "read_timeout": 30,
        "rules": [{
            "phase": "response",
            "match": { "path_prefix": "/stream/", "content_type": "text/event-stream" },
            "settings": { "response_body_timeout": 90, "flush_immediately": true }
        }]
    }));
    scoped.validate().unwrap();
    let mut scoped_peer = test_peer();
    scoped_peer.options.read_timeout = Some(Duration::from_secs(30));
    assert_eq!(
        scoped
            .request_settings(&other_req)
            .transfer_timeouts(&mut scoped_peer, &other_req),
        None
    );
    let stream_req = make_req("GET", "/stream/events", &[]);
    assert_eq!(
        scoped
            .request_settings(&stream_req)
            .transfer_timeouts(&mut scoped_peer, &stream_req),
        Some((Some(Duration::from_secs(30)), Some(Duration::from_secs(30))))
    );
    assert_eq!(
        scoped_peer.options.read_timeout,
        Some(Duration::from_secs(90))
    );
}
