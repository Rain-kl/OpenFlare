"""Native snapshot recovery regression, with a scoped ENOSPC fault on Linux."""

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
        with tempfile.TemporaryDirectory(prefix="edge-snapshot-pressure-") as root:
            root = Path(root)
            state = root / "state"
            state.mkdir()
            marker = root / "enospc"
            fault = root / "inject.so"
            subprocess.run(
                [os.environ.get("CC", "cc"), "-shared", "-fPIC", "-Wall", "-Wextra", "-Werror",
                 str(Path(__file__).with_name("inject_snapshot_enospc.c")), "-o", str(fault)],
                check=True,
            )
            certificates = {}
            for sequence in (1, 2, 3):
                cert, key = root / f"cert-{sequence}.pem", root / f"key-{sequence}.pem"
                subprocess.run(
                    ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                     "-subj", "/CN=edge.test", "-addext", "subjectAltName=DNS:edge.test",
                     "-out", str(cert), "-keyout", str(key)], check=True, capture_output=True,
                )
                certificates[sequence] = (cert, cert.read_text(), key.read_text())
            address = f"http://127.0.0.1:{origin.server_port}"

            def version(sequence):
                _, cert_pem, key_pem = certificates[sequence]
                server.cert_keys = {"1": (
                    hashlib.sha256((cert_pem.strip() + "\n").encode()).hexdigest(), key_pem)}
                target = release(sequence, address, "https://127.0.0.1:1", cert_pem, key_pem)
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
            offline_key = root / "operator.key"
            offline_key.write_bytes(os.urandom(32))
            offline_key.chmod(0o600)
            token = root / "token"
            token.write_text("discovery-credential")
            http_port, tls_port = unused_port(), unused_port()
            while tls_port == http_port:
                tls_port = unused_port()

            def current():
                return json.loads((state / "snapshot.json").read_text())["release_sequence"]

            def serves(sequence, *, tls=True):
                scheme, port = ("https", tls_port) if tls else ("http", http_port)
                result = subprocess.run(
                    ["curl", "-sS", "--noproxy", "*", "--max-time", "2",
                     *(["--cacert", str(certificates[sequence][0])] if tls else []),
                     "--resolve", f"edge.test:{port}:127.0.0.1",
                     f"{scheme}://edge.test:{port}/fixture"], capture_output=True, text=True,
                )
                return result.returncode == 0 and result.stdout == f"origin-{sequence}.test /fixture"

            log_path = root / "edge.log"
            with log_path.open("w") as log:
                def launch(*, scope=None, lease=120):
                    return subprocess.Popen(
                        [binary, "run", "--server-url", f"http://127.0.0.1:{server.server_port}",
                         "--token-file", str(token), "--state-dir", str(state),
                         "--http-listen", f"127.0.0.1:{http_port}",
                         "--tls-listen", f"127.0.0.1:{tls_port}", "--ofc-peer-port", "0",
                         "--offline-tls-key-file", str(offline_key),
                         "--offline-tls-lease-secs", str(lease)],
                        env={**os.environ, "LD_PRELOAD": str(fault),
                             **({"OPENFLARE_TEST_SNAPSHOT_SCOPE": scope} if scope else {}),
                             "OPENFLARE_TEST_SNAPSHOT_ROOT": str(state),
                             "OPENFLARE_TEST_SNAPSHOT_ENOSPC": str(marker),
                             "HTTP_PROXY": "http://127.0.0.1:1", "HTTPS_PROXY": "http://127.0.0.1:1",
                             "ALL_PROXY": "http://127.0.0.1:1", "NO_PROXY": "127.0.0.1,localhost",
                             "http_proxy": "http://127.0.0.1:1", "https_proxy": "http://127.0.0.1:1",
                             "all_proxy": "http://127.0.0.1:1", "no_proxy": "127.0.0.1,localhost"},
                        stdout=log, stderr=subprocess.STDOUT,
                    )

                edge = launch()
                try:
                    wait_for(
                        lambda: (state / "ready.json").is_file()
                        and (state / "snapshot.json").is_file()
                        and current() == 1
                        and any(item["release_sequence"] == 1 and item["result"] == "success"
                                for item in server.applies)
                        and serves(1),
                        seconds=30,
                    )
                    marker.touch()
                    server.active = version(2)
                    def failed_persistence():
                        return any(
                            "site snapshot application" in line and "No space left on device" in line
                            for line in log_path.read_text().splitlines()
                        )

                    wait_for(failed_persistence, seconds=15)
                    assert current() == 1 and serves(1), "last-good snapshot was not preserved"
                    print("PASS ENOSPC during TLS rotation: old snapshot and certificate remain active", flush=True)
                    marker.unlink()
                    wait_for(lambda: current() == 2 and serves(2), seconds=15)
                    assert edge.poll() is None
                    print("PASS same-revision snapshot and rotated certificate recovered after space returned", flush=True)

                    # A cold start must retain HTTP service from a saved
                    # snapshot while the readiness document cannot be written.
                    edge.kill()
                    edge.wait(timeout=5)
                    server.offline = True
                    (state / "ready.json").unlink()
                    marker.touch()
                    edge = launch()
                    wait_for(lambda: serves(2, tls=False), seconds=20)
                    wait_for(
                        lambda: any(
                            ("could not persist Edge readiness" in line
                             or "Edge data plane failed to become ready" in line)
                            and "No space left on device" in line
                            for line in log_path.read_text().splitlines()
                        ),
                        seconds=15,
                    )
                    time.sleep(2)
                    assert edge.poll() is None, "Edge exited while persisting readiness under disk pressure"
                    assert not (state / "ready.json").exists(), "readiness was published despite the fault"
                    assert serves(2, tls=False), "offline HTTP service was lost"
                    assert serves(2), "offline TLS key restoration failed while controller and disk were unavailable"
                    marker.unlink()
                    wait_for(lambda: (state / "ready.json").is_file(), seconds=15)
                    readiness = json.loads((state / "ready.json").read_text())
                    assert readiness["pid"] == edge.pid
                    assert readiness["applied_version"] == server.active["version"]
                    assert edge.poll() is None and serves(2, tls=False) and serves(2)
                    server.offline = False
                    wait_for(lambda: serves(2), seconds=30)
                    print("PASS offline cold start survives readiness write pressure and restores HTTPS", flush=True)

                    # Disk pressure limited to the encrypted TLS bundle should
                    # never block a valid online certificate rotation or
                    # snapshot publication. The missing sealed bundle can be
                    # persisted once storage recovers.
                    edge.kill()
                    edge.wait(timeout=5)
                    edge = launch(scope="offline-tls", lease=30)
                    wait_for(lambda: serves(2), seconds=20)
                    marker.touch()
                    server.active = version(3)
                    wait_for(lambda: current() == 3 and serves(3), seconds=25)
                    assert not list((state / "offline-tls").glob("3-*.json")),                         "a TLS bundle was persisted despite injected ENOSPC"
                    print("PASS online HTTPS rotation survives sealed-key write ENOSPC", flush=True)
                    marker.unlink()
                    wait_for(lambda: bool(list((state / "offline-tls").glob("3-*.json")))
                             and serves(3), seconds=35)
                    edge.kill()
                    edge.wait(timeout=5)
                    server.offline = True
                    edge = launch(lease=30)
                    wait_for(lambda: serves(3), seconds=20)
                    print("PASS deferred TLS sealing restores HTTPS after offline restart", flush=True)
                except Exception:
                    sys.stderr.write(log_path.read_text()[-16000:])
                    raise
                finally:
                    if edge.poll() is None:
                        edge.kill()
                    edge.wait(timeout=5)
    finally:
        server.shutdown()
        server.server_close()
        origin.shutdown()
        origin.server_close()


if __name__ == "__main__":
    main(str(Path(sys.argv[1]).resolve()))
