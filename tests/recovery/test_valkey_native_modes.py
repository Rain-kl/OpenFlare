"""Real Valkey 8 and Asynq restart tests in isolated loopback fixtures, no Docker."""

import hashlib
import os
from pathlib import Path
import shutil
import socket
import subprocess
import tempfile
import time
import unittest

ROOT = Path(__file__).resolve().parents[2]
LAUNCHER = ROOT / "docker/entrypoints/valkey-storage.sh"
ASYNQ_FIXTURE = ROOT / "tests/recovery/fixtures/asynq_queue_probe.go"


class NativeValkeyModes(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        location = os.environ.get("VALKEY_TEST_BIN", "")
        cls.server_binary = Path(location) / "valkey-server"
        cls.cli_binary = Path(location) / "valkey-cli"
        if not (cls.server_binary.is_file() and cls.cli_binary.is_file()):
            raise unittest.SkipTest("VALKEY_TEST_BIN with valkey-server and valkey-cli is required")

    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="openflare-valkey-native-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.volume = self.root / "volume"
        self.volume.mkdir()
        self.shim = self.root / "bin"
        self.shim.mkdir()
        entrypoint = self.shim / "docker-entrypoint.sh"
        entrypoint.write_text(
            "#!/bin/sh\n"
            'test "$1" = valkey-server || exit 2\n'
            "shift\n"
            'exec "$VALKEY_SERVER_BIN" "$@" --bind 127.0.0.1 '
            '--port "$VALKEY_TEST_PORT" --protected-mode yes '
            '--daemonize no --logfile "$VALKEY_TEST_LOG"\n'
        )
        entrypoint.chmod(0o700)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            self.port = sock.getsockname()[1]
        self.env = {
            "PATH": f"{self.shim}:{os.environ['PATH']}",
            "VALKEY_SERVER_BIN": str(self.server_binary),
            "VALKEY_TEST_PORT": str(self.port),
            "VALKEY_TEST_LOG": str(self.root / "valkey.log"),
        }
        self.process = None
        self.runtime_dir = None
        self.addCleanup(self.stop)
        self.asynq = self.root / "asynq-probe"

    def cli(self, *args, timeout=4):
        result = subprocess.run(
            [str(self.cli_binary), "-h", "127.0.0.1", "-p", str(self.port), "--raw", *args],
            text=True, capture_output=True, timeout=timeout,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        return result.stdout.strip()

    def start(self, mode=None, limit=None):
        self.assertIsNone(self.process)
        settings = {**os.environ, **self.env}
        settings.pop("OPENFLARE_VALKEY_MODE", None)
        settings.pop("OPENFLARE_VALKEY_MAXMEMORY_MIB", None)
        if mode:
            settings["OPENFLARE_VALKEY_MODE"] = mode
        if limit is not None:
            settings["OPENFLARE_VALKEY_MAXMEMORY_MIB"] = str(limit)
        self.process = subprocess.Popen(
            ["/bin/sh", str(LAUNCHER)], cwd=self.volume, env=settings,
            stdout=subprocess.DEVNULL, stderr=subprocess.PIPE,
            start_new_session=True,
        )
        end = time.monotonic() + 10
        while time.monotonic() < end:
            if self.process.poll() is not None:
                error = self.process.stderr.read().decode(errors="replace")[-1200:]
                raise AssertionError(f"Valkey exited during startup: {error}")
            try:
                if self.cli("PING", timeout=1) == "PONG":
                    if mode == "MEMORY":
                        runtime_dir = Path(self.cli("CONFIG", "GET", "dir").splitlines()[-1])
                        self.assertEqual(runtime_dir.parent, Path("/dev/shm"))
                        self.assertTrue(runtime_dir.name.startswith("openflare-valkey."))
                        self.runtime_dir = runtime_dir
                    return
            except (AssertionError, subprocess.TimeoutExpired):
                pass
            time.sleep(0.1)
        self.fail("Valkey startup timeout")

    def stop(self):
        if self.process is None:
            return
        try:
            if self.process.poll() is None:
                self.cli("SHUTDOWN", timeout=8)
        except (AssertionError, subprocess.TimeoutExpired):
            pass  # SHUTDOWN normally closes the client socket before reply.
        try:
            self.process.wait(timeout=8)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.wait(timeout=3)
        self.process.stderr.close()
        self.process = None
        if self.runtime_dir is not None:
            runtime_dir = self.runtime_dir
            self.runtime_dir = None
            self.assertTrue(runtime_dir.is_dir())
            self.assertEqual(list(runtime_dir.iterdir()), [], "MEMORY unexpectedly wrote persistence files")
            runtime_dir.rmdir()

    def compiled_asynq(self):
        if self.asynq.exists():
            return
        if not shutil.which("go"):
            self.skipTest("go is required for the native Asynq probe")
        subprocess.run(
            ["go", "build", "-o", str(self.asynq), str(ASYNQ_FIXTURE)],
            cwd=ROOT, check=True, timeout=75,
            env={**os.environ, "CGO_ENABLED": "0", "GOMAXPROCS": "2"},
            capture_output=True,
        )

    def queue(self, action):
        self.compiled_asynq()
        result = subprocess.run(
            [str(self.asynq), action, f"127.0.0.1:{self.port}"],
            text=True, capture_output=True, timeout=8,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        return result.stdout.strip()

    def footprint(self):
        return {
            p.relative_to(self.volume).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest()
            for p in self.volume.rglob("*") if p.is_file()
        }

    def test_persistent_default_and_opt_in_memory_restart(self):
        self.start()  # No environment mode: must persist to disk.
        self.assertIn("aof_enabled:1", self.cli("INFO", "persistence"))
        self.assertEqual(self.cli("SET", "fixture:data", "durable"), "OK")
        self.assertEqual(self.queue("enqueue"), "ENQUEUED")
        self.stop()
        durable = self.footprint()
        self.assertTrue(any("aof" in p for p in durable), durable)

        self.start()
        self.assertEqual(self.cli("GET", "fixture:data"), "durable")
        self.assertEqual(self.queue("check"), "FOUND")
        self.stop()
        durable = self.footprint()

        self.start("MEMORY")
        self.assertIn("aof_enabled:0", self.cli("INFO", "persistence"))
        self.assertEqual(self.cli("CONFIG", "GET", "save"), "save")
        self.assertEqual(Path(self.cli("CONFIG", "GET", "dir").splitlines()[-1]).parent, Path("/dev/shm"))
        self.assertEqual(self.cli("CONFIG", "GET", "maxmemory").splitlines()[-1], str(2048 * 1024 * 1024))
        self.assertEqual(self.cli("CONFIG", "GET", "maxmemory-policy").splitlines()[-1], "noeviction")
        self.assertEqual(self.cli("EXISTS", "fixture:data"), "0")
        self.assertEqual(self.queue("check"), "MISSING")
        self.assertEqual(self.cli("SET", "fixture:data", "ephemeral"), "OK")
        self.assertEqual(self.queue("enqueue"), "ENQUEUED")
        self.stop()
        self.assertEqual(self.footprint(), durable, "MEMORY mode modified retained AOF volume")

        self.start("MEMORY")
        self.assertEqual(self.cli("EXISTS", "fixture:data"), "0")
        self.assertEqual(self.queue("check"), "MISSING")
        self.stop()
        self.assertEqual(self.footprint(), durable)

        # The retained disk image is deliberately stale. Switching back to it
        # can revive old jobs: this is a migration hazard, not a safe rollback.
        self.start()
        self.assertEqual(self.cli("GET", "fixture:data"), "durable")
        self.assertEqual(self.queue("check"), "FOUND")
        self.stop()
        print("PASS: AOF survives restart; MEMORY loses queued Asynq work and never modifies AOF; re-enabling AOF revives stale queue")

    def test_explicit_memory_limits(self):
        self.start("MEMORY", limit=1024)
        self.assertEqual(self.cli("CONFIG", "GET", "maxmemory").splitlines()[-1], str(1024 * 1024 * 1024))
        self.stop()
        self.start("MEMORY", limit=0)
        self.assertEqual(self.cli("CONFIG", "GET", "maxmemory").splitlines()[-1], "0")
        self.stop()
        print("PASS: configurable MEMORY caps 1024 MiB and unlimited 0")

    def test_invalid_mode_rejected_before_start(self):
        result = subprocess.run(
            ["/bin/sh", str(LAUNCHER)],
            cwd=self.volume, text=True, capture_output=True, timeout=5,
            env={**os.environ, **self.env, "OPENFLARE_VALKEY_MODE": "memory"},
        )
        self.assertEqual(result.returncode, 2)
        self.assertIn("AOF or MEMORY", result.stderr)


if __name__ == "__main__":
    unittest.main()
