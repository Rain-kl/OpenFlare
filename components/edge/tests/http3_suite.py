"""Run the bounded, repeatable HTTP/3 protocol + Edge product acceptance.

From an isolated OpenFlare worktree:

    python3 -m venv .local/http3/venv
    .local/http3/venv/bin/python -m pip install -r components/edge/tests/requirements-http3-conformance.txt
    .local/http3/venv/bin/python components/edge/tests/http3_suite.py

Tests RFC 9114/9204/9000/9001/9002 behavior through Rust, h3spec 0.1.15,
independent HTTP/3/QPACK and QUIC transport/TLS aioquic clients,
HTTP/2/HTTP/1.1 fallback, WAF and cache.
Only binds local loopback services. Does NOT run soak/load tests, deploy,
or alter any live service. Logs are retained under worktree .local/http3/.
"""
import importlib.util
import os
from pathlib import Path
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[3]
LOCAL = ROOT / ".local" / "http3"
OUT = LOCAL / "evidence" / "comprehensive-suite"
EDGE = ROOT / "components" / "edge"


def run(label: str, cmd: list[str], env: dict[str, str], timeout: int) -> None:
    log_file = OUT / f"{label}.log"
    print(f"RUN {label}", flush=True)
    started = time.monotonic()
    with log_file.open("w") as stream:
        try:
            result = subprocess.run(
                cmd,
                cwd=ROOT,
                env=env,
                stdout=stream,
                stderr=subprocess.STDOUT,
                timeout=timeout,
                check=False,
            )
        except subprocess.TimeoutExpired as exc:
            raise RuntimeError(f"{label} exceeded bounded deadline; see {log_file}") from exc
    duration = round(time.monotonic() - started, 1)
    if result.returncode:
        raise AssertionError(
            f"{label} failed, exit {result.returncode} after {duration}s "
            f"(log {log_file}):\n{log_file.read_text()[-4500:]}"
        )
    for line in log_file.read_text().splitlines():
        if line.startswith(("test result:", "PASS ", "COMPREHENSIVE_PROTOCOL_ACCEPTANCE_PASS")):
            print("  " + line, flush=True)
    print(f"PASS {label}: {duration}s", flush=True)


def main() -> None:
    for module in ("aioquic", "pylsqpack"):
        if importlib.util.find_spec(module) is None:
            raise SystemExit(
                f"Missing {module}: use a worktree .local/http3 Python venv "
                "with components/edge/tests/requirements-http3-conformance.txt"
            )
    OUT.mkdir(parents=True, exist_ok=True)
    target = LOCAL / "cargo-target"
    env = {
        **os.environ,
        "CARGO_TARGET_DIR": str(target),
        "CARGO_INCREMENTAL": "0",
        "CARGO_PROFILE_DEV_DEBUG": "0",
        "CARGO_PROFILE_TEST_DEBUG": "0",
        "NO_PROXY": "*",
        "no_proxy": "*",
    }
    manifest = str(EDGE / "Cargo.toml")
    h3_manifest = str(EDGE / "vendor" / "h3" / "Cargo.toml")
    run(
        "h3-rust",
        ["cargo", "test", "--manifest-path", h3_manifest, "--", "--test-threads=1"],
        env,
        160,
    )
    run(
        "edge-rust",
        ["cargo", "test", "--locked", "--manifest-path", manifest, "--", "--test-threads=1"],
        env,
        130,
    )
    run(
        "edge-build",
        [
            "cargo", "build", "--locked", "--manifest-path", manifest,
            "--bin", "openflare-edge", "--example", "http3_probe",
        ],
        env,
        160,
    )
    edge = str(target / "debug" / "openflare-edge")
    probe = str(target / "debug" / "examples" / "http3_probe")
    run(
        "rfc-wire",
        [
            sys.executable,
            str(EDGE / "tests" / "http3_rfc_conformance.py"),
            "--edge", edge, "--probe", probe, "--wire-vectors",
        ],
        env,
        150,
    )
    run(
        "product-fallback-security",
        [
            sys.executable, str(EDGE / "tests" / "http3_runtime.py"),
            edge, probe, "--quick",
        ],
        env,
        135,
    )
    print(f"ALL_BOUNDED_HTTP3_SUITE_GATES_PASS\nEvidence: {OUT}", flush=True)


if __name__ == "__main__":
    main()
