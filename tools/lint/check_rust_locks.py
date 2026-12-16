"""Report missed patch updates across independently built Cargo components."""

import re
import sys
import tomllib
from collections import defaultdict
from pathlib import Path


def check(components: Path) -> int:
    manifests = sorted(
        path for path in components.glob("*/Cargo.toml")
        if not path.parent.name.startswith(".edge-patched-")
    )
    if not manifests:
        sys.exit(f"No component manifests found in {components}")

    patches = defaultdict(lambda: defaultdict(list))
    for manifest in manifests:
        lock = manifest.with_suffix(".lock")
        with lock.open("rb") as file:
            packages = tomllib.load(file)["package"]
        for package in packages:
            source = package.get("source", "")
            # Only compare stable releases on the same registry and major.minor line.
            version = package["version"].split("+", 1)[0]
            match = re.fullmatch(r"(\d+\.\d+)\.\d+", version)
            if not source.startswith("registry+") or not match or match[1] == "0.0":
                continue
            patches[package["name"], match[1], source][version].append(lock.parent.name)

    drift = 0
    for (name, _, _), versions in sorted(patches.items()):
        if len(versions) > 1:
            drift += 1
            details = (f"{v} ({', '.join(roots)})" for v, roots in versions.items())
            print(f"{name}: " + "; ".join(details))
    print(f"Checked {len(manifests)} Cargo.lock files: {drift} patch differences")
    return int(drift > 0)


if __name__ == "__main__":
    sys.exit(check(Path(__file__).resolve().parents[2] / "components"))
