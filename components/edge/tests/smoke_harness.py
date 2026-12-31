"""Shared controller, origin, TLS, HTTP client, and fixture helpers for Edge smoke suites."""

import base64
from contextlib import contextmanager
import hashlib
import http.client
import http.server
import io
import ipaddress
import json
import os
from pathlib import Path
import re
import socket
import ssl
import struct
import subprocess
import sys
import tempfile
import threading
import time
import urllib.parse
import zipfile

OFPD_BLOCK = 64 << 10
OFPD_HEADER = 72


def wait_for(check, *, seconds=12):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            if result := check():
                return result
        except (OSError, http.client.HTTPException, subprocess.CalledProcessError):
            pass
        time.sleep(0.1)
    raise AssertionError(f"timed out waiting for {check.__name__}")


def unused_port(kind=socket.SOCK_STREAM):
    with socket.socket(type=kind) as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def recv_ws_exact(conn, size):
    buf = bytearray()
    while len(buf) < size:
        chunk = conn.recv(size - len(buf))
        if not chunk:
            raise EOFError("unexpected EOF reading WebSocket frame")
        buf.extend(chunk)
    return bytes(buf)


def read_ws_frame(conn):
    b0, b1 = recv_ws_exact(conn, 2)
    length = b1 & 0x7F
    if length == 126:
        length = struct.unpack("!H", recv_ws_exact(conn, 2))[0]
    elif length == 127:
        length = struct.unpack("!Q", recv_ws_exact(conn, 8))[0]
    mask = recv_ws_exact(conn, 4) if (b1 & 0x80) else None
    payload = recv_ws_exact(conn, length)
    if mask:
        payload = bytes(byte ^ mask[i % 4] for i, byte in enumerate(payload))
    return b0 & 0x0F, payload


def send_ws_text(conn, payload):
    if len(payload) < 126:
        header = struct.pack("!BB", 0x81, len(payload))
    elif len(payload) < 65536:
        header = struct.pack("!BBH", 0x81, 126, len(payload))
    else:
        header = struct.pack("!BBQ", 0x81, 127, len(payload))
    conn.sendall(header + payload)


def assert_valid_reported_ip(raw):
    assert isinstance(raw, str) and raw, f"missing reported IP: {raw!r}"
    if raw == "0.0.0.0":
        return
    addr = ipaddress.ip_address(raw)
    assert addr.is_global and not addr.is_multicast, f"unexpected non-public reported IP: {raw}"


