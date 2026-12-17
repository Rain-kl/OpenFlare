"""Exercise real Edge QUIC ingress with the existing local Controller fixture.

Uses an actual Edge process and an independent H3 client executable. Does not
contact the public controller, modify deployed nodes, or open public ports.
"""

import base64
from concurrent.futures import ThreadPoolExecutor
import hashlib
import http.server
import json
import os
import signal
import socket
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import time

from smoke_harness import Controller, binary_version, make_pages, release, route, start_controller, unused_port, wait_for


class InspectOrigin(Controller):
    def do_GET(self):
        if self.path == "/early-hints-then-close":
            # After informational HEADERS the origin closes without a final
            # status. Pingora must still be able to send a final 502.
            self.send_response_only(103)
            self.send_header("Link", "</style.css>; rel=preload; as=style")
            self.end_headers()
            self.wfile.flush()
            self.close_connection = True
            return
        if self.path == "/large-h3-response":
            self.answer(b"response-stream-" * 16000, headers=(("Content-Type", "text/plain"),))
            return
        if self.path == "/slow-h3":
            self.server.slow_h3_entered.set()
            if not self.server.slow_h3_release.wait(timeout=40):
                self.answer(b"test-origin-timeout", 503)
            else:
                self.answer(b"slow-origin-ok")
            return
        if self.path == "/cookies":
            labels = ", ".join(self.headers.get_all("X-App-Label", []))
            self.answer(self.headers.get("Cookie", "").encode(), headers=(("X-App-Labels", labels),))
            return
        if self.path == "/set-cookies":
            self.answer(b"cookies", headers=(
                ("Set-Cookie", "a=1; Path=/"),
                ("X-Real-IP", "192.0.2.1"),
                ("X-Report-Title", "weekly"),
                ("Set-Cookie", "b=2; HttpOnly"),
            ))
            return
        if self.path == "/range":
            self.answer(b"2345", 206, headers=(("Content-Range", "bytes 2-5/8"),))
            return
        if self.path == "/etag" and self.headers.get("If-None-Match") == '"fixture"':
            self.answer(b"", 304, headers=(("ETag", '"fixture"'),))
            return
        self.server.forwarded_private_header.append(
            self.headers.get("x-openflare-internal-h3-auth") is not None
            or self.headers.get("x-openflare-internal-h3-ip") is not None
            or self.headers.get("x-openflare-internal-h3-raw-target") is not None
            or self.headers.get("trailer") is not None
            or self.headers.get("te") is not None)
        super().do_GET()

    def do_POST(self):
        # Record arrival before reading any DATA. A partially forwarded POST
        # must not escape the negative request-framing assertions.
        self.server.post_attempts.append(self.path)
        if self.path in ("/early-large-response", "/early-overflow-response"):
            # The origin sends its response before reading remaining H3 DATA.
            # Test both a full-duplex 32 MiB reply and a reply that exceeds
            # the bounded 64 MiB staging allowance before H3 request FIN.
            size = (32 if self.path == "/early-large-response" else 68) * 1024 * 1024
            self.send_response(200)
            self.send_header("Content-Length", str(size))
            self.end_headers()
            self.wfile.flush()
            self.server.early_h3_headers_marker.write_text("origin early response headers")
            try:
                self.wfile.write(b"R" * size)
                self.wfile.flush()
                self.server.early_large_received = self.rfile.read(int(self.headers["Content-Length"]))
            except OSError:
                self.server.early_large_received = None
            return
        if self.path == "/early-h3-headers":
            self.server.method_headers.append((self.command, self.path, dict(self.headers)))
            # Flush 200 response HEADERS before reading the rest of the H1
            # request body. This models H2 origins that reply early but still
            # require all upload DATA to be forwarded.
            self.send_response(200)
            self.send_header("Content-Length", "2")
            self.end_headers()
            self.wfile.flush()
            self.server.early_h3_headers_marker.write_text("origin response headers sent")
            # Both Content-Length and chunked H1 origins must see the complete
            # upload after sending early HEADERS.
            self.server.early_h3_received = self.read_request_body()
            self.wfile.write(b"ok")
            self.wfile.flush()
            return
        self.server.forwarded_private_header.append(
            self.headers.get("x-openflare-internal-h3-auth") is not None
            or self.headers.get("x-openflare-internal-h3-ip") is not None
            or self.headers.get("x-openflare-internal-h3-raw-target") is not None
            or self.headers.get("trailer") is not None
            or self.headers.get("te") is not None)
        super().do_POST()

    def do_HEAD(self):
        self.send_response(200)
        self.send_header("Content-Length", "16")
        self.send_header("X-Head-Fixture", "yes")
        self.end_headers()

    def do_OPTIONS(self):
        self.server.bodyless_headers.append(("OPTIONS", self.path, dict(self.headers)))
        self.answer(b"options")

    def do_PUT(self):
        self.server.method_headers.append(("PUT", self.path, dict(self.headers)))
        self.do_POST()

    def do_PATCH(self):
        self.server.method_headers.append(("PATCH", self.path, dict(self.headers)))
        self.do_POST()

    def do_DELETE(self):
        self.server.bodyless_headers.append(("DELETE", self.path, dict(self.headers)))
        self.answer(b"deleted")


def stop_edge(process, timeout=8):
    if process is None:
        return
    if process.poll() is None:
        process.terminate()
    try:
        process.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=5)


