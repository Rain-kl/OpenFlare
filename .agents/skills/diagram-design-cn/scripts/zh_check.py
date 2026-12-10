#!/usr/bin/env python3
"""中文规则检查——与上游 self_check.py / verify_geometry.py 互补，零第三方依赖。

上游检查器负责单文件安全、无障碍契约、动效契约、viewBox、文字容量与几何
（标签遮挡、箭头穿盒、端口拥挤）。本检查只管中文版独有的规则：

  排版层   lang=zh-CN、三字体栈齐全且含系统兜底、含汉字文本 ≥10px、
           中英混排空格（警告）、页面 eyebrow 12px / h1 ≥1.5rem、
           Google Fonts 外链残留、含汉字却未内嵌字体（警告）。
  契约层   title/desc 的 id 必须与文件名 slug 绑定。
  颜色层   色值出处闭集（与 reskin.py 同一套槽位）、α 梯子、合法颜色形态。
  自含层   SVG 脱离页级 CSS 仍成立（禁 var()/<style>、面积形状有 fill、文字有 font-family）。
  几何层   4px 网格、堆叠标尺、图例基线、焦点预算、连线端点贴边、越界（均为警告）。
  画廊层   仅画廊目录页：分组计数与卡片数一致。

通常不单独调用，而是经 scripts/check.py 与上游检查一并运行。
错误（-）导致退出码 1；警告（~）不拦截但须逐条确认。
"""

from __future__ import annotations

import argparse
import re
import sys
from collections import Counter
from html.parser import HTMLParser
from pathlib import Path
from xml.etree import ElementTree as ET

# 颜色层与换肤机器同目录分发；直接跑脚本时脚本目录本就在 sys.path[0]，
# 显式补一次是为了 self_check 被当作模块导入时也能找到 reskin。
sys.path.insert(0, str(Path(__file__).resolve().parent))
import reskin  # noqa: E402——同目录模块，槽位闭集与值级识别的唯一实现
from style_config import load_style_colors
from html_tools import svg_fragments, color_occurrences

SKILL_DIR = Path(__file__).resolve().parent.parent
ASCII_DECIMAL_RE = re.compile(r"^[0-9]+$")
CSS_ESCAPE_RE = re.compile(r"\\(?:([0-9a-fA-F]{1,6})[ \t\r\n\f]?|(.))", re.DOTALL)
CSS_IMPORT_RE = re.compile(r"@import\b", re.IGNORECASE)
CSS_URL_RE = re.compile(r"url\(\s*([^)]+?)\s*\)", re.IGNORECASE)
CSS_IMAGE_SET_RE = re.compile(r"(?:-webkit-)?image-set\s*\(", re.IGNORECASE)
CSS_REMOTE_RE = re.compile(r"(?:https?:)?//", re.IGNORECASE)
CSS_REFERENCE_ATTRS = {
    "style",
    "fill",
    "stroke",
    "filter",
    "clip-path",
    "mask",
    "marker",
    "marker-start",
    "marker-mid",
    "marker-end",
    "cursor",
}
REFERENCE_ATTRS = {
    "src",
    "href",
    "xlink:href",
    "poster",
    "srcset",
    "action",
    "formaction",
}

CJK_RE = re.compile(r"[\u4e00-\u9fff]")
SPACING_RE = re.compile(
    r"([\u4e00-\u9fff])([A-Za-z0-9])|([A-Za-z0-9])([\u4e00-\u9fff])"
)
FONT_VALUE_RE = re.compile(r'font-family\s*[:=]\s*["\']?([^;"\'}]+)', re.IGNORECASE)
CSS_FONT_SIZE_RE = re.compile(r"font-size\s*:\s*([\d.]+)(px|rem)\b")
EYEBROW_BLOCK_RE = re.compile(r"(?:^|[^\w-])(?:header-)?eyebrow\s*\{([^}]*)\}")
H1_BLOCK_RE = re.compile(r"(?:^|[^\w.#-])h1\s*\{([^}]*)\}")

# 自含层：SVG 内结构走查用的标签集（含 svg 自身开标签，使根属性可作祖先继承源）
SVG_WALK_RE = re.compile(
    r"<(/?)(g|svg|defs|marker|pattern|clipPath|rect|circle|ellipse|polygon"
    r"|polyline|path|line|text|tspan|use|title|desc)\b[^>]*>",
    re.S,
)
AREA_SHAPES = {"rect", "circle", "ellipse", "polygon"}
# 锁定模板件豁免自含层：模板自带演示样式是其教学内容；成品资产按字面值写
SELF_CONTAIN_EXEMPT = {"template-motion"}


