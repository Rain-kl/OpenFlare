"""Core runtime smoke test suite and CLI dispatcher for OpenFlare Edge."""

from concurrent.futures import ThreadPoolExecutor, TimeoutError
import gzip
import hashlib
import http.client
import json
import os
from pathlib import Path
import re
import shutil
import signal
import socket
import ssl
import sys
import threading
import time

from regional_smoke import run_regional_cli
from request_body_matrix import run_request_body_matrix
from smoke_harness import (  # noqa: F401 - re-exported for offline_tls.py & snapshot_disk_pressure.py
    Controller,
    OFPD_BLOCK,
    OFPD_HEADER,
    SmokeEdge,
    assert_ws_echo,
    binary_version,
    browser_proof,
    make_ofpd,
    make_pages,
    release,
    start_controller,
    unused_port,
    wait_for,
)

BASIC_AUTH = ("Authorization: Basic YWxpY2U6Zml4dHVyZS1wYXNzd29yZA==",)


def _verify_core_routing_and_auth(smoke: SmokeEdge):
    request = smoke.request
    server = smoke.server
    path = smoke.path

    ready_state = json.loads(smoke.ready.read_text())
    assert ready_state["binary_version"] == smoke.version
    assert ready_state["applied_version"] == server.active["version"]
    assert json.loads((path / "identity.json").read_text())["agent_token"] == "node-credential"
    assert smoke.http_route() == (301, "https://edge.test/test?query=1")
    assert request("edge.test", "/test?query=1", use_http2=True)[::3] == (200, "origin.test /test?query=1")
    assert request("pages.edge.test")[0] == 401
    assert request("pages.edge.test", headers=BASIC_AUTH)[0] == 503
    server.pages_download_gate.set()
    assert request("edge.test", use_http2=True)[1] == "2"
    assert request("h1.edge.test", use_http2=True)[1].startswith("1")
    assert request("edge.test", "/origin-error")[::3] == (503, "<h1>edge.test 503</h1>")
    assert request("edge.test", "/empty-origin-error")[::3] == (503, "")
    # The custom error page must not obscure the original upstream status.
    failed = wait_for(lambda: next((
        row for heartbeat in server.heartbeats for row in heartbeat["access_logs"]
        if row["path"] == "/origin-error"
    ), None))
    assert failed["cache_reason"] == "site_disabled"
    assert failed["failure"] == {
        "reason": "origin_response", "origin": smoke.origin.removeprefix("http://"), "attempts": 1,
    }
    assert request("login.edge.test", "/private")[0] == 303
    assert request("login.edge.test", "/private", headers=("Range: bytes=9-0", "Request-Range: bytes=0-1"))[0] == 403
    assert "fixture sign-in" in request("login.edge.test", "/.openflare/site-auth")[3]

    origin_hdr = (f"Origin: https://login.edge.test:{smoke.tls_port}",)
    bad_login = request(
        "login.edge.test",
        "/.openflare/site-auth?next=%2Fprivate",
        data="username=alice&password=bad--%7B%25%20sample%20%25%7D",
        headers=origin_hdr,
    )
    assert bad_login[0] == 403 and "Invalid username or password" in bad_login[3]
    result = request(
        "login.edge.test",
        "/.openflare/site-auth?next=%2Fprivate",
        data="username=alice&password=fixture-password",
        headers=origin_hdr,
    )
    assert result[0] == 303 and "__Host-openflare_site_auth=" in result[2]

    challenge = request("pow.edge.test", use_http2=True)
    assert challenge[0] == 200
    assert "<h1>custom pow pow.edge.test</h1>" in challenge[3]
    assert '<openflare-pow appearance="turnstile"></openflare-pow>' in challenge[3]
    static_js = request("pow.edge.test", "/.within.website/x/cmd/anubis/static/js/main.mjs", use_http2=True)
    assert static_js[0] == 200 and static_js[3]
    boot = json.loads(re.search(r'id="openflare-pow-config" type="application/json">(.*?)</script>', challenge[3]).group(1))
    proof = request("pow.edge.test", "/.within.website/x/cmd/anubis/api/pass-challenge?" + browser_proof(boot), use_http2=True)
    assert proof[0] == 200 and json.loads(proof[3]) == {"ok": True}
    pow_match = re.search(r"__openflare_pow=([^;\r\n]+)", proof[2])
    assert pow_match is not None
    passed = request(
        "pow.edge.test",
        "/",
        use_http2=True,
        headers=(
            "Cookie: preexisting=1",
            "Cookie: __openflare_pow=stale",
            f"Cookie: __openflare_pow={pow_match.group(1)}",
        ),
    )
    assert passed[::3] == (200, "pow.edge.test /"), passed
    assert passed[1] == "2", passed