def main(edge_binary: str, h3_binary: str):
    controller = start_controller(binary_version(edge_binary))
    origin = http.server.ThreadingHTTPServer(("127.0.0.1", 0), InspectOrigin)
    origin.origins = {}
    origin.post_attempts = []
    origin.forwarded_private_header = []
    origin.waf_fixture_hits = []
    origin.method_headers = []
    origin.bodyless_headers = []
    origin.slow_h3_entered = threading.Event()
    origin.slow_h3_release = threading.Event()
    threading.Thread(target=origin.serve_forever, daemon=True).start()
    try:
        with tempfile.TemporaryDirectory(prefix="openflare-http3-full-") as temp:
            root = Path(temp)
            origin.early_h3_headers_marker = root / "early-h3-headers.marker"
            origin.early_h3_received = None
            state = root / "state"
            state.mkdir()
            token = root / "token"
            token.write_text("discovery-credential")
            offline_key = root / "offline-tls.key"
            offline_key.write_bytes(os.urandom(32))
            offline_key.chmod(0o600)
            certificate, key = root / "cert.pem", root / "key.pem"
            subprocess.run([
                "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                "-subj", "/CN=edge.test",
                "-addext", "subjectAltName=DNS:edge.test,DNS:*.edge.test",
                "-addext", "basicConstraints=critical,CA:FALSE",
                "-out", str(certificate), "-keyout", str(key),
            ], capture_output=True, check=True)
            cert_pem, key_pem = certificate.read_text(), key.read_text()
            cert_sha = hashlib.sha256((cert_pem.strip() + "\n").encode()).hexdigest()
            controller.cert_keys = {"1": (cert_sha, key_pem)}
            origin_url = f"http://127.0.0.1:{origin.server_port}"
            active = release(1, origin_url, origin_url, cert_pem, key_pem)
            snapshot = json.loads(active["payload_json"])
            allowed = {"edge.test", "waf.edge.test", "strict.edge.test", "pow.edge.test", "cache.edge.test", "pages.edge.test"}
            snapshot["snapshot"]["routes"] = [entry for entry in snapshot["snapshot"]["routes"]
                                                if entry["site_name"] in allowed]
            snapshot["snapshot"]["routes"].append(route(
                origin_url, 21, "basic.edge.test", basic_auth_enabled=True,
                basic_auth_username="alice", basic_auth_password="fixture-password",
            ))
            snapshot["snapshot"]["waf"]["bindings"] = [entry
                for entry in snapshot["snapshot"]["waf"]["bindings"]
                if entry["route_id"] in {7, 8}]
            active["payload_json"] = json.dumps(snapshot)
            active["payload_checksum"] = hashlib.sha256(active["payload_json"].encode()).hexdigest()
            snapshot["snapshot"]["routes"].extend([
                route(origin_url, 22, "rate.edge.test", limit_req_per_ip="1r/m"),
                route(origin_url, 23, "concurrency.edge.test", limit_conn_per_ip=1),
            ])
            # Recompute after adding routes, preserving the Controller's hash contract.
            active["payload_json"] = json.dumps(snapshot)
            active["payload_checksum"] = hashlib.sha256(active["payload_json"].encode()).hexdigest()
            controller.active = active
            controller.pages = make_pages(1, b"http3 pages deployment")
            controller.pages_catalog = True
            controller.pages_download_gate = threading.Event()
            controller.pages_download_gate.set()
            # Same persisted performance fixture used by the existing e2e suite.
            policy = json.loads(Path(__file__).with_name("performance_policy.json").read_text())
            controller.performance = {**policy, "ofc_disk_capacity_mib": 0, "ofc_memory_capacity_mib": 64}
            (state / "performance-policy.json").write_text(json.dumps({"settings": controller.performance}))
            http_port, tls_port = unused_port(), unused_port()
            udp_port = unused_port(kind=socket.SOCK_DGRAM)
            logfile = root / "edge.log"
            args = [edge_binary, "run", "--server-url", f"http://127.0.0.1:{controller.server_port}",
                    "--token-file", str(token), "--state-dir", str(state),
                    "--http-listen", f"127.0.0.1:{http_port}",
                    "--tls-listen", f"127.0.0.1:{tls_port}",
                    "--http3-listen", f"127.0.0.1:{udp_port}",
                    "--http3-advertise-port", "443", "--ofc-peer-port", "0",
                    "--offline-tls-key-file", str(offline_key)]
            env = {**os.environ, "NO_PROXY": "*", "no_proxy": "*",
                   "RUST_LOG": "openflare_edge::proxy::http3=debug,info"}

            def probe(host="edge.test", path="/fixture", *, method="GET", body=None,
                      headers=(), sni=None, ca=None, bind=None, repeat=1, body_file=None,
                      listen=None, timeout_seconds=8, trailers=(), response_before_finish=False,
                      resume_body_after_marker=None, trailers_after_marker=None,
                      resume_body_after_headers=False, empty_data_before_body=False,
                      before_response_read_marker=None, before_response_read_release_marker=None):
                target_port = udp_port if listen is None else listen
                command = [h3_binary, "--listen", f"127.0.0.1:{target_port}", "--ca", str(ca or certificate),
                           "--sni", sni or host, "--host", host, "--path", path,
                           "--method", method]
                if repeat != 1:
                    command.extend(["--repeat", str(repeat)])
                if empty_data_before_body:
                    command.append("--empty-data-before-body")
                if resume_body_after_headers:
                    command.append("--resume-body-after-headers")
                if response_before_finish:
                    command.append("--response-before-finish")
                if timeout_seconds != 8:
                    command.extend(["--timeout-seconds", str(timeout_seconds)])
                if bind is not None:
                    command.extend(["--bind", bind])
                for header in headers:
                    command.extend(["--header", header])
                for trailer in trailers:
                    command.extend(["--trailer", trailer])
                if resume_body_after_marker is not None:
                    command.extend(["--resume-body-after-marker", str(resume_body_after_marker)])
                if trailers_after_marker is not None:
                    command.extend(["--trailers-after-marker", str(trailers_after_marker)])
                if before_response_read_marker is not None:
                    command.extend(["--before-response-read-marker", str(before_response_read_marker)])
                if before_response_read_release_marker is not None:
                    command.extend(["--before-response-read-release-marker", str(before_response_read_release_marker)])
                if body is not None:
                    command.extend(["--body", body])
                if body_file is not None:
                    command.extend(["--body-file", str(body_file)])
                completed = subprocess.run(command, env=env, text=True, capture_output=True,
                                           timeout=max(15, timeout_seconds + 5))
                assert completed.returncode == 0, (
                    f"HTTP/3 client failed ({completed.returncode}): "
                    f"stdout={completed.stdout!r}; stderr={completed.stderr!r}"
                )
                return json.loads(completed.stdout)

            def probe_with_tls_startup_retry(host, path, *, ca):
                if edge.poll() is not None:
                    return None
                try:
                    return probe(host, path, ca=ca)
                except AssertionError as error:
                    # A newly bound UDP socket may precede authorized TLS key
                    # rehydration. Do not retry other TLS/protocol failures.
                    if "no server certificate chain resolved" in str(error):
                        return None
                    raise

            def tcp_fallback(protocol="--http2"):
                command = ["curl", "--noproxy", "*", "-sS", "--max-time", "4", "--cacert", str(certificate),
                           "--resolve", f"edge.test:{tls_port}:127.0.0.1", protocol,
                           "-w", "\n%{http_code}\n%{http_version}",
                           f"https://edge.test:{tls_port}/fallback"]
                result = subprocess.run(command, env=env, text=True, capture_output=True,
                                        timeout=8, check=True)
                return result.stdout.rsplit("\n", 2)

            with logfile.open("w") as log:
                edge = subprocess.Popen(args, env=env, stdout=log, stderr=subprocess.STDOUT)
                try:
                    wait_for(lambda: (state / "ready.json").is_file() and
                             any(item["result"] == "success" for item in controller.applies), seconds=50)
                    ready = json.loads((state / "ready.json").read_text())
                    assert ready["pid"] == edge.pid
                    print("PASS real Edge registered at Controller and committed snapshot", flush=True)

                    plain = tcp_fallback("--http1.1")
                    assert plain[0] == "origin.test /fallback" and plain[1:] in (["200", "1"], ["200", "1.1"]), plain
                    h2 = tcp_fallback("--http2")
                    assert h2[0] == "origin.test /fallback" and h2[1:] == ["200", "2"], h2
                    print("PASS HTTPS/TCP fallback on HTTP/1.1 and HTTP/2", flush=True)

                    response = probe(path="/probe?mode=h3")
                    assert response["status"] == 200 and response["body"] == "origin.test /probe?mode=h3", response
                    assert response["headers"]["alt-svc"] == 'h3=":443"; ma=300', response
                    assert not any(origin.forwarded_private_header), "internal relay identity leaked to an origin"
                    print("PASS real QUIC GET -> native Pingora Custom Session -> origin, NAT Alt-Svc and private header isolation", flush=True)
                    for raw_target in ("/encoded/%2F/path?x=%252e", "/slash%2fresource", "/public/%2e%2e/private?x=%252f"):
                        raw = probe(path=raw_target)
                        assert raw["status"] == 200 and raw["body"] == f"origin.test {raw_target}", (raw_target, raw)
                    print("PASS H3 path percent-encoding and query are forwarded unchanged", flush=True)
                    forged_path = probe(path="/unmodified", headers=[
                        "x-openflare-internal-h3-raw-target: /hidden-override"])
                    assert forged_path["status"] == 200 and forged_path["body"] == "origin.test /unmodified", forged_path
                    print("PASS client-forged private URI restoration header is ignored", flush=True)
                    rejected = probe(path="/invalid-get-body", method="GET", body="bad-get-body")
                    assert rejected["status"] == 400, rejected
                    assert "/invalid-get-body" not in origin.origins
                    oversized = probe(path="/oversized", method="POST",
                                      headers=["content-length: 268435457"])
                    assert oversized["status"] == 413, oversized
                    assert "/oversized" not in origin.post_attempts
                    print("PASS HTTP/3 rejects hidden GET bodies and oversized declared requests before proxying", flush=True)
                    for invalid_headers in (
                        ["content-length: abc"],
                        ["content-length: 1", "content-length: 2"],
                        ["connection: close"],
                        ["transfer-encoding: chunked"],
                        ["te: gzip"],
                        ["host: wrong.example"],
                    ):
                        try:
                            probe(path="/invalid-h3-field", headers=invalid_headers)
                        except AssertionError as error:
                            # The client may reject a malformed field before
                            # transmission; otherwise the Edge resets the stream.
                            assert (
                                "Failed to build request headers" in str(error)
                                or "Remote reset: H3_MESSAGE_ERROR" in str(error)
                            ), (invalid_headers, error)
                        else:
                            raise AssertionError(f"malformed HTTP/3 fields accepted: {invalid_headers}")
                    assert "/invalid-h3-field" not in origin.origins
                    for expected, payload in (("3", "ab"), ("1", "ab"), ("0", "z")):
                        try:
                            probe(path="/invalid-length", method="POST",
                                  body=payload, headers=[f"content-length: {expected}"])
                        except AssertionError as error:
                            assert "Remote reset: H3_MESSAGE_ERROR" in str(error), (expected, error)
                        else:
                            raise AssertionError(f"invalid Content-Length={expected} accepted")
                    assert "/invalid-length" not in origin.post_attempts
                    valid = probe(path="/waf-body-fixture", method="POST", body="data",
                                  headers=["content-length: 4", "content-length: 4"])
                    assert valid["status"] == 200 and valid["body"] == "data", valid
                    try:
                        probe(path="/length-zero-early", method="POST",
                              headers=["content-length: 0"], body="x",
                              response_before_finish=True)
                    except AssertionError as error:
                        assert "Remote reset: H3_MESSAGE_ERROR" in str(error), error
                    else:
                        raise AssertionError("excess DATA with Content-Length: 0 was accepted")
                    assert "/length-zero-early" not in origin.post_attempts
                    print("PASS HTTP/3 rejects excess DATA for Content-Length: 0 before request FIN", flush=True)
                    print("PASS malformed headers/Host, mismatched and matching duplicate Content-Length", flush=True)
                    if os.environ.get("OPENFLARE_H3_EMPTY_DATA") == "1":
                        # Re-run hyperium/h3#372 when evaluating a published h3 update.
                        empty = probe(path="/waf-body-fixture", method="POST",
                                      body="abc", headers=["content-length: 3"],
                                      empty_data_before_body=True)
                        assert empty["status"] == 200 and empty["body"] == "abc", empty
                        print("PASS empty DATA before nonempty DATA", flush=True)
                    for spelling in ("trailers", "Trailers", "TRAILERS"):
                        allowed = probe(path="/te-case", headers=[f"te: {spelling}"])
                        assert allowed["status"] == 200 and allowed["body"] == "origin.test /te-case", (spelling, allowed)
                    print("PASS HTTP/3 TE: trailers values are case-insensitive", flush=True)
                    cookies = probe(path="/cookies", headers=[
                        "cookie: first=1", "x-app-label: blue", "cookie: second=2", "x-app-label: green",
                    ])
                    assert cookies["body"] == "first=1; second=2", cookies
                    assert cookies["headers"]["x-app-labels"] == "blue, green", cookies
                    multi = probe(path="/set-cookies")
                    assert multi["status"] == 200 and multi["set_cookies"] == [
                        "a=1; Path=/", "b=2; HttpOnly"], multi
                    assert multi["headers"]["x-report-title"] == "weekly", multi
                    assert "x-real-ip" not in multi["headers"], multi
                    ranged = probe(path="/range", headers=["range: bytes=2-5"])
                    assert ranged["status"] == 206 and ranged["body"] == "2345", ranged
                    assert ranged["headers"]["content-range"] == "bytes 2-5/8", ranged
                    unchanged = probe(path="/etag", headers=['if-none-match: "fixture"'])
                    assert unchanged["status"] == 304 and unchanged["body"] == "", unchanged
                    head = probe(path="/head", method="HEAD")
                    assert head["status"] == 200 and head["body"] == "", head
                    assert head["headers"]["x-head-fixture"] == "yes", head
                    print("PASS multiple Cookie/Set-Cookie, HEAD, Range 206, validators 304", flush=True)
                    early_hints = probe(path="/early-hints-then-close")
                    assert early_hints["status"] == 502, early_hints
                    print("PASS HTTP/3 103 Early Hints does not suppress final upstream error", flush=True)

                    unauth = probe("basic.edge.test", "/private")
                    assert unauth["status"] == 401, unauth
                    auth = base64.b64encode(b"alice:fixture-password").decode()
                    authenticated = probe("basic.edge.test", "/private",
                                          headers=[f"authorization: Basic {auth}"])
                    assert authenticated["status"] == 200 and authenticated["body"] == "basic.edge.test /private", authenticated
                    print("PASS HTTP/3 Basic authentication enforced through Pingora", flush=True)
                    pages_headers = [f"authorization: Basic {auth}"]
                    def pages_ready():
                        response = probe("pages.edge.test", "/", headers=pages_headers)
                        return response if response["status"] == 200 else None
                    page = wait_for(pages_ready, seconds=35)
                    assert page["body"] == "http3 pages deployment", page
                    pages_unauth = probe("pages.edge.test", "/")
                    assert pages_unauth["status"] == 401, pages_unauth
                    print("PASS Pages deployment served over H3 after Controller materialization, with Basic Auth", flush=True)
                    # Token bucket intentionally starts with a burst allowance:
                    # at 1r/m its existing policy admits six immediate requests.
                    rates = [probe("rate.edge.test", f"/rate-{index}")["status"] for index in range(8)]
                    assert rates[:6] == [200] * 6 and rates[6:] == [429, 429], rates
                    print("PASS HTTP/3 per-site per-IP request-rate limit", flush=True)
                    with ThreadPoolExecutor(max_workers=2) as clients:
                        origin.slow_h3_entered.clear()
                        origin.slow_h3_release.clear()
                        busy = clients.submit(probe, "concurrency.edge.test", "/slow-h3")
                        try:
                            wait_for(origin.slow_h3_entered.is_set, seconds=7)
                            overload = probe("concurrency.edge.test", "/overload")
                            assert overload["status"] == 503, overload
                        finally:
                            origin.slow_h3_release.set()
                        finished = busy.result(timeout=12)
                        assert finished["status"] == 200 and finished["body"] == "slow-origin-ok", finished
                    print("PASS HTTP/3 concurrent connection limit and recovery", flush=True)
                    origin_before = origin.origins.get("/cache-test", 0)
                    cached = [probe("cache.edge.test", "/cache-test") for _ in range(3)]
                    assert all(row["status"] == 200 for row in cached), cached
                    cache_hits = origin.origins.get("/cache-test", 0) - origin_before
                    assert cache_hits == 1, (cached, cache_hits)
                    print("PASS HTTP/3 shared Pingora/OFC cache reuses one origin fill", flush=True)
                    multiplex = probe(path="/reuse-h3", repeat=16)
                    assert multiplex["status"] == 200 and multiplex["repeat"] == 16
                    assert multiplex["body"] == "origin.test /reuse-h3", multiplex
                    with ThreadPoolExecutor(max_workers=8) as clients:
                        parallel = list(clients.map(lambda i: probe(path=f"/parallel-{i}"), range(32)))
                    assert all(result["status"] == 200 for result in parallel), parallel
                    print("PASS H3 16 sequential streams on one QUIC connection and 32 parallel handshakes", flush=True)
                    if os.environ.get("OPENFLARE_H3_NETWORK_TESTS") == "1":
                        from http3_network import run_network_trials
                        run_network_trials(probe, edge.pid, udp_port, root, tcp_fallback)
                        # Overlapping SO_REUSEPORT groups have a separate
                        # acceptance gate. Tests demonstrate that established
                        # QUIC flows can time out when another worker binds;
                        # keep ordinary transport/CI tests independent.
                        if os.environ.get("OPENFLARE_H3_OVERLAP_TESTS") == "1":
                            from http3_network import run_overlapping_process_trial
                            overlap_trials = int(os.environ.get("OPENFLARE_H3_OVERLAP_TRIALS", "3"))
                            assert 1 <= overlap_trials <= 5
                            for trial in range(overlap_trials):
                                run_overlapping_process_trial(
                                    probe, origin, edge, args, env, root, udp_port, trial=trial)
                        seconds = int(os.environ.get("OPENFLARE_H3_SOAK_SECONDS", "0"))
                        if seconds:
                            from http3_network import run_sustained_trial
                            run_sustained_trial(probe, controller, edge.pid, udp_port,
                                                seconds=seconds)
                    large_body = "request-stream-" * 16000
                    body_path = root / "large-request-body.txt"
                    body_path.write_text(large_body)
                    for declared in (True, False):
                        streamed = probe(path="/waf-body-fixture", method="POST",
                            body_file=body_path, headers=[f"content-length: {len(large_body)}"] if declared else [])
                        assert streamed["status"] == 200 and streamed["body"] == large_body, (declared, streamed["status"])
                    large_response = probe(path="/large-h3-response")
                    assert large_response["status"] == 200 and large_response["body"] == "response-stream-" * 16000
                    print("PASS HTTP/3 bounded 240KiB request/response streams, known and unknown lengths", flush=True)
                    # Undeclared uploads stream through H3Session. The WAF
                    # still inspects and replays a bounded prefix; the rest
                    # must reach Pingora without an ingress-wide eager buffer.
                    larger_body = b"abcdefghijklmnop" * (2 * 1024 * 1024 // 16)
                    larger_path = root / "undeclared-2mib.bin"
                    larger_path.write_bytes(larger_body)
                    unstated = probe(path="/waf-body-fixture", method="POST",
                                     body_file=larger_path, timeout_seconds=18)
                    assert unstated["status"] == 200 and unstated["body"].encode() == larger_body, unstated["status"]
                    print("PASS HTTP/3 undeclared 2MiB POST replays through Pingora WAF", flush=True)
                    over_limit = root / "undeclared-over-limit.bin"
                    over_limit.write_bytes(b"A" * (8 * 1024 * 1024 + 1))
                    rejected = probe(path="/waf-body-fixture", method="POST",
                                     body_file=over_limit, timeout_seconds=26)
                    assert rejected["status"] == 413, rejected["status"]
                    print("PASS HTTP/3 undeclared upload limit of 8 MiB", flush=True)
                    # Origin response headers are flushed after a bounded
                    # inspection prefix, while request FIN remains pending.
                    # The origin must still receive the complete remaining body.
                    early_marker = origin.early_h3_headers_marker
                    # Exercise repeated QUIC streams after the UDP workload:
                    # every response must start with HEADERS even when the origin
                    # returns 200 while the upload is still in progress.
                    for attempt in range(12):
                        early_marker.unlink(missing_ok=True)
                        origin.early_h3_received = None
                        early = probe(path="/early-h3-headers", method="POST",
                                      body_file=body_path, headers=[f"content-length: {len(large_body)}"],
                                      resume_body_after_marker=early_marker, timeout_seconds=18)
                        assert early["status"] == 200 and early["body"] == "ok", (attempt, early)
                        assert early_marker.is_file() and origin.early_h3_received == large_body.encode(), attempt
                    print("PASS 12 consecutive early origin responses preserve H3 framing and upload DATA", flush=True)
                    for method in ("POST", "PUT", "PATCH"):
                        # The client must receive final HEADERS before it
                        # resumes DATA. An origin-side marker alone is insufficient.
                        early_marker.unlink(missing_ok=True)
                        origin.early_h3_received = None
                        try:
                            early = probe(path="/early-h3-headers", method=method,
                                          body_file=body_path,
                                          resume_body_after_headers=True,
                                          timeout_seconds=18)
                        except AssertionError as error:
                            raise AssertionError(
                                f"{method} open-body stall: origin marker={early_marker.is_file()}, "
                                f"origin attempts={origin.post_attempts[-4:]}, "
                                f"origin request headers={origin.method_headers[-3:]}"
                            ) from error
                        assert early["status"] == 200 and early["body"] == "ok", (method, early)
                        assert early_marker.is_file() and origin.early_h3_received == large_body.encode(), method
                        origin_headers = next(headers for m, path, headers in reversed(origin.method_headers)
                                              if m == method and path == "/early-h3-headers")
                        assert origin_headers.get("Transfer-Encoding", "").lower() == "chunked", (method, origin_headers)
                        assert "Content-Length" not in origin_headers, (method, origin_headers)
                    print("PASS H3 client receives HEADERS before resuming undeclared POST/PUT/PATCH", flush=True)
                    for method, expected in (("OPTIONS", "options"), ("DELETE", "deleted")):
                        response = probe(path="/bodyless", method=method)
                        assert response["status"] == 200 and response["body"] == expected, (method, response)
                        origin_headers = next(headers for m, path, headers in reversed(origin.bodyless_headers)
                                              if m == method and path == "/bodyless")
                        assert origin_headers.get("Connection", "").lower() != "close", (method, origin_headers)
                    print("PASS bodyless H3 OPTIONS/DELETE preserve normal H1 keepalive", flush=True)
                    # Wait for the native adapter to stage origin HEADERS, then
                    # send DATA exceeding Content-Length. The client must see
                    # an explicit framing rejection, never the origin's 200 or
                    # a silent stream reset.
                    early_marker.unlink(missing_ok=True)
                    mismatch_release = root / "h3-mismatched-length-release.marker"
                    mismatch_release.unlink(missing_ok=True)
                    log_offset = logfile.stat().st_size
                    with ThreadPoolExecutor(max_workers=1) as clients:
                        pending = clients.submit(probe, path="/early-h3-headers", method="POST",
                            body_file=body_path,
                            headers=[f"content-length: {len(large_body) - 1024}"],
                            resume_body_after_marker=mismatch_release, timeout_seconds=18)
                        try:
                            wait_for(lambda: (b"HTTP/3 Custom Session staged early response HEADERS" in
                                    logfile.read_bytes()[log_offset:]) or pending.done(), seconds=12)
                            assert not pending.done(), pending.result()
                            mismatch_release.write_text("resume upload after native HEADERS")
                            try:
                                pending.result(timeout=12)
                            except AssertionError as error:
                                assert "Remote reset: H3_MESSAGE_ERROR" in str(error), error
                            else:
                                raise AssertionError("streamed Content-Length overflow was accepted")
                        finally:
                            mismatch_release.write_text("release paused client on exit")
                    print("PASS early origin success cannot conceal streamed Content-Length overflow", flush=True)
                    # The origin sends its 32 MiB response before it consumes
                    # the remainder of an 8 MiB H3 upload. This exercises native
                    # Pingora bidirectional flow control, without an H2 relay.
                    upload = b"post-stream-" * 720000
                    upload_path = root / "early-large-upload.bin"
                    upload_path.write_bytes(upload)
                    early_marker.unlink(missing_ok=True)
                    early_large = probe(path="/early-large-response", method="POST",
                        body_file=upload_path, headers=[f"content-length: {len(upload)}"],
                        resume_body_after_marker=early_marker, timeout_seconds=50)
                    assert early_large["status"] == 200 and len(early_large["body"]) == 32 * 1024 * 1024
                    assert origin.early_large_received == upload
                    print("PASS early 32MiB origin response during 8MiB streaming H3 upload", flush=True)
                    # No FIN is sent while the origin produces a response
                    # larger than the 64 MiB spool cap. The native session must reject
                    # bounded resource exhaustion, not stall waiting for H3 FIN.
                    early_marker.unlink(missing_ok=True)
                    over_limit = probe(path="/early-overflow-response", method="POST",
                        body_file=body_path, headers=[f"content-length: {len(large_body)}"],
                        response_before_finish=True, timeout_seconds=26)
                    assert over_limit["status"] == 503, over_limit["status"]
                    print("PASS bounded native early-response spool rejects excess bytes before H3 FIN", flush=True)
                    early_marker.unlink()
                    response_marker = root / "h3-native-response-headers.marker"
                    response_marker.unlink(missing_ok=True)
                    log_offset = logfile.stat().st_size
                    with ThreadPoolExecutor(max_workers=1) as clients:
                        pending = clients.submit(probe, path="/early-h3-headers", method="POST",
                            body_file=body_path, headers=[f"content-length: {len(large_body)}"],
                            trailers=["x-late: one", "x-late: two"],
                            resume_body_after_marker=early_marker,
                            trailers_after_marker=response_marker, timeout_seconds=18)
                        try:
                            # The origin marker alone does not prove that
                            # Pingora has received and staged the HEADERS.
                            # Hold H3 trailers until the native Custom Session
                            # confirms staging, preventing a scheduling false pass.
                            def early_response_headers_observed():
                                return (b"HTTP/3 Custom Session staged early response HEADERS" in
                                        logfile.read_bytes()[log_offset:]) or pending.done()
                            wait_for(early_response_headers_observed, seconds=12)
                            assert not pending.done(), pending.result()
                            assert early_marker.is_file(), "origin did not send early HEADERS"
                            response_marker.write_text("origin emitted response HEADERS")
                            early_with_trailers = pending.result(timeout=12)
                        finally:
                            # Keep test failure cleanup bounded if the relay
                            # stalls; the probe will still report its failure.
                            response_marker.write_text("release test probe")
                    assert early_with_trailers["status"] == 200 and early_with_trailers["body"] == "ok", early_with_trailers
                    print("PASS valid late H3 trailers after upstream early HEADERS", flush=True)
                    # A valid request trailer is accepted by HTTP/3 and discarded
                    # by the intermediary because Pingora has no trailer sink.
                    for declared in (True, False):
                        valid_trailer = probe(path="/waf-body-fixture", method="POST",
                            body_file=body_path, trailers=["x-unexpected: trailer"],
                            headers=[f"content-length: {len(large_body)}"] if declared else [])
                        assert valid_trailer["status"] == 200, (declared, valid_trailer)
                    tiny_trailer = probe(path="/waf-body-fixture", method="POST",
                        body="tiny", headers=["content-length: 4", "te: trailers", "trailer: x-unexpected"],
                        trailers=["x-unexpected: trailer"])
                    assert tiny_trailer["status"] == 200, tiny_trailer
                    assert not any(origin.forwarded_private_header), origin.forwarded_private_header
                    print("PASS valid HTTP/3 request trailers for eager and streamed uploads", flush=True)
                    methods = [
                        ("OPTIONS", None, "/options", "options"),
                        ("PUT", "put-body", "/waf-body-fixture", "put-body"),
                        ("PATCH", "patch-body", "/waf-body-fixture", "patch-body"),
                        ("DELETE", None, "/delete", "deleted"),
                    ]
                    before_methods = len(origin.method_headers)
                    for method, body, path, expected in methods:
                        result = probe(path=path, method=method, body=body,
                                       headers=[f"content-length: {len(body)}"] if body is not None else [])
                        assert result["status"] == 200 and result["body"] == expected, (method, result, origin.method_headers)
                    actual_methods = [(method, path) for method, path, _ in origin.method_headers[before_methods:]]
                    assert actual_methods == [("PUT", "/waf-body-fixture"),
                                              ("PATCH", "/waf-body-fixture")], actual_methods
                    print("PASS HTTP/3 OPTIONS, PUT, PATCH and DELETE method preservation", flush=True)
                    challenge = probe("pow.edge.test", "/")
                    assert challenge["status"] == 200 and "custom pow pow.edge.test" in challenge["body"], challenge
                    print("PASS HTTP/3 PoW challenge uses the existing Pingora policy", flush=True)
                    # Static PoW resources are handled locally by Pingora with
                    # no upstream reader. The H3 adapter must validate FIN and
                    # trailers before committing the local 200 response.
                    pow_static_path = "/.within.website/x/cmd/anubis/static/img/openflare-mark.svg"
                    pow_payload = root / "pow-static-post.bin"
                    pow_payload.write_bytes(b"P" * 65537)
                    local_asset = probe("pow.edge.test", pow_static_path, method="POST",
                                        body_file=pow_payload, headers=["content-length: 65537"], timeout_seconds=18)
                    assert local_asset["status"] == 200 and "svg" in local_asset["body"].lower(), local_asset
                    assert pow_static_path not in origin.post_attempts
                    trailer_asset_path = "/.within.website/x/cmd/anubis/static/css/xess.css"
                    trailer_asset = probe("pow.edge.test", trailer_asset_path, method="POST",
                                          body_file=pow_payload, headers=["content-length: 65537"],
                                          trailers=["x-late: valid"], timeout_seconds=18)
                    assert trailer_asset["status"] == 200, trailer_asset
                    # The local Pingora path logs before invoking finish().
                    # Confirm the Controller receives the final status, not 0.
                    def local_pow_status_logged(path, expected):
                        return any(
                            row.get("host") == "pow.edge.test"
                            and row.get("path", "").endswith(path)
                            and row.get("status_code") == expected
                            for heartbeat in controller.heartbeats
                            for row in heartbeat.get("access_logs", [])
                        )
                    # The controller receives access logs asynchronously. Allow
                    # the same startup margin as the Pages materialization check.
                    wait_for(lambda: local_pow_status_logged(pow_static_path, 200)
                             and local_pow_status_logged(trailer_asset_path, 200), seconds=35)
                    print("PASS local PoW streamed H3 responses with valid request trailers", flush=True)

                    denied = probe("waf.edge.test", "/private",
                                   headers=["cf-connecting-ip: 8.8.8.8", "x-forwarded-for: 8.8.8.8",
                                            "x-openflare-internal-h3-auth: forged"])
                    assert denied["status"] == 403 and "waf blocked" in denied["body"], denied
                    print("PASS HTTP/3 WAF IP block cannot be bypassed with forged forwarded headers", flush=True)
                    allowed = probe("waf.edge.test", "/different-client",
                                    headers=["cf-connecting-ip: 127.0.0.1", "x-forwarded-for: 127.0.0.1"],
                                    bind="127.0.0.42")
                    assert allowed["status"] == 200 and allowed["body"] == "waf.edge.test /different-client", allowed
                    wait_for(lambda: any(
                        row["host"] == "waf.edge.test" and row.get("remote_addr") == "127.0.0.42"
                        for heartbeat in controller.heartbeats for row in heartbeat.get("access_logs", [])
                    ), seconds=18)
                    print("PASS WAF and Controller access logs preserve actual QUIC peer 127.0.0.42", flush=True)

                    harmless = json.dumps({"message": "quarterly plan"})
                    good = probe("strict.edge.test", "/waf-body-fixture", method="POST",
                                 body=harmless, headers=["content-type: application/json"])
                    assert good["status"] == 200 and good["body"] == harmless, good
                    malicious = json.dumps({"template": "{% sample %}"})
                    attack = probe("strict.edge.test", "/waf-body-fixture", method="POST",
                                   body=malicious, headers=["content-type: application/json"])
                    assert attack["status"] == 403, attack
                    print("PASS real HTTP/3 streaming POST and ModSecurity request-body blocking", flush=True)

                    wrong_host = probe("basic.edge.test", "/private", sni="edge.test")
                    assert wrong_host["status"] == 421, wrong_host
                    print("PASS cross-origin HTTP/3 stream rejected with 421", flush=True)

                    # Real controller should retain access logging under the native H3 session.
                    audit = wait_for(lambda: next((
                        row["waf"] for heartbeat in controller.heartbeats
                        for row in heartbeat.get("access_logs", [])
                        if row["host"] == "strict.edge.test" and row["path"] == "/waf-body-fixture"
                        and row.get("waf", {}).get("action") == "blocked"
                    ), None), seconds=18)
                    assert "request" not in audit, audit
                    print("PASS H3 WAF audit arrives in controller heartbeat", flush=True)

                    # Rotate the certificate through Controller; new QUIC handshakes
                    # must use the current authorized snapshot and reject the retired key.
                    rotated_cert = root / "rotated.pem"
                    rotated_key = root / "rotated-key.pem"
                    subprocess.run([
                        "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                        "-subj", "/CN=edge.test",
                        "-addext", "subjectAltName=DNS:edge.test,DNS:*.edge.test",
                        "-addext", "basicConstraints=critical,CA:FALSE",
                        "-out", str(rotated_cert), "-keyout", str(rotated_key),
                    ], capture_output=True, check=True)
                    new_pem = rotated_cert.read_text()
                    new_digest = hashlib.sha256((new_pem.strip() + "\n").encode()).hexdigest()
                    controller.cert_keys = {"1": (new_digest, rotated_key.read_text())}
                    rotated_payload = json.loads(active["payload_json"])
                    rotated_payload["assets"]["certificates"]["1"] = {
                        "cert_pem": new_pem, "cert_sha256": new_digest}
                    new_active = dict(active, version="pingora-fixture-2", release_sequence=2,
                                      payload_json=json.dumps(rotated_payload))
                    new_active["payload_checksum"] = hashlib.sha256(new_active["payload_json"].encode()).hexdigest()
                    controller.active = new_active
                    wait_for(lambda: (state / "snapshot.json").is_file() and
                             json.loads((state / "snapshot.json").read_text())["release_sequence"] == 2,
                             seconds=30)
                    def rotated_h3_ready():
                        try:
                            return probe(path="/rotated", ca=rotated_cert)["status"] == 200
                        except AssertionError as error:
                            # Certificate transition is asynchronous: the
                            # newly pinned client may briefly encounter the
                            # previous certificate before the active TLS key
                            # and snapshot converge. Other failures stay fatal.
                            if "BadSignature" in str(error):
                                return False
                            raise
                    wait_for(rotated_h3_ready, seconds=25)
                    retired_probe = subprocess.run([
                        h3_binary, "--listen", f"127.0.0.1:{udp_port}", "--ca", str(certificate),
                        "--sni", "edge.test", "--host", "edge.test", "--path", "/old",
                    ], env=env, text=True, capture_output=True, timeout=15)
                    assert retired_probe.returncode != 0 and (
                        "BadSignature" in retired_probe.stderr or
                        "InvalidCertificate" in retired_probe.stderr or
                        "certificate" in retired_probe.stderr.lower()
                    ), ("old TLS certificate was not rejected by verification", retired_probe.stderr)
                    print("PASS real Controller TLS rotation updates HTTP/3 certificates and rejects previous generation", flush=True)
                    disabled_payload = json.loads(new_active["payload_json"])
                    for entry in disabled_payload["snapshot"]["routes"]:
                        if entry["site_name"] == "edge.test":
                            entry["enable_http2"] = False
                    disabled = dict(new_active, version="pingora-fixture-3", release_sequence=3,
                                    payload_json=json.dumps(disabled_payload))
                    disabled["payload_checksum"] = hashlib.sha256(disabled["payload_json"].encode()).hexdigest()
                    controller.active = disabled
                    wait_for(lambda: json.loads((state / "snapshot.json").read_text())["release_sequence"] == 3,
                             seconds=30)
                    # Persisting a snapshot precedes the in-memory listener
                    # policy update; verify the observable TLS admission state.
                    def http3_admission_disabled():
                        result = subprocess.run([
                            h3_binary, "--listen", f"127.0.0.1:{udp_port}", "--ca", str(rotated_cert),
                            "--sni", "edge.test", "--host", "edge.test", "--path", "/h3-disabled",
                        ], env=env, text=True, capture_output=True, timeout=15)
                        if result.returncode == 0:
                            # A successful TLS/H3 exchange means admission is still live.
                            return False
                        if ("HTTP/3 TLS connection" in result.stderr
                                and "no server certificate chain resolved" in result.stderr):
                            return True
                        raise AssertionError(("unexpected H3 probe failure", result.returncode,
                                              result.stdout, result.stderr))
                    wait_for(http3_admission_disabled, seconds=20)
                    alive = probe("basic.edge.test", "/still-enabled", ca=rotated_cert)
                    assert alive["status"] == 401, alive
                    tcp = subprocess.run([
                        "curl", "--noproxy", "*", "-sS", "--max-time", "4",
                        "--cacert", str(rotated_cert), "--resolve", f"edge.test:{tls_port}:127.0.0.1",
                        "-D", "-", "--http1.1", f"https://edge.test:{tls_port}/fallback",
                    ], env=env, text=True, capture_output=True, timeout=8, check=True)
                    assert "origin.test /fallback" in tcp.stdout and "alt-svc:" not in tcp.stdout.lower(), tcp.stdout
                    print("PASS dynamic site HTTP/2-disable removes HTTP/3 and Alt-Svc without disabling TCP or other H3 sites", flush=True)

                    wait_for(lambda: any((state / "offline-tls").glob("*-*.json")), seconds=25)
                    edge.terminate()
                    try:
                        edge.wait(timeout=8)
                    except subprocess.TimeoutExpired:
                        edge.kill()
                        edge.wait(timeout=5)
                    controller.offline = True
                    edge = subprocess.Popen(args, env=env, stdout=log, stderr=subprocess.STDOUT)
                    offline_h3 = wait_for(lambda: probe_with_tls_startup_retry(
                        "basic.edge.test", "/offline", ca=rotated_cert), seconds=25)
                    assert offline_h3["status"] == 401, offline_h3
                    assert edge.poll() is None
                    print("PASS HTTP/3 offline cold start rehydrates authorized TLS keys without Controller", flush=True)
                    controller.offline = False

                    # Stop Edge during an active QUIC request, then bind the
                    # same UDP socket in a new process. No production service
                    # is involved; this is a local SIGTERM lifecycle probe.
                    origin.slow_h3_entered.clear()
                    origin.slow_h3_release.clear()
                    with ThreadPoolExecutor(max_workers=1) as pool:
                        active = pool.submit(probe, "basic.edge.test", "/slow-h3",
                                             ca=rotated_cert, headers=[f"authorization: Basic {auth}"])
                        try:
                            wait_for(origin.slow_h3_entered.is_set, seconds=7)
                            drain_offset = logfile.stat().st_size
                            edge.terminate()
                            wait_for(lambda: b"HTTP/3 draining active connections" in
                                     logfile.read_bytes()[drain_offset:], seconds=8)
                            origin.slow_h3_release.set()
                            result = active.result(timeout=12)
                            assert result["status"] == 200 and result["body"] == "slow-origin-ok", result
                        finally:
                            origin.slow_h3_release.set()
                    edge.wait(timeout=12)
                    assert edge.returncode is not None
                    edge = subprocess.Popen(args, env=env, stdout=log, stderr=subprocess.STDOUT)
                    # Confirm the restarted QUIC listener using another SNI.
                    # Native H3 sessions share the original Pingora proxy with TCP.
                    wait_for(lambda: (ready := probe_with_tls_startup_retry(
                        "pow.edge.test", "/after-restart", ca=rotated_cert)) is not None
                        and ready["status"] == 200, seconds=25)
                    print("PASS active H3 request survives SIGTERM and UDP listener restarts on same port", flush=True)
                    # edge.test intentionally has H3 disabled at this point;
                    # use the still-enabled, authenticated basic.edge.test.
                    # Keep the H3 POST waiting on FIN when SIGTERM arrives.
                    # The H3 POST is admitted before FIN and may still enter Pingora
                    # while the old process drains QUIC connections.
                    marker = root / "h3-before-finish.marker"
                    release_marker = root / "h3-before-finish.release"
                    marker.unlink(missing_ok=True)
                    release_marker.unlink(missing_ok=True)
                    log_offset = logfile.stat().st_size
                    delayed = subprocess.Popen([
                        h3_binary, "--listen", f"127.0.0.1:{udp_port}",
                        "--ca", str(rotated_cert), "--sni", "basic.edge.test", "--host", "basic.edge.test",
                        "--method", "POST", "--path", "/waf-body-fixture",
                        "--body", "late-relay", "--header", "content-length: 10",
                        "--header", f"authorization: Basic {auth}",
                        "--timeout-seconds", "20", "--before-finish-marker", str(marker),
                        "--before-finish-release-marker", str(release_marker),
                    ], env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                    try:
                        wait_for(lambda: marker.is_file() or delayed.poll() is not None, seconds=9)
                        if not marker.is_file():
                            early_out, early_err = delayed.communicate(timeout=3)
                            raise AssertionError(("H3 fixture exited before DATA marker", delayed.returncode, early_out, early_err))
                        wait_for(lambda: b"HTTP/3 request admitted" in logfile.read_bytes()[log_offset:],
                                 seconds=8)
                        edge.terminate()
                        wait_for(lambda: b"HTTP/3 draining active connections" in
                                 logfile.read_bytes()[log_offset:], seconds=8)
                        release_marker.write_text("SIGTERM drain started; send FIN")
                        delayed_out, delayed_err = delayed.communicate(timeout=19)
                        assert delayed.returncode == 0, (delayed.returncode, delayed_err)
                        delayed_result = json.loads(delayed_out)
                        assert delayed_result["status"] == 200 and delayed_result["body"] == "late-relay", delayed_result
                    finally:
                        if delayed.poll() is None:
                            delayed.kill()
                            delayed.wait(timeout=4)
                    edge.wait(timeout=12)
                    edge = subprocess.Popen(args, env=env, stdout=log, stderr=subprocess.STDOUT)
                    wait_for(lambda: (ready := probe_with_tls_startup_retry(
                        "basic.edge.test", "/late-restart", ca=rotated_cert)) is not None
                        and ready["status"] == 401, seconds=25)
                    print("PASS accepted H3 POST completes direct Pingora request during SIGTERM", flush=True)
                    assert not any(origin.forwarded_private_header), "internal relay headers reached origin"
                    assert edge.poll() is None, "Edge stopped during HTTP/3 acceptance"
                    if sys.platform == "linux":
                        # Exercise the real Pingora SIGQUIT path. QUIC must
                        # stop accepting before Pingora attempts TCP FD handoff,
                        # without waiting for an existing H3 request to finish.
                        origin.slow_h3_entered.clear()
                        origin.slow_h3_release.clear()
                        read_marker = root / "h3-before-response-read.marker"
                        read_release = root / "h3-before-response-read.release"
                        read_marker.unlink(missing_ok=True)
                        read_release.unlink(missing_ok=True)
                        with ThreadPoolExecutor(max_workers=1) as clients:
                            active = clients.submit(probe, "basic.edge.test", "/slow-h3",
                                ca=rotated_cert, headers=[f"authorization: Basic {auth}"],
                                timeout_seconds=35, before_response_read_marker=read_marker,
                                before_response_read_release_marker=read_release)
                            try:
                                wait_for(origin.slow_h3_entered.is_set, seconds=8)
                                wait_for(lambda: read_marker.is_file(), seconds=8)
                                # Establish that this authenticated TCP route advertises
                                # H3 before shutdown, then probe it again during drain.
                                def tcp_alt_svc():
                                    return subprocess.run([
                                        "curl", "--noproxy", "*", "-sS", "--max-time", "4",
                                        "--http1.1", "--cacert", str(rotated_cert),
                                        "--resolve", f"basic.edge.test:{tls_port}:127.0.0.1",
                                        "-H", f"authorization: Basic {auth}",
                                        "-D", "-", f"https://basic.edge.test:{tls_port}/draining-alt-svc",
                                    ], env=env, text=True, capture_output=True, timeout=8, check=True).stdout
                                before_drain = tcp_alt_svc()
                                assert " 200 " in before_drain and "basic.edge.test /draining-alt-svc" in before_drain, before_drain
                                assert "alt-svc:" in before_drain.lower(), before_drain
                                quit_log = logfile.stat().st_size
                                edge.send_signal(signal.SIGQUIT)
                                def quic_before_tcp_handoff():
                                    events = logfile.read_bytes()[quit_log:]
                                    return (b"SIGQUIT received, sending socks" in events) or active.done()
                                wait_for(quic_before_tcp_handoff, seconds=9)
                                events = logfile.read_bytes()[quit_log:]
                                stopped = events.index(b"HTTP/3 draining active connections")
                                handoff = events.index(b"SIGQUIT received, sending socks")
                                assert stopped < handoff, "Pingora began FD handoff before QUIC stopped accepting"
                                assert not active.done(), "SIGQUIT waited for active H3 request to finish"
                                # Old HTTPS/TCP still serves while FD transfer
                                # is pending, but must stop announcing its
                                # admission-disabled QUIC listener.
                                during_drain = tcp_alt_svc()
                                assert " 200 " in during_drain and "basic.edge.test /draining-alt-svc" in during_drain, during_drain
                                assert "alt-svc:" not in during_drain.lower(), during_drain
                                origin.slow_h3_release.set()
                                # The response was already emitted by Edge, but
                                # the client has not consumed it. Premature H3
                                # connection close discards pending QUIC frames.
                                wait_for(lambda: b"HTTP/3 response stream finished" in
                                    logfile.read_bytes()[quit_log:] or active.done(), seconds=8)
                                assert not active.done(), "client read gate unexpectedly released"
                                # Simulate a client that consumes buffered H3
                                # response frames after a short scheduling gap.
                                # Ordering was already fixed by the response
                                # completion event above, not by this hold.
                                threading.Event().wait(0.35)
                                assert b"HTTP/3 connection drain completed" not in logfile.read_bytes()[quit_log:], (
                                    "H3 connection closed before client consumed response"
                                )
                                read_release.write_text("read completed H3 response")
                                response = active.result(timeout=12)
                                assert response["status"] == 200 and response["body"] == "slow-origin-ok", response
                            finally:
                                origin.slow_h3_release.set()
                                read_release.write_text("release paused client on failure")
                        edge.wait(timeout=17)
                        print("PASS SIGQUIT QUIC admission acknowledgement precedes TCP handoff while H3 drains", flush=True)

                        # A real replacement process must receive TCP FDs and
                        # retain native H3 service and the one Pingora proxy after
                        # the TCP FD handoff, without a relay capability file.
                        # Established H3 sessions are not promised to migrate
                        # across overlapping SO_REUSEPORT UDP sockets.
                        edge = subprocess.Popen(args, env=env, stdout=log, stderr=subprocess.STDOUT)
                        wait_for(lambda: (reply := probe_with_tls_startup_retry(
                            "pow.edge.test", "/before-overlap", ca=rotated_cert)) is not None
                            and reply["status"] == 200, seconds=25)
                        replacement = None
                        try:
                            transfer_log = logfile.stat().st_size
                            replacement = subprocess.Popen([*args, "--upgrade"], env=env,
                                                           stdout=log, stderr=subprocess.STDOUT)
                            wait_for(lambda: (state / "openflare-edge-upgrade.sock").exists()
                                     or replacement.poll() is not None, seconds=12)
                            assert replacement.poll() is None, "replacement exited before FD handoff"
                            edge.send_signal(signal.SIGQUIT)
                            wait_for(lambda: b"listener sockets sent" in
                                     logfile.read_bytes()[transfer_log:] or replacement.poll() is not None,
                                     seconds=12)
                            assert replacement.poll() is None, "replacement did not receive TCP FDs"
                            edge.wait(timeout=17)
                            wait_for(lambda: (ready := json.loads((state / "ready.json").read_text()))
                                     .get("pid") == replacement.pid, seconds=10)
                            assert replacement.poll() is None, "replacement exited after handoff"
                            h3_new = probe("cache.edge.test", "/upgrade-new-h3", ca=rotated_cert)
                            assert h3_new["status"] == 200, h3_new
                            tcp = subprocess.run([
                                "curl", "--noproxy", "*", "-sS", "--max-time", "4",
                                "--cacert", str(rotated_cert),
                                "--resolve", f"basic.edge.test:{tls_port}:127.0.0.1",
                                "-D", "-", "-o", "/dev/null",
                                f"https://basic.edge.test:{tls_port}/after-upgrade",
                            ], env=env, text=True, capture_output=True, timeout=8, check=True)
                            assert "HTTP/" in tcp.stdout and " 401 " in tcp.stdout, tcp.stdout
                            # The retired private relay header must be ignored on public
                            # HTTPS, without bypassing the site Basic Auth.
                            invalid = subprocess.run([
                                "curl", "--noproxy", "*", "-sS", "--max-time", "4",
                                "--http2", "--cacert", str(rotated_cert),
                                "--resolve", f"basic.edge.test:{tls_port}:127.0.0.1",
                                "-H", "x-openflare-internal-h3-auth: stale-capability",
                                "-o", "/dev/null", "-w", "%{http_code}",
                                f"https://basic.edge.test:{tls_port}/forged-local-relay",
                            ], env=env, text=True, capture_output=True, timeout=8, check=True)
                            assert invalid.stdout == "401", invalid.stdout
                            print("PASS real TCP FD upgrade retains HTTPS and native Pingora H3 ingress", flush=True)

                            # A fast SIGINT must not wait for the eight-second
                            # QUIC drain if a peer holds its POST before FIN.
                            fast_marker = root / "h3-fast-before-finish.marker"
                            fast_release = root / "h3-fast-before-finish.release"
                            fast_marker.unlink(missing_ok=True)
                            fast_release.unlink(missing_ok=True)
                            fast_log_offset = logfile.stat().st_size
                            fast_client = subprocess.Popen([
                                h3_binary, "--listen", f"127.0.0.1:{udp_port}",
                                "--ca", str(rotated_cert), "--sni", "cache.edge.test",
                                "--host", "cache.edge.test", "--method", "POST",
                                "--path", "/waf-body-fixture", "--body", "fast-h3",
                                "--header", "content-length: 7", "--timeout-seconds", "30",
                                "--before-finish-marker", str(fast_marker),
                                "--before-finish-release-marker", str(fast_release),
                            ], env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
                            try:
                                wait_for(lambda: fast_marker.exists() or fast_client.poll() is not None, seconds=9)
                                assert fast_marker.exists(), "H3 fast-shutdown probe never entered FIN barrier"
                                wait_for(lambda: b"HTTP/3 request admitted" in
                                         logfile.read_bytes()[fast_log_offset:], seconds=8)
                                assert fast_client.poll() is None, "H3 probe left FIN barrier before SIGINT"
                                started = time.monotonic()
                                replacement.send_signal(signal.SIGINT)
                                assert replacement.wait(timeout=5) == 0, "SIGINT Edge exit was not clean"
                                assert time.monotonic() - started < 4, "SIGINT waited for graceful H3 drain"
                                print("PASS SIGINT exits without waiting for in-flight H3 drain", flush=True)
                            finally:
                                fast_release.write_text("release paused H3 client on exit")
                                if fast_client.poll() is None:
                                    fast_client.kill()
                                fast_client.wait(timeout=5)
                        finally:
                            try:
                                stop_edge(replacement, timeout=14)
                            finally:
                                stop_edge(edge, timeout=14)
                except Exception:
                    sys.stderr.write(logfile.read_text()[-16000:])
                    raise
                finally:
                    stop_edge(edge)
    finally:
        controller.shutdown()
        controller.server_close()
        origin.shutdown()
        origin.server_close()


if __name__ == "__main__":
    main(str(Path(sys.argv[1]).resolve()), str(Path(sys.argv[2]).resolve()))
