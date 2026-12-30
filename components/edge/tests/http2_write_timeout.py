#!/usr/bin/env python3
"""Real HTTP/2 flow-control deadline and multiplexing against an isolated Edge.

No deployed services or production credentials are accessed. The Go client
trusts only the test's ephemeral SAN certificate and verifies its hostname.
Set OPENFLARE_H2_READ_DEADLINES=1 to run the separate preface and pre-upstream
body deadline checks against the same standard Edge binary.
"""
from __future__ import annotations

import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys

from smoke_harness import Controller, SmokeEdge, release, route, wait_for


HOST = "h2-stream.edge.test"
AUTH_HOST = "h2-auth.edge.test"
STALL_SIZE = 32 * 1024 * 1024
CHUNK = b"x" * (16 * 1024)


class StreamOrigin(Controller):
    def do_GET(self):
        if self.path == "/test":
            self.answer(b"http2-fixture /test")
            return
        if self.path == "/stall-download":
            self.send_response(200)
            self.send_header("Content-Length", str(STALL_SIZE))
            self.end_headers()
            try:
                for _ in range(STALL_SIZE // len(CHUNK)):
                    self.wfile.write(CHUNK)
                    self.wfile.flush()
            except (BrokenPipeError, ConnectionResetError, TimeoutError):
                # The downstream H2 flow-control stall aborts only this body.
                pass
            return
        super().do_GET()

    def do_POST(self):
        if self.path != "/progress":
            return super().do_POST()
        body = self.read_request_body()
        if body is not None:
            self.answer(
                json.dumps({
                    "bytes": len(body),
                    "sha256": hashlib.sha256(body).hexdigest(),
                }).encode(),
                headers=(("Content-Type", "application/json"),),
            )


def main(binary: Path) -> None:
    with SmokeEdge(binary) as edge:
        edge.origin_server.RequestHandlerClass = StreamOrigin
        # The standard fixture's default certificate has no SAN for HOST.
        subprocess.run(
            ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
             "-subj", f"/CN={HOST}", "-days", "1",
             "-addext", f"subjectAltName=DNS:{HOST},DNS:{AUTH_HOST}",
             "-out", str(edge.certificate), "-keyout", str(edge.key)],
            check=True, capture_output=True,
        )
        subprocess.run(
            ["openssl", "verify", "-CAfile", str(edge.certificate),
             "-verify_hostname", HOST, str(edge.certificate)],
            check=True, capture_output=True,
        )
        cert = edge.certificate.read_text()
        key = edge.key.read_text()
        fingerprint = hashlib.sha256((cert.strip() + "\n").encode()).hexdigest()
        edge.server.cert_keys = {"1": (fingerprint, key)}
        local_stall_group = {
            "id": 90,
            "name": "local-waf-stall",
            "enabled": True,
            "is_global": False,
            "graph": {
                "entry": "ua",
                "nodes": {
                    "ua": {
                        "type": "ua_check",
                        "config": {
                            "block_custom_ua": True,
                            "custom_ua_patterns": ["^local-waf-stall$"],
                        },
                        "next": {"true": "allow", "false": "block"},
                    },
                    "block": {
                        "type": "block",
                        "config": {
                            "status_code": 403,
                            # Exceeds Go's 4 MiB H2 stream window so write_local_body stalls.
                            "response_body": "B" * (6 * 1024 * 1024),
                        },
                    },
                    "allow": {"type": "allow"},
                },
            },
        }
        read_deadlines = os.environ.get("OPENFLARE_H2_READ_DEADLINES") == "1"
        routes = [route(edge.origin, 90, HOST)]
        if read_deadlines:
            routes.append(
                route(
                    edge.origin,
                    91,
                    AUTH_HOST,
                    basic_auth_username="alice",
                    basic_auth_password="fixture-password",
                    site_auth_ttl_hours=1,
                    site_auth_key="a" * 64,
                )
            )
        edge.server.active = release(
            2, edge.origin, edge.tls_origin, cert, key,
            extra_routes=tuple(routes),
            extra_groups=(local_stall_group,),
            extra_bindings=({"route_id": 90, "rule_group_ids": [90]},),
        )
        # The connection-level idle timeout must exceed the per-stream
        # writer deadline, otherwise the test cannot prove sibling reuse.
        edge.server.performance["h2_idle_timeout"] = 120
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

        # Snapshot persistence can precede installation of the rotated TLS
        # certificate. Require a verified request on the actual H2 listener.
        def h2_ready():
            probe = subprocess.run(
                ["curl", "--silent", "--show-error", "--cacert", str(edge.certificate),
                 "--http2", "--resolve", f"{HOST}:{edge.tls_port}:127.0.0.1",
                 "--write-out", "\\n%{http_version}", "--max-time", "5",
                 f"https://{HOST}:{edge.tls_port}/test"],
                capture_output=True, text=True, timeout=8, check=True,
            )
            return probe.stdout.splitlines() == ["http2-fixture /test", "2"]

        wait_for(h2_ready, seconds=40)
        helper = edge.path / "http2-write-timeout-probe"
        source = Path(__file__).parent / "testdata" / "http2_write_timeout.go"
        subprocess.run(
            ["go", "build", "-o", str(helper), str(source)],
            check=True,
            env={**os.environ, "GO111MODULE": "off", "CGO_ENABLED": "0"},
            timeout=70,
        )
        cmd = [
            str(helper), "--host", HOST,
            "--addr", f"127.0.0.1:{edge.tls_port}",
            "--ca-cert", str(edge.certificate), "--wait", "65s",
        ]
        if read_deadlines:
            cmd.extend(["--auth-host", AUTH_HOST])
        result = subprocess.run(
            cmd,
            capture_output=True, text=True, timeout=145,
        )
        print(result.stdout, end="", flush=True)
        assert result.returncode == 0, (
            f"HTTP/2 flow-control regression failed (exit {result.returncode}): "
            f"{result.stdout[-3000:]} {result.stderr[-3000:]}"
        )
    if not read_deadlines:
        print("ALL_HTTP2_FLOW_CONTROL_ISOLATION_GATES_PASS", flush=True)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit(__doc__)
    main(Path(sys.argv[1]).resolve())
