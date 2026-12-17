#!/usr/bin/env python3
"""End-to-end tests for site performance request/response rules against an isolated Edge.

Covers real forwarding timeouts (response_header_timeout vs response_body_timeout),
same-path JSON vs SSE gzip compression isolation, flush_immediately streaming,
upstream_identity, cache_no_store / cache_bypass, and site-performance-v2 capability gating.
"""
from __future__ import annotations

import gzip
import hashlib
import json
import socket
import ssl
import sys
import time
import urllib.parse
from pathlib import Path

from smoke_harness import Controller, SmokeEdge, release, route, wait_for

HOST = "rules.edge.test"


class RulesOrigin(Controller):
    protocol_version = "HTTP/1.1"

    def _reply_mode(self) -> str:
        return self.headers.get("X-Reply-Mode", "json")

    def _write_chunk(self, data: bytes) -> None:
        self.wfile.write(f"{len(data):x}\r\n".encode("ascii") + data + b"\r\n")
        self.wfile.flush()

    def _finish_chunked(self) -> None:
        self.wfile.write(b"0\r\n\r\n")
        self.wfile.flush()

    def _handle_request(self) -> None:
        if self.command == "POST":
            body = self.read_request_body()
            if body is None:
                return
        parsed = urllib.parse.urlsplit(self.path)
        path = parsed.path
        hits = getattr(self.server, "rule_hits", None)
        if hits is not None:
            hits[self.path] = hits.get(self.path, 0) + 1

        if path == "/v1/chat":
            if self._reply_mode() == "sse":
                payload = ("data: " + ("x" * 300) + "\n\n").encode("utf-8")
                self.answer(
                    payload,
                    headers=(("Content-Type", "text/event-stream; charset=utf-8"),),
                )
            else:
                payload = json.dumps({"payload": "x" * 300}).encode("utf-8")
                self.answer(
                    payload,
                    headers=(("Content-Type", "application/json; charset=utf-8"),),
                )
            return

        if path in ("/slow-header", "/v1/slow-header"):
            time.sleep(1.8)
            try:
                self.answer(
                    json.dumps({"path": path, "ok": True}).encode("utf-8"),
                    headers=(("Content-Type", "application/json"),),
                )
            except (BrokenPipeError, ConnectionResetError, TimeoutError):
                pass
            return

        if path == "/v1/slow-body":
            mode = self._reply_mode()
            self.send_response(200)
            if mode == "sse":
                self.send_header("Content-Type", "text/event-stream; charset=utf-8")
                chunk1, chunk2 = b"data: one\n\n", b"data: two\n\n"
            else:
                self.send_header("Content-Type", "application/json")
                chunk1, chunk2 = b'{"part":1,', b'"part":2}'
            self.send_header("Transfer-Encoding", "chunked")
            self.end_headers()
            try:
                self._write_chunk(chunk1)
                time.sleep(1.8)
                self._write_chunk(chunk2)
                self._finish_chunked()
            except (BrokenPipeError, ConnectionResetError, TimeoutError):
                pass
            return

        if path in ("/identity", "/normal-accept"):
            self.answer(
                json.dumps({
                    "path": path,
                    "accept_encoding": self.headers.get("Accept-Encoding", ""),
                }).encode("utf-8"),
                headers=(("Content-Type", "application/json"),),
            )
            return

        if path == "/v1/cache-probe":
            query = urllib.parse.parse_qs(parsed.query)
            kind = query.get("kind", ["json"])[0]
            if kind == "sse":
                self.answer(
                    b"data: cached-check\n\n",
                    headers=(
                        ("Content-Type", "text/event-stream"),
                        ("Cache-Control", "public, max-age=60"),
                    ),
                )
            else:
                self.answer(
                    json.dumps({"cached": True, "hits": hits[self.path]}).encode("utf-8"),
                    headers=(
                        ("Content-Type", "application/json"),
                        ("Cache-Control", "public, max-age=60"),
                    ),
                )
            return

        super().do_GET()

    def do_GET(self):
        self._handle_request()

    def do_POST(self):
        self._handle_request()


def _header_value(raw_headers: str, name: str) -> str | None:
    prefix = f"{name.lower()}:"
    for line in raw_headers.splitlines()[1:]:
        if line.lower().startswith(prefix):
            return line.split(":", 1)[1].strip()
    return None


def _build_release(
    seq: int,
    edge: SmokeEdge,
    cert: str,
    key: str,
    site_performance: dict,
    *,
    include_v2_capability: bool = True,
) -> dict:
    item = release(
        seq,
        edge.origin,
        edge.tls_origin,
        cert,
        key,
        extra_routes=(
            route(
                edge.origin,
                91,
                HOST,
                cache_enabled=True,
                cache_policy="all",
                performance=site_performance,
            ),
        ),
    )
    payload = json.loads(item["payload_json"])
    payload["required_capabilities"].append("site-performance-v1")
    if include_v2_capability:
        payload["required_capabilities"].append("site-performance-v2")
    encoded = json.dumps(payload)
    item["payload_json"] = encoded
    item["payload_checksum"] = hashlib.sha256(encoded.encode("utf-8")).hexdigest()
    return item


