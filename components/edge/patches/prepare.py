#!/usr/bin/env python3
"""Stage a disposable Edge build next to the stock crate. Print its manifest directory."""

import hashlib
import io
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import tomllib
import urllib.request

PATCHES = Path(__file__).resolve().parent
EDGE = PATCHES.parent
REGISTRY = "registry+https://github.com/rust-lang/crates.io-index"


def unpack(name: str, version: str, checksum: str, root: Path) -> Path:
    package = f"{name}-{version}"
    home = Path(os.environ.get("CARGO_HOME", Path.home() / ".cargo"))
    cache = home / "registry" / "cache"
    archive = next(cache.glob(f"index.crates.io-*/{package}.crate"), None)
    if archive:
        data = archive.read_bytes()
    else:
        url = f"https://static.crates.io/crates/{name}/{package}.crate"
        with urllib.request.urlopen(url, timeout=60) as response:
            data = response.read()
    if hashlib.sha256(data).hexdigest() != checksum:
        raise SystemExit(f"{package} does not match Cargo.lock")
    with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as source:
        for member in source:
            if not member.isfile() or not member.name.startswith(package + "/"):
                raise SystemExit(f"Unexpected member in {package}: {member.name}")
            source.extract(member, root, filter="data")
    dest = root / name
    (root / package).rename(dest)
    return dest


def apply(directory: Path, patch: Path) -> None:
    # Operate solely on the staged files, even inside another Git worktree.
    subprocess.run(
        ["git", "apply", "--no-index", "--whitespace=error", str(patch)],
        cwd=directory, check=True,
        env={"PATH": os.environ["PATH"], "GIT_CEILING_DIRECTORIES": str(directory.parent)},
    )


def prepare(root: Path) -> None:
    for folder in ("src", "tests", "examples"):
        if (EDGE / folder).exists():
            shutil.copytree(EDGE / folder, root / folder, ignore=shutil.ignore_patterns("__pycache__"))
    manifest = (EDGE / "Cargo.toml").read_text() + "\n[patch.crates-io]\n"
    lock = (EDGE / "Cargo.lock").read_text()
    packages = tomllib.loads(lock)["package"]
    plan = tomllib.loads((PATCHES / "manifest.toml").read_text())
    for name, spec in plan["crate"].items():
        version = spec["version"]
        matches = [p for p in packages if p["name"] == name and p["version"] == version
                   and p.get("source") == REGISTRY]
        if len(matches) != 1:
            raise SystemExit(f"Review patches for {name} {version} against Cargo.lock")
        checksum = matches[0]["checksum"]
        dest = unpack(name, version, checksum, root / "crates")
        for patch in spec["patches"]:
            apply(dest, PATCHES / name / patch)
        if "adapter" in spec:
            apply(root, PATCHES / name / spec["adapter"])
        manifest += f'{name} = {{ path = "crates/{name}" }}\n'
        # Only the source and checksum of the exact path override change.
        # Keep every version, dependency edge and other rustls version locked.
        header = f'[[package]]\nname = "{name}"\nversion = "{version}"\n'
        entry = header + f'source = "{REGISTRY}"\nchecksum = "{checksum}"\n'
        if lock.count(entry) != 1:
            raise SystemExit(f"Unexpected lockfile entry for {name} {version}")
        lock = lock.replace(entry, header)
    (root / "Cargo.toml").write_text(manifest)
    (root / "Cargo.lock").write_text(lock)


def main() -> None:
    root = Path(tempfile.mkdtemp(prefix=".edge-patched-", dir=EDGE.parent))
    try:
        prepare(root)
    except BaseException:
        shutil.rmtree(root)
        raise
    print(root)


if __name__ == "__main__":
    main()
