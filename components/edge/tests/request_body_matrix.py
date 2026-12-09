"""Comprehensive request-body and status-code regression matrix for OpenFlare Edge."""

import base64
from concurrent.futures import ThreadPoolExecutor
import gzip
import hashlib
import http.client
import http.server
import json
from pathlib import Path
import socket
import socketserver
import subprocess
import sys
import threading
import time
import zlib

from smoke_harness import (
    SmokeEdge,
    assert_ws_echo,
    release,
    route,
    start_ws_origin,
    wait_for,
)

ALL_CATEGORIES = (
    "sql_injection",
    "xss",
    "malicious_upload",
    "path_traversal",
    "file_inclusion",
    "command_injection",
    "ssrf",
    "xxe",
    "crlf_injection",
    "csrf",
    "java_injection",
    "java_deserialization",
    "php_injection",
    "php_deserialization",
    "template_injection",
    "generic_injection",
    "malformed_http",
)

INSPECT_LIMIT = 64 * 1024
COMPUTE_LIMIT = 1 << 20
LOGIN_LIMIT = 8192
SITE_MAX_BODY = 64 * 1024 * 1024


def _brotli_uncompressed(data: bytes) -> bytes:
    if not data:
        return b"\x06"
    out = bytearray()
    for offset in range(0, len(data), 65536):
        chunk = data[offset:offset + 65536]
        if offset == 0:
            header = ((len(chunk) - 1) << 4) | (1 << 20)
        else:
            header = ((len(chunk) - 1) << 3) | (1 << 19)
        out.extend(header.to_bytes(3, "little"))
        out.extend(chunk)
    out.append(0x03)
    return bytes(out)


def _all_levels(level):
    return {category: level for category in ALL_CATEGORIES}


def _attack_group(group_id, name, level, *, status_code=403, response_body="", next_node="block", overrides=None):
    nodes = {
        "inspect": {
            "type": "attack_protection",
            "config": {
                "id": group_id + 100,
                "name": name,
                "levels": _all_levels(level),
                "rule_overrides": overrides if overrides is not None else {"934180": "observe" if level == "observe" else "enabled"},
            },
            "next": {"true": "allow", "false": next_node},
        },
        "allow": {"type": "allow"},
    }
    if next_node == "block":
        nodes["block"] = {
            "type": "block",
            "config": {"status_code": status_code, "response_body": response_body},
        }
    elif next_node == "pow":
        nodes["pow"] = {
            "type": "pow",
            "config": {"difficulty": 1, "algorithm": "fast", "session_ttl": 600, "challenge_ttl": 300},
            "next": {"next": "allow"},
        }
    return {
        "id": group_id,
        "name": name,
        "enabled": True,
        "is_global": False,
        "graph": {"entry": "inspect", "nodes": nodes},
    }


