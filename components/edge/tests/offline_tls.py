"""Isolated real TLS tests for optional sealed offline authorization."""

import hashlib
import http.server
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import time

from runtime_smoke import Controller, binary_version, release, start_controller, unused_port, wait_for


def main(binary):
    server = start_controller(binary_version(binary))
    origin = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Controller)
    origin.origins = {}
    threading.Thread(target=origin.serve_forever, daemon=True).start()
    try:
        with tempfile.TemporaryDirectory(prefix="edge-offline-tls-") as root_name:
            root = Path(root_name)
            state = root / "state"
            state.mkdir()
            credential = root / "operator.key"
            credential.write_bytes(os.urandom(32))
            credential.chmod(0o600)
            token = root / "token"
            token.write_text("discovery-credential")
            certs = {}
            for version in (1, 2):
                certificate = root / f"certificate-{version}.pem"
                key = root / f"private-{version}.pem"
                subprocess.run([
                    "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-subj", "/CN=edge.test", "-addext", "subjectAltName=DNS:edge.test",
                    "-out", str(certificate), "-keyout", str(key),
                ], capture_output=True, check=True)
                certs[version] = (certificate, certificate.read_text(), key.read_text())

            def version(sequence):
                certificate, pem, private_key = certs[sequence]
                server.cert_keys = {"1": (
                    hashlib.sha256((pem.strip() + "\n").encode()).hexdigest(), private_key)}
                target = release(sequence, f"http://127.0.0.1:{origin.server_port}",
                                 "https://127.0.0.1:1", pem, private_key)
                payload = json.loads(target["payload_json"])
                route = payload["snapshot"]["routes"][0]
                route["origin_host"] = f"origin-{sequence}.test"
                route["redirect_http"] = False
                payload["snapshot"]["routes"] = [route]
                payload["snapshot"]["waf"]["bindings"] = []
                target["payload_json"] = json.dumps(payload)
                target["payload_checksum"] = hashlib.sha256(target["payload_json"].encode()).hexdigest()
                return target

            server.active = version(1)
            policy = json.loads(Path(__file__).with_name("performance_policy.json").read_text())
            server.performance = {**policy, "ofc_disk_capacity_mib": 0, "ofc_memory_capacity_mib": 0}
            (state / "performance-policy.json").write_text(json.dumps({"settings": server.performance}))
            http_port, tls_port = unused_port(), unused_port()
            while tls_port == http_port:
                tls_port = unused_port()
            log = root / "edge.log"
            lease = 15

            def request(sequence, tls=True):
                scheme, port = ("https", tls_port) if tls else ("http", http_port)
                result = subprocess.run([
                    "curl", "-sS", "--noproxy", "*", "--max-time", "2",
                    *(["--cacert", str(certs[sequence][0])] if tls else []),
                    "--resolve", f"edge.test:{port}:127.0.0.1",
                    f"{scheme}://edge.test:{port}/fixture",
                ], text=True, capture_output=True)
                return result.returncode == 0 and result.stdout == f"origin-{sequence}.test /fixture"

            def sealed_path():
                files = list((state / "offline-tls").glob("*-*.json"))
                assert len(files) == 1, f"expected one sealed generation, got {len(files)}"
                return files[0]

            with log.open("w") as log_file:
                def launch(configured_lease=lease):
                    return subprocess.Popen([
                        binary, "run", "--server-url", f"http://127.0.0.1:{server.server_port}",
                        "--token-file", str(token), "--state-dir", str(state),
                        "--http-listen", f"127.0.0.1:{http_port}",
                        "--tls-listen", f"127.0.0.1:{tls_port}",
                        "--ofc-peer-port", "0",
                        "--offline-tls-key-file", str(credential),
                        "--offline-tls-lease-secs", str(configured_lease),
                    ], stdout=log_file, stderr=subprocess.STDOUT,
                        env={**os.environ,
                             "HTTP_PROXY": "http://127.0.0.1:1", "HTTPS_PROXY": "http://127.0.0.1:1",
                             "ALL_PROXY": "http://127.0.0.1:1", "NO_PROXY": "127.0.0.1,localhost",
                             "http_proxy": "http://127.0.0.1:1", "https_proxy": "http://127.0.0.1:1",
                             "all_proxy": "http://127.0.0.1:1", "no_proxy": "127.0.0.1,localhost"})

                def stop(edge):
                    if edge.poll() is None:
                        edge.kill()
                    edge.wait(timeout=5)

                edge = launch()
                try:
                    wait_for(lambda: request(1) and sealed_path().is_file(), seconds=35)
                    encrypted = sealed_path().read_bytes()
                    assert b"PRIVATE KEY" not in encrypted and b"BEGIN CERTIFICATE" not in encrypted
                    assert (sealed_path().stat().st_mode & 0o077) == 0
                    print("PASS controller-bound TLS key sealed without plaintext", flush=True)

                    stop(edge)
                    server.offline = True
                    edge = launch()
                    wait_for(lambda: request(1) and request(1, tls=False), seconds=20)
                    print("PASS HTTPS cold start from sealed credentials with controller offline", flush=True)

                    wait_for(lambda: not request(1) and request(1, tls=False), seconds=22)
                    print("PASS offline lease expiry rejects new TLS and preserves HTTP", flush=True)

                    server.offline = False
                    wait_for(lambda: request(1), seconds=20)
                    print("PASS authenticated controller refresh restores HTTPS after lease expiry", flush=True)
                    stop(edge)

                    saved = sealed_path().read_bytes()
                    envelope = json.loads(saved)
                    ciphertext = envelope["ciphertext"]
                    envelope["ciphertext"] = ("0" if ciphertext[0] != "0" else "1") + ciphertext[1:]
                    sealed_path().write_text(json.dumps(envelope))
                    server.offline = True
                    edge = launch()
                    wait_for(lambda: request(1, tls=False), seconds=20)
                    assert not request(1), "tampered ciphertext was accepted for HTTPS"
                    print("PASS tampered ciphertext fails closed without blocking offline HTTP", flush=True)
                    stop(edge)
                    sealed_path().write_bytes(saved)
                    original_key = credential.read_bytes()
                    credential.write_bytes(os.urandom(32))
                    edge = launch()
                    wait_for(lambda: request(1, tls=False), seconds=20)
                    assert not request(1), "wrong external key was accepted for HTTPS"
                    stop(edge)
                    credential.write_bytes(original_key)
                    print("PASS wrong external encryption key fails closed", flush=True)

                    # A shorter local lease cannot extend the prior controller grant.
                    edge = launch(configured_lease=1)
                    wait_for(lambda: request(1, tls=False), seconds=20)
                    assert not request(1), "shorter local lease was bypassed after restart"
                    print("PASS shorter configured lease cannot extend an existing offline grant", flush=True)
                    stop(edge)

                    server.offline = False
                    edge = launch()
                    wait_for(lambda: request(1), seconds=20)
                    server.active = version(2)
                    wait_for(lambda: request(2), seconds=25)
                    stop(edge)
                    server.offline = True
                    edge = launch()
                    wait_for(lambda: request(2), seconds=20)
                    assert not request(1), "old TLS generation remained active after rotation"
                    print("PASS rotated certificate survives offline cold start", flush=True)

                    server.offline = False
                    server.quarantined = True
                    wait_for(lambda: (state / "offline-tls" / "revoked.json").is_file(), seconds=20)
                    assert not request(2), "quarantined TLS key still authorized"
                    stop(edge)
                    server.offline = True
                    edge = launch()
                    wait_for(lambda: request(2, tls=False), seconds=20)
                    assert not request(2), "quarantined key restored after restart"
                    print("PASS quarantine fences restart and deletes offline authorization", flush=True)
                except Exception:
                    sys.stderr.write(log.read_text()[-9000:])
                    raise
                finally:
                    stop(edge)
    finally:
        server.shutdown()
        server.server_close()
        origin.shutdown()
        origin.server_close()


if __name__ == "__main__":
    main(str(Path(sys.argv[1]).resolve()))