def _verify_pages_and_ofpd(smoke: SmokeEdge):
    request = smoke.request
    server = smoke.server
    path = smoke.path

    wait_for(lambda: request("pages.edge.test", headers=BASIC_AUTH)[3] == "first page")
    assert request("pages.edge.test", headers=BASIC_AUTH + ("Range: bytes=0-4",))[::3] == (206, "first")
    assert request("pages.edge.test", "/api/users?page=1")[0] == 401
    assert request("pages.edge.test", "/api/users?page=1", headers=BASIC_AUTH)[3].endswith(" /v1/users?page=1")

    large = b"a" * OFPD_BLOCK + b"b" * OFPD_BLOCK + b"c" * OFPD_BLOCK + b"d" * OFPD_BLOCK + b"tail"
    delivery, description, offsets = make_ofpd({
        "index.html": b"second page", "dir/index.html": b"nested", "large.txt": large,
    })
    archive, metadata = make_pages(2, b"second page")
    server.ofpd[2] = delivery
    second_delivery = dict(
        project_id=10, deployment_id=2, release_sequence=2, modified_unix=1700000000, descriptor=description
    )
    second_release = dict(metadata, ofpd_release=second_delivery)
    server.pages_catalog = True
    server.pages = archive, second_release
    active_ofpd = path / "pages" / "ofpd-releases.json"
    wait_for(lambda: active_ofpd.is_file() and json.loads(active_ofpd.read_text())["10"]["deployment_id"] == 2)
    wait_for(lambda: "pages-delivery.v1" in server.pulls)
    # The catalog is committed before the asynchronous OFPD origin grant and
    # first direct read. The legacy Pages archive also serves /index.html, so
    # reading / alone does *not* guarantee an OFPD fetch. Exercise a file only
    # present in the new OFPD deployment before asserting Controller callbacks.
    wait_for(lambda: request("pages.edge.test", "/dir/", headers=BASIC_AUTH)[3] == "nested", seconds=18)
    wait_for(lambda: server.direct_ofpd_reads and server.pages_origin_grants == [2], seconds=18)
    after_publish = len(server.ofpd_reads)
    page_sha = hashlib.sha256(b"second page").hexdigest()
    assert request("pages.edge.test", headers=BASIC_AUTH, head=True)[0] == 200
    assert request("pages.edge.test", headers=BASIC_AUTH + (f'If-None-Match: "{page_sha}"',))[0] == 304
    assert request("pages.edge.test", "/missing", headers=BASIC_AUTH)[0] == 404
    assert request("pages.edge.test", "/dir?x=1", headers=BASIC_AUTH)[0] == 301
    assert all(first >= OFPD_HEADER + len(large) for _, first, _ in server.ofpd_reads[after_publish:])
    assert request("pages.edge.test", "/dir/", headers=BASIC_AUTH)[3] == "nested"
    assert request("pages.edge.test", headers=BASIC_AUTH)[3] == "second page"
    assert request("pages.edge.test", "/large.txt", headers=BASIC_AUTH + ("Range: bytes=65535-65537",))[::3] == (206, "abb")
    assert request("pages.edge.test", "/large.txt", headers=BASIC_AUTH + ("Range: bytes=999999-",))[0] == 416

    third_pack, third_description, _ = make_ofpd({"index.html": b"third page"})
    third_archive, third_metadata = make_pages(3, b"third page")
    metadata_count = len(server.pages_metadata_reads)
    pull_count = server.pulls.count("pages-delivery.v1")
    server.pages = third_archive, dict(third_metadata, ofpd_release=second_delivery)
    wait_for(lambda: server.pulls.count("pages-delivery.v1") > pull_count)
    assert len(server.pages_metadata_reads) == metadata_count
    assert request("pages.edge.test", headers=BASIC_AUTH)[3] == "second page"

    first_offset = OFPD_HEADER + offsets["large.txt"]
    server.broken_direct_origin = True
    server.ofpd_corrupt_at = first_offset
    assert request("pages.edge.test", "/large.txt", headers=BASIC_AUTH)[0] == 503
    server.ofpd_corrupt_at = None
    server.broken_direct_origin = False

    def start_large_stream(extra=""):
        plain = socket.create_connection(("127.0.0.1", smoke.tls_port), timeout=4)
        stream = ssl._create_unverified_context().wrap_socket(plain, server_hostname="pages.edge.test")
        stream.sendall(
            ("GET /large.txt HTTP/1.1\r\nHost: pages.edge.test\r\n" + BASIC_AUTH[0] + "\r\n" + extra + "Connection: close\r\n\r\n").encode()
        )
        return stream

    gate = threading.Event()
    server.ofpd_gate = first_offset, gate
    before = len(server.ofpd_reads)
    with ThreadPoolExecutor(max_workers=8) as clients:
        try:
            with start_large_stream("Range: bytes=0-131071\r\n") as stream:
                response = http.client.HTTPResponse(stream)
                response.begin()
                assert response.status == 206 and response.read(1) == b"a"
                readers = [
                    clients.submit(request, "pages.edge.test", "/large.txt", headers=BASIC_AUTH + ("Range: bytes=65536-65538",))
                    for _ in range(8)
                ]
                try:
                    readers[0].result(timeout=0.3)
                except TimeoutError:
                    pass
                else:
                    raise AssertionError("concurrent Pages miss bypassed the shared fill")
                response.close()
        finally:
            gate.set()
            server.ofpd_gate = None
        assert all(reader.result()[::3] == (206, "bbb") for reader in readers)
    assert server.ofpd_reads[before:] == [(2, first_offset, first_offset + 2 * OFPD_BLOCK - 1)]

    gate = threading.Event()
    server.ofpd_gate = first_offset, gate
    try:
        with start_large_stream() as stream:
            response = http.client.HTTPResponse(stream)
            response.begin()
            assert response.status == 200
            assert response.read(1) == large[:1]
            server.ofpd[3] = third_pack
            third_delivery = dict(
                project_id=10, deployment_id=3, release_sequence=3, modified_unix=1700000001, descriptor=third_description
            )
            server.pages_retiring = [dict(project_id=10, deployment_id=2, read_until=int(time.time()) + 900)]
            server.pages = third_archive, dict(third_metadata, ofpd_release=third_delivery)
            wait_for(lambda: json.loads(active_ofpd.read_text())["10"]["release_sequence"] == 3)
            gate.set()
            assert response.read() == large[1:]
    finally:
        gate.set()
        server.ofpd_gate = None
    assert any(version == 2 and first == first_offset + 4 * OFPD_BLOCK for version, first, _ in server.ofpd_reads)
    # A persisted OFPD release marker may precede the in-memory serving
    # snapshot swap. Verify the new deployment through the real request path.
    wait_for(lambda: request("pages.edge.test", headers=BASIC_AUTH)[3] == "third page", seconds=18)
    rollback = dict(second_delivery, release_sequence=4, modified_unix=1700000002)
    server.pages_retiring = [dict(project_id=10, deployment_id=3, read_until=int(time.time()) + 900)]
    server.pages = archive, dict(second_release, ofpd_release=rollback)
    wait_for(lambda: json.loads(active_ofpd.read_text())["10"]["release_sequence"] == 4)
    wait_for(lambda: request("pages.edge.test", headers=BASIC_AUTH)[3] == "second page", seconds=18)
    _, unreadable_description, _ = make_ofpd({"index.html": b"unreadable candidate"})
    unreadable_archive, unreadable_metadata = make_pages(4, b"unreadable candidate")
    unreadable_delivery = dict(
        project_id=10, deployment_id=4, release_sequence=5, modified_unix=1700000003, descriptor=unreadable_description
    )
    deadline = int(time.time()) + 6
    server.pages_retiring = [dict(project_id=10, deployment_id=2, read_until=deadline)]
    server.pages = unreadable_archive, dict(unreadable_metadata, ofpd_release=unreadable_delivery)
    wait_for(lambda: "OFPD origin status 404" in (path / "edge.log").read_text())
    assert json.loads(active_ofpd.read_text())["10"]["deployment_id"] == 2
    assert request("pages.edge.test", headers=BASIC_AUTH)[3] == "second page"
    wait_for(lambda: request("pages.edge.test", headers=BASIC_AUTH, head=True)[0] == 503)
    server.pages = archive, dict(second_release, ofpd_release=dict(rollback, release_sequence=6))
    server.pages_retiring = []
    wait_for(lambda: request("pages.edge.test", headers=BASIC_AUTH)[3] == "second page")

    assert server.legacy_pages_downloads == [1]
    assert not (path / "pages" / "projects" / "10" / "releases" / metadata["hash"]).exists()
    return first_offset


