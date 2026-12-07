"""Exercise the Edge public HTTP and enrollment interfaces against a local controller."""

import base64
from concurrent.futures import ThreadPoolExecutor, TimeoutError
from contextlib import contextmanager, ExitStack
import gzip
import hashlib
import hmac
import http.client
import http.server
import io
import ipaddress
import json
import math
import os
from pathlib import Path
import shutil
import signal
import socket
import socketserver
import ssl
import struct
import re
import subprocess
import sys
import tempfile
import threading
import time
import urllib.parse
import zipfile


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
    header = (
        struct.pack("!BB", 0x81, len(payload))
        if len(payload) < 126
        else struct.pack("!BBH", 0x81, 126, len(payload))
    )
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
        self.wfile.write(body)

    def data(self, data, status=200):
        self.answer(json.dumps({"error_msg": "", "data": data}).encode(), status)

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
            add("pages-delivery.v1", dict(site_revision=active["version"], projects=[metadata],
                retiring=self.server.pages_retiring), active["version"], inline=False)
        for group in self.server.ip_groups:
            add(f"waf.ip-group.v1/{group['id']}", group, group["checksum"], inline=False)
        return resources

    def do_POST(self):
        if self.headers.get("Transfer-Encoding", "").lower() == "chunked":
            chunks = []
            while True:
                line = self.rfile.readline()
                if not line:
                    return
                size = int(line.split(b";", 1)[0], 16)
                if size == 0:
                    break
                chunks.append(self.rfile.read(size))
                assert self.rfile.read(2) == b"\r\n"
            assert self.rfile.readline() == b"\r\n"
            body = b"".join(chunks)
        else:
            expected = int(self.headers.get("Content-Length", "0"))
            body = self.rfile.read(expected)
            if len(body) < expected:
                return
        if self.path.endswith("/ofpd/seed-lease"):
            assert self.headers["X-Agent-Token"] == "node-credential"
            if not hasattr(self.server, "seed_lease"):
                self.data(None, 404)
            else:
                self.data({"granted": self.server.seed_lease(self.headers["If-Match"])})
            return
        if urllib.parse.urlsplit(self.path).path in ("/waf-body-fixture", "/waf-body-fixture/exempt"):
            if hasattr(self.server, "waf_fixture_hits"):
                self.server.waf_fixture_hits.append(self.path)
            self.answer(body)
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
            assert payload["version"] == self.server.binary_version
            assert self.headers["User-Agent"] == f"openflare-edge/{self.server.binary_version}"
        if self.path.endswith("/register"):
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
            self.data({"node_id": getattr(self.server, "node_id", "fixture"),
                       "agent_token": "node-credential"})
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
            self.server.heartbeats.append(payload)
            self.data({"config": {"version": 1, "pages_delivery_supported": getattr(self.server, "pages_catalog", False),
                                   "resources": self.manifest(payload.get("latest_config_version"))},
                       "agent_settings": {"heartbeat_interval": self.server.heartbeat_interval},
                       **getattr(self.server, "compute_routes", {})})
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
            self.answer(self.server.config_bodies[key].encode(),
                        headers=(("Content-Type", "application/json"),))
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
            self.data({"url": f"http://127.0.0.1:{self.server.server_port}/fixture-storage/{deployment}",
                       "expires_at": int(time.time()) + 60})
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
        elif self.path == "/disk-too-large":
            self.server.origins[self.path] = self.server.origins.get(self.path, 0) + 1
            self.answer(b"x" * (1024 * 1024 + 1), headers=(("Cache-Control", "public, max-age=60"),))
        elif self.path == "/disk-stream":
            self.server.origins[self.path] = self.server.origins.get(self.path, 0) + 1
            language = self.headers.get("Accept-Language", "en")
            self.answer((language.encode() + b"\n") * (OFPD_BLOCK + 17),
                        headers=(("Vary", "Accept-Language"), ("Cache-Control", "public, max-age=60")))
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
        headers = (("Content-Range", f"bytes {first}-{last}/{len(package)}"),
                   ("ETag", '"storage-etag"' if direct else etag))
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
    value = dict(id=rid, site_name=host, domains=[host], enabled=True,
                 origin_url=origin, upstreams=[origin], domain_cert_ids=[1],
                 enable_https=True, enable_http2=True, redirect_http=True)
    value.update(options)
    return value


class TLSOrigin(Controller):
    protocol_version = "HTTP/1.1"

    def do_GET(self):
        self.answer(f"{self.connection.origin_sni} {self.headers['Host']}".encode())


class TLSOriginServer(http.server.ThreadingHTTPServer):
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


def assert_ws_echo(tls_port, host):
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
        conn.sendall(struct.pack("!BB", 0x81, 0x80 | len(payload)) + mask + masked)

    def read_unmasked(conn):
        b0, b1 = recv_exact(conn, 2)
        assert (b1 & 0x80) == 0, b1
        length = b1 & 0x7F
        if length == 126:
            length = struct.unpack("!H", recv_exact(conn, 2))[0]
        return b0 & 0x0F, recv_exact(conn, length)

    with websocket(tls_port, host) as conn:
        send_masked(conn, b"ping")
        assert read_unmasked(conn) == (1, b"echo:ping")
        send_masked(conn, b"slow")
        assert read_unmasked(conn) == (1, b"slow-ok")
        conn.sendall(struct.pack("!BB", 0x88, 0x80) + b"\x12\x34\x56\x78")


def attack_flow(group_id, level):
    return {"id": group_id, "name": f"fixture-{level}", "enabled": True, "is_global": False,
            "graph": {"entry": "inspect", "nodes": {
                "inspect": {"type": "attack_protection", "config": {
                    "id": group_id + 10, "name": level,
                    "levels": {"template_injection": "off" if level == "strict" else "strict",
                               "csrf": level, "malformed_http": level},
                    "rule_overrides": {"934180": "enabled" if level == "strict" else "observe"}},
                    "next": {"true": "allow", "false": "block"}},
                "block": {"type": "block", "config": {"status_code": 403}},
                "allow": {"type": "allow"},
            }}}


def release(seq, origin, tls_origin, certificate, key, *, empty=False, ws_origin=None):
    routes = [
            route(origin, 1, "edge.test", origin_host="origin.test"),
            route(origin, 2, "h1.edge.test", enable_http2=False),
            route(origin, 3, "login.edge.test", basic_auth_username="alice",
                  basic_auth_password="fixture-password", site_auth_ttl_hours=1,
                  site_auth_key="a" * 64),
            route(origin, 4, "pow.edge.test", pow_enabled=True,
                  pow_config={"difficulty": 1, "algorithm": "fast", "session_ttl": 600,
                              "challenge_ttl": 300, "whitelist": {}, "blacklist": {}}),
            route(origin, 5, "pages.edge.test", upstream_type="pages", basic_auth_enabled=True,
                  basic_auth_username="alice", basic_auth_password="fixture-password",
                  pages_deployment={"project_id": 10, "entry_file": "index.html",
                                    "api_proxy_enabled": True, "api_proxy_path": "/api",
                                    "api_proxy_pass": origin, "api_proxy_rewrite": "/v1"}),
            route(origin, 6, "cache.edge.test", cache_enabled=True, cache_policy="all"),
            route(origin, 7, "waf.edge.test"),
            route(origin, 8, "strict.edge.test"),
            route(origin, 9, "observe.edge.test"),
            route(tls_origin, 10, "*.buckets.edge.test"),
            route(tls_origin, 11, "fixed.edge.test", origin_host="fixed-origin.edge.test"),
            route(f"https://localhost:{urllib.parse.urlsplit(tls_origin).port}",
                  12, "named.edge.test"),
    ]
    if ws_origin is not None:
        routes.append(route(ws_origin, 13, "ws.edge.test"))
    shared = {
        "routes": routes,
        "edge_config": {
            "origin_error_page_enabled": True,
            "origin_error_page_status_codes": ["503"],
            "trusted_proxy_cidrs": [],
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
            ],
            "rule_groups": [{"id": 1, "enabled": True, "is_global": False,
                             "graph": {"entry": "ip", "nodes": {
                                 "ip": {"type": "ip_match", "config": {"ip_group_ids": [33]},
                                        "next": {"true": "block", "false": "allow"}},
                                 "block": {"type": "block", "config": {"status_code": 403,
                                                                      "response_body": "<h1>waf blocked</h1>"}},
                                 "allow": {"type": "allow"},
                             }}}, attack_flow(2, "strict"), attack_flow(3, "observe")],
            "ip_groups": [{"id": 33, "enabled": True, "ip_list": ["127.0.0.1"]}],
            "bindings": [{"route_id": 3, "rule_group_ids": [2]},
                         {"route_id": 7, "rule_group_ids": [1]},
                         {"route_id": 8, "rule_group_ids": [2]},
                         {"route_id": 9, "rule_group_ids": [3]}],
        },
    }
    if empty:
        shared["routes"] = []
        shared["waf"]["bindings"] = []
    cert_sha256 = hashlib.sha256((certificate.strip() + "\n").encode()).hexdigest()
    payload = json.dumps({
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
            "static_cache_extensions": ["css"],
        },
    })
    return {
        "engine": "pingora", "version": f"pingora-fixture-{seq}",
        "checksum": "fixture-checksum", "release_sequence": seq,
        "payload_json": payload,
        "payload_checksum": hashlib.sha256(payload.encode()).hexdigest(),
    }


def make_pages(deployment, contents):
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w") as archive:
        archive.writestr("index.html", contents)
    package = buffer.getvalue()
    metadata = {
        "project_id": 10, "deployment_id": deployment,
        "hash": hashlib.sha256(package).hexdigest(), "package_size": len(package),
        "file_count": 1, "total_size": len(contents),
    }
    return package, metadata


OFPD_BLOCK = 64 << 10
OFPD_HEADER = 72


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
        path_page.extend(struct.pack("<HBBQQ32s", len(path), 0, 0, len(data), len(content),
                                     hashlib.sha256(content).digest()) + path)
        data.extend(content)
    block_table = bytearray()
    for offset in range(0, len(data), OFPD_BLOCK):
        block = data[offset:offset + OFPD_BLOCK]
        block_table.extend(struct.pack("<QI32sI8s", OFPD_HEADER + offset, len(block),
                                       hashlib.sha256(block).digest(), len(block), bytes(8)))
    path_offset = OFPD_HEADER + len(data)
    block_offset = path_offset + len(path_page)
    root_offset = block_offset + len(block_table)

    def span(offset, content):
        return struct.pack("<QI32s", offset, len(content), hashlib.sha256(content).digest())

    first = min(files.keys() | directories).encode()
    root = (struct.pack("<QIII", len(data), len(block_table) // 56, 1, 1)
            + span(path_offset, path_page) + struct.pack("<H", len(first)) + first
            + span(block_offset, block_table))
    root_sha = hashlib.sha256(root).digest()
    size = root_offset + len(root)
    header = struct.pack("<4sHHIIQQII32s", b"OFPD", 1, OFPD_HEADER, OFPD_BLOCK, 0,
                         size, root_offset, len(root), 0, root_sha)
    package = header + data + path_page + block_table + root
    metadata = {"version": 1, "sha256": hashlib.sha256(package).hexdigest(), "size": size,
                "root_offset": root_offset, "root_length": len(root), "root_sha256": root_sha.hex()}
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
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Controller)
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