def _stream_h1_sse_with_timing(tls_port: int, path: str, body: bytes = b"{}") -> tuple[float, float, bytes]:
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    ctx.check_hostname = False
    ctx.verify_mode = ssl.CERT_NONE
    raw = socket.create_connection(("127.0.0.1", tls_port), timeout=8)
    conn = ctx.wrap_socket(raw, server_hostname=HOST)
    try:
        req = (
            f"POST {path} HTTP/1.1\r\n"
            f"Host: {HOST}\r\n"
            f"X-Reply-Mode: sse\r\n"
            f"Content-Length: {len(body)}\r\n"
            f"Connection: close\r\n\r\n"
        ).encode("ascii") + body
        start = time.monotonic()
        conn.sendall(req)

        buf = bytearray()
        first_chunk_at = None
        while True:
            chunk = conn.recv(4096)
            if not chunk:
                break
            buf.extend(chunk)
            if first_chunk_at is None and b"data: one\n\n" in buf:
                first_chunk_at = time.monotonic() - start
        finished_at = time.monotonic() - start
        assert first_chunk_at is not None, f"first SSE chunk never arrived: {bytes(buf)!r}"
        return first_chunk_at, finished_at, bytes(buf)
    finally:
        conn.close()


def _decode_chunked_if_needed(raw_headers: bytes, raw_body: bytes) -> bytes:
    if b"transfer-encoding: chunked" not in raw_headers.lower():
        return raw_body
    out = bytearray()
    idx = 0
    while idx < len(raw_body):
        line_end = raw_body.find(b"\r\n", idx)
        assert line_end != -1, f"malformed chunked stream: {raw_body!r}"
        size = int(raw_body[idx:line_end].split(b";", 1)[0], 16)
        idx = line_end + 2
        if size == 0:
            break
        out.extend(raw_body[idx:idx + size])
        idx += size + 2
    return bytes(out)


