"""Bounded, independent RFC 9114/9204/9001 acceptance for the real Edge.

Runs only against a temporary localhost Controller, origin and HTTP/3 Edge.
Requires h3spec 0.1.15 and the repository's Rust HTTP/3 probe executable.
No production service, network host, or long-running soak workload is used.
"""

import argparse
from contextlib import nullcontext
import errno
import hashlib
import http.server
import json
import os
import platform
from pathlib import Path
import re
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request

from http3_network import UdpPortForwarder
from smoke_harness import binary_version, make_pages, release, route, start_controller, unused_port, wait_for


ROOT = Path(__file__).resolve().parents[3]
LOCAL = ROOT / ".local" / "http3"
H3SPEC_VERSION = "0.1.15"
H3SPEC_SHA256 = "c3c5f497153f4ba81f82023791ba7f9a4bc46d4141211e614196f141c5996830"
H3SPEC_URL = (
    f"https://github.com/kazu-yamamoto/h3spec/releases/download/"
    f"v{H3SPEC_VERSION}/h3spec-linux-x86_64"
)


def pinned_h3spec(allow_install: bool) -> Path:
    destination = LOCAL / "references" / f"h3spec-{H3SPEC_VERSION}-linux-x86_64"
    if destination.is_file():
        actual = hashlib.sha256(destination.read_bytes()).hexdigest()
        if actual != H3SPEC_SHA256:
            raise ValueError(f"h3spec SHA-256 mismatch: {destination} ({actual})")
        return destination
    if not allow_install:
        raise FileNotFoundError(
            f"Missing {destination}; use --install-h3spec to fetch the pinned release"
        )
    if platform.system() != "Linux" or platform.machine() not in ("x86_64", "amd64"):
        raise RuntimeError("The pinned h3spec executable is Linux x86_64 only")
    destination.parent.mkdir(parents=True, exist_ok=True)
    checksum = hashlib.sha256()
    size = 0
    temp_path = None
    try:
        with tempfile.NamedTemporaryFile(dir=destination.parent, delete=False) as output:
            temp_path = Path(output.name)
            with urllib.request.urlopen(H3SPEC_URL, timeout=30) as response:
                while chunk := response.read(64 * 1024):
                    size += len(chunk)
                    if size > 70 * 1024 * 1024:
                        raise ValueError("h3spec binary exceeds expected size")
                    checksum.update(chunk)
                    output.write(chunk)
        if checksum.hexdigest() != H3SPEC_SHA256:
            raise ValueError("Pinned h3spec binary SHA-256 verification failed")
        temp_path.chmod(0o755)
        os.replace(temp_path, destination)
    finally:
        if temp_path is not None and temp_path.exists():
            temp_path.unlink()
    print(f"Verified h3spec {H3SPEC_VERSION}: {destination}", flush=True)
    return destination