class DiagramParser(HTMLParser):
    def __init__(self, mode="diagram") -> None:
        super().__init__(convert_charrefs=True)
        self.roots: list[dict[str, str]] = []
        self.items: list[dict[str, str]] = []
        self.actions: set[str] = set()
        self.controls = 0
        self.statuses: list[dict[str, str]] = []
        self.statuses_in_controls = 0
        self.scripts: list[dict[str, object]] = []
        self.styles: list[str] = []
        self.css_attributes: list[str] = []
        self.svgs: list[dict[str, object]] = []
        self.unsafe: list[str] = []
        self.references: list[tuple[str, str, str]] = []
        self.html_lang: str = ""
        self.svg_texts: list[tuple[str, str]] = []  # (font-size 属性值, 文本)
        self.text_nodes: list[str] = []
        self._svg_depth = 0
        self._current_svg: dict[str, object] | None = None
        self._capture: str | None = None
        self._current_script: dict[str, object] | None = None
        self._in_style = False
        self._element_stack: list[str] = []
        self._motion_root_depth: int | None = None
        self._controls_depth: int | None = None
        self._current_text_size: str | None = None
        self.gallery_index = mode == "gallery"
        self.decorative = mode == "decorative"
        self.mode = mode

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        tag = tag.casefold()
        normalized_attrs = [(key.casefold(), value or "") for key, value in attrs]
        data = {key: value for key, value in normalized_attrs}
        if tag == "html" and not self.html_lang:
            self.html_lang = data.get("lang", "")
        if tag in {"html", "body"}:
            if "data-gallery-index" in data and not self.gallery_index:
                self.unsafe.append(
                    "交付图表不能自报画廊；画廊须由调用方指定 --mode gallery"
                )
            if "data-decorative-gallery" in data and not self.decorative:
                self.unsafe.append("装饰资源须由调用方指定 --mode decorative")
        if tag in {"base", "embed", "object", "iframe"}:
            if not (tag == "iframe" and self.gallery_index):
                self.unsafe.append(f"<{tag}> 不允许出现在图表文件里")
        for key, value in normalized_attrs:
            if key.startswith("on"):
                self.unsafe.append(f"可执行属性 {key} 出现在 <{tag}> 上")
            if key == "srcdoc":
                self.unsafe.append(f"<{tag}> 上的 srcdoc 属性")
            if key in REFERENCE_ATTRS and value:
                self.references.append((tag, data.get("rel", ""), value))
            if key in CSS_REFERENCE_ATTRS and value:
                self.css_attributes.append(value)
        if "data-motion-root" in data:
            self.roots.append(data)
            if self._motion_root_depth is None:
                self._motion_root_depth = len(self._element_stack)
        if self._motion_root_depth is not None:
            if "data-motion-item" in data:
                self.items.append(data)
            if "data-motion-action" in data:
                self.actions.add(data["data-motion-action"])
            if "data-motion-controls" in data:
                self.controls += 1
                if self._controls_depth is None:
                    self._controls_depth = len(self._element_stack)
            if "data-motion-status" in data:
                self.statuses.append(data)
                if self._controls_depth is not None:
                    self.statuses_in_controls += 1
        if self.gallery_index:
            for key in ("data-dark", "data-full"):
                if key in data:
                    self.references.append((tag, "gallery-preview", data[key]))
        if tag == "script":
            self._current_script = {
                "attrs": data,
                "attr_names": [name for name, _value in normalized_attrs],
                "body": [],
                "closed": False,
            }
            self.scripts.append(self._current_script)
        if tag == "style":
            self._in_style = True
        self._element_stack.append(tag)
        if tag == "svg" and self._svg_depth == 0:
            self._svg_depth = 1
            self._current_svg = {"attrs": data, "first": None, "title": {}, "desc": {}}
            self.svgs.append(self._current_svg)
        elif self._svg_depth:
            self._svg_depth += 1
            assert self._current_svg is not None
            if self._svg_depth == 2:
                if self._current_svg["first"] is None:
                    self._current_svg["first"] = tag
                if tag in {"title", "desc"}:
                    self._current_svg[tag] = {"attrs": data, "text": ""}
                    self._capture = tag
            if tag == "text":
                self._current_text_size = data.get("font-size") or None

    def handle_endtag(self, tag: str) -> None:
        tag = tag.casefold()
        if tag == "script" and self._current_script is not None:
            self._current_script["closed"] = True
            self._current_script = None
        if tag == "style":
            self._in_style = False
        if tag == "text":
            self._current_text_size = None
        if self._svg_depth:
            if tag in {"title", "desc"}:
                self._capture = None
            self._svg_depth -= 1
            if self._svg_depth == 0:
                self._current_svg = None
        for index in range(len(self._element_stack) - 1, -1, -1):
            if self._element_stack[index] == tag:
                del self._element_stack[index:]
                break
        if (
            self._motion_root_depth is not None
            and len(self._element_stack) <= self._motion_root_depth
        ):
            self._motion_root_depth = None
        if (
            self._controls_depth is not None
            and len(self._element_stack) <= self._controls_depth
        ):
            self._controls_depth = None

    def handle_data(self, data: str) -> None:
        if self._current_script is not None:
            body = self._current_script["body"]
            assert isinstance(body, list)
            body.append(data)
            return
        if self._in_style:
            self.styles.append(data)
            return
        if self._svg_depth and self._current_text_size is not None:
            self.svg_texts.append((self._current_text_size, data))
        if self._capture and self._current_svg:
            node = self._current_svg[self._capture]
            assert isinstance(node, dict)
            node["text"] = str(node.get("text", "")) + data
        if data.strip():
            self.text_nodes.append(data)


def css_px(value: str) -> float | None:
    """px/rem 字面量折算成 px；clamp 等函数串返回 None（调用方另取最小档）。"""
    m = re.fullmatch(r"([\d.]+)\s*(px|rem)", value.strip())
    if not m:
        return None
    return float(m.group(1)) * (16 if m.group(2) == "rem" else 1)


def parsed_document(source: str, mode="diagram") -> DiagramParser:
    parser = DiagramParser(mode)
    parser.feed(source)
    parser.close()
    return parser


