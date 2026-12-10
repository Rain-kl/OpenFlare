# 导出 SVG / PNG / PDF

把生成的图表 HTML 转成源文件旁的可移植 `.svg`、`.png` 或 `.pdf`。**只在手动要求时执行——绝不主动运行。**

## 触发

以下情况加载本文：

- 用户调用 `/diagram-design-cn:export-diagram <html 文件>`（插件的斜杠命令，定义在仓库根目录的 `commands/export-diagram.md`）。
- 用户用自然语言要求把图导出、保存、栅格化、转换或下载为 `.svg`、`.png` 或 `.pdf`。常见说法：
  - 「导出成 PNG」
  - 「存成 SVG」
  - 「给我这张图的 PNG」
  - 「转成 PDF 打印用」
  - 「PNG 和 SVG 都要」

斜杠命令只是一层薄包装，交给本文处理——两条路径执行下面同一套流程。

## 统一入口：`export.py`

中文版用一个脚本完成三种格式。在用户的项目目录里，按技能目录的绝对路径调用：

```bash
python3 <技能目录>/scripts/export.py 图.html --format svg
python3 <技能目录>/scripts/export.py 图.html --format png --scale 2
python3 <技能目录>/scripts/export.py 图.html --format pdf [--page-size a4]
```

| 参数 | 作用 |
|---|---|
| `--format svg\|png\|pdf` | 必填，输出格式 |
| `-o, --output 路径` | 输出路径；默认写到源文件旁，扩展名换成对应格式。目标不能是源 HTML 本身 |
| `--scale N` | PNG 倍率，每个 viewBox 单位的设备像素，1–4，默认 2，可用小数 |
| `--page-size a4\|a3\|letter` | PDF 改为横向整张纸、10mm 边距；不给则按图的 viewBox 精确裁切 |
| `--style-guide 档案` | 质量门使用的样式或品牌档案（默认 `styles/default.json`） |
| `--system-fonts` | SVG 不携带内嵌字体，只用系统字体栈 |
| `--no-check` | 跳过质量门（不推荐，只用于已知警告的预览） |

### 用中文文件名导出

源文件无需先改成英文名。以下命令在技能目录把画廊标准流程图另存为中文文件名，再导出同名 SVG。`reskin.py` 会同步更新 SVG 的图题和说明 ID；直接手动改名时，也要更新对应的 ID 和 `aria-labelledby`。

```bash
python3 scripts/reskin.py --skin default assets/example-flowchart.html -o 线上告警处置.html
python3 scripts/export.py 线上告警处置.html --format svg
```

得到 `线上告警处置.svg` 后可断网打开，或将它和另一张不同中文源文件名的 SVG 内联到同一份 HTML。根样式作用域和箭头定义前缀由各自源文件名生成。

它按顺序做三件事：

1. **先过质量门。** 调用 `check.py`（上游 `self_check.py --offline` + `verify_geometry.py` + 中文 `zh_check.py`）。有错误就打印并以退出码 1 停止，不写任何文件；警告逐条打印（`~` 开头）但不拦截。质量门错误先修源图——导出成功不等于图表质量合格。
2. **自动内嵌字体。** 源图含汉字却没有 `/*fonts:begin*/` 内嵌块时，在临时副本里跑 `embed_fonts.py`，只内嵌实际用到的字；源文件不变。缺 `fonttools` + `brotli` 时在 stderr 提示「按系统字体渲染」并继续。
3. **交给上游转换器。** SVG 由 `export_svg.py` 完成，PNG 由 `export_png.py`，PDF 由 `export_pdf.py`。下文各节描述的就是这三个脚本的行为。

### 直接使用底层脚本

上游的三个转换器仍随技能分发，可以单独调用。区别是：它们**不跑质量门，也不自动内嵌字体**——源图未内嵌字体时，导出物按目标机器的字体回退显示。需要底层专有选项（如 PDF 的 `--full-page`）时才直接用：

```bash
python3 <技能目录>/scripts/export_svg.py 图.html [输出.svg] [--system-fonts]
python3 <技能目录>/scripts/export_png.py 图.html 输出.png [倍率]
python3 <技能目录>/scripts/export_pdf.py 图.html [输出.pdf] [--page-size a4|a3|letter] [--full-page]
```

先跑 `embed_fonts.py 图.html` 再直接调用这些脚本，结果与 `export.py` 一致。

## 范围

默认的单图 PDF（含指定纸张）保留图表在原 DOM 中的父级结构，因此 `.diagram-container svg` 等祖先选择器、继承的 CSS 变量及独立的 SVG 定义仍可生效。页眉与讲解卡片只在请求 `--full-page` 时一起输出。灰阶打印可参考[灰阶印刷示例](../assets/example-preset-mono-print-full.html)。

三种格式都**只导图本身**——只有 `<svg>` 节点。讲解包装（页眉、讲解卡片、`-full` 变体的页脚）有意丢掉：导出物就是图，适合放进 Figma、幻灯片、社交卡片或博客配图。唯一例外是 `export_pdf.py --full-page`。

