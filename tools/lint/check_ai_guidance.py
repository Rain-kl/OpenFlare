#!/usr/bin/env python3
"""Audit AI-facing guidance and enforce the rules that can be made mechanical.

The audit deliberately separates executable policy from design and investigation
context. A passing audit is evidence that the listed checks are useful. It is not
evidence that prose about product judgment can be removed.
"""

from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import Iterable, Sequence


ROOT = Path(__file__).resolve().parents[2]
POLICY_PATH = ROOT / ".agents" / "policy.json"
SKILL_FRONTMATTER = re.compile(r"^---\n(?P<body>.*?)\n---(?:\n|$)", re.DOTALL)
MARKDOWN_LINK = re.compile(r"\[[^]]+\]\(([^)]+)\)")
CONTRACT_IDENTIFIER = re.compile(r"\b(?:openresty|pingora)_[a-z0-9_]+\b", re.IGNORECASE)
NORMATIVE = re.compile(r"\b(?:must|should|required|禁止|必须|严禁|统一|仅允许|不得)\b", re.IGNORECASE)


@dataclass(frozen=True)
class Issue:
    rule: str
    path: str
    line: int | None
    message: str


def _tracked_and_untracked(root: Path) -> list[Path]:
    try:
        output = subprocess.check_output(
            ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z"],
            cwd=root,
        )
        paths = [root / value for value in output.decode().split("\0") if value]
    except (OSError, subprocess.CalledProcessError):
        paths = list(root.rglob("*"))
    return sorted({path for path in paths if path.is_file()})


def is_guidance(path: Path, root: Path) -> bool:
    relative = path.relative_to(root).as_posix()
    if relative in {"AGENTS.md", "frontend/AGENTS.md"} or path.name.upper() == "CLAUDE.MD":
        return True
    return relative.startswith(".agents/") or relative.startswith(".workbuddy-ai/")


def guidance_files(root: Path = ROOT) -> list[Path]:
    return [path for path in _tracked_and_untracked(root) if is_guidance(path, root) and path.suffix.lower() == ".md"]


def _line_number(text: str, offset: int) -> int:
    return text.count("\n", 0, offset) + 1


def _skill_files(paths: Iterable[Path]) -> Iterable[Path]:
    for path in paths:
        relative = path.as_posix()
        if "/.agents/skills/" in f"/{relative}" and path.name == "SKILL.md":
            yield path


def check_frontmatter(paths: Iterable[Path], root: Path = ROOT) -> list[Issue]:
    issues: list[Issue] = []
    for path in _skill_files(paths):
        text = path.read_text(encoding="utf-8")
        match = SKILL_FRONTMATTER.match(text)
        relative = path.relative_to(root).as_posix()
        if not match:
            issues.append(Issue("guidance-frontmatter", relative, 1, "SKILL.md must start with YAML frontmatter"))
            continue
        body = match.group("body")
        keys = {line.split(":", 1)[0].strip() for line in body.splitlines() if ":" in line and not line.startswith((" ", "\t"))}
        for key in ("name", "description"):
            if key not in keys:
                issues.append(Issue("guidance-frontmatter", relative, 1, f"frontmatter is missing {key}"))
        if re.search(r"^name:\s*$", body, re.MULTILINE):
            issues.append(Issue("guidance-frontmatter", relative, 1, "frontmatter name is empty"))
        if re.search(r"^description:\s*$", body, re.MULTILINE) and not re.search(r"^description:\s*\|", body, re.MULTILINE):
            issues.append(Issue("guidance-frontmatter", relative, 1, "frontmatter description is empty"))
    return issues


def check_links(paths: Iterable[Path], root: Path = ROOT) -> list[Issue]:
    issues: list[Issue] = []
    for path in paths:
        text = path.read_text(encoding="utf-8")
        for match in MARKDOWN_LINK.finditer(text):
            line_start = text.rfind("\n", 0, match.start()) + 1
            line_prefix = text[line_start:match.start()]
            if line_prefix.count("`") % 2:
                continue
            target = match.group(1).strip().split("#", 1)[0].split("?", 1)[0]
            if not target or target.startswith(("http://", "https://", "mailto:", "/")) or any(char in target for char in (" ", "<", ">", "\\", "…", "...")):
                continue
            candidate = (path.parent / target).resolve()
            try:
                candidate.relative_to(root.resolve())
            except ValueError:
                continue
            if not candidate.exists():
                issues.append(Issue("guidance-links", path.relative_to(root).as_posix(), _line_number(text, match.start()), f"missing relative link target: {target}"))
    return issues


def check_contract_identifiers(root: Path = ROOT) -> list[Issue]:
    issues: list[Issue] = []
    roots = (root / "internal" / "apps", root / "internal" / "controlplane", root / "frontend" / "lib" / "services", root / "api")
    extensions = {".go", ".ts", ".tsx", ".js", ".mjs", ".json", ".yaml", ".yml", ".sql"}
    for directory in roots:
        if not directory.exists():
            continue
        for path in directory.rglob("*"):
            if not path.is_file() or path.suffix not in extensions or "node_modules" in path.parts:
                continue
            text = path.read_text(encoding="utf-8", errors="replace")
            for match in CONTRACT_IDENTIFIER.finditer(text):
                issues.append(Issue("contract-role-names", path.relative_to(root).as_posix(), _line_number(text, match.start()), f"active contract contains implementation identifier {match.group(0)}"))
    return issues


