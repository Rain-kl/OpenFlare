"""Exercise real Edge QUIC ingress with the existing local Controller fixture.

Uses an actual Edge process and an independent H3 client executable. Does not
contact the public controller, modify deployed nodes, or open public ports.
"""

import base64
import hashlib
import http.server
import json
import os
import socket
from pathlib import Path
import subprocess
import sys
import tempfile
import threading

from runtime_smoke import Controller, binary_version, release, route, start_controller, unused_port, wait_for


class InspectOrigin(Controller):
    def do_GET(self):
        self.server.forwarded_private_header.append(
            self.headers.get("x-openflare-internal-h3-auth") is not None
            or self.headers.get("x-openflare-internal-h3-ip") is not None)
        super().do_GET()

    def do_POST(self):
        self.server.forwarded_private_header.append(
            self.headers.get("x-openflare-internal-h3-auth") is not None
            or self.headers.get("x-openflare-internal-h3-ip") is not None)
        super().do_POST()


def main(edge_binary: str, h3_binary: str):
    controller = start_controller(binary_version(edge_binary))
    origin = http.server.ThreadingHTTPServer(("127.0.0.1", 0), InspectOrigin)
    origin.origins = {}
    origin.forwarded_private_header = []
    origin.waf_fixture_hits = []
    threading.Thread(target=origin.serve_forever, daemon=True).start()
    try:
        with tempfile.TemporaryDirectory(prefix="openflare-http3-full-") as temp:
            root = Path(temp)
            state = root / "state"
            state.mkdir()
            token = root / "token"
            token.write_text("discovery-credential")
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
            allowed = {"edge.test", "waf.edge.test", "strict.edge.test", "pow.edge.test", "cache.edge.test"}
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
            controller.active = active
            # Same persisted performance fixture used by the existing e2e suite.
            policy = json.loads(Path(__file__).with_name("performance_policy.json").read_text())
            controller.performance = {**policy, "ofc_disk_capacity_mib": 0, "ofc_memory_capacity_mib": 0}
            (state / "performance-policy.json").write_text(json.dumps({"settings": controller.performance}))
            http_port, tls_port = unused_port(), unused_port()
            udp_port = unused_port(kind=socket.SOCK_DGRAM)
            logfile = root / "edge.log"
            args = [edge_binary, "run", "--server-url", f"http://127.0.0.1:{controller.server_port}",
                    "--token-file", str(token), "--state-dir", str(state),
                    "--http-listen", f"127.0.0.1:{http_port}",
                    "--tls-listen", f"127.0.0.1:{tls_port}",
                    "--http3-listen", f"127.0.0.1:{udp_port}",
                    "--http3-advertise-port", "443", "--ofc-peer-port", "0"]
            env = {**os.environ, "NO_PROXY": "*", "no_proxy": "*", "RUST_LOG": "info"}

            def probe(host="edge.test", path="/fixture", *, method="GET", body=None,
                      headers=(), sni=None, ca=None, bind=None):
                command = [h3_binary, "--listen", f"127.0.0.1:{udp_port}", "--ca", str(ca or certificate),
                           "--sni", sni or host, "--host", host, "--path", path,
                           "--method", method]
                if bind is not None:
                    command.extend(["--bind", bind])
                for header in headers:
                    command.extend(["--header", header])
                if body is not None:
                    command.extend(["--body", body])
                completed = subprocess.run(command, env=env, text=True, capture_output=True,
                                           timeout=15)
                assert completed.returncode == 0, (
                    f"HTTP/3 client failed ({completed.returncode}): "
                    f"stdout={completed.stdout!r}; stderr={completed.stderr!r}"
                )
                return json.loads(completed.stdout)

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
                    print("PASS real QUIC GET -> HTTPS Pingora -> origin, external NAT Alt-Svc and private header isolation", flush=True)
                    rejected = probe(path="/invalid-get-body", method="GET", body="bad-get-body")
                    assert rejected["status"] == 400, rejected
                    assert "/invalid-get-body" not in origin.origins
                    oversized = probe(path="/oversized", method="POST",
                                      headers=["content-length: 268435457"])
                    assert oversized["status"] == 413, oversized
                    assert "/oversized" not in origin.origins
                    print("PASS HTTP/3 rejects hidden GET bodies and oversized declared requests before proxying", flush=True)

                    unauth = probe("basic.edge.test", "/private")
                    assert unauth["status"] == 401, unauth
                    auth = base64.b64encode(b"alice:fixture-password").decode()
                    authenticated = probe("basic.edge.test", "/private",
                                          headers=[f"authorization: Basic {auth}"])
                    assert authenticated["status"] == 200 and authenticated["body"] == "basic.edge.test /private", authenticated
                    print("PASS HTTP/3 Basic authentication enforced through Pingora", flush=True)
                    challenge = probe("pow.edge.test", "/")
                    assert challenge["status"] == 200 and "custom pow pow.edge.test" in challenge["body"], challenge
                    print("PASS HTTP/3 PoW challenge uses the existing Pingora policy", flush=True)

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

                    # Real controller should retain access logging under the H3 relay.
                    wait_for(lambda: any(
                        row["host"] == "strict.edge.test" and row.get("waf", {}).get("action") == "blocked"
                        for heartbeat in controller.heartbeats for row in heartbeat.get("access_logs", [])
                    ), seconds=18)
                    print("PASS H3 WAF audit arrives in controller heartbeat", flush=True)
                    audit = next(row["waf"] for heartbeat in controller.heartbeats
                        for row in heartbeat.get("access_logs", [])
                        if row["host"] == "strict.edge.test" and row.get("waf", {}).get("action") == "blocked")
                    assert "HTTP/3.0" in audit["request"]["message"], audit
                    print("PASS WAF audit records original HTTP/3 protocol instead of local HTTP/1.1 relay", flush=True)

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
                    wait_for(lambda: probe(path="/rotated", ca=rotated_cert)["status"] == 200,
                             seconds=25)
                    retired_probe = subprocess.run([
                        h3_binary, "--listen", f"127.0.0.1:{udp_port}", "--ca", str(certificate),
                        "--sni", "edge.test", "--host", "edge.test", "--path", "/old",
                    ], env=env, text=True, capture_output=True, timeout=15)
                    assert retired_probe.returncode != 0, "old certificate remained valid for new QUIC handshake"
                    print("PASS real Controller TLS rotation updates HTTP/3 certificates and rejects previous generation", flush=True)

                    assert not any(origin.forwarded_private_header), "internal relay headers reached origin"
                    assert edge.poll() is None, "Edge stopped during HTTP/3 acceptance"
                except Exception:
                    sys.stderr.write(logfile.read_text()[-16000:])
                    raise
                finally:
                    if edge.poll() is None:
                        edge.terminate()
                        try:
                            edge.wait(timeout=8)
                        except subprocess.TimeoutExpired:
                            edge.kill()
                            edge.wait(timeout=5)
    finally:
        controller.shutdown()
        controller.server_close()
        origin.shutdown()
        origin.server_close()


if __name__ == "__main__":
    main(str(Path(sys.argv[1]).resolve()), str(Path(sys.argv[2]).resolve()))