只导 SVG 时保留源里的 `<title>` 与 `<desc>`。它们按图与变体加前缀的 ID，让同一页面上的多张图各自保有唯一的无障碍名称。

在一个宿主文档里内联多张导出的 SVG，还要求 `<defs>` 里的 ID（marker、pattern、渐变、滤镜、裁剪路径、蒙版、symbol）带命名空间。导出流程用源文件 slug 给这些 ID 加前缀，并改写对应的 `url(#…)` / `href="#…"` 引用，这样浅色图与旁边的 `-dark` 孪生图不会悄悄共用箭头。只保证无障碍名称唯一是不够的。

用户明确要「连卡片一起的整页截图」，那是另一种请求——PDF 用 `export_pdf.py --full-page`，或者用系统 / 浏览器自带的整页截图。

## SVG 导出流程

**优先用随包脚本**：`export.py --format svg`（或底层 `export_svg.py`）。

`--system-fonts` 跳过随内嵌块带来的 `@font-face` 声明（第 5 步），SVG 只靠字面字体栈回退到系统字体；图表 CSS 照常带过去。中文版的 SVG **从不注入远程字体 `@import`**——上游会注入 Google Fonts 导入，本项目已给 `export_svg.py` 打补丁去掉这一步，字体只以内嵌 `@font-face` 的形式随文件走。

源文件读取或输出写入失败时退出码 2 并给出诊断。viewBox 必须是四个有限数且宽高为正；空的或无效的 viewBox 会被拒绝。「有 class 无样式」检查只看真实的非空 `class` 属性；注释、可见文字、空 class 值和 `data-class` 元数据不要求样式表。导出选择活的 SVG 并带上活的样式块；HTML 注释与脚本字面量不贡献图或 CSS。所选 SVG 止于它自己的闭合标签，所以嵌套的图标 `<svg>` 留在其中。所选 SVG 内的注释保持原样，但 XML 禁止注释里出现 `--` 以及以 `-` 结尾的注释：每个 `--` 变成 `- -`，结尾的 `-` 后补一个空格。下面的转换（CSS 继承、defs ID 命名空间、rgba 规范化、有 class 无样式检查）以该脚本为准。只在脚本不可用时才重新实现，并保持行为一致。

文字与属性里的数字字符引用按 HTML 规则解码，包括不带分号的十进制 / 十六进制形式，以及 `&#128;` → `€` 的映射。已转义的引用只解码一次；注释、CDATA 以及原始 style / script 内容不参与这一规范化。XML 无法表示的字符会让导出失败，而不是被悄悄删掉。

### 手工算法（脚本做了什么）

1. 读取源 HTML 文件。
2. 提取**第一个**顶层 `<svg ...>...</svg>` 元素。跳过 HTML 注释、`<script>` 与 `<style>` 内容，然后数 `<svg` 开标签与 `</svg>` 闭标签（自闭合的 `<svg .../>` 不算打开），计数回到零时停止。整体读取带引号的属性值，避免其中的 `>` 或 `/>` 提前结束标签。非贪婪正则会停在嵌套图标的 `</svg>` 上把图截断。多数生成的图只有一个顶层 SVG；有多个时第一个就是图（画廊文件除外——见「边界情况」）。
3. 让它能独立存在：
   - 确保开标签带 `xmlns="http://www.w3.org/2000/svg"`，缺就补上。SVG 命名空间必须属于根 SVG 元素；写在后代元素上不算。根上显式声明了不兼容的命名空间时拒绝导出。
   - 确保有 `viewBox`。技能的模板都带；缺失时提醒用户，不要猜。
   - `role="img"`、`aria-labelledby` 与首子元素 `<title>` / `<desc>` 按原样保留。
   - 把只在 HTML 中合法的属性语法改写成 XML：无值属性（`<g data-motion-item>`）变成 `data-motion-item=""`，无引号的值加双引号。标签与属性里已知的 HTML 命名字符引用转成等价的 XML 安全文本（如 `&nbsp;` 变成不换行空格）。`&copy`、`&nbsp` 这类 HTML 旧式名称不带分号也会解码，但在属性值里、后一个字符是字母、数字或 `=` 时不解码，与浏览器一致。只解码一次并转义 XML 定界符；已转义的引用保持转义。注释、CDATA 与原始 style / script 内容保持原样；style / script 开标签上的属性与其他属性做同样的引用转换。
   - 让注释成为合法 XML。CDATA 之外每个 `<!-- ... -->` 里，把每个 `--` 改成 `- -`，以 `-` 结尾的注释体后补一个空格。浏览器会在下一个 `-->` 之前就关闭的注释（`<!-->`、`<!--->`，或含 `--!>` 的）直接拒绝：它后面的标记是活的，改写注释会把它们藏起来。
   - 在开标签 `<svg>` 上设 `id="<slug>-root"`，`<slug>` 由去掉扩展名的源文件名生成（如 `example-loop.html` → `example-loop`）。若按 ASCII 规则清理后为空，例如文件名是 `流程.html`，将原文件名主体的 UTF-8 字节转为小写十六进制，前加 `u-`、末尾加 `-`，得到 `u-e6b581e7a88b-`。这个 ID 给带过来的 CSS 划定作用域，几张内联图的规则不会互相泄漏。替换已有的 SVG 根 ID 时，把带过来的 CSS 里指向该根的完整 ID 记号（含转义写法）一并改指；`.diagram#original` 这类复合选择器仍绑定在根上，不另加祖先。后代 ID 与引号内的选择器值不变；未转义的点属于类选择器，不属于 ID 记号。