def check_colors(
    source: str,
    errors: list[str],
    style_guide: Path | None = None,
    stem: str = "",
    gallery=False,
) -> None:
    """颜色出处闭集：值级识别复用 reskin.translate——质量门与换肤机器
    同一套槽位表，不存在两套标准。换肤产物按 doctype 后的 reskin 来源
    注释把目标皮肤表的值并进闭集（出处=那张表）；标记指向的表不在
    skins/ 里则直接拦——自带表请拷进 scripts/skins/（gate 顺带把关）。
    终端灰阶只在终端外壳文件里合法（外壳特征：class="terminal" 或
    CSS 变量注释 terminal-page）。"""
    try:
        extra = load_style_colors(style_guide or reskin.DEFAULT_CONFIG)
    except (OSError, ValueError) as exc:
        errors.append(f"生效样式指南无效：{exc}")
        return
    marker = re.search(r"<!--\s*reskin:([\w.-]+)", source)
    if marker:
        skin_path = reskin.SKINS_DIR / f"{marker.group(1)}.json"
        if not skin_path.is_file() and style_guide is None:
            errors.append(
                f"reskin 标记自报皮肤 {marker.group(1)!r} 不在 scripts/skins/ 里——"
                "自带表先拷进去（--list 会顺带过 gate）再交付"
            )
        elif skin_path.is_file():
            try:
                skin = reskin.load_skin(skin_path)
                problems, _notices = reskin.gate(skin)
                if problems:
                    errors.extend(f"皮肤表无效：{p}" for p in problems)
                extra.update(skin["colors"])
            except reskin.SkinError as exc:
                errors.append(str(exc))
    _text, _replaced, kept = reskin.translate(source, {}, extra=extra)
    if style_guide:
        effective_bases = {v[1] for v in extra.values()} | {
            v[1] for v in reskin.PINNED.values()
        }
        retired = {
            v[1] for k, v in reskin.SLOTS.items() if k in extra and extra[k][1] != v[1]
        } - effective_bases
        stale = sorted(
            {
                raw
                for a, b, raw in color_occurrences(source)
                if reskin.parse_color(raw)[1] in retired
            }
        )
        if stale:
            errors.append(f"成品仍使用已替换的出厂角色色：{stale}")
    unknown = sorted(k for k in kept if k.startswith("未知:"))
    if unknown:
        errors.append(
            f"颜色出处不明 {sum(kept[k] for k in unknown)} 处 {unknown}——"
            "色值必须来自生效样式指南、已登记皮肤或语义色族；档案用 --style-guide 显式指定"
        )
    terminal = sorted(k.split(":", 1)[1] for k in kept if k.startswith("terminal:"))
    is_terminal = (
        'class="terminal"' in source
        or "terminal-page" in source
        or gallery  # 画廊页内联终端皮肤缩略属跨图展示
    )
    if terminal and not is_terminal:
        errors.append(
            f"终端灰阶 {terminal} 用在非终端文件——终端色系只属于终端外壳"
            "（references/primitive-terminal.md）"
        )
    # α 梯子闭集：一切 rgba 透明度只取梯子标准档（treemap 六档整组特例）——
    # 档位值本身表外即制度性漂移（radar-dark 系列面积 0.22 一案）
    LADDER = {
        0.02,
        0.03,
        0.05,
        0.06,
        0.08,
        0.10,
        0.12,
        0.15,
        0.18,
        0.20,
        0.30,
        0.40,
        0.45,
        0.50,
        0.60,
    }
    declared = re.search(r'<svg\b[^>]*\bdata-diagram-type="([\w-]+)"', source)
    diagram_type = declared.group(1) if declared else stem.removeprefix("example-")
    exceptional = set()
    if gallery:
        exceptional = {0.04, 0.07, 0.09, 0.11, 0.13, 0.16, 0.72}
    elif diagram_type.startswith("treemap"):
        exceptional = {0.04, 0.07, 0.09, 0.11, 0.13, 0.16}
    elif diagram_type.startswith("marimekko"):
        exceptional = {0.16}
    elif diagram_type.startswith(("exploded", "axonometric-plan")):
        exceptional = {0.07}
    elif diagram_type.startswith("state-lifecycle"):
        exceptional = {0.04}
    ink_bases = {
        reskin.SLOTS["ink"][1],
        reskin.SLOTS["paper-dark"][1],
        extra["ink"][1],
        extra["paper-dark"][1],
    }
    text_bases = ink_bases | {
        reskin.SLOTS["paper"][1],
        reskin.SLOTS["dark-bg"][1],
        extra["paper"][1],
        extra["dark-bg"][1],
    }
    if is_terminal:
        text_bases |= set(reskin.TERMINAL_NEUTRALS)
    accent_bases = {
        reskin.SLOTS["accent"][1],
        reskin.SLOTS["accent-dark"][1],
        extra["accent"][1],
        extra["accent-dark"][1],
    }
    off = set()
    registered_rgba = set()
    for literal, base in extra.values():
        match = reskin.RGBA_RE.fullmatch(literal)
        if match and match.group(4) is not None:
            registered_rgba.add((base, float(match.group(4))))
    color_positions = {a for a, b, raw in color_occurrences(source)}
    for match in re.finditer(r"rgba\(\s*(\d+),\s*(\d+),\s*(\d+),\s*(0\.\d+)\)", source):
        if match.start() not in color_positions:
            continue
        r, g, b, alpha = match.groups()
        value, base = float(alpha), (int(r), int(g), int(b))
        prefix = source[source.rfind("<", 0, match.start()) : match.start()]
        text_use = bool(
            re.match(r"<t(?:ext|span)\b", prefix)
            or re.search(r"(?:color|--color-(?:ink|muted|soft))\s*:\s*$", prefix)
        )
        text_special = value == 0.72 and text_use and base in text_bases
        detail_special = (
            value == 0.72
            and diagram_type.startswith(("exploded", "axonometric-plan"))
            and base in accent_bases
            and re.search(r"\bstroke=[\"']$", prefix)
        )
        type_special = value in exceptional and base in ink_bases
        literal_token = (base, value) in registered_rgba
        if value not in LADDER and not (
            literal_token or text_special or detail_special or type_special
        ):
            off.add(alpha)
    off = sorted(off)
    if off:
        errors.append(
            f"透明度不在梯子标准档：{off}——深色档 α 不动（style-guide α 梯子闭集）"
        )
    # line 元素 α 白名单：线类只走线档；芯片 / 柱体 / 面积档上线即档位错用
    # （org-chart 分隔线 0.12、看板图例线 0.12 两案）
    LINE_TIERS = {"0.08", "0.10", "0.20", "0.30", "0.40", "0.50", "0.60"}
    bad_lines = sorted(
        {
            a
            for a in re.findall(
                r'<line\s[^>]*stroke="rgba\(\d+,\s*\d+,\s*\d+,\s*(0\.\d+)\)', source
            )
            if a not in LINE_TIERS
        }
    )
    if bad_lines:
        errors.append(
            f"line 描边用了非线档透明度：{bad_lines}——线走 0.08/0.10/0.20/0.30/0.40/0.50/0.60，芯片与面积档别混"
        )
    # 颜色值合法性：fill/stroke 属性值必须落在合法形态闭集——非法串（漏 rgba
    # 前缀、拼错的函数式）会渲染成黑块却绕过 α 梯子检查（鱼骨图首例一案）
    GOOD_COLOR = re.compile(
        r"^(?:#[0-9a-fA-F]{3,8}"
        r"|rgba\(\d+,\s*\d+,\s*\d+,\s*(?:0(?:\.\d+)?|1(?:\.0+)?)\)"
        r"|rgb\(\d+,\s*\d+,\s*\d+\)"
        r"|none|transparent|inherit|currentColor"
        r"|url\(#[^)]+\))$"
    )
    bad_colors = sorted(
        {
            v.strip()
            for v in re.findall(r'\b(?:fill|stroke)="([^"]*)"', source)
            if v.strip() and not GOOD_COLOR.match(v.strip())
        }
    )
    if bad_colors:
        errors.append(
            f"非法颜色值（形态不在闭集）：{bad_colors}——十六进制 token / 合法 rgba / none 之外一律拦"
        )