def main(binary: Path) -> None:
    with SmokeEdge(binary) as edge:
        edge.origin_server.RequestHandlerClass = RulesOrigin
        edge.origin_server.rule_hits = {}

        site_performance = {
            "gzip_enabled": True,
            "gzip_level": 5,
            "gzip_min_length": 100,
            "read_timeout": 1,
            "rules": [
                {
                    "phase": "request",
                    "match": {"method": "POST", "path_prefix": "/v1/"},
                    "settings": {"response_header_timeout": 4, "write_timeout": 10},
                },
                {
                    "phase": "request",
                    "match": {"path": "/identity"},
                    "settings": {"upstream_identity": True},
                },
                {
                    "phase": "request",
                    "match": {"header_name": "X-Bypass", "header_value": "1"},
                    "settings": {"cache_bypass": True},
                },
                {
                    "phase": "request",
                    "match": {"path_prefix": "/"},
                    "settings": {"response_header_timeout": 1, "response_body_timeout": 1},
                },
                {
                    "phase": "response",
                    "match": {"content_type": "text/event-stream"},
                    "settings": {
                        "gzip_enabled": False,
                        "cache_no_store": True,
                        "flush_immediately": True,
                        "response_body_timeout": 4,
                    },
                },
            ],
        }

        cert = edge.certificate.read_text()
        key = edge.key.read_text()

        # Enable in-memory OFC so cache_no_store and cache_bypass can be exercised end-to-end.
        previous_ws = edge.server.config_ws
        edge.server.performance = {
            **edge.server.performance,
            "gzip_enabled": True,
            "gzip_level": 5,
            "gzip_min_length": 100,
            "ofc_memory_capacity_mib": 4,
            "ofc_disk_capacity_mib": 0,
        }
        edge.server.active = _build_release(2, edge, cert, key, site_performance)
        edge.wake(force=True)

        wait_for(
            lambda: (edge.path / "snapshot.json").exists()
            and json.loads((edge.path / "snapshot.json").read_text()).get("release_sequence") == 2,
            seconds=20,
        )
        wait_for(
            lambda: edge.server.config_ws is not None and edge.server.config_ws is not previous_ws,
            seconds=15,
        )
        wait_for(
            lambda: edge.request(HOST, "/normal-accept")[0] == 200,
            seconds=15,
        )

        # 1. Compression + same-path JSON vs SSE isolation (both H1 and H2).
        for use_h2 in (False, True):
            status, _, headers, raw_body = edge.request(
                HOST,
                "/v1/chat",
                method="POST",
                use_http2=use_h2,
                headers=("Accept-Encoding: gzip", "X-Reply-Mode: json"),
                data=b"{}",
                binary=True,
            )
            assert status == 200, (status, headers)
            assert _header_value(headers, "content-encoding") == "gzip", headers
            assert json.loads(gzip.decompress(raw_body)) == {"payload": "x" * 300}

            status, _, headers, raw_body = edge.request(
                HOST,
                "/v1/chat",
                method="POST",
                use_http2=use_h2,
                headers=("Accept-Encoding: gzip", "X-Reply-Mode: sse"),
                data=b"{}",
                binary=True,
            )
            assert status == 200, (status, headers)
            assert _header_value(headers, "content-encoding") is None, headers
            assert raw_body == ("data: " + ("x" * 300) + "\n\n").encode("utf-8")

        # 2. Real forwarding timeouts: response_header_timeout vs response_body_timeout + same-path isolation.
        # 2a. Site default response_header_timeout=1s times out 1.8s header delay.
        status, _, _, _ = edge.request(HOST, "/slow-header", timeout=6)
        assert status == 504, f"expected 504 on slow header with 1s timeout, got {status}"

        # 2b. Request rule on POST /v1/ raises response_header_timeout=4s -> 1.8s header delay succeeds.
        status, _, _, body = edge.request(
            HOST,
            "/v1/slow-header",
            method="POST",
            data=b"{}",
            timeout=8,
        )
        assert status == 200 and json.loads(body) == {"path": "/v1/slow-header", "ok": True}, (status, body)

        # 2c. Same path POST /v1/slow-body with JSON keeps response_body_timeout=1s -> 1.8s body stall aborts.
        status, _, headers, raw_body = edge.request(
            HOST,
            "/v1/slow-body",
            method="POST",
            headers=("X-Reply-Mode: json",),
            data=b"{}",
            binary=True,
            allow_stream_abort=True,
            timeout=8,
        )
        assert status == 200, (status, headers)
        assert b'"part":2' not in raw_body, f"expected body timeout abort before chunk 2, got {raw_body!r}"

        # 2d. Same path POST /v1/slow-body with SSE matches response rule (response_body_timeout=4s, flush_immediately=true).
        first_chunk_at, finished_at, raw_http = _stream_h1_sse_with_timing(edge.tls_port, "/v1/slow-body")
        raw_head, _, raw_stream_body = raw_http.partition(b"\r\n\r\n")
        assert b"200 OK" in raw_head, raw_head
        decoded = _decode_chunked_if_needed(raw_head, raw_stream_body)
        assert decoded == b"data: one\n\ndata: two\n\n", decoded
        assert first_chunk_at < 1.0, f"expected immediate flush (<1.0s), got {first_chunk_at:.3f}s"
        assert finished_at >= 1.5, f"expected stream completion after origin sleep, got {finished_at:.3f}s"

        # 3. upstream_identity request rule.
        status, _, _, body = edge.request(
            HOST,
            "/identity",
            headers=("Accept-Encoding: gzip",),
        )
        assert status == 200 and json.loads(body)["accept_encoding"] == "identity", body

        status, _, _, body = edge.request(
            HOST,
            "/normal-accept",
            headers=("Accept-Encoding: gzip",),
        )
        assert status == 200 and "gzip" in json.loads(body)["accept_encoding"], body

        # 4. cache_no_store (SSE response rule) & cache_bypass (X-Bypass request rule).
        edge.origin_server.rule_hits.clear()
        assert edge.request(HOST, "/v1/cache-probe?kind=json")[0] == 200
        wait_for(
            lambda: edge.request(
                HOST,
                "/v1/cache-probe?kind=json",
                headers=("Cache-Control: only-if-cached",),
            )[0] == 200,
            seconds=10,
        )
        assert edge.request(HOST, "/v1/cache-probe?kind=json")[0] == 200
        assert edge.origin_server.rule_hits["/v1/cache-probe?kind=json"] == 1
        assert edge.request(HOST, "/v1/cache-probe?kind=json", headers=("X-Bypass: 1",))[0] == 200
        assert edge.origin_server.rule_hits["/v1/cache-probe?kind=json"] == 2

        assert edge.request(HOST, "/v1/cache-probe?kind=sse")[0] == 200
        assert edge.request(
            HOST,
            "/v1/cache-probe?kind=sse",
            headers=("Cache-Control: only-if-cached",),
        )[0] == 504
        assert edge.request(HOST, "/v1/cache-probe?kind=sse")[0] == 200
        assert edge.origin_server.rule_hits["/v1/cache-probe?kind=sse"] == 2

        # 5. site-performance-v2 capability gating rejects rules when capability is omitted.
        edge.server.active = _build_release(
            3,
            edge,
            cert,
            key,
            site_performance,
            include_v2_capability=False,
        )
        edge.wake(force=True)
        wait_for(
            lambda: any(
                item["release_sequence"] == 3
                and item["result"] == "failed"
                and "site-performance-v2" in item.get("message", "")
                for item in edge.server.applies
            ),
            seconds=15,
        )
        assert json.loads((edge.path / "snapshot.json").read_text())["release_sequence"] == 2

    print("ALL_SITE_PERFORMANCE_RULES_E2E_GATES_PASS", flush=True)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit(__doc__)
    main(Path(sys.argv[1]).resolve())