def _verify_waf_baseline_and_audits(smoke: SmokeEdge):
    request = smoke.request
    server = smoke.server
    origin_server = smoke.origin_server

    blocked_waf = request("waf.edge.test")
    assert blocked_waf[0] == 403
    assert "content-type: text/html; charset=utf-8" in blocked_waf[2].lower()
    assert blocked_waf[3] == "<h1>waf blocked</h1>"
    head_blocked_waf = request("waf.edge.test", head=True)
    assert head_blocked_waf[0] == 403
    assert "content-type: text/html; charset=utf-8" in head_blocked_waf[2].lower()
    assert head_blocked_waf[3] == ""
    # Global request whitelist bypasses attack_protection only (IP blocks stay enforced).
    assert request("waf.edge.test", "/exempt/42?view=summary")[0] == 403
    assert request("waf.edge.test", "/exempt/report")[0] == 403
    assert request("strict.edge.test", "/exempt/42?view=summary&q=1'%20OR%20'1'%3D'1")[0] == 200
    assert request("strict.edge.test", "/prefix/exempt/42")[::3] == (200, "strict.edge.test /prefix/exempt/42")
    assert request("strict.edge.test", "/prefix/exempt/42?q=1'%20OR%20'1'%3D'1")[0] == 403
    assert request("strict.edge.test", "/exempt/report?q=1'%20OR%20'1'%3D'1")[0] == 403
    assert request("strict.edge.test", "/public/ok?q=1'%20OR%20'1'%3D'1")[0] == 200
    assert request("strict.edge.test", "/public/../report?q=1'%20OR%20'1'%3D'1", path_as_is=True)[0] == 403
    assert request("strict.edge.test", "/public/%2e%2e/report?q=1'%20OR%20'1'%3D'1", path_as_is=True)[0] == 403
    assert request("strict.edge.test", "/public/%252e%252e/report?q=1'%20OR%20'1'%3D'1", path_as_is=True)[0] == 403

    json_headers = ("Content-Type: application/json",)
    ordinary = json.dumps({"message": "quarterly plan"})
    expression = json.dumps({"template": "{% sample %}"})
    assert request("strict.edge.test", "/waf-body-fixture", data=ordinary, headers=json_headers)[::3] == (200, ordinary)
    chunked_headers = json_headers + ("Transfer-Encoding: chunked",)
    assert request("strict.edge.test", "/waf-body-fixture", data=ordinary, headers=chunked_headers)[::3] == (200, ordinary)
    large_body = json.dumps({"message": "a" * (128 * 1024)})
    for framing in (json_headers, chunked_headers):
        assert request("strict.edge.test", "/waf-body-fixture", data=large_body, headers=framing)[::3] == (200, large_body)
    assert request("strict.edge.test", "/waf-body-fixture", data=large_body, headers=json_headers, use_http2=True)[::3] == (
        200,
        large_body,
    )
    for use_h2 in (False, True):
        assert request("observe.edge.test", "/waf-body-fixture", data=large_body, headers=json_headers, use_http2=use_h2)[::3] == (
            200,
            large_body,
        )
    assert request(
        "strict.edge.test",
        "/waf-body-fixture?view=summary&%61pi_key=query-credential",
        data=json.dumps({"template": "{% sample %}", "user": {"password": "body-credential"}}),
        headers=json_headers + ("X-API-Key: header-credential",),
    )[0] == 403
    assert request("observe.edge.test", "/waf-body-fixture", data=expression, headers=json_headers, use_http2=True)[::3] == (
        200,
        expression,
    )
    assert request("strict.edge.test", "/waf-body-fixture/exempt?view=summary", data=expression, headers=json_headers)[::3] == (
        200,
        expression,
    )

    def audit_for(host, action, rule_id):
        return next(
            (
                row["waf"]
                for heartbeat in server.heartbeats
                for row in heartbeat.get("access_logs", [])
                if row["host"] == host
                and row.get("waf", {}).get("action") == action
                and any(rule["id"] == rule_id for rule in row["waf"].get("rules", []))
            ),
            None,
        )

    blocked_audit = wait_for(lambda: audit_for("strict.edge.test", "blocked", 934180))
    observed_audit = wait_for(lambda: audit_for("observe.edge.test", "observed", 934180))
    assert blocked_audit["attack_group_id"] == 12 and blocked_audit["flow_node_id"] == "inspect"
    # 934180 (70) + 942432 (35) = 105 raw units under strict SQLi + overridden SSTI.
    assert blocked_audit["anomaly_score"] == 105 and "anomaly_score" not in observed_audit
    assert blocked_audit["raw_units"] == 105
    assert blocked_audit["raw_block_boundary"] == 70
    assert blocked_audit["display_score"] > 70.0
    assert blocked_audit["inspection_status"] == "complete"
    assert blocked_audit["decision_branch"] == "scoring"
    assert blocked_audit["calibration_status"] == "uncalibrated_preset"
    assert blocked_audit["score_complete"] is True
    assert blocked_audit["rules"][0] == {
        "id": 934180,
        "category": "template_injection",
        "message": "SSTI Attack",
        "level": "enabled",
    }
    assert observed_audit["rules"][0] == {**blocked_audit["rules"][0], "level": "observe"}
    # The normal log contract never carries a raw request preview.
    assert "request" not in blocked_audit and "request" not in observed_audit
    assert all(not h.get("access_log_details") for h in server.heartbeats)
    ordinary_log = next(
        row
        for heartbeat in server.heartbeats
        for row in heartbeat.get("access_logs", [])
        if row["host"] == "strict.edge.test" and row["status_code"] == 200
    )
    assert "waf" not in ordinary_log

    sqli_body = json.dumps({"query": "1' OR '1'='1"})
    assert request("strict.edge.test", "/waf-body-fixture", data=sqli_body, headers=json_headers, use_http2=True)[0] == 403
    assert request("observe.edge.test", "/waf-body-fixture", data=sqli_body, headers=json_headers, use_http2=True)[0] == 200
    # Single WARNING (920190, SCEF weight 40 < 70) stays non-blocking (observed), while correlated WARNINGs block (40 + 35 = 75 >= 70).
    single_warning_headers = ("Range: bytes=9-0",)
    correlated_headers = ("Range: bytes=9-0", "Request-Range: bytes=0-1")
    assert request("strict.edge.test", "/ok", headers=single_warning_headers, use_http2=True)[0] == 200
    assert request("strict.edge.test", "/correlated", headers=correlated_headers, use_http2=True)[0] == 403
    assert request("strict.edge.test", "/waf-body-fixture", data=expression, headers=chunked_headers)[0] == 403

    form_headers = ("Content-Type: application/x-www-form-urlencoded",)
    large_attack = "template=%7B%25%20sample%20%25%7D&pad=" + ("a" * (70 * 1024))
    assert request("strict.edge.test", "/waf-body-fixture?deferred=1", data=large_attack, headers=form_headers)[0] == 403
    assert request("strict.edge.test", "/waf-body-fixture", data=large_attack, headers=form_headers + ("Transfer-Encoding: chunked",))[0] == 403
    deferred_audit = wait_for(
        lambda: next(
            (
                row["waf"]
                for heartbeat in server.heartbeats
                for row in heartbeat.get("access_logs", [])
                if row["host"] == "strict.edge.test"
                and row.get("waf", {}).get("inspection_failure_reason") == "body_truncated"
            ),
            None,
        )
    )
    assert deferred_audit["action"] == "blocked"
    assert "request" not in deferred_audit
    assert deferred_audit["inspection_status"] == "partial"
    assert deferred_audit["inspection_failure_reason"] == "body_truncated"
    assert deferred_audit["score_complete"] is False
    assert "display_score" not in deferred_audit
    assert any(rule["id"] == 934180 for rule in deferred_audit["rules"])
    assert request("observe.edge.test", headers=correlated_headers, use_http2=True)[0] == 200
    wait_for(lambda: audit_for("strict.edge.test", "observed", 920190))
    for rule_id in (942100, 920190, 920660):
        wait_for(lambda rid=rule_id: audit_for("strict.edge.test", "blocked", rid))
        wait_for(lambda rid=rule_id: audit_for("observe.edge.test", "observed", rid))
    assert request(
        "strict.edge.test",
        "/waf-body-fixture?phase2-precheck=1&template=%7B%25%20sample%20%25%7D",
        data=ordinary,
        headers=chunked_headers,
    )[0] == 403
    assert not any("phase2-precheck=1" in hit for hit in origin_server.waf_fixture_hits)
    assert request(
        "strict.edge.test",
        "/waf-body-fixture",
        data=gzip.compress(expression.encode()),
        headers=json_headers + ("Content-Encoding: gzip",),
    )[0] == 403

    server.ip_groups = [{"id": 33, "enabled": False, "ip_list": [], "checksum": "updated"}]
    wait_for(lambda: request("waf.edge.test")[0] == 200)
    wait_for(
        lambda: any(
            h.get("current_version") == server.active["version"]
            and "profile" in h
            and "host_metrics" in h
            and "edge_connections" in h
            for h in server.heartbeats
        )
    )
    assert "sites.v1" in server.pulls
    assert "waf.ip-group.v1/33" in server.pulls
    assert server.pulls.count("sites.v1") == 1


