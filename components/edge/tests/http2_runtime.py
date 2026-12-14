#!/usr/bin/env python3
"""Wire-level HTTP/2 stream deadlines and multiplexing against a local Edge.

The fixture uses the existing local Controller, an ordinary HTTP origin and
a Go HTTP/2 client. It does not contact a deployed controller or origin.

Usage:
    python3 components/edge/tests/http2_runtime.py /path/to/openflare-edge
"""
from __future__ import annotations

import hashlib
import http.server
import json
import os
from pathlib import Path
import subprocess
import sys

from smoke_harness import Controller, SmokeEdge, release, route, wait_for


HOST = "h2-stream.edge.test"
STALL_RESPONSE_BYTES = 32 * 1024 * 1024
STALL_RESPONSE_CHUNK = b"x" * (16 * 1024)


class StreamOrigin(Controller):
    def do_GET(self):
        if self.path == "/test":
            self.answer(b"http2-fixture /test")
            return
        if self.path.startswith("/stall-download/"):
            self.send_response(200)
            self.send_header("Content-Length", str(STALL_RESPONSE_BYTES))
            self.end_headers()
            try:
                for _ in range(STALL_RESPONSE_BYTES // len(STALL_RESPONSE_CHUNK)):
                    self.wfile.write(STALL_RESPONSE_CHUNK)
                    self.wfile.flush()
            except (BrokenPipeError, ConnectionResetError, TimeoutError):
                # The Edge closes this origin response after the client's H2
                # window stalls and its downstream stream is reset.
                pass
            return
        super().do_GET()

    def do_POST(self):
        if self.path in ("/stall", "/progress"):
            body = self.read_request_body()
            if body is not None:
                self.answer(
                    json.dumps({
                        "bytes": len(body),
                        "sha256": hashlib.sha256(body).hexdigest(),
                    }).encode(),
                    headers=(("Content-Type", "application/json"),),
                )
            return
        super().do_POST()


def main(edge_binary: Path) -> None:
    with SmokeEdge(edge_binary) as edge:
        edge.origin_server.RequestHandlerClass = StreamOrigin
        # The Go client validates both the certificate chain and SNI. Give this
        # isolated fixture an explicit DNS SAN and trust only its ephemeral PEM.
        subprocess.run(
            [
                "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                "-subj", f"/CN={HOST}", "-days", "1",
                "-addext", f"subjectAltName=DNS:{HOST}",
                "-out", str(edge.certificate), "-keyout", str(edge.key),
            ],
            check=True, capture_output=True,
        )
        subprocess.run(
            ["openssl", "verify", "-CAfile", str(edge.certificate),
             "-verify_hostname", HOST, str(edge.certificate)],
            check=True, capture_output=True,
        )
        cert_pem = edge.certificate.read_text()
        key_pem = edge.key.read_text()
        cert_sha256 = hashlib.sha256((cert_pem.strip() + "\n").encode()).hexdigest()
        edge.server.cert_keys = {"1": (cert_sha256, key_pem)}
        active = release(
            2,
            edge.origin,
            edge.tls_origin,
            cert_pem,
            key_pem,
            extra_routes=(route(edge.origin, 90, HOST),),
        )
        # An idle timeout shorter than the per-stream write deadline would
        # tear down the connection independently of the stream being tested.
        edge.server.performance["h2_idle_timeout"] = 120
        edge.server.active = active
        edge.wake(force=True)
        wait_for(
            lambda: (
                (edge.path / "snapshot.json").exists()
                and json.loads((edge.path / "snapshot.json").read_text())
                .get("release_sequence") == 2
            ),
            seconds=40,
        )
        wait_for(
            lambda: json.loads((edge.path / "performance-policy.json").read_text())
            .get("settings", {}).get("h2_idle_timeout") == 120,
            seconds=40,
        )
        ready = subprocess.run(
            ["curl", "--silent", "--show-error", "--cacert", str(edge.certificate), "--http2",
             "--resolve", f"{HOST}:{edge.tls_port}:127.0.0.1",
             "--write-out", "\\n%{http_version}",
             f"https://{HOST}:{edge.tls_port}/test"],
            capture_output=True, text=True, timeout=15, check=True,
        )
        assert ready.stdout.splitlines() == ["http2-fixture /test", "2"], ready.stdout
        helper = edge.path / "http2-stalled-stream"
        source = Path(__file__).parent / "testdata" / "http2_stalled_stream.go"
        subprocess.run(
            ["go", "build", "-o", str(helper), str(source)],
            check=True,
            env={**os.environ, "GO111MODULE": "off", "CGO_ENABLED": "0"},
            timeout=70,
        )
        completed = subprocess.run(
            [
                str(helper),
                "--host", HOST,
                "--addr", f"127.0.0.1:{edge.tls_port}",
                "--ca-cert", str(edge.certificate),
                "--wait", "65s",
                "--request-wait", "30s",
            ],
            capture_output=True,
            text=True,
            timeout=230,
        )
        print(completed.stdout, end="", flush=True)
        assert completed.returncode == 0, (
            f"HTTP/2 wire regression failed, exit={completed.returncode}: "
            f"{completed.stdout[-3000:]} {completed.stderr[-3000:]}"
        )
        report = json.loads(completed.stdout)
        assert report["response_sibling_same_connection"]
        assert report["request_after_reset_same_connection"]
        assert report["response_after_reset_same_connection"]
    print("ALL_HTTP2_STREAM_DEADLINE_GATES_PASS", flush=True)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit(__doc__)
    main(Path(sys.argv[1]).resolve())