def check_svg_self_containment(source: str, stem: str, errors: list[str]) -> None:
    """自含层：SVG 脱离页级 CSS 后必须仍然成立——独立 SVG 导出、无 CSS 的
    渲染器、打印管线都只吃 SVG 自身。四条规矩：

    1. svg 内禁 var() 与内嵌 <style>——页级变量与规则不会随导出携带；
    2. 有面积形状（rect/circle/ellipse/polygon，clipPath 几何除外）必须有
       fill，自带或继承自 SVG 内祖先均可——缺失时脱离 CSS 渲染按默认黑色
       填充，黑块盖图；
    3. text/tspan 必须有 font-family（自带或继承）——否则独立导出丢字体；
    4. 元素 class 若由页级 CSS 提供 fill/stroke/display，元素必须有对应
       属性兜底——display 兜底保证静态终态语义，fill/stroke 兜底保证颜料。
    """
    if stem in SELF_CONTAIN_EXEMPT:
        return
    css = "\n".join(
        re.findall(r"<style\b[^>]*>(.*?)</style>", source, re.S | re.IGNORECASE)
    )
    rules = re.findall(r"([^{}]+)\{([^{}]*)\}", css)
    findings: Counter = Counter()
    examples: dict[str, str] = {}
    for number, svg in enumerate(svg_fragments(source), 1):
        fragment = svg.source
        if "var(" in fragment:
            findings[
                f"svg {number} 内出现 var()——页级变量不随独立导出携带，颜色/字体写元素字面值"
            ] += 1
        if re.search(r"<style\b", fragment, re.IGNORECASE):
            findings[
                f"svg {number} 内嵌 <style>——独立导出不携带，样式写在元素属性上"
            ] += 1
        stack: list[tuple[str, dict[str, str]]] = []
        in_clip = 0
        for match in SVG_WALK_RE.finditer(fragment):
            close, name, tag = match.group(1), match.group(2), match.group(0)
            if close:
                if name == "clipPath":
                    in_clip = max(0, in_clip - 1)
                for index in range(len(stack) - 1, -1, -1):
                    if stack[index][0] == name:
                        del stack[index:]
                        break
                continue
            attrs = dict(re.findall(r'([\w:-]+)="([^"]*)"', tag))
            if name == "clipPath":
                in_clip += 1
            if not in_clip:
                ancestor_fill = any("fill" in a for _n, a in stack)
                ancestor_stroke = any("stroke" in a for _n, a in stack)
                ancestor_font = any("font-family" in a for _n, a in stack)
                if name in AREA_SHAPES and "fill" not in attrs and not ancestor_fill:
                    key = f"svg {number} 的 {name} 无 fill（自带或 SVG 内祖先继承）——脱离 CSS 渲染时按默认黑色填充"
                    findings[key] += 1
                    examples.setdefault(key, tag[:60])
                if (
                    name in {"text", "tspan"}
                    and "font-family" not in attrs
                    and not ancestor_font
                ):
                    key = f"svg {number} 的 {name} 无 font-family——独立导出会丢字体"
                    findings[key] += 1
                    examples.setdefault(key, tag[:60])
                seen: set[str] = (
                    set()
                )  # 同一元素同一类问题只计一次（多条规则命中同类不再累加）
                for cls in attrs.get("class", "").split():
                    for selector, block in rules:
                        if f".{cls}" not in selector:
                            continue
                        if (
                            re.search(r"(?:^|[^-])fill\s*:", block)
                            and "fill" not in attrs
                            and not ancestor_fill
                            and f"fill:{cls}" not in seen
                        ):
                            seen.add(f"fill:{cls}")
                            findings[
                                f"svg {number} 的 .{cls} 依赖页级 CSS fill——元素须带 fill 属性兜底"
                            ] += 1
                        if (
                            re.search(r"(?:^|[^-])stroke\s*:", block)
                            and "stroke" not in attrs
                            and not ancestor_stroke
                            and f"stroke:{cls}" not in seen
                        ):
                            seen.add(f"stroke:{cls}")
                            findings[
                                f"svg {number} 的 .{cls} 依赖页级 CSS stroke——元素须带 stroke 属性兜底"
                            ] += 1
                        if (
                            re.search(r"(?:^|[^-])display\s*:", block)
                            and "display" not in attrs
                            and f"display:{cls}" not in seen
                        ):
                            seen.add(f"display:{cls}")
                            findings[
                                f"svg {number} 的 .{cls} 依赖页级 CSS display——元素须带 display 属性兜底（静态终态语义）"
                            ] += 1
            if not tag.rstrip().endswith("/>"):
                stack.append((name, attrs))
    for message, count in findings.items():
        detail = (
            f"（{count} 处，如 {examples[message]}）"
            if message in examples and count > 1
            else (
                f"（如 {examples[message]}）"
                if message in examples
                else (f"（{count} 处）" if count > 1 else "")
            )
        )
        errors.append(message + detail)


def check_gallery_counts(source: str, errors: list[str]) -> None:
    """画廊层（仅画廊目录页）：每个分组标题的 <span data-n="N">N</span> 必须
    等于该组卡数——插卡漏同步计数是实发事故（连漏四张一案）。data-n 属性
    与文本内容也须一致（两份计数漂移同样误导）。副题的「N 个内置类型与
    变体」只随类型走、变体不计数，口径不同，不在此核。"""
    for segment in re.split(r"<h2\b", source)[1:]:
        cards = len(re.findall(r"<li\b", segment))
        declared = re.search(r'<span data-n="(\d+)">(\d+)</span>', segment)
        if not declared:
            if cards:
                errors.append(f"画廊分组有 {cards} 张卡但标题缺 <span data-n> 计数")
            continue
        attr, text = declared.group(1), declared.group(2)
        if attr != text:
            errors.append(f"画廊分组计数两份不一致：data-n={attr}，文本={text}")
        if int(attr) != cards:
            errors.append(f"画廊分组计数不符：声明 {attr}，实际 {cards} 张卡")


def accent_pattern(style_guide: Path | None) -> str:
    """焦点预算按生效样式的 accent / accent-dark 识别（含其 rgba 基色）。"""
    try:
        colors = load_style_colors(style_guide or reskin.DEFAULT_CONFIG)
    except (OSError, ValueError):
        colors = {}
    alternatives = []
    for key in ("accent", "accent-dark"):
        literal, base = colors.get(key) or reskin.SLOTS[key]
        alternatives.append(re.escape(literal))
        if base:
            alternatives.append(r"rgba\(" + r",\s*".join(str(c) for c in base) + ",")
    return "(?:" + "|".join(alternatives) + ")"


def normalized_controller(body: str) -> str:
    return body.replace("\r\n", "\n").replace("\r", "\n").strip()


def reference_error(tag: str, rel: str, value: str) -> str | None:
    stripped = value.strip()
    lowered = stripped.casefold()
    if not stripped or stripped.startswith("#"):
        return None
    if lowered.startswith("javascript:") or lowered.startswith("data:text/html"):
        return f"<{tag}> 上的可执行 URL：{stripped[:80]}"
    remote = lowered.startswith(("http://", "https://", "//"))
    if not remote:
        if lowered.startswith("data:") and not lowered.startswith("data:image/"):
            return f"<{tag}> 上的非图片 data URL：{stripped[:80]}"
        return None
    if tag == "link" and "stylesheet" in rel.casefold().split():
        return f"远程样式表不允许——字体内嵌（scripts/embed_fonts.py）或走系统三栈：{stripped[:80]}"
    return f"<{tag}> 上的远程引用：{stripped[:80]}"


def check_scripts(
    parser: DiagramParser, errors: list[str], gallery_template: Path | None = None
) -> None:
    """画廊 / 装饰的脚本契约。单图动效脚本由上游 self_check 负责。"""
    if parser.decorative and parser.scripts:
        errors.append("装饰资源不允许脚本")
        return
    if not parser.gallery_index:
        return
    if gallery_template is None:
        errors.append("画廊检查需由调用方显式提供规范模板")
        return
    if not parser.scripts:
        return
    canonical = parsed_document(gallery_template.read_text(encoding="utf-8"))
    actual = [normalized_controller("".join(s["body"])) for s in parser.scripts]
    expected = [normalized_controller("".join(s["body"])) for s in canonical.scripts]
    if actual != expected or any(s["attrs"] or not s["closed"] for s in parser.scripts):
        errors.append("画廊脚本须与 gallery_template.html 一致且无附加属性")