def changed_paths(root: Path = ROOT) -> set[str]:
    try:
        output = subprocess.check_output(["git", "diff", "--name-only", "HEAD"], cwd=root, text=True)
        staged = subprocess.check_output(["git", "diff", "--cached", "--name-only"], cwd=root, text=True)
        status = subprocess.check_output(["git", "status", "--porcelain=v1", "--untracked-files=all"], cwd=root, text=True)
    except (OSError, subprocess.CalledProcessError):
        return set()
    paths = {line.strip() for line in output.splitlines() + staged.splitlines() if line.strip()}
    for line in status.splitlines():
        if line and len(line) > 3:
            paths.add(line[3:].strip().split(" -> ", 1)[-1])
    return paths


def check_config_examples(changed: Iterable[str]) -> list[Issue]:
    changed = set(changed)
    pairs = {"config.yaml": "config.example.yaml", ".env": ".env.example", "frontend/.env": "frontend/.env.example"}
    issues: list[Issue] = []
    for source, example in pairs.items():
        if source in changed and example not in changed:
            issues.append(Issue("config-example-parity", source, None, f"changed configuration requires a matching change to {example}"))
    return issues


def load_policy(path: Path = POLICY_PATH) -> dict:
    policy = json.loads(path.read_text(encoding="utf-8"))
    if policy.get("schemaVersion") != 1 or not isinstance(policy.get("checks"), list) or not isinstance(policy.get("contextOnly"), list):
        raise ValueError(".agents/policy.json must contain schemaVersion=1, checks and contextOnly arrays")
    ids = [item.get("id") for item in policy["checks"] + policy["contextOnly"]]
    if any(not isinstance(value, str) for value in ids) or len(ids) != len(set(ids)):
        raise ValueError("policy rule ids must be unique non-empty strings")
    for item in policy["checks"]:
        if not item.get("enforcedBy") and not item.get("command"):
            raise ValueError(f"executable policy {item.get('id')} needs enforcedBy or command evidence")
        if item.get("enforcedBy") and not (path.parents[1] / item["enforcedBy"]).exists():
            raise ValueError(f"policy evidence tool does not exist: {item['enforcedBy']}")
    return policy


def audit(root: Path = ROOT) -> tuple[dict, list[Issue]]:
    policy = load_policy(root / ".agents" / "policy.json")
    paths = guidance_files(root)
    issues = []
    issues.extend(check_frontmatter(paths, root))
    issues.extend(check_links(paths, root))
    issues.extend(check_contract_identifiers(root))
    issues.extend(check_config_examples(changed_paths(root)))
    records = []
    for path in paths:
        text = path.read_text(encoding="utf-8", errors="replace")
        relative = path.relative_to(root).as_posix()
        if relative.startswith(".agents/skills/"):
            category = "skill" if path.name == "SKILL.md" else "skill-reference"
        elif relative.startswith(".agents/notes/"):
            category = "agent-note"
        elif path.name.upper() == "CLAUDE.MD" or path.name == "AGENTS.md":
            category = "agent-entrypoint"
        else:
            category = "agent-guidance"
        records.append({"path": relative, "category": category, "lines": len(text.splitlines()), "bytes": len(text.encode()), "approxTokens": max(1, len(text) // 4), "normativeLines": sum(bool(NORMATIVE.search(line)) for line in text.splitlines())})
    machine = [item for item in policy["checks"] if not item.get("contextRequired", False)]
    context = policy["contextOnly"]
    category_summary: dict[str, dict[str, int]] = {}
    for item in records:
        summary = category_summary.setdefault(item["category"], {"files": 0, "lines": 0, "approxTokens": 0, "normativeLines": 0})
        summary["files"] += 1
        for key in ("lines", "approxTokens", "normativeLines"):
            summary[key] += item[key]
    report = {
        "schemaVersion": 1,
        "guidanceFiles": len(records),
        "guidanceLines": sum(item["lines"] for item in records),
        "approxTokens": sum(item["approxTokens"] for item in records),
        "normativeLines": sum(item["normativeLines"] for item in records),
        "executableChecks": len(machine),
        "contextOnlyRules": len(context),
        "categorySummary": category_summary,
        "evidence": {"lintIssues": len(issues), "changedConfigFiles": sorted(path for path in changed_paths(root) if path in {"config.yaml", ".env", "frontend/.env"})},
        "files": records,
        "policy": policy,
        "issues": [asdict(issue) for issue in issues],
    }
    return report, issues


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", dest="json_path", help="write the complete inventory report to this path")
    args = parser.parse_args(argv)
    try:
        report, issues = audit()
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"AI guidance audit failed: {error}", file=sys.stderr)
        return 2
    print(f"AI guidance files: {report['guidanceFiles']}")
    print(f"Guidance lines / approximate tokens: {report['guidanceLines']} / {report['approxTokens']}")
    print(f"Normative lines: {report['normativeLines']}")
    print(f"Executable checks: {report['executableChecks']}, context-only rule groups: {report['contextOnlyRules']}")
    if issues:
        for issue in issues:
            location = f"{issue.path}:{issue.line}" if issue.line else issue.path
            print(f"FAIL {issue.rule} {location} {issue.message}", file=sys.stderr)
    else:
        print("PASS executable guidance audit")
    if args.json_path:
        output = Path(args.json_path)
        if not output.is_absolute():
            output = ROOT / output
        output.parent.mkdir(parents=True, exist_ok=True)
        output.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return int(bool(issues))


if __name__ == "__main__":
    raise SystemExit(main())