def regional(binary, *, archive_only=False, diffusion=False, benchmark=False, large_archive=False,
             two_hop=False, three_hop=False, origin_join=False, owner_fill=False, probe=False, handover=False,
             backbone=False, http_cache=False, compute_mesh=False, tunnel_connector=None, compute_ingress=None,
             compute_pages_mesh=None, compute_benchmark=None):
    version = binary_version(binary)
    routed = two_hop or three_hop or backbone
    block_count = (129 if (benchmark or large_archive or compute_benchmark is not None)
                   else 16 if (routed or owner_fill or handover or compute_pages_mesh)
                   else 9 if origin_join else 6)
    body = b"".join(bytes([byte]) * OFPD_BLOCK for byte in range(1, block_count + 1))
    package, descriptor, _ = make_ofpd({"site/asset.bin": body, "site/index.html": b"", "outside.txt": b""})
    path_offset = OFPD_HEADER + len(body)
    archive, metadata = make_pages(1, b"unused")
    pages = archive, dict(metadata, ofpd_release=dict(
        project_id=10, deployment_id=1, release_sequence=1,
        modified_unix=1700000000, descriptor=descriptor,
    ))

    def stop(edge):
        if edge.poll() is None:
            edge.terminate()
            try:
                edge.wait(timeout=5)
            except subprocess.TimeoutExpired:
                edge.kill()
                edge.wait(timeout=5)

    with tempfile.TemporaryDirectory(prefix="openflare-regional-") as root, ExitStack() as cleanup:
        root = Path(root)
        certificate, key = root / "cert.pem", root / "key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                        "-subj", "/CN=pages.edge.test", "-days", "1",
                        "-addext", "subjectAltName=DNS:pages.edge.test,DNS:compute.edge.test,DNS:direct.edge.test,DNS:proxy-direct.edge.test,DNS:local.edge.test,DNS:tunnel.edge.test,DNS:tunnel-ws.edge.test,DNS:wasi.edge.test",
                        "-out", str(certificate), "-keyout", str(key)], check=True, capture_output=True)
        cert, key_pem = certificate.read_text(), key.read_text()
        cert_hash = hashlib.sha256((cert.strip() + "\n").encode()).hexdigest()
        if http_cache:
            class PublicOrigin(Controller):
                def do_POST(self):
                    assert self.path == "/resource"
                    self.server.resource = b"new"
                    self.answer(b"updated")

                def do_GET(self):
                    language = self.headers.get("Accept-Language", "en")
                    calls = self.server.calls
                    calls[self.path] = calls.get(self.path, 0) + 1
                    count = calls[self.path]
                    if self.path == "/resource":
                        return self.answer(getattr(self.server, "resource", b"old") + b":" + language.encode(), headers=(
                            ("Cache-Control", "public, s-maxage=120"), ("Vary", "Accept-Language"),
                        ))
                    if self.path == "/changed-vary":
                        if self.headers.get("If-None-Match") == '"old"':
                            return self.answer(b"", status=304, headers=(
                                ("Cache-Control", "s-maxage=60"), ("Vary", "Accept-Encoding"),
                            ))
                        if count == 1:
                            return self.answer(b"saved", headers=(
                                ("Cache-Control", "s-maxage=0"), ("ETag", '"old"'), ("Vary", "Accept-Language"),
                            ))
                        return self.answer(b"replacement", headers=(
                            ("Cache-Control", "s-maxage=60"), ("Vary", "Accept-Encoding"),
                        ))
                    if self.path == "/must-validate":
                        if count > 1:
                            return self.answer(b"origin failed", status=503)
                        return self.answer(b"initial", headers=(("Cache-Control", "no-cache"),))
                    if self.path == "/background-refresh":
                        if count > 1 and self.server.refresh_allowed.wait(3):
                            return self.answer(b"new", headers=(("Cache-Control", "max-age=60"),))
                        return self.answer(b"old", headers=(("Cache-Control", "max-age=0, stale-while-revalidate=60"),))
                    if self.path == "/revalidate":
                        if self.headers.get("If-None-Match") == '"initial"':
                            return self.answer(b"", status=304, headers=(("Cache-Control", "s-maxage=60"),))
                        return self.answer(b"version", headers=(
                            ("Cache-Control", "s-maxage=0"), ("ETag", '"initial"'), ("Age", "90"),
                        ))
                    if self.path in ("/dynamic", "/redirect", "/asset.css", "/fallback.css"):
                        status = 302 if self.path == "/redirect" else 200
                        content_type = "text/css" if self.path == "/asset.css" else "text/html"
                        return self.answer(str(count).encode(), status=status, headers=(("Content-Type", content_type),))
                    if self.path == "/unexpected-partial":
                        return self.answer(str(count).encode(), status=206, headers=(
                            ("Cache-Control", "public, s-maxage=120"), ("Content-Range", "bytes 0-0/2"),
                        ))
                    if self.path == "/stream-origin":
                        self.send_response(200)
                        self.send_header("Cache-Control", "public, s-maxage=120")
                        self.send_header("Content-Length", str(2 * OFPD_BLOCK))
                        self.end_headers()
                        self.wfile.write(b"a" * OFPD_BLOCK)
                        self.wfile.flush()
                        if self.server.received_first.wait(3):
                            self.wfile.write(b"b" * OFPD_BLOCK)
                        return
                    cache_control = {
                        "/private": "private, max-age=120",
                        "/old": "public, s-maxage=10",
                    }.get(self.path, "public, s-maxage=120")
                    age = "11" if self.path == "/old" else "5"
                    self.answer(f"{language}:{calls[self.path]}".encode(), headers=(
                        ("Cache-Control", cache_control), ("Vary", "Accept-Language"), ("Age", age),
                    ))

            origin = http.server.ThreadingHTTPServer(("127.0.0.1", 0), PublicOrigin)
            origin.calls = {}
            origin.received_first = threading.Event()
            origin.refresh_allowed = threading.Event()
            threading.Thread(target=origin.serve_forever, daemon=True).start()
            cleanup.callback(origin.server_close)
            cleanup.callback(origin.shutdown)
        origin_port = origin.server_port if http_cache else 1
        active = release(1, f"http://127.0.0.1:{origin_port}", "https://127.0.0.1:1", cert, key_pem)
        snapshot = json.loads(active["payload_json"])
        pages_route = next(item for item in snapshot["snapshot"]["routes"]
                           if item.get("upstream_type") == "pages")
        pages_route["pages_deployment"]["local_root"] = "__OPENFLARE_PAGES_DIR__/projects/10/current/site"
        if compute_mesh or compute_ingress:
            snapshot["snapshot"]["routes"] = [route("", 20, "compute.edge.test", upstreams=[],
                                                    upstream_type="compute", compute_project_id=1,
                                                    compute_region_id=7)]
            snapshot["snapshot"]["waf"]["bindings"] = []
        if compute_pages_mesh:
            snapshot["snapshot"]["routes"] = [
                pages_route,
                route("", 20, "compute.edge.test", upstreams=[], upstream_type="compute",
                      compute_project_id=1, compute_region_id=7),
            ]
            snapshot["snapshot"]["waf"]["bindings"] = []
        if compute_benchmark is not None:
            snapshot["snapshot"]["routes"] = [
                pages_route,
                route("", 20, "compute.edge.test", upstreams=[], upstream_type="compute",
                      compute_project_id=1, compute_region_id=7),
                route("", 21, "direct.edge.test"),
                route("", 22, "local.edge.test", upstreams=[], upstream_type="compute",
                      compute_project_id=3, compute_region_id=7),
                route("", 23, "wasi.edge.test", upstreams=[], upstream_type="compute",
                      compute_project_id=4, compute_region_id=7),
            ]
            snapshot["snapshot"]["waf"]["bindings"] = []
        if tunnel_connector:
            snapshot["snapshot"]["routes"] = [
                pages_route,
                route("", 20, "tunnel.edge.test", upstreams=[], upstream_type="tunnel", tunnel_id=7),
                route("", 21, "tunnel-ws.edge.test", upstreams=[], upstream_type="tunnel", tunnel_id=7),
            ]
            snapshot["snapshot"]["waf"]["bindings"] = []
        active["payload_json"] = json.dumps(snapshot)
        active["payload_checksum"] = hashlib.sha256(active["payload_json"].encode()).hexdigest()
        credentials = f"{pages_route['basic_auth_username']}:{pages_route['basic_auth_password']}"
        basic = "Basic " + base64.b64encode(credentials.encode()).decode()
        logs = []
        seed_winners = set()
        seed_attempts = []
        seed_lock = threading.Lock()
        second_seed_attempt = threading.Event()

        def claim_seed(node_id, digest):
            with seed_lock:
                assert digest == '"' + descriptor["sha256"] + '"'
                seed_attempts.append(node_id)
                granted = digest not in seed_winners
                seed_winners.add(digest)
            if diffusion and not large_archive:
                if granted:
                    assert second_seed_attempt.wait(2)
                else:
                    second_seed_attempt.set()
            return granted

        def start_node(name, prewarm=False):
            node = start_controller(version)
            cleanup.callback(node.server_close)
            cleanup.callback(node.shutdown)
            node.node_id = name
            node.ofc_neighbors = []
            node.seed_lease = lambda digest: claim_seed(name, digest)
            directory = root / name
            directory.mkdir()
            token = directory / "bootstrap"
            token.write_text("discovery-credential")
            http_port, tls_port = unused_port(), unused_port()
            while http_port == tls_port:
                tls_port = unused_port()
            node.performance = json.loads(Path(__file__).with_name("performance_policy.json").read_text())
            use_large_mem = benchmark or bool(compute_pages_mesh) or compute_benchmark is not None
            node.performance.update(threads=1, ofc_memory_capacity_mib=16 if use_large_mem else 1,
                                    ofc_peer_port=unused_port(socket.SOCK_DGRAM))
            if prewarm:
                capacity = 12 if large_archive else 2
                node.performance.update(ofc_memory_capacity_mib=0, ofc_disk_capacity_mib=capacity,
                                        ofc_archive_capacity_mib=capacity, ofc_disk_reserve_mib=0)
            (directory / "performance-policy.json").write_text(json.dumps({"settings": node.performance}))
            node.cert_keys = {"1": (cert_hash, key_pem)}
            node.active = active
            node.pages, node.ofpd = pages, {1: package}
            if benchmark or origin_join or owner_fill or compute_benchmark is not None:
                node.benchmark_digest = descriptor["sha256"]
                node.benchmark_body_end = path_offset
                node.benchmark_origin_delay = 0.0
            log_path = directory / "edge.log"
            logs.append(log_path)
            with log_path.open("w") as log:
                edge = subprocess.Popen(
                    [binary, "run", "--server-url", f"http://127.0.0.1:{node.server_port}",
                     "--token-file", str(token), "--state-dir", str(directory),
                     "--http-listen", f"127.0.0.1:{http_port}", "--tls-listen", f"127.0.0.1:{tls_port}"],
                    env={**os.environ, "NO_COLOR": "1",
                         "RUST_LOG": "info,openflare_edge::mesh=debug,openflare_edge::ofc=debug,openflare_edge::pages::ofpd=debug,openflare_edge::proxy::cache=debug"},
                    stdout=log, stderr=subprocess.STDOUT,
                )
            cleanup.callback(stop, edge)
            return node, tls_port, edge

        def request(port, begin, end):
            curl = os.environ.get("CURL", shutil.which("curl"))
            result = subprocess.run(
                [curl, "-kSs", "--max-time", "4", "--noproxy", "*",
                 "--resolve", f"pages.edge.test:{port}:127.0.0.1",
                 "-H", f"Range: bytes={begin}-{end}", "-H", f"Authorization: {basic}",
                 "-w", "\n%{http_code}", f"https://pages.edge.test:{port}/asset.bin"],
                check=True, capture_output=True,
            )
            data, status = result.stdout.rsplit(b"\n", 1)
            return int(status), data

        def advertise(node):
            report = wait_for(lambda: next(
                (heartbeat["ofc_peer"] for heartbeat in reversed(node.heartbeats)
                 if heartbeat.get("ofc_peer")), None))
            return dict(node_id=node.node_id, address=f"127.0.0.1:{report['port']}",
                        certificate=report["certificate"])

        def spans(node):
            return [(start, end) for _, start, end in node.ofpd_reads if start < path_offset]

        def latest_links(node):
            if not node.heartbeats:
                return {}
            return {link["node_id"]: link["connection_id"]
                    for link in node.heartbeats[-1].get("ofc_peer", {}).get("links", [])
                    if not link.get("probe", False) and not link.get("staging", False)
                    and link["rtt_micros"] > 0}

        def reported_link(node, peer, *, probe=False, staging=False, backbone=False):
            return {link["connection_id"] for heartbeat in node.heartbeats
                    for link in heartbeat.get("ofc_peer", {}).get("links", [])
                    if link["node_id"] == peer.node_id and link["rtt_micros"] > 0
                    and link["sent_packets"] >= link["lost_packets"]
                    and link.get("probe", False) == probe
                    and link.get("staging", False) == staging
                    and link.get("backbone", False) == backbone}

        def wait_for_graph(edge_count, participants=None):
            wait_for(lambda: all(any("Edge mesh link graph applied" in line and f"edges={edge_count}" in line
                                     for line in log.read_text().splitlines())
                                 for log in (logs if participants is None else participants)))

        def graph_edge(left, right, left_peer, right_peer, **extra):
            crossing = extra.get("backbone", False)
            [connection_id] = wait_for(lambda: reported_link(left, right, backbone=crossing)
                                       & reported_link(right, left, backbone=crossing))
            return dict(a=left.node_id, b=right.node_id, connection_id=connection_id, rtt_micros=1000,
                        valid_until_unix=int(time.time()) + 25,
                        a_certificate_sha256=hashlib.sha256(left_peer["certificate"].encode()).hexdigest(),
                        b_certificate_sha256=hashlib.sha256(right_peer["certificate"].encode()).hexdigest(),
                        **extra)

        try:
            a, a_port, a_edge = start_node("fixture-a", prewarm=archive_only or diffusion)
            b, b_port, b_edge = start_node("fixture-b", prewarm=diffusion)
            if tunnel_connector:
                noise_port = unused_port()
                ws_origin, ws_state = start_ws_origin()
                cleanup.callback(ws_origin.close)
                cleanup.callback(ws_state.update, stop=True)
                class Echo(socketserver.BaseRequestHandler):
                    def handle(self):
                        data = self.request.recv(128)
                        self.request.sendall(data)
                tcp_target = socketserver.ThreadingTCPServer(("127.0.0.1", 0), Echo)
                udp_socket = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
                udp_socket.bind(("127.0.0.1", 0))
                udp_socket.settimeout(0.2)
                stopping_udp = threading.Event()
                cleanup.callback(udp_socket.close)
                cleanup.callback(stopping_udp.set)
                threading.Thread(target=tcp_target.serve_forever, daemon=True).start()
                cleanup.callback(tcp_target.server_close)
                cleanup.callback(tcp_target.shutdown)
                def echo_udp():
                    while not stopping_udp.is_set():
                        try:
                            data, peer = udp_socket.recvfrom(128)
                            udp_socket.sendto(data, peer)
                        except TimeoutError:
                            continue
                        except OSError:
                            return
                threading.Thread(target=echo_udp, daemon=True).start()
                user_tcp_port, user_udp_port = unused_port(), unused_port(socket.SOCK_DGRAM)
                noise_key = root / "noise.pem"
                subprocess.run(["openssl", "genpkey", "-algorithm", "X25519", "-out", str(noise_key)], check=True)
                def noise_key_bytes(*options):
                    value = subprocess.check_output(["openssl", "pkey", "-in", str(noise_key), *options, "-outform", "DER"])
                    return base64.b64encode(value[-32:]).decode()

                private_key, public_key = noise_key_bytes(), noise_key_bytes("-pubout")
                target_id = (1 << 31) + 2
                service = dict(service_name="http_t7_connector", connector_id="fixture-connector", transport="noise", state="connecting")
                l4_rules = [dict(id=71, service_type="tcp", relay_id=target_id, listen_port=user_tcp_port,
                                 target_addr=f"127.0.0.1:{tcp_target.server_address[1]}"),
                            dict(id=72, service_type="udp", relay_id=target_id, listen_port=user_udp_port,
                                 target_addr=f"127.0.0.1:{udp_socket.getsockname()[1]}")]
                l4_specs = [dict(service_name=f"l4_t7_s{entry['id']}", service_type=entry["service_type"], tunnel_id=7,
                                 token="l4_" + hashlib.sha256(f"fixture-tunnel-credential:7:{entry['id']}".encode()).hexdigest()[:32],
                                 listen_port=entry["listen_port"], transport="noise", state="active") for entry in l4_rules]
                b.tunnel_ingress = dict(port=noise_port, noise_private_key=private_key, noise_public_key=public_key,
                                        services=[dict(service, service_type="http_ingress", tunnel_id=7, token="fixture-session-token"), *l4_specs])
                a.connector_config = dict(tunnel_id=7, config_revision=1, enabled=True, edge_ingress=True, ha_relay_count=1,
                                          preferred_transport="noise", candidate_relays=[dict(id=target_id, relay_id=b.node_id,
                                          public_addr="127.0.0.1", transport_port=noise_port, noise_public_key=public_key,
                                          supported_transports=["noise"])], attachments=[], routes=[dict(route_id=20,
                                          domains=["tunnel.edge.test"], target_addr=f"127.0.0.1:{a.server_port}", target_protocol="http"),
                                          dict(route_id=21, domains=["tunnel-ws.edge.test"],
                                               target_addr=f"127.0.0.1:{ws_origin.getsockname()[1]}", target_protocol="http")],
                                          services=l4_rules)
                a.connector_grants = [dict(service, relay_id=target_id, relay_public_id=b.node_id, session_token="fixture-session-token")]
                wait_for(lambda: any(hb.get("tunnel_ingress", {}).get("port") == noise_port for hb in b.heartbeats))
                connector_log = root / "connector.log"
                with connector_log.open("w") as log:
                    connector = subprocess.Popen([tunnel_connector, "--server-url", f"http://127.0.0.1:{a.server_port}",
                                                  "--token", "fixture-tunnel-credential", "--connector-id", "fixture-connector",
                                                  "--state-dir", str(root / "connector")], stdout=log, stderr=subprocess.STDOUT)
                cleanup.callback(stop, connector)
                try:
                    wait_for(lambda: any(hb.get("tunnel_ingress", {}).get("verified_attachments") for hb in b.heartbeats), seconds=20)
                    a_peer, b_peer = advertise(a), advertise(b)
                    a.ofc_neighbors, b.ofc_neighbors = [b_peer], [a_peer]
                    graph = [graph_edge(a, b, a_peer, b_peer, three_hop=True, tunnel=True, ofpd=True)]
                    for node in (a, b):
                        node.ofc_graph_revision, node.ofc_graph = "three-hop.v1", graph
                        node.tunnel_routing = dict(schema_version=1, generated_at_unix=int(time.time()), tunnels=[dict(tunnel_id=7,
                            enabled=True, relays=[dict(mesh_target=b.node_id, is_colocated=node is b, valid_until_unix=int(time.time()) + 45)])])
                    wait_for_graph(1)

                    def tunnel_request(port):
                        result = subprocess.run(["curl", "-kSs", "--max-time", "3", "--noproxy", "*", "--resolve",
                                                 f"tunnel.edge.test:{port}:127.0.0.1", "-H", "X-OpenFlare-Route-ID: 999",
                                                 "-w", "\n%{http_code}", f"https://tunnel.edge.test:{port}/tunnel-fixture"],
                                                check=True, capture_output=True)
                        return result.stdout

                    expected = b"tunnel.edge.test /tunnel-fixture\n200"
                    assert wait_for(lambda: tunnel_request(b_port) == expected)
                    assert wait_for(lambda: tunnel_request(a_port) == expected)
                    assert_ws_echo(a_port, "tunnel-ws.edge.test")
                    assert request(b_port, 0, OFPD_BLOCK - 1) == (206, body[:OFPD_BLOCK])
                    tail = (block_count - 1) * OFPD_BLOCK
                    assert request(a_port, tail, tail) == (206, body[tail:tail + 1])
                    for node in (a, b):
                        node.ofpd_reads.clear()
                    with ExitStack() as held_streams:
                        for _ in range(32):
                            held_streams.enter_context(websocket(a_port, "tunnel-ws.edge.test"))
                        assert request(a_port, 0, OFPD_BLOCK - 1) == (206, body[:OFPD_BLOCK])
                        assert not spans(a) and not spans(b), (spans(a), spans(b))
                    with socket.create_connection(("127.0.0.1", user_tcp_port), 3) as tcp:
                        tcp.sendall(b"tcp through edge")
                        assert tcp.recv(128) == b"tcp through edge"
                    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as udp:
                        udp.settimeout(3)
                        udp.sendto(b"udp through edge", ("127.0.0.1", user_udp_port))
                        assert udp.recv(128) == b"udp through edge"
                    b.tunnel_ingress = None
                    assert wait_for(lambda: tunnel_request(a_port).endswith(b"\n503"))
                except Exception:
                    print(connector_log.read_text(), file=sys.stderr)
                    raise
                print("Edge Tunnel HTTP, WebSocket, TCP and UDP passed through the single Noise ingress")
                return
            if compute_ingress:
                compute_binary, package_path = compute_ingress
                package_bytes = Path(package_path).read_bytes()
                compute_token = "compute-ingress-fixture"
                noise_port = unused_port()
                noise_key = root / "noise.pem"
                subprocess.run(["openssl", "genpkey", "-algorithm", "X25519", "-out", str(noise_key)], check=True)
                def key_bytes(*options):
                    return subprocess.check_output(["openssl", "pkey", "-in", str(noise_key), *options, "-outform", "DER"])[-32:]
                private_key, public_key = (base64.b64encode(data).decode() for data in (key_bytes(), key_bytes("-pubout")))
                seed = hmac.digest(compute_token.encode(), b"openflare:compute-direct:v1", "sha256")
                sign_key = root / "compute-key.der"
                sign_key.write_bytes(bytes.fromhex("302e020100300506032b657004220420") + seed)
                call_key = subprocess.check_output(["openssl", "pkey", "-in", str(sign_key), "-inform", "DER", "-pubout", "-outform", "DER"])[-32:]
                def wire(data):
                    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()
                grants = {}
                def configure_listener(node, port, relay_id):
                    service_name = f"compute_node_3_{relay_id}"
                    token = f"attachment-fixture-{relay_id}"
                    grants[relay_id] = dict(relay_id=relay_id, relay_public_id=node.node_id, service_name=service_name,
                        transport="noise", token=token, public_addr="127.0.0.1", transport_port=port, noise_public_key=public_key)
                    node.tunnel_ingress = dict(port=port, noise_private_key=private_key, noise_public_key=public_key,
                        services=[dict(service_name=service_name, service_type="compute_ingress", compute_node_id=3,
                                       compute_call_key=wire(call_key), transport="noise", state="active", token=token)])
                def verified(node, service_name):
                    return bool(node.heartbeats and any(proof["service_name"] == service_name for proof in
                        node.heartbeats[-1].get("tunnel_ingress", {}).get("verified_attachments", [])))
                configure_listener(b, noise_port, (1 << 31) + 2)
                def inline(value):
                    encoded = json.dumps(value)
                    return dict(sha256=hashlib.sha256(encoded.encode()).hexdigest(), inline_json=encoded)
                def resources():
                    candidates = list(grants.values())
                    return {"compute.v1": inline([dict(id=2, project_id=1, revision=1, attempt=0, active=True,
                            package_sha256=hashlib.sha256(package_bytes).hexdigest(), package_size=len(package_bytes))]),
                            "compute_onboarding.v1": inline(dict(node_id=3, relay_required=True, relay_reason="edge_ingress", max_relay_paths=2,
                            candidate_relays=[dict(id=entry["relay_id"], public_addr=entry["public_addr"],
                                transport_port=entry["transport_port"], noise_public_key=entry["noise_public_key"],
                                supported_transports=["noise"], weight=100) for entry in candidates],
                            attachments=[dict(entry, verified=True) for entry in candidates if verified(
                                a if entry["relay_public_id"] == a.node_id else b, entry["service_name"])]))}
                a.compute_fixture = dict(token=compute_token, package=package_bytes, ready=threading.Event(), grants=grants, resources=resources)
                wait_for(lambda: any(hb.get("tunnel_ingress", {}).get("port") == noise_port for hb in b.heartbeats))
                work = root / "compute"
                work.mkdir(mode=0o700)
                token_path = work / "token"
                token_path.write_text(compute_token)
                retired_port = unused_port()
                with (work / "compute.log").open("w") as log:
                    worker = subprocess.Popen([compute_binary, "--server-url", f"http://127.0.0.1:{a.server_port}",
                                               "--token-file", str(token_path), "--control-socket", str(work / "controller.sock"),
                                               "--socket", str(work / "invoke.sock"), "--host-fingerprint", "separate-host",
                                               "--direct-listen", f"127.0.0.1:{retired_port}"],
                                              stdout=log, stderr=subprocess.STDOUT)
                cleanup.callback(stop, worker)
                try:
                    wait_for(lambda: a.compute_fixture["ready"].is_set() and any(hb.get("tunnel_ingress", {}).get("verified_attachments") for hb in b.heartbeats), seconds=25)
                    with socket.socket() as direct:
                        assert direct.connect_ex(("127.0.0.1", retired_port)) != 0
                    a_peer, b_peer = advertise(a), advertise(b)
                    a.ofc_neighbors, b.ofc_neighbors = [b_peer], [a_peer]
                    graph = [graph_edge(a, b, a_peer, b_peer, compute=True, three_hop=True)]
                    def publish(node, caller, *paths):
                        expires = int(time.time()) + 25
                        message = f"of-compute-direct-v1:3:2:{caller}:{expires}"
                        message_path = work / "intent"
                        message_path.write_text(message)
                        signature = subprocess.check_output(["openssl", "pkeyutl", "-sign", "-inkey", str(sign_key),
                            "-keyform", "DER", "-rawin", "-in", str(message_path)])
                        target = dict(project_id=1, region_id=7, deployment_id=9, release_sequence=1, rolling=True)
                        signed = [dict(path, expires_at=expires, grant=f"{message}.{wire(signature)}") for path in paths]
                        node.compute_routes = dict(compute_releases=[target], compute_routes=[
                            dict(target, replicas=[dict(node_id=3, deployment_id=2, paths=signed)])])
                    for node in (a, b):
                        node.ofc_graph_revision, node.ofc_graph = "three-hop.v1", graph
                    local_path = dict(kind="edge_ingress")
                    publish(a, 1, dict(kind="ofc", ofc_peers=[b.node_id]))
                    publish(b, 2, local_path)
                    wait_for_graph(1)
                    def call(port):
                        result = subprocess.run(["curl", "-kSs", "--max-time", "4", "--noproxy", "*", "--resolve",
                            f"compute.edge.test:{port}:127.0.0.1", "-w", "\n%{http_code}", f"https://compute.edge.test:{port}/"],
                            check=True, capture_output=True).stdout
                        body, status = result.rsplit(b"\n", 1)
                        return int(status), body
                    expected = {"ok": True, "message": "Hello from OpenFlare Compute"}
                    for label, port in (("local Edge", b_port), ("Mesh Edge", a_port)):
                        status, body = wait_for(lambda: (result if (result := call(port))[0] == 200 else None))
                        assert json.loads(body) == expected, (label, status, body)
                    backup_id = (1 << 31) + 1
                    configure_listener(a, unused_port(), backup_id)
                    wait_for(lambda: verified(a, grants[backup_id]["service_name"]), seconds=20)
                    publish(a, 1, local_path)
                    publish(b, 2, local_path, dict(kind="ofc", ofc_peers=[a.node_id]))
                    b.tunnel_ingress = None
                    graph = [dict(link, valid_until_unix=int(time.time()) + 25) for link in graph]
                    for node in (a, b):
                        node.ofc_graph = graph
                    wait_for(lambda: b.heartbeats[-1].get("tunnel_ingress", {}).get("port") == 0)
                    wait_for(lambda: call(b_port)[0] == 200)
                    a.tunnel_ingress = None
                    wait_for(lambda: call(b_port)[0] == 503)
                except Exception:
                    print((work / "compute.log").read_text(), file=sys.stderr)
                    raise
                print("Real WASI Compute served through its single-port Edge attachment, locally and over Mesh")
                return
            def wire_b64(data):
                return base64.urlsafe_b64encode(data).rstrip(b"=").decode()

            def sign_compute_grant(key_path, compute_node_id, deployment_id, caller, exp, scratch_path, *, keyform="DER"):
                value = f"of-compute-direct-v1:{compute_node_id}:{deployment_id}:{caller}:{exp}"
                scratch_path.write_text(value)
                sig = subprocess.check_output([
                    "openssl", "pkeyutl", "-sign", "-inkey", str(key_path),
                    "-keyform", keyform, "-rawin", "-in", str(scratch_path),
                ])
                return f"{value}.{wire_b64(sig)}"

            def start_wasi_ingress_worker(node, compute_binary, package_path, *, token, compute_node_id,
                                          project_id, tag, host_fingerprint, extra_args=(), attach=True):
                package_bytes = Path(package_path).read_bytes()
                noise_port = unused_port()
                noise_key = root / f"noise-{tag}.pem"
                subprocess.run(["openssl", "genpkey", "-algorithm", "X25519", "-out", str(noise_key)], check=True)
                def key_bytes(*options):
                    return subprocess.check_output(["openssl", "pkey", "-in", str(noise_key), *options, "-outform", "DER"])[-32:]
                private_key, public_key = (base64.b64encode(d).decode() for d in (key_bytes(), key_bytes("-pubout")))
                seed = hmac.digest(token.encode(), b"openflare:compute-direct:v1", "sha256")
                sign_key = root / f"compute-{tag}-key.der"
                sign_key.write_bytes(bytes.fromhex("302e020100300506032b657004220420") + seed)
                call_key = subprocess.check_output(
                    ["openssl", "pkey", "-in", str(sign_key), "-inform", "DER", "-pubout", "-outform", "DER"]
                )[-32:]
                relay_id = (1 << 31) + 2
                service_name = f"compute_node_{compute_node_id}_{relay_id}"
                att_token = f"attachment-{tag}-{relay_id}"
                grant_entry = dict(
                    relay_id=relay_id, relay_public_id=node.node_id, service_name=service_name,
                    transport="noise", token=att_token, public_addr="127.0.0.1",
                    transport_port=noise_port, noise_public_key=public_key,
                )
                if attach:
                    node.tunnel_ingress = dict(
                        port=noise_port, noise_private_key=private_key, noise_public_key=public_key,
                        services=[dict(service_name=service_name, service_type="compute_ingress",
                                       compute_node_id=compute_node_id, compute_call_key=wire_b64(call_key),
                                       transport="noise", state="active", token=att_token)],
                    )
                def is_verified():
                    return not attach or bool(node.heartbeats and any(
                        p["service_name"] == service_name
                        for p in node.heartbeats[-1].get("tunnel_ingress", {}).get("verified_attachments", [])
                    ))
                def inline_res(value):
                    encoded = json.dumps(value)
                    return dict(sha256=hashlib.sha256(encoded.encode()).hexdigest(), inline_json=encoded)
                assignments = [dict(
                    id=2, project_id=project_id, revision=1, attempt=0, active=True,
                    package_sha256=hashlib.sha256(package_bytes).hexdigest(),
                    package_size=len(package_bytes),
                )]
                def resources_fn():
                    return {
                        "compute.v1": inline_res(assignments),
                        "compute_onboarding.v1": inline_res(dict(
                            node_id=compute_node_id, relay_required=attach, relay_reason="edge_ingress", max_relay_paths=2,
                            candidate_relays=[dict(
                                id=grant_entry["relay_id"], public_addr=grant_entry["public_addr"],
                                transport_port=grant_entry["transport_port"], noise_public_key=grant_entry["noise_public_key"],
                                supported_transports=["noise"], weight=100,
                            )] if attach else [],
                            attachments=[dict(grant_entry, verified=True)] if attach and is_verified() else [],
                        )),
                    }
                node.compute_fixture = dict(token=token, package=package_bytes, ready=threading.Event(),
                                            grants={relay_id: grant_entry}, resources=resources_fn,
                                            assignments=assignments, packages={}, ready_deployments=set(),
                                            failed_package=threading.Event())
                if attach:
                    wait_for(lambda: any(hb.get("tunnel_ingress", {}).get("port") == noise_port for hb in node.heartbeats))
                work = root / f"compute-{tag}"
                work.mkdir(mode=0o700)
                token_path = work / "token"
                token_path.write_text(token)
                sock_path = work / "invoke.sock"
                with (work / "compute.log").open("w") as log:
                    worker = subprocess.Popen(
                        [compute_binary, "--server-url", f"http://127.0.0.1:{node.server_port}",
                         "--token-file", str(token_path), "--control-socket", str(work / "controller.sock"),
                         "--socket", str(sock_path), "--host-fingerprint", host_fingerprint, *extra_args],
                        stdout=log, stderr=subprocess.STDOUT,
                    )
                cleanup.callback(stop, worker)
                wait_for(lambda: node.compute_fixture["ready"].is_set() and is_verified(), seconds=25)
                return work, sock_path, sign_key, call_key, worker

            if compute_pages_mesh:
                compute_binary, package_path = compute_pages_mesh
                c, c_port, _ = start_node("fixture-c")
                # Prewarm Pages blocks ONLY on C (region-west, no public tunnel_ingress).
                assert wait_for(lambda: request(c_port, 0, 8 * OFPD_BLOCK - 1) == (206, body[:8 * OFPD_BLOCK]))
                for port in (a_port, b_port):
                    tail = 15 * OFPD_BLOCK
                    assert wait_for(lambda: request(port, tail, tail) == (206, body[tail:tail + 1]))
                for node in (a, b, c):
                    node.ofpd_reads.clear()

                retired_port = unused_port()
                work, _, sign_key, _, _ = start_wasi_ingress_worker(
                    b, compute_binary, package_path,
                    token="compute-5a-fixture", compute_node_id=3, project_id=1, tag="5a",
                    host_fingerprint="region-east-compute",
                    extra_args=("--direct-listen", f"127.0.0.1:{retired_port}"),
                )
                try:
                    with socket.socket() as direct:
                        assert direct.connect_ex(("127.0.0.1", retired_port)) != 0
                    # A and C stay without public tunnel_ingress (port == 0).
                    assert wait_for(lambda: a.heartbeats and a.heartbeats[-1].get("tunnel_ingress", {}).get("port") == 0)
                    assert wait_for(lambda: c.heartbeats and c.heartbeats[-1].get("tunnel_ingress", {}).get("port") == 0)

                    a_peer, b_peer, c_peer = map(advertise, (a, b, c))
                    a.ofc_neighbors = [b_peer, c_peer]
                    b.ofc_neighbors = [a_peer, c_peer]
                    c.ofc_neighbors = [a_peer, b_peer]
                    edge_ab = graph_edge(a, b, a_peer, b_peer, compute=True, three_hop=True)
                    edge_ac = graph_edge(a, c, a_peer, c_peer, compute=True, three_hop=True)
                    edge_bc = dict(graph_edge(b, c, b_peer, c_peer, compute=True, three_hop=True), rtt_micros=2000)
                    for node in (a, b, c):
                        node.ofc_graph_revision = "three-hop.v1"
                        node.ofc_graph = [edge_ab, edge_ac, edge_bc]
                    wait_for_graph(3)

                    def publish_5a(node, caller, *paths):
                        expires = int(time.time()) + 120
                        signed_grant = sign_compute_grant(sign_key, 3, 2, caller, expires, work / f"intent-{caller}")
                        target = dict(project_id=1, region_id=7, deployment_id=9, release_sequence=1, rolling=True)
                        signed = [dict(path, expires_at=expires, grant=signed_grant) for path in paths]
                        node.compute_routes = dict(compute_releases=[target], compute_routes=[
                            dict(target, replicas=[dict(node_id=3, deployment_id=2, paths=signed)])])

                    publish_5a(b, 1, dict(kind="edge_ingress"))
                    publish_5a(a, 2, dict(kind="ofc", ofc_peers=[b.node_id]))
                    publish_5a(c, 3, dict(kind="ofc", ofc_peers=[b.node_id]))

                    def sni_get(port, host, path="/", extra_headers=()):
                        ctx = ssl._create_unverified_context()
                        with socket.create_connection(("127.0.0.1", port), 4) as raw:
                            with ctx.wrap_socket(raw, server_hostname=host) as tls:
                                conn = http.client.HTTPSConnection(host, port, timeout=4, context=ctx)
                                conn.sock = tls
                                conn.request("GET", path, headers={"Host": host, **dict(extra_headers)})
                                resp = conn.getresponse()
                                return resp.status, resp.read()

                    expected_compute = {"ok": True, "message": "Hello from OpenFlare Compute"}
                    for label, port in (("fixture-a(west,no-ingress)", a_port),
                                        ("fixture-b(east,ingress)", b_port),
                                        ("fixture-c(west,no-ingress)", c_port)):
                        status, payload = wait_for(lambda: (r if (r := sni_get(port, "compute.edge.test"))[0] == 200 else None))
                        assert json.loads(payload) == expected_compute, (label, status, payload)
                        p_status, p_body = sni_get(port, "pages.edge.test", "/asset.bin",
                                                   (("Authorization", basic), ("Range", f"bytes=0-{4 * OFPD_BLOCK - 1}")))
                        assert (p_status, p_body) == (206, body[:4 * OFPD_BLOCK]), (label, p_status)
                    assert not spans(a) and not spans(b) and not spans(c), (spans(a), spans(b), spans(c))

                    # Fault 1: sever direct A<->B link; A (west, no ingress) must reach Compute via A->C->B.
                    a.ofc_neighbors, b.ofc_neighbors = [c_peer], [c_peer]
                    for node in (a, b, c):
                        node.ofc_graph = [edge_ac, edge_bc]
                    wait_for_graph(2)
                    wait_for(lambda: b.node_id not in latest_links(a) and a.node_id not in latest_links(b), seconds=20)
                    status, payload = wait_for(lambda: (r if (r := sni_get(a_port, "compute.edge.test"))[0] == 200 else None))
                    assert json.loads(payload) == expected_compute

                    # Fault 2: restore A<->B and sever A<->C; A fetches cold blocks 4..7 from C via A->B->C.
                    a.ofc_neighbors, b.ofc_neighbors, c.ofc_neighbors = [b_peer], [a_peer, c_peer], [b_peer]
                    wait_for(lambda: b.node_id in latest_links(a) and a.node_id in latest_links(b)
                             and c.node_id not in latest_links(a) and a.node_id not in latest_links(c), seconds=20)
                    cid_ab = latest_links(a)[b.node_id]
                    assert cid_ab == latest_links(b)[a.node_id]
                    edge_ab_new = dict(edge_ab, connection_id=cid_ab, valid_until_unix=int(time.time()) + 25)
                    edge_bc_fresh = dict(edge_bc, valid_until_unix=int(time.time()) + 25)
                    applied = [log.read_text().count("Edge mesh link graph applied") for log in logs]
                    for node in (a, b, c):
                        node.ofc_graph = [edge_ab_new, edge_bc_fresh]
                    wait_for(lambda: all(log.read_text().count("Edge mesh link graph applied") > count
                                         for log, count in zip(logs, applied)))
                    p_status, p_body = sni_get(a_port, "pages.edge.test", "/asset.bin",
                                               (("Authorization", basic),
                                                ("Range", f"bytes={4 * OFPD_BLOCK}-{8 * OFPD_BLOCK - 1}")))
                    assert (p_status, p_body) == (206, body[4 * OFPD_BLOCK:8 * OFPD_BLOCK]), p_status
                    assert not spans(a) and not spans(b) and not spans(c), (spans(a), spans(b), spans(c))
                    wait_for(lambda: "OFC routed batch forwarded" in logs[1].read_text())

                    local_work, local_sock, local_key, local_call_key, local_worker = start_wasi_ingress_worker(
                        a, compute_binary, package_path, token="same-host-fixture-token", compute_node_id=4,
                        project_id=1, tag="local-rollout", host_fingerprint="region-west-edge", attach=False,
                    )
                    old_id, new_id = 2, 3
                    local_fixture, remote_fixture = a.compute_fixture, b.compute_fixture
                    package = io.BytesIO(remote_fixture["package"])
                    with zipfile.ZipFile(package, "a") as archive:
                        archive.comment = b"rollout revision 2"
                    replacement = package.getvalue()
                    update = dict(id=new_id, project_id=1, revision=2, attempt=0, active=True,
                                  package_sha256=hashlib.sha256(replacement).hexdigest(), package_size=len(replacement))

                    def publish_executor_routes(local_id, remote_id, *, backup=True):
                        expires = int(time.time()) + 120
                        target = dict(project_id=1, region_id=7, deployment_id=new_id, release_sequence=2, rolling=True)
                        local = dict(kind="local_unix", socket_path=str(local_sock), ofc_key=wire_b64(local_call_key),
                                     ofc_ready_until=expires, expires_at=expires,
                                     grant=sign_compute_grant(local_key, 4, local_id, 2, expires, local_work / "intent"))
                        b_path = dict(kind="edge_ingress", expires_at=expires,
                                      grant=sign_compute_grant(sign_key, 3, remote_id, 1, expires, work / "b-intent"))
                        replicas = [dict(node_id=4, deployment_id=local_id, paths=[local])]
                        if backup:
                            a_path = dict(kind="ofc", ofc_peers=[b.node_id], expires_at=expires,
                                          grant=sign_compute_grant(sign_key, 3, remote_id, 2, expires, work / "a-intent"))
                            replicas.append(dict(node_id=3, deployment_id=remote_id, paths=[a_path]))
                        b.compute_routes = dict(compute_releases=[target], compute_routes=[
                            dict(target, replicas=[dict(node_id=3, deployment_id=remote_id, paths=[b_path])])])
                        a.compute_routes = dict(compute_releases=[target], compute_routes=[dict(target, replicas=replicas)])

                    def inventory(workdir):
                        with socket.socket(socket.AF_UNIX) as sock:
                            sock.settimeout(2)
                            sock.connect(str(workdir / "controller.sock"))
                            conn = http.client.HTTPConnection("localhost", timeout=2)
                            conn.sock = sock
                            conn.request("GET", "/v1/deployments", headers={"Connection": "close"})
                            resp = conn.getresponse()
                            assert resp.status == 200
                            return json.loads(resp.read())

                    def compute_ok(port):
                        status, payload = sni_get(port, "compute.edge.test")
                        return status == 200 and json.loads(payload) == expected_compute

                    # A receives the package while B's next package is unavailable.
                    local_fixture["packages"][new_id] = replacement
                    for fixture in (local_fixture, remote_fixture):
                        fixture["assignments"][:] = [dict(fixture["assignments"][0], active=False), update]
                    wait_for(lambda: new_id in local_fixture["ready_deployments"] and remote_fixture["failed_package"].is_set(), seconds=25)
                    assert inventory(local_work) == [old_id, new_id]
                    assert inventory(work) == [old_id]

                    # Replace A's previous remote-only route and let it serve the new version through its Unix socket.
                    publish_executor_routes(new_id, old_id, backup=False)
                    local_fixture["assignments"][:] = [update]
                    wait_for(lambda: inventory(local_work) == [new_id])
                    wait_for(lambda: compute_ok(a_port))
                    assert compute_ok(b_port)

                    # The retry uses the same target revision. B retains old until new is callable.
                    remote_fixture["packages"][new_id] = replacement
                    wait_for(lambda: new_id in remote_fixture["ready_deployments"], seconds=35)
                    assert inventory(work) == [old_id, new_id]
                    publish_executor_routes(new_id, new_id)
                    remote_fixture["assignments"][:] = [update]
                    wait_for(lambda: inventory(work) == [new_id] and compute_ok(b_port))
                    refresh = dict(valid_until_unix=int(time.time()) + 30)
                    for node in (a, b, c):
                        node.ofc_graph = [dict(edge_ab_new, **refresh), dict(edge_bc_fresh, **refresh)]
                    time.sleep(a.heartbeat_interval / 1000 + 0.5)
                    assert compute_ok(a_port)
                    stop(local_worker)
                    wait_for(lambda: compute_ok(a_port))

                    summary = {
                        "topology": {
                            "owner": "single-owner",
                            "regions": {"east": [b.node_id], "west": [a.node_id, c.node_id]},
                            "tunnel_ingress_ports": {
                                a.node_id: a.heartbeats[-1].get("tunnel_ingress", {}).get("port"),
                                b.node_id: b.heartbeats[-1].get("tunnel_ingress", {}).get("port"),
                                c.node_id: c.heartbeats[-1].get("tunnel_ingress", {}).get("port"),
                            },
                            "compute_region_id": 7,
                            "pages_prewarmed_on": c.node_id,
                        },
                        "checks": {
                            "compute_all_edges_200": True,
                            "pages_all_edges_206_zero_origin": True,
                            "compute_backup_2hop_a_c_b_after_ab_cut": True,
                            "pages_backup_2hop_a_b_c_after_ac_cut_zero_origin": True,
                            "real_unix_failure_falls_back_to_edge": True,
                            "two_executor_rollout_keeps_old_until_recovery": True,
                        },
                    }
                    print(json.dumps(summary), flush=True)
                    print("5A two-region Compute + Pages Mesh acceptance passed")
                except Exception:
                    print((work / "compute.log").read_text(), file=sys.stderr)
                    raise
                return
            if compute_benchmark is not None:
                c, c_port, _ = start_node("fixture-c")
                bench_chunk = b"0123456789abcdef" * 4096  # 64 KiB
                small_body = b'{"ok":true,"message":"deterministic-compute-bench"}\n'

                class BenchHandler(socketserver.BaseRequestHandler):
                    def handle(self):
                        sock = self.request
                        if sock.family in (socket.AF_INET, socket.AF_INET6):
                            sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
                        buf = b""
                        try:
                            while True:
                                while b"\r\n\r\n" not in buf:
                                    chunk = sock.recv(8192)
                                    if not chunk:
                                        return
                                    buf += chunk
                                head_bytes, buf = buf.split(b"\r\n\r\n", 1)
                                lines = head_bytes.decode("latin1").split("\r\n")
                                _, target, _ = lines[0].split(" ", 2)
                                req_headers = {k.strip().lower(): v.strip()
                                               for line in lines[1:] if ":" in line
                                               for k, v in [line.split(":", 1)]}
                                cl = int(req_headers.get("content-length", "0"))
                                while len(buf) < cl:
                                    chunk = sock.recv(8192)
                                    if not chunk:
                                        return
                                    buf += chunk
                                buf = buf[cl:]
                                close_conn = req_headers.get("connection", "").lower() == "close"
                                conn_hdr = "Connection: close" if close_conn else "Connection: keep-alive"
                                parsed = urllib.parse.urlsplit(target)
                                params = urllib.parse.parse_qs(parsed.query)
                                if parsed.path == "/small":
                                    sock.sendall(
                                        f"HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n"
                                        f"Content-Length: {len(small_body)}\r\n{conn_hdr}\r\n\r\n".encode()
                                        + small_body
                                    )
                                elif parsed.path == "/stream":
                                    total = int(params.get("bytes", [str(16 << 20)])[0])
                                    sock.sendall(
                                        f"HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\n"
                                        f"Content-Length: {total}\r\n{conn_hdr}\r\n\r\n".encode()
                                    )
                                    remaining = total
                                    mv = memoryview(bench_chunk)
                                    while remaining > 0:
                                        send_n = min(remaining, len(bench_chunk))
                                        sock.sendall(mv[:send_n])
                                        remaining -= send_n
                                elif parsed.path == "/hold":
                                    ms = int(params.get("ms", ["300"])[0])
                                    time.sleep(ms / 1000.0)
                                    sock.sendall(
                                        f"HTTP/1.1 200 OK\r\nContent-Length: 2\r\n{conn_hdr}\r\n\r\nok".encode()
                                    )
                                elif parsed.path == "/drip":
                                    count = int(params.get("count", ["12"])[0])
                                    interval_ms = int(params.get("interval_ms", ["1000"])[0])
                                    sock.sendall(
                                        f"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n{conn_hdr}\r\n\r\n".encode()
                                    )
                                    for idx in range(count):
                                        sock.sendall(b"a\r\n0123456789\r\n")
                                        if idx + 1 < count:
                                            time.sleep(interval_ms / 1000.0)
                                    sock.sendall(b"0\r\n\r\n")
                                else:
                                    sock.sendall(
                                        f"HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n{conn_hdr}\r\n\r\n".encode()
                                    )
                                if close_conn:
                                    return
                        except OSError:
                            return

                class FastTCPServer(socketserver.ThreadingTCPServer):
                    allow_reuse_address = True
                    daemon_threads = True

                class FastUnixServer(socketserver.ThreadingUnixStreamServer):
                    daemon_threads = True

                tcp_backend = FastTCPServer(("127.0.0.1", 0), BenchHandler)
                tcp_port = tcp_backend.server_address[1]
                snapshot = json.loads(active["payload_json"])
                routes = snapshot["snapshot"]["routes"]
                direct_origin = f"http://127.0.0.1:{tcp_port}"
                routes[:] = [route(direct_origin, 21, "direct.edge.test") if item["id"] == 21 else item for item in routes]
                active = dict(active, version="compute-benchmark-routes", release_sequence=active["release_sequence"] + 1)
                snapshot["snapshot"]["version"] = active["version"]
                snapshot["snapshot"]["release_sequence"] = active["release_sequence"]
                active["payload_json"] = json.dumps(snapshot)
                active["payload_checksum"] = hashlib.sha256(active["payload_json"].encode()).hexdigest()
                for node in (a, b, c):
                    node.active = active

                threading.Thread(target=tcp_backend.serve_forever, daemon=True).start()
                cleanup.callback(tcp_backend.server_close)
                cleanup.callback(tcp_backend.shutdown)

                sock_path = root / "bench-compute.sock"
                unix_backend = FastUnixServer(str(sock_path), BenchHandler)
                threading.Thread(target=unix_backend.serve_forever, daemon=True).start()
                cleanup.callback(unix_backend.server_close)
                cleanup.callback(unix_backend.shutdown)

                sign_key, intent = root / "bench-sign.pem", root / "bench-grant.txt"
                subprocess.run(["openssl", "genpkey", "-algorithm", "ED25519", "-out", str(sign_key)], check=True)
                public_key = subprocess.check_output(
                    ["openssl", "pkey", "-in", str(sign_key), "-pubout", "-outform", "DER"])[-32:]
                expires = int(time.time()) + 100

                def bench_grant(deployment_id, caller, exp=None):
                    return sign_compute_grant(
                        sign_key, 3, deployment_id, caller, exp or (int(time.time()) + 100), intent, keyform="PEM"
                    )

                def proc_cpu(pid):
                    p = Path(f"/proc/{pid}/stat")
                    if not p.exists():
                        return None
                    fields = p.read_text().rsplit(")", 1)[1].split()
                    return (int(fields[11]) + int(fields[12])) / os.sysconf("SC_CLK_TCK")

                def pct(samples, frac):
                    return sorted(samples)[max(0, math.ceil(len(samples) * frac) - 1)]

                def wrap_tls(port, host, timeout=15):
                    ctx = ssl._create_unverified_context()
                    raw = socket.create_connection(("127.0.0.1", port), timeout)
                    raw.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
                    return ctx.wrap_socket(raw, server_hostname=host)

                def open_tls_conn(port, host, timeout=15):
                    ctx = ssl._create_unverified_context()
                    conn = http.client.HTTPSConnection(host, port, timeout=timeout, context=ctx)
                    conn.sock = wrap_tls(port, host, timeout=timeout)
                    return conn

                def run_bench(name, port, host, path, *, concurrency, count, warmup=8, extra_headers=(), expect_status=None, timeout=15):
                    conns = [open_tls_conn(port, host, timeout=timeout) for _ in range(concurrency)]
                    try:
                        def one(conn, req_path):
                            t0 = time.perf_counter()
                            try:
                                conn.request("GET", req_path, headers={"Host": host, **dict(extra_headers)})
                                resp = conn.getresponse()
                                first = resp.read(1)
                                ttfb = (time.perf_counter() - t0) * 1000.0
                                nbytes = len(first)
                                while chunk := resp.read(65536):
                                    nbytes += len(chunk)
                                elapsed = (time.perf_counter() - t0) * 1000.0
                                return resp.status, ttfb, elapsed, nbytes, None
                            except Exception as exc:
                                elapsed = (time.perf_counter() - t0) * 1000.0
                                try:
                                    conn.close()
                                except Exception:
                                    pass
                                conn.sock = wrap_tls(port, host, timeout=timeout)
                                return 0, elapsed, elapsed, 0, repr(exc)

                        # Warmup
                        for i in range(warmup):
                            st, _, _, _, err = one(conns[i % concurrency], path(i) if callable(path) else path)
                            if expect_status is not None:
                                assert st == expect_status, (name, "warmup", st, err)

                        cpu_a0, cpu_b0 = proc_cpu(a_edge.pid), proc_cpu(b_edge.pid)
                        wall0 = time.perf_counter()
                        per_worker = [count // concurrency + (1 if i < count % concurrency else 0) for i in range(concurrency)]
                        idx_lock = threading.Lock()
                        next_idx = [0]

                        def worker_fn(conn, n):
                            out = []
                            for _ in range(n):
                                with idx_lock:
                                    cur = next_idx[0]
                                    next_idx[0] += 1
                                req_path = path(cur) if callable(path) else path
                                out.append(one(conn, req_path))
                            return out

                        with ThreadPoolExecutor(max_workers=concurrency) as pool:
                            results = [r for sub in pool.map(worker_fn, conns, per_worker) for r in sub]
                        wall_s = time.perf_counter() - wall0
                        cpu_a1, cpu_b1 = proc_cpu(a_edge.pid), proc_cpu(b_edge.pid)
                        ok_rows = [r for r in results if 200 <= r[0] < 300]
                        err_rows = [r for r in results if not (200 <= r[0] < 300)]
                        total_bytes = sum(r[3] for r in ok_rows)
                        rec = {
                            "mode": name,
                            "concurrency": concurrency,
                            "requests": len(results),
                            "ok": len(ok_rows),
                            "errors": len(err_rows),
                            "error_rate": round(len(err_rows) / len(results), 4) if results else 0.0,
                            "total_bytes": total_bytes,
                            "wall_s": round(wall_s, 4),
                            "throughput_mib_s": round((total_bytes / (1 << 20)) / wall_s, 2) if wall_s > 0 else 0.0,
                        }
                        if ok_rows:
                            ttfbs = [r[1] for r in ok_rows]
                            totals = [r[2] for r in ok_rows]
                            rec["ttfb_p50_ms"] = round(pct(ttfbs, 0.50), 3)
                            rec["ttfb_p95_ms"] = round(pct(ttfbs, 0.95), 3)
                            rec["ttfb_p99_ms"] = round(pct(ttfbs, 0.99), 3)
                            rec["complete_p50_ms"] = round(pct(totals, 0.50), 3)
                            rec["complete_p95_ms"] = round(pct(totals, 0.95), 3)
                        if cpu_a0 is not None and cpu_a1 is not None:
                            rec["edge_a_cpu_s"] = round(cpu_a1 - cpu_a0, 4)
                        if cpu_b0 is not None and cpu_b1 is not None:
                            rec["edge_b_cpu_s"] = round(cpu_b1 - cpu_b0, 4)
                        if err_rows:
                            rec["error_samples"] = [(r[0], r[4]) for r in err_rows[:5]]
                        print(json.dumps(rec), flush=True)
                        if expect_status is not None and not name.startswith("_probe_"):
                            assert all(row[0] == expect_status for row in results), (name, rec)
                        return rec
                    finally:
                        for c_item in conns:
                            try:
                                c_item.close()
                            except Exception:
                                pass

                # Phase 0: Pages Cold Origin and Local Hot on B BEFORE connecting Mesh (zero interference).
                def pages_burst(name, port, start_block, batches, concurrency):
                    conns = [open_tls_conn(port, "pages.edge.test", timeout=10) for _ in range(concurrency)]
                    try:
                        cpu_a0, cpu_b0 = proc_cpu(a_edge.pid), proc_cpu(b_edge.pid)
                        before_reads = (len(spans(a)), len(spans(b)))
                        wall0 = time.perf_counter()
                        samples = []
                        with ThreadPoolExecutor(max_workers=concurrency) as pool:
                            for batch in range(batches // concurrency):
                                barrier = threading.Barrier(concurrency)
                                def one(idx):
                                    b_idx = start_block + batch * concurrency + idx
                                    begin_off = b_idx * 4 * OFPD_BLOCK
                                    end_off = begin_off + 4 * OFPD_BLOCK - 1
                                    conn = conns[idx]
                                    barrier.wait(5)
                                    t0 = time.perf_counter()
                                    conn.request("GET", "/asset.bin", headers={
                                        "Host": "pages.edge.test", "Authorization": basic,
                                        "Range": f"bytes={begin_off}-{end_off}",
                                    })
                                    resp = conn.getresponse()
                                    first = resp.read(1)
                                    ttfb = (time.perf_counter() - t0) * 1000.0
                                    payload = first + resp.read()
                                    elapsed = (time.perf_counter() - t0) * 1000.0
                                    assert resp.status == 206 and len(payload) == 4 * OFPD_BLOCK, (name, resp.status, len(payload))
                                    return ttfb, elapsed, len(payload)
                                samples.extend(pool.map(one, range(concurrency)))
                        wall_s = time.perf_counter() - wall0
                        cpu_a1, cpu_b1 = proc_cpu(a_edge.pid), proc_cpu(b_edge.pid)
                        reads_a = spans(a)[before_reads[0]:]
                        reads_b = spans(b)[before_reads[1]:]
                        total_bytes = sum(s[2] for s in samples)
                        rec = {
                            "mode": name,
                            "concurrency": concurrency,
                            "requests": len(samples),
                            "first_batch_ttfb_p50_ms": round(pct([s[0] for s in samples[:concurrency]], 0.50), 3),
                            "ttfb_p50_ms": round(pct([s[0] for s in samples], 0.50), 3),
                            "ttfb_p95_ms": round(pct([s[0] for s in samples], 0.95), 3),
                            "complete_p50_ms": round(pct([s[1] for s in samples], 0.50), 3),
                            "complete_p95_ms": round(pct([s[1] for s in samples], 0.95), 3),
                            "throughput_mib_s": round((total_bytes / (1 << 20)) / wall_s, 2) if wall_s > 0 else 0.0,
                            "origin_reads_a": len(reads_a),
                            "origin_body_bytes_a": sum(e - s + 1 for s, e in reads_a),
                            "origin_reads_b": len(reads_b),
                            "origin_body_bytes_b": sum(e - s + 1 for s, e in reads_b),
                        }
                        if cpu_a0 is not None and cpu_a1 is not None:
                            rec["edge_a_cpu_s"] = round(cpu_a1 - cpu_a0, 4)
                        if cpu_b0 is not None and cpu_b1 is not None:
                            rec["edge_b_cpu_s"] = round(cpu_b1 - cpu_b0, 4)
                        print(json.dumps(rec), flush=True)
                        return rec
                    finally:
                        for c_item in conns:
                            c_item.close()

                # Warm OFPD root on B with tail block (128), then run cold origin + local hot on B.
                assert wait_for(lambda: request(b_port, 128 * OFPD_BLOCK, 128 * OFPD_BLOCK) == (206, body[128 * OFPD_BLOCK:128 * OFPD_BLOCK + 1]))
                assert wait_for(lambda: request(a_port, 128 * OFPD_BLOCK, 128 * OFPD_BLOCK) == (206, body[128 * OFPD_BLOCK:128 * OFPD_BLOCK + 1]))
                a.ofpd_reads.clear()
                b.ofpd_reads.clear()
                pages_burst("pages_cold_origin_c1", b_port, 0, 16, 1)
                pages_burst("pages_cold_origin_c4", b_port, 16, 16, 4)
                pages_burst("pages_local_hot_c1", b_port, 0, 16, 1)
                pages_burst("pages_local_hot_c4", b_port, 16, 16, 4)

                # Connect A <-> B first for clean 1-hop Pages remote_hot (no cold peer C noise).
                a_peer, b_peer = advertise(a), advertise(b)
                a.ofc_neighbors, b.ofc_neighbors = [b_peer], [a_peer]
                wait_for(lambda: b.node_id in latest_links(a) and a.node_id in latest_links(b), seconds=20)
                edge_ab = graph_edge(a, b, a_peer, b_peer, three_hop=True, compute=True)
                for node in (a, b):
                    node.ofc_graph_revision = "three-hop.v1"
                    node.ofc_graph = [edge_ab]
                wait_for_graph(1, logs[:2])
                assert wait_for(lambda: request(a_port, 128 * OFPD_BLOCK, 128 * OFPD_BLOCK) == (206, body[128 * OFPD_BLOCK:128 * OFPD_BLOCK + 1]))
                a.ofpd_reads.clear()
                b.ofpd_reads.clear()

                # Pages remote hot 1-hop from A (A has 0 local blocks in 0..31, B has all 0..31 cached!).
                pages_burst("pages_remote_hot_1hop_c1", a_port, 0, 16, 1)
                pages_burst("pages_remote_hot_1hop_c4", a_port, 16, 16, 4)

                # Now add C to form A <-> B <-> C triangle for Compute 1-hop / 2-hop benchmarks.
                c_peer = advertise(c)
                a.ofc_neighbors, b.ofc_neighbors, c.ofc_neighbors = [b_peer, c_peer], [a_peer, c_peer], [a_peer, b_peer]
                edge_ac = graph_edge(a, c, a_peer, c_peer, three_hop=True, compute=True)
                edge_bc = graph_edge(b, c, b_peer, c_peer, three_hop=True, compute=True)
                applied_tri = [log.read_text().count("Edge mesh link graph applied") for log in logs]
                for node in (a, b, c):
                    node.ofc_graph_revision = "three-hop.v1"
                    node.ofc_graph = [dict(e, valid_until_unix=int(time.time()) + 25) for e in (edge_ab, edge_ac, edge_bc)]
                wait_for(lambda: all(log.read_text().count("Edge mesh link graph applied") > count
                                     for log, count in zip(logs, applied_tri)))

                # Configure Compute routes for deterministic direct, local_unix, and 1-hop Mesh.
                rel_mesh = dict(project_id=1, region_id=7, deployment_id=9, release_sequence=1, rolling=True)
                rel_local = dict(project_id=3, region_id=7, deployment_id=11, release_sequence=1, rolling=True)

                def publish_compute_routes():
                    exp = int(time.time()) + 100
                    a.compute_routes = dict(
                        compute_releases=[rel_mesh],
                        compute_routes=[
                            dict(rel_mesh, replicas=[dict(node_id=3, deployment_id=2, paths=[
                                dict(kind="ofc", ofc_peers=[b.node_id], expires_at=exp, grant=bench_grant(2, 1, exp))
                            ])]),
                        ],
                    )
                    b.compute_routes = dict(
                        compute_releases=[rel_mesh, rel_local],
                        compute_routes=[
                            dict(rel_mesh, replicas=[dict(node_id=3, deployment_id=2, paths=[
                                dict(kind="local_unix", socket_path=str(sock_path), ofc_key=wire_b64(public_key),
                                     ofc_ready_until=exp, expires_at=exp, grant=bench_grant(2, 2, exp))
                            ])]),
                            dict(rel_local, replicas=[dict(node_id=3, deployment_id=2, paths=[
                                dict(kind="local_unix", socket_path=str(sock_path), ofc_key=wire_b64(public_key),
                                     ofc_ready_until=exp, expires_at=exp, grant=bench_grant(2, 2, exp))
                            ])]),
                        ],
                    )

                def refresh_graph(edges):
                    now_ts = int(time.time()) + 25
                    fresh = [dict(e, valid_until_unix=now_ts) for e in edges]
                    for node in (a, b, c):
                        node.ofc_graph = fresh

                publish_compute_routes()
                # Wait until routes are live.
                wait_for(lambda: run_bench("_probe_direct", a_port, "direct.edge.test", "/small", concurrency=1, count=1, warmup=0, expect_status=200)["ok"] == 1)
                wait_for(lambda: run_bench("_probe_mesh", a_port, "compute.edge.test", "/small", concurrency=1, count=1, warmup=0, expect_status=200)["ok"] == 1)
                wait_for(lambda: run_bench("_probe_local", b_port, "local.edge.test", "/small", concurrency=1, count=1, warmup=0, expect_status=200)["ok"] == 1)

                # Small response benchmarks (c=1, c=4)
                publish_compute_routes()
                refresh_graph([edge_ab, edge_ac, edge_bc])
                d_s1 = run_bench("compute_direct_small_c1", a_port, "direct.edge.test", "/small", concurrency=1, count=200, warmup=20, expect_status=200)
                m_s1 = run_bench("compute_mesh_1hop_small_c1", a_port, "compute.edge.test", "/small", concurrency=1, count=200, warmup=20, expect_status=200)
                l_s1 = run_bench("compute_local_unix_small_c1", b_port, "local.edge.test", "/small", concurrency=1, count=200, warmup=20, expect_status=200)
                d_s4 = run_bench("compute_direct_small_c4", a_port, "direct.edge.test", "/small", concurrency=4, count=200, warmup=20, expect_status=200)
                m_s4 = run_bench("compute_mesh_1hop_small_c4", a_port, "compute.edge.test", "/small", concurrency=4, count=200, warmup=20, expect_status=200)
                l_s4 = run_bench("compute_local_unix_small_c4", b_port, "local.edge.test", "/small", concurrency=4, count=200, warmup=20, expect_status=200)

                # Streaming benchmarks (16 MiB, c=1 and c=4)
                refresh_graph([edge_ab, edge_ac, edge_bc])
                stream_path = f"/stream?bytes={16 << 20}"
                d_t1 = run_bench("compute_direct_stream16m_c1", a_port, "direct.edge.test", stream_path, concurrency=1, count=8, warmup=2, expect_status=200)
                m_t1 = run_bench("compute_mesh_1hop_stream16m_c1", a_port, "compute.edge.test", stream_path, concurrency=1, count=8, warmup=2, expect_status=200)
                d_t4 = run_bench("compute_direct_stream16m_c4", a_port, "direct.edge.test", stream_path, concurrency=4, count=16, warmup=4, expect_status=200)
                m_t4 = run_bench("compute_mesh_1hop_stream16m_c4", a_port, "compute.edge.test", stream_path, concurrency=4, count=16, warmup=4, expect_status=200)

                # 2-hop Mesh comparison (cut A<->B, keep A<->C and B<->C)
                a.ofc_neighbors, b.ofc_neighbors = [c_peer], [c_peer]
                refresh_graph([edge_ac, edge_bc])
                wait_for_graph(2)
                wait_for(lambda: b.node_id not in latest_links(a) and a.node_id not in latest_links(b), seconds=20)
                m2_s1 = run_bench("compute_mesh_2hop_small_c1", a_port, "compute.edge.test", "/small", concurrency=1, count=200, warmup=20, expect_status=200)
                refresh_graph([edge_ac, edge_bc])
                m2_t1 = run_bench("compute_mesh_2hop_stream16m_c1", a_port, "compute.edge.test", stream_path, concurrency=1, count=8, warmup=2, expect_status=200)

                # Restore 1-hop A<->B for boundary proofs (>4 concurrency & >10s duration)
                a.ofc_neighbors, b.ofc_neighbors = [b_peer, c_peer], [a_peer, c_peer]
                wait_for(lambda: b.node_id in latest_links(a) and a.node_id in latest_links(b), seconds=20)
                cid_ab = latest_links(a)[b.node_id]
                assert cid_ab == latest_links(b)[a.node_id]
                edge_ab_restored = dict(edge_ab, connection_id=cid_ab)
                applied = [log.read_text().count("Edge mesh link graph applied") for log in logs]
                refresh_graph([edge_ab_restored, edge_ac, edge_bc])
                wait_for(lambda: all(log.read_text().count("Edge mesh link graph applied") > count
                                     for log, count in zip(logs, applied)))

                # Boundary 1: Concurrency > 4 (c=6 and c=8 simultaneous /hold?ms=350)
                run_bench("boundary_direct_hold350ms_c6", a_port, "direct.edge.test", "/hold?ms=350", concurrency=6, count=6, warmup=0, expect_status=200)
                run_bench("boundary_mesh_hold350ms_c6", a_port, "compute.edge.test", "/hold?ms=350", concurrency=6, count=6, warmup=0, expect_status=200)
                run_bench("boundary_mesh_hold350ms_c8", a_port, "compute.edge.test", "/hold?ms=350", concurrency=8, count=8, warmup=0, expect_status=200)

                # Boundary 2: Long response > 10s (/drip?count=12&interval_ms=1000) & > 9s TTFB (/hold?ms=9500)
                publish_compute_routes()
                refresh_graph([edge_ab_restored, edge_ac, edge_bc])
                run_bench("boundary_direct_drip12s_c1", a_port, "direct.edge.test", "/drip?count=12&interval_ms=1000", concurrency=1, count=1, warmup=0, timeout=20, expect_status=200)
                refresh_graph([edge_ab_restored, edge_ac, edge_bc])
                run_bench("boundary_mesh_drip12s_c1", a_port, "compute.edge.test", "/drip?count=12&interval_ms=1000", concurrency=1, count=1, warmup=0, timeout=20, expect_status=200)
                refresh_graph([edge_ab_restored, edge_ac, edge_bc])
                run_bench("boundary_direct_ttfb9500ms_c1", a_port, "direct.edge.test", "/hold?ms=9500", concurrency=1, count=1, warmup=0, timeout=20)
                refresh_graph([edge_ab_restored, edge_ac, edge_bc])
                run_bench("boundary_mesh_ttfb9500ms_c1", a_port, "compute.edge.test", "/hold?ms=9500", concurrency=1, count=1, warmup=0, timeout=20)

                # Optional Part 3: Real WASI openflare-compute comparison (same WASI package over local_unix, edge_ingress, Mesh)
                if compute_benchmark:
                    compute_binary, package_path = compute_benchmark
                    work, wasi_sock, wasi_sign_key, wasi_call_key, _ = start_wasi_ingress_worker(
                        b, compute_binary, package_path,
                        token="compute-bench-wasi", compute_node_id=4, project_id=4, tag="bench",
                        host_fingerprint="wasi-bench-host", extra_args=("--concurrency", "8"),
                    )

                    def wasi_grant(caller):
                        exp = int(time.time()) + 100
                        return exp, sign_compute_grant(wasi_sign_key, 4, 2, caller, exp, work / f"intent-{caller}")

                    rel_wasi = dict(project_id=4, region_id=7, deployment_id=12, release_sequence=1, rolling=True)
                    # Mode A: WASI local_unix on B vs 1-hop Mesh -> B -> local_unix
                    w_exp_b, w_g_b = wasi_grant(2)
                    w_exp_a, w_g_a = wasi_grant(1)
                    b.compute_routes = dict(compute_releases=[rel_wasi], compute_routes=[
                        dict(rel_wasi, replicas=[dict(node_id=4, deployment_id=2, paths=[
                            dict(kind="local_unix", socket_path=str(wasi_sock), ofc_key=wire_b64(wasi_call_key),
                                 ofc_ready_until=w_exp_b, expires_at=w_exp_b, grant=w_g_b)
                        ])])])
                    a.compute_routes = dict(compute_releases=[rel_wasi], compute_routes=[
                        dict(rel_wasi, replicas=[dict(node_id=4, deployment_id=2, paths=[
                            dict(kind="ofc", ofc_peers=[b.node_id], expires_at=w_exp_a, grant=w_g_a)
                        ])])])
                    wait_for(lambda: run_bench("_probe_wasi_local", b_port, "wasi.edge.test", "/", concurrency=1, count=1, warmup=0, expect_status=200)["ok"] == 1)
                    refresh_graph([edge_ab_restored, edge_ac, edge_bc])
                    wait_for(lambda: run_bench("_probe_wasi_mesh", a_port, "wasi.edge.test", "/", concurrency=1, count=1, warmup=0, expect_status=200)["ok"] == 1)
                    run_bench("wasi_local_unix_small_c1", b_port, "wasi.edge.test", "/", concurrency=1, count=100, warmup=10, expect_status=200)
                    run_bench("wasi_mesh_1hop_unix_small_c1", a_port, "wasi.edge.test", "/", concurrency=1, count=100, warmup=10, expect_status=200)
                    run_bench("wasi_local_unix_small_c4", b_port, "wasi.edge.test", "/", concurrency=4, count=100, warmup=10, expect_status=200)
                    run_bench("wasi_mesh_1hop_unix_small_c4", a_port, "wasi.edge.test", "/", concurrency=4, count=100, warmup=10, expect_status=200)
                    run_bench("wasi_local_unix_stream1m_c1", b_port, "wasi.edge.test", "/stream?kb=1024", concurrency=1, count=16, warmup=2, expect_status=200)
                    run_bench("wasi_mesh_1hop_unix_stream1m_c1", a_port, "wasi.edge.test", "/stream?kb=1024", concurrency=1, count=16, warmup=2, expect_status=200)

                    # Mode B: WASI edge_ingress on B vs 1-hop Mesh -> B -> edge_ingress
                    w_exp_b2, w_g_b2 = wasi_grant(2)
                    b.compute_routes = dict(compute_releases=[rel_wasi], compute_routes=[
                        dict(rel_wasi, replicas=[dict(node_id=4, deployment_id=2, paths=[
                            dict(kind="edge_ingress", expires_at=w_exp_b2, grant=w_g_b2)
                        ])])])
                    refresh_graph([edge_ab_restored, edge_ac, edge_bc])
                    wait_for(lambda: run_bench("_probe_wasi_ing", b_port, "wasi.edge.test", "/", concurrency=1, count=1, warmup=0, expect_status=200)["ok"] == 1)
                    run_bench("wasi_edge_ingress_small_c1", b_port, "wasi.edge.test", "/", concurrency=1, count=100, warmup=10, expect_status=200)
                    run_bench("wasi_mesh_1hop_ingress_small_c1", a_port, "wasi.edge.test", "/", concurrency=1, count=100, warmup=10, expect_status=200)
                    run_bench("wasi_edge_ingress_stream1m_c1", b_port, "wasi.edge.test", "/stream?kb=1024", concurrency=1, count=16, warmup=2, expect_status=200)
                    run_bench("wasi_mesh_1hop_ingress_stream1m_c1", a_port, "wasi.edge.test", "/stream?kb=1024", concurrency=1, count=16, warmup=2, expect_status=200)

                summary = {
                    "small_c1_p95_delta_ms": round(m_s1["ttfb_p95_ms"] - d_s1["ttfb_p95_ms"], 3),
                    "small_c4_p95_delta_ms": round(m_s4["ttfb_p95_ms"] - d_s4["ttfb_p95_ms"], 3),
                    "stream16m_c1_ratio": round(m_t1["throughput_mib_s"] / d_t1["throughput_mib_s"], 4) if d_t1["throughput_mib_s"] else 0.0,
                    "stream16m_c4_ratio": round(m_t4["throughput_mib_s"] / d_t4["throughput_mib_s"], 4) if d_t4["throughput_mib_s"] else 0.0,
                    "small_2hop_c1_p95_delta_ms": round(m2_s1["ttfb_p95_ms"] - d_s1["ttfb_p95_ms"], 3),
                    "stream16m_2hop_c1_ratio": round(m2_t1["throughput_mib_s"] / d_t1["throughput_mib_s"], 4) if d_t1["throughput_mib_s"] else 0.0,
                }
                print(json.dumps({"summary": summary}), flush=True)
                print("5B Compute + Pages benchmark completed")
                return
            if compute_mesh:
                calls = []

                class Executor(Controller):
                    def do_POST(self):
                        body = self.rfile.read(int(self.headers["Content-Length"]))
                        assert self.headers["X-OpenFlare-Compute-Deployment"] == "2"
                        calls.append((self.path, self.headers["X-OpenFlare-Compute-Grant"], body))
                        if self.path == "/drop":
                            self.close_connection = True
                            return
                        self.answer(body)

                socket_path = root / "compute.sock"
                executor = socketserver.ThreadingUnixStreamServer(str(socket_path), Executor)
                threading.Thread(target=executor.serve_forever, daemon=True).start()
                cleanup.callback(executor.server_close)
                cleanup.callback(executor.shutdown)
                sign_key, intent = root / "sign.pem", root / "grant.txt"
                subprocess.run(["openssl", "genpkey", "-algorithm", "ED25519", "-out", str(sign_key)], check=True)
                public_key = subprocess.check_output(
                    ["openssl", "pkey", "-in", str(sign_key), "-pubout", "-outform", "DER"])[-32:]
                expires = int(time.time()) + 25

                def wire_bytes(data):
                    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()

                def grant(caller):
                    value = f"of-compute-direct-v1:3:2:{caller}:{expires}"
                    intent.write_text(value)
                    signature = subprocess.check_output(
                        ["openssl", "pkeyutl", "-sign", "-inkey", str(sign_key), "-rawin", "-in", str(intent)])
                    return f"{value}.{wire_bytes(signature)}"

                def routes(*paths):
                    release = dict(project_id=1, region_id=7, deployment_id=9, release_sequence=1, rolling=True)
                    return dict(compute_releases=[release], compute_routes=[
                        dict(release, replicas=[dict(node_id=3, deployment_id=2, paths=paths)])] if paths else [])

                def call(port, path="/echo?q=1"):
                    client = http.client.HTTPSConnection("127.0.0.1", port, timeout=4,
                                                        context=ssl._create_unverified_context())
                    with socket.create_connection(("127.0.0.1", port), 4) as raw:
                        client.sock = client._context.wrap_socket(raw, server_hostname="compute.edge.test")
                        client.request("POST", path, b"hello", headers={"Host": "compute.edge.test"})
                        response = client.getresponse()
                        return response.status, response.read()

                a.compute_routes = routes()
                b.compute_routes = routes(dict(kind="local_unix", socket_path=str(socket_path),
                                               ofc_key=wire_bytes(public_key), ofc_ready_until=expires,
                                               expires_at=expires, grant=grant(2)))
                assert wait_for(lambda: call(b_port) == (200, b"hello"))
                assert wait_for(lambda: call(a_port)[0] == 503)
                a_peer, b_peer = advertise(a), advertise(b)
                a.ofc_neighbors, b.ofc_neighbors = [b_peer], [a_peer]
                graph = [graph_edge(a, b, a_peer, b_peer, three_hop=True, compute=True)]
                for node in (a, b):
                    node.ofc_graph_revision, node.ofc_graph = "three-hop.v1", graph
                call_grant = grant(1)
                mesh_path = dict(kind="ofc", ofc_peers=[b.node_id], expires_at=expires, grant=call_grant)
                backup = dict(kind="local_unix", socket_path=str(socket_path),
                              expires_at=expires, grant=call_grant, priority=5)
                a.compute_routes = routes(mesh_path, backup)
                wait_for_graph(1)
                before = len(calls)
                assert call(a_port) == (200, b"hello")
                assert calls[before:] == [("/echo?q=1", call_grant, b"hello")]
                b.ofc_graph = []
                wait_for_graph(0, logs[1:])
                assert call(a_port) == (200, b"hello")
                assert calls[before + 1:] == [("/echo?q=1", call_grant, b"hello")]
                wait_for(lambda: "Edge mesh route link expired" in logs[1].read_text())

                assert call(a_port, "/drop")[0] >= 500
                assert calls[before + 2:] == [("/drop", call_grant, b"hello")]
                a.compute_routes = routes(mesh_path)
                a.ofc_graph = []
                wait_for_graph(0, logs[:1])
                assert call(a_port)[0] == 503 and len(calls) == before + 3
                assert call(b_port) == (200, b"hello")
                print("Edge mesh Compute serves the replica version during rollout, honors link revocation, and does not replay POST")
                return
            if http_cache:
                a_peer, b_peer = advertise(a), advertise(b)
                a.ofc_neighbors, b.ofc_neighbors = [b_peer], [a_peer]
                wait_for(lambda: reported_link(a, b) & reported_link(b, a), seconds=20)

                def get(port, path, language="en", headers=(), on_first=None, status=200, method="GET"):
                    with socket.create_connection(("127.0.0.1", port), 4) as raw:
                        client = http.client.HTTPSConnection("127.0.0.1", port, timeout=4,
                                                             context=ssl._create_unverified_context())
                        client.sock = client._context.wrap_socket(raw, server_hostname="cache.edge.test")
                        try:
                            client.request(method, path, headers={"Host": "cache.edge.test", "Accept-Language": language, **dict(headers)})
                            response = client.getresponse()
                            assert response.status == status, response.status
                            first = on_first(response) if on_first is not None else b""
                            return first + response.read(), response.getheader("Age")
                        finally:
                            client.close()

                assert get(a_port, "/cached")[0] == b"en:1"
                local_value, local_age = get(a_port, "/cached")
                assert local_value == b"en:1" and int(local_age) >= 5
                value, age = get(b_port, "/cached")
                assert value == b"en:2" and int(age) >= 5
                assert get(b_port, "/cached")[0] == b"en:2"
                assert get(a_port, "/variant", "en")[0] == b"en:1"
                assert get(a_port, "/variant", "fr")[0] == b"fr:2"
                assert get(a_port, "/variant", "en")[0] == b"en:1"
                assert get(a_port, "/variant", "fr")[0] == b"fr:2"

                def release_origin(response):
                    first = response.read(1)
                    assert first == b"a"
                    origin.received_first.set()
                    return first

                payload, _ = get(a_port, "/stream-origin", on_first=release_origin)
                assert payload == b"a" * OFPD_BLOCK + b"b" * OFPD_BLOCK
                assert get(a_port, "/stream-origin")[0] == payload
                assert origin.calls["/stream-origin"] == 1
                assert get(b_port, "/cached", "fr")[0] == b"fr:3"
                assert get(b_port, "/cached", headers=(("Authorization", "fixture"),))[0] == b"en:4"

                assert get(a_port, "/private")[0] == b"en:1"
                assert get(b_port, "/private")[0] == b"en:2"
                assert get(a_port, "/old")[0] == b"en:1"
                assert get(a_port, "/old")[0] == b"en:2", "Age already exceeds s-maxage"
                assert get(b_port, "/old")[0] == b"en:3"

                assert get(a_port, "/must-validate")[0] == b"initial"
                get(a_port, "/must-validate", status=503)
                assert get(a_port, "/background-refresh")[0] == b"old"
                assert get(a_port, "/background-refresh")[0] == b"old"
                origin.refresh_allowed.set()
                wait_for(lambda: get(a_port, "/background-refresh")[0] == b"new")
                assert origin.calls["/background-refresh"] == 2
                assert get(a_port, "/revalidate")[0] == b"version"
                assert get(a_port, "/revalidate")[0] == b"version"
                version, age = get(a_port, "/revalidate")
                assert version == b"version" and int(age) < 5 and origin.calls["/revalidate"] == 2
                for path, status in (("/dynamic", 200), ("/redirect", 302), ("/fallback.css", 200)):
                    assert get(a_port, path, status=status)[0] == b"1"
                    assert get(a_port, path, status=status)[0] == b"2"
                assert get(a_port, "/asset.css")[0] == b"1"
                assert get(a_port, "/asset.css")[0] == b"1"
                assert get(a_port, "/unexpected-partial", status=206)[0] == b"1"
                assert get(a_port, "/unexpected-partial", status=206)[0] == b"2"

                no_store = (("Cache-Control", "no-store"),)
                no_cache = (("Cache-Control", "no-cache"),)
                assert get(a_port, "/request-directives", headers=no_store)[0] == b"en:1"
                assert get(a_port, "/request-directives", headers=no_cache)[0] == b"en:2"
                assert get(a_port, "/request-directives", headers=no_cache)[0] == b"en:3"

                only_cached = (("Cache-Control", "only-if-cached"),)
                get(a_port, "/cold", headers=only_cached, status=504)
                assert "/cold" not in origin.calls
                assert get(a_port, "/resource")[0] == b"old:en"
                assert get(a_port, "/resource", "fr")[0] == b"old:fr"
                assert get(a_port, "/resource", headers=only_cached)[0] == b"old:en"
                get(b_port, "/resource", headers=only_cached, status=504)
                assert get(b_port, "/resource", "fr")[0] == b"old:fr"
                assert get(a_port, "/resource", method="POST")[0] == b"updated"
                assert get(a_port, "/resource")[0] == b"new:en"
                assert get(b_port, "/resource", "fr")[0] == b"old:fr"
                assert get(a_port, "/resource", "fr")[0] == b"new:fr"

                def expect_updated_vary(response):
                    assert response.getheader("Vary") == "Accept-Encoding"
                    return b""

                assert get(a_port, "/changed-vary")[0] == b"saved"
                assert get(a_port, "/changed-vary", on_first=expect_updated_vary)[0] == b"saved"
                assert get(a_port, "/changed-vary", on_first=expect_updated_vary)[0] == b"replacement"
                assert origin.calls["/changed-vary"] == 3

                assert get(a_port, "/route-revision")[0] == b"en:1"
                changed = json.loads(active["payload_json"])
                changed["snapshot"]["routes"][0]["origin_host"] = "unrelated.example"
                payload = json.dumps(changed)
                a.active = {**active, "version": "pingora-fixture-2", "release_sequence": 2,
                            "payload_json": payload, "payload_checksum": hashlib.sha256(payload.encode()).hexdigest()}
                wait_for(lambda: any(heartbeat.get("current_version") == a.active["version"]
                                     for heartbeat in a.heartbeats), seconds=20)
                assert get(a_port, "/route-revision")[0] == b"en:1"
                assert get(b_port, "/route-revision")[0] == b"en:2"
                print("OFC HTTP cache keeps variants and invalidation local with QUIC connected")
                return
            if three_hop or backbone:
                c, c_port, _ = start_node("fixture-c")
                d, d_port, _ = start_node("fixture-d")
                warm, untouched = 15 * OFPD_BLOCK, 15 * OFPD_BLOCK - 1
                for node, port in ((a, a_port), (b, b_port), (c, c_port), (d, d_port)):
                    assert wait_for(lambda: request(port, warm, warm) == (206, body[warm:warm + 1]))
                    node.ofpd_reads.clear()
                assert request(d_port, 0, 4 * OFPD_BLOCK - 1) == (206, body[:4 * OFPD_BLOCK])
                assert request(d_port, untouched, untouched) == (206, body[untouched:untouched + 1])
                a_peer, b_peer, c_peer, d_peer = map(advertise, (a, b, c, d))
                a.ofc_neighbors = [b_peer]
                b.ofc_neighbors = [a_peer] if backbone else [a_peer, c_peer]
                c.ofc_neighbors = [d_peer] if backbone else [b_peer, d_peer]
                d.ofc_neighbors = [c_peer]
                if backbone:
                    b.ofc_backbone, c.ofc_backbone = c_peer, b_peer
                graph = [graph_edge(a, b, a_peer, b_peer, three_hop=True, backbone_route=backbone),
                         graph_edge(b, c, b_peer, c_peer, three_hop=True, backbone=backbone, backbone_route=backbone),
                         graph_edge(c, d, c_peer, d_peer, three_hop=True, backbone_route=backbone)]
                for node in (a, b, c, d):
                    if backbone:
                        node.ofc_graph_revision = "backbone.v1"
                        node.ofc_graph = {"edges": graph, "sources": [d.node_id]}
                    else:
                        node.ofc_fill_owners = [d.node_id]
                        node.ofc_graph_revision = "three-hop.v1"
                        node.ofc_graph = graph
                wait_for_graph(3)
                if not backbone:
                    wait_for(lambda: all("OFC fill owner directory updated" in log.read_text() for log in logs))

                first, last = 2 * OFPD_BLOCK, 6 * OFPD_BLOCK - 1
                ready = threading.Barrier(8, timeout=4)

                def routed_read(_):
                    client = http.client.HTTPSConnection("127.0.0.1", a_port, timeout=4,
                                                         context=ssl._create_unverified_context())
                    with socket.create_connection(("127.0.0.1", a_port), 4) as tcp:
                        client.sock = client._context.wrap_socket(tcp, server_hostname="pages.edge.test")
                        try:
                            ready.wait()
                            client.request("GET", "/asset.bin", headers={
                                "Host": "pages.edge.test", "Authorization": basic,
                                "Range": f"bytes={first}-{last}",
                            })
                            response = client.getresponse()
                            return response.status, response.read()
                        finally:
                            client.close()

                with ThreadPoolExecutor(max_workers=8) as workers:
                    results = list(workers.map(routed_read, range(8)))
                assert results == [(206, body[first:last + 1])] * 8
                assert spans(a) == [(OFPD_HEADER + 4 * OFPD_BLOCK, OFPD_HEADER + last)], spans(a)
                for log in logs[1:3]:
                    wait_for(lambda: "OFC routed batch forwarded" in log.read_text())
                assert not spans(b) and not spans(c)

                # Revoke the cross-group neighbor, or disable the last link in the local graph.
                applied = [log.read_text().count("Edge mesh link graph applied") for log in logs]
                if backbone:
                    b.ofc_backbone = c.ofc_backbone = None
                for node in (a, b, c, d):
                    node.ofc_graph = ({"edges": [graph[0], graph[2]], "sources": []} if backbone
                                      else graph[:2] + [dict(graph[2], three_hop=False)])
                wait_for(lambda: all(log.read_text().count("Edge mesh link graph applied") > count
                                     for log, count in zip(logs, applied)))
                assert request(a_port, untouched, untouched) == (206, body[untouched:untouched + 1])
                assert spans(a)[-1] == (OFPD_HEADER + 14 * OFPD_BLOCK, OFPD_HEADER + untouched), spans(a)
                scope = "Cross-group" if backbone else "Three-hop"
                print(f"{scope} OFC received two cached blocks, sent one origin range and honored revocation")
                return
            if handover:
                c, _, _ = start_node("fixture-c")
                d, _, _ = start_node("fixture-d")
                e, e_port, _ = start_node("fixture-e")
                f, f_port, _ = start_node("fixture-f")
                old_offset, new_offset = 0, 15 * OFPD_BLOCK
                assert wait_for(lambda: request(e_port, old_offset, old_offset)
                                == (206, body[old_offset:old_offset + 1]))
                first, last = 4 * OFPD_BLOCK, 12 * OFPD_BLOCK - 1
                assert request(e_port, first, last) == (206, body[first:last + 1])
                assert wait_for(lambda: request(f_port, new_offset, new_offset)
                                == (206, body[new_offset:new_offset + 1]))
                a_peer, e_peer, f_peer = map(advertise, (a, e, f))
                old_peers = [advertise(node) for node in (b, c, d, e)]
                for node in (b, c, d, e):
                    node.ofc_neighbors = [a_peer]
                a.ofc_neighbors = old_peers
                wait_for(lambda: all(reported_link(a, node) & reported_link(node, a)
                                     for node in (b, c, d, e)), seconds=35)
                [old_link] = reported_link(a, e) & reported_link(e, a)
                a.ofc_graph = [dict(graph_edge(a, node, a_peer, peer),
                                    rtt_micros=1_000 if node is e else 40_000)
                               for node, peer in zip((b, c, d, e), old_peers)]
                wait_for_graph(4, [logs[0]])
                a.ofpd_block_data_before = path_offset
                a.ofc_topology = {"neighbors": old_peers, "staging": f_peer}
                f.ofc_topology = {"neighbors": [], "staging": a_peer}
                [staged] = wait_for(lambda: reported_link(a, f, staging=True)
                                    & reported_link(f, a, staging=True), seconds=30)
                assert request(a_port, old_offset, old_offset) == (206, body[old_offset:old_offset + 1])
                assert request(a_port, new_offset, new_offset)[0] >= 500
                assert not reported_link(a, f) and not reported_link(f, a)

                a.ofc_topology = {"neighbors": old_peers[:3] + [f_peer], "drain_link": old_link}
                f.ofc_topology = {"neighbors": [a_peer, e_peer]}
                e.ofc_topology = {"neighbors": [f_peer], "drain_link": old_link}
                wait_for(lambda: staged in reported_link(a, f) & reported_link(f, a), seconds=30)
                assert request(a_port, new_offset, new_offset) == (206, body[new_offset:new_offset + 1])
                assert not any(link["connection_id"] == old_link
                               for link in a.heartbeats[-1]["ofc_peer"]["links"])
                a.ofc_topology = {"neighbors": [f_peer]}
                graph = [graph_edge(a, f, a_peer, f_peer, adaptive=True, topology_graph=True),
                         graph_edge(e, f, e_peer, f_peer, topology_graph=True)]
                graph_logs = [logs[index] for index in (0, 4, 5)]
                a.ofpd_block_data_before = 0
                a.ofpd_reads.clear()
                for node in (a, e, f):
                    node.ofc_graph = [graph[0], dict(graph[1], topology_graph=False)]
                    node.ofc_graph_revision = "two-hop.v1"
                wait_for_graph(2, graph_logs)
                first, last = 4 * OFPD_BLOCK, 8 * OFPD_BLOCK - 1
                assert request(a_port, first, last) == (206, body[first:last + 1])
                assert spans(a) == [(OFPD_HEADER + first, OFPD_HEADER + last)], spans(a)

                applied = [log.read_text().count("Edge mesh link graph applied") for log in graph_logs]
                for node in (a, e, f):
                    node.ofc_graph = graph
                wait_for(lambda: all(log.read_text().count("Edge mesh link graph applied") > count
                                     for log, count in zip(graph_logs, applied)))
                # Only E holds blocks 10 and 11, so a working route via F avoids fetching them.
                a.ofpd_reads.clear()
                first, last = 10 * OFPD_BLOCK, 14 * OFPD_BLOCK - 1
                ready = threading.Barrier(8, timeout=4)

                def read_after_handover(_):
                    ready.wait()
                    return request(a_port, first, last)

                with ThreadPoolExecutor(max_workers=8) as workers:
                    results = list(workers.map(read_after_handover, range(8)))
                assert results == [(206, body[first:last + 1])] * 8
                assert spans(a) == [(OFPD_HEADER + 12 * OFPD_BLOCK, OFPD_HEADER + last)], spans(a)
                wait_for(lambda: "OFC routed batch forwarded" in logs[5].read_text())

                # The old graph loses its lease even though E still has these blocks.
                for node in (a, e, f):
                    node.ofc_graph = [dict(edge, valid_until_unix=int(time.time()) - 1) for edge in graph]
                time.sleep(0.6)  # Allow two fixture heartbeats.
                first, last = 8 * OFPD_BLOCK, 10 * OFPD_BLOCK - 1
                assert request(a_port, first, last) == (206, body[first:last + 1])
                assert spans(a)[-1] == (OFPD_HEADER + first, OFPD_HEADER + last), spans(a)
                print("OFC handover, mixed-version fallback, routed suffix refill and expiration passed")
                return
            if probe:
                c, c_port, _ = start_node("fixture-c")
                cold = 4 * OFPD_BLOCK
                assert wait_for(lambda: request(b_port, 0, 0) == (206, body[:1]))
                assert wait_for(lambda: request(c_port, cold, cold) == (206, body[cold:cold + 1]))
                a_peer, b_peer, c_peer = advertise(a), advertise(b), advertise(c)
                a.ofc_neighbors, b.ofc_neighbors = [b_peer], [a_peer]
                a.ofc_probe = c_peer
                [stable] = wait_for(lambda: reported_link(a, b) & reported_link(b, a), seconds=25)
                wait_for(lambda: "OFC peer connection failed" in logs[0].read_text(), seconds=20)
                assert not reported_link(a, c, probe=True)
                c.ofc_probe = a_peer
                wait_for(lambda: reported_link(a, c, probe=True) & reported_link(c, a, probe=True),
                         seconds=35)
                assert not reported_link(a, c) and not reported_link(c, a)
                assert request(a_port, cold, cold) == (206, body[cold:cold + 1])
                assert any(first <= OFPD_HEADER + cold <= last for first, last in spans(a)), spans(a)

                def has_latest_probe(node):
                    links = node.heartbeats[-1].get("ofc_peer", {}).get("links", [])
                    return any(link.get("probe") for link in links)

                a.ofc_probe = None
                wait_for(lambda: not has_latest_probe(a) and not has_latest_probe(c), seconds=30)
                a.ofpd_block_data_before = path_offset
                assert request(a_port, 0, 0) == (206, body[:1])
                assert reported_link(a, b) & reported_link(b, a) == {stable}
                print("OFC probe authorization, cache isolation and revocation passed")
                return
            if owner_fill:
                c, c_port, _ = start_node("fixture-c")
                last = len(body) - 1
                for port in (a_port, b_port, c_port):
                    assert wait_for(lambda: request(port, last, last) == (206, body[-1:]))
                a_neighbor = advertise(a)
                a.ofc_neighbors = [advertise(b), advertise(c)]
                b.ofc_neighbors = c.ofc_neighbors = [a_neighbor]
                for node in (a, b, c):
                    node.ofc_fill_owners = [a.node_id]
                    node.ofpd_reads.clear()
                wait_for(lambda: reported_link(a, b) & reported_link(b, a)
                         and reported_link(a, c) & reported_link(c, a))
                wait_for(lambda: all("OFC fill owner directory updated" in log.read_text() for log in logs))
                a.benchmark_origin_delay = 0.01
                end = 4 * OFPD_BLOCK
                ready = threading.Barrier(8, timeout=4)

                def request_cold(port):
                    context = ssl._create_unverified_context()
                    client = http.client.HTTPSConnection("127.0.0.1", port, timeout=4, context=context)
                    with socket.create_connection(("127.0.0.1", port), 4) as tcp:
                        client.sock = context.wrap_socket(tcp, server_hostname="pages.edge.test")
                        try:
                            ready.wait()
                            client.request("GET", "/asset.bin", headers={
                                "Host": "pages.edge.test", "Authorization": basic,
                                "Range": f"bytes=0-{end - 1}",
                            })
                            response = client.getresponse()
                            return response.status, response.read()
                        finally:
                            client.close()

                with ThreadPoolExecutor(max_workers=8) as pool:
                    results = list(pool.map(request_cold, [b_port, c_port] * 4))
                assert results == [(206, body[:end])] * 8, [status for status, _ in results]
                assert spans(a) == [(OFPD_HEADER, OFPD_HEADER + end - 1)], spans(a)
                assert not spans(b) and not spans(c), (spans(b), spans(c))
                print("OFC owner collapsed 8 cold requests on 2 nodes into one origin range", flush=True)

                # Stall the owner after one block. The entry resumes at the next block.
                a.benchmark_origin_delay = 0
                after = end + 4 * OFPD_BLOCK
                release_body = threading.Event()
                a.ofpd_gate = (OFPD_HEADER + end, release_body)
                try:
                    assert request(b_port, end, after - 1) == (206, body[end:after])
                finally:
                    release_body.set()
                    a.ofpd_gate = None
                assert spans(b) == [(OFPD_HEADER + end + OFPD_BLOCK, OFPD_HEADER + after - 1)], spans(b)

                # Different owner revisions cannot authorize an old owner to execute the fill.
                a.ofc_fill_owners = [b.node_id]
                wait_for(lambda: logs[0].read_text().count("OFC fill owner directory updated") == 2, seconds=20)
                a.benchmark_origin_delay = 0
                a.ofpd_reads.clear()
                c.ofpd_reads.clear()
                previous = after
                after += 4 * OFPD_BLOCK
                assert request(c_port, previous, after - 1) == (206, body[previous:after])
                assert not spans(a), spans(a)
                assert spans(c) == [(OFPD_HEADER + previous, OFPD_HEADER + after - 1)], spans(c)
                print("OFC owner timeout and owner revision mismatch fall back to origin", flush=True)
                return
            if origin_join:
                end = len(body) - 1
                for port in (a_port, b_port):
                    assert wait_for(lambda: request(port, end, end) == (206, body[-1:]))
                a.ofc_neighbors, b.ofc_neighbors = [advertise(b)], [advertise(a)]
                wait_for(lambda: reported_link(a, b) & reported_link(b, a))
                a.benchmark_origin_delay = 0
                a.ofpd_reads.clear()
                b.ofpd_reads.clear()
                started = threading.Event()
                ready = threading.Event()

                def hold_origin(first, _):
                    if first == OFPD_HEADER:
                        started.set()
                        time.sleep(0.012)

                a.observe_ofpd_read = hold_origin
                first_range = {"Authorization": basic, "Range": f"bytes=0-{OFPD_BLOCK - 1}"}
                with ThreadPoolExecutor(max_workers=2) as workers:
                    def join_pending():
                        # Complete the TLS handshake before A starts its cold read.
                        connection = http.client.HTTPSConnection("127.0.0.1", b_port, timeout=4,
                                                                context=ssl._create_unverified_context())
                        with socket.create_connection(("127.0.0.1", b_port), 4) as client:
                            connection.sock = connection._context.wrap_socket(client, server_hostname="pages.edge.test")
                            try:
                                ready.set()
                                assert started.wait(4)
                                connection.request("GET", "/asset.bin", headers=dict(first_range, Host="pages.edge.test"))
                                response = connection.getresponse()
                                return response.status, response.read()
                            finally:
                                connection.close()

                    joining = workers.submit(join_pending)
                    assert ready.wait(4)
                    a_result = request(a_port, 0, OFPD_BLOCK - 1)
                    assert a_result == joining.result() == (206, body[:OFPD_BLOCK])
                assert spans(a) == [(OFPD_HEADER, OFPD_HEADER + 4 * OFPD_BLOCK - 1)], spans(a)
                assert all(first >= OFPD_HEADER + OFPD_BLOCK for first, _ in spans(b)), spans(b)
                assert "OFPD joined in-flight OFC origin block" in logs[0].read_text()

                # The remaining uncached block is filled slowly enough that the joiner must bypass.
                begin = 4 * OFPD_BLOCK
                started.clear()
                ready.clear()
                first_range["Range"] = f"bytes={begin}-{begin + OFPD_BLOCK - 1}"

                def hold_slow_origin(first, _):
                    if first == OFPD_HEADER + begin:
                        started.set()
                        time.sleep(0.06)

                a.observe_ofpd_read = hold_slow_origin
                with ThreadPoolExecutor(max_workers=2) as workers:
                    joining = workers.submit(join_pending)
                    assert ready.wait(4)
                    a_result = request(a_port, begin, begin + OFPD_BLOCK - 1)
                    assert a_result == joining.result() == (206, body[begin:begin + OFPD_BLOCK])
                assert [(first, last) for first, last in spans(b) if first >= OFPD_HEADER + begin] == [
                    (OFPD_HEADER + begin, path_offset - OFPD_BLOCK - 1)
                ], spans(b)
                print("Regional OFC in-flight origin sharing passed")
                return
            if two_hop:
                c, c_port, _ = start_node("fixture-c")
                for node, port in ((a, a_port), (b, b_port), (c, c_port)):
                    first = 15 * OFPD_BLOCK if node != c else 0
                    last = first + (4 * OFPD_BLOCK if node == c else OFPD_BLOCK) - 1
                    assert wait_for(lambda: request(port, first, last) == (206, body[first:last + 1]))
                    node.ofpd_reads.clear()

                a_peer, b_peer, c_peer = map(advertise, (a, b, c))
                a.ofc_neighbors, b.ofc_neighbors, c.ofc_neighbors = [b_peer], [a_peer, c_peer], [b_peer]

                graph = [graph_edge(a, b, a_peer, b_peer), graph_edge(b, c, b_peer, c_peer)]
                for node in (a, b, c):
                    node.ofc_graph = graph
                    node.ofc_graph_revision = "two-hop.v1"
                wait_for_graph(2)
                # C has the first two requested blocks. A reads only the remaining suffix at the origin.
                begin, last = OFPD_BLOCK * 2, OFPD_BLOCK * 6 - 1
                assert request(a_port, begin, last) == (206, body[begin:last + 1])
                assert spans(a) == [(OFPD_HEADER + OFPD_BLOCK * 4, OFPD_HEADER + last)], spans(a)
                assert not spans(b), spans(b)
                assert not spans(c), spans(c)
                wait_for(lambda: "OFC routed batch forwarded" in logs[1].read_text())

                # B's process pauses while its established connections remain known to A.
                begin, last = OFPD_BLOCK * 6, OFPD_BLOCK * 10 - 1
                b_edge.send_signal(signal.SIGSTOP)
                try:
                    assert request(a_port, begin, last) == (206, body[begin:last + 1])
                    assert spans(a)[-1] == (OFPD_HEADER + begin, OFPD_HEADER + last), spans(a)
                finally:
                    b_edge.send_signal(signal.SIGCONT)

                # Stale link leases stay unusable even while B and C have the requested version locally.
                begin, last = OFPD_BLOCK * 10, OFPD_BLOCK * 14 - 1
                assert request(c_port, begin, last) == (206, body[begin:last + 1])
                for node in (a, b, c):
                    node.ofc_graph = [dict(link, valid_until_unix=int(time.time()) - 1) for link in graph]
                time.sleep(0.6)  # The fixture runs a 250 ms heartbeat.
                assert request(a_port, begin, last) == (206, body[begin:last + 1])
                assert spans(a)[-1] == (OFPD_HEADER + begin, OFPD_HEADER + last), spans(a)
                print("Two-hop OFC partial hit, timeout fallback and expiration passed")
                return
            if benchmark:
                b.benchmark_origin_delay = 0.04
                assert wait_for(lambda: request(a_port, 0, len(body) - 1) == (206, body), seconds=20)
                assert wait_for(lambda: request(b_port, len(body) - 1, len(body) - 1) == (206, body[-1:]))

                class TLSConnection(http.client.HTTPSConnection):
                    def __init__(self):
                        super().__init__("pages.edge.test", b_port, timeout=4, context=ssl._create_unverified_context())

                    def connect(self):
                        connection = socket.create_connection(("127.0.0.1", b_port), self.timeout)
                        self.sock = self._context.wrap_socket(connection, server_hostname=self.host)

                clients = [TLSConnection() for _ in range(8)]
                for client in clients:
                    cleanup.callback(client.close)

                def burst(workers, begin):
                    barrier = threading.Barrier(len(clients))
                    stop_at = begin + 4 * OFPD_BLOCK - 1

                    def one(client):
                        barrier.wait(4)
                        before = time.perf_counter()
                        client.request("GET", "/asset.bin", headers={"Authorization": basic,
                                       "Range": f"bytes={begin}-{stop_at}"})
                        response = client.getresponse()
                        first = response.read(1)
                        ttfb = time.perf_counter() - before
                        payload = first + response.read()
                        assert response.status == 206 and payload == body[begin:stop_at + 1], response.status
                        return ttfb * 1000, (time.perf_counter() - before) * 1000

                    return list(workers.map(one, clients))

                def percentile(samples, fraction):
                    return sorted(samples)[math.ceil(len(samples) * fraction) - 1]

                def measure(workers, name, first, last):
                    before = len(spans(b))
                    samples = []
                    for index in range(first, last):
                        samples.extend(burst(workers, index * 4 * OFPD_BLOCK))
                    body_reads = spans(b)[before:]
                    records = {"mode": name, "requests": len(samples), "origin_reads": len(body_reads),
                               "origin_body_bytes": sum(end - start + 1 for start, end in body_reads)}
                    records["first_batch_ttfb_p50_ms"] = round(
                        percentile([sample[0] for sample in samples[:len(clients)]], 0.5), 2)
                    for i, key in enumerate(("ttfb", "complete")):
                        grouped = [s[i] for s in samples]
                        for f in (0.5, 0.95, 0.99):
                            records[f"{key}_p{int(f * 100)}_ms"] = round(percentile(grouped, f), 2)
                    print(json.dumps(records), flush=True)

                with ThreadPoolExecutor(max_workers=8) as workers:
                    burst(workers, 31 * 4 * OFPD_BLOCK)
                    measure(workers, "direct origin", 0, 12)
                    a.ofc_neighbors, b.ofc_neighbors = [advertise(b)], [advertise(a)]
                    wait_for(lambda: all("Edge mesh peer connected" in log.read_text() for log in logs))
                    [connection_id] = wait_for(lambda: reported_link(a, b) & reported_link(b, a))
                    a.ofc_graph = b.ofc_graph = [dict(a=a.node_id, b=b.node_id,
                                                     connection_id=connection_id, rtt_micros=1000)]
                    wait_for_graph(1)
                    measure(workers, "regional peer", 12, 24)
                    # A blackholed path leaves the local QUIC connection established.
                    a_edge.send_signal(signal.SIGSTOP)
                    try:
                        measure(workers, "peer unresponsive", 24, 29)
                    finally:
                        a_edge.send_signal(signal.SIGCONT)
                return
            if diffusion:
                a.ofc_neighbors, b.ofc_neighbors = [advertise(b)], [advertise(a)]
                wait_for(lambda: all("Edge mesh peer connected" in log.read_text() for log in logs))
                wait_for(lambda: (root / "fixture-b" / "pages" / "ofpd-releases.json").is_file())
                assert wait_for(lambda: request(a_port, 0, 0) == (206, body[:1]))
                if large_archive:
                    ranges = [(0, (8 << 20) - 1), (8 << 20, len(package) - 1)]
                    for _ in range(3):
                        assert request(a_port, 0, 0) == (206, body[:1])
                    assert request(a_port, 0, 32 * OFPD_BLOCK - 1) == (206, body[:32 * OFPD_BLOCK])
                    assert ranges[0] not in spans(a)
                    begin = 32 * OFPD_BLOCK
                    end = 33 * OFPD_BLOCK
                    assert request(a_port, begin, end - 1) == (206, body[begin:end])
                    wait_for(lambda: all(item in spans(a) for item in ranges))
                else:
                    wait_for(lambda: seed_attempts == [a.node_id])
                    assert request(b_port, 0, 0) == (206, body[:1])
                    wait_for(lambda: seed_attempts == [a.node_id, b.node_id])
                    assert (0, len(package) - 1) not in spans(b), spans(b)
                wait_for(lambda: "OFPD archive replicated from OFC peer" in logs[1].read_text(), seconds=20)
                stop(a_edge)
                baseline = spans(b)
                untouched = len(body) - OFPD_BLOCK
                assert request(b_port, untouched, len(body) - 1) == (206, body[untouched:])
                assert spans(b) == baseline, spans(b)
                print("OFPD archive diffusion smoke passed")
                return
            if archive_only:
                assert wait_for(lambda: request(a_port, 0, 0) == (206, body[:1]))
                wait_for(lambda: (0, len(package) - 1) in spans(a))
                a.ofpd_block_data_before = path_offset
                b.ofpd_block_data_before = path_offset
                assert wait_for(lambda: request(a_port, OFPD_BLOCK, OFPD_BLOCK)
                                == (206, body[OFPD_BLOCK:OFPD_BLOCK + 1]))
                a.ofc_neighbors, b.ofc_neighbors = [advertise(b)], [advertise(a)]
                untouched = len(body) - OFPD_BLOCK
                assert wait_for(lambda: request(b_port, untouched, len(body) - 1)
                                == (206, body[untouched:]))
                assert spans(a).count((0, len(package) - 1)) == 1
                print("OFPD archive prewarm smoke passed")
                return
            walk = 4 * OFPD_BLOCK
            assert wait_for(lambda: request(a_port, 0, walk - 1) == (206, body[:walk]))
            a.ofc_neighbors, b.ofc_neighbors = [advertise(b)], [advertise(a)]
            b.ofpd_block_data_before = path_offset
            assert wait_for(lambda: request(b_port, 0, walk - 1) == (206, body[:walk]))
            b.ofpd_reads.clear()
            b.ofpd_block_data_before = 0
            # One caller's four local cache blocks and the other two cold blocks.
            with ThreadPoolExecutor(max_workers=8) as pool:
                reads = list(pool.map(lambda _: request(b_port, walk - 1, len(body) - 1), range(8)))
            assert reads == [(206, body[walk - 1:])] * 8
            assert spans(b) == [(OFPD_HEADER + walk, path_offset - 1)], spans(b)
            # The originally dialed connection also serves blocks in the reverse direction.
            a.ofpd_block_data_before = path_offset
            assert request(a_port, walk, len(body) - 1) == (206, body[walk:])
        except Exception:
            for log in logs:
                sys.stderr.write(log.read_text())
            raise
    print("Regional OFC smoke passed")


def main(binary):
    version = binary_version(binary)
    server = start_controller(version)
    control_url = f"http://127.0.0.1:{server.server_port}"
    origin_server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Controller)
    origin_server.origins = {}
    origin_server.waf_fixture_hits = []
    threading.Thread(target=origin_server.serve_forever, daemon=True).start()
    origin = f"http://127.0.0.1:{origin_server.server_port}"
    http_port, tls_port = unused_port(), unused_port()
    while tls_port == http_port:
        tls_port = unused_port()

    def request(host, path="/", *, use_http2=False, headers=(), data=None, head=False, path_as_is=False):
        scheme = "https"
        curl = os.environ.get("CURL", shutil.which("curl"))
        args = [curl, "-kSs", "--max-time", "4", "--noproxy", "*",
                "--resolve", f"{host}:{tls_port}:127.0.0.1",
                "--http2" if use_http2 else "--http1.1",
                "-w", "\n%{http_code}\n%{http_version}"]
        args.extend(["--head"] if head else ["-D", "-"])
        if path_as_is:
            args.append("--path-as-is")
        for header in headers:
            args.extend(["-H", header])
        if data is not None:
            args.extend(["--data-binary", "@-"])
        is_bytes = isinstance(data, bytes)
        result = subprocess.run(args + [f"{scheme}://{host}:{tls_port}{path}"],
                                input=data, check=True, capture_output=True, text=not is_bytes)
        stdout = result.stdout.decode("utf-8", "replace").replace("\r\n", "\n") if is_bytes else result.stdout
        head_body, status, version = stdout.rsplit("\n", 2)
        head, body = head_body.split("\n\n", 1)
        return int(status), version, head, body

    def send_ws_event(event):
        ws = wait_for(lambda: server.config_ws)
        payload = json.dumps(event).encode()
        send_ws_text(ws, payload)

    def wake(force=False):
        send_ws_event({"type": "config_changed", "payload": {"force": force}})

    def tls_handshake_blocked():
        try:
            request("edge.test", use_http2=True)
            return False
        except subprocess.CalledProcessError:
            return True

    def http_route():
        conn = http.client.HTTPConnection("127.0.0.1", http_port, timeout=1)
        try:
            conn.request("GET", "/test?query=1", headers={"Host": "edge.test"})
            response = conn.getresponse()
            return response.status, response.getheader("Location")
        finally:
            conn.close()

    with tempfile.TemporaryDirectory(prefix="openflare-edge-smoke-") as root:
        path = Path(root)
        certificate, key = path / "cert.pem", path / "key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                        "-subj", "/CN=edge.test", "-days", "1", "-out", str(certificate),
                        "-keyout", str(key)], check=True, capture_output=True)
        origin_cert, origin_key = path / "origin.pem", path / "origin-key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                        "-subj", "/CN=localhost", "-days", "1",
                        "-addext", "subjectAltName=DNS:localhost,DNS:*.buckets.edge.test,DNS:fixed-origin.edge.test",
                        "-out", str(origin_cert), "-keyout", str(origin_key)],
                       check=True, capture_output=True)
        tls_origin_server = TLSOriginServer()
        tls_context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls_context.load_cert_chain(origin_cert, origin_key)
        tls_context.sni_callback = lambda connection, name, _: setattr(connection, "origin_sni", name)
        tls_origin_server.socket = tls_context.wrap_socket(tls_origin_server.socket, server_side=True)
        threading.Thread(target=tls_origin_server.serve_forever, daemon=True).start()
        origin_ip = ipaddress.ip_address(tls_origin_server.server_address[0])
        origin_authority = f"[{origin_ip}]" if origin_ip.version == 6 else str(origin_ip)
        tls_origin = f"https://{origin_authority}:{tls_origin_server.server_port}"
        ws_cert, ws_key = path / "ws-origin.pem", path / "ws-origin-key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                        "-subj", "/CN=selfsigned-ws.invalid", "-days", "1",
                        "-out", str(ws_cert), "-keyout", str(ws_key)],
                       check=True, capture_output=True)
        ws_origin_socket, ws_origin_state = start_ws_origin(ws_cert, ws_key)
        ws_origin = f"https://127.0.0.1:{ws_origin_socket.getsockname()[1]}"
        server.pages = make_pages(1, b"first page")
        server.pages_download_gate = threading.Event()
        cert_pem = certificate.read_text()
        cert_sha256 = hashlib.sha256((cert_pem.strip() + "\n").encode()).hexdigest()
        server.cert_keys = {"1": (cert_sha256, key.read_text())}
        server.active = release(1, origin, tls_origin, cert_pem, key.read_text(), ws_origin=ws_origin)
        fixture_policy = json.loads(Path(__file__).with_name("performance_policy.json").read_text())
        # The first phase verifies cold reads and incomplete fills before caching is enabled.
        server.performance = {**fixture_policy, "ofc_disk_capacity_mib": 0, "ofc_memory_capacity_mib": 0}
        (path / "performance-policy.json").write_text(json.dumps({"settings": server.performance}))
        token = path / "bootstrap"
        token.write_text("discovery-credential")
        ready = path / "ready.json"
        args = [binary, "run", "--server-url", control_url, "--token-file", str(token),
                "--state-dir", root, "--http-listen", f"127.0.0.1:{http_port}",
                "--tls-listen", f"127.0.0.1:{tls_port}"]

        with (path / "edge.log").open("w+") as log:
            def launch(*options, env=None):
                return subprocess.Popen(args + list(options), env={**os.environ, **(env or {}),
                                        "RUST_LOG": "info", "SSL_CERT_FILE": str(origin_cert)},
                                        stdout=log, stderr=subprocess.STDOUT)

            notify = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM)
            if sys.platform == "linux":
                address = str(path / "notify.sock")
                notify.bind(address)
                notify.settimeout(12)
                edge = launch(env={**os.environ, "NOTIFY_SOCKET": address})
                try:
                    assert notify.recv(4096).startswith(b"READY=1\n")
                except Exception:
                    edge.kill()
                    edge.wait(timeout=5)
                    notify.close()
                    log.seek(0)
                    sys.stderr.write(log.read())
                    raise
            else:
                edge = launch()
            try:
                wait_for(lambda: ready.exists())
                wait_for(lambda: any(item["result"] == "success" for item in server.applies))
                ready_state = json.loads(ready.read_text())
                assert ready_state["binary_version"] == version
                assert ready_state["applied_version"] == server.active["version"]
                assert json.loads((path / "identity.json").read_text())["agent_token"] == "node-credential"
                assert http_route() == (301, "https://edge.test/test?query=1")
                assert request("edge.test", "/test?query=1", use_http2=True)[::3] == (
                    200, "origin.test /test?query=1")
                assert request("pages.edge.test")[0] == 401
                basic = ("Authorization: Basic YWxpY2U6Zml4dHVyZS1wYXNzd29yZA==",)
                assert request("pages.edge.test", headers=basic)[0] == 503
                server.pages_download_gate.set()
                assert request("edge.test", use_http2=True)[1] == "2"
                assert request("h1.edge.test", use_http2=True)[1].startswith("1")
                assert request("edge.test", "/origin-error")[::3] == (503, "<h1>edge.test 503</h1>")
                assert request("edge.test", "/empty-origin-error")[::3] == (503, "")
                assert request("login.edge.test", "/private")[0] == 303
                assert request("login.edge.test", "/private", headers=("Range: bytes=9-0",))[0] == 403
                assert "fixture sign-in" in request("login.edge.test", "/.openflare/site-auth")[3]
                bad_login = request("login.edge.test", "/.openflare/site-auth?next=%2Fprivate",
                                    data="username=alice&password=bad--%7B%25%20sample%20%25%7D",
                                    headers=(f"Origin: https://login.edge.test:{tls_port}",))
                assert bad_login[0] == 403 and "Invalid username or password" in bad_login[3]
                result = request("login.edge.test", "/.openflare/site-auth?next=%2Fprivate",
                                 data="username=alice&password=fixture-password",
                                 headers=(f"Origin: https://login.edge.test:{tls_port}",))
                assert result[0] == 303 and "__Host-openflare_site_auth=" in result[2]
                challenge = request("pow.edge.test", use_http2=True)
                assert challenge[0] == 200
                assert "<h1>custom pow pow.edge.test</h1>" in challenge[3]
                assert '<openflare-pow appearance="turnstile"></openflare-pow>' in challenge[3]
                static_js = request("pow.edge.test", "/.within.website/x/cmd/anubis/static/js/main.mjs", use_http2=True)
                assert static_js[0] == 200 and static_js[3]
                boot = json.loads(re.search(r'id="openflare-pow-config" type="application/json">(.*?)</script>', challenge[3]).group(1))
                proof = request("pow.edge.test", "/.within.website/x/cmd/anubis/api/pass-challenge?" + browser_proof(boot), use_http2=True)
                assert proof[0] == 200 and json.loads(proof[3]) == {"ok": True}
                pow_match = re.search(r"__openflare_pow=([^;\r\n]+)", proof[2])
                assert pow_match is not None
                pow_token = pow_match.group(1)
                passed = request(
                    "pow.edge.test",
                    "/",
                    use_http2=True,
                    headers=(
                        "Cookie: preexisting=1",
                        "Cookie: __openflare_pow=stale",
                        f"Cookie: __openflare_pow={pow_token}",
                    ),
                )
                assert passed[::3] == (200, "pow.edge.test /"), passed
                assert passed[1] == "2", passed
                wait_for(lambda: request("pages.edge.test", headers=basic)[3] == "first page")
                assert request("pages.edge.test", headers=basic + ("Range: bytes=0-4",))[::3] == (206, "first")
                assert request("pages.edge.test", "/api/users?page=1")[0] == 401
                assert request("pages.edge.test", "/api/users?page=1", headers=basic)[3].endswith(" /v1/users?page=1")
                large = b"a" * OFPD_BLOCK + b"b" * OFPD_BLOCK + b"c" * OFPD_BLOCK + b"d" * OFPD_BLOCK + b"tail"
                delivery, description, offsets = make_ofpd({
                    "index.html": b"second page", "dir/index.html": b"nested", "large.txt": large,
                })
                archive, metadata = make_pages(2, b"second page")
                server.ofpd[2] = delivery
                second_delivery = dict(project_id=10, deployment_id=2, release_sequence=2,
                                       modified_unix=1700000000, descriptor=description)
                second_release = dict(metadata, ofpd_release=second_delivery)
                server.pages_catalog = True
                server.pages = archive, second_release
                active_ofpd = path / "pages" / "ofpd-releases.json"
                wait_for(lambda: active_ofpd.is_file() and
                         json.loads(active_ofpd.read_text())["10"]["deployment_id"] == 2)
                assert "pages-delivery.v1" in server.pulls
                assert server.direct_ofpd_reads and server.pages_origin_grants == [2]
                after_publish = len(server.ofpd_reads)
                page_sha = hashlib.sha256(b"second page").hexdigest()
                assert request("pages.edge.test", headers=basic, head=True)[0] == 200
                assert request("pages.edge.test", headers=basic + (f'If-None-Match: "{page_sha}"',))[0] == 304
                assert request("pages.edge.test", "/missing", headers=basic)[0] == 404
                assert request("pages.edge.test", "/dir?x=1", headers=basic)[0] == 301
                assert all(first >= OFPD_HEADER + len(large) for _, first, _ in server.ofpd_reads[after_publish:])
                assert request("pages.edge.test", "/dir/", headers=basic)[3] == "nested"
                assert request("pages.edge.test", headers=basic)[3] == "second page"
                assert request("pages.edge.test", "/large.txt", headers=basic + ("Range: bytes=65535-65537",))[::3] == (206, "abb")
                assert request("pages.edge.test", "/large.txt", headers=basic + ("Range: bytes=999999-",))[0] == 416

                third_pack, third_description, _ = make_ofpd({"index.html": b"third page"})
                third_archive, third_metadata = make_pages(3, b"third page")
                metadata_count = len(server.pages_metadata_reads)
                pull_count = server.pulls.count("pages-delivery.v1")
                server.pages = third_archive, dict(third_metadata, ofpd_release=second_delivery)
                wait_for(lambda: server.pulls.count("pages-delivery.v1") > pull_count)
                assert len(server.pages_metadata_reads) == metadata_count
                assert request("pages.edge.test", headers=basic)[3] == "second page"

                first_offset = OFPD_HEADER + offsets["large.txt"]
                server.broken_direct_origin = True
                server.ofpd_corrupt_at = first_offset
                assert request("pages.edge.test", "/large.txt", headers=basic)[0] == 503
                server.ofpd_corrupt_at = None
                server.broken_direct_origin = False

                def start_large_stream(extra=""):
                    plain = socket.create_connection(("127.0.0.1", tls_port), timeout=4)
                    stream = ssl._create_unverified_context().wrap_socket(plain, server_hostname="pages.edge.test")
                    stream.sendall(("GET /large.txt HTTP/1.1\r\nHost: pages.edge.test\r\n" +
                                    basic[0] + "\r\n" + extra + "Connection: close\r\n\r\n").encode())
                    return stream

                gate = threading.Event()
                server.ofpd_gate = first_offset, gate
                before = len(server.ofpd_reads)
                with ThreadPoolExecutor(max_workers=8) as clients:
                    try:
                        with start_large_stream("Range: bytes=0-131071\r\n") as stream:
                            response = http.client.HTTPResponse(stream)
                            response.begin()
                            assert response.status == 206 and response.read(1) == b"a"
                            readers = [clients.submit(request, "pages.edge.test", "/large.txt",
                                                      headers=basic + ("Range: bytes=65536-65538",))
                                       for _ in range(8)]
                            try:
                                readers[0].result(timeout=0.3)
                            except TimeoutError:
                                pass
                            else:
                                raise AssertionError("concurrent Pages miss bypassed the shared fill")
                            response.close()
                    finally:
                        gate.set()
                        server.ofpd_gate = None
                    assert all(reader.result()[::3] == (206, "bbb") for reader in readers)
                assert server.ofpd_reads[before:] == [(2, first_offset, first_offset + 2 * OFPD_BLOCK - 1)]

                gate = threading.Event()
                server.ofpd_gate = first_offset, gate
                try:
                    with start_large_stream() as stream:
                        response = http.client.HTTPResponse(stream)
                        response.begin()
                        assert response.status == 200
                        assert response.read(1) == large[:1]
                        server.ofpd[3] = third_pack
                        third_delivery = dict(project_id=10, deployment_id=3, release_sequence=3,
                                              modified_unix=1700000001, descriptor=third_description)
                        server.pages_retiring = [dict(project_id=10, deployment_id=2, read_until=int(time.time()) + 900)]
                        server.pages = third_archive, dict(third_metadata, ofpd_release=third_delivery)
                        wait_for(lambda: json.loads(active_ofpd.read_text())["10"]["release_sequence"] == 3)
                        gate.set()
                        assert response.read() == large[1:]
                finally:
                    gate.set()
                    server.ofpd_gate = None
                assert any(version == 2 and first == first_offset + 4 * OFPD_BLOCK
                           for version, first, _ in server.ofpd_reads)
                assert request("pages.edge.test", headers=basic)[3] == "third page"
                rollback = dict(second_delivery, release_sequence=4, modified_unix=1700000002)
                server.pages_retiring = [dict(project_id=10, deployment_id=3, read_until=int(time.time()) + 900)]
                server.pages = archive, dict(second_release, ofpd_release=rollback)
                wait_for(lambda: json.loads(active_ofpd.read_text())["10"]["release_sequence"] == 4)
                assert request("pages.edge.test", headers=basic)[3] == "second page"
                _, unreadable_description, _ = make_ofpd({"index.html": b"unreadable candidate"})
                unreadable_archive, unreadable_metadata = make_pages(4, b"unreadable candidate")
                unreadable_delivery = dict(project_id=10, deployment_id=4, release_sequence=5,
                                           modified_unix=1700000003, descriptor=unreadable_description)
                deadline = int(time.time()) + 6
                server.pages_retiring = [dict(project_id=10, deployment_id=2, read_until=deadline)]
                server.pages = unreadable_archive, dict(unreadable_metadata, ofpd_release=unreadable_delivery)
                wait_for(lambda: "OFPD origin status 404" in (path / "edge.log").read_text())
                assert json.loads(active_ofpd.read_text())["10"]["deployment_id"] == 2
                assert request("pages.edge.test", headers=basic)[3] == "second page"
                wait_for(lambda: request("pages.edge.test", headers=basic, head=True)[0] == 503)
                server.pages = archive, dict(second_release, ofpd_release=dict(rollback, release_sequence=6))
                server.pages_retiring = []
                wait_for(lambda: request("pages.edge.test", headers=basic)[3] == "second page")

                assert server.legacy_pages_downloads == [1]
                assert not (path / "pages" / "projects" / "10" / "releases" / metadata["hash"]).exists()
                blocked_waf = request("waf.edge.test")
                assert blocked_waf[0] == 403
                assert "content-type: text/html; charset=utf-8" in blocked_waf[2].lower()
                assert blocked_waf[3] == "<h1>waf blocked</h1>"
                head_blocked_waf = request("waf.edge.test", head=True)
                assert head_blocked_waf[0] == 403
                assert "content-type: text/html; charset=utf-8" in head_blocked_waf[2].lower()
                assert head_blocked_waf[3] == ""
                assert request("waf.edge.test", "/exempt/42?view=summary")[0] == 200
                assert request("waf.edge.test", "/exempt/report")[0] == 403
                assert request("waf.edge.test", "/public/ok")[0] == 200
                assert request("waf.edge.test", "/public/../report", path_as_is=True)[0] == 403
                assert request("waf.edge.test", "/public/%2e%2e/report", path_as_is=True)[0] == 403
                assert request("waf.edge.test", "/public/%252e%252e/report", path_as_is=True)[0] == 403
                json_headers = ("Content-Type: application/json",)
                ordinary = json.dumps({"message": "quarterly plan"})
                expression = json.dumps({"template": "{% sample %}"})
                assert request("strict.edge.test", "/waf-body-fixture", data=ordinary,
                               headers=json_headers)[::3] == (200, ordinary)
                chunked_headers = json_headers + ("Transfer-Encoding: chunked",)
                assert request("strict.edge.test", "/waf-body-fixture", data=ordinary,
                               headers=chunked_headers)[::3] == (200, ordinary)
                large_body = json.dumps({"message": "a" * (128 * 1024)})
                for framing in (json_headers, chunked_headers):
                    assert request("strict.edge.test", "/waf-body-fixture", data=large_body,
                                   headers=framing)[::3] == (200, large_body)
                assert request("strict.edge.test", "/waf-body-fixture", data=large_body,
                               headers=json_headers, use_http2=True)[::3] == (200, large_body)
                for use_h2 in (False, True):
                    assert request("observe.edge.test", "/waf-body-fixture", data=large_body,
                                   headers=json_headers, use_http2=use_h2)[::3] == (200, large_body)
                assert request("strict.edge.test", "/waf-body-fixture?view=summary&%61pi_key=query-credential",
                               data=json.dumps({"template": "{% sample %}", "user": {"password": "body-credential"}}),
                               headers=json_headers + ("X-API-Key: header-credential",))[0] == 403
                assert request("observe.edge.test", "/waf-body-fixture", data=expression,
                               headers=json_headers, use_http2=True)[::3] == (200, expression)
                assert request("strict.edge.test", "/waf-body-fixture/exempt?view=summary", data=expression,
                               headers=json_headers)[::3] == (200, expression)

                def audit_for(host, action, rule_id):
                    return next((row["waf"] for heartbeat in server.heartbeats
                                 for row in heartbeat.get("access_logs", [])
                                 if row["host"] == host and row.get("waf", {}).get("action") == action
                                 and any(rule["id"] == rule_id for rule in row["waf"].get("rules", []))), None)

                blocked_audit = wait_for(lambda: audit_for("strict.edge.test", "blocked", 934180))
                observed_audit = wait_for(lambda: audit_for("observe.edge.test", "observed", 934180))
                assert blocked_audit["attack_group_id"] == 12 and blocked_audit["flow_node_id"] == "inspect"
                assert blocked_audit["rules"][0] == {
                    "id": 934180, "category": "template_injection", "message": "SSTI Attack", "level": "enabled"}
                assert observed_audit["rules"][0] == {
                    **blocked_audit["rules"][0], "level": "observe"}
                preview = blocked_audit["request"]
                head, body = preview["message"].split("\r\n\r\n", 1)
                assert head.startswith("POST /waf-body-fixture?view=summary&%61pi_key=[REDACTED] HTTP/1.1\r\n")
                assert "x-api-key: [REDACTED]" in head
                assert json.loads(body) == {"template": "{% sample %}", "user": {"password": "[REDACTED]"}}
                assert not preview["truncated"] and not preview["body_omitted"]
                assert observed_audit["request"]["message"].startswith("POST /waf-body-fixture HTTP/2.0\r\n")
                ordinary_log = next(row for heartbeat in server.heartbeats
                                    for row in heartbeat.get("access_logs", [])
                                    if row["host"] == "strict.edge.test" and row["status_code"] == 200)
                assert "waf" not in ordinary_log
                csrf_headers = json_headers + ("Cookie: fixture=guest", "Origin: https://other.test")
                assert request("strict.edge.test", "/waf-body-fixture", data=ordinary,
                               headers=csrf_headers, use_http2=True)[0] == 403
                assert request("observe.edge.test", "/waf-body-fixture", data=ordinary,
                               headers=csrf_headers, use_http2=True)[0] == 200
                range_headers = ("Range: bytes=9-0",)
                assert request("strict.edge.test", headers=range_headers, use_http2=True)[0] == 403
                assert request("strict.edge.test", "/waf-body-fixture", data=expression,
                               headers=chunked_headers)[0] == 403
                form_headers = ("Content-Type: application/x-www-form-urlencoded",)
                large_attack = "template=%7B%25%20sample%20%25%7D&pad=" + ("a" * (70 * 1024))
                assert request("strict.edge.test", "/waf-body-fixture?deferred=1", data=large_attack,
                               headers=form_headers)[0] == 403
                assert request("strict.edge.test", "/waf-body-fixture", data=large_attack,
                               headers=form_headers + ("Transfer-Encoding: chunked",))[0] == 403
                deferred_audit = wait_for(lambda: next(
                    (row["waf"] for heartbeat in server.heartbeats
                     for row in heartbeat.get("access_logs", [])
                     if row["host"] == "strict.edge.test"
                     and row.get("waf", {}).get("request", {}).get("message", "").startswith(
                         "POST /waf-body-fixture?deferred=1 ")),
                    None,
                ))
                assert deferred_audit["action"] == "blocked"
                assert deferred_audit["request"]["truncated"]
                assert any(rule["id"] == 934180 for rule in deferred_audit["rules"])
                assert request("observe.edge.test", headers=range_headers, use_http2=True)[0] == 200
                for rule_id in (11151, 920190):
                    wait_for(lambda: audit_for("strict.edge.test", "blocked", rule_id))
                    wait_for(lambda: audit_for("observe.edge.test", "observed", rule_id))
                assert request(
                    "strict.edge.test",
                    "/waf-body-fixture?phase2-precheck=1&template=%7B%25%20sample%20%25%7D",
                    data=ordinary,
                    headers=chunked_headers,
                )[0] == 403
                assert not any("phase2-precheck=1" in hit for hit in origin_server.waf_fixture_hits)
                assert request(
                    "strict.edge.test",
                    "/waf-body-fixture",
                    data=gzip.compress(expression.encode()),
                    headers=json_headers + ("Content-Encoding: gzip",),
                )[0] == 403
                server.ip_groups = [{"id": 33, "enabled": False, "ip_list": [], "checksum": "updated"}]
                wait_for(lambda: request("waf.edge.test")[0] == 200)
                wait_for(lambda: any(h.get("current_version") == server.active["version"]
                                     and "profile" in h and "host_metrics" in h and "edge_health" in h
                                     for h in server.heartbeats))

                assert "sites.v1" in server.pulls
                assert "waf.ip-group.v1/33" in server.pulls
                assert server.pulls.count("sites.v1") == 1
                policy = json.loads(Path(__file__).with_name("performance_policy.json").read_text())
                policy["verify_cert"] = True
                policy["verify_hostname"] = True
                policy["threads"] = 2
                policy["ofc_disk_capacity_mib"] = 64
                policy["cache_max_object_mib"] = 1
                policy["ofc_memory_capacity_mib"] = 1
                server.performance = policy
                server.heartbeat_interval = 10_000
                wake()

                def has_worker_threads(expected):
                    content = (path / "edge.log").read_text()
                    return f"threads={expected}" in re.sub(r"\x1b\[[0-9;]*m", "", content)

                assert wait_for(lambda: has_worker_threads(2), seconds=8)
                assert edge.poll() is None
                wait_for(lambda: http_route()[0] == 301)
                state_file = path / "performance-policy.json"
                assert json.loads(state_file.read_text())["settings"]["threads"] == 2
                wait_for(lambda: (path / "ofc").is_dir())
                wait_for(lambda: request("cache.edge.test", "/cache-test")[0] == 200)
                assert request("cache.edge.test", "/cache-test")[0] == 200
                assert origin_server.origins["/cache-test"] == 1
                for bucket in ("first", "second"):
                    hostname = f"{bucket}.buckets.edge.test"
                    status, _, _, body = wait_for(lambda h=hostname: request(h))
                    assert (status, body) == (200, f"{hostname} {hostname}"), (status, body)
                wait_for(lambda: request("pages.edge.test", headers=basic, head=True)[0] == 200)
                before = len(server.ofpd_reads)
                assert request("pages.edge.test", "/large.txt", headers=basic + ("Range: bytes=0-2",))[::3] == (206, "aaa")
                assert request("pages.edge.test", "/large.txt", headers=basic + ("Range: bytes=65536-65538",))[::3] == (206, "bbb")
                assert [read for read in server.ofpd_reads[before:] if read[1] == first_offset] == [
                    (2, first_offset, first_offset + 4 * OFPD_BLOCK - 1)
                ]
                assert all(read[1] != first_offset + OFPD_BLOCK for read in server.ofpd_reads[before:])
                status, _, _, body = request("fixed.edge.test")
                assert (status, body) == (200, "fixed-origin.edge.test fixed-origin.edge.test"), (status, body)
                status, _, _, body = request("named.edge.test")
                assert (status, body) == (200, "localhost named.edge.test"), (status, body)
                assert request("edge.test", "/slow-origin")[0] == 200
                assert request("cache.edge.test", "/disk-restart")[0] == 200
                files = wait_for(lambda: set((path / "ofc").glob("*.ofc")))
                assert not (path / "http-cache").exists()
                assert not (path / "http-cache-ofc").exists()
                assert request("cache.edge.test", "/disk-restart")[0] == 200
                assert origin_server.origins["/disk-restart"] == 1
                for language in ("en", "zh", "en", "zh"):
                    response = request("cache.edge.test", "/disk-stream",
                                       headers=(f"Accept-Language: {language}",))
                    assert response[0] == 200 and response[3] == (language + "\n") * (OFPD_BLOCK + 17)
                assert origin_server.origins["/disk-stream"] == 2
                assert all(file.read_bytes()[:4] == b"OFC\0" for file in files)
                assert request("cache.edge.test", "/disk-too-large")[0] == 200
                assert request("cache.edge.test", "/disk-too-large")[0] == 200
                assert origin_server.origins["/disk-too-large"] == 2

                # A peer-only change takes effect without restarting the worker runtime.
                server.performance = {**policy, "read_timeout": 1}
                wake()
                wait_for(lambda: json.loads(state_file.read_text())["settings"]["read_timeout"] == 1, seconds=3)
                wait_for(lambda: request("edge.test", "/slow-origin")[0] != 200, seconds=5)
                assert (path / "edge.log").read_text().count("starting Pingora workers") == 2
                assert "performance.v1" not in server.pulls

                # Self-signed HTTPS + h2h1 WebSocket must force H1 ALPN and survive idle read_timeout.
                server.performance = {
                    **policy,
                    "read_timeout": 1,
                    "verify_cert": False,
                    "verify_hostname": False,
                    "upstream_alpn": "h2h1",
                }
                wake()
                wait_for(lambda: json.loads(state_file.read_text())["settings"]["upstream_alpn"] == "h2h1", seconds=3)
                assert (path / "edge.log").read_text().count("starting Pingora workers") == 2
                assert_ws_echo(tls_port, "ws.edge.test")
                assert ws_origin_state["alpn"][-1] == "http/1.1", ws_origin_state["alpn"]

                server.performance = {**policy, "read_timeout": 1}
                wake()
                wait_for(lambda: json.loads(state_file.read_text())["settings"]["upstream_alpn"] == "h1", seconds=3)

                server.performance = {**server.performance, "threads_auto": True,
                                      "upstream_keepalive_pool_size": 65536,
                                      "ofc_memory_capacity_mib": 0, "ofc_disk_capacity_mib": 1}
                wake()

                def automatic_worker_configuration():
                    log = re.sub(r"\x1b\[[0-9;]*m", "", (path / "edge.log").read_text())
                    workers = [line for line in log.splitlines() if "starting Pingora workers" in line]
                    if len(workers) != 3:
                        return False
                    return re.search(r"threads=(\d+) upstream_keepalive_pool_size=(\d+)", workers[-1])

                configured = wait_for(automatic_worker_configuration, seconds=8)
                assert 1 <= int(configured[1]) <= 256
                assert 1 <= int(configured[2]) <= 1024
                assert json.loads(state_file.read_text())["settings"]["threads_auto"] is True
                wait_for(lambda: http_route()[0] == 301)
                wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)
                def ofc_block(contents):
                    for segment in (path / "ofc").glob("*.ofc"):
                        data = segment.read_bytes()
                        assert data[:4] == b"OFC\0"
                        for offset in range(4096, len(data), OFPD_BLOCK):
                            if data[offset:offset + OFPD_BLOCK] == contents:
                                return segment, offset
                    return None

                wait_for(lambda: request("pages.edge.test", "/large.txt", headers=basic + ("Range: bytes=0-2",))[::3] == (206, "aaa"))
                cached_block = b"b" * OFPD_BLOCK
                segment, offset = wait_for(lambda: ofc_block(cached_block))
                assert segment.stat().st_size <= (1 << 20)
                before = len(server.ofpd_reads)
                assert request("pages.edge.test", "/large.txt", headers=basic + ("Range: bytes=65536-65538",))[::3] == (206, "bbb")
                assert server.ofpd_reads[before:] == []
                with segment.open("r+b") as broken:
                    broken.seek(offset)
                    broken.write(b"x")
                assert request("pages.edge.test", "/large.txt", headers=basic + ("Range: bytes=65536-65538",))[::3] == (206, "bbb")
                assert server.ofpd_reads[before:] == [
                    (2, first_offset + OFPD_BLOCK, first_offset + 2 * OFPD_BLOCK - 1)
                ]
                wait_for(lambda: ofc_block(cached_block))

                server.heartbeat_interval = 250
                server.active = release(2, origin, tls_origin, certificate.read_text(), key.read_text())
                server.active["payload_checksum"] = "invalid candidate"
                wake()
                def failed_attempts():
                    return sum(log["release_sequence"] == 2 and log["result"] == "failed"
                               for log in server.applies)

                wait_for(lambda: failed_attempts() == 1)
                assert request("edge.test", use_http2=True)[0] == 200
                assert json.loads((path / "snapshot.json").read_text())["release_sequence"] == 1
                wait_for(lambda: any(h.get("latest_config_version") == "pingora-fixture-2"
                                     and h.get("current_version") == "pingora-fixture-1"
                                     and h.get("last_error") for h in server.heartbeats))

                def assert_no_retries():
                    heartbeat_count = len(server.heartbeats)
                    pull_count = server.pulls.count("sites.v1")
                    failure_count = failed_attempts()
                    wait_for(lambda: len(server.heartbeats) >= heartbeat_count + 4)
                    assert server.pulls.count("sites.v1") == pull_count
                    assert failed_attempts() == failure_count

                assert_no_retries()
                wake(force=True)
                wait_for(lambda: failed_attempts() == 2)
                assert_no_retries()

                edge.kill()
                edge.wait(timeout=5)
                resume_heartbeat = len(server.heartbeats)
                edge = launch()
                wait_for(lambda: server.registered_with_node_token)
                wait_for(lambda: failed_attempts() == 3)
                assert server.heartbeats[resume_heartbeat]["latest_config_version"] == "pingora-fixture-2"
                assert wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)
                assert not segment.exists()
                assert request("cache.edge.test", "/disk-restart")[0] == 200
                assert origin_server.origins["/disk-restart"] == 2
                assert_no_retries()

                server.active = release(3, origin, tls_origin, certificate.read_text(), key.read_text(), empty=True)
                wake()
                wait_for(lambda: any(log["release_sequence"] == 3 and log["result"] == "success"
                                     for log in server.applies))
                assert http_route()[0] == 421
                wait_for(lambda: any(h.get("current_version") == "pingora-fixture-3"
                                     and h.get("latest_config_version") == "pingora-fixture-3"
                                     and not h.get("last_error") for h in server.heartbeats))

                pull_count = server.pulls.count("sites.v1")
                server.site_pull_conflict = True
                server.active = release(4, origin, tls_origin, certificate.read_text(), key.read_text())
                wake()
                wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)
                assert server.pulls.count("sites.v1") == pull_count + 2
                assert not any(log["release_sequence"] == 4 and log["result"] == "failed"
                               for log in server.applies)

                edge.kill()
                edge.wait(timeout=5)
                server.registered_with_node_token = False
                token.write_text("node-credential")
                edge = launch("--token-type", "node")
                wait_for(lambda: server.registered_with_node_token)

                if sys.platform == "linux" and os.geteuid() != 0:
                    def running_argv0(pid: int) -> str:
                        return Path(f"/proc/{pid}/cmdline").read_bytes().split(b"\0", 1)[0].decode()

                    systemd = {"NOTIFY_SOCKET": address, "INVOCATION_ID": "edge-update-fixture"}
                    staged = path / "edge-update-next"
                    active = path / "edge-update-active"
                    trial = path / "edge-update-trial"

                    edge.kill()
                    edge.wait(timeout=5)
                    wait_for(lambda: server.config_ws is None)
                    shutil.copy2(binary, staged)
                    before_trial = len(server.heartbeats)
                    # Force the supervisor to initialize from the trial process before promotion.
                    server.wait_for_control_ws = True
                    edge = launch("--token-type", "node", env=systemd)
                    wait_for(lambda: active.exists() and json.loads(ready.read_text())["pid"] == edge.pid)
                    server.wait_for_control_ws = False
                    assert notify.recv(4096).startswith(b"READY=1\n")
                    assert os.path.abspath(running_argv0(edge.pid)) == os.path.abspath(trial)
                    assert not trial.exists() and not staged.exists()
                    wait_for(lambda: any(h["edge_update_ready"] for h in server.heartbeats[before_trial:]))
                    assert server.heartbeats[before_trial]["edge_update_supported"]
                    assert not server.heartbeats[before_trial]["edge_update_ready"]
                    send_ws_event({"type": "net_probe_task", "payload": {
                        "probe_id": "after-update",
                        "kind": "ping_batch",
                        "ping": {
                            "protocol": "tcp",
                            "target": "127.0.0.1",
                            "port": origin_server.server_port,
                            "count": 1,
                        },
                    }})
                    probe = wait_for(lambda: next(
                        (item for item in server.probe_results if item["probe_id"] == "after-update"), None))
                    # The worker must handle the task and reject loopback under its normal policy.
                    assert "blocked by SSRF" in (probe.get("error") or ""), probe

                    edge.kill()
                    edge.wait(timeout=5)
                    shutil.copy2("/bin/false", staged)
                    edge = launch("--token-type", "node", env=systemd)
                    assert edge.wait(timeout=5) != 0
                    assert trial.exists() and not staged.exists()
                    before_rollback = len(server.heartbeats)
                    edge = launch("--token-type", "node", env=systemd)
                    wait_for(lambda: json.loads(ready.read_text())["pid"] == edge.pid)
                    assert notify.recv(4096).startswith(b"READY=1\n")
                    assert os.path.samefile(running_argv0(edge.pid), active)
                    wait_for(lambda: any("previous version was restored" in h.get("last_error", "")
                                         for h in server.heartbeats[before_rollback:]))
                    wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)

                for snap_name in ("snapshot.json", "snapshot.previous.json"):
                    snap_file = path / snap_name
                    assert snap_file.exists(), f"missing {snap_name}"
                    snap_text = snap_file.read_text()
                    assert "PRIVATE KEY" not in snap_text
                    assert "key_pem" not in snap_text

                edge.kill()
                edge.wait(timeout=5)
                token.unlink()
                ready.unlink()
                server.offline = True
                edge = launch()
                wait_for(lambda: ready.exists())
                assert http_route() == (301, "https://edge.test/test?query=1")
                assert tls_handshake_blocked()

                server.offline = False
                wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)

                if sys.platform == "linux":
                    previous = edge
                    replacement = launch("--upgrade")
                    try:
                        wait_for(lambda: (path / "openflare-edge-upgrade.sock").exists())
                        previous.send_signal(signal.SIGQUIT)
                        wait_for(lambda: json.loads(ready.read_text())["pid"] == replacement.pid)
                        edge = replacement
                        assert http_route() == (301, "https://edge.test/test?query=1")
                        wait_for(lambda: request("edge.test", use_http2=True)[0] == 200)
                    finally:
                        for candidate in (previous, replacement):
                            if candidate is not edge and candidate.poll() is None:
                                candidate.kill()
                                candidate.wait(timeout=5)

                wait_for(lambda: server.config_ws is not None)
                server.quarantined = True
                send_ws_event({"type": "quarantined", "payload": {"reason": "smoke-test"}})
                wait_for(tls_handshake_blocked)
                server.quarantined = False
                server.shutdown()

            except Exception:
                log.seek(0)
                sys.stderr.write(log.read())
                raise
            finally:
                if edge.poll() is None:
                    edge.kill()
                    edge.wait(timeout=5)
                notify.close()
                server.server_close()
                origin_server.shutdown()
                origin_server.server_close()
                tls_origin_server.shutdown()
                tls_origin_server.server_close()
                ws_origin_state["stop"] = True
                ws_origin_socket.close()
    print("Edge runtime smoke passed")