4. **把页面 CSS 带进 SVG。** 用类定义样式的图（loop 家族、process、medallion、data-flow 等）在页面 `<style>` 里声明填充和字体——`.station`、`.hub`、`.node-name` 等。只提取光秃秃的 `<svg>` 会得到黑盒子。把页面的图表规则复制进 `<defs>` 里的 `<style>`，然后：
   - 解析规则前先拆开 SVG 样式表文本里的 CDATA 段，再去掉真正的 CSS 注释，使 XML 定界符和注释都不会混进选择器。引号字符串和转义里看起来像注释的文本要保留：`[data-label="net/*retained*/revenue"]` 仍须匹配原属性值。CDATA 内容按原始文本保留，不做 XML 解码；带过去的副本在下面统一 XML 转义。原来内嵌的样式表留在 SVG 中。HTML 样式表里看起来像 CDATA 的文本按字面保留，包括 SVG `foreignObject`、`desc`、`title` 元素内的。HTML 里嵌套的 `<svg>` 切回 SVG 样式表处理方式。
   - 图表规则保留在原来的 `@media` 条件里，包括嵌套条件；只用于打印的着色不能变成屏幕着色。关键帧主体保持完整；普通标识符名（含带引号的）以及样式表 / 内联中匹配的 `animation` 或 `animation-name` 绑定加上 SVG 根 ID 前缀，避免内联的几张图共用一个动画名。内联 style 的字符引用在检查 CSS 名称前解码一次，写成 XML 时转义一次；声明里的注释保留。自定义属性的 `{ … }` 值是记号数据，按字面保留，包括其中的 `animation` 文本。带字面动画名的时长变量仍受支持。转义 / 复杂名称、无法解析的变量动画名、有歧义的简写关键字名、SVG 本地的动画样式表，以及绑定到被改名关键帧的嵌套普通规则动画声明，都会被明确拒绝，而不是悄悄改指。这些不受支持的动画情形返回退出码 2，不写 SVG。包含普通规则的块级 at-rule（含 `@layer`、`@container`）保留分组与作用域着色。不受支持的纯声明块会被丢弃并给出警告；规则之间多余的右花括号被忽略，与浏览器的 CSS 恢复行为一致。
   - 把 `:root { … }` 自定义属性重新挂到 `#<slug>-root` 上，让图保留自己的令牌。
   - 从 `<svg>` 元素开始的选择器改为从根开始：`svg .zone` 变成 `#<slug>-root .zone`，`svg text` 变成 `#<slug>-root text`。导出后的根元素就是 `<svg>` 本身，所以 `#<slug>-root svg .zone` 什么也匹配不到。
   - 只在顶层逗号处拆分选择器列表。加作用域时保留带引号和转义的属性值、函数参数与有意义的空白。
   - 其余保留的选择器都加 `#<slug>-root ` 前缀（如 `.station` → `#example-loop-root .station`）。
   - **丢掉**页面装饰：`*`、`html`、`body`、`main`、`h1`/`h2`/`h3`、`p`、`.frame`、`.eyebrow`、`.summary`、`.card(s)`、`.footer`、`.header`，以及光秃秃的 `svg { min-width: … }` 布局规则。只有裸 `svg` 选择器属于布局；`svg .zone` 与 `svg text` 是图表规则（见上）。这些规则不能跟着片段走。
   - 把被丢弃的 `body` 规则里的 `color` 与 `font-family` 挪到 `#<slug>-root` 上。SVG 内容会继承这两项：`stroke="currentColor"` 读 `color`，没有自己字体规则的文字读 `font-family`。
   - 把带过来的 CSS 文本**做 XML 转义**（`&` → `&amp;`，`<` → `&lt;`）后再插进 SVG。规则体可能含 XML 敏感字符（如 `content: "R&D"`）；一个裸 `&` 就会让独立文件无法解析。
5. **字体随内嵌块带过去，不注入远程导入。** 源 HTML（或 `export.py` 生成的临时副本）里 `/*fonts:begin*/ … /*fonts:end*/` 块中的 `@font-face`（woff2 子集，data URL）作为图表 CSS 的一部分保留下来，与带过来的规则合并进同一个 `<defs>` `<style>`（不要再加第二个 `<defs>`）。不写任何 `@import url('https://fonts.googleapis.com/…')`。需要新建 `<defs>` 时，插在已有的开头 `<title>` 与 `<desc>` 之后，守住首子元素无障碍标题契约：
     ```svg
     <defs>
       <style>@font-face { font-family: 'Noto Sans SC'; font-weight: 600; src: url(data:font/woff2;base64,…) format('woff2'); }
       /* …加了作用域的图表规则… */
       </style>
       <!-- 已有的 marker / pattern 留在这里 -->
     </defs>
     ```
   用 `--system-fonts` 时省略这些 `@font-face`，只留字面字体栈。
