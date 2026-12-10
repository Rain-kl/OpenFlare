"""上游脚本调用的中文适配钩子。

上游文件只通过 overlay/patches/ 里的几行补丁调用这里的函数，中文逻辑集中在本文件，
同步上游时补丁冲突面最小。
"""
from __future__ import annotations

import contextlib
import re
import shutil
import sys
import tempfile
from pathlib import Path
from typing import Iterator

SCRIPTS = Path(__file__).resolve().parent
sys.path.insert(0, str(SCRIPTS))

CJK_RE = re.compile(r"[\u3400-\u9fff\uf900-\ufaff\u3000-\u303f\uff00-\uffef]")
EMBED_MARK = "/*fonts:begin"


def zh_problems(path: Path) -> list[str]:
    """中文规则的错误与警告，警告前缀为「提示」，供 MCP check 一并返回。"""
    import zh_check

    errors, warnings = zh_check.verify(Path(path))
    return errors + [f"提示：{warning}" for warning in warnings]


def needs_fonts(source: str) -> bool:
    return bool(CJK_RE.search(source)) and EMBED_MARK not in source


@contextlib.contextmanager
def with_embedded_fonts(path: Path) -> Iterator[Path]:
    """渲染 / 导出前：源文件含汉字却未内嵌字体时，在临时副本里内嵌，源文件不动。

    缺 fonttools / brotli 时原样返回源文件，并在 stderr 提示可能回落系统字体。
    """
    path = Path(path)
    source = path.read_text(encoding="utf-8")
    if not needs_fonts(source):
        yield path
        return
    import embed_fonts

    subset = embed_fonts.load_subsetter()
    if subset is None:
        print("提示：未安装 fonttools + brotli，按系统字体渲染；中文字形可能与预期不同", file=sys.stderr)
        yield path
        return
    with tempfile.TemporaryDirectory(prefix="diagram-design-cn-") as scratch:
        copy = Path(scratch) / path.name
        shutil.copyfile(path, copy)
        with contextlib.redirect_stdout(sys.stderr):
            embed_fonts.process(copy, subset, False, [])
        yield copy