if __name__ == "__main__":
    binary = str(Path(sys.argv[1]).resolve())
    if "--archive" in sys.argv[2:]:
        regional(binary, archive_only=True)
    elif "--large-archive" in sys.argv[2:]:
        regional(binary, diffusion=True, large_archive=True)
    elif "--diffusion" in sys.argv[2:]:
        regional(binary, diffusion=True)
    elif "--regional-benchmark" in sys.argv[2:]:
        regional(binary, benchmark=True)
    elif "--two-hop" in sys.argv[2:]:
        regional(binary, two_hop=True)
    elif "--three-hop" in sys.argv[2:]:
        regional(binary, three_hop=True)
    elif "--backbone" in sys.argv[2:]:
        regional(binary, backbone=True)
    elif "--http-cache" in sys.argv[2:]:
        regional(binary, http_cache=True)
    elif "--compute-mesh" in sys.argv[2:]:
        regional(binary, compute_mesh=True)
    elif "--compute-ingress" in sys.argv[2:]:
        regional(binary, compute_ingress=(str(Path(sys.argv[3]).resolve()), str(Path(sys.argv[4]).resolve())))
    elif "--compute-pages-mesh" in sys.argv[2:]:
        regional(binary, compute_pages_mesh=(str(Path(sys.argv[3]).resolve()), str(Path(sys.argv[4]).resolve())))
    elif "--compute-benchmark" in sys.argv[2:]:
        extra = [arg for arg in sys.argv[3:] if not arg.startswith("--")]
        regional(binary, compute_benchmark=(str(Path(extra[0]).resolve()), str(Path(extra[1]).resolve())) if len(extra) >= 2 else ())
    elif "--tunnel-mesh" in sys.argv[2:]:
        regional(binary, tunnel_connector=str(Path(sys.argv[3]).resolve()))
    elif "--origin-join" in sys.argv[2:]:
        regional(binary, origin_join=True)
    elif "--owner-fill" in sys.argv[2:]:
        regional(binary, owner_fill=True)
    elif "--probe" in sys.argv[2:]:
        regional(binary, probe=True)
    elif "--handover" in sys.argv[2:]:
        regional(binary, handover=True)
    elif "--regional" in sys.argv[2:]:
        regional(binary)
    else:
        main(binary)