6. **给 `<defs>` ID 加命名空间。** 给每个可引用的 defs ID——`marker`、`pattern`、`linearGradient`、`radialGradient`、`filter`、`clipPath`、`mask`、`symbol`，以及可复用图形（`g`、`path`、`rect`、`circle`、`ellipse`、`line`、`polyline`、`polygon`、`text`、`image`、`use`）上的——加 `<slug>-` 前缀，并改写对应的 `url(#…)` 与 `href="#…"` / `xlink:href="#…"` 引用。比较 ID 与片段值时先做 XML 字符引用解码，让等价的命名引用与数字引用保持连通。对着色 / 引用属性、内联样式和样式表里可识别的本地 CSS URL 形式（字面 `url(...)`，不区分大小写），比较片段身份前先解码十六进制转义，加前缀时保留原来的转义写法；`url(#\70 aint)` 必须仍连到加了命名空间的 `paint` 定义。看起来像 URL 的元数据与带引号的 CSS 字符串内容按字面保留。改指内嵌样式规则里的 ID 选择器，声明里的颜色与无关 ID 不变。保留 URL 的引号，片段 ID 区分大小写匹配（CSS 的 `url` 关键字不区分大小写）。**按 ID 长度从长到短**改写，免得 `arrow-accent` 被较短的 `arrow` 规则截断。带引号的本地 URL（`url("#arrow")`、`url('#arrow')`，包括属性里 XML 转义过的引号）与不带引号的同样改写。无关的片段 ID 与非本地 URL 不变。例：`example-loop.html` 里的 `id="arrow"` 变成 `id="example-loop-arrow"`，引用变成 `marker-end="url(#example-loop-arrow)"`。
7. 为严格的 SVG 1.1 消费方规范化颜色。本设计系统的令牌写成 `rgba(...)`（见 `style-guide.md`），在按 CSS 读颜色的地方都正确——浏览器、Figma、Illustrator。PowerPoint 的 SVG 导入器不是：它把 `rgba(...)` 和 `transparent` 当成无法识别，涂成**不透明黑色**，一层若有若无的底色变成实心黑块，把里面的标签吞掉。只在能保住 alpha 时才规范化着色属性：可以合并本地的着色透明度属性；但当 CSS 或继承来的透明度、或元素及其子元素上的着色覆盖使拆分不安全时，保留 RGBA。无关的简单 CSS 规则不妨碍规范化。写文件前应用下面这套完整做法：

   ```python
   import re
   import math
   import html as html_entities
   import xml.etree.ElementTree as ET
   from typing import Callable


   CSS_COMMENT_RE = re.compile(r"/\*.*?\*/", re.DOTALL)


   XML_OPAQUE_OPEN_RE = re.compile(r"<!--|<!\[CDATA\[")


   START_TAG_RE = re.compile(
       r"<([A-Za-z][\w:.-]*)"
       r"((?:\s+[^\s\"'<>/=]+(?:\s*=\s*(?:\"[^\"]*\"|'[^']*'|[^\s\"'=<>`]+))?)*)"
       r"(\s*/?)>"
   )


   TAG_ATTR_RE = re.compile(
       r"(\s+)([^\s\"'<>/=]+)(?:(\s*=\s*)(\"[^\"]*\"|'[^']*'|[^\s\"'=<>`]+))?"
   )


   STYLE_BLOCK_RE = re.compile(r"<style\b[^>]*>(.*?)</style\s*>", re.IGNORECASE | re.DOTALL)


   CSS_RULE_ATOM = r'''(?:/\*(?:[^*]|\*(?!/))*\*/|\\[\s\S]|"(?:\\[\s\S]|[^"\\])*"|'(?:\\[\s\S]|[^'\\])*'|/(?!\*)|[^{}"'\\/])'''


   RULE_RE = re.compile(rf"({CSS_RULE_ATOM}+)\{{({CSS_RULE_ATOM}*)\}}", re.DOTALL)


   RGBA_ATTR_RE = re.compile(
       r'(fill|stroke)="rgba\(\s*([+-]?\d+)\s*,\s*([+-]?\d+)\s*,\s*([+-]?\d+)\s*,\s*([+-]?\d*\.?\d+)\s*\)"'
   )


   def _rewrite_start_tags(svg: str, transform: Callable[[re.Match[str]], str]) -> str:
       """Transform actual start tags, preserving comments and CDATA sections."""
       out: list[str] = []
       pos = 0
       while True:
           opener = XML_OPAQUE_OPEN_RE.search(svg, pos)
           text_end = opener.start() if opener else len(svg)
           out.append(START_TAG_RE.sub(transform, svg[pos:text_end]))
           if opener is None:
               break
           closer = "-->" if opener.group(0) == "<!--" else "]]>"
           close_at = svg.find(closer, opener.end())
           stop = len(svg) if close_at == -1 else close_at + len(closer)
           out.append(svg[opener.start() : stop])
           pos = stop
           if close_at == -1:
               break
       return "".join(out)


   def _decoded_css_property_text(style: str) -> str:
       """Read opacity spellings conservatively without changing carried CSS."""
       style = CSS_COMMENT_RE.sub("", html_entities.unescape(style))

       def escape(match: re.Match[str]) -> str:
           hexadecimal, literal = match.groups()
           if hexadecimal is not None:
               value = int(hexadecimal, 16)
               return chr(value) if 0 < value <= 0x10FFFF and not 0xD800 <= value <= 0xDFFF else "\ufffd"
           return "" if literal in "\r\n\f" else literal

       return re.sub(r"\\(?:([0-9a-fA-F]{1,6})(?:\r\n|[ \t\r\n\f])?|([\s\S]))", escape, style)


   def _css_paint_may_target_descendants(selector: str, children: list[ET.Element]) -> bool:
       """Exclude provably unrelated simple selectors; preserve unknown CSS cascades."""
       for branch in selector.split(","):
           terminal = re.split(r"[\s>+~]+", branch.strip())[-1]
           # Unsupported selectors remain conservative, including escaped names,
           # attribute selectors and pseudo-classes that can affect descendant paint.
           if not re.fullmatch(r"(?:[A-Za-z][\w-]*|\*)?(?:[.#][\w-]+)*", terminal) or not terminal:
               return True
           tag = re.match(r"^[A-Za-z][\w-]*", terminal)
           classes = re.findall(r"\.([\w-]+)", terminal)
           ids = re.findall(r"#([\w-]+)", terminal)
           for child in children:
               if tag and child.tag.rsplit("}", 1)[-1] != tag.group(0):
                   continue
               if all(name in child.get("class", "").split() for name in classes) and all(
                   name == child.get("id") for name in ids
               ):
                   return True
       return False


   def normalize_rgba_presentation_attrs(svg: str) -> str:
       """Split rgba paint and combine its alpha with existing presentation opacity."""

       # A parent's paint and opacity may be inherited independently. Converting
       # its color alpha into opacity would also change children overriding paint.
       try:
           elements = list(ET.fromstring(svg).iter())
           descendants = {
               index: list(element.iter())[1:]
               for index, element in enumerate(elements) if len(element)
           }
       except ET.ParseError:
           return svg  # The existing final XML validator supplies the public error.
       opacity_counts = {"fill-opacity": 0, "stroke-opacity": 0}
       styles = list(STYLE_BLOCK_RE.findall(svg))

       def collect_opacity_context(match: re.Match[str]) -> str:
           for attr in TAG_ATTR_RE.finditer(match.group(2)):
               key, value = attr.group(2), attr.group(4)
               if key in opacity_counts:
                   opacity_counts[key] += 1
               elif key == "style" and value is not None:
                   styles.append(value[1:-1])
           return match.group(0)

       _rewrite_start_tags(svg, collect_opacity_context)
       css_opacity = {
           key for key in opacity_counts
           if any(re.search(rf"(?:^|[;{{])\s*{key}\s*:", _decoded_css_property_text(style), re.IGNORECASE)
                  for style in styles)
       }

       position = 0

       def normalize_tag(match: re.Match[str]) -> str:
           nonlocal position
           children = descendants.get(position, [])
           element = elements[position]
           position += 1
           name, attrs, end = match.groups()
           values = {
               attr.group(2): attr.group(4)[1:-1]
               for attr in TAG_ATTR_RE.finditer(attrs)
               if attr.group(4) is not None
           }
           updates: dict[str, str] = {}
           additions: list[str] = []
           for prop in ("fill", "stroke"):
               value = values.get(prop, "")
               if value == "transparent":
                   updates[prop] = "none"
                   continue
               rgba = RGBA_ATTR_RE.fullmatch(f'{prop}="{value}"')
               if rgba is None:
                   continue
               _, r, g, b, alpha = rgba.groups()
               opacity_name = f"{prop}-opacity"
               # Presentation opacity may be overridden by CSS or inherited from
               # another element. Preserve the color alpha when that cascade is
               # unresolved instead of replacing it with opaque RGB.
               # Converting a parent is safe when descendants inherit its paint.
               # Preserve alpha if a descendant overrides that paint, including
               # a conservatively detected stylesheet or inline declaration.
               inline_paint = re.search(
                   rf"(?:^|[;{{])\s*{prop}\s*:",
                   _decoded_css_property_text(element.get("style", "")), re.I,
               )
               descendant_paint = any(
                   prop in child.attrib
                   or re.search(rf"(?:^|[;{{])\s*{prop}\s*:",
                                _decoded_css_property_text(child.get("style", "")), re.I)
                   for child in children
               )
               stylesheet_paint = any(
                   re.search(rf"(?:^|[;{{])\s*{prop}\s*:", _decoded_css_property_text(rule.group(2)), re.I)
                   and _css_paint_may_target_descendants(rule.group(1), [element] + children)
                   for style in STYLE_BLOCK_RE.findall(svg)
                   for rule in RULE_RE.finditer(CSS_COMMENT_RE.sub("", style))
               )
               if inline_paint or descendant_paint or stylesheet_paint or opacity_name in css_opacity or opacity_counts[opacity_name] > int(opacity_name in values):
                   continue
               opacity = alpha if 0 <= float(alpha) <= 1 else "0" if float(alpha) < 0 else "1"
               if opacity_name in values:
                   try:
                       original = values[opacity_name].strip()
                       amount = float(original.rstrip("%")) / (100 if original.endswith("%") else 1)
                   except ValueError:
                       continue  # Keep paint intact when the opacity cannot be resolved here.
                   if not math.isfinite(amount):
                       continue
                   opacity = format(min(1, max(0, amount)) * max(0, min(1, float(alpha))), ".12g")
                   updates[opacity_name] = opacity
               else:
                   additions.append(f' {opacity_name}="{opacity}"')
               updates[prop] = "#{:02x}{:02x}{:02x}".format(*(max(0, min(255, int(c))) for c in (r, g, b)))

           def replace_attr(attr: re.Match[str]) -> str:
               space, key, _equals, _value = attr.groups()
               return f'{space}{key}="{updates[key]}"' if key in updates else attr.group(0)

           return f"<{name}{TAG_ATTR_RE.sub(replace_attr, attrs)}{''.join(additions)}{end}>"

       return _rewrite_start_tags(svg, normalize_tag)


   svg = normalize_rgba_presentation_attrs(svg)
   ```

   通道与 alpha 被夹在 CSS 范围 0–255 与 0–1 内，越界的 rgba 值转换后仍保持浏览器里的着色。每个通道两侧的 `\s*` 既容忍带空格的 `rgba(41, 49, 79, 0.03)`，也接受模板通常用的紧凑写法 `rgba(20,23,31,0.03)`；`\d*\.?\d+` 接受带或不带前导零的 alpha（`0.03` 与 `.03` 在令牌里都出现过）。匹配只作用于 `fill="..."` / `stroke="..."` 着色属性。用类定义样式的图仍可能通过自定义属性（如 `--accent-tint`）在内嵌 `<style>` 里带 `rgba(...)`；这种写法在浏览器和 Figma / Illustrator 里都正确，不在这一轮着色属性处理的范围内。（品牌档案理论上可能引入 `hsl()` 之类第三种写法；目前任何令牌都没有，所以这一轮不处理——真引入时再扩展正则。）
8. **检查：** 导出的 SVG 仍有 `class=` 却没有图表 CSS 规则时，停下来修 CSS 继承那一步——这样的片段会渲染成黑盒子。只有字体的 `<style>`（只有 `@font-face`、没有规则）**不算**通过。
9. 文件开头加 `<?xml version="1.0" encoding="UTF-8"?>\n`，使其成为良构 XML。
10. 写到源文件旁的 `<文件名>.svg`（如 `example-architecture.html` → `example-architecture.svg`）。用户给了明确输出路径时照办。

### 需要告诉用户的注意事项

导出的 SVG 带内嵌字体子集，现代浏览器里字形与 HTML 一致。但部分工具不读 SVG 内的 `@font-face`（离线 Illustrator、一些 Figma 导入路径、PowerPoint、旧版 SVG 查看器），会替换字体，中文可能回落到本机黑体或宋体。要像素级一致，推荐 PNG；要矢量又要字形一致，推荐 PDF。用 `--system-fonts` 导出的 SVG 体积更小，但字形完全取决于打开它的机器。

## PNG 导出流程

渲染**原始 HTML**（不是提取出的 SVG），只截取 `<svg>` 元素的包围盒。这样字体加载可靠（源 HTML 里本来就接好了，`export.py` 还会先在临时副本里内嵌），又满足「只导图」规则。PNG 始终是**透明背景**（`omit_background=True`），放在任何颜色的幻灯片或文档上都不会有白边。带动效的 HTML 追加 `?motion=static`，等待 `document.fonts.ready`，截图前确认动效根节点有 `data-frame="static"`；绝不按任意的挂钟延时导出。

### 依赖检测

运行之前，确认要用的 Python 解释器里装了 Playwright：

```
python3 -c "import playwright"
```

失败就试 `python -c "import playwright"`（Windows 上常用的命令）。用通过导入检测的那个解释器执行下面的栅格化命令。两个都失败时，把下面这段话原样告诉用户并停止：

> 没有可用的 Playwright。PNG / PDF 导出需要宿主环境提供已批准的 Playwright 安装和兼容的浏览器（如 `python3 -m pip install playwright` 后执行 `python3 -m playwright install chromium`）；本技能从不自动安装运行时依赖。装好后让我再导出一次。

不要自动安装。用户要的是一个功能，不是一次系统改动。SVG 导出只需要 Python，不受影响。

### 栅格化

工作目录保持为用户的项目目录，让相对的输入、输出路径仍在那里解析。用通过检测的解释器，按解析出的技能目录绝对路径调用：`python3 <技能目录>/scripts/export.py <源.html> --format png [--scale N] [-o 输出.png]`，或底层 `python3 <技能目录>/scripts/export_png.py <源.html> <输出.png> [倍率]`。

`networkidle` 等待超时（代理后面卡住的样式表等）时，脚本用 `window.stop()` 取消未完成的加载，用回退字体截图，并在 stderr 打印警告——把这条警告转告用户。中文版不加载远程字体，正常情况下不会碰到这条路径；出现时多半是图里残留了外链，先跑 `check.py`。其他错误照常抛出，导出失败。脚本请求完整的静态动效帧，等待字体就绪，并拒绝没有到达 `data-frame="static"` 的动效根节点；不含脚本的普通图不需要动效根节点。

默认 `device_scale_factor=2`，输出清晰。紧凑素材可用 `1`，打印 / 高清头图可用 `3`。也接受 `1.25` 这类小数倍率（1–4 范围内），用于精确像素尺寸。

脚本对溢出的放开处理对宽预设很重要。`min-width` 等于 viewBox 宽度（见 [`output-spec.md`](output-spec.md)），所以 `doc-wide` 或 `slide-16x9` 的 SVG 在 1200px 的 frame 里是 1280px，它的 `.diagram-container` 滚动层在屏幕上会裁掉最后 80px。截图覆盖 SVG 的盒子，但不包括被祖先裁掉的部分，所以不放开的话 PNG 尺寸是对的、右边却是空白。这是模板 `@media print` 规则在屏幕侧的对应处理。

### 输出命名

`example-architecture.html` → `example-architecture.png`，写到源文件旁。用户给出路径时照办。栅格化脚本把源文件的绝对路径编码成 file URI，所以文件名里的 `#` 与 `%` 仍是文件名的一部分。