def verify(
    path: Path,
    style_guide: Path | None = None,
    mode="diagram",
    *,
    gallery_template: Path | None = None,
) -> tuple[list[str], list[str]]:
    source = path.read_text(encoding="utf-8")
    if mode not in {"diagram", "gallery", "decorative"}:
        raise ValueError("未知检查模式")
    parser = parsed_document(source, mode)
    errors: list[str] = []
    warnings: list[str] = []

    try:
        for number, fragment in enumerate(svg_fragments(source), 1):
            try:
                ET.fromstring(fragment.source)
            except ET.ParseError as exc:
                errors.append(f"svg {number} 不是良构 XML，无法导出独立 SVG：{exc}")
    except ValueError as exc:
        return errors + [str(exc)], warnings
    check_scripts(parser, errors, gallery_template)
    for tag, rel, value in parser.references:
        finding = reference_error(tag, rel, value)
        if (
            tag == "a"
            and parser.gallery_index
            and value.strip().lower().startswith(("https://", "http://", "//"))
        ):
            # 画廊目录页：仓库导航等 http(s) 外链是正当的，不是交付物远程依赖
            finding = None
        if finding:
            errors.append(finding)
        if parser.gallery_index and (tag == "iframe" or rel == "gallery-preview"):
            target = value.split("#")[0].split("?")[0]
            candidate = (path.parent / target).resolve()
            if (
                not re.fullmatch(r"example-[a-z0-9-]+\.html", target)
                or candidate.parent != path.parent.resolve()
                or not candidate.is_file()
            ):
                errors.append(f"画廊预览只允许同目录的现存示例：{value}")

    css = "\n".join(parser.styles)
    if "fonts.googleapis.com" in source.casefold():
        errors.append(
            "Google Fonts 外链残留——字体已自托管，跑 scripts/embed_fonts.py 或走系统三栈"
        )
    if (
        mode == "diagram"
        and CJK_RE.search("".join(parser.text_nodes))
        and "/*fonts:begin" not in source
    ):
        warnings.append(
            "含汉字但未内嵌字体——交付前运行 scripts/embed_fonts.py，否则断网或换机时回落系统字体"
        )

    # lang
    if parser.html_lang.casefold() != "zh-cn":
        errors.append(f'<html lang> 必须是 "zh-CN"；当前是 {parser.html_lang!r}')

    # 字体层
    stack_defs = {
        role: re.findall(rf"--font-{role}\s*:\s*([^;}}]+)", css)
        for role in ("sans", "serif", "mono")
    }
    for role, values in stack_defs.items():
        if not values:
            errors.append(f":root 缺少 --font-{role} 定义（三栈缺一）")
    if stack_defs["sans"]:
        sans = stack_defs["sans"][0]
        if (
            "pingfang sc" not in sans.casefold()
            and "microsoft yahei" not in sans.casefold()
        ):
            errors.append("--font-sans 缺系统兜底（PingFang SC / Microsoft YaHei）")
    if (
        stack_defs["mono"]
        and "sarasa mono sc" not in stack_defs["mono"][0].casefold()
        and "ui-monospace" not in stack_defs["mono"][0].casefold()
    ):
        errors.append("--font-mono 缺等宽首选或兜底（Sarasa Mono SC / ui-monospace）")

    # SVG 契约（slug 绑定）
    checkable = [
        svg
        for svg in parser.svgs
        if isinstance(svg["attrs"], dict)
        and str(svg["attrs"].get("aria-hidden", "")).casefold() != "true"
    ]
    if not checkable and not (parser.decorative or parser.gallery_index):
        # 调用方显式选择资源模式；交付图表不能由自身标记取得豁免。
        errors.append("至少需要一个可访问（非 aria-hidden）的 SVG")
    stem = path.stem
    root_ids = [svg["attrs"].get("id", "") for svg in checkable]
    if len(checkable) > 1 and (
        not all(root_ids) or len(root_ids) != len(set(root_ids))
    ):
        errors.append("多主图必须有唯一的顶层 SVG id")
    for number, svg in enumerate(checkable, 1):
        attrs = svg["attrs"]
        assert isinstance(attrs, dict)
        title = svg["title"]
        desc = svg["desc"]
        assert isinstance(title, dict) and isinstance(desc, dict)
        if attrs.get("role") != "img":
            errors.append(f"svg {number} 需要 role=img")
        if svg["first"] != "title":
            errors.append(f"svg {number} 的首子元素必须是 <title>")
        if (
            not str(title.get("text", "")).strip()
            or not str(desc.get("text", "")).strip()
        ):
            errors.append(f"svg {number} 的 title/desc 不能为空")
        title_id = title.get("attrs", {}).get("id", "")
        desc_id = desc.get("attrs", {}).get("id", "")
        prefix = stem + "-" + attrs.get("id", "") if len(checkable) > 1 else stem
        expected = (f"{prefix}-title", f"{prefix}-desc")
        if (title_id, desc_id) != expected:
            errors.append(
                f"svg {number} 的 title/desc id 必须是 {expected}；当前是 ({title_id!r}, {desc_id!r})"
            )
        if attrs.get("aria-labelledby", "").split() != [title_id, desc_id]:
            errors.append(f"svg {number} 的 aria-labelledby 必须依次指向 title、desc")

    # 含汉字文本 ≥10px（SVG font-size 属性可判定的部分）
    for size, text in parser.svg_texts:
        if not CJK_RE.search(text):
            continue
        try:
            px = float(str(size).strip().removesuffix("px"))
        except ValueError:
            continue
        if px < 10:
            errors.append(f"含汉字文本字号 {px}px < 10px：「{text.strip()[:20]}」")

    # CSS 里 <10px 的声明（选择器是否含中文脚本判不了，警告级）
    for m in CSS_FONT_SIZE_RE.finditer(css):
        value, unit = float(m.group(1)), m.group(2)
        px = value * 16 if unit == "rem" else value
        if px < 10:
            warnings.append(
                f"CSS font-size {m.group(0)} < 10px——若该选择器作用于含汉字文本即违规"
            )

    # 排版角色值（style-guide 排版角色表 / 字号下限）：页面 eyebrow 一律 12px，
    # 唯一例外 eyebrow-tech（mono 栈）7–8px；h1 下限 1.5rem，clamp() 取其最小档。
    # 只认块内声明了 font-size 的规则——覆盖性小规则（如卡片内 .eyebrow 只改间距）
    # 不声明字号，自然跳过。
    for m in EYEBROW_BLOCK_RE.finditer(css):
        block = m.group(1)
        fs = re.search(r"font-size\s*:\s*([^;]+)", block)
        if not fs:
            continue
        ff = re.search(r"font-family\s*:\s*([^;]+)", block)
        size = css_px(fs.group(1))
        if size is None:
            continue
        if ff and "mono" in ff.group(1).lower():
            if not 7 <= size <= 8:
                errors.append(
                    f"eyebrow-tech 字号应为 mono 7–8px；当前 {fs.group(1).strip()}"
                )
        elif abs(size - 12) > 0.01:
            errors.append(
                f"页面 eyebrow 字号应为 12px（0.75rem）；当前 {fs.group(1).strip()}"
            )
    for m in H1_BLOCK_RE.finditer(css):
        fs = re.search(r"font-size\s*:\s*([^;]+)", m.group(1))
        if not fs:
            continue
        value = fs.group(1).strip()
        cm = re.match(r"clamp\(\s*([\d.]+)(px|rem)\s*,", value)
        size = css_px(f"{cm.group(1)}{cm.group(2)}") if cm else css_px(value)
        if size is not None and size < 24:
            errors.append(f"h1 字号下限 1.5rem（24px）；当前 {value}")

    # 中英混排空格（警告级）
    seen: set[str] = set()
    for node in parser.text_nodes:
        for m in SPACING_RE.finditer(node):
            snippet = node[max(0, m.start() - 4) : m.end() + 4].strip()
            if snippet not in seen:
                seen.add(snippet)
                warnings.append(f"中英混排疑似缺空格：「…{snippet}…」")

    # 4px 网格（仅结构级 rect：节点/分区/hub/格子；遮罩与小型色板骑线属正常设计，
    # path 的 3 位小数交点是 loop 类型的合法精度）
    for m in re.finditer(r"<rect\s+[^>]*>", source):
        tag_src = m.group(0)
        w = re.search(r'width="([\d.]+)"', tag_src)
        h = re.search(r'height="([\d.]+)"', tag_src)
        if not (w and h and float(w.group(1)) >= 60 and float(h.group(1)) >= 40):
            continue
        for attr in ("x", "y", "width", "height"):
            am = re.search(rf'{attr}="([\d.]+)"', tag_src)
            if am and "." not in am.group(1) and float(am.group(1)) % 4:
                warnings.append(f"结构 rect 的 {attr}={am.group(1)} 不在 4px 网格上")
                break

    # 堆叠标尺对齐（警告级，窄域）：≥4 个同 x 同宽的结构 rect 视为条带堆叠，
    # 其左缘外侧近旁的竖线是方向标尺（type-layers.md），y 两端应与堆叠上下缘
    # 精确咬合（±4px）。网格检查只看单点坐标，这条看的是元素之间的几何关系。
    structural_rects = []
    for m in re.finditer(r"<rect\s+[^>]*>", source):
        tag_src = m.group(0)
        coords = {
            a: re.search(rf'{a}="([-\d.]+)"', tag_src)
            for a in ("x", "y", "width", "height")
        }
        if not all(coords.values()):
            continue
        x, y = float(coords["x"].group(1)), float(coords["y"].group(1))
        w, h = float(coords["width"].group(1)), float(coords["height"].group(1))
        if w >= 60 and h >= 40:
            structural_rects.append((x, y, w, h))
    bands: dict[tuple[float, float], list[tuple[float, float]]] = {}
    # 画廊目录页：多张缩略共一文件，跨图坐标比较全是误报——几何完整性由各源
    # example 的 self_check 保证，画廊层只管引用与结构。
    if parser.gallery_index:
        structural_rects = []
    for rx, ry, rw, rh in structural_rects:
        bands.setdefault((rx, rw), []).append((ry, rh))
    stacks = [
        (rx, min(ry for ry, _ in ys), max(ry + rh for ry, rh in ys))
        for (rx, rw), ys in bands.items()
        if len(ys) >= 4
    ]
    if stacks:
        for m in re.finditer(r"<line\s+[^>]*>", source):
            tag_src = m.group(0)
            coords = {
                a: re.search(rf'{a}="([-\d.]+)"', tag_src)
                for a in ("x1", "y1", "x2", "y2")
            }
            if not all(coords.values()):
                continue
            x1, y1, x2, y2 = (float(c.group(1)) for c in coords.values())
            if abs(x1 - x2) > 0.5 or abs(y1 - y2) < 60:
                continue  # 只认足够长的竖线；短刻度、水平线不算标尺
            line_top, line_bottom = min(y1, y2), max(y1, y2)
            for stack_x, stack_top, stack_bottom in stacks:
                if not 4 <= stack_x - x1 <= 120:
                    continue  # 必须贴着堆叠左缘外侧（示例间距 40）
                overlap = min(line_bottom, stack_bottom) - max(line_top, stack_top)
                if overlap < 0.5 * (line_bottom - line_top):
                    continue  # y 向不落在堆叠范围内就不是在给这个堆叠当标尺
                if abs(line_top - stack_top) > 4 or abs(line_bottom - stack_bottom) > 4:
                    warnings.append(
                        f"堆叠左缘外侧竖线（x={x1:g}）的 y 范围 {line_top:g}–{line_bottom:g} 与堆叠上下缘 "
                        f"{stack_top:g}–{stack_bottom:g} 不咬合——方向标尺两端应精确对齐堆叠上下缘（±4px）"
                    )
                break

    # 图例基线一致性（警告级）：图例横线（最底部贯通全宽的发丝横线）下方 30px 内的
    # 全部文字（「图例」标签、图例项、口径注）应共用同一条基线——分用「样本中心 /
    # 文字基线」两套参照会肉眼可见地错落（实测 agent 漂移 4px）。
    legend_line_y: float | None = None
    through_lines: list[float] = []
    for m in re.finditer(r"<line\s+[^>]*>", source):
        tag = m.group(0)
        coords = {
            a: re.search(rf'{a}="([-\d.]+)"', tag) for a in ("x1", "y1", "x2", "y2")
        }
        if not all(coords.values()):
            continue
        x1, y1, x2, y2 = (float(c.group(1)) for c in coords.values())
        if abs(y1 - y2) <= 0.5 and x1 <= 20 and x2 >= 900:
            through_lines.append(y1)
    if parser.gallery_index:  # 画廊页：跨图图例线互不相干，见堆叠检查处注释
        through_lines = []
    if through_lines:
        legend_line_y = max(
            through_lines
        )  # 最底部的贯通横线是图例线（道框/分区线更靠上）
        baselines: dict[float, str] = {}
        for t in re.finditer(r"<text\s+[^>]*>", source):
            ty = re.search(r'\by="([-\d.]+)"', t.group(0))
            tfs = re.search(r'font-size="([\d.]+)"', t.group(0))
            if not ty:
                continue
            if tfs and float(tfs.group(1)) < 10:
                continue  # 图例样本芯片内的码字（7px）与项文字本就异层，不参与同线判定
            y = float(ty.group(1))
            if legend_line_y < y <= legend_line_y + 30:
                snippet = re.search(
                    r">\s*([^<\s][^<]{0,11})", source[t.end() : t.end() + 80]
                )
                baselines.setdefault(y, (snippet.group(1).strip() if snippet else "?"))
        if len(baselines) > 1:
            detail = "、".join(
                f"y={y:g}（{txt}…）" for y, txt in sorted(baselines.items())
            )
            warnings.append(
                f"图例行文字基线不一致：{detail}——同行图例文字应共用一条基线"
            )

    # 焦点信号簇计数（警告级）：accent 系的「面与线」语义簇 ≤2——焦点盒
    # （rect ≥40×20、fill 为 accent 且 α≥0.08）+ 焦点线（line stroke accent、
    # 长 ≥20px）分簇累计；焦点淡染面积（α<0.08）、文字、圆点、图例样本不占预算。
    # 「都重要 = 都不重要」——状态条 / 分组标题再拿 accent 就是第三簇。
    ACCENT_RE = accent_pattern(style_guide)
    focal_boxes = 0
    for m in re.finditer(r"<rect\s+[^>]*>", source):
        tag = m.group(0)
        w = re.search(r'width="([\d.]+)"', tag)
        h = re.search(r'height="([\d.]+)"', tag)
        fill = re.search(r'fill="([^"]+)"', tag)
        ry = re.search(r'\by="([-\d.]+)"', tag)
        if not (w and h and fill and ry):
            continue
        if float(w.group(1)) < 40 or float(h.group(1)) < 20:
            continue
        if not re.match(ACCENT_RE, fill.group(1)):
            continue
        alpha_m = re.search(r",\s*0\.(\d+)\)", fill.group(1))
        if alpha_m and float(f"0.{alpha_m.group(1)}") < 0.08:
            continue
        if legend_line_y is not None and float(ry.group(1)) > legend_line_y:
            continue
        focal_boxes += 1
    focal_lines_count = 0
    for m in re.finditer(r"<line\s+[^>]*>", source):
        tag = m.group(0)
        stroke = re.search(r'stroke="([^"]+)"', tag)
        xy = {a: re.search(rf'{a}="([-\d.]+)"', tag) for a in ("x1", "y1", "x2", "y2")}
        if not (stroke and all(xy.values())):
            continue
        if not re.match(ACCENT_RE, stroke.group(1)):
            continue
        x1, y1, x2, y2 = (float(c.group(1)) for c in xy.values())
        length = ((x2 - x1) ** 2 + (y2 - y1) ** 2) ** 0.5
        if length < 20:
            continue
        if legend_line_y is not None and max(y1, y2) > legend_line_y:
            continue
        focal_lines_count += 1
    # 焦点盒 >2 必警；无焦点盒的纯线焦点图（折线 / 雷达），焦点线 >2 警。
    # 焦点盒的关联线不计数——「任一端是焦点的连线默认 accent」是正当模式。
    if "data-step=" in source:
        pass  # 分步动效图豁免：accent 按步骤轮换是叙事强调，预算归 animation.md 管
    elif focal_boxes > 2 or (focal_boxes == 0 and focal_lines_count > 2):
        warnings.append(
            f"焦点信号簇过多（焦点盒 {focal_boxes} + 焦点线 {focal_lines_count}）"
            "——accent 至多落在 1–2 处，再多「都重要 = 都不重要」"
        )

    # 连线端点贴边（警告级）：line/path 端点落进节点盒或菱形内部（距各边 >2px）
    # = 箭头埋进盒子或起点悬空在盒内。家族规矩是端点贴盒边（type-it-state §3.3）；
    # 容器（分区/道槽）边缘是合法附着面，图例贯通线不参与。
    # 支撑面 = rect（≥40×20，白垫板与节点同几何不碍事）与 polygon（判定菱形等，
    # 按外接框算——marker/微型箭头的 polygon 因尺寸不足自动出局）；
    # <g transform="translate()"> 内的坐标按累计偏移换算。
    surfaces: list[tuple[float, float, float, float]] = []
    endpoint_specs: list[tuple[float, float, str, str]] = []
    lifelines: list[float] = []  # 竖直虚线 = 时序生命线（消息端点的合法附着面）

    def _apply(tx: float, ty: float, nums: list[float]) -> list[float]:
        return [nums[0] + tx, nums[1] + ty]

    translate_stack: list[tuple[float, float]] = []
    current_vb: tuple[float, float] | None = None
    for m in re.finditer(
        r"<g\b[^>]*>|</g>|<svg\b[^>]*>|<rect\s[^>]*>|<polygon\s[^>]*>|<line\s[^>]*>|<path\s[^>]*>",
        source,
    ):
        tag = m.group(0)
        if tag.startswith("<svg"):
            vbm = re.search(r'viewBox="0 0 ([\d.]+) ([\d.]+)"', tag)
            if vbm:
                current_vb = (float(vbm.group(1)), float(vbm.group(2)))
            else:
                # fail-closed：viewBox 缺失或非闭集格式时报错，而不是静默跳过越界检查
                errors.append(
                    f'svg 缺少合法 viewBox（应为 "0 0 W H"，宽高为正数）| {tag[:80]}'
                )
                current_vb = None
            continue
        if tag.startswith("<g"):
            t = re.search(r"translate\(([-\d.]+)[ ,]+([-\d.]+)\)", tag)
            translate_stack.append(
                (float(t.group(1)), float(t.group(2))) if t else (0.0, 0.0)
            )
            continue
        if tag == "</g>":
            if translate_stack:
                translate_stack.pop()
            continue
        tx = sum(o[0] for o in translate_stack)
        ty = sum(o[1] for o in translate_stack)
        if tag.startswith("<rect") or tag.startswith("<polygon"):
            coords = {
                a: re.search(rf'{a}="([-\d.]+)"', tag)
                for a in ("x", "y", "width", "height")
            }
            if tag.startswith("<rect") and all(coords.values()):
                x, y = (
                    float(coords["x"].group(1)) + tx,
                    float(coords["y"].group(1)) + ty,
                )
                w, h = float(coords["width"].group(1)), float(coords["height"].group(1))
            elif tag.startswith("<polygon"):
                pts = [
                    float(v)
                    for v in re.findall(
                        r"-?\d+\.?\d*", re.search(r'points="([^"]+)"', tag).group(1)
                    )
                ]
                xs, ys = pts[0::2], pts[1::2]
                x, y, w, h = (
                    min(xs) + tx,
                    min(ys) + ty,
                    max(xs) - min(xs),
                    max(ys) - min(ys),
                )
            else:
                continue
            if w >= 40 and h >= 20:
                surfaces.append((x, y, w, h, current_vb))
        elif tag.startswith("<line"):
            coords = {
                a: re.search(rf'{a}="([-\d.]+)"', tag) for a in ("x1", "y1", "x2", "y2")
            }
            if not all(coords.values()):
                continue
            x1, y1, x2, y2 = (float(c.group(1)) for c in coords.values())
            if abs(y1 - y2) < 0.5 and abs(x2 - x1) > 500 and "0.10" in tag:
                continue  # 图例贯通线
            if abs(x1 - x2) < 0.5 and "stroke-dasharray" in tag:
                lifelines.append(x1 + tx)  # 时序生命线：竖直虚线
            endpoint_specs.append((x1 + tx, y1 + ty, "起", tag, current_vb))
            endpoint_specs.append((x2 + tx, y2 + ty, "终", tag, current_vb))
        elif tag.startswith("<path"):
            d = re.search(r' d="(M [\d.]+,[\d.]+ [^"]+)"', tag)
            if not d:
                continue
            nums = re.findall(r"[\d.]+", d.group(1))
            cur = [float(nums[0]) + tx, float(nums[1]) + ty]
            endpoint_specs.append((cur[0], cur[1], "path起", tag, current_vb))
            for cmd, argstr in re.findall(r"([MHVLQ]) ([\d., ]+)", d.group(1)):
                args = [float(v) for v in re.findall(r"-?\d+\.?\d*", argstr)]
                if cmd == "M":
                    cur = [args[0] + tx, args[1] + ty]
                elif cmd == "H":
                    cur[0] = args[-1] + tx
                elif cmd == "V":
                    cur[1] = args[-1] + ty
                else:  # L / Q：终点取最后两个数
                    cur = [args[-2] + tx, args[-1] + ty]
            endpoint_specs.append((cur[0], cur[1], "path终", tag, current_vb))

    if parser.gallery_index:  # 画廊页：跨图端点/容器互不相干，见堆叠检查处注释
        endpoint_specs = []
    for px, py, kind, tag_src, _vb in endpoint_specs:
        if any(abs(px - lx) <= 8 for lx in lifelines):
            continue  # 时序消息端点贴生命线/激活条（组合片段框内的消息线首例所立）
        holders = [
            (x, y, w, h)
            for (x, y, w, h, _b) in surfaces
            if x - 1 <= px <= x + w + 1 and y - 1 <= py <= y + h + 1
        ]
        if not holders:
            continue
        if any(
            abs(px - x) <= 2
            or abs(px - x - w) <= 2
            or abs(py - y) <= 2
            or abs(py - y - h) <= 2
            for (x, y, w, h) in holders
        ):
            continue
        # hub-and-spoke 豁免：≥3 根辐条从同一盒内部同一点辐射（radar 轴辐 / 全景 hub）
        # ——辐条压在 hub 底下是设计，不是埋箭头。
        cluster = sum(
            1
            for (qx, qy, _k, _t, _vb) in endpoint_specs
            if abs(qx - px) <= 8 and abs(qy - py) <= 8
        )
        if cluster >= 3:
            continue
        if any(not (w >= 400 or h >= 150) for (x, y, w, h) in holders):
            warnings.append(
                f"连线{kind}端点埋进节点盒/菱形内 ({px:g},{py:g})——端点应贴边线 | {tag_src[:70]}"
            )
        else:
            warnings.append(
                f"连线{kind}端点悬在容器内空白处 ({px:g},{py:g})——应贴容器边或目标盒边 | {tag_src[:70]}"
            )

    # 内容越界（警告级）：有效坐标（含组平移）超出 viewBox——动效图曾因此溢出
    # 画布 80 单位而 EXEMPT 漏检（paved 右列 1080>1000 一案），此为回归闸。
    for x, y, w, h, vb in surfaces:
        if vb and (x + w > vb[0] + 2 or y + h > vb[1] + 2):
            warnings.append(
                f"元素 ({x:g},{y:g},{w:g},{h:g}) 越出画布 {vb[0]:g}×{vb[1]:g}"
            )
    for px, py, kind, tag_src, vb in endpoint_specs:
        if vb and (px > vb[0] + 2 or py > vb[1] + 2):
            warnings.append(
                f"连线{kind}端点 ({px:g},{py:g}) 越出画布 {vb[0]:g}×{vb[1]:g} | {tag_src[:60]}"
            )

    # 颜色出处层（值级闭集，与 reskin 换肤机器同源）
    check_colors(source, errors, style_guide, path.stem, parser.gallery_index)

    # 自含层（SVG 脱离页级 CSS 仍成立）+ 画廊层（仅目录页）
    check_svg_self_containment(source, path.stem, errors)
    if parser.gallery_index:
        if not re.search(r"<(?:html|body)\b[^>]*\bdata-gallery-index(?:\s|>)", source):
            errors.append("画廊模式需要目录根标记")
        if not re.search(r'role=["\']tabpanel["\']', source) or not re.search(
            r"<iframe\b", source
        ):
            errors.append("画廊需要分组面板与本地预览 iframe")
        check_gallery_counts(source, errors)
    if parser.decorative and (checkable or not parser.svgs):
        errors.append("装饰资源须含 SVG 且全部 aria-hidden=true")

    return errors, warnings