def _start_compute_unix_echo(scratch_dir: Path):
    sock_path = scratch_dir / "compute-body-echo.sock"
    if sock_path.exists():
        sock_path.unlink()
    hits = []
    attempts = []

    class ComputeHandler(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass

        def do_GET(self):
            if self.path != "/__barrier":
                self.send_error(404)
                return
            if not self.server.wait_for_prior_requests(self.request):
                self.send_error(503)
                return
            self.send_response(204)
            self.send_header("Content-Length", "0")
            self.end_headers()

        def do_POST(self):
            # Record headers before consuming the body: a reset must not hide
            # requests that were partially delivered to Compute.
            attempts.append(self.path)
            self.server.mark_request_seen(self.request)
            if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
                chunks = []
                while True:
                    line = self.rfile.readline()
                    if not line:
                        return
                    size = int(line.split(b";", 1)[0], 16)
                    if size == 0:
                        break
                    data = self.rfile.read(size)
                    if len(data) < size or self.rfile.read(2) != b"\r\n":
                        return
                    chunks.append(data)
                if self.rfile.readline() != b"\r\n":
                    return
                body = b"".join(chunks)
            else:
                expected = int(self.headers.get("Content-Length", "0"))
                body = self.rfile.read(expected)
                if len(body) < expected:
                    return
            digest = hashlib.sha256(body).hexdigest()
            hits.append((self.path, len(body), digest))
            payload = json.dumps({"method": "POST", "len": len(body), "sha256": digest}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

    class UnixEchoServer(socketserver.ThreadingUnixStreamServer):
        request_queue_size = 128
        daemon_threads = True

        def __init__(self, *args):
            self.request_lock = threading.Lock()
            self.accepted_requests = []
            super().__init__(*args)

        def process_request(self, request, client_address):
            # Registered in accept order, before a worker thread starts.
            with self.request_lock:
                self.accepted_requests.append((request, threading.Event()))
            super().process_request(request, client_address)

        def mark_request_seen(self, request):
            with self.request_lock:
                events = [event for stream, event in self.accepted_requests if stream is request]
            for event in events:
                event.set()

        def process_request_thread(self, request, client_address):
            try:
                super().process_request_thread(request, client_address)
            finally:
                # A connection closed before parsing POST cannot hide a later
                # worker thread behind the acceptance barrier.
                self.mark_request_seen(request)

        def wait_for_prior_requests(self, barrier_request):
            with self.request_lock:
                prior = []
                for request, event in self.accepted_requests:
                    if request is barrier_request:
                        break
                    prior.append(event)
            return all(event.wait(timeout=5) for event in prior)

    server = UnixEchoServer(str(sock_path), ComputeHandler)
    threading.Thread(target=server.serve_forever, daemon=True).start()

    sign_key = scratch_dir / "compute-matrix-sign.pem"
    intent = scratch_dir / "compute-matrix-grant.txt"
    subprocess.run(["openssl", "genpkey", "-algorithm", "ED25519", "-out", str(sign_key)], check=True, capture_output=True)
    pub_raw = subprocess.check_output(
        ["openssl", "pkey", "-in", str(sign_key), "-pubout", "-outform", "DER"]
    )[-32:]

    def wire_b64(data):
        return base64.urlsafe_b64encode(data).rstrip(b"=").decode()

    expires = int(time.time()) + 120
    value = f"of-compute-direct-v1:1:1:1:{expires}"
    intent.write_text(value)
    sig = subprocess.check_output(
        ["openssl", "pkeyutl", "-sign", "-inkey", str(sign_key), "-rawin", "-in", str(intent)]
    )
    grant = f"{value}.{wire_b64(sig)}"
    compute_routes = {
        "compute_releases": [
            {"project_id": 77, "region_id": 1, "deployment_id": 1, "release_sequence": 1, "rolling": False}
        ],
        "compute_routes": [
            {
                "project_id": 77,
                "region_id": 1,
                "deployment_id": 1,
                "release_sequence": 1,
                "rolling": False,
                "replicas": [
                    {
                        "node_id": 1,
                        "deployment_id": 1,
                        "paths": [
                            {
                                "kind": "local_unix",
                                "socket_path": str(sock_path),
                                "ofc_key": wire_b64(pub_raw),
                                "ofc_ready_until": expires,
                                "expires_at": expires,
                                "grant": grant,
                            }
                        ],
                    }
                ],
            }
        ],
    }
    return server, hits, attempts, compute_routes


def _start_wire_recording_origin():
    """Minimal raw TCP origin recording every accepted connection and wire byte (§10.3)."""
    state = {"stop": False, "accepts": 0, "raw_bytes": 0, "requests": []}
    lock = threading.Lock()
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("127.0.0.1", 0))
    srv.listen(32)
    srv.settimeout(0.05)

    def _read_exact(conn, buf, n):
        while len(buf) < n:
            chunk = conn.recv(65536)
            if not chunk:
                return None, buf
            with lock:
                state["raw_bytes"] += len(chunk)
            buf.extend(chunk)
        return bytes(buf[:n]), bytearray(buf[n:])

    def _handle(conn):
        buf = bytearray()
        try:
            conn.settimeout(2.0)
            while True:
                while b"\r\n\r\n" not in buf:
                    chunk = conn.recv(65536)
                    if not chunk:
                        return
                    with lock:
                        state["raw_bytes"] += len(chunk)
                    buf.extend(chunk)
                hdr_end = buf.index(b"\r\n\r\n") + 4
                raw_hdr = bytes(buf[:hdr_end]).decode("latin-1")
                buf = bytearray(buf[hdr_end:])
                lines = raw_hdr.split("\r\n")
                hdr_map = {}
                for line in lines[1:]:
                    if ":" in line:
                        k, v = line.split(":", 1)
                        hdr_map[k.strip().lower()] = v.strip()
                if hdr_map.get("transfer-encoding", "").lower() == "chunked":
                    body_parts = []
                    while True:
                        while b"\r\n" not in buf:
                            chunk = conn.recv(65536)
                            if not chunk:
                                return
                            with lock:
                                state["raw_bytes"] += len(chunk)
                            buf.extend(chunk)
                        line_end = buf.index(b"\r\n")
                        size = int(bytes(buf[:line_end]).split(b";", 1)[0], 16)
                        buf = bytearray(buf[line_end + 2:])
                        if size == 0:
                            while b"\r\n" not in buf and not buf.startswith(b"\r\n"):
                                chunk = conn.recv(65536)
                                if not chunk:
                                    break
                                with lock:
                                    state["raw_bytes"] += len(chunk)
                                buf.extend(chunk)
                            if buf.startswith(b"\r\n"):
                                buf = bytearray(buf[2:])
                            break
                        piece, buf = _read_exact(conn, buf, size + 2)
                        if piece is None:
                            return
                        body_parts.append(piece[:size])
                    body = b"".join(body_parts)
                else:
                    cl = int(hdr_map.get("content-length", "0"))
                    body, buf = _read_exact(conn, buf, cl)
                    if body is None:
                        return
                with lock:
                    state["requests"].append((lines[0], len(body), hashlib.sha256(body).hexdigest()))
                resp_body = json.dumps({"len": len(body), "sha256": hashlib.sha256(body).hexdigest()}).encode()
                conn.sendall(
                    f"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {len(resp_body)}\r\nConnection: keep-alive\r\n\r\n".encode()
                    + resp_body
                )
        finally:
            conn.close()

    def _accept_loop():
        while not state["stop"]:
            try:
                conn, _ = srv.accept()
            except TimeoutError:
                continue
            except OSError:
                break
            with lock:
                state["accepts"] += 1
            threading.Thread(target=_handle, args=(conn,), daemon=True).start()

    threading.Thread(target=_accept_loop, daemon=True).start()
    return srv, state, f"http://127.0.0.1:{srv.getsockname()[1]}"


def _build_matrix_release(smoke: SmokeEdge, seq: int, *, ws_matrix_origin: str, wire_origin: str):
    origin = smoke.origin
    extra_routes = [
        route(origin, 20, "no-waf.edge.test"),
        route(origin, 21, "essential.edge.test", redirect_http=False),
        route(origin, 22, "balanced-all.edge.test"),
        route(origin, 23, "full-strict.edge.test"),
        route(origin, 24, "observe-all.edge.test"),
        route(origin, 25, "custom-block.edge.test"),
        route(origin, 26, "pow-takeover.edge.test"),
        route(origin, 27, "prebypass.edge.test"),
        route(origin, 28, "ua-bypass.edge.test"),
        route(
            "",
            29,
            "compute-limit.edge.test",
            upstreams=[],
            upstream_type="compute",
            compute_project_id=77,
            compute_region_id=1,
        ),
        route(
            origin,
            30,
            "pages-waf.edge.test",
            upstream_type="pages",
            pages_deployment={
                "project_id": 10,
                "entry_file": "index.html",
                "api_proxy_enabled": True,
                "api_proxy_path": "/api",
                "api_proxy_pass": origin,
                "api_proxy_rewrite": "/v1",
            },
        ),
        route(ws_matrix_origin, 31, "ws-matrix.edge.test"),
        route(wire_origin, 32, "wire-guard.edge.test"),
    ]
    extra_groups = [
        _attack_group(21, "matrix-essential", "essential"),
        _attack_group(22, "matrix-balanced", "balanced"),
        _attack_group(23, "matrix-full-strict", "strict"),
        _attack_group(24, "matrix-observe-all", "observe"),
        _attack_group(
            25,
            "matrix-custom-406",
            "balanced",
            status_code=406,
            response_body="custom-waf-406",
        ),
        {
            "id": 26,
            "name": "matrix-pow-takeover",
            "enabled": True,
            "is_global": False,
            "graph": {
                "entry": "inspect",
                "nodes": {
                    "inspect": {
                        "type": "attack_protection",
                        "config": {
                            "id": 126,
                            "name": "pow-body",
                            "levels": {},
                            "rule_overrides": {"934180": "enabled"},
                        },
                        "next": {"true": "allow", "false": "pow"},
                    },
                    "pow": {
                        "type": "pow",
                        "config": {
                            "difficulty": 1,
                            "algorithm": "fast",
                            "session_ttl": 600,
                            "challenge_ttl": 300,
                        },
                        "next": {"next": "allow"},
                    },
                    "allow": {"type": "allow"},
                },
            },
        },
        {
            "id": 27,
            "name": "matrix-ip-prebypass",
            "enabled": True,
            "is_global": False,
            "graph": {
                "entry": "ip",
                "nodes": {
                    "ip": {
                        "type": "ip_match",
                        "config": {"ips": ["127.0.0.1"]},
                        "next": {"true": "allow", "false": "inspect"},
                    },
                    "inspect": {
                        "type": "attack_protection",
                        "config": {
                            "id": 127,
                            "name": "strict-after-ip",
                            "levels": _all_levels("balanced"),
                            "rule_overrides": {"934180": "enabled"},
                        },
                        "next": {"true": "allow", "false": "block"},
                    },
                    "block": {"type": "block", "config": {"status_code": 403}},
                    "allow": {"type": "allow"},
                },
            },
        },
        {
            "id": 28,
            "name": "matrix-ua-prebypass",
            "enabled": True,
            "is_global": False,
            "graph": {
                "entry": "ua",
                "nodes": {
                    "ua": {
                        "type": "ua_check",
                        "config": {"browsers": ["CLI"]},
                        "next": {"true": "allow", "false": "inspect"},
                    },
                    "inspect": {
                        "type": "attack_protection",
                        "config": {
                            "id": 128,
                            "name": "strict-after-ua",
                            "levels": _all_levels("balanced"),
                            "rule_overrides": {"934180": "enabled"},
                        },
                        "next": {"true": "allow", "false": "block"},
                    },
                    "block": {"type": "block", "config": {"status_code": 403}},
                    "allow": {"type": "allow"},
                },
            },
        },
    ]
    extra_bindings = [
        {"route_id": 21, "rule_group_ids": [21]},
        {"route_id": 22, "rule_group_ids": [22]},
        {"route_id": 23, "rule_group_ids": [23]},
        {"route_id": 24, "rule_group_ids": [24]},
        {"route_id": 25, "rule_group_ids": [25]},
        {"route_id": 26, "rule_group_ids": [26]},
        {"route_id": 27, "rule_group_ids": [27]},
        {"route_id": 28, "rule_group_ids": [28]},
        {"route_id": 29, "rule_group_ids": [21]},
        {"route_id": 30, "rule_group_ids": [21]},
        {"route_id": 32, "rule_group_ids": [23]},
    ]
    extra_whitelist = [
        {"domain": "full-strict.edge.test", "path_match": "exact", "path": "/waf-body-fixture/exempt"},
    ]
    return release(
        seq,
        origin,
        smoke.tls_origin,
        smoke.certificate.read_text(),
        smoke.key.read_text(),
        ws_origin=smoke.ws_origin,
        extra_routes=extra_routes,
        extra_groups=extra_groups,
        extra_bindings=extra_bindings,
        extra_whitelist=extra_whitelist,
        trusted_proxy_cidrs=("127.0.0.1/32",),
    )


def _json_padded_payload(target_bytes: int, prefix_obj: dict, filler_key: str = "padding") -> bytes:
    if target_bytes == 0:
        return b""
    if target_bytes < 48:
        return b'"' + (b"x" * (target_bytes - 2)) + b'"' if target_bytes >= 2 else b"0"
    prefix_obj = {**prefix_obj, filler_key: ""}
    base = json.dumps(prefix_obj, ensure_ascii=False).encode("utf-8")
    need = max(0, target_bytes - len(base))
    prefix_obj[filler_key] = "x" * need
    out = json.dumps(prefix_obj, ensure_ascii=False).encode("utf-8")
    return out


def _assert_echo_200(smoke: SmokeEdge, host: str, payload: bytes, *, headers=(), method="POST",
                     path="/echo-body", framing="h1_cl", chunk_size=0, chunk_delay=0.0):
    expected_sha = hashlib.sha256(payload).hexdigest()
    before_hits = len(smoke.origin_server.echo_hits)
    req_headers = tuple(headers)
    if framing == "h1_cl":
        status, _, _, body = smoke.request(
            host, path, method=method, headers=req_headers, data=payload, use_http2=False, binary=True
        )
    elif framing == "h1_chunked":
        chunks = None
        if chunk_size > 0 and payload:
            chunks = [payload[i:i + chunk_size] for i in range(0, len(payload), chunk_size)]
        status, _, body, _ = smoke.raw_h1(
            host,
            method=method,
            path=path,
            headers=req_headers,
            body=payload if chunks is None else None,
            chunks=chunks,
            chunked=True,
            chunk_delay=chunk_delay,
        )
    elif framing == "h2_cl":
        status, _, _, body = smoke.request(
            host, path, method=method, headers=req_headers, data=payload, use_http2=True, binary=True
        )
    elif framing == "h2_stream":
        # -T - (with -X POST) streams request body over HTTP/2 without precomputing Content-Length.
        status, _, _, body = smoke.request(
            host,
            path,
            method=method,
            headers=req_headers,
            data=payload,
            use_http2=True,
            binary=True,
            stream_upload=True,
        )
    else:
        raise ValueError(f"unknown framing {framing}")
    assert status == 200, f"expected 200 for {host} {framing} len={len(payload)}, got {status}: {body[:256]!r}"
    decoded = json.loads(body)
    assert decoded["method"] == method, decoded
    assert decoded["len"] == len(payload), (decoded, len(payload))
    assert decoded["sha256"] == expected_sha, (decoded, expected_sha)
    assert len(smoke.origin_server.echo_hits) == before_hits + 1
    assert smoke.origin_server.echo_hits[-1][4] == expected_sha


def _assert_rejected_no_origin(smoke: SmokeEdge, host: str, expected_status: int, payload: bytes, *,
                               headers=(), method="POST", path="/echo-body", framing="h1_cl",
                               chunk_size=0, chunk_delay=0.0, expected_body=None):
    before_hits = len(smoke.origin_server.echo_hits)
    if framing == "h1_cl":
        status, _, body, _ = smoke.raw_h1(
            host, method=method, path=path, headers=headers, body=payload
        )
    elif framing == "h1_chunked":
        chunks = None
        if chunk_size > 0 and payload:
            chunks = [payload[i:i + chunk_size] for i in range(0, len(payload), chunk_size)]
        status, _, body, _ = smoke.raw_h1(
            host,
            method=method,
            path=path,
            headers=headers,
            body=payload if chunks is None else None,
            chunks=chunks,
            chunked=True,
            chunk_delay=chunk_delay,
        )
    elif framing == "h2":
        status, _, _, body = smoke.request(
            host,
            path,
            method=method,
            headers=headers,
            data=payload,
            use_http2=True,
            binary=True,
            allow_stream_abort=True,
        )
    else:
        raise ValueError(f"unknown framing {framing}")
    assert status == expected_status, (
        f"expected {expected_status} for {host} {framing} {path}, got {status}: {body[:256]!r}"
    )
    if expected_body is not None:
        assert body == expected_body.encode() if isinstance(expected_body, str) else body == expected_body
    assert len(smoke.origin_server.echo_hits) == before_hits, (
        f"blocked/rejected request ({expected_status}) unexpectedly reached origin on {host} {path}"
    )


def run_request_body_matrix(smoke: SmokeEdge, *, release_seq=100):
    """Run the full request-body & status-code matrix against an active SmokeEdge."""
    previous_active = smoke.server.active
    previous_compute = getattr(smoke.server, "compute_routes", {})

    if not smoke.server.pages_download_gate.is_set():
        smoke.server.pages_download_gate.set()
        wait_for(lambda: smoke.request("pages.edge.test", headers=("Authorization: Basic YWxpY2U6Zml4dHVyZS1wYXNzd29yZA==",))[0] == 200)

    compute_server = None
    compute_hits = []
    if sys.platform == "linux":
        compute_server, compute_hits, compute_attempts, compute_routes = _start_compute_unix_echo(smoke.path)
        smoke.server.compute_routes = compute_routes

    ws_matrix_sock, ws_matrix_state = start_ws_origin()
    ws_matrix_origin = f"http://127.0.0.1:{ws_matrix_sock.getsockname()[1]}"
    wire_sock, wire_state, wire_origin = _start_wire_recording_origin()

    try:
        smoke.server.active = _build_matrix_release(
            smoke,
            release_seq,
            ws_matrix_origin=ws_matrix_origin,
            wire_origin=wire_origin,
        )
        smoke.wake()
        wait_for(lambda: any(
            log.get("release_sequence") == release_seq and log.get("result") == "success"
            for log in smoke.server.applies
        ))
        wait_for(lambda: smoke.request("full-strict.edge.test", "/test")[0] == 200)

        json_hdr = ("Content-Type: application/json",)
        prob_json_hdr = ("Content-Type: application/problem+json",)
        form_hdr = ("Content-Type: application/x-www-form-urlencoded",)
        xml_hdr = ("Content-Type: application/xml",)
        text_hdr = ("Content-Type: text/plain",)
        bin_hdr = ("Content-Type: application/octet-stream",)

        # ------------------------------------------------------------------
        # 1. Exact Size Boundaries (0 B, 64 KiB - 1, 64 KiB, 64 KiB + 1, 128 KiB, slow chunks, 8 KiB, 1 MiB, 64 MiB)
        # ------------------------------------------------------------------
        for framing in ("h1_cl", "h1_chunked", "h2_cl"):
            _assert_echo_200(smoke, "full-strict.edge.test", b"", headers=json_hdr, framing=framing)
        for size in (1, INSPECT_LIMIT - 1, INSPECT_LIMIT, INSPECT_LIMIT + 1, 128 * 1024):
            payload = _json_padded_payload(size, {"kind": "boundary", "size": size})
            assert len(payload) == size
            for framing in ("h1_cl", "h1_chunked", "h2_cl"):
                _assert_echo_200(smoke, "full-strict.edge.test", payload, headers=json_hdr, framing=framing)
        # HTTP/2 streaming without explicit Content-Length header
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            _json_padded_payload(128 * 1024, {"kind": "h2stream"}),
            headers=json_hdr,
            framing="h2_stream",
        )

        # Multi-chunk delayed streaming (< 64 KiB, exact 64 KiB, crossing 64 KiB boundary, and split attack)
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            _json_padded_payload(48 * 1024, {"kind": "sub64kchunks"}),
            headers=json_hdr,
            framing="h1_chunked",
            chunk_size=16 * 1024,
            chunk_delay=0.005,
        )
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            _json_padded_payload(INSPECT_LIMIT, {"kind": "exact64kchunks"}),
            headers=json_hdr,
            framing="h1_chunked",
            chunk_size=16 * 1024,
            chunk_delay=0.005,
        )
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            _json_padded_payload(96 * 1024, {"kind": "cross64kchunks"}),
            headers=json_hdr,
            framing="h1_chunked",
            chunk_size=12 * 1024,
            chunk_delay=0.005,
        )
        split_attack_chunks = [
            b'{"template":"{%',
            b' sample %}"',
            b',"pad":"' + (b"a" * (80 * 1024)) + b'"}',
        ]
        before_split_hits = len(smoke.origin_server.echo_hits)
        st_split, _, _, _ = smoke.raw_h1(
            "full-strict.edge.test",
            "POST",
            "/echo-body",
            headers=json_hdr,
            chunks=split_attack_chunks,
            chunked=True,
            chunk_delay=0.005,
        )
        assert st_split == 403, st_split
        assert len(smoke.origin_server.echo_hits) == before_split_hits

        # Site Auth login body limit (8192 allowed, 8193 -> 413 in both Content-Length and chunked)
        login_origin = f"Origin: https://login.edge.test:{smoke.tls_port}"
        login_base = "username=alice&password="
        login_ok = (login_base + ("p" * (LOGIN_LIMIT - len(login_base)))).encode()
        login_over = (login_base + ("p" * (LOGIN_LIMIT + 1 - len(login_base)))).encode()
        assert len(login_ok) == LOGIN_LIMIT and len(login_over) == LOGIN_LIMIT + 1
        assert smoke.raw_h1(
            "login.edge.test", "POST", "/.openflare/site-auth", headers=(login_origin,), body=login_ok
        )[0] == 403
        assert smoke.raw_h1(
            "login.edge.test", "POST", "/.openflare/site-auth", headers=(login_origin,), body=login_over
        )[0] == 413
        assert smoke.raw_h1(
            "login.edge.test",
            "POST",
            "/.openflare/site-auth",
            headers=(login_origin,),
            chunks=[login_over[:4096], login_over[4096:]],
            chunked=True,
        )[0] == 413

        # Compute route limit (1 MiB allowed, 1 MiB + 1 -> 413 across CL, chunked, and H2)
        if compute_server is not None:
            wait_for(
                lambda: smoke.request(
                    "compute-limit.edge.test", "/echo-body", data=b"{}", headers=json_hdr
                )[0] == 200
            )
            c_ok = _json_padded_payload(COMPUTE_LIMIT, {"kind": "compute-1m"})
            c_over = _json_padded_payload(COMPUTE_LIMIT + 1, {"kind": "compute-over"})
            assert len(c_ok) == COMPUTE_LIMIT and len(c_over) == COMPUTE_LIMIT + 1
            for framing in ("h1_cl", "h1_chunked", "h2_cl"):
                before = len(compute_hits)
                if framing == "h1_cl":
                    st, _, _, b = smoke.request("compute-limit.edge.test", "/echo-body", data=c_ok, headers=json_hdr)
                elif framing == "h1_chunked":
                    st, _, b, _ = smoke.raw_h1(
                        "compute-limit.edge.test", "POST", "/echo-body", headers=json_hdr, body=c_ok, chunked=True
                    )
                else:
                    st, _, _, b = smoke.request(
                        "compute-limit.edge.test", "/echo-body", data=c_ok, headers=json_hdr, use_http2=True
                    )
                assert st == 200 and json.loads(b)["len"] == COMPUTE_LIMIT, (framing, st, b)
                assert len(compute_hits) == before + 1

            # Exceeding 1 MiB must return 413 on CL, chunked, and H2
            before = len(compute_hits)
            st_cl, _, _, _ = smoke.raw_h1(
                "compute-limit.edge.test",
                "POST",
                "/echo-body",
                headers=(*json_hdr, f"Content-Length: {COMPUTE_LIMIT + 1}"),
                body=b"",
            )
            assert st_cl == 413
            st_ch, _, _, _ = smoke.raw_h1(
                "compute-limit.edge.test",
                "POST",
                "/echo-body",
                headers=json_hdr,
                chunks=[c_over[: 512 * 1024], c_over[512 * 1024:]],
                chunked=True,
            )
            assert st_ch == 413
            # HTTP/2 peers can reset an oversized upload before curl sees the
            # 413 response headers. Either outcome must reject the upload;
            # a reset must not hide a partial Compute invocation.
            h2_overflow_path = "/echo-body?oversized-h2-only=1"
            try:
                st_h2, _, _, _ = smoke.request(
                    "compute-limit.edge.test",
                    h2_overflow_path,
                    data=c_over,
                    headers=json_hdr,
                    use_http2=True,
                    allow_stream_abort=True,
                )
            except AssertionError as error:
                assert "curl aborted without HTTP response status" in str(error) and (
                    "Stream error in the HTTP/2 framing layer" in str(error)
                ), error
            else:
                assert st_h2 == 413
            assert len(compute_hits) == before
            # Synchronize with the UNIX server's accept queue and every
            # earlier request-handler thread. Unlike a fixed sleep, this
            # covers headers delivered before the H2 reset but parsed later.
            with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as barrier:
                barrier.settimeout(8)
                barrier.connect(str(compute_server.server_address))
                barrier.sendall(b"GET /__barrier HTTP/1.1\r\nHost: local\r\nConnection: close\r\n\r\n")
                result = http.client.HTTPResponse(barrier)
                result.begin()  # Read the full status line before asserting.
                assert result.status == 204, result.status
                assert result.read() == b""
            # Earlier chunked H1 requests may be recorded late; identify this
            # H2 attempt by path rather than relying on a global count.
            assert h2_overflow_path not in compute_attempts, compute_attempts
        else:
            st_cl, _, _, _ = smoke.raw_h1(
                "compute-limit.edge.test",
                "POST",
                "/echo-body",
                headers=(*json_hdr, f"Content-Length: {COMPUTE_LIMIT + 1}"),
                body=b"",
            )
            assert st_cl == 413

        # Site default max_request_body (64 MiB + 1 declared Content-Length -> 413)
        st_site_413, _, _, _ = smoke.raw_h1(
            "full-strict.edge.test",
            "POST",
            "/echo-body",
            headers=(*json_hdr, f"Content-Length: {SITE_MAX_BODY + 1}"),
            body=b"",
        )
        assert st_site_413 == 413

        # ------------------------------------------------------------------
        # 2. Content-Type & Encoding Matrix (JSON, AI Gateway payload, form, multipart, XML, text, binary, gzip/deflate, malformed)
        # ------------------------------------------------------------------
        ai_gateway_json = json.dumps(
            {
                "model": "gpt-4.1",
                "stream": True,
                "tools": [{"type": "function", "function": {"name": "search_docs", "parameters": {"type": "object"}}}],
                "messages": [
                    {"role": "system", "content": "请用简洁准确的中文回答技术问题。\n注意结构清晰。"},
                    {"role": "user", "content": "A" * (96 * 1024)},
                    {"role": "user", "content": [{"type": "image_url", "image_url": {"url": "data:image/png;base64," + ("QUJD" * 16000)}}]},
                ],
            },
            ensure_ascii=False,
        ).encode("utf-8")
        assert len(ai_gateway_json) > 128 * 1024
        for framing in ("h1_cl", "h1_chunked", "h2_cl"):
            _assert_echo_200(smoke, "balanced-all.edge.test", ai_gateway_json, headers=json_hdr, framing=framing)
        _assert_echo_200(smoke, "balanced-all.edge.test", ai_gateway_json, headers=prob_json_hdr, framing="h1_chunked")
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            _json_padded_payload(96 * 1024, {"kind": "probjson"}),
            headers=prob_json_hdr,
            framing="h1_chunked",
        )

        # Attack within first 64 KiB vs placed after 64 KiB boundary (ProcessPartial)
        _assert_rejected_no_origin(
            smoke,
            "balanced-all.edge.test",
            403,
            json.dumps({"template": "{% sample %}", "pad": "a" * (80 * 1024)}).encode(),
            headers=json_hdr,
            framing="h1_chunked",
        )
        _assert_rejected_no_origin(
            smoke,
            "balanced-all.edge.test",
            403,
            json.dumps({"q": "1' UNION SELECT 1,2--", "pad": "a" * (80 * 1024)}).encode(),
            headers=json_hdr,
            framing="h2",
        )
        late_json = json.dumps({"pad": "a" * (80 * 1024), "template": "{% sample %}"}).encode()
        _assert_echo_200(smoke, "balanced-all.edge.test", late_json, headers=json_hdr, framing="h1_chunked")

        # Malformed JSON must not panic or false-block
        _assert_echo_200(smoke, "full-strict.edge.test", b'{"unclosed": [1, 2', headers=json_hdr, framing="h1_cl")

        # x-www-form-urlencoded (large clean -> 200; %00 null byte or SSTI -> 403)
        form_clean = b"note=" + (b"hello_" * 20000)
        for framing in ("h1_cl", "h1_chunked", "h2_cl"):
            _assert_echo_200(smoke, "balanced-all.edge.test", form_clean, headers=form_hdr, framing=framing)
        _assert_rejected_no_origin(smoke, "essential.edge.test", 403, b"user=alice%00admin", headers=form_hdr, framing="h1_cl")
        _assert_rejected_no_origin(
            smoke,
            "full-strict.edge.test",
            403,
            b"template=%7B%25%20sample%20%25%7D&pad=" + (b"a" * (70 * 1024)),
            headers=form_hdr,
            framing="h1_chunked",
        )

        # multipart/form-data (large binary file with \x00 -> 200; malicious form field -> 403)
        boundary = "----OpenFlareMatrixBoundary"
        mp_hdr = (f"Content-Type: multipart/form-data; boundary={boundary}",)
        mp_clean = (
            f"--{boundary}\r\nContent-Disposition: form-data; name=\"meta\"\r\n\r\nreleaseartifact\r\n"
            f"--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"image.png\"\r\n"
            f"Content-Type: application/octet-stream\r\n\r\n"
        ).encode() + (b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR" * 8000) + f"\r\n--{boundary}--\r\n".encode()
        _assert_echo_200(smoke, "full-strict.edge.test", mp_clean, headers=mp_hdr, framing="h1_chunked")
        mp_attack = (
            f"--{boundary}\r\nContent-Disposition: form-data; name=\"template\"\r\n\r\n{{% sample %}}\r\n"
            f"--{boundary}--\r\n"
        ).encode()
        _assert_rejected_no_origin(smoke, "full-strict.edge.test", 403, mp_attack, headers=mp_hdr, framing="h1_cl")

        # application/xml (large clean -> 200; RCE payload in XML -> 403)
        xml_clean = b'<?xml version="1.0"?><doc><item>' + (b"ok" * 45000) + b"</item></doc>"
        _assert_echo_200(smoke, "full-strict.edge.test", xml_clean, headers=xml_hdr, framing="h1_chunked")
        xml_attack = b"<doc><cmd>;whoami</cmd><pad>" + (b"x" * 70000) + b"</pad></doc>"
        _assert_rejected_no_origin(smoke, "essential.edge.test", 403, xml_attack, headers=xml_hdr, framing="h1_chunked")

        # text/plain (large clean -> 200; SSTI -> 403)
        _assert_echo_200(smoke, "balanced-all.edge.test", b"Summary line.\n" * 8000, headers=text_hdr, framing="h1_chunked")
        _assert_rejected_no_origin(smoke, "balanced-all.edge.test", 403, b"template={% sample %}", headers=text_hdr, framing="h1_cl")

        # Binary uploads with \x00 and non-UTF-8 bytes (must pass 200, while query/header attacks still block 403)
        bin_small = b"\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\xff\xfe\x00&k=v" * 128
        bin_large = bin_small * 48
        for ct in (
            "application/octet-stream",
            "image/png",
            "application/grpc",
            "application/x-protobuf",
        ):
            ct_hdr = (f"Content-Type: {ct}",)
            _assert_echo_200(smoke, "full-strict.edge.test", bin_small, headers=ct_hdr, framing="h1_cl")
            _assert_echo_200(smoke, "full-strict.edge.test", bin_large, headers=ct_hdr, framing="h1_chunked")
            _assert_echo_200(smoke, "essential.edge.test", bin_large, headers=ct_hdr, framing="h2_cl")
        _assert_rejected_no_origin(
            smoke,
            "full-strict.edge.test",
            403,
            bin_large,
            headers=bin_hdr,
            path="/echo-body?q=1'%20UNION%20SELECT%201,2--",
            framing="h1_cl",
        )
        _assert_rejected_no_origin(
            smoke,
            "full-strict.edge.test",
            403,
            bin_large,
            headers=(*bin_hdr, "Range: bytes=9-0", "Request-Range: bytes=0-1"),
            framing="h2",
        )
        # image/svg+xml is XML and must stay inspected
        _assert_rejected_no_origin(
            smoke,
            "essential.edge.test",
            403,
            b'<svg xmlns="http://www.w3.org/2000/svg"><desc><![CDATA[<script>alert(1)</script>]]></desc></svg>',
            headers=("Content-Type: image/svg+xml",),
            framing="h1_cl",
        )
        # Missing Content-Type: binary bytes -> 200; UTF-8 text attack -> 403
        _assert_echo_200(smoke, "full-strict.edge.test", bin_large, headers=(), framing="h1_chunked")
        _assert_rejected_no_origin(
            smoke,
            "full-strict.edge.test",
            403,
            b"template=%7B%25%20sample%20%25%7D",
            headers=(),
            framing="h1_cl",
        )

        # Compressed request bodies (> 64 KiB compressed and gzip bomb)
        rng_noise = hashlib.sha256(b"seed").digest()
        incompressible_block = b"".join(hashlib.sha256(rng_noise + i.to_bytes(4, "big")).digest() for i in range(2800))
        gz_clean = gzip.compress(json.dumps({"msg": incompressible_block.hex()}).encode())
        assert len(gz_clean) > INSPECT_LIMIT
        _assert_echo_200(
            smoke, "full-strict.edge.test", gz_clean, headers=(*json_hdr, "Content-Encoding: gzip"), framing="h1_chunked"
        )
        gz_attack = gzip.compress(b'{"template":"{% sample %}","hex":"' + incompressible_block.hex().encode() + b'"}')
        assert len(gz_attack) > INSPECT_LIMIT
        _assert_rejected_no_origin(
            smoke, "full-strict.edge.test", 403, gz_attack, headers=(*json_hdr, "Content-Encoding: gzip"), framing="h1_chunked"
        )
        gz_bomb = gzip.compress(json.dumps({"msg": "a" * (512 * 1024)}).encode())
        assert len(gz_bomb) < INSPECT_LIMIT
        _assert_echo_200(
            smoke, "full-strict.edge.test", gz_bomb, headers=(*json_hdr, "Content-Encoding: gzip"), framing="h2_cl"
        )
        deflate_attack = zlib.compress(b'{"template":"{% sample %}"}')
        _assert_rejected_no_origin(
            smoke, "full-strict.edge.test", 403, deflate_attack, headers=(*json_hdr, "Content-Encoding: deflate"), framing="h1_cl"
        )

        # Content-Encoding: br (clean large -> 200, attack -> 403, stacked gzip,br -> 403, bomb -> 200)
        br_clean = _brotli_uncompressed(_json_padded_payload(96 * 1024, {"kind": "brotli-clean"}))
        assert smoke.raw_h1(
            "full-strict.edge.test",
            "POST",
            "/echo-body",
            headers=(*json_hdr, "Content-Encoding: br"),
            body=br_clean,
        )[0] == 200
        br_attack = _brotli_uncompressed(b'{"template":"{% sample %}"}')
        _assert_rejected_no_origin(
            smoke, "full-strict.edge.test", 403, br_attack, headers=(*json_hdr, "Content-Encoding: br"), framing="h1_cl"
        )
        _assert_rejected_no_origin(
            smoke,
            "full-strict.edge.test",
            403,
            _brotli_uncompressed(gzip.compress(b'{"template":"{% sample %}"}')),
            headers=(*json_hdr, "Content-Encoding: gzip, br"),
            framing="h1_cl",
        )
        br_bomb = _brotli_uncompressed(_json_padded_payload(256 * 1024, {"kind": "br-bomb"}))
        assert smoke.raw_h1(
            "full-strict.edge.test",
            "POST",
            "/echo-body",
            headers=(*json_hdr, "Content-Encoding: br"),
            body=br_bomb,
        )[0] == 200

        # Hardened XXE + truncated XML attribute/CDATA repair across 64 KiB
        _assert_rejected_no_origin(
            smoke,
            "essential.edge.test",
            403,
            b'<!DOCTYPE svg [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><svg>&xxe;</svg>',
            headers=xml_hdr,
            framing="h1_cl",
        )
        _assert_rejected_no_origin(
            smoke,
            "essential.edge.test",
            403,
            b'<!DOCTYPE foo SYSTEM "http://evil.example/a.dtd"><foo/>',
            headers=xml_hdr,
            framing="h1_cl",
        )
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            b'<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd"><svg/>',
            headers=xml_hdr,
            framing="h1_cl",
        )
        custom_public_xml = b'<!DOCTYPE evil PUBLIC "-//Custom//Evil//EN" "http://evil.example/e.dtd"><evil/>'
        _assert_echo_200(smoke, "essential.edge.test", custom_public_xml, headers=xml_hdr, framing="h1_cl")
        _assert_rejected_no_origin(smoke, "full-strict.edge.test", 403, custom_public_xml, headers=xml_hdr, framing="h1_cl")
        _assert_rejected_no_origin(
            smoke,
            "full-strict.edge.test",
            403,
            b'<doc><t>{% sample %}</t><item note="' + (b"b" * (70 * 1024)) + b'"/></doc>',
            headers=xml_hdr,
            framing="h1_chunked",
        )
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            b"<doc><msg><![CDATA[hello" + (b"c" * (70 * 1024)) + b"]]></msg></doc>",
            headers=xml_hdr,
            framing="h1_chunked",
        )

        # Strict multiline and >64 KiB word-split plain text must not false-block on 921150 / 932340.
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            b"First paragraph line.\nSecond paragraph line.",
            headers=text_hdr,
            framing="h1_cl",
        )
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            b"Summary line.\n" * 5000,
            headers=text_hdr,
            framing="h1_chunked",
        )

        # Multi-parameter single WARNING (942432) deduplicates to score 3 (< 5) and allows in Strict.
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            b"{}",
            headers=json_hdr,
            path="/echo-body?start=10:20:30&end=11:30:40",
            framing="h2_cl",
        )

        # Hardened CSRF: Sec-Fetch-Site precedence, internal Edge cookies ignored, trusted_proxy X-Forwarded-Proto.
        _assert_rejected_no_origin(
            smoke,
            "essential.edge.test",
            403,
            b"{}",
            headers=(*json_hdr, "Cookie: sid=user123", "Sec-Fetch-Site: cross-site", "Origin: https://essential.edge.test"),
            framing="h1_cl",
        )
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            b"{}",
            headers=(*json_hdr, "Cookie: sid=user123", "Sec-Fetch-Site: same-origin"),
            framing="h1_cl",
        )
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            b"{}",
            headers=(*json_hdr, "Cookie: __openflare_pow=tok; __Host-openflare_site_auth=sig"),
            framing="h1_cl",
        )
        for proto_hdrs, expected_status in [
            ({"Host": "essential.edge.test", "Content-Type": "application/json", "Cookie": "sid=user123", "Origin": "https://essential.edge.test"}, 403),
            ({"Host": "essential.edge.test", "Content-Type": "application/json", "Cookie": "sid=user123", "Origin": "https://essential.edge.test", "X-Forwarded-Proto": "https"}, 200),
        ]:
            conn = http.client.HTTPConnection("127.0.0.1", smoke.http_port, timeout=3)
            try:
                conn.request("POST", "/echo-body", body=b"{}", headers=proto_hdrs)
                assert conn.getresponse().status == expected_status, proto_hdrs
            finally:
                conn.close()

        # Malformed / smuggling framing headers: conflicting or non-numeric CL must 400 (no origin hit),
        # while RFC 9112 §6.3 TE+CL strips Content-Length, disables keepalive, and forwards exact chunked payload.
        before = len(smoke.origin_server.echo_hits)
        bad_cl_status, _, _, _ = smoke.raw_h1(
            "full-strict.edge.test",
            "POST",
            "/echo-body",
            headers=[("Content-Type", "application/json"), ("Content-Length", "10"), ("Content-Length", "20")],
            body=b"0123456789",
        )
        assert bad_cl_status in (400, 403), bad_cl_status
        bad_non_num_status, _, _, _ = smoke.raw_h1(
            "full-strict.edge.test",
            "POST",
            "/echo-body",
            headers=[("Content-Type", "application/json"), ("Content-Length", "abc")],
            body=b"",
        )
        assert bad_non_num_status in (400, 403), bad_non_num_status
        assert len(smoke.origin_server.echo_hits) == before

        te_cl_status, te_cl_hdrs, te_cl_body, te_cl_conn = smoke.raw_h1(
            "full-strict.edge.test",
            "POST",
            "/echo-body",
            headers=[("Content-Type", "application/json"), ("Content-Length", "999"), ("Transfer-Encoding", "chunked")],
            chunks=[b"{}"],
            chunked=True,
            keep_alive=True,
        )
        assert te_cl_status == 200 and te_cl_conn is None, (te_cl_status, te_cl_hdrs, te_cl_conn)
        assert json.loads(te_cl_body)["len"] == 2

        # ------------------------------------------------------------------
        # 3. WAF Topologies & Deferred Actions
        # ------------------------------------------------------------------
        big_attack = json.dumps({"template": "{% sample %}", "pad": "a" * (80 * 1024)}).encode()
        _assert_echo_200(smoke, "no-waf.edge.test", big_attack, headers=json_hdr, framing="h1_chunked")
        _assert_echo_200(
            smoke,
            "full-strict.edge.test",
            big_attack,
            headers=(*json_hdr, "X-Echo-Digest: 1"),
            path="/waf-body-fixture/exempt",
            framing="h1_chunked",
        )
        _assert_echo_200(smoke, "prebypass.edge.test", big_attack, headers=json_hdr, framing="h1_chunked")
        _assert_echo_200(
            smoke,
            "ua-bypass.edge.test",
            big_attack,
            headers=(*json_hdr, "User-Agent: curl/8.5.0"),
            framing="h1_cl",
        )
        _assert_rejected_no_origin(
            smoke,
            "ua-bypass.edge.test",
            403,
            big_attack,
            headers=(*json_hdr, "User-Agent: ProbeAgent/1.0"),
            framing="h1_chunked",
        )
        _assert_echo_200(smoke, "observe-all.edge.test", big_attack, headers=json_hdr, framing="h2_cl")

        # Custom 406 deferred block body
        _assert_rejected_no_origin(
            smoke,
            "custom-block.edge.test",
            406,
            big_attack,
            headers=json_hdr,
            framing="h1_chunked",
            expected_body="custom-waf-406",
        )

        # Deferred PoW Takeover (attack_protection -> pow) on oversized chunked attack
        before = len(smoke.origin_server.echo_hits)
        pow_status, _, pow_body, _ = smoke.raw_h1(
            "pow-takeover.edge.test",
            "POST",
            "/echo-body",
            headers=json_hdr,
            body=big_attack,
            chunked=True,
        )
        assert pow_status == 200 and b'id="openflare-pow-config"' in pow_body, (pow_status, pow_body[:256])
        assert len(smoke.origin_server.echo_hits) == before

        # ------------------------------------------------------------------
        # 4. HTTP Methods, Pages, WebSocket, and Keep-Alive / H2 Multiplexing Hygiene
        # ------------------------------------------------------------------
        method_body = _json_padded_payload(96 * 1024, {"action": "update"})
        for method in ("POST", "PUT", "PATCH", "DELETE"):
            _assert_echo_200(smoke, "balanced-all.edge.test", method_body, headers=json_hdr, method=method, framing="h2_cl")

        # Pages local static POST > 64 KiB must return 405 (not 413), and attack prefix -> 403
        st_pages_local, _, _, _ = smoke.raw_h1(
            "pages-waf.edge.test", "POST", "/index.html", headers=json_hdr, body=ai_gateway_json, chunked=True
        )
        assert st_pages_local == 405, st_pages_local
        st_pages_attack, _, _, _ = smoke.raw_h1(
            "pages-waf.edge.test", "POST", "/index.html", headers=json_hdr, body=big_attack, chunked=True
        )
        assert st_pages_attack == 403, st_pages_attack
        # Pages API proxy > 64 KiB -> 200
        _assert_echo_200(
            smoke, "pages-waf.edge.test", ai_gateway_json, headers=json_hdr, path="/api/echo-body", framing="h1_chunked"
        )

        # WebSocket upgraded connection ignores request_body_filter limits for > 64 KiB frames
        assert_ws_echo(smoke.tls_port, "ws-matrix.edge.test", large_payload=b"w" * (80 * 1024))

        # HTTP/1.1 Keep-Alive reuse: 96 KiB clean -> 200, 96 KiB clean -> 200, 80 KiB deferred attack -> 403
        ka_conn = None
        clean_96k = _json_padded_payload(96 * 1024, {"ka": 1})
        try:
            st1, _, b1, ka_conn = smoke.raw_h1(
                "full-strict.edge.test",
                "POST",
                "/echo-body",
                headers=json_hdr,
                body=clean_96k,
                chunked=True,
                keep_alive=True,
            )
            assert st1 == 200 and json.loads(b1)["len"] == len(clean_96k) and ka_conn is not None
            st2, _, b2, ka_conn = smoke.raw_h1(
                "full-strict.edge.test",
                "POST",
                "/echo-body",
                headers=json_hdr,
                body=clean_96k,
                chunked=True,
                keep_alive=True,
                conn=ka_conn,
            )
            assert st2 == 200 and json.loads(b2)["len"] == len(clean_96k) and ka_conn is not None
            st3, _, _, ka_conn = smoke.raw_h1(
                "full-strict.edge.test",
                "POST",
                "/echo-body",
                headers=json_hdr,
                body=big_attack,
                chunked=True,
                keep_alive=True,
                conn=ka_conn,
            )
            assert st3 == 403
        finally:
            if ka_conn is not None:
                ka_conn.close()

        # Concurrent HTTP/2 mixed clean + blocked requests
        before_concurrent = len(smoke.origin_server.echo_hits)

        def h2_worker(i):
            worker_path = f"/echo-body?worker={i}"
            if i % 3 == 0:
                status, _, _, _ = smoke.request(
                    "full-strict.edge.test",
                    worker_path,
                    method="POST",
                    headers=json_hdr,
                    data=big_attack,
                    use_http2=True,
                    binary=True,
                    allow_stream_abort=True,
                )
                assert status == 403, f"expected 403 for worker {i}, got {status}"
            else:
                payload = _json_padded_payload(80 * 1024, {"worker": i})
                st, _, _, body = smoke.request(
                    "full-strict.edge.test", worker_path, data=payload, headers=json_hdr, use_http2=True
                )
                assert st == 200 and json.loads(body)["sha256"] == hashlib.sha256(payload).hexdigest()

        with ThreadPoolExecutor(max_workers=6) as pool:
            for fut in [pool.submit(h2_worker, i) for i in range(6)]:
                fut.result()
        concurrent_hits = [hit[2] for hit in smoke.origin_server.echo_hits[before_concurrent:]]
        assert len(concurrent_hits) == 4, concurrent_hits
        assert not any("worker=0" in p or "worker=3" in p for p in concurrent_hits), concurrent_hits

        # ------------------------------------------------------------------
        # 5. §10.3 Recording-Origin Zero Upstream Leakage & Replay Verification
        # ------------------------------------------------------------------
        last_chunk_attack = [
            b'{"prefix":"' + (b"p" * (32 * 1024)) + b'",',
            b'"template":"{% sample %}"}',
        ]
        st_last, _, _, _ = smoke.raw_h1(
            "wire-guard.edge.test", "POST", "/wire-check", headers=json_hdr, chunks=last_chunk_attack, chunked=True
        )
        assert st_last == 403, st_last
        st_big_ch, _, _, _ = smoke.raw_h1(
            "wire-guard.edge.test", "POST", "/wire-check", headers=json_hdr, body=big_attack, chunked=True
        )
        assert st_big_ch == 403, st_big_ch
        st_big_cl, _, _, _ = smoke.raw_h1(
            "wire-guard.edge.test", "POST", "/wire-check", headers=json_hdr, body=big_attack, chunked=False
        )
        assert st_big_cl == 403, st_big_cl
        st_big_h2, _, _, _ = smoke.request(
            "wire-guard.edge.test", "/wire-check", method="POST", headers=json_hdr, data=big_attack, use_http2=True, allow_stream_abort=True
        )
        assert st_big_h2 == 403, st_big_h2
        assert wire_state["accepts"] == 0 and wire_state["raw_bytes"] == 0, (
            f"blocked buffered_full requests leaked to origin: {wire_state}"
        )

        # Allowed <=64KiB chunked and >64KiB chunked must arrive at recording origin with exact digest.
        sub64_clean = _json_padded_payload(36 * 1024, {"wire": "sub64"})
        cross96_clean = _json_padded_payload(96 * 1024, {"wire": "cross96"})
        for payload in (sub64_clean, cross96_clean):
            st_ok, _, b_ok, _ = smoke.raw_h1(
                "wire-guard.edge.test", "POST", "/wire-ok", headers=json_hdr, body=payload, chunked=True
            )
            assert st_ok == 200 and json.loads(b_ok)["sha256"] == hashlib.sha256(payload).hexdigest()
        assert len(wire_state["requests"]) == 2
        assert wire_state["requests"][0][2] == hashlib.sha256(sub64_clean).hexdigest()
        assert wire_state["requests"][1][2] == hashlib.sha256(cross96_clean).hexdigest()
        wait_for(lambda: any(
            row.get("host") == "wire-guard.edge.test"
            and row.get("waf", {}).get("inspection_capability") == "buffered_full"
            for hb in smoke.server.heartbeats
            for row in hb.get("access_logs", [])
        ))

        print("Edge request body matrix passed")
    finally:
        wire_state["stop"] = True
        wire_sock.close()
        ws_matrix_state["stop"] = True
        ws_matrix_sock.close()
        if compute_server is not None:
            compute_server.shutdown()
            compute_server.server_close()
        smoke.server.compute_routes = previous_compute
        smoke.server.active = previous_active
        if previous_active is not None:
            smoke.wake()
            wait_for(lambda: any(
                log.get("release_sequence") == previous_active["release_sequence"] and log.get("result") == "success"
                for log in smoke.server.applies
            ))
            wait_for(lambda: smoke.request("edge.test", use_http2=True)[0] == 200)


def main(binary):
    with SmokeEdge(binary) as smoke:
        run_request_body_matrix(smoke, release_seq=2)


if __name__ == "__main__":
    main(sys.argv[1])