## PDF 导出流程

用 Playwright Chromium 把原始 HTML 渲染成单页矢量 `.pdf`，文字可选中，任意缩放下线条都清晰。沿用上面的 Playwright 检测规则——绝不自动安装 Playwright。

```
python3 <技能目录>/scripts/export.py <源.html> --format pdf [--page-size a4|a3|letter] [-o 输出.pdf]
python3 <技能目录>/scripts/export_pdf.py <源.html> [<输出.pdf>] [--page-size a4|a3|letter] [--full-page]
```

- **默认（精确 viewBox 边界，只导图）：** 请求 `?motion=static`，等待 `document.fonts.ready`（与 `export_png.py` 相同的 15 秒 `networkidle` 超时与 `window.stop()` 回退警告），确认 `[data-motion-root]` 为 `data-frame="static"`，用 `print_background=True` 保留屏幕媒体的颜色，让深色皮肤保住色板，按每个 viewBox 单位 1 CSS px 隔离第一个顶层 `<svg>`，写出零边距单页矢量 PDF。
- **`--page-size a4|a3|letter`：** 切换到打印媒体，把图干净地放进横向 A4、A3 或 US Letter 纸，四边 10mm 边距。
- **`--full-page`（只有 `export_pdf.py` 提供）：** 保留 `-full` 变体的页眉、讲解卡片和页脚，去掉动效控件与装饰覆盖层。与 `--page-size` 同用时整个版面缩小到同一张纸上，仍然一页打完。直接调用前先跑 `embed_fonts.py`，否则 PDF 里的汉字取本机字体。
- **拒绝（退出码 2）：** 文件不存在、画廊 `assets/index.html`、没有 `<svg>` 的文件，以及根 `<svg>` 缺非零有限 `viewBox` 的情况。
- **默认值与互斥：** `/diagram-design-cn:export-diagram` 不带格式参数时只输出 `.svg` + `.png`。加 `--pdf` 另外输出 `.pdf`，或用 `--pdf-only` 只输出 `.pdf`（`--svg-only`、`--png-only`、`--pdf-only` 三者互斥）。

