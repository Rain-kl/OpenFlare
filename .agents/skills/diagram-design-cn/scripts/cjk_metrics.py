#!/usr/bin/env python3
"""按随包字体的真实字宽估算文字宽度，用于在落笔前定好框宽——零第三方依赖。

    python3 scripts/cjk_metrics.py "订单服务 Order API" --size 14 --weight 600
    python3 scripts/cjk_metrics.py "支付网关" --size 14 --box 120 --padding 12
    python3 scripts/cjk_metrics.py "build #4821" --role mono --size 11 --tracking 0.08

字宽来自 fonts/metrics.json（Noto Sans SC / Noto Serif SC / Geist Mono 的 hmtx 表）。
汉字与全角标点按 1em；拉丁字母、数字逐字取真实宽度。letter-spacing 以 em 计。
渲染器的字距调整与回退字体不在估算内，所以留出 padding，最终以浏览器渲染为准。
"""
from __future__ import annotations

import argparse
import json
import sys
import unicodedata
from functools import lru_cache
from pathlib import Path

METRICS = Path(__file__).resolve().parent.parent / "fonts" / "metrics.json"
ROLES = {"sans": (400, 500, 600), "serif": (400, 600), "mono": (400, 500, 600)}


@lru_cache(maxsize=1)
def _table() -> dict:
    return json.loads(METRICS.read_text(encoding="utf-8"))


def _face(role: str, weight: int) -> dict:
    weights = ROLES[role]
    nearest = min(weights, key=lambda w: abs(w - weight))
    return _table()["faces"][f"{role}-{nearest}"]


def char_em(char: str, role: str = "sans", weight: int = 400) -> float:
    if unicodedata.category(char) in {"Mn", "Me", "Cf"}:
        return 0.0
    face = _face(role, weight)
    if char in face["widths"]:
        return face["widths"][char] / 1000
    if unicodedata.east_asian_width(char) in {"W", "F"}:
        # 等宽栈里的汉字落到 Noto Sans SC，同为 1em。
        han = face["han"] or _face("sans", weight)["han"]
        return han / 1000
    return face["fallback"] / 1000


def text_width(text: str, size: float = 14, weight: int = 400, role: str = "sans", tracking: float = 0.0) -> float:
    """文字总宽（px）。tracking 为 letter-spacing（em），按字符数累加，与浏览器一致。"""
    glyphs = [c for c in text if unicodedata.category(c) not in {"Mn", "Me", "Cf"}]
    return sum(char_em(c, role, weight) for c in glyphs) * size + tracking * size * len(glyphs)


def fits(text: str, box_width: float, padding: float = 12, **kwargs) -> bool:
    return text_width(text, **kwargs) <= box_width - 2 * padding


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("text", nargs="+")
    parser.add_argument("--size", type=float, default=14)
    parser.add_argument("--weight", type=int, default=400)
    parser.add_argument("--role", choices=sorted(ROLES), default="sans")
    parser.add_argument("--tracking", type=float, default=0.0, help="letter-spacing，单位 em")
    parser.add_argument("--box", type=float, help="容器宽度 px；给出时判断能否放下")
    parser.add_argument("--padding", type=float, default=12, help="容器单侧内边距 px")
    args = parser.parse_args()
    failed = False
    for text in args.text:
        width = text_width(text, args.size, args.weight, args.role, args.tracking)
        line = f"{text}\t{width:.1f}px"
        if args.box:
            room = args.box - 2 * args.padding
            ok = width <= room
            failed |= not ok
            need = width + 2 * args.padding
            line += f"\t{'放得下' if ok else '放不下'}（可用 {room:.0f}px，框宽至少 {need:.0f}px，按 4px 网格取 {int(-(-need // 4) * 4)}px）"
        print(line)
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
