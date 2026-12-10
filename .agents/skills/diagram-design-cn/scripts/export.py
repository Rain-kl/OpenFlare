#!/usr/bin/env python3
"""导出 SVG / PNG / PDF 的统一入口；不改源文件。

    python3 scripts/export.py 图.html --format svg
    python3 scripts/export.py 图.html --format png --scale 2
    python3 scripts/export.py 图.html --format pdf [--page-size a4] [--full-page]

导出前先过 check.py 质量门（--no-check 跳过）。源图含汉字却未内嵌字体时，
在临时副本里自动内嵌，保证导出物离线也是正确字形。
页面里的装饰图标（aria-hidden）不会被当成主图；一页多张主图时用 --svg-id 指定。
SVG 只需 Python；PNG / PDF 需要 Playwright + Chromium。
具体转换由上游 export_svg.py / export_png.py / export_pdf.py 完成。
"""
from __future__ import annotations

import argparse
import contextlib
import math
import re
import sys
import tempfile
from pathlib import Path
from typing import Iterator

SCRIPTS = Path(__file__).resolve().parent
sys.path.insert(0, str(SCRIPTS))

from cn_hooks import with_embedded_fonts  # noqa: E402
from html_tools import select_svg, svg_fragments  # noqa: E402


def svg_dimensions(svg: str) -> tuple[float, float]:
    match = re.search(r"\bviewBox\s*=\s*([\"\'])(.*?)\1", svg.split(">", 1)[0])
    values = [float(n) for n in re.split(r"[\s,]+", match.group(2).strip())] if match else []
    if len(values) != 4 or not all(math.isfinite(n) for n in values) or min(values[2:]) <= 0:
        raise ValueError("SVG 缺有效 viewBox")
    return values[2], values[3]


@contextlib.contextmanager
def main_diagram_only(source: Path, svg_id: str | None, *, keep_pdf_defs: bool = False) -> Iterator[Path]:
    """在临时副本中保留选中的主图，以及 PDF 用到的独立定义。"""
    html = source.read_text(encoding="utf-8")
    main = select_svg(html, svg_id)
    others = [
        fragment for fragment in svg_fragments(html)
        if fragment.start != main.start
        and not (
            keep_pdf_defs
            and fragment.attrs.get("aria-hidden", "").lower() == "true"
            and re.search(r"<defs\b", fragment.source, re.IGNORECASE)
        )
    ]
    if not others:
        yield source
        return
    for frag in sorted(others, key=lambda s: s.start, reverse=True):
        html = html[: frag.start] + html[frag.end :]
    with tempfile.TemporaryDirectory(prefix="diagram-design-cn-") as scratch:
        copy = Path(scratch) / source.name
        copy.write_text(html, encoding="utf-8")
        yield copy


def export(source: Path, fmt: str, target: Path, *, scale: float = 2, page_size: str | None = None,
           system_fonts: bool = False, full_page: bool = False, svg_id: str | None = None) -> None:
    with contextlib.ExitStack() as stack:
        picked = source if full_page else stack.enter_context(
            main_diagram_only(source, svg_id, keep_pdf_defs=fmt == "pdf")
        )
        ready = stack.enter_context(with_embedded_fonts(picked))
        if fmt == "svg":
            import export_svg

            html = ready.read_text(encoding="utf-8")
            document = export_svg.export_svg_document(html, source, system_fonts=system_fonts)
            target.write_text(document, encoding="utf-8")
        elif fmt == "png":
            import export_png

            export_png.rasterize(ready, target, scale)
        else:
            import export_pdf

            selector = "svg" if full_page else 'svg[role="img"]:not([aria-hidden="true" i])'
            export_pdf.export_pdf(ready, target, page_size=page_size, full_page=full_page, svg_selector=selector)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("source", type=Path)
    parser.add_argument("--format", choices=["svg", "png", "pdf"], required=True)
    parser.add_argument("-o", "--output", type=Path)
    parser.add_argument("--scale", type=float, default=2, help="PNG 每个 viewBox 单位的设备像素，1–4")
    parser.add_argument("--page-size", help="PDF 纸张，如 a4、letter；默认按图尺寸")
    parser.add_argument("--svg-id", help="一页多张主图时，按 id 选择要导出的 <svg>")
    parser.add_argument("--full-page", action="store_true", help="PDF 保留标题、讲解卡片等整页内容")
    parser.add_argument("--style-guide", type=Path, help="质量门使用的样式或品牌档案")
    parser.add_argument("--system-fonts", action="store_true", help="SVG 不携带内嵌字体，改用系统字体栈")
    parser.add_argument("--no-check", action="store_true", help="跳过质量门（不推荐）")
    args = parser.parse_args()
    if not math.isfinite(args.scale) or not 1 <= args.scale <= 4:
        parser.error("--scale 须在 1–4 之间")
    target = args.output or args.source.with_suffix("." + args.format)
    if target.resolve() == args.source.resolve():
        parser.error("导出目标不能覆盖源 HTML")
    try:
        if not args.no_check:
            from check import verify

            errors, warnings = verify(args.source, args.style_guide)
            if errors:
                print("FAIL 源图未过质量门，先修复再导出：")
                for error in errors:
                    print(f"  - {error}")
                return 1
            for warning in warnings:
                print(f"  ~ {warning}")
        export(args.source, args.format, target, scale=args.scale, page_size=args.page_size,
               system_fonts=args.system_fonts, full_page=args.full_page, svg_id=args.svg_id)
    except SystemExit as exc:
        return int(exc.code or 1)
    except Exception as exc:  # Playwright 与解析错误统一报告
        print(f"FAIL {type(exc).__name__}: {exc}")
        return 1
    print(f"已导出 {target}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