## 导出尺寸

PNG 的像素尺寸 = SVG 的 `viewBox` × `device_scale_factor`。栅格化脚本按有限、非零的 viewBox 尺寸建立截图视口，页面 CSS 无法放大或缩小承诺的输出。所以尺寸在画图时就已决定——预设见 [`output-spec.md` §2](output-spec.md)。导出只选倍率。

| 投放地 | 倍率 | 1280×720 `viewBox` 的结果 |
|---|---|---|
| 文档、README、wiki | 2 | 2560×1440 |
| 幻灯片（投屏） | 2 | 2560×1440 |
| 打印 / PDF 讲义 | 3 | 3840×2160 |
| 内联缩略图、邮件 | 1 | 1280×720 |

### 精确命中像素尺寸

用户需要特定尺寸（正好 1200×630 的 OG 卡、1920×1080 的幻灯图）时，算倍率而不是猜——Playwright 接受小数：

```
scale = 目标宽度 / viewBox 宽度
```

1000 宽的 `viewBox` 对 1250px 目标是 `scale=1.25`。两条规则：

- **绝不为了小目标把倍率降到 1 以下**——字会发虚。改用更小的预设重画。
- **绝不超过 4**——再往上是在放大一个为小画布设计的版面；改用 `slide-16x9` 或打印预设重画。

