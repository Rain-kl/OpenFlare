"""Isolated lifecycle tests using real Valkey and controlled df readings.

Run with VALKEY_TEST_BIN pointing to a directory containing valkey-server and
valkey-cli (8.0.11). Optional OPENFLARE_TEST_BIN enables integration on
loopback TCP ports with a temporary SQLite database. Set OPENFLARE_TEST_POSTGRES=1
to also use fresh, native PostgreSQL 17 (POSTGRES_TEST_BIN and POSTGRES_TEST_SHARE). No host disk filling or Docker.
"""
import hashlib
import json
import os
import socket
import sqlite3
import urllib.error
import urllib.request
from pathlib import Path
import subprocess
import tempfile
import time
import unittest

SCRIPT = Path(__file__).resolve().parents[2] / "scripts" / "valkey-lifecycle.sh"
BIN = Path(os.environ.get("VALKEY_TEST_BIN", "/usr/local/bin"))
GIB = 1024 * 1024


class ValkeyLifecycleTest(unittest.TestCase):
    def setUp(self):
        for name in ("valkey-server", "valkey-cli", "valkey-check-aof", "valkey-check-rdb"):
            if not (BIN / name).is_file():
                self.fail(f"Real test executable missing: {BIN / name}")
        self.tmp = tempfile.TemporaryDirectory(prefix="of-valkey-")
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.data = self.root / "data"
        self.data.mkdir()
        self.shims = self.root / "bin"
        self.shims.mkdir()
        self.disk = self.root / "available"
        self.socket = self.root / "valkey.sock"
        self.log = (self.root / "lifecycle.log").open("w+")
        self.addCleanup(self.log.close)
        self.env = dict(os.environ, PATH=f"{self.shims}:{BIN}:{os.environ['PATH']}",
                        TEST_DISK=str(self.disk), TEST_SOCKET=str(self.socket),
                        TEST_BIN=str(BIN))
        self.shim("df", """#!/bin/sh
printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\\n'
printf 'fixture 104857600 0 %s 0%% /data\\n' "$(cat "$TEST_DISK")"
""")
        self.shim("docker-entrypoint.sh", """#!/bin/sh
shift
# Override only the normal TCP listener, not the private recovery socket.
exec "$TEST_BIN/valkey-server" --port 0 --unixsocket "$TEST_SOCKET" "$@"
""")
        self.shim("valkey-cli", """#!/bin/sh
exec "$TEST_BIN/valkey-cli" -s "$TEST_SOCKET" -e "$@"
""")
        self.shim("sleep", "#!/bin/sh\nexec /bin/sleep 0.1\n")
        # Keep the real fsync semantics; report timing for slow storage hosts.
        self.shim("sync", """#!/bin/sh
echo "[fixture] sync begin: $*" >&2
/usr/bin/sync "$@"
status=$?
echo "[fixture] sync end: status=$status" >&2
exit "$status"
""")
        self.set_free(8 * GIB)
        self.process = None
        self.addCleanup(self.stop)

    def shim(self, name, content):
        path = self.shims / name
        path.write_text(content)
        path.chmod(0o755)

    def set_free(self, kib):
        # Atomic replacement avoids unrealistic partially read df output.
        temp = self.disk.with_suffix(".tmp")
        temp.write_text(str(kib))
        temp.replace(self.disk)

    def start(self):
        self.process = subprocess.Popen(["sh", str(SCRIPT)], cwd=self.data,
                                        env=self.env, stdout=self.log,
                                        stderr=subprocess.STDOUT)

    def cli(self, *args):
        return subprocess.run([str(BIN / "valkey-cli"), "-s", str(self.socket),
                               "-e", "--raw", *args], capture_output=True,
                              text=True, timeout=2)

    def ping(self):
        try:
            return self.cli("PING").stdout.strip() == "PONG"
        except subprocess.TimeoutExpired:
            return False

    def health(self):
        return subprocess.run(["sh", str(SCRIPT), "healthcheck"], cwd=self.data,
                              env=self.env, capture_output=True, timeout=3).returncode

    def until(self, condition, message, timeout=20):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            if condition():
                return
            time.sleep(0.05)
        self.log.seek(0)
        self.fail(f"{message}: {self.log.read()}")

    def wait_for_pressure_log(self, after):
        # Observe the lifecycle monitor itself, not just a separate healthcheck.
        # Old disk-pressure code could pass an immediate health assertion
        # before its own periodic loop had stopped the live broker.
        def observed():
            self.log.flush()
            output = (self.root / "lifecycle.log").read_bytes()[after:]
            return b"disk reserve low; leaving Valkey running" in output
        self.until(observed, "lifecycle monitor did not observe disk pressure")

    def stop(self):
        if self.process is not None and self.process.poll() is None:
            self.process.terminate()
            self.process.wait(timeout=8)

    def test_low_disk_keeps_live_aof_and_recovers_health(self):
        self.start()
        self.until(self.ping, "initial server did not start")
        self.assertEqual(self.health(), 0)
        self.assertEqual(self.cli("SET", "guard:test", "durable").stdout.strip(), "OK")
        log_offset = (self.root / "lifecycle.log").stat().st_size
        self.set_free(4 * GIB)
        self.until(lambda: self.health() != 0, "Valkey did not report low disk space")
        self.wait_for_pressure_log(log_offset)
        self.assertTrue(self.ping(), "healthy live broker was terminated under low disk")
        self.assertIsNone(self.process.poll())
        self.set_free(8 * GIB)
        self.until(lambda: self.health() == 0, "Valkey health did not recover", timeout=60)
        self.assertTrue(self.ping())
        self.assertEqual(self.cli("GET", "guard:test").stdout.strip(), "durable")

    def test_cold_start_waits_for_space(self):
        self.set_free(4 * GIB)
        self.start()
        time.sleep(0.4)
        self.assertFalse(self.ping())
        self.assertIsNone(self.process.poll())
        self.set_free(8 * GIB)
        self.until(self.ping, "cold start did not recover")
        self.assertEqual(self.health(), 0)

    def test_corrupt_aof_is_quarantined_and_empty_store_has_recovery_event(self):
        self.start()
        self.until(self.ping, "initial server did not start")
        self.assertEqual(self.cli("SET", "guard:test", "durable").stdout.strip(), "OK")
        self.stop()
        self.assertEqual(self.process.returncode, 0)
        increments = list((self.data / "appendonlydir").glob("*.incr.aof"))
        self.assertEqual(len(increments), 1)
        damaged = b"!" + increments[0].read_bytes()[1:]
        increments[0].write_bytes(damaged)
        self.start()
        self.until(self.ping, "corrupt AOF did not recover", timeout=60)
        self.assertEqual(self.cli("GET", "guard:test").stdout.strip(), "")
        event = self.cli("GET", "openflare:valkey:recovery").stdout.strip()
        self.assertTrue(event.startswith("./.openflare-quarantine."), event)
        archived = self.data / event / "appendonlydir" / increments[0].name
        self.assertEqual(archived.read_bytes(), damaged)
        self.assertEqual(self.health(), 0)
        self.assertFalse((self.data / ".openflare-recovery-pending").exists())
        self.stop()
        self.start()
        self.until(self.ping, "recovered store did not restart")
        self.assertEqual(self.cli("GET", "openflare:valkey:recovery").stdout.strip(), event)
        self.assertEqual(len(list(self.data.glob(".openflare-quarantine.*"))), 1)

    def test_corrupt_bulk_prefix_is_quarantined_without_losing_original(self):
        self.start()
        self.until(self.ping, "initial server did not start")
        self.assertEqual(self.cli("SET", "guard:bulk", "durable").stdout.strip(), "OK")
        self.stop()
        self.assertEqual(self.process.returncode, 0)
        (increment,) = (self.data / "appendonlydir").glob("*.incr.aof")
        original = increment.read_bytes()
        self.assertIn(b"\r\n$", original)
        damaged = original.replace(b"\r\n$", b"\r\n!", 1)
        increment.write_bytes(damaged)
        self.start()
        self.until(self.ping, "corrupted bulk prefix did not recover", timeout=60)
        event = self.cli("GET", "openflare:valkey:recovery").stdout.strip()
        self.assertTrue(event.startswith("./.openflare-quarantine."), event)
        archived = self.data / event / "appendonlydir" / increment.name
        self.assertEqual(archived.read_bytes(), damaged)
        self.assertEqual(self.cli("GET", "guard:bulk").stdout.strip(), "")

    def test_missing_aof_is_not_classified_as_corruption(self):
        self.start()
        self.until(self.ping, "initial server did not start")
        self.assertEqual(self.cli("SET", "guard:test", "durable").stdout.strip(), "OK")
        self.stop()
        increment, = (self.data / "appendonlydir").glob("*.incr.aof")
        increment.rename(increment.with_suffix(".missing"))
        self.start()
        self.until(lambda: self.process.poll() is not None, "missing AOF should fail closed")
        self.assertNotEqual(self.process.returncode, 0)
        self.assertFalse(list(self.data.glob(".openflare-quarantine.*")))
        self.assertTrue((self.data / "appendonlydir" / "appendonly.aof.manifest").is_file())
        self.assertTrue(increment.with_suffix(".missing").is_file())

    def test_interrupted_quarantine_resumes(self):
        self.start()
        self.until(self.ping, "initial server did not start")
        self.assertEqual(self.cli("SET", "guard:test", "durable").stdout.strip(), "OK")
        self.stop()
        pending = self.data / ".openflare-recovery-pending"
        pending.mkdir()
        (self.data / "appendonlydir").rename(pending / "appendonlydir")
        self.start()
        self.until(self.ping, "interrupted quarantine did not recover", timeout=60)
        event = self.cli("GET", "openflare:valkey:recovery").stdout.strip()
        self.assertTrue(event.startswith("./.openflare-quarantine."), event)
        self.assertTrue((self.data / event / "appendonlydir" / "appendonly.aof.manifest").is_file())
        self.assertFalse(pending.exists())
        self.assertEqual(self.cli("GET", "guard:test").stdout.strip(), "")


    def test_interrupted_private_store_corruption_is_recoverable(self):
        # The old store has already been quarantined; no new store was ever
        # exposed over TCP. A second failure during private initialization
        # must preserve the original bytes and allow a fresh attempt.
        self.start()
        self.until(self.ping, "initial store not ready")
        self.assertEqual(self.cli("SET", "guard:test", "original").stdout.strip(), "OK")
        self.stop()
        pending = self.data / ".openflare-recovery-pending"
        pending.mkdir()
        (self.data / "appendonlydir").rename(pending / "appendonlydir")
        original, = (pending / "appendonlydir").glob("*.incr.aof")
        original_bytes = original.read_bytes()
        (pending / "quarantined").touch()
        # The production event validates the exact six-character suffix.
        archive = self.data / ".openflare-quarantine.abc123"
        archive.mkdir()
        (pending / "event").write_text("./" + archive.name + "\n")
        # Build a real private AOF in a separate directory, then damage it
        # as if the interrupted private initialization wrote a torn record.
        attempt = self.root / "private-attempt"
        attempt.mkdir()
        private_socket = self.root / "private.sock"
        child = subprocess.Popen([str(BIN / "valkey-server"), "--port", "0",
                                  "--unixsocket", str(private_socket), "--appendonly", "yes",
                                  "--shutdown-on-sigterm", "nosave"], cwd=attempt,
                                 stdout=self.log, stderr=subprocess.STDOUT)
        def stop_private():
            if child.poll() is None:
                child.terminate()
                child.wait(timeout=10)
        self.addCleanup(stop_private)
        def private_cli(*args):
            return subprocess.run([str(BIN / "valkey-cli"), "-s", str(private_socket),
                                   "-e", "--raw", *args], capture_output=True,
                                  text=True, timeout=3).stdout.strip()
        def private_ready():
            try:
                return private_cli("PING") == "PONG"
            except subprocess.TimeoutExpired:
                return False
        self.until(private_ready, "private store not ready", timeout=60)
        self.assertEqual(private_cli("SET", "guard:unpublished", "attempt").strip(), "OK")
        stop_private()
        damaged_file, = (attempt / "appendonlydir").glob("*.incr.aof")
        damaged = b"!" + damaged_file.read_bytes()[1:]
        damaged_file.write_bytes(damaged)
        (attempt / "appendonlydir").rename(self.data / "appendonlydir")
        self.start()
        self.until(self.ping, "interrupted private store did not recover", timeout=60)
        self.assertEqual(self.cli("GET", "openflare:valkey:recovery").stdout.strip(),
                         "./" + archive.name)
        self.assertEqual((archive / "appendonlydir" / original.name).read_bytes(), original_bytes)
        failed_attempt, = archive.glob("recovery-attempt.*/appendonlydir/" + damaged_file.name)
        self.assertEqual(failed_attempt.read_bytes(), damaged)
        self.assertEqual(self.cli("GET", "guard:test").stdout.strip(), "")
        self.assertEqual(self.cli("GET", "guard:unpublished").stdout.strip(), "")

    @unittest.skipUnless(os.environ.get("OPENFLARE_TEST_ENOSPC_SO"), "set native fault injection library")
    def test_aof_write_enospc_fails_health_and_recovers(self):
        marker = self.root / "inject-enospc"
        self.env.update(LD_PRELOAD=os.environ["OPENFLARE_TEST_ENOSPC_SO"],
                        OPENFLARE_TEST_AOF_ROOT=str(self.data),
                        OPENFLARE_TEST_ENOSPC_MARKER=str(marker))
        self.start()
        self.until(self.ping, "initial Valkey not ready")
        self.assertEqual(self.cli("SET", "guard:durable", "before").stdout.strip(), "OK")
        marker.touch()
        try:
            acknowledged = self.cli("SET", "guard:pressure", "fixture")
            self.assertEqual(acknowledged.stdout.strip(), "OK", acknowledged.stderr)
            self.until(lambda: "aof_last_write_status:err" in self.cli("INFO", "persistence").stdout,
                       "Valkey did not report the injected AOF write ENOSPC")
            self.assertNotEqual(self.health(), 0)
            # Cross the stop threshold *while AOF remains unwritable*.
            # The old implementation terminated Valkey and could lose already
            # acknowledged but unflushed Asynq jobs at this exact boundary.
            log_offset = (self.root / "lifecycle.log").stat().st_size
            self.set_free(4 * GIB)
            self.until(lambda: self.health() != 0, "low disk was not reported")
            self.wait_for_pressure_log(log_offset)
            # Valkey deliberately returns MISCONF to PING while its AOF is
            # unwritable. That is a fail-closed response, not an exited process.
            self.assertIsNone(self.process.poll(), "wrapper exited with AOF still unwritable")
            self.assertIn("aof_last_write_status:err", self.cli("INFO", "persistence").stdout)
            self.assertIn("MISCONF", self.cli("PING").stderr)
        finally:
            marker.unlink(missing_ok=True)
            self.set_free(8 * GIB)
        self.until(lambda: "aof_last_write_status:ok" in self.cli("INFO", "persistence").stdout,
                   "Valkey did not resume AOF writes", timeout=30)
        self.until(lambda: self.health() == 0, "Valkey health did not recover", timeout=60)
        self.assertEqual(self.cli("GET", "guard:durable").stdout.strip(), "before")
        self.assertEqual(self.cli("GET", "guard:pressure").stdout.strip(), "fixture")
        self.assertEqual(self.cli("SET", "guard:after", "after").stdout.strip(), "OK")
        self.assertFalse(list(self.data.glob(".openflare-quarantine.*")))
        # A previously acknowledged write must remain durable across a real
        # broker restart after the AOF write failure and recovery.
        self.stop()
        self.assertEqual(self.process.returncode, 0)
        self.start()
        self.until(self.ping, "Valkey did not restart from recovered AOF", timeout=60)
        self.assertEqual(self.cli("GET", "guard:durable").stdout.strip(), "before")
        self.assertEqual(self.cli("GET", "guard:pressure").stdout.strip(), "fixture")
        self.assertEqual(self.cli("GET", "guard:after").stdout.strip(), "after")

    @unittest.skipUnless(os.environ.get("OPENFLARE_TEST_BIN"), "set OPENFLARE_TEST_BIN for the full process integration")
    def test_control_plane_recovers_after_corruption(self):
        self.check_control_plane_recovery()

    @unittest.skipUnless(os.environ.get("OPENFLARE_TEST_BIN") and os.environ.get("OPENFLARE_TEST_POSTGRES") == "1",
                         "enable the isolated PostgreSQL integration explicitly")
    def test_control_plane_postgres_recovers_after_corruption(self):
        self.check_control_plane_recovery(postgres=True)

    @unittest.skipUnless(os.environ.get("OPENFLARE_TEST_BIN") and os.environ.get("OPENFLARE_TEST_POSTGRES") == "1"
                         and os.environ.get("OPENFLARE_TEST_EDGE_BIN"),
                         "enable the native server, PostgreSQL and Edge binaries explicitly")
    def test_full_stack_startup_and_node_recovery(self):
        self.check_control_plane_recovery(postgres=True, edges=True)

    def start_postgres_fixture(self):
        # Native, unprivileged PostgreSQL; never use an external DSN or an
        # existing database directory. All SQL is issued over a private socket.
        pg_bin = Path(os.environ["POSTGRES_TEST_BIN"]).resolve()
        share = Path(os.environ["POSTGRES_TEST_SHARE"]).resolve()
        pg_env = dict(os.environ, HOME=str(self.root))
        libpath = os.environ.get("POSTGRES_TEST_LD_LIBRARY_PATH")
        if libpath:
            pg_env["LD_LIBRARY_PATH"] = libpath
        wrapper = os.environ.get("POSTGRES_TEST_NSS_WRAPPER")
        if wrapper:
            passwd, group = self.root / "pg.passwd", self.root / "pg.group"
            passwd.write_text(Path("/etc/passwd").read_text() +
                              f"fixturepg:x:{os.getuid()}:{os.getgid()}:Fixture:{self.root}:/bin/sh\n")
            group.write_text(Path("/etc/group").read_text() +
                             f"fixturepg:x:{os.getgid()}:\n")
            pg_env.update(LD_PRELOAD=wrapper, NSS_WRAPPER_PASSWD=str(passwd),
                          NSS_WRAPPER_GROUP=str(group))
        if os.getuid() == 0:
            self.fail("native PostgreSQL tests require an unprivileged user")
        pg_data = self.root / "postgres"
        sockdir = self.root / "pgsocket"
        sockdir.mkdir(mode=0o700)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            port = sock.getsockname()[1]
        pglog = self.root / "postgres.log"

        def run(*args, timeout=30, **kwargs):
            try:
                return subprocess.run([str(pg_bin / args[0]), *args[1:]], env=pg_env,
                                      check=True, text=True, timeout=timeout, **kwargs)
            except (subprocess.CalledProcessError, subprocess.TimeoutExpired) as error:
                self.fail(f"native PostgreSQL {args[0]} failed: {error}; "
                          f"stdout={error.stdout!r}; stderr={error.stderr!r}")

        password = self.root / "pg.password"
        password.write_text("isolated-test-only\n")
        password.chmod(0o600)
        run("initdb", "-D", str(pg_data), "-L", str(share), "-U", "recovery",
            "--auth-local=trust", "--auth-host=scram-sha-256", "--pwfile=" + str(password),
            "--no-locale", "--encoding=UTF8", capture_output=True, timeout=120)
        password.unlink()

        def start_pg():
            run("pg_ctl", "-D", str(pg_data), "-l", str(pglog), "-o",
                f"-h 127.0.0.1 -k {sockdir} -p {port} -c jit=off -c shared_buffers=16MB -c max_connections=30",
                "-w", "start", capture_output=True)

        def stop_pg():
            if (pg_data / "postmaster.pid").exists():
                run("pg_ctl", "-D", str(pg_data), "-m", "fast", "-w", "stop",
                    capture_output=True)

        self.addCleanup(stop_pg)
        start_pg()
        run("createdb", "-h", str(sockdir), "-p", str(port), "-U", "recovery",
            "recovery", capture_output=True)

        def sql(query):
            return run("psql", "-X", "-v", "ON_ERROR_STOP=1", "-h", str(sockdir),
                       "-p", str(port), "-U", "recovery", "-d", "recovery",
                       "-At", "-F", "|", "-c", query, capture_output=True).stdout.strip()

        self.assertEqual(int(sql("SHOW server_version_num")) // 10000, 17)
        self.start_pg, self.stop_pg = start_pg, stop_pg
        return port, sql

    def check_control_plane_recovery(self, postgres=False, edges=False):
        def free_port():
            with socket.socket() as sock:
                sock.bind(("127.0.0.1", 0))
                return sock.getsockname()[1]

        redis_port, app_port = free_port(), free_port()
        while app_port == redis_port:
            app_port = free_port()
        self.shim("docker-entrypoint.sh", """#!/bin/sh
shift
exec "$TEST_BIN/valkey-server" --bind 127.0.0.1 --port "$TEST_PORT" --unixsocket "$TEST_SOCKET" "$@"
""")
        self.env["TEST_PORT"] = str(redis_port)
        db_path = self.root / "control.db"
        app_env = {
            "PATH": os.environ["PATH"], "HOME": str(self.root),
            "CONFIG_PATH": str(self.root / "absent-config.yaml"),
            "APP_ENV": "production", "APP_NAME": "recovery-test",
            "APP_ADDR": f"127.0.0.1:{app_port}", "APP_API_PREFIX": "/api",
            "APP_SESSION_COOKIE_NAME": "test_session",
            "APP_SESSION_SECRET": "isolated-test-only-session-secret",
            "APP_GRACEFUL_SHUTDOWN_TIMEOUT": "10",
            "DB_ENABLED": "false", "SQLITE_PATH": str(db_path),
            "REDIS_ENABLED": "true", "REDIS_ADDR": f"127.0.0.1:{redis_port}",
            "CLICKHOUSE_ENABLED": "false", "WORKER_CONCURRENCY": "1",
            "LOG_LEVEL": "error", "LOG_OUTPUT": "stdout",
        }
        if postgres:
            pg_port, pg_sql = self.start_postgres_fixture()
            app_env.update(DB_ENABLED="true", DB_HOST="127.0.0.1",
                           DB_PORT=str(pg_port), DB_USERNAME="recovery",
                           DB_NAME="recovery", DB_PASSWORD="isolated-test-only")
            if edges:
                # Exercise the configured replica pool initialization and
                # resolver routing against the same disposable database.
                # This is not a physical replication fixture.
                app_env["DB_REPLICAS"] = json.dumps([{"host": "127.0.0.1", "port": pg_port}])

        def insert_task():
            query = """INSERT INTO w_task_executions
                (id, task_id, task_type, status, retryable, payload, log, created_at, updated_at)
                VALUES (101, 'recovery-missing-task', 'test:recovery', 'pending', TRUE,
                        'durable-payload', 'durable-log', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)"""
            if postgres:
                pg_sql(query)
            else:
                with sqlite3.connect(db_path) as database:
                    database.execute(query)

        def read_task():
            query = """SELECT status, retryable, payload, log, error_message
                FROM w_task_executions WHERE task_id='recovery-missing-task'"""
            if postgres:
                status, retryable, payload, log, err = pg_sql(query).split("|", 4)
                return status, int(retryable == "t"), payload, log, err
            with sqlite3.connect(db_path) as database:
                return database.execute(query).fetchone()

        app_log = (self.root / "control.log").open("w+")
        self.addCleanup(app_log.close)
        app = None

        def stop_app():
            if app is not None and app.poll() is None:
                app.terminate()
                try:
                    app.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    app.kill()
                    app.wait(timeout=5)

        self.addCleanup(stop_app)

        app_log_offset = 0

        def start_app(recovery=True):
            nonlocal app_log_offset
            app_log.flush()
            app_log_offset = (self.root / "control.log").stat().st_size
            args = [os.environ["OPENFLARE_TEST_BIN"], "all"]
            if recovery:
                args.append("--recover-valkey")
            return subprocess.Popen(args,
                                    cwd=self.root, env=app_env, stdout=app_log,
                                    stderr=subprocess.STDOUT)

        def startup_log():
            with (self.root / "control.log").open("rb") as stream:
                stream.seek(app_log_offset)
                return stream.read().decode(errors="replace")

        def request(path, data=None):
            api_path = path if path.startswith("/") else f"/api/{path}"
            req = urllib.request.Request(f"http://127.0.0.1:{app_port}{api_path}",
                                         data=None if data is None else json.dumps(data).encode(),
                                         headers={"Content-Type": "application/json"})
            try:
                with urllib.request.urlopen(req, timeout=3) as response:
                    return response.status, json.loads(response.read())
            except urllib.error.HTTPError as error:
                with error:
                    return error.code, json.loads(error.read())
            except (OSError, urllib.error.URLError):
                return 0, {}

        def app_ready():
            if app.poll() is not None:
                app_log.seek(0)
                self.fail(f"Control Plane exited {app.returncode}: {app_log.read()[-3000:]}")
            return request("/readyz")[0] == 200

        def challenge():
            status, body = request("cap/challenge", {"scope": "recovery-test"})
            self.assertEqual(status, 200, body)
            return body["data"]

        def solve(challenge):
            def fnv(state, text):
                for byte in text.encode():
                    state = ((state ^ byte) * 16777619) & 0xFFFFFFFF
                return state

            def prng(state, length):
                result = ""
                while len(result) < length:
                    state ^= (state << 13) & 0xFFFFFFFF
                    state ^= state >> 17
                    state ^= (state << 5) & 0xFFFFFFFF
                    result += f"{state:08x}"
                return result[:length]

            token = challenge["token"]
            params = challenge["challenge"]
            initial = fnv(2166136261, token)
            solutions = []
            for index in range(1, params["c"] + 1):
                seed = fnv(initial, str(index))
                salt = prng(seed, params["s"])
                target = prng(fnv(seed, "d"), params["d"])
                for nonce in range(1000000):
                    if hashlib.sha256(f"{salt}{nonce}".encode()).hexdigest().startswith(target):
                        solutions.append(nonce)
                        break
                else:
                    self.fail("test challenge could not be solved within the reference limit")
            return {"scope": "recovery-test", "token": token, "solutions": solutions}

        if postgres:
            # The database exists, but its process is deliberately unavailable
            # when the Control Plane starts. Valkey may become ready first.
            self.stop_pg()
        app = start_app()
        if postgres:
            def waiting_for_postgres():
                return (app.poll() is not None
                        or "[PostgreSQL] waiting for dependency" in
                        startup_log())

            self.until(waiting_for_postgres, "Control Plane did not attempt PostgreSQL startup", timeout=20)
            self.assertIsNone(app.poll(), "Control Plane exited before PostgreSQL became ready")
        else:
            time.sleep(0.5)
        self.assertIsNone(app.poll(), "Control Plane failed before dependency became ready")
        self.assertNotEqual(request("health")[0], 200)
        self.start()
        self.until(self.ping, "initial Valkey did not start")
        if postgres:
            self.assertNotEqual(request("health")[0], 200)
            self.start_pg()
        self.until(app_ready, "Control Plane did not start after delayed dependencies", timeout=90)
        proof = solve(challenge())
        self.assertEqual(request("cap/redeem", proof)[0], 200)

        if edges:
            from native_edge_pair import NativeEdgePair
            pair = NativeEdgePair(self, app_port, pg_sql)
            pair.await_version(1)
            pair.remember_identities()
            pair.assert_identities()
            print("PASS two native Rust Edge nodes enrolled through actual Control Plane", flush=True)

            # A database failure must make the API unready without destroying
            # the last-good data plane or requiring a Control Plane restart.
            self.stop_pg()
            self.until(lambda: request("/readyz")[0] == 503, "database outage was not reflected in readiness", timeout=15)
            self.assertIsNone(app.poll())
            pair.await_version(1)
            self.start_pg()
            self.until(app_ready, "Control Plane did not recover its PostgreSQL connection", timeout=30)
            pair.publish(2)
            pair.await_version(2)
            print("PASS live PostgreSQL outage, readiness recovery and both nodes synchronized", flush=True)

            # Crash the Control Plane, stop both dependencies and cold-start
            # both Edge processes while no Control Plane can answer.
            app.kill()
            app.wait(timeout=10)
            self.stop_pg()
            self.stop()
            pair.stop()
            pair.start()
            pair.await_version(2)
            self.assertNotEqual(request("/readyz")[0], 200)
            print("PASS both Edge nodes cold-started before Control Plane and dependencies", flush=True)

            # Reverse the initial dependency order: PostgreSQL first, Valkey last.
            app = start_app()
            self.until(waiting_for_postgres, "Control Plane did not wait for PostgreSQL", timeout=20)
            self.assertIsNone(app.poll())
            self.start_pg()
            self.until(lambda: app.poll() is not None or "[Redis] waiting for dependency" in
                       startup_log(),
                       "Control Plane did not wait for Valkey", timeout=20)
            self.assertIsNone(app.poll())
            self.assertNotEqual(request("/readyz")[0], 200)
            self.start()
            self.until(self.ping, "Valkey did not restart")
            self.until(app_ready, "Control Plane did not recover after all dependencies returned", timeout=90)
            pair.publish(3)
            pair.await_version(3)
            pair.assert_identities()
            print("PASS reversed dependency order, automatic node synchronization and identity retention", flush=True)

            # A node missing a publication notification must catch up via
            # normal enrollment/heartbeat reconciliation, not force-sync.
            pair.stop((1,))
            pair.publish(4)
            pair.await_version(4, (0,))
            pair.start((1,))
            pair.await_version(4)
            pair.assert_identities()
            print("PASS late node catches up after missing publication without force sync", flush=True)
            return

        # A healthy broker stays live at the low-space threshold, rather
        # than risking buffered acknowledged AOF writes on SIGTERM.
        unredeemed = solve(challenge())
        log_offset = (self.root / "lifecycle.log").stat().st_size
        self.set_free(4 * GIB)
        self.until(lambda: self.health() != 0, "Valkey did not report disk pressure")
        self.wait_for_pressure_log(log_offset)
        self.assertTrue(self.ping(), "Valkey was stopped despite unflushed writes")
        self.assertIsNone(app.poll(), "Control Plane exited during ordinary disk pressure")
        # Cap challenges/redeems moved to the primary SQL database, so
        # Redis disk pressure must no longer disable anti-bot issuance.
        proof_without_broker = solve(challenge())
        self.assertEqual(request("cap/redeem", proof_without_broker)[0], 200)
        self.assertEqual(request("cap/redeem", proof_without_broker)[0], 400)
        self.set_free(8 * GIB)
        self.until(lambda: self.health() == 0, "Valkey did not recover after disk pressure")
        self.assertTrue(self.ping())
        self.until(lambda: request("/readyz")[0] == 200,
                   "Control Plane readiness did not recover after disk pressure", timeout=30)
        self.assertIsNone(app.poll(), "ordinary Valkey pressure forced Control Plane exit")
        self.assertEqual(self.cli("GET", "openflare:valkey:recovery").stdout.strip(), "")
        self.assertEqual(request("cap/redeem", unredeemed)[0], 200)
        self.assertEqual(request("cap/redeem", proof)[0], 400)
        self.assertFalse(list(self.data.glob(".openflare-quarantine.*")))

        insert_task()
        self.stop()
        increment, = (self.data / "appendonlydir").glob("*.incr.aof")
        damaged = b"!" + increment.read_bytes()[1:]
        increment.write_bytes(damaged)
        self.start()
        self.until(self.ping, "Valkey did not recover", timeout=60)
        self.until(lambda: app.poll() is not None, "Control Plane did not exit for recovery", timeout=60)
        self.assertEqual(app.returncode, 0)
        app = start_app()
        self.until(app_ready, "Control Plane did not restart", timeout=60)
        row = read_task()
        self.assertEqual(row[:4], ("failed", 0, "durable-payload", "durable-log"))
        self.assertIn("outcome unknown", row[4])
        self.assertEqual(self.cli("GET", "openflare:valkey:recovery").stdout.strip(), "")
        self.assertEqual(request("cap/redeem", proof)[0], 400)
        self.assertEqual(request("cap/redeem", solve(challenge()))[0], 200)

        # Default installations must not react to a recovery marker belonging
        # to an unrelated service using the same Redis.
        stop_app()
        foreign_marker = "./.openflare-quarantine.Abc123"
        self.assertEqual(self.cli("SET", "openflare:valkey:recovery", foreign_marker).stdout.strip(), "OK")
        app = start_app(recovery=False)
        self.until(app_ready, "default server did not start", timeout=60)
        # Exceed the 5-second recovery-probe interval.
        time.sleep(6)
        self.assertIsNone(app.poll(), "default server reacted to a foreign recovery marker")
        self.assertEqual(self.cli("GET", "openflare:valkey:recovery").stdout.strip(), foreign_marker)



if __name__ == "__main__":
    unittest.main()
