"""Portable, bounded launcher tests; no Docker daemon or persistent data."""
import os
import shlex
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "docker/entrypoints/valkey-storage.sh"


class ValkeyStorageModeTest(unittest.TestCase):
    def run_mode(self, *argv, health_status="ok", **config):
        with tempfile.TemporaryDirectory(prefix="valkey-modes-fixture-") as root:
            directory = Path(root)
            output = directory / "args"
            entrypoint = directory / "docker-entrypoint.sh"
            entrypoint.write_text("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$CAPTURE_ARGS\"\n")
            entrypoint.chmod(0o700)
            valkey_cli = directory / "valkey-cli"
            valkey_cli.write_text(
                "#!/bin/sh\n"
                "case \"$*\" in\n"
                "  \"--raw ping\") echo PONG ;;\n"
                "  \"--raw info persistence\") printf 'aof_last_write_status:%s\\n' \"$MOCK_AOF_STATUS\" ;;\n"
                "  *) exit 2 ;;\n"
                "esac\n"
            )
            valkey_cli.chmod(0o700)
            env = {
                "PATH": f"{directory}:{os.environ.get('PATH', '')}",
                "CAPTURE_ARGS": str(output),
                "MOCK_AOF_STATUS": health_status,
                **config,
            }
            result = subprocess.run(
                ["/bin/sh", str(SCRIPT), *argv], env=env, text=True,
                capture_output=True, timeout=5,
            )
            args = output.read_text().splitlines() if output.exists() else []
            if "--dir" in args:
                index = args.index("--dir") + 1
                directory = Path(args[index])
                self.assertEqual(directory.parent, Path("/dev/shm"))
                self.assertTrue(directory.name.startswith("openflare-valkey."))
                self.assertTrue(directory.is_dir())
                # The stub entrypoint exits before starting Valkey; cleanup
                # only this fixture's empty, uniquely named temp directory.
                directory.rmdir()
                args[index] = "/dev/shm/openflare-valkey.<unique>"
            return result, args

    def test_default_preserves_aof_behavior(self):
        result, args = self.run_mode()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(args, ["valkey-server", "--appendonly", "yes"])

    def test_persistent_mode_retains_auth_and_ignores_volatile_settings(self):
        result, args = self.run_mode(
            OPENFLARE_VALKEY_MODE="AOF",
            OPENFLARE_VALKEY_MAXMEMORY_MIB="invalid",
            REDIS_PASSWORD="fixture-only-password",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(args, [
            "valkey-server", "--appendonly", "yes",
            "--requirepass", "fixture-only-password",
        ])

    def test_memory_mode_is_enabled_explicitly_without_acknowledgment_variable(self):
        result, args = self.run_mode(OPENFLARE_VALKEY_MODE="MEMORY")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(args, [
            "valkey-server", "--appendonly", "no", "--save", "",
            "--dir", "/dev/shm/openflare-valkey.<unique>", "--maxmemory", "2048mb",
            "--maxmemory-policy", "noeviction",
        ])
        self.assertNotIn("/data", args)

    def test_memory_mode_isolated_from_old_aof_and_bounded(self):
        result, args = self.run_mode(
            OPENFLARE_VALKEY_MODE="MEMORY",
            OPENFLARE_VALKEY_MAXMEMORY_MIB="256",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(args, [
            "valkey-server", "--appendonly", "no", "--save", "",
            "--dir", "/dev/shm/openflare-valkey.<unique>", "--maxmemory", "256mb",
            "--maxmemory-policy", "noeviction",
        ])
        self.assertNotIn("/data", args)
        self.assertIn("cd \"$runtime_dir\"", SCRIPT.read_text())

    def test_memory_default_is_2048_mib_and_retains_auth(self):
        result, args = self.run_mode(
            OPENFLARE_VALKEY_MODE="MEMORY",
            REDIS_PASSWORD="fixture-only-password",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("2048mb", args)
        self.assertNotIn("0", args)
        self.assertEqual(args[-2:], ["--requirepass", "fixture-only-password"])

    def test_memory_mode_rejects_bad_limits(self):
        for limit in ("63", "-1", "xyz", "512MiB", "65537", "99999999999999999999999"):
            with self.subTest(limit=limit):
                result, args = self.run_mode(
                    OPENFLARE_VALKEY_MODE="MEMORY",
                    OPENFLARE_VALKEY_MAXMEMORY_MIB=limit,
                )
                self.assertEqual(result.returncode, 2)
                self.assertFalse(args)

    def test_explicit_larger_limit_is_configurable(self):
        result, args = self.run_mode(
            OPENFLARE_VALKEY_MODE="MEMORY",
            OPENFLARE_VALKEY_MAXMEMORY_MIB="2048",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("2048mb", args)
        self.assertNotIn("0", args)

    def test_explicit_zero_is_unlimited_and_empty_uses_default(self):
        for limit, expected in (("", "2048mb"), ("0", "0")):
            with self.subTest(limit=limit):
                result, args = self.run_mode(
                    OPENFLARE_VALKEY_MODE="MEMORY",
                    OPENFLARE_VALKEY_MAXMEMORY_MIB=limit,
                )
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn(expected, args)

    def test_invalid_mode_fails_closed(self):
        for mode in ("none", "rdb", "off", "volatile", "Memory", "aof", "memory"):
            with self.subTest(mode=mode):
                result, args = self.run_mode(OPENFLARE_VALKEY_MODE=mode)
                self.assertEqual(result.returncode, 2)
                self.assertFalse(args)

    def test_aof_healthcheck_rejects_failed_disk_writes(self):
        for status, expected in [("ok", 0), ("err", 1)]:
            with self.subTest(status=status):
                result, args = self.run_mode("healthcheck", health_status=status)
                self.assertEqual(result.returncode, expected, result.stderr)
                self.assertFalse(args)

    def test_memory_healthcheck_does_not_require_aof(self):
        result, args = self.run_mode(
            "healthcheck", health_status="err",
            OPENFLARE_VALKEY_MODE="MEMORY",
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(args)

    def test_recovery_overlay_refuses_volatile_mode(self):
        with tempfile.TemporaryDirectory(prefix="valkey-recovery-mode-") as root:
            result = subprocess.run(
                ["/bin/sh", str(ROOT / "scripts" / "valkey-lifecycle.sh")],
                cwd=root,
                env={**os.environ, "OPENFLARE_VALKEY_MODE": "MEMORY"},
                capture_output=True, text=True, timeout=5,
            )
        self.assertEqual(result.returncode, 2)
        self.assertIn("requires OPENFLARE_VALKEY_MODE=AOF", result.stderr)

    def test_aof_recovery_distinguishes_ambiguous_io_from_format_corruption(self):
        # Execute exactly the shell function used by the recovery script,
        # without invoking its destructive top-level recovery workflow.
        source = (ROOT / "scripts" / "valkey-lifecycle.sh").read_text()
        start = source.index("confirmed_corruption() {")
        end = source.index("\n}\n", start) + len("\n}")
        declaration = source[start:end]
        with tempfile.TemporaryDirectory(prefix="valkey-aof-classification-") as root:
            directory = Path(root)
            (directory / "appendonly.aof").write_bytes(b"not a real dataset")
            checker = directory / "valkey-check-aof"
            for output, expected in (
                ("AOF appendonly.aof is not valid. Use the --fix option to try fixing it.", 1),
                ("Failed to read from AOF appendonly.aof, aborting...", 1),
                ("AOF appendonly.aof format error", 0),
                ("0x            12ab: Expected prefix '$', got: '!'", 0),
                ("0x0: Expected prefix '*', got: '?'", 0),
                ("0x12: Expected to read 6 bytes, got 2 bytes", 1),
            ):
                with self.subTest(output=output):
                    checker.write_text(
                        "#!/bin/sh\nprintf '%s\\n' " + shlex.quote(output) + "\nexit 1\n"
                    )
                    checker.chmod(0o700)
                    result = subprocess.run(
                        ["/bin/sh", "-c", declaration + "\nconfirmed_corruption"],
                        cwd=directory,
                        env={"PATH": f"{directory}:{os.environ['PATH']}"},
                        capture_output=True, text=True, timeout=5,
                    )
                    self.assertEqual(result.returncode, expected, result.stderr)

    def test_compose_stacks_forward_mode_and_keep_existing_volume(self):
        for name, volume in [
            ("docker-compose.yaml", "openflare_redis_data:/data"),
            ("docker-compose.dev.yaml", "./data/valkey:/data"),
        ]:
            with self.subTest(name=name):
                compose = (ROOT / name).read_text()
                self.assertIn(
                    "./docker/entrypoints/valkey-storage.sh:/usr/local/bin/openflare-valkey-storage:ro",
                    compose,
                )
                self.assertIn("command: [\"/bin/sh\", \"/usr/local/bin/openflare-valkey-storage\"]", compose)
                self.assertIn(volume, compose)
                self.assertIn("OPENFLARE_VALKEY_MODE: ${OPENFLARE_VALKEY_MODE:-AOF}", compose)
                self.assertNotIn("OPENFLARE_VOLATILE_QUEUE_LOSS_ACK:", compose)
                self.assertIn("OPENFLARE_VALKEY_MAXMEMORY_MIB: ${OPENFLARE_VALKEY_MAXMEMORY_MIB:-2048}", compose)
                self.assertIn('test: ["CMD", "/bin/sh", "/usr/local/bin/openflare-valkey-storage", "healthcheck"]', compose)
                self.assertIn('max-size: "10m"', compose)
                self.assertIn('max-file: "3"', compose)


if __name__ == "__main__":
    unittest.main()