class Controller(http.server.BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def answer(self, body, status=200, headers=()):
        self.send_response(status)
        self.send_header("Content-Length", str(len(body)))
        for name, value in headers:
            self.send_header(name, value)
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def data(self, data, status=200):
        self.answer(json.dumps({"error_msg": "", "data": data}).encode(), status)

    def read_request_body(self):
        if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
            chunks = []
            while True:
                line = self.rfile.readline()
                if not line:
                    return None
                size = int(line.split(b";", 1)[0], 16)
                if size == 0:
                    break
                chunks.append(self.rfile.read(size))
                assert self.rfile.read(2) == b"\r\n"
            assert self.rfile.readline() == b"\r\n"
            return b"".join(chunks)
        expected = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(expected)
        if len(body) < expected:
            return None
        return body

    def handle_body_fixture(self, body):
        path_only = urllib.parse.urlsplit(self.path).path
        if path_only in ("/waf-body-fixture", "/waf-body-fixture/exempt", "/echo-body", "/v1/echo-body"):
            if hasattr(self.server, "waf_fixture_hits"):
                self.server.waf_fixture_hits.append(self.path)
            if hasattr(self.server, "echo_hits"):
                self.server.echo_hits.append(
                    (
                        self.headers.get("Host", ""),
                        self.command,
                        self.path,
                        len(body),
                        hashlib.sha256(body).hexdigest(),
                    )
                )
            if path_only in ("/echo-body", "/v1/echo-body") or self.headers.get("X-Echo-Digest") == "1":
                self.answer(
                    json.dumps(
                        {
                            "method": self.command,
                            "path": self.path,
                            "len": len(body),
                            "sha256": hashlib.sha256(body).hexdigest(),
                        }
                    ).encode(),
                    headers=(("Content-Type", "application/json"),),
                )
            else:
                self.answer(body)
            return True
        return False

    def manifest(self, latest_version):
        if self.server.active is None:
            return {}
        self.server.config_bodies.clear()
        active = self.server.active
        meta = {key: value for key, value in active.items() if key != "payload_json"}
        self.server.config_bodies["sites.v1"] = active["payload_json"]
        resource = {"sha256": active["payload_checksum"], "revision": active["version"]}
        if latest_version != active["version"]:
            resource["metadata"] = meta
        resources = {"sites.v1": resource}

        def add(key, value, revision=None, inline=True):
            body = json.dumps(value, separators=(",", ":"))
            resources[key] = {"sha256": hashlib.sha256(body.encode()).hexdigest()}
            if inline:
                resources[key]["inline_json"] = body
            if revision:
                resources[key]["revision"] = revision
            self.server.config_bodies[key] = body

        add("performance.v1", {"settings": self.server.performance})
        if hasattr(self.server, "ofc_neighbors"):
            add("ofc-neighbors.v1", self.server.ofc_neighbors)
        if getattr(self.server, "ofc_probe", None) is not None:
            add("ofc-probe.v1", self.server.ofc_probe)
        if getattr(self.server, "ofc_topology", None) is not None:
            add("ofc-topology.v1", self.server.ofc_topology)
        if getattr(self.server, "ofc_backbone", None) is not None:
            add("ofc-backbone.v1", self.server.ofc_backbone)
        if hasattr(self.server, "ofc_graph"):
            add("ofc-graph.v1", self.server.ofc_graph, getattr(self.server, "ofc_graph_revision", None))
        for key, attribute in (("tunnel-ingress.v1", "tunnel_ingress"), ("tunnel-routing.v1", "tunnel_routing")):
            if (value := getattr(self.server, attribute, None)) is not None:
                add(key, value)
        if hasattr(self.server, "ofc_fill_owners"):
            add("ofc-fill-owners.v1", self.server.ofc_fill_owners)
        if getattr(self.server, "pages_catalog", False):
            _, metadata = self.server.pages
            add(
                "pages-delivery.v1",
                dict(site_revision=active["version"], projects=[metadata], retiring=self.server.pages_retiring),
                active["version"],
                inline=False,
            )
        for group in self.server.ip_groups:
            add(f"waf.ip-group.v1/{group['id']}", group, group["checksum"], inline=False)
        return resources

    def _do_write_method(self):
        body = self.read_request_body()
        if body is None:
            return
        if self.handle_body_fixture(body):
            return
        self.answer(f"{self.command} {self.headers.get('Host', '')} {self.path}".encode())

    do_PUT = _do_write_method
    do_PATCH = _do_write_method
    do_DELETE = _do_write_method

    def do_POST(self):
        body = self.read_request_body()
        if body is None:
            return
        if self.path.endswith("/ofpd/seed-lease"):
            assert self.headers["X-Agent-Token"] == "node-credential"
            if not hasattr(self.server, "seed_lease"):
                self.data(None, 404)
            else:
                self.data({"granted": self.server.seed_lease(self.headers["If-Match"])})
            return
        if self.handle_body_fixture(body):
            return
        payload = json.loads(body)
        if self.path.startswith("/api/v1/agent/compute/") and hasattr(self.server, "compute_fixture"):
            fixture = self.server.compute_fixture
            assert self.headers["X-Agent-Token"] == fixture["token"]
            if self.path.endswith("/heartbeat"):
                assert payload["edge_ingress_supported"]
                self.data(dict(version=1, resources=fixture["resources"]()))
            elif self.path.endswith("/negotiate"):
                grants = fixture["grants"]
                desired = [grants[entry["relay_id"]] for entry in payload["desired"]]
                self.data(dict(attachments=desired, lease_ttl_seconds=30))
            elif self.path.endswith("/claim"):
                self.data(dict(attempt=1))
            elif self.path.endswith("/readiness"):
                if payload["ready"]:
                    fixture["ready"].set()
                    if "ready_deployments" in fixture:
                        fixture["ready_deployments"].add(int(self.path.split("/")[-2]))
                self.data(None)
            return
        if self.path.startswith("/api/v1/tunnel/"):
            assert self.headers["X-Tunnel-Token"] == "fixture-tunnel-credential"
            if self.path.endswith("/attachments"):
                assert payload["desired"][0]["relay_id"] == self.server.connector_config["candidate_relays"][0]["id"]
                self.server.connector_config["attachments"] = self.server.connector_grants
                self.data(dict(attachments=self.server.connector_grants, lease_ttl_seconds=30))
            elif self.path.endswith("/heartbeat"):
                self.data(dict(heartbeat_interval=5000, config_revision=1))
            return
        if getattr(self.server, "offline", False) and self.path.startswith("/api/v1/agent/"):
            self.data(None, 503)
            return
        if self.path.endswith(("/register", "/heartbeat")):
            assert payload["schema_version"] == 3
            assert not {"node_id", "ext_version", "edge_health", "access_logs", "buffered", "compute_rolling_supported"} & payload.keys()
            assert payload["version"] == self.server.binary_version
            assert self.headers["User-Agent"] == f"openflare-edge/{self.server.binary_version}"
        if self.path.endswith("/register"):
            assert payload["access_log_batches"] == []
            assert payload["engine"] == "pingora"
            assert payload["contract_version"] == 4
            assert payload["config_sync_version"] == 1
            assert_valid_reported_ip(payload.get("ip"))
            if self.headers["X-Agent-Token"] == "discovery-credential":
                assert payload["registration_key"]
            else:
                if getattr(self.server, "quarantined", False):
                    self.answer(
                        json.dumps({"error_msg": "quarantined", "data": None}).encode(),
                        403,
                        headers=(("X-OpenFlare-Quarantined", "true"),),
                    )
                    return
                assert self.headers["X-Agent-Token"] == "node-credential"
                assert "registration_key" not in payload
                self.server.registered_with_node_token = True
            self.data({"schema_version": 3, "node_id": getattr(self.server, "node_id", "fixture"), "agent_token": "node-credential"})
        elif self.headers["X-Agent-Token"] != "node-credential":
            self.answer(
                json.dumps({"error_msg": "invalid agent token", "data": None}).encode(),
                401,
                headers=(("X-OpenFlare-Auth-Error", "invalid_token"),),
            )
        elif getattr(self.server, "quarantined", False):
            self.answer(
                json.dumps({"error_msg": "quarantined", "data": None}).encode(),
                403,
                headers=(("X-OpenFlare-Quarantined", "true"),),
            )
        elif self.path.endswith("/heartbeat"):
            if self.server.wait_for_control_ws:
                wait_for(lambda: self.server.config_ws)
            assert_valid_reported_ip(payload.get("ip"))
            assert payload["edge_connections"] >= 0
            batches = payload["access_log_batches"]
            for batch in batches:
                assert set(batch) == {"batch_id", "issued_at", "logs"}
                assert re.fullmatch(r"[0-9a-f]{32}", batch["batch_id"])
                assert batch["issued_at"] > 0 and 0 < len(batch["logs"]) <= 256
                assert all("id" not in row for row in batch["logs"])
            # Keep the smoke suites' flat inspection view separate from the wire format.
            logs = [row for batch in batches for row in batch["logs"]]
            self.server.heartbeats.append({**payload, "access_logs": logs})
            self.data(
                {
                    "schema_version": 3,
                    "config": {
                        "version": 1,
                        "pages_delivery_supported": getattr(self.server, "pages_catalog", False),
                        "resources": self.manifest(payload.get("latest_config_version")),
                    },
                    "agent_settings": {"heartbeat_interval": self.server.heartbeat_interval},
                    "access_log_receipts": [batch["batch_id"] for batch in batches],
                    **getattr(self.server, "compute_routes", {}),
                }
            )
        elif self.path.endswith("/tls/keys"):
            keys = {}
            for item in payload.get("certificates", []):
                cert_id = str(item["certificate_id"])
                stored = self.server.cert_keys.get(cert_id)
                if stored is None:
                    self.data(None, 403)
                    return
                expected_sha, key_pem = stored
                if expected_sha != item.get("cert_sha256", "").lower():
                    self.data(None, 409)
                    return
                keys[cert_id] = key_pem
            seq = self.server.active["release_sequence"] if self.server.active else 0
            self.answer(
                json.dumps({"error_msg": "", "data": {"release_sequence": seq, "keys": keys}}).encode(),
                200,
                headers=(
                    ("Cache-Control", "private, no-store, no-cache, must-revalidate"),
                    ("Pragma", "no-cache"),
                ),
            )
        elif self.path.endswith("/apply-logs"):
            self.server.applies.append(payload)
            self.data({"id": len(self.server.applies)})

    def do_GET(self):
        if self.path.startswith("/api/v1/agent/compute/projects/") and hasattr(self.server, "compute_fixture"):
            fixture = self.server.compute_fixture
            assert self.headers["X-Agent-Token"] == fixture["token"]
            deployment = int(self.path.split("/")[-2])
            if deployment == 2:
                self.answer(fixture["package"])
            else:
                package = fixture.get("packages", {}).get(deployment)
                if package is None:
                    fixture["failed_package"].set()
                    self.data(None, 503)
                else:
                    self.answer(package)
            return
        if self.path.startswith("/api/v1/tunnel/config?"):
            assert self.headers["X-Tunnel-Token"] == "fixture-tunnel-credential"
            assert "edge_ingress=true" in self.path
            self.data(self.server.connector_config)
            return
        if getattr(self.server, "offline", False) and self.path.startswith("/api/v1/agent/"):
            self.data(None, 503)
            return
        if getattr(self.server, "quarantined", False) and self.path.startswith("/api/v1/agent/"):
            self.answer(
                json.dumps({"error_msg": "quarantined", "data": None}).encode(),
                403,
                headers=(("X-OpenFlare-Quarantined", "true"),),
            )
            return
        if self.path.startswith("/api/v1/agent/config/pull?"):
            assert self.headers["X-Agent-Token"] == "node-credential"
            query = urllib.parse.parse_qs(urllib.parse.urlparse(self.path).query)
            key = query["key"][0]
            self.server.pulls.append(key)
            if key == "sites.v1" and self.server.site_pull_conflict:
                self.server.site_pull_conflict = False
                self.data(None, 409)
                return
            self.answer(
                self.server.config_bodies[key].encode(),
                headers=(("Content-Type", "application/json"),),
            )
        elif self.path == "/api/v1/agent/pages/projects/10/latest/hash":
            _, metadata = self.server.pages
            self.data(metadata)
            self.server.pages_metadata_reads.append(metadata["deployment_id"])
        elif self.path == "/api/v1/agent/pages/projects/10/latest/package":
            package, metadata = self.server.pages
            self.server.legacy_pages_downloads.append(metadata["deployment_id"])
            if self.headers.get("If-Match") != '"' + metadata["hash"] + '"':
                self.data(None, 412)
                return
            if not self.server.pages_download_gate.wait(timeout=45):
                self.data(None, 503)
                return
            self.answer(package)
        elif self.path.startswith("/fixture-storage/"):
            assert self.headers.get("X-Agent-Token") is None
            assert self.headers.get("If-Match") is None
            deployment = int(self.path.rsplit("/", 1)[1])
            if getattr(self.server, "broken_direct_origin", False):
                self.answer(b"not a partial response")
                return
            self.answer_ofpd(deployment, direct=True)
        elif self.path.endswith("/ofpd?origin=1"):
            assert self.headers["X-Agent-Token"] == "node-credential"
            deployment = int(self.path.split("/")[-2])
            package = self.server.ofpd.get(deployment)
            if package is None:
                self.data(None, 404)
                return
            assert self.headers["If-Match"] == '"' + hashlib.sha256(package).hexdigest() + '"'
            self.server.pages_origin_grants.append(deployment)
            self.data(
                {
                    "url": f"http://127.0.0.1:{self.server.server_port}/fixture-storage/{deployment}",
                    "expires_at": int(time.time()) + 60,
                }
            )
        elif self.path.startswith("/api/v1/agent/pages/projects/10/deployments/") and self.path.endswith("/ofpd"):
            self.answer_ofpd(int(self.path.split("/")[-2]))
        elif self.path == "/api/v1/agent/ws":
            self.protocol_version = "HTTP/1.1"
            key = (self.headers["Sec-WebSocket-Key"] + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()
            self.send_response(101)
            self.send_header("Upgrade", "websocket")
            self.send_header("Connection", "Upgrade")
            self.send_header("Sec-WebSocket-Accept", base64.b64encode(hashlib.sha1(key).digest()).decode())
            self.end_headers()
            self.server.config_ws = self.connection
            self.connection.settimeout(20)
            try:
                while True:
                    opcode, payload = read_ws_frame(self.connection)
                    if opcode == 8:
                        break
                    if opcode == 1:
                        message = json.loads(payload)
                        if message.get("type") == "net_probe_result":
                            self.server.probe_results.append(message["payload"])
            except (EOFError, OSError):
                pass
            finally:
                if self.server.config_ws is self.connection:
                    self.server.config_ws = None
        elif self.path == "/api/geoip":
            self.data({"ip": self.client_address[0]})
        elif self.path == "/origin-error":
            self.answer(b"original", 503)
        elif self.path == "/empty-origin-error":
            self.answer(b"", 503)
        elif self.path.startswith("/assets/"):
            self.server.origins[self.path] = self.server.origins.get(self.path, 0) + 1
            cookie = self.headers.get("Cookie")
            headers = [("Content-Type", "text/javascript; charset=utf-8")]
            if self.path == "/assets/public.js":
                headers.append(("Cache-Control", "public, max-age=3600"))
            elif self.path == "/assets/smaxage.js":
                headers.append(("Cache-Control", "s-maxage=3600"))
            elif self.path == "/assets/bare.js":
                pass
            elif self.path == "/assets/bare-max-age.js":
                headers.append(("Cache-Control", "max-age=3600"))
            elif self.path == "/assets/shared.js":
                headers.append(("Cache-Control", "public, max-age=3600"))
            elif self.path == "/assets/protected.js":
                headers.extend((("Vary", "Accept-Encoding, ReFeReR"), ("Cache-Control", "public, max-age=3600")))
                if (self.headers.get("Referer") != "https://static.edge.test/page?allow=1"
                        or self.headers.get("Origin") or not self.headers.get("X-Real-IP")
                        or not self.headers.get("X-Forwarded-For")):
                    self.answer(b"forbidden", 403)
                    return
            elif self.path == "/assets/ip.js":
                headers.extend((("Vary", "Accept-Encoding, X-Real-IP"), ("Cache-Control", "public, max-age=3600")))
            elif self.path == "/assets/session.js":
                headers.extend((("Vary", "Accept-Encoding, cOoKiE"), ("Cache-Control", "public, max-age=60")))
            elif self.path == "/assets/change.js":
                if self.server.origins[self.path] == 1:
                    headers.extend((("ETag", '"shared"'), ("Cache-Control", "public, max-age=60")))
                elif self.headers.get("If-None-Match"):
                    self.answer(b"", 403)
                    return
                else:
                    headers.append(("Cache-Control", "private"))
            elif self.path == "/assets/store.js":
                headers.append(("Cache-Control", "no-store"))
            elif self.path == "/assets/private.js":
                headers.append(("Cache-Control", "private"))
            elif self.path == "/assets/login.js" and not cookie:
                self.answer(b"sign in", 403)
                return
            elif self.path == "/assets/profile.js":
                headers = [("Content-Type", "application/json"), ("Cache-Control", "public, max-age=60")]
            elif self.path == "/assets/set.js":
                headers.extend((("Set-Cookie", "new=1"), ("Cache-Control", "public, max-age=60")))
            self.answer((cookie or "anonymous").encode(), headers=headers)
        elif self.path == "/disk-too-large":
            self.server.origins[self.path] = self.server.origins.get(self.path, 0) + 1
            self.answer(b"x" * (1024 * 1024 + 1), headers=(("Cache-Control", "public, max-age=60"),))
        elif self.path == "/disk-stream":
            self.server.origins[self.path] = self.server.origins.get(self.path, 0) + 1
            language = self.headers.get("Accept-Language", "en")
            self.answer(
                (language.encode() + b"\n") * (OFPD_BLOCK + 17),
                headers=(("Vary", "Accept-Language"), ("Cache-Control", "public, max-age=60")),
            )
        elif self.path == "/slow-origin":
            time.sleep(1.3)
            try:
                self.answer(b"slow origin")
            except OSError:
                pass
        else:
            self.server.origins[self.path] = self.server.origins.get(self.path, 0) + 1
            headers = [("Content-Type", "text/plain")]
            if self.path in ("/cache-test", "/disk-restart"):
                headers.append(("Cache-Control", "public, max-age=60"))
            self.answer(f"{self.headers['Host']} {self.path}".encode(), headers=headers)

    def answer_ofpd(self, deployment_id, direct=False):
        if not direct:
            assert self.headers["X-Agent-Token"] == "node-credential"
        assert self.headers["Accept-Encoding"] == "identity"
        package = self.server.ofpd.get(deployment_id)
        if package is None:
            self.data(None, 404)
            return
        digest = getattr(self.server, "benchmark_digest", None) or hashlib.sha256(package).hexdigest()
        etag = '"' + digest + '"'
        if not direct and self.headers.get("If-Match") != etag:
            self.data(None, 412)
            return
        first, last = map(int, self.headers["Range"].removeprefix("bytes=").split("-"))
        assert 0 <= first <= last < len(package)
        self.server.ofpd_reads.append((deployment_id, first, last))
        if direct:
            self.server.direct_ofpd_reads.append((deployment_id, first, last))
        if (observer := getattr(self.server, "observe_ofpd_read", None)) is not None:
            observer(first, last)
        if first < getattr(self.server, "benchmark_body_end", 0):
            time.sleep(self.server.benchmark_origin_delay)
        if first < getattr(self.server, "ofpd_block_data_before", 0):
            self.data(None, 503)
            return
        body = package[first:last + 1]
        headers = (
            ("Content-Range", f"bytes {first}-{last}/{len(package)}"),
            ("ETag", '"storage-etag"' if direct else etag),
        )
        if self.server.ofpd_corrupt_at == first:
            body = bytes([body[0] ^ 1]) + body[1:]
        gate = self.server.ofpd_gate
        if gate is None or first != gate[0]:
            self.answer(body, 206, headers)
            return
        self.send_response(206)
        self.send_header("Content-Length", str(len(body)))
        for name, value in headers:
            self.send_header(name, value)
        self.end_headers()
        self.wfile.write(body[:OFPD_BLOCK])
        self.wfile.flush()
        if gate[1].wait(timeout=6):
            self.wfile.write(body[OFPD_BLOCK:])


def route(origin, rid, host, **options):
    value = dict(
        id=rid,
        site_name=host,
        domains=[host],
        enabled=True,
        origin_url=origin,
        upstreams=[origin],
        domain_cert_ids=[1],
        enable_https=True,
        enable_http2=True,
        redirect_http=True,
    )
    value.update(options)
    return value


class TLSOrigin(Controller):
    protocol_version = "HTTP/1.1"

    def do_GET(self):
        self.answer(f"{self.connection.origin_sni} {self.headers['Host']}".encode())


class SmokeHTTPServer(http.server.ThreadingHTTPServer):
    request_queue_size = 128
    daemon_threads = True
    allow_reuse_address = True


class TLSOriginServer(SmokeHTTPServer):
    def __init__(self):
        self.address_family, _, _, _, address = socket.getaddrinfo(
            "localhost", 0, type=socket.SOCK_STREAM
        )[0]
        super().__init__(address, TLSOrigin)


def start_ws_origin(cert_path=None, key_path=None):
    """Serve WebSocket, optionally over TLS advertising h2 and http/1.1 ALPN."""
    listener = socket.socket()
    listener.bind(("127.0.0.1", 0))
    listener.listen(16)
    ctx = None
    if cert_path is not None:
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain(cert_path, key_path)
        ctx.set_alpn_protocols(["h2", "http/1.1"])
    state = {"alpn": [], "stop": False}

    def handle(raw_conn):
        conn = None
        try:
            conn = ctx.wrap_socket(raw_conn, server_side=True) if ctx else raw_conn
            negotiated = conn.selected_alpn_protocol() if ctx else None
            state["alpn"].append(negotiated)
            if negotiated == "h2":
                conn.close()
                return
            head = b""
            while b"\r\n\r\n" not in head:
                chunk = conn.recv(4096)
                if not chunk:
                    return
                head += chunk
            lines = head.split(b"\r\n\r\n", 1)[0].decode("latin1").split("\r\n")
            headers = {
                k.strip().lower(): v.strip()
                for line in lines[1:]
                if ":" in line
                for k, v in [line.split(":", 1)]
            }
            ws_key = headers.get("sec-websocket-key")
            if headers.get("upgrade", "").lower() != "websocket" or not ws_key:
                conn.sendall(b"HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
                return
            accept = base64.b64encode(
                hashlib.sha1(
                    (ws_key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode()
                ).digest()
            ).decode()
            conn.sendall(
                (
                    "HTTP/1.1 101 Switching Protocols\r\n"
                    "Upgrade: websocket\r\n"
                    "Connection: Upgrade\r\n"
                    f"Sec-WebSocket-Accept: {accept}\r\n\r\n"
                ).encode()
            )
            conn.settimeout(15)
            while True:
                opcode, payload = read_ws_frame(conn)
                if opcode == 8:
                    conn.sendall(struct.pack("!BB", 0x88, 0))
                    break
                if payload == b"slow":
                    time.sleep(1.3)
                    send_ws_text(conn, b"slow-ok")
                else:
                    send_ws_text(conn, b"echo:" + payload)
        except (EOFError, OSError):
            pass
        finally:
            try:
                (conn or raw_conn).close()
            except OSError:
                pass

    def serve():
        while not state["stop"]:
            try:
                conn, _ = listener.accept()
                threading.Thread(target=handle, args=(conn,), daemon=True).start()
            except OSError:
                break

    threading.Thread(target=serve, daemon=True).start()
    return listener, state


@contextmanager
def websocket(tls_port, host):
    client_ctx = ssl.create_default_context()
    client_ctx.check_hostname = False
    client_ctx.verify_mode = ssl.CERT_NONE
    key = base64.b64encode(os.urandom(16)).decode()
    with socket.create_connection(("127.0.0.1", tls_port), timeout=5) as raw:
        with client_ctx.wrap_socket(raw, server_hostname=host) as conn:
            conn.sendall(
                (
                    f"GET /ws HTTP/1.1\r\nHost: {host}\r\n"
                    "Upgrade: websocket\r\nConnection: Upgrade\r\n"
                    f"Sec-WebSocket-Key: {key}\r\n"
                    "Sec-WebSocket-Version: 13\r\n\r\n"
                ).encode()
            )
            response = b""
            while b"\r\n\r\n" not in response:
                chunk = conn.recv(4096)
                assert chunk, response
                response += chunk
            status_line = response.split(b"\r\n", 1)[0]
            assert b"101 Switching Protocols" in status_line, response
            yield conn


def assert_ws_echo(tls_port, host, *, large_payload=None):
    def recv_exact(conn, size):
        buf = bytearray()
        while len(buf) < size:
            chunk = conn.recv(size - len(buf))
            if not chunk:
                raise EOFError("unexpected EOF reading WebSocket response frame")
            buf.extend(chunk)
        return bytes(buf)

    def send_masked(conn, payload):
        mask = b"\x12\x34\x56\x78"
        masked = bytes(byte ^ mask[i % 4] for i, byte in enumerate(payload))
        if len(payload) < 126:
            header = struct.pack("!BB", 0x81, 0x80 | len(payload))
        elif len(payload) < 65536:
            header = struct.pack("!BBH", 0x81, 0x80 | 126, len(payload))
        else:
            header = struct.pack("!BBQ", 0x81, 0x80 | 127, len(payload))
        conn.sendall(header + mask + masked)

    def read_unmasked(conn):
        b0, b1 = recv_exact(conn, 2)
        assert (b1 & 0x80) == 0, b1
        length = b1 & 0x7F
        if length == 126:
            length = struct.unpack("!H", recv_exact(conn, 2))[0]
        elif length == 127:
            length = struct.unpack("!Q", recv_exact(conn, 8))[0]
        return b0 & 0x0F, recv_exact(conn, length)

    with websocket(tls_port, host) as conn:
        send_masked(conn, b"ping")
        assert read_unmasked(conn) == (1, b"echo:ping")
        if large_payload is not None:
            send_masked(conn, large_payload)
            assert read_unmasked(conn) == (1, b"echo:" + large_payload)
        else:
            send_masked(conn, b"slow")
            assert read_unmasked(conn) == (1, b"slow-ok")
        conn.sendall(struct.pack("!BB", 0x88, 0x80) + b"\x12\x34\x56\x78")


def attack_flow(group_id, level):
    return {
        "id": group_id,
        "name": f"fixture-{level}",
        "enabled": True,
        "is_global": False,
        "graph": {
            "entry": "inspect",
            "nodes": {
                "inspect": {
                    "type": "attack_protection",
                    "config": {
                        "id": group_id + 10,
                        "name": level,
                        "levels": {
                            "template_injection": "off" if level == "strict" else "strict",
                            "sql_injection": level,
                            "malformed_http": level,
                        },
                        "rule_overrides": {"934180": "enabled" if level == "strict" else "observe"},
                    },
                    "next": {"true": "allow", "false": "block"},
                },
                "block": {"type": "block", "config": {"status_code": 403}},
                "allow": {"type": "allow"},
            },
        },
    }


def release(
    seq,
    origin,
    tls_origin,
    certificate,
    key,
    *,
    empty=False,
    ws_origin=None,
    extra_routes=(),
    extra_groups=(),
    extra_bindings=(),
    extra_whitelist=(),
    extra_ip_groups=(),
    trusted_proxy_cidrs=(),
):
    routes = [
        route(origin, 1, "edge.test", origin_host="origin.test"),
        route(origin, 2, "h1.edge.test", enable_http2=False),
        route(
            origin,
            3,
            "login.edge.test",
            basic_auth_username="alice",
            basic_auth_password="fixture-password",
            site_auth_ttl_hours=1,
            site_auth_key="a" * 64,
        ),
        route(
            origin,
            4,
            "pow.edge.test",
            pow_enabled=True,
            pow_config={
                "difficulty": 1,
                "algorithm": "fast",
                "session_ttl": 600,
                "challenge_ttl": 300,
                "whitelist": {},
                "blacklist": {},
            },
        ),
        route(
            origin,
            5,
            "pages.edge.test",
            upstream_type="pages",
            basic_auth_enabled=True,
            basic_auth_username="alice",
            basic_auth_password="fixture-password",
            pages_deployment={
                "project_id": 10,
                "entry_file": "index.html",
                "api_proxy_enabled": True,
                "api_proxy_path": "/api",
                "api_proxy_pass": origin,
                "api_proxy_rewrite": "/v1",
            },
        ),
        route(origin, 6, "cache.edge.test", cache_enabled=True, cache_policy="all"),
        route(origin, 14, "static.edge.test", cache_enabled=True, cache_policy="static"),
        route(origin, 7, "waf.edge.test"),
        route(origin, 8, "strict.edge.test"),
        route(origin, 9, "observe.edge.test"),
        route(tls_origin, 10, "*.buckets.edge.test"),
        route(tls_origin, 11, "fixed.edge.test", origin_host="fixed-origin.edge.test"),
        route(f"https://localhost:{urllib.parse.urlsplit(tls_origin).port}", 12, "named.edge.test"),
    ]
    if ws_origin is not None:
        routes.append(route(ws_origin, 13, "ws.edge.test"))
    routes.extend(extra_routes)
    shared = {
        "routes": routes,
        "edge_config": {
            "origin_error_page_enabled": True,
            "origin_error_page_status_codes": ["503"],
            "trusted_proxy_cidrs": list(trusted_proxy_cidrs),
            "pow_page": {
                "template": "shield",
                "widget": "turnstile",
                "html": "<!DOCTYPE html><html><body><h1>custom pow {{host}}</h1>{{widget}}</body></html>",
            },
            "site_auth_html": "<form>fixture sign-in {{login_error}}</form>",
        },
        "waf": {
            "request_whitelist": [
                {"domain": "strict.edge.test", "path_match": "exact", "path": "/waf-body-fixture/exempt"},
                {"domain": "*.edge.test", "path_match": "prefix", "path": "/public/"},
                {"domain": "*.edge.test", "path_match": "regex", "path": r"(?-m:\A/exempt/([0-9]+)$)"},
                *extra_whitelist,
            ],
            "rule_groups": [
                {
                    "id": 1,
                    "enabled": True,
                    "is_global": False,
                    "graph": {
                        "entry": "ip",
                        "nodes": {
                            "ip": {
                                "type": "ip_match",
                                "config": {"ip_group_ids": [33]},
                                "next": {"true": "block", "false": "allow"},
                            },
                            "block": {
                                "type": "block",
                                "config": {"status_code": 403, "response_body": "<h1>waf blocked</h1>"},
                            },
                            "allow": {"type": "allow"},
                        },
                    },
                },
                attack_flow(2, "strict"),
                attack_flow(3, "observe"),
                *extra_groups,
            ],
            "ip_groups": [{"id": 33, "enabled": True, "ip_list": ["127.0.0.1"]}, *extra_ip_groups],
            "bindings": [
                {"route_id": 3, "rule_group_ids": [2]},
                {"route_id": 7, "rule_group_ids": [1]},
                {"route_id": 8, "rule_group_ids": [2]},
                {"route_id": 9, "rule_group_ids": [3]},
                *extra_bindings,
            ],
        },
    }
    if empty:
        shared["routes"] = []
        shared["waf"]["bindings"] = []
    cert_sha256 = hashlib.sha256((certificate.strip() + "\n").encode()).hexdigest()
    payload = json.dumps(
        {
            "schema_version": 1,
            "contract_version": 4,
            "required_capabilities": [
                "tls-sni-h2-v1",
                "policy-runtime-v1",
                "shared-snapshot-v1",
                "tls-memory-keys-v1",
                "waf-request-whitelist-v1",
            ],
            "snapshot": shared,
            "assets": {
                "certificates": {"1": {"cert_pem": certificate, "cert_sha256": cert_sha256}},
                "origin_error_html": "<h1>{{host}} {{status}}</h1>",
                "static_cache_extensions": ["css", "js"],
            },
        }
    )
    return {
        "engine": "pingora",
        "version": f"pingora-fixture-{seq}",
        "checksum": "fixture-checksum",
        "release_sequence": seq,
        "payload_json": payload,
        "payload_checksum": hashlib.sha256(payload.encode()).hexdigest(),
    }


def make_pages(deployment, contents):
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w") as archive:
        archive.writestr("index.html", contents)
    package = buffer.getvalue()
    metadata = {
        "project_id": 10,
        "deployment_id": deployment,
        "hash": hashlib.sha256(package).hexdigest(),
        "package_size": len(package),
        "file_count": 1,
        "total_size": len(contents),
    }
    return package, metadata


def make_ofpd(files):
    """A raw-frame fixture of the wire format served by the Go controller."""
    directories = {name.rsplit("/", 1)[0] for name in files if "/" in name}
    data = bytearray()
    path_page = bytearray()
    offsets = {}
    for name in sorted(files.keys() | directories):
        path = name.encode()
        if name in directories:
            path_page.extend(struct.pack("<HBBQQ32s", len(path), 1, 0, 0, 0, bytes(32)) + path)
            continue
        content = files[name]
        pending = len(data) % OFPD_BLOCK
        if pending and len(content) > OFPD_BLOCK - pending:
            data.extend(bytes(OFPD_BLOCK - pending))
        offsets[name] = len(data)
        path_page.extend(
            struct.pack(
                "<HBBQQ32s",
                len(path),
                0,
                0,
                len(data),
                len(content),
                hashlib.sha256(content).digest(),
            )
            + path
        )
        data.extend(content)
    block_table = bytearray()
    for offset in range(0, len(data), OFPD_BLOCK):
        block = data[offset:offset + OFPD_BLOCK]
        block_table.extend(
            struct.pack(
                "<QI32sI8s",
                OFPD_HEADER + offset,
                len(block),
                hashlib.sha256(block).digest(),
                len(block),
                bytes(8),
            )
        )
    path_offset = OFPD_HEADER + len(data)
    block_offset = path_offset + len(path_page)
    root_offset = block_offset + len(block_table)

    def span(offset, content):
        return struct.pack("<QI32s", offset, len(content), hashlib.sha256(content).digest())

    first = min(files.keys() | directories).encode()
    root = (
        struct.pack("<QIII", len(data), len(block_table) // 56, 1, 1)
        + span(path_offset, path_page)
        + struct.pack("<H", len(first))
        + first
        + span(block_offset, block_table)
    )
    root_sha = hashlib.sha256(root).digest()
    size = root_offset + len(root)
    header = struct.pack(
        "<4sHHIIQQII32s",
        b"OFPD",
        1,
        OFPD_HEADER,
        OFPD_BLOCK,
        0,
        size,
        root_offset,
        len(root),
        0,
        root_sha,
    )
    package = header + data + path_page + block_table + root
    metadata = {
        "version": 1,
        "sha256": hashlib.sha256(package).hexdigest(),
        "size": size,
        "root_offset": root_offset,
        "root_length": len(root),
        "root_sha256": root_sha.hex(),
    }
    return bytes(package), metadata, offsets


def browser_proof(boot):
    nonce = 0
    while True:
        digest = hashlib.sha256(f"{boot['randomData']}{nonce}".encode()).hexdigest()
        if digest.startswith("0" * boot["difficulty"]):
            return urllib.parse.urlencode({"id": boot["id"], "response": digest, "nonce": nonce})
        nonce += 1


def binary_version(binary):
    version_output = subprocess.check_output([binary, "--version"], text=True).strip()
    name, _, version = version_output.partition(" ")
    assert name == "openflare-edge" and version, version_output
    return version


def start_controller(version):
    server = SmokeHTTPServer(("127.0.0.1", 0), Controller)
    server.binary_version = version
    server.heartbeats = []
    server.applies = []
    server.registered_with_node_token = False
    server.ip_groups = []
    server.config_bodies = {}
    server.pulls = []
    server.site_pull_conflict = False
    server.config_ws = None
    server.wait_for_control_ws = False
    server.probe_results = []
    server.origins = {}
    server.waf_fixture_hits = []
    server.echo_hits = []
    server.performance = None
    server.heartbeat_interval = 250
    server.offline = False
    server.quarantined = False
    server.cert_keys = {}
    server.ofpd = {}
    server.ofpd_reads = []
    server.pages_metadata_reads = []
    server.pages_retiring = []
    server.pages_origin_grants = []
    server.direct_ofpd_reads = []
    server.ofpd_gate = None
    server.ofpd_corrupt_at = None
    server.legacy_pages_downloads = []
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return server


def _find_curl():
    import shutil

    return os.environ.get("CURL", shutil.which("curl"))


def curl_request(
    tls_port,
    host,
    path="/",
    *,
    method=None,
    use_http2=False,
    headers=(),
    data=None,
    head=False,
    path_as_is=False,
    binary=False,
    allow_stream_abort=False,
    stream_upload=False,
    timeout=6,
):
    curl = _find_curl()
    args = [
        curl,
        "-kSs",
        "--max-time",
        str(timeout),
        "--noproxy",
        "*",
        "--resolve",
        f"{host}:{tls_port}:127.0.0.1",
        "--http2" if use_http2 else "--http1.1",
        "-w",
        "\n%{http_code}\n%{http_version}",
    ]
    if method is not None:
        args.extend(["-X", method])
    args.extend(["--head"] if head else ["-D", "-"])
    if path_as_is:
        args.append("--path-as-is")
    for header in headers:
        args.extend(["-H", header])
    if data is not None:
        if stream_upload:
            args.extend(["-H", "Expect:", "-T", "-"])
        else:
            args.extend(["--data-binary", "@-"])
    raw_input = bytes(data) if isinstance(data, (bytes, bytearray)) else (data.encode("utf-8") if data is not None else None)
    result = subprocess.run(
        args + [f"https://{host}:{tls_port}{path}"],
        input=raw_input,
        check=not allow_stream_abort,
        capture_output=True,
        text=False,
    )
    return _parse_curl_output(result.stdout, binary, allow_stream_abort, result.returncode, result.stderr)


def _parse_curl_output(raw_out: bytes, binary: bool, allow_stream_abort: bool, returncode: int, stderr: bytes):
    normalized = raw_out.replace(b"\r\n", b"\n")
    lines = normalized.rsplit(b"\n", 2)
    if returncode != 0 and allow_stream_abort:
        if len(lines) == 3 and lines[1].isdigit() and int(lines[1]) > 0:
            head_body, status_b, version_b = lines
            head_b, _, body_b = head_body.partition(b"\n\n")
        else:
            match = re.search(rb"^HTTP/(?:1\.[01]|2(?:\.0)?)\s+(\d{3})", normalized, re.MULTILINE)
            assert match, (
                f"curl aborted without HTTP response status: stdout={normalized[:256]!r} stderr={stderr[:256]!r}"
            )
            head_b, _, body_b = normalized.partition(b"\n\n")
            status_b = match.group(1)
            version_b = b"2" if b"HTTP/2" in head_b else b"1.1"
    else:
        head_body, status_b, version_b = lines
        head_b, body_b = head_body.split(b"\n\n", 1) if b"\n\n" in head_body else (head_body, b"")
    return (
        int(status_b),
        version_b.decode("ascii", "replace"),
        head_b.decode("utf-8", "replace"),
        body_b if binary else body_b.decode("utf-8", "replace"),
    )


class H1Conn:
    """Persistent HTTP/1.1 TLS socket keeping unread buffered bytes across Keep-Alive calls."""

    def __init__(self, tls_port, host, timeout=6):
        ctx = ssl._create_unverified_context()
        ctx.set_alpn_protocols(["http/1.1"])
        raw = socket.create_connection(("127.0.0.1", tls_port), timeout=timeout)
        self.sock = ctx.wrap_socket(raw, server_hostname=host)
        self.sock.settimeout(timeout)
        self.buf = bytearray()

    def _read_until(self, marker: bytes) -> bytes:
        while True:
            idx = self.buf.find(marker)
            if idx != -1:
                end = idx + len(marker)
                out = bytes(self.buf[:end])
                del self.buf[:end]
                return out
            chunk = self.sock.recv(16384)
            if not chunk:
                raise EOFError("unexpected EOF reading HTTP/1.1 response")
            self.buf.extend(chunk)

    def _read_exact(self, size: int) -> bytes:
        while len(self.buf) < size:
            chunk = self.sock.recv(max(16384, size - len(self.buf)))
            if not chunk:
                raise EOFError("unexpected EOF reading HTTP/1.1 body")
            self.buf.extend(chunk)
        out = bytes(self.buf[:size])
        del self.buf[:size]
        return out

    def _read_to_eof(self) -> bytes:
        while True:
            try:
                chunk = self.sock.recv(16384)
            except (ssl.SSLEOFError, OSError):
                break
            if not chunk:
                break
            self.buf.extend(chunk)
        out = bytes(self.buf)
        self.buf.clear()
        return out

    def read_response(self, method: str):
        while True:
            raw_head = self._read_until(b"\r\n\r\n")
            head_text = raw_head[:-4].decode("latin1")
            lines = head_text.split("\r\n")
            status = int(lines[0].split(" ", 2)[1])
            if 100 <= status < 200:
                continue
            break
        headers = {}
        for line in lines[1:]:
            if ":" in line:
                name, val = line.split(":", 1)
                headers.setdefault(name.strip().lower(), []).append(val.strip())
        if method == "HEAD" or status in (204, 304):
            body = b""
        elif any("chunked" in v.lower() for v in headers.get("transfer-encoding", [])):
            parts = []
            while True:
                line = self._read_until(b"\r\n")[:-2]
                size = int(line.split(b";", 1)[0], 16)
                if size == 0:
                    while self._read_until(b"\r\n") != b"\r\n":
                        pass
                    break
                parts.append(self._read_exact(size))
                assert self._read_exact(2) == b"\r\n"
            body = b"".join(parts)
        elif "content-length" in headers:
            body = self._read_exact(int(headers["content-length"][0]))
        else:
            body = self._read_to_eof()
        conn_close = any("close" in v.lower() for v in headers.get("connection", []))
        return status, head_text, body, conn_close

    def close(self):
        try:
            self.sock.close()
        except OSError:
            pass


def raw_h1_request(
    tls_port,
    host,
    method="POST",
    path="/",
    *,
    headers=(),
    body=None,
    chunks=None,
    chunked=False,
    chunk_delay=0.0,
    keep_alive=False,
    conn=None,
    timeout=6,
):
    owned = conn is None
    if owned:
        conn = H1Conn(tls_port, host, timeout=timeout)
    normalized_headers = []
    seen = set()
    for item in headers:
        if isinstance(item, tuple):
            name, val = item
        else:
            name, val = item.split(":", 1)
        normalized_headers.append((name.strip(), val.strip()))
        seen.add(name.strip().lower())
    if "host" not in seen:
        normalized_headers.insert(0, ("Host", host))
    if "connection" not in seen:
        normalized_headers.append(("Connection", "keep-alive" if keep_alive else "close"))
    if chunked and "transfer-encoding" not in seen:
        normalized_headers.append(("Transfer-Encoding", "chunked"))
    elif not chunked and body is not None and "content-length" not in seen:
        normalized_headers.append(("Content-Length", str(len(body))))

    req_head = f"{method} {path} HTTP/1.1\r\n" + "".join(
        f"{k}: {v}\r\n" for k, v in normalized_headers
    ) + "\r\n"
    try:
        conn.sock.sendall(req_head.encode("latin1"))
        if chunked:
            seq = chunks if chunks is not None else ([body] if body else [])
            for piece in seq:
                if not piece:
                    continue
                frame = f"{len(piece):x}\r\n".encode("ascii") + piece + b"\r\n"
                conn.sock.sendall(frame)
                if chunk_delay:
                    time.sleep(chunk_delay)
            conn.sock.sendall(b"0\r\n\r\n")
        elif chunks is not None:
            for piece in chunks:
                if piece:
                    conn.sock.sendall(piece)
                    if chunk_delay:
                        time.sleep(chunk_delay)
        elif body:
            conn.sock.sendall(body)
    except (BrokenPipeError, ConnectionResetError, ssl.SSLError, OSError):
        pass

    try:
        status, head_text, resp_body, conn_close = conn.read_response(method)
        if not keep_alive or conn_close:
            if owned:
                conn.close()
            return status, head_text, resp_body, None
        return status, head_text, resp_body, conn
    except Exception:
        conn.close()
        raise


class SmokeEdge:
    """Manages an isolated openflare-edge process + local controller + origin fixture."""

    def __init__(self, binary, *, release_kwargs=None):
        self.binary = str(Path(binary).resolve())
        self.version = binary_version(self.binary)
        self.release_kwargs = release_kwargs or {}
        self.server = None
        self.origin_server = None
        self.tls_origin_server = None
        self.ws_origin_socket = None
        self.ws_origin_state = None
        self.edge = None
        self.notify = None
        self.log = None
        self._tempdir = None
        self.path = None
        self.origin = None
        self.tls_origin = None
        self.ws_origin = None
        self.certificate = None
        self.key = None
        self.origin_cert = None
        self.token = None
        self.ready = None
        self.http_port = None
        self.tls_port = None
        self._launch_args = None

    def __enter__(self):
        try:
            return self._start()
        except Exception:
            self.__exit__(*sys.exc_info())
            raise

    def _start(self):
        self.server = start_controller(self.version)
        control_url = f"http://127.0.0.1:{self.server.server_port}"
        self.origin_server = SmokeHTTPServer(("127.0.0.1", 0), Controller)
        self.origin_server.origins = {}
        self.origin_server.waf_fixture_hits = []
        self.origin_server.echo_hits = []
        threading.Thread(target=self.origin_server.serve_forever, daemon=True).start()
        self.origin = f"http://127.0.0.1:{self.origin_server.server_port}"
        self.http_port, self.tls_port = unused_port(), unused_port()
        while self.tls_port == self.http_port:
            self.tls_port = unused_port()

        self._tempdir = tempfile.TemporaryDirectory(prefix="openflare-edge-smoke-")
        self.path = Path(self._tempdir.name)
        self.certificate, self.key = self.path / "cert.pem", self.path / "key.pem"
        subprocess.run(
            [
                "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                "-subj", "/CN=edge.test", "-days", "1",
                "-out", str(self.certificate), "-keyout", str(self.key),
            ],
            check=True,
            capture_output=True,
        )
        self.origin_cert, origin_key = self.path / "origin.pem", self.path / "origin-key.pem"
        subprocess.run(
            [
                "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                "-subj", "/CN=localhost", "-days", "1",
                "-addext", "subjectAltName=DNS:localhost,DNS:*.buckets.edge.test,DNS:fixed-origin.edge.test",
                "-out", str(self.origin_cert), "-keyout", str(origin_key),
            ],
            check=True,
            capture_output=True,
        )
        self.tls_origin_server = TLSOriginServer()
        tls_context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls_context.load_cert_chain(self.origin_cert, origin_key)
        tls_context.sni_callback = lambda connection, name, _: setattr(connection, "origin_sni", name)
        self.tls_origin_server.socket = tls_context.wrap_socket(self.tls_origin_server.socket, server_side=True)
        threading.Thread(target=self.tls_origin_server.serve_forever, daemon=True).start()
        origin_ip = ipaddress.ip_address(self.tls_origin_server.server_address[0])
        origin_authority = f"[{origin_ip}]" if origin_ip.version == 6 else str(origin_ip)
        self.tls_origin = f"https://{origin_authority}:{self.tls_origin_server.server_port}"

        ws_cert, ws_key = self.path / "ws-origin.pem", self.path / "ws-origin-key.pem"
        subprocess.run(
            [
                "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                "-subj", "/CN=selfsigned-ws.invalid", "-days", "1",
                "-out", str(ws_cert), "-keyout", str(ws_key),
            ],
            check=True,
            capture_output=True,
        )
        self.ws_origin_socket, self.ws_origin_state = start_ws_origin(ws_cert, ws_key)
        self.ws_origin = f"https://127.0.0.1:{self.ws_origin_socket.getsockname()[1]}"

        self.server.pages = make_pages(1, b"first page")
        self.server.pages_download_gate = threading.Event()
        cert_pem = self.certificate.read_text()
        cert_sha256 = hashlib.sha256((cert_pem.strip() + "\n").encode()).hexdigest()
        self.server.cert_keys = {"1": (cert_sha256, self.key.read_text())}
        self.server.active = release(
            1,
            self.origin,
            self.tls_origin,
            cert_pem,
            self.key.read_text(),
            ws_origin=self.ws_origin,
            **self.release_kwargs,
        )
        fixture_policy = json.loads(Path(__file__).with_name("performance_policy.json").read_text())
        self.server.performance = {**fixture_policy, "ofc_disk_capacity_mib": 0, "ofc_memory_capacity_mib": 0}
        (self.path / "performance-policy.json").write_text(json.dumps({"settings": self.server.performance}))
        self.token = self.path / "bootstrap"
        self.token.write_text("discovery-credential")
        self.ready = self.path / "ready.json"
        self._launch_args = [
            self.binary,
            "run",
            "--server-url",
            control_url,
            "--token-file",
            str(self.token),
            "--state-dir",
            str(self.path),
            "--http-listen",
            f"127.0.0.1:{self.http_port}",
            "--tls-listen",
            f"127.0.0.1:{self.tls_port}",
        ]
        self.log = (self.path / "edge.log").open("w+")
        self.notify = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM)
        if sys.platform == "linux":
            self.notify_address = str(self.path / "notify.sock")
            self.notify.bind(self.notify_address)
            # Edge announces systemd readiness only after its Controller
            # snapshot is persisted. Allow startup under contended CI CPUs,
            # while still requiring the actual READY=1 datagram.
            self.notify.settimeout(30)
            self.edge = self.launch(env={**os.environ, "NOTIFY_SOCKET": self.notify_address})
            try:
                assert self.notify.recv(4096).startswith(b"READY=1\n")
            except Exception:
                self.dump_log()
                raise
        else:
            self.notify_address = None
            self.edge = self.launch()
        wait_for(lambda: self.ready.exists())
        wait_for(lambda: any(item["result"] == "success" for item in self.server.applies))
        return self

    def __exit__(self, exc_type, exc, tb):
        if exc_type is not None:
            self.dump_log()
        if self.edge is not None and self.edge.poll() is None:
            self.edge.kill()
            self.edge.wait(timeout=5)
        if self.notify is not None:
            self.notify.close()
        if self.log is not None:
            self.log.close()
        if self.server is not None:
            self.server.shutdown()
            self.server.server_close()
        if self.origin_server is not None:
            self.origin_server.shutdown()
            self.origin_server.server_close()
        if self.tls_origin_server is not None:
            self.tls_origin_server.shutdown()
            self.tls_origin_server.server_close()
        if self.ws_origin_state is not None:
            self.ws_origin_state["stop"] = True
        if self.ws_origin_socket is not None:
            self.ws_origin_socket.close()
        if self._tempdir is not None:
            self._tempdir.cleanup()

    def dump_log(self):
        if self.log is not None:
            self.log.flush()
            self.log.seek(0)
            sys.stderr.write(self.log.read())

    def launch(self, *options, env=None):
        return subprocess.Popen(
            self._launch_args + list(options),
            env={**os.environ, **(env or {}), "RUST_LOG": "info", "SSL_CERT_FILE": str(self.origin_cert)},
            stdout=self.log,
            stderr=subprocess.STDOUT,
        )

    def send_ws_event(self, event):
        ws = wait_for(lambda: self.server.config_ws)
        send_ws_text(ws, json.dumps(event).encode())

    def wake(self, force=False):
        self.send_ws_event({"type": "config_changed", "payload": {"force": force}})

    def request(self, host, path="/", **kwargs):
        return curl_request(self.tls_port, host, path, **kwargs)

    def raw_h1(self, host, method="POST", path="/", **kwargs):
        return raw_h1_request(self.tls_port, host, method, path, **kwargs)

    def http_route(self):
        conn = http.client.HTTPConnection("127.0.0.1", self.http_port, timeout=1)
        try:
            conn.request("GET", "/test?query=1", headers={"Host": "edge.test"})
            response = conn.getresponse()
            return response.status, response.getheader("Location")
        finally:
            conn.close()

    def tls_handshake_blocked(self):
        try:
            self.request("edge.test", use_http2=True)
            return False
        except subprocess.CalledProcessError:
            return True