class EarlyOrigin(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, _format, *_args):
        pass

    def _respond(self):
        # The response does not depend on request DATA or trailers. This
        # deliberately exercises legal HTTP/3 early responses before FIN.
        # A finite multi-packet response tests QUIC 1-RTT loss, packet
        # reordering and receiver flow-control without a load/soak run.
        body = bytes(range(256)) * 1024 if self.path == "/quic-payload" else b"ok"
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Connection", "close")
        self.end_headers()
        try:
            self.wfile.write(body)
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            # The malformed-message cases deliberately reset HTTP/3 before
            # the origin finishes; a canceled HTTP/1.1 response is expected.
            pass
        self.close_connection = True

    def do_POST(self):
        if self.path != "/duplex":
            return self._respond()
        # The origin sends final HEADERS before receiving the complete H3
        # request. The H3 adapter must forward the remaining DATA to origin
        # while holding the early response until Content-Length/trailers pass.
        self.send_response(200)
        self.send_header("Content-Length", "2")
        self.end_headers()
        self.wfile.flush()
        self.server.early_header_marker.write_text("origin response HEADERS flushed")
        length = int(self.headers["Content-Length"])
        self.server.duplex_received = self.rfile.read(length)
        try:
            self.wfile.write(b"ok")
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            pass
        self.close_connection = True

    do_GET = _respond
    do_PUT = _respond
    do_PATCH = _respond
    do_OPTIONS = _respond
    do_DELETE = _respond


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--edge", type=Path, required=True, help="built openflare-edge")
    parser.add_argument("--probe", type=Path, required=True, help="built examples/http3_probe")
    parser.add_argument("--h3spec", type=Path, help="h3spec 0.1.15 executable; otherwise use worktree-local pinned tool")
    parser.add_argument("--install-h3spec", action="store_true", help="explicitly fetch and SHA-256 verify h3spec into .local/http3/")
    parser.add_argument(
        "--wire-vectors",
        action="store_true",
        help="also run the independent strict aioquic wire matrix (install requirements-http3-conformance.txt)",
    )
    args = parser.parse_args()
    if args.h3spec is None:
        args.h3spec = pinned_h3spec(args.install_h3spec)
    for path in (args.edge, args.probe, args.h3spec):
        if not path.is_file():
            raise FileNotFoundError(path)

    (LOCAL / "runs").mkdir(parents=True, exist_ok=True)
    (LOCAL / "evidence").mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="rfc-acceptance-", dir=LOCAL / "runs") as temp:
        controller = start_controller(binary_version(str(args.edge)))
        origin = http.server.ThreadingHTTPServer(("127.0.0.1", 0), EarlyOrigin)
        threading.Thread(target=origin.serve_forever, daemon=True).start()
        edge = None
        try:
            root = Path(temp)
            origin.early_header_marker = root / "origin-early-headers.marker"
            origin.duplex_received = None
            certificate, key = root / "cert.pem", root / "key.pem"
            subprocess.run(
                ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                 "-subj", "/CN=localhost", "-addext", "subjectAltName=DNS:localhost",
                 "-addext", "basicConstraints=critical,CA:FALSE", "-out", str(certificate),
                 "-keyout", str(key)], check=True, capture_output=True, timeout=12
            )
            pem, private_key = certificate.read_text(), key.read_text()
            fingerprint = hashlib.sha256((pem.strip() + "\n").encode()).hexdigest()
            controller.cert_keys = {"1": (fingerprint, private_key)}
            upstream = f"http://127.0.0.1:{origin.server_port}"
            controller.active = release(1, upstream, upstream, pem, private_key,
                                        extra_routes=[route(upstream, 21, "localhost")])
            controller.pages = make_pages(1, b"http3 RFC local fixture")
            controller.pages_catalog = True
            controller.pages_download_gate = threading.Event()
            controller.pages_download_gate.set()
            performance = json.loads((ROOT / "components/edge/tests/performance_policy.json").read_text())
            controller.performance = performance
            state = root / "state"
            state.mkdir()
            (state / "performance-policy.json").write_text(json.dumps({"settings": performance}))
            token = root / "token"
            token.write_text("discovery-credential")
            udp = unused_port(kind=socket.SOCK_DGRAM)
            cmd = [
                str(args.edge), "run", "--server-url",
                f"http://127.0.0.1:{controller.server_port}",
                "--token-file", str(token), "--state-dir", str(state),
                "--http-listen", f"127.0.0.1:{unused_port()}",
                "--tls-listen", f"127.0.0.1:{unused_port()}",
                "--http3-listen", f"127.0.0.1:{udp}",
                "--http3-advertise-port", "443", "--ofc-peer-port", "0",
            ]
            env = {**os.environ, "NO_PROXY": "*", "no_proxy": "*"}
            edge_log = LOCAL / "evidence" / "edge-rfc-conformance.log"
            with edge_log.open("w") as log:
                edge = subprocess.Popen(cmd, stdout=log, stderr=subprocess.STDOUT, env=env)
            wait_for(
                lambda: (state / "ready.json").is_file()
                and any(x["result"] == "success" for x in controller.applies),
                seconds=30,
            )

            def probe(method="GET", body=None, declared_length=None, headers=(), trailers=(), early=False, listen=None):
                destination = listen or ("127.0.0.1", udp)
                command = [
                    str(args.probe), "--listen", f"{destination[0]}:{destination[1]}", "--sni", "localhost",
                    "--host", "localhost", "--ca", str(certificate), "--path", "/rfc",
                    "--method", method, "--timeout-seconds", "6",
                ]
                if body is not None:
                    command.extend(["--body", body])
                if declared_length is not None:
                    command.extend(["--header", f"content-length: {declared_length}"])
                for header in headers:
                    command.extend(["--header", header])
                for trailer in trailers:
                    command.extend(["--trailer", trailer])
                if early:
                    command.append("--response-before-finish")
                result = subprocess.run(command, env=env, text=True, capture_output=True, timeout=14)
                if result.returncode:
                    raise AssertionError(
                        f"{method} returned {result.returncode}: {result.stderr[-1100:]}"
                    )
                parsed = json.loads(result.stdout)
                if parsed["status"] != 200 or parsed["body"] != "ok":
                    raise AssertionError(f"{method} result: {parsed!r}")
                return parsed

            probe()
            print("PASS HTTP/3 GET and native Pingora upstream", flush=True)

            # A syntactically valid basic CONNECT or a request with a custom
            # scheme and no authority is unsupported here, not malformed.
            for options in (
                ("--method", "CONNECT", "--connect-authority", "localhost:443"),
                ("--authorityless-scheme", "custom"),
            ):
                check = subprocess.run(
                    [
                        str(args.probe), "--listen", f"127.0.0.1:{udp}",
                        "--sni", "localhost", "--host", "localhost",
                        "--ca", str(certificate), "--path", "/rfc",
                        "--timeout-seconds", "6", *options,
                    ],
                    env=env, text=True, capture_output=True, timeout=14,
                )
                assert check.returncode == 0, (options, check.stderr)
                result = json.loads(check.stdout)
                assert result["status"] == 501, (options, result)
            print("PASS valid basic CONNECT and authorityless non-HTTP scheme return HTTP 501", flush=True)

            for method in ("POST", "PUT", "PATCH"):
                probe(method=method, body="rfc-body", early=True)
            print("PASS POST/PUT/PATCH receive HTTP response before request FIN", flush=True)

            upload = b"streaming-http3-" * 8192
            upload_path = root / "streaming-upload.bin"
            upload_path.write_bytes(upload)
            duplex_command = [
                str(args.probe), "--listen", f"127.0.0.1:{udp}",
                "--sni", "localhost", "--host", "localhost",
                "--ca", str(certificate), "--path", "/duplex",
                "--method", "POST", "--body-file", str(upload_path),
                "--header", f"content-length: {len(upload)}",
                "--resume-body-after-marker", str(origin.early_header_marker),
                "--trailer", "x-integrity: confirmed",
                "--timeout-seconds", "10",
            ]
            sent = subprocess.run(duplex_command, env=env, text=True,
                                  capture_output=True, timeout=16)
            if sent.returncode:
                raise AssertionError(f"early origin HEADERS caused duplex failure: {sent.stderr[-1000:]}")
            duplex = json.loads(sent.stdout)
            assert duplex["status"] == 200 and duplex["body"] == "ok", duplex
            assert origin.early_header_marker.is_file(), "origin did not send early HEADERS"
            assert origin.duplex_received == upload, "early response truncated the origin upload"
            print("PASS complete deferred HTTP/3 upload after early origin HEADERS and trailers", flush=True)

            for bounded in (False, True):
                probe(method="POST", body="test",
                      declared_length=4 if bounded else None,
                      trailers=("x-integrity: abc123", "x-trace-id: 1"))
            print("PASS valid H3 request trailers with and without Content-Length", flush=True)

            # RFC 9114 §4.1.2 requires H3_MESSAGE_ERROR, not merely HTTP
            # status 400, when the received DATA length disagrees with the
            # Content-Length or when that field is malformed.
            for declared, body in ((0, "x"), (1, "ab"), (3, "ab"), (65537, "ab")):
                try:
                    probe(method="POST", body=body, declared_length=declared)
                except AssertionError as error:
                    if "Remote reset: H3_MESSAGE_ERROR" not in str(error):
                        raise AssertionError(f"Content-Length={declared}: {error}") from error
                else:
                    raise AssertionError(f"malformed Content-Length={declared} was accepted")
            for headers in (("content-length: invalid",),
                            ("content-length: 1", "content-length: 2"),
                            ("host: wrong.example",)):
                try:
                    probe(headers=headers)
                except AssertionError as error:
                    expected = (
                        "Failed to build request headers"
                        if headers == ("host: wrong.example",)
                        else "Remote reset: H3_MESSAGE_ERROR"
                    )
                    if expected not in str(error):
                        raise AssertionError(f"malformed request {headers}: {error}") from error
                else:
                    raise AssertionError(f"malformed request {headers} was accepted")
            print("PASS malformed H3 requests reset with H3_MESSAGE_ERROR", flush=True)

            # RFC 9000/9002: QUIC retransmits handshake and request packets
            # through a userspace port-mapping intermediary. This is not a
            # public NAT, kernel netem or long-running throughput benchmark.
            with UdpPortForwarder(("127.0.0.1", udp),
                                  loss=0.08, latency_ms=2, jitter_ms=1, seed=3) as gateway:
                for _ in range(3):
                    probe(listen=gateway.listen)
                assert gateway.stats["sessions"] >= 3, gateway.stats
                assert gateway.stats["dropped"] > 0, gateway.stats
                print(f"PASS QUIC over loopback UDP NAT + packet loss: {gateway.stats['dropped']} drops", flush=True)

            # h3spec uses one hostname for both DNS resolution and TLS SNI.
            # Edge intentionally binds only IPv4 loopback; a runner resolving
            # localhost to ::1 needs an IPv6-only loopback UDP relay that
            # preserves the original "localhost" SNI and reaches IPv4 Edge.
            try:
                ipv6_gateway = UdpPortForwarder(
                    ("127.0.0.1", udp), listen=("::1", udp),
                )
            except OSError as error:
                if error.errno not in (
                    errno.EAFNOSUPPORT, errno.EADDRNOTAVAIL,
                    errno.EPROTONOSUPPORT,
                ):
                    raise
                ipv6_gateway = nullcontext(None)
                print("INFO IPv6 loopback unavailable for h3spec", flush=True)

            logfile = LOCAL / "evidence" / "h3spec-rfc-full.log"
            with ipv6_gateway as gateway:
                if gateway is not None:
                    probe(listen=("[::1]", udp))
                    assert gateway.stats["upstream"] > 0
                    assert gateway.stats["downstream"] > 0
                    print("PASS IPv6 loopback relay preserves HTTP/3 SNI", flush=True)
                try:
                    with logfile.open("w") as stream:
                        # Each of the 86 cases has its own 1500 ms protocol
                        # deadline; the entire suite has a separate bound.
                        checked = subprocess.run(
                            [str(args.h3spec), "localhost", str(udp), "-n", "-t", "1500"],
                            stdout=stream, stderr=subprocess.STDOUT, timeout=180,
                        )
                except subprocess.TimeoutExpired as error:
                    raise AssertionError(
                        "h3spec exceeded the 180s bounded suite deadline: "
                        + logfile.read_text()[-4000:]
                    ) from error
            text = logfile.read_text()
            match = re.search(r"(\d+) examples?, (\d+) failures?, (\d+) pending", text)
            if not match or int(match.group(1)) < 86 or int(match.group(2)) != 0:
                raise AssertionError(f"h3spec failed ({checked.returncode}): {text[-4000:]}")
            pending = int(match.group(3))
            if pending > 1 or (pending and "PENDING: 0-RTT is not possible" not in text):
                raise AssertionError(f"Unexpected pending h3spec cases: {match.group(0)}")
            if checked.returncode:
                raise AssertionError(f"h3spec exit {checked.returncode}: {text[-1300:]}")
            print(f"PASS h3spec 0.1.15: {match.group(0)}", flush=True)
            if args.wire_vectors:
                try:
                    import aioquic  # noqa: F401
                    import pylsqpack  # noqa: F401
                except ImportError as error:
                    raise RuntimeError(
                        "Missing independent QUIC test dependencies: install "
                        "components/edge/tests/requirements-http3-conformance.txt "
                        "into the worktree-local Python environment"
                    ) from error
                wire_log = LOCAL / "evidence" / "http3-rfc-wire-vectors.jsonl"
                wire_env = {**env, "H3_WIRE_PORT": str(udp)}
                with wire_log.open("w") as stream:
                    wire_result = subprocess.run(
                        [sys.executable, str(Path(__file__).with_name("http3_wire_vectors.py"))],
                        env=wire_env,
                        stdout=stream,
                        stderr=subprocess.STDOUT,
                        timeout=115,
                    )
                if wire_result.returncode:
                    raise AssertionError(
                        "Independent QUIC/QPACK wire vectors failed: "
                        + wire_log.read_text()[-3500:]
                    )
                summary = json.loads(wire_log.read_text().splitlines()[-1])["summary"]
                assert (
                    summary["total"] >= 115
                    and summary["passed"] == summary["total"]
                    and summary["failed"] == 0
                ), summary
                print(
                    f"PASS independent aioquic byte-level vectors: {summary['passed']}/{summary['total']}",
                    flush=True,
                )

                # Independent QUIC transport/TLS cases exercise the real
                # Edge/Quinn listener and packet machinery; the HTTP/3 wire
                # vectors above cannot verify Retry, ALPN or key updates.
                transport_log = LOCAL / "evidence" / "http3-quic-transport.jsonl"
                transport_errors = LOCAL / "evidence" / "http3-quic-transport.stderr.log"
                with transport_log.open("w") as stream, transport_errors.open("w") as errors:
                    transport_result = subprocess.run(
                        [sys.executable, str(Path(__file__).with_name("http3_quic_transport.py"))],
                        env=wire_env,
                        stdout=stream,
                        stderr=errors,
                        timeout=115,
                    )
                if transport_result.returncode:
                    raise AssertionError(
                        "Independent QUIC transport/TLS vectors failed: "
                        + transport_log.read_text()[-4500:]
                        + transport_errors.read_text()[-1200:]
                    )
                transport_summary = json.loads(transport_log.read_text().splitlines()[-1])["summary"]
                assert (
                    transport_summary["total"] >= 17
                    and transport_summary["passed"] == transport_summary["total"]
                    and transport_summary["failed"] == 0
                ), transport_summary
                print(
                    f"PASS independent QUIC v1 transport/TLS vectors: "
                    f"{transport_summary['passed']}/{transport_summary['total']}",
                    flush=True,
                )
        finally:
            if edge is not None and edge.poll() is None:
                edge.terminate()
                try:
                    edge.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    edge.kill()
                    edge.wait(timeout=3)
            controller.shutdown()
            origin.shutdown()
            origin.server_close()


if __name__ == "__main__":
    main()