def _verify_static_cache(smoke: SmokeEdge):
    def get(path, cookie, *extra):
        headers = ((f"Cookie: {cookie}",) if cookie else ()) + extra
        return smoke.request("static.edge.test", path, headers=headers)[::3]

    # Explicit public / s-maxage responses share across users even when the first
    # request carries a Cookie (Cookie is retained upstream; no anonymous probe).
    public = "/assets/public.js"
    assert get(public, "visitor=a") == (200, "visitor=a")
    wait_for(lambda: get(public, "visitor=b", "Cache-Control: only-if-cached") == (200, "visitor=a"))
    assert get(public, None) == (200, "visitor=a")
    assert smoke.origin_server.origins[public] == 1
    for header in ("Authorization: Bearer fixture", "X-Api-Key: fixture", "X-User: c", "Cache-Control: no-store"):
        assert get(public, "visitor=c", header) == (200, "visitor=c")
    assert get(public, "visitor=d") == (200, "visitor=a")
    assert smoke.origin_server.origins[public] == 5

    smaxage = "/assets/smaxage.js"
    assert get(smaxage, "visitor=s") == (200, "visitor=s")
    wait_for(lambda: get(smaxage, None, "Cache-Control: only-if-cached") == (200, "visitor=s"))
    assert smoke.origin_server.origins[smaxage] == 1

    # Conservative default: responses without public or s-maxage are NOT shared.
    for unshared in ("/assets/bare.js", "/assets/bare-max-age.js"):
        assert get(unshared, None)[0] == 200
        assert get(unshared, None, "Cache-Control: only-if-cached")[0] == 504

    allowed = "Referer: https://static.edge.test/page?allow=1"
    path = "/assets/shared.js"
    assert get(path, "visitor=one", allowed) == (200, "visitor=one")
    cached = "Cache-Control: only-if-cached"
    wait_for(lambda: get(path, "visitor=two", cached, "Referer: https://STATIC.edge.test:443/other?a=2")
             == (200, "visitor=one"))
    assert smoke.origin_server.origins[path] == 1
    for headers in ((), ("Referer: https://other.test/",), ("Referer: http://static.edge.test/",),
                    ("Referer: https://static.edge.test:8443/",), (allowed, "Origin: https://other.test")):
        assert get(path, None, cached, *headers)[0] == 504, headers

    path = "/assets/protected.js"
    assert get(path, "visitor=a", allowed) == (200, "visitor=a")
    wait_for(lambda: get(path, "visitor=b", allowed, "Cache-Control: only-if-cached") == (200, "visitor=a"))
    assert smoke.origin_server.origins[path] == 1
    for headers in ((), ("Referer: https://other.test/",), ("Referer: https://static.edge.test/page?allow=0",),
                    (allowed, "Origin: https://other.test")):
        assert get(path, None, *headers)[0] == 403, headers

    for bypassed in ("/assets/ip.js", "/assets/session.js"):
        assert get(bypassed, "visitor=a") == (200, "visitor=a")
        assert get(bypassed, "visitor=a", "Cache-Control: only-if-cached")[0] == 504

    # A 403 on forced revalidation must not serve stale and must evict the old entry.
    path = "/assets/change.js"
    assert get(path, None) == (200, "anonymous")
    wait_for(lambda: get(path, "visitor=b", "Cache-Control: only-if-cached") == (200, "anonymous"))
    assert get(path, "visitor=b", "Cache-Control: no-cache")[0] == 403
    assert get(path, None, "Cache-Control: only-if-cached")[0] == 504

    for name in ("private", "login", "profile", "set", "store"):
        path = f"/assets/{name}.js"
        for cookie in ("visitor=a", "visitor=b"):
            assert get(path, cookie) == (200, cookie), name
        assert get(path, None, "Cache-Control: only-if-cached")[0] == 504, name