目标宽高比与 `viewBox` 宽高比不一致时，直说，并提出按匹配的预设重画。给成品图加白边或裁切去适配画框不是导出操作——会破坏 40px 安全边距。交付前实际读取 PNG 宽高核对。

## MCP 服务

同一套检查与导出也以 MCP 服务的形式提供，供 Claude Desktop、Claude Code、Cursor 等 MCP 应用调用。服务只用 Python 标准库，经 stdin / stdout 通信（换行分隔的 JSON-RPC 2.0）：

```
python3 <技能目录>/scripts/mcp_server.py
```

在 MCP 应用的配置里把上面这条命令登记为一个 stdio 服务即可（服务名 `diagram-design-cn`）。它不替 Agent 写图，只对 Agent 已写好的 `.html` / `.htm` 文件提供三个动作：

| 动作 | 参数 | 作用 | 依赖 |
|---|---|---|---|
| `check` | `path` | 跑上游 `self_check.py`（离线模式）与 `verify_geometry.py`，**并已包含中文规则**（`zh_check.py`，警告以「提示：」开头）；每条问题写明涉及的元素、测得的间距或重叠，以及怎么改 | 只需 Python |
| `render` | `path`，`scale`（1–4，默认 1） | 栅格化成 PNG 预览并返回图片，只写临时目录；汉字未内嵌时在临时副本里自动内嵌 | Playwright + Chromium |
| `export` | `path`，`format`（`svg` / `png` / `pdf`） | 在 HTML 旁写 `<名>.svg`、`<名>.png`（2 倍）或 `<名>.pdf`，同名文件会被替换；同样自动内嵌字体 | SVG 只需 Python；PNG / PDF 需 Playwright |