def main() -> int:
    argument_parser = argparse.ArgumentParser(description=__doc__)
    argument_parser.add_argument("files", nargs="+", type=Path)
    argument_parser.add_argument(
        "--style-guide",
        type=Path,
        help="生效样式指南或品牌档案；默认读取技能内的 style-guide.md",
    )
    argument_parser.add_argument(
        "--mode",
        choices=["diagram", "gallery", "decorative"],
        default="diagram",
        help="调用方选择检查契约；文件内标记不能切换模式",
    )
    argument_parser.add_argument(
        "--gallery-template", type=Path, help="画廊模式的规范模板，由调用方提供"
    )
    args = argument_parser.parse_args()
    failed = False
    for path in args.files:
        try:
            errors, warnings = verify(
                path,
                args.style_guide,
                args.mode,
                gallery_template=args.gallery_template,
            )
        except (OSError, UnicodeError, ValueError) as exc:
            errors, warnings = [str(exc)], []
        if errors:
            failed = True
            print(f"FAIL {path}")
            for error in errors:
                print(f"  - {error}")
            for warning in warnings:
                print(f"  ~ {warning}")
        elif warnings:
            print(f"OK（有警告） {path}")
            for warning in warnings:
                print(f"  ~ {warning}")
        else:
            print(f"OK {path}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
