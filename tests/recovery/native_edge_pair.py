"""Two native Edge processes connected to the actual fixture Control Plane."""

import hashlib
import http.client
import http.server
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import threading
import urllib.request


HOST = "recovery-edge.example.com"


def unused_port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


class Origin(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = self.headers["Host"].encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_):
        pass


class NativeEdgePair:
    def __init__(self, case, app_port, sql):
        self.case = case
        self.binary = str(Path(os.environ["OPENFLARE_TEST_EDGE_BIN"]).resolve())
        self.base_url = f"http://127.0.0.1:{app_port}"
        self.token = "at_" + secrets.token_hex(24)
        digest = hashlib.sha256(self.token.encode()).hexdigest()
        # Seed only an isolated admin identity and domain. All site changes
        # and enrollment use the actual API, publication loop and Edge client.
        sql("""INSERT INTO w_users
            (id, username, nickname, password, email, avatar_url, is_active, is_admin,
             bio, phone, gender, website, location, last_login_at)
            VALUES (1001, 'fixture-admin', 'Fixture', '', '', '', TRUE, TRUE,
                    '', '', '', '', '', CURRENT_TIMESTAMP)""")
        sql(f"""INSERT INTO w_access_tokens
            (user_id, name, token_hash, masked_token, is_admin)
            VALUES (1001, 'native-fixture', '{digest}', 'at_****', TRUE)""")
        zone_id = int(sql("INSERT INTO of_zones (domain) VALUES ('example.com') RETURNING id").splitlines()[0])
        domain_id = int(sql(f"INSERT INTO of_zone_domains (zone_id, domain) VALUES ({zone_id}, '{HOST}') RETURNING id").splitlines()[0])
        self.origin = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Origin)
        threading.Thread(target=self.origin.serve_forever, daemon=True).start()
        case.addCleanup(self.close_origin)
        origin_id = self.api("origins/", {"name": "native origin", "address": "127.0.0.1"})["id"]
        self.route = {
            "site_name": "native recovery site", "zone_domain_ids": [domain_id],
            "origin_id": origin_id, "origin_scheme": "http",
            "origin_port": str(self.origin.server_port), "origin_host": "origin-1.test",
            "enabled": True, "enable_https": False, "redirect_http": False,
        }
        self.route_id = self.api("proxy-routes/", self.route)["id"]
        discovery = self.api("nodes/bootstrap-token")["discovery_token"]
        self.nodes = []
        # Explicitly choose distinct ports for the two local data planes.
        ports = {app_port, self.origin.server_port}
        for index in range(2):
            port = unused_port()
            while port in ports:
                port = unused_port()
            ports.add(port)
            state = case.root / f"edge-{index}"
            state.mkdir(mode=0o700)
            token_file = state / "bootstrap-token"
            token_file.write_text(discovery)
            token_file.chmod(0o600)
            log = (state / "fixture.log").open("w+")
            case.addCleanup(log.close)
            self.nodes.append({"state": state, "port": port, "log": log,
                               "token": token_file, "process": None, "identity": None})
        case.addCleanup(self.stop)
        self.start()

    def close_origin(self):
        self.origin.shutdown()
        self.origin.server_close()

    def api(self, path, body=None):
        request = urllib.request.Request(
            f"{self.base_url}/api/v1/d/{path}",
            data=None if body is None else json.dumps(body).encode(),
            headers={"Content-Type": "application/json", "X-Access-Token": self.token},
        )
        with urllib.request.urlopen(request, timeout=5) as response:
            payload = json.loads(response.read())
        self.case.assertFalse(payload["error_msg"], f"fixture API failed: {path}")
        return payload["data"]

    def publish(self, version):
        self.route["origin_host"] = f"origin-{version}.test"
        self.api(f"proxy-routes/{self.route_id}/update", self.route)

    def start(self, indexes=(0, 1)):
        for index in indexes:
            node = self.nodes[index]
            self.case.assertIsNone(node["process"])
            node["process"] = subprocess.Popen(
                [self.binary, "run", "--server-url", self.base_url,
                 "--token-file", str(node["token"]), "--state-dir", str(node["state"]),
                 "--http-listen", f"127.0.0.1:{node['port']}", "--ofc-peer-port", "0"],
                env={**os.environ,
                     "HTTP_PROXY": "http://127.0.0.1:1", "HTTPS_PROXY": "http://127.0.0.1:1",
                     "ALL_PROXY": "http://127.0.0.1:1", "NO_PROXY": "127.0.0.1,localhost",
                     "http_proxy": "http://127.0.0.1:1", "https_proxy": "http://127.0.0.1:1",
                     "all_proxy": "http://127.0.0.1:1", "no_proxy": "127.0.0.1,localhost"},
                stdout=node["log"], stderr=subprocess.STDOUT,
            )

    def stop(self, indexes=(0, 1)):
        for index in indexes:
            node = self.nodes[index]
            process = node["process"]
            if process is not None:
                if process.poll() is None:
                    process.kill()
                process.wait(timeout=10)
                node["process"] = None

    def serves(self, version, indexes=(0, 1)):
        for index in indexes:
            node = self.nodes[index]
            process = node["process"]
            self.case.assertIsNotNone(process)
            self.case.assertIsNone(process.poll(), f"Edge {index} exited")
            connection = http.client.HTTPConnection("127.0.0.1", node["port"], timeout=2)
            try:
                connection.request("GET", "/fixture", headers={"Host": HOST})
                response = connection.getresponse()
                if response.status != 200 or response.read() != f"origin-{version}.test".encode():
                    return False
            except (OSError, http.client.HTTPException):
                return False
            finally:
                connection.close()
        return True

    def await_version(self, version, indexes=(0, 1)):
        self.case.until(lambda: self.serves(version, indexes),
                        f"Edge nodes {indexes} did not converge to origin {version}", timeout=45)

    def remember_identities(self):
        for node in self.nodes:
            identity = (node["state"] / "identity.json").read_bytes()
            parsed = json.loads(identity)
            self.case.assertTrue(bool(parsed.get("node_id")) and bool(parsed.get("agent_token")))
            node["identity"] = identity

    def assert_identities(self):
        expected = set()
        for node in self.nodes:
            identity = (node["state"] / "identity.json").read_bytes()
            # Do not print the private node token on assertion failure.
            self.case.assertTrue(identity == node["identity"], "Edge identity changed")
            expected.add(json.loads(identity)["node_id"])
        self.case.assertEqual(len(expected), 2)
        actual = {node["node_id"] for node in self.api("nodes/")}
        self.case.assertEqual(actual, expected, "registration was duplicated or lost")