工作循环：写完或改完图后调 `check`，按每条提示修改，再调 `check`，直到报告 0 个问题；调 `render` 亲眼看结果；只在用户要求时调 `export`。注意 MCP 的 `export` 不跑质量门，导出前先确认 `check` 已清零。

## 边界情况

- **源文件是 `assets/index.html`**（画廊，一个文件里多个 SVG）：拒绝导出，问用户具体指哪张图。不要猜。
- **找不到 `<svg>` 块**：源文件不是图表文件。告诉用户；什么都不写。
- **用户在乎外围 HTML**：想要卡片 / 页眉也进图片。告诉他们本技能只导图本身；PDF 可用 `export_pdf.py --full-page`，PNG 推荐用浏览器整页截图。
- **运行时缺字体**：渲染器会替换字体，截图会走样。中文版不靠 `<head>` 里的字体链接——检查源 HTML 是否已有内嵌块，或用 `export.py`（自动在临时副本里内嵌）；内嵌需要 `fonttools` + `brotli`，缺了会在 stderr 提示。源文件 `<head>` 里若有 `fonts.googleapis.com` 外链，说明它不是中文版模板产出的——修源文件（`check.py` 会报错），不要在导出时绕过。
- **质量门不过**：`export.py` 停下并列出错误。修源图后重导；只有在用户明确接受时才用 `--no-check` 出预览。

## 本命令从不做的事

- 修改源 HTML（字体内嵌只发生在临时副本里）。
- 添加导出按钮或 `<script>` 标签。静态图保持无脚本；已带动效的源文件可以保留 [`animation.md`](animation.md) 里的作用域控制器，但导出从不注入另一个控制器。
- 随 HTML 生成自动输出 `.svg`、`.png` 或 `.pdf`。每次都手动触发。
- 用 `foreignObject` 把 HTML 包装（卡片、页眉）塞进 SVG。跨渲染器太脆弱。
- 注入远程字体 `@import` 或任何外链。

导出器保留 `@font-face`，并在 `@supports`、`@media`、`@layer`、`@container` 等块级 at-rule 内给普通规则加作用域，不压平它们的条件。只含关键帧或字体声明的分组也保留，包括嵌套分组，使分组外的引用仍能找到定义。不受支持的纯声明块被丢弃并给出警告，而不是中止导出。系统字体模式继续省略自定义字体声明。圆括号 CSS 函数里的分号（包括不带引号的 data URL）仍属于值文本，不结束语句。

CSS 分组规则只扫描一次并原样保留，不递归重扫嵌套主体。嵌套超过 1,024 层 CSS 块的导出在写出前失败并给出明确诊断（命令行退出码 2）。

含普通着色规则的 `@scope` 分组在写出前以明确的退出码 2 诊断拒绝；只含定义的 scope 保留其关键帧与字体声明。`@layer` 顺序声明与其层块按源顺序保留（包括在分组规则内），级联优先级不变。导出器给注释里的可选 defs 也加命名空间，以便日后取消注释。只有可引用的 defs 元素类型的 ID 会被改名；活的标题和其他元素保留 ID 与无障碍引用。

动画属性名在 CSS 转义解码后比较，同时保留原写法。页面样式与内联属性仍绑定到加了命名空间的关键帧，包括 `anim\61 tion` 与带厂商前缀的属性。嵌套动画声明与 SVG 本地动画样式表仍不受支持，会明确失败，包括转义的属性名。