def _verify_cache_and_hot_reload(smoke: SmokeEdge, first_offset: int):
    request = smoke.request
    server = smoke.server
    path = smoke.path

    policy = json.loads(Path(__file__).with_name("performance_policy.json").read_text())
    policy["verify_cert"] = True
    policy["verify_hostname"] = True
    policy["threads"] = 2
    policy["ofc_disk_capacity_mib"] = 64
    policy["cache_max_object_mib"] = 1
    policy["ofc_memory_capacity_mib"] = 1
    # Do not let a near-expired periodic heartbeat mask a dropped async wake.
    # The worker restart closes the old control WebSocket; wait for its new
    # incarnation before sending any subsequent config_changed notification.
    previous_control_ws = server.config_ws
    server.performance = policy
    server.heartbeat_interval = 300_000
    smoke.wake()

    def has_worker_threads(expected):
        content = (path / "edge.log").read_text()
        return f"threads={expected}" in re.sub(r"\x1b\[[0-9;]*m", "", content)

    assert wait_for(lambda: has_worker_threads(2), seconds=8)
    assert smoke.edge.poll() is None
    wait_for(lambda: smoke.http_route()[0] == 301)
    wait_for(lambda: server.config_ws is not None and server.config_ws is not previous_control_ws,
             seconds=15)
    state_file = path / "performance-policy.json"
    assert json.loads(state_file.read_text())["settings"]["threads"] == 2
    wait_for(lambda: (path / "ofc").is_dir())
    wait_for(lambda: request("cache.edge.test", "/cache-test")[0] == 200)
    # Origin response completion and OFC cache-fill commit are asynchronous.
    # Probe the same object with only-if-cached before asserting origin reuse;
    # a cache miss returns 504 without generating another origin request.
    wait_for(lambda: request("cache.edge.test", "/cache-test",
                             headers=("Cache-Control: only-if-cached",))[0] == 200, seconds=10)
    assert request("cache.edge.test", "/cache-test")[0] == 200
    assert smoke.origin_server.origins["/cache-test"] == 1
    _verify_static_cache(smoke)
    for bucket in ("first", "second"):
        hostname = f"{bucket}.buckets.edge.test"
        status, _, _, body = wait_for(lambda h=hostname: request(h))
        assert (status, body) == (200, f"{hostname} {hostname}"), (status, body)
    wait_for(lambda: request("pages.edge.test", headers=BASIC_AUTH, head=True)[0] == 200)
    before = len(server.ofpd_reads)
    assert request("pages.edge.test", "/large.txt", headers=BASIC_AUTH + ("Range: bytes=0-2",))[::3] == (206, "aaa")
    assert request("pages.edge.test", "/large.txt", headers=BASIC_AUTH + ("Range: bytes=65536-65538",))[::3] == (206, "bbb")
    assert [read for read in server.ofpd_reads[before:] if read[1] == first_offset] == [
        (2, first_offset, first_offset + 4 * OFPD_BLOCK - 1)
    ]
    assert all(read[1] != first_offset + OFPD_BLOCK for read in server.ofpd_reads[before:])
    status, _, _, body = request("fixed.edge.test")
    assert (status, body) == (200, "fixed-origin.edge.test fixed-origin.edge.test"), (status, body)
    status, _, _, body = request("named.edge.test")
    assert (status, body) == (200, "localhost named.edge.test"), (status, body)
    assert request("edge.test", "/slow-origin")[0] == 200
    assert request("cache.edge.test", "/disk-restart")[0] == 200
    files = wait_for(lambda: set((path / "ofc").glob("*.ofc")))
    assert not (path / "http-cache").exists()
    assert not (path / "http-cache-ofc").exists()
    # The existence of an OFC segment does not prove this particular object
    # has completed its asynchronous fill. `only-if-cached` is a read-only
    # cache probe: a miss returns 504 without contacting the origin.
    wait_for(lambda: request("cache.edge.test", "/disk-restart",
                             headers=("Cache-Control: only-if-cached",))[0] == 200, seconds=10)
    assert request("cache.edge.test", "/disk-restart")[0] == 200
    assert smoke.origin_server.origins["/disk-restart"] == 1
    for language in ("en", "zh"):
        headers = (f"Accept-Language: {language}",)
        response = request("cache.edge.test", "/disk-stream", headers=headers)
        assert response[0] == 200 and response[3] == (language + "\n") * (OFPD_BLOCK + 17)
        # A completed origin response is not proof that the Vary-specific
        # OFC fill is committed. A read-only hit must succeed before reuse.
        wait_for(lambda h=headers: request("cache.edge.test", "/disk-stream",
                                    headers=h + ("Cache-Control: only-if-cached",))[0] == 200,
                 seconds=10)
    for language in ("en", "zh"):
        response = request("cache.edge.test", "/disk-stream", headers=(f"Accept-Language: {language}",))
        assert response[0] == 200 and response[3] == (language + "\n") * (OFPD_BLOCK + 17)
    assert smoke.origin_server.origins["/disk-stream"] == 2, smoke.origin_server.origins["/disk-stream"]
    assert all(file.read_bytes()[:4] == b"OFC\0" for file in files)
    assert request("cache.edge.test", "/disk-too-large")[0] == 200
    assert request("cache.edge.test", "/disk-too-large")[0] == 200
    assert smoke.origin_server.origins["/disk-too-large"] == 2

    # A peer-only change takes effect without restarting the worker runtime.
    server.performance = {**policy, "read_timeout": 1}
    smoke.wake()
    wait_for(lambda: json.loads(state_file.read_text())["settings"]["read_timeout"] == 1, seconds=8)
    wait_for(lambda: request("edge.test", "/slow-origin")[0] != 200, seconds=5)
    assert (path / "edge.log").read_text().count("starting Pingora workers") == 2
    assert "performance.v1" not in server.pulls

    # Self-signed HTTPS + h2h1 WebSocket must force H1 ALPN and survive idle read_timeout.
    server.performance = {
        **policy,
        "read_timeout": 1,
        "verify_cert": False,
        "verify_hostname": False,
        "upstream_alpn": "h2h1",
    }
    smoke.wake()
    wait_for(lambda: json.loads(state_file.read_text())["settings"]["upstream_alpn"] == "h2h1", seconds=3)
    assert (path / "edge.log").read_text().count("starting Pingora workers") == 2
    def websocket_policy_is_live():
        # Persisting performance-policy.json precedes the in-memory upstream
        # connector update. Test the actual WebSocket routing and ALPN, not
        # only a file write, while the asynchronous hot policy converges.
        try:
            assert_ws_echo(smoke.tls_port, "ws.edge.test")
        except (AssertionError, OSError):
            return False
        return True

    wait_for(websocket_policy_is_live, seconds=12)
    assert smoke.ws_origin_state["alpn"][-1] == "http/1.1", smoke.ws_origin_state["alpn"]

    server.performance = policy
    smoke.wake()
    wait_for(lambda: json.loads(state_file.read_text())["settings"]["upstream_alpn"] == "h1", seconds=3)

    previous_auto_ws = server.config_ws
    server.performance = {
        **server.performance,
        "threads_auto": True,
        "upstream_keepalive_pool_size": 65536,
        "ofc_memory_capacity_mib": 0,
        "ofc_disk_capacity_mib": 1,
    }
    smoke.wake()

    def automatic_worker_configuration():
        log = re.sub(r"\x1b\[[0-9;]*m", "", (path / "edge.log").read_text())
        workers = [line for line in log.splitlines() if "starting Pingora workers" in line]
        if len(workers) != 3:
            return False
        return re.search(r"threads=(\d+) upstream_keepalive_pool_size=(\d+)", workers[-1])

    configured = wait_for(automatic_worker_configuration, seconds=8)
    assert 1 <= int(configured[1]) <= 256
    assert 1 <= int(configured[2]) <= 1024
    assert json.loads(state_file.read_text())["settings"]["threads_auto"] is True
    wait_for(lambda: smoke.http_route()[0] == 301)
    # The automatic worker restart first recreates the TCP sockets and only
    # then reestablishes the Controller WebSocket and private TLS key ring.
    # An HTTPS handshake during that gap is correctly refused by Edge. Wait
    # for the new authenticated control link and request reconciliation;
    # this ensures the test checks a serving worker, not a bare TCP listener.
    wait_for(lambda: server.config_ws is not None and server.config_ws is not previous_auto_ws,
             seconds=18)
    smoke.wake()
    wait_for(lambda: request("edge.test", use_http2=True)[0] == 200, seconds=18)

    def ofc_block(contents):
        for seg in (path / "ofc").glob("*.ofc"):
            data = seg.read_bytes()
            assert data[:4] == b"OFC\0"
            for off in range(4096, len(data), OFPD_BLOCK):
                if data[off:off + OFPD_BLOCK] == contents:
                    return seg, off
        return None

    wait_for(lambda: request("pages.edge.test", "/large.txt", headers=BASIC_AUTH + ("Range: bytes=0-2",))[::3] == (206, "aaa"))
    cached_block = b"b" * OFPD_BLOCK
    segment, offset = wait_for(lambda: ofc_block(cached_block))
    assert segment.stat().st_size <= (1 << 20)
    before = len(server.ofpd_reads)
    assert request("pages.edge.test", "/large.txt", headers=BASIC_AUTH + ("Range: bytes=65536-65538",))[::3] == (206, "bbb")
    assert server.ofpd_reads[before:] == []
    with segment.open("r+b") as broken:
        broken.seek(offset)
        broken.write(b"x")
    assert request("pages.edge.test", "/large.txt", headers=BASIC_AUTH + ("Range: bytes=65536-65538",))[::3] == (206, "bbb")
    assert server.ofpd_reads[before:] == [(2, first_offset + OFPD_BLOCK, first_offset + 2 * OFPD_BLOCK - 1)]
    wait_for(lambda: ofc_block(cached_block))
    return segment


