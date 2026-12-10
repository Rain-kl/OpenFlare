#!/usr/bin/env python3
"""图表质量门统一入口——零第三方依赖。

    python3 <技能目录>/scripts/check.py 图.html [更多.html]
    python3 <技能目录>/scripts/check.py 图.html --style-guide 档案.md
    python3 <技能目录>/scripts/check.py 图.html --json

一次跑完三套检查：
  1. self_check.py（上游，离线模式）：单文件安全、无障碍、动效契约、viewBox、文字容量
  2. verify_geometry.py（上游）：标签遮挡、箭头穿盒、斜线箭头、端口拥挤、盒子重叠
  3. zh_check.py（中文版）：中文排版、字体栈、颜色闭集、SVG 自含、画廊计数

每条问题都写明要动的元素与像素量，按提示修改后重跑，直到 0 个错误。
错误（-）导致退出码 1；警告（~）不拦截但须逐条确认。
"""
from __future__ import annotations

import argparse
import importlib.util
import json
import sys
from pathlib import Path

SCRIPTS = Path(__file__).resolve().parent
sys.path.insert(0, str(SCRIPTS))


def _load(name: str):
    spec = importlib.util.spec_from_file_location(f"diagram_design_cn_{name}", SCRIPTS / f"{name}.py")
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def verify(
    path: Path,
    style_guide: Path | None = None,
    mode: str = "diagram",
    *,
    gallery_template: Path | None = None,
) -> tuple[list[str], list[str]]:
    """返回 (errors, warnings)。画廊 / 装饰资源只跑中文检查：上游契约针对单张图表。"""
    path = Path(path)
    errors: list[str] = []
    if mode == "diagram":
        errors += _load("self_check").verify(path, offline=True)
        errors += _load("verify_geometry").check(path)
    zh_errors, warnings = _load("zh_check").verify(
        path, style_guide, mode, gallery_template=gallery_template
    )
    return errors + zh_errors, warnings


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("files", nargs="+", type=Path)
    parser.add_argument("--style-guide", type=Path, help="生效样式或品牌档案；默认 styles/default.json")
    parser.add_argument("--mode", choices=["diagram", "gallery", "decorative"], default="diagram",
                        help="由调用方选择检查契约；文件内标记不能切换模式")
    parser.add_argument("--gallery-template", type=Path)
    parser.add_argument("--json", action="store_true", help="输出机器可读结果")
    parser.add_argument("--quiet", action="store_true", help="只打印失败文件")
    args = parser.parse_args()
    failed = False
    results = []
    for path in args.files:
        try:
            errors, warnings = verify(path, args.style_guide, args.mode, gallery_template=args.gallery_template)
        except (OSError, UnicodeError, ValueError, RuntimeError) as exc:
            errors, warnings = [f"{type(exc).__name__}: {exc}"], []
        failed |= bool(errors)
        results.append({"file": str(path), "errors": errors, "warnings": warnings})
        if args.json:
            continue
        if errors:
            print(f"FAIL {path}")
        elif args.quiet:
            continue
        else:
            print(f"OK{'（有警告）' if warnings else ''} {path}")
        for error in errors:
            print(f"  - {error}")
        for warning in warnings:
            print(f"  ~ {warning}")
    if args.json:
        print(json.dumps(results, ensure_ascii=False, indent=2))
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