def _verify_lifecycle_upgrade_and_quarantine(smoke: SmokeEdge, segment: Path):
    request = smoke.request
    server = smoke.server
    path = smoke.path

    server.heartbeat_interval = 250
    server.active = release(2, smoke.origin, smoke.tls_origin, smoke.certificate.read_text(), smoke.key.read_text())
    server.active["payload_checksum"] = "invalid candidate"
    smoke.wake()

    def failed_attempts():
        return sum(log["release_sequence"] == 2 and log["result"] == "failed" for log in server.applies)

    wait_for(lambda: failed_attempts() == 1)
    assert request("edge.test", use_http2=True)[0] == 200
    assert json.loads((path / "snapshot.json").read_text())["release_sequence"] == 1
    wait_for(
        lambda: any(
            h.get("latest_config_version") == "pingora-fixture-2"
            and h.get("current_version") == "pingora-fixture-1"
            and h.get("last_error")
            for h in server.heartbeats
        )
    )

    def assert_no_retries():
        heartbeat_count = len(server.heartbeats)
        pull_count = server.pulls.count("sites.v1")
        failure_count = failed_attempts()
        wait_for(lambda: len(server.heartbeats) >= heartbeat_count + 4)
        assert server.pulls.count("sites.v1") == pull_count
        assert failed_attempts() == failure_count

    assert_no_retries()
    smoke.wake(force=True)
    wait_for(lambda: failed_attempts() == 2)
    assert_no_retries()

    smoke.edge.kill()
    smoke.edge.wait(timeout=5)
    resume_heartbeat = len(server.heartbeats)
    smoke.edge = smoke.launch()
    wait_for(lambda: server.registered_with_node_token)
    wait_for(lambda: failed_attempts() == 3)
    assert server.heartbeats[resume_heartbeat]["latest_config_version"] == "pingora-fixture-2"
    assert wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)
    assert not segment.exists()
    assert request("cache.edge.test", "/disk-restart")[0] == 200
    assert smoke.origin_server.origins["/disk-restart"] == 2
    assert_no_retries()

    server.active = release(3, smoke.origin, smoke.tls_origin, smoke.certificate.read_text(), smoke.key.read_text(), empty=True)
    smoke.wake()
    wait_for(lambda: any(log["release_sequence"] == 3 and log["result"] == "success" for log in server.applies))
    assert smoke.http_route()[0] == 421
    wait_for(
        lambda: any(
            h.get("current_version") == "pingora-fixture-3"
            and h.get("latest_config_version") == "pingora-fixture-3"
            and not h.get("last_error")
            for h in server.heartbeats
        )
    )

    pull_count = server.pulls.count("sites.v1")
    server.site_pull_conflict = True
    server.active = release(
        4,
        smoke.origin,
        smoke.tls_origin,
        smoke.certificate.read_text(),
        smoke.key.read_text(),
        ws_origin=smoke.ws_origin,
    )
    smoke.wake()
    wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)
    assert server.pulls.count("sites.v1") == pull_count + 2
    assert not any(log["release_sequence"] == 4 and log["result"] == "failed" for log in server.applies)

    smoke.edge.kill()
    smoke.edge.wait(timeout=5)
    server.registered_with_node_token = False
    smoke.token.write_text("node-credential")
    smoke.edge = smoke.launch("--token-type", "node")
    wait_for(lambda: server.registered_with_node_token)

    if sys.platform == "linux" and os.geteuid() != 0:
        def running_argv0(pid: int) -> str:
            return Path(f"/proc/{pid}/cmdline").read_bytes().split(b"\0", 1)[0].decode()

        systemd = {"NOTIFY_SOCKET": smoke.notify_address, "INVOCATION_ID": "edge-update-fixture"}
        staged = path / "edge-update-next"
        active = path / "edge-update-active"
        trial = path / "edge-update-trial"
        record = path / "edge-update.json"

        def update_record():
            return json.loads(record.read_text())

        smoke.edge.kill()
        smoke.edge.wait(timeout=5)
        wait_for(lambda: server.config_ws is None)
        shutil.copy2(smoke.binary, staged)
        before_trial = len(server.heartbeats)
        server.wait_for_control_ws = True
        smoke.edge = smoke.launch("--token-type", "node", env=systemd)
        wait_for(lambda: active.exists() and json.loads(smoke.ready.read_text())["pid"] == smoke.edge.pid)
        server.wait_for_control_ws = False
        assert smoke.notify.recv(4096).startswith(b"READY=1\n")
        assert os.path.abspath(running_argv0(smoke.edge.pid)) == os.path.abspath(trial)
        assert not trial.exists() and not staged.exists()
        wait_for(lambda: sum(h["edge_update_ready"] for h in server.heartbeats[before_trial:]) >= 3)
        confirmed = update_record()
        assert confirmed["phase"] == "confirmed" and confirmed["target_version"] == smoke.version
        assert all(not h.get("last_error") and not h["health_events"] for h in server.heartbeats[before_trial:])
        assert server.heartbeats[before_trial]["edge_update_supported"]
        assert not server.heartbeats[before_trial]["edge_update_ready"]
        smoke.send_ws_event({
            "type": "net_probe_task",
            "payload": {
                "probe_id": "after-update",
                "kind": "ping_batch",
                "ping": {
                    "protocol": "tcp",
                    "target": "127.0.0.1",
                    "port": smoke.origin_server.server_port,
                    "count": 1,
                },
            },
        })
        probe = wait_for(
            lambda: next((item for item in server.probe_results if item["probe_id"] == "after-update"), None)
        )
        assert "blocked by SSRF" in (probe.get("error") or ""), probe

        smoke.edge.kill()
        smoke.edge.wait(timeout=5)
        shutil.copy2("/bin/false", staged)
        smoke.edge = smoke.launch("--token-type", "node", env=systemd)
        assert smoke.edge.wait(timeout=5) != 0
        assert trial.exists() and not staged.exists()
        failed_id = update_record()["id"]
        assert failed_id != confirmed["id"] and update_record()["phase"] == "trial"
        before_rollback = len(server.heartbeats)
        server.compute_routes = {"retry_health_events": True}
        smoke.edge = smoke.launch("--token-type", "node", env=systemd)
        wait_for(lambda: json.loads(smoke.ready.read_text())["pid"] == smoke.edge.pid)
        assert smoke.notify.recv(4096).startswith(b"READY=1\n")
        assert os.path.samefile(running_argv0(smoke.edge.pid), active)
        wait_for(lambda: sum(bool(h["health_events"]) for h in server.heartbeats[before_rollback:]) >= 2)
        assert not update_record()["reported"]
        server.compute_routes = {}
        wait_for(lambda: update_record()["reported"])
        after_ack = len(server.heartbeats)
        wait_for(lambda: len(server.heartbeats) > after_ack)
        assert not server.heartbeats[after_ack]["health_events"]
        rollback = update_record()
        assert rollback["phase"] == "rolled_back" and rollback["id"] == failed_id
        assert not trial.exists() and rollback["finished_at"] >= rollback["started_at"]
        reports = server.heartbeats[before_rollback:]
        events = [(h, ev) for h in reports for ev in h["health_events"]]
        assert events and all(
            h["edge_update_ready"] and not h.get("last_error")
            and ev["event_type"] == "update_rolled_back"
            and ev["metadata"]["attempt_id"] == failed_id for h, ev in events
        )
        # A normal restart must not create another incident for an acknowledged attempt.
        smoke.edge.kill()
        smoke.edge.wait(timeout=5)
        before_restart = len(server.heartbeats)
        smoke.edge = smoke.launch("--token-type", "node", env=systemd)
        assert smoke.notify.recv(4096).startswith(b"READY=1\n")
        wait_for(lambda: len(server.heartbeats) >= before_restart + 3)
        assert update_record() == rollback
        assert all(not h["health_events"] for h in server.heartbeats[before_restart:])

        # Neither executable reaches main. The entry point must retain the same
        # attempt through recovery and send the critical result once service resumes.
        smoke.edge.kill()
        smoke.edge.wait(timeout=5)
        shutil.copy2("/bin/false", staged)
        shutil.copy2("/bin/false", active)
        for phase in ("trial", "recovering", "recovery_failed"):
            smoke.edge = smoke.launch("--token-type", "node", env=systemd)
            assert smoke.edge.wait(timeout=5) != 0
            update = update_record()
            assert update["phase"] == phase and not update["reported"]
            if phase == "trial":
                recovery_id = update["id"]
                assert recovery_id != failed_id
            assert update["id"] == recovery_id
        shutil.copy2(smoke.binary, active)
        before_recovery = len(server.heartbeats)
        smoke.edge = smoke.launch("--token-type", "node", env=systemd)
        assert smoke.notify.recv(4096).startswith(b"READY=1\n")
        wait_for(lambda: update_record()["reported"])
        events = [ev for h in server.heartbeats[before_recovery:] for ev in h["health_events"]]
        assert len(events) == 1 and events[0]["event_type"] == "update_recovery_failed"
        assert events[0]["severity"] == "critical" and events[0]["metadata"]["attempt_id"] == recovery_id
        assert not trial.exists()
        wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)

    for snap_name in ("snapshot.json", "snapshot.previous.json"):
        snap_file = path / snap_name
        assert snap_file.exists(), f"missing {snap_name}"
        snap_text = snap_file.read_text()
        assert "PRIVATE KEY" not in snap_text
        assert "key_pem" not in snap_text

    smoke.edge.kill()
    smoke.edge.wait(timeout=5)
    smoke.token.unlink()
    smoke.ready.unlink()
    server.offline = True
    smoke.edge = smoke.launch()
    wait_for(lambda: smoke.ready.exists())
    assert smoke.http_route() == (301, "https://edge.test/test?query=1")
    assert smoke.tls_handshake_blocked()

    server.offline = False
    wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)

    if sys.platform == "linux":
        previous = smoke.edge
        replacement = smoke.launch("--upgrade")
        try:
            wait_for(lambda: (path / "openflare-edge-upgrade.sock").exists())
            previous.send_signal(signal.SIGQUIT)
            wait_for(lambda: json.loads(smoke.ready.read_text())["pid"] == replacement.pid)
            smoke.edge = replacement
            assert smoke.http_route() == (301, "https://edge.test/test?query=1")
            wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)
        finally:
            for candidate in (previous, replacement):
                if candidate is not smoke.edge and candidate.poll() is None:
                    candidate.kill()
                    candidate.wait(timeout=5)


def main(binary):
    with SmokeEdge(binary) as smoke:
        _verify_core_routing_and_auth(smoke)
        first_offset = _verify_pages_and_ofpd(smoke)
        _verify_waf_baseline_and_audits(smoke)
        segment = _verify_cache_and_hot_reload(smoke, first_offset)
        _verify_lifecycle_upgrade_and_quarantine(smoke, segment)
        run_request_body_matrix(smoke, release_seq=100)

        wait_for(lambda: smoke.server.config_ws is not None)
        smoke.server.quarantined = True
        smoke.send_ws_event({"type": "quarantined", "payload": {"reason": "smoke-test"}})
        wait_for(smoke.tls_handshake_blocked)
        smoke.server.quarantined = False
    print("Edge runtime smoke passed")


if __name__ == "__main__":
    binary = str(Path(sys.argv[1]).resolve())
    argv = sys.argv[2:]
    if "--request-body-matrix" in argv:
        from request_body_matrix import main as matrix_main

        matrix_main(binary)
    elif not run_regional_cli(binary, argv):
        main(binary)
