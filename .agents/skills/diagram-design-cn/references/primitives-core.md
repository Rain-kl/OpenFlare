# 核心 SVG 基元

由 SKILL.md §6 路由到这里。SKILL.md 只保留六条连线规则（各一行）、箭头角色和一行节点盒摘要；本文给出标记代码与每条规则的完整版。复制来的模板已经带了背景 rect、注释掉的点阵纸纹理和全部三个箭头 marker，所以只在需要精确标记或某条规则的边界情况时加载本文。

类型专用基元（生命线、激活条、区域）放在 SKILL.md §3 链接的对应类型文档里。

本文与所有类型文档的代码片段都按角色称呼颜色和字体，不写具体值：颜色写 `{ink}`、`{muted}`、`{paper}`、`{accent}`、`{link}`、`{soft}`，带透明度写 `{ink @ 0.10}`；字体写 `{title}`、`{node-name}`、`{sublabel}`、`{eyebrow}`、`{arrow-label}`、`{callout}`。输出前按 [`style-guide.md`](style-guide.md) 中当前皮肤逐个解析：`{ink @ 0.10}` 变成 `ink` 颜色的 `rgba(r,g,b,0.10)`，`{sublabel}` 变成该角色的完整字面字体栈。含汉字的文字取 style-guide 排版角色表里的 `*-text` 行（sans 栈），纯拉丁技术串取 `*-tech` 行（mono 栈）。大写名（`X`、`FILL`、`STROKE`）是你要计算的几何量和逐节点值。

## 背景

**默认：干净纸面，无点阵。** 一个填 `paper` 的 `<rect>`。不要给图再套一层二级容器底色——图直接放在页面上。

```svg
<rect width="100%" height="100%" fill="{paper}"/>
```

**可选：点阵纸变体。** 长篇编辑类图表适合有质感的底（随笔、独立页面上的头图）时，加 `dots` 图案和第二个 rect 来启用：

```svg
<defs>
  <pattern id="dots" width="22" height="22" patternUnits="userSpaceOnUse">
    <circle cx="1" cy="1" r="0.9" fill="{ink @ 0.10}"/>
  </pattern>
</defs>
<rect width="100%" height="100%" fill="{paper}"/>
<rect width="100%" height="100%" fill="url(#dots)" opacity="0.6"/>
```

图放在产品页、幻灯片或卡片里时不要用点阵——纹理会和周围的界面叠加，读起来像噪点。

## 箭头 marker（三个都定义，永远如此）

```svg
<marker id="arrow" markerWidth="8" markerHeight="6" refX="7" refY="3" orient="auto">
  <polygon points="0 0, 8 3, 0 6" fill="{muted}"/>
</marker>
<marker id="arrow-accent" markerWidth="8" markerHeight="6" refX="7" refY="3" orient="auto">
  <polygon points="0 0, 8 3, 0 6" fill="{accent}"/>
</marker>
<marker id="arrow-link" markerWidth="8" markerHeight="6" refX="7" refY="3" orient="auto">
  <polygon points="0 0, 8 3, 0 6" fill="{link}"/>
</marker>
```

| 箭头 | 描边 | 何时用 |
|---|---|---|
| 默认 | `muted` | 内部、一般连线 |
| 焦点 | `accent` | 主路径 / 高亮 / 标题级 |
| 链接色 | `link` | HTTP/API 调用、外部系统 |
| 虚线 | `stroke-dasharray="5,4"` + 任意色 | 可选、被动、返回、异步 |

**先画箭头再画盒子**，让层序把线压在节点后面。

几何源检查会排除只用于定义的容器（`defs`、`symbol`、`marker`、`pattern`、`clipPath`、`mask`）里的形状，因为它们不在本地坐标上绘制。它不解析 `<use>` 实例；被引用的图形用渲染检查和目视复查。惰性的 HTML 注释、引号内属性值里的 `>` 不改变定义归属。检查同时读取单引号与双引号 SVG 属性。

## 强制连线规则

这六条规则**没有商量余地**。产出任何图之前跑一遍交付前清单（SKILL.md §9）核对。

1. **必须用圆角直角（正交）连线。** 不共享 x 或 y 轴的节点之间，绝不用斜的 `<line>` 或斜直路径。每个拐弯都是 `r=8` 的四分之一圆弧（布局紧时最小 `r=6`）。肘线路径公式见 `references/type-architecture.md`。普通直 `<line>` 只留给端点共享同一 x 或 y 坐标的连接。斜线连线直接判不合格。连线还要垂直于它接触的边离开、进入每个盒子，端口落在该边的直段上、离圆角至少 8px（中文版几何规范要求 ≥ 12px）。从上 / 下边出发的水平段，或从侧边出发的竖直段，会沿着节点填充后面的边框走，看起来像从角上冒出的箭头。在技能目录里，`python3 scripts/check.py <文件>` 会经上游 `verify_geometry.py` 报告斜线连线、沿边走线和贴角端口。

2. **标签与连线之间留 6–10px 间隙，始终如此。** 标签绝不能*压在*自己的箭头上——连线必须保持可见。标签居中放在线的上方（竖直段放在侧面），标签遮罩 rect 底边与连线描边之间**至少 6px**。不透明遮罩防止箭头透出来，而遮罩边与线之间*可见*的间隙，保证读者还能顺着连线看。标签大到 6px 显得局促时，推到 8–10px。遮罩 rect 绝不能碰到或盖住描边。

3. **连线不得重叠。** 两条连线绝不共用同一条描边路径、不在任何一段上平行叠压或互相覆盖。两条正交箭头必须在一点相交时，用**跨线桥 / 跳线**基元（见 `references/type-architecture.md` 的 Crossing arrows 一节）。两条箭头天然想重叠时，把走线错开 ≥ 12px，让每条线都能单独追踪。发现自己在叠连线，就重新设计布局——这说明两个节点太近，或者图超了预算（拆成总览 + 细节）。

4. **同一条边 → 端口散开。** 两条及以上连线进出盒子的*同一条边*时，每条都要有自己独立的端口——**两条连线不得共用盒子上的同一个点**。端口沿边均匀分布，相邻端口间距 **≥ 12px**（很小的盒子最少 8px）。走线规则：
   - 长度 L 的边上有 N 条连线，第 `k`（1..N）个端口位于距该边起始角 `L * k / (N + 1)` 处。
   - 连线扇出到不同方向的目标时，每条都从自己的端口正交走线——不要在盒子附近合并描边。
   - 两条平行连线同向走时，全程保持 ≥ 12px 间距，不只是在端口处。每条箭头都必须能从头到尾单独追踪。

   任何连线都不得遮住另一条。一眼分不清两条箭头，布局就失败了。

5. **连线不得从非起点、非终点的盒子背后穿过——除非在直接的正交路径上几何上无法避开。** 默认绕开中间的盒子。唯一合理的例外：一个横切节点（如底部服务、水平层条）恰好位于起点与终点之间唯一的直路径上。此时：
   - 描边必须是**虚线**（如 `stroke-dasharray="4,3"`），表示「穿过，不是交互」——告诉读者中间那个盒子不是端点。
   - 标签放在连线**可见的一端**（通常靠近起点），不落到中间盒子后面。
   - 箭头 marker 不得落在中间盒子的边上——marker 只在真正的终点出现。

   拿不准就绕线。这个例外只为几何上确实无法绕开的窄场景而设，不是省掉布局功夫的捷径。

6. **标签遮罩不得与在它之后绘制的节点重叠。** 比较两者的边界时，先计入受支持的组与元素 `translate()` 偏移，在同一张画布坐标里比，而不是在各自的面板局部坐标里比。规则 2 让标签离开自己的连线；这一条让它离开盒子。节点画在标签之后，遮罩一旦部分落进节点，就会被节点填充盖住，文字只剩一截压在节点边框上。把标签放在连线穿过空白画布的那一段——对于从节点右边离开的连线，遮罩要在越过节点的 `x + width` 之后才开始。完全*位于*节点内部的遮罩是徽章芯片，没问题；与分区容器重叠的遮罩也没问题，因为分区先画。在技能目录里用 `python3 scripts/check.py <文件>` 检查（几何部分由 `verify_geometry.py` 完成）。

## 节点盒——现代写法（排版为主，角标按需）

默认以**中文标题 + 简洁副标**构成清晰层级，不再强求每个盒子左上角都贴微型方框标签；仅当同图存在多种易混淆的异构角色时，才按需增加极简类型角标或语义图标。

```svg
<!-- 1. 不透明纸色遮罩——防止箭头从半透明填充里透出来 -->
<rect x="X" y="Y" width="W" height="H" rx="8" fill="{paper}"/>
<!-- 2. 样式盒（焦点节点可加 1.5px accent 描边或左侧 3px accent 强调条） -->
<rect x="X" y="Y" width="W" height="H" rx="8" fill="FILL" stroke="STROKE" stroke-width="1"/>
<!-- 3. 节点名（node-name 角色，sans 600） -->
<text x="CX" y="CY-4" fill="{ink}" font-size="14" font-weight="600"
      font-family="'Noto Sans SC', 'PingFang SC', 'Microsoft YaHei', sans-serif"
      text-anchor="middle">订单服务</text>
<!-- 4. 中文副标签（sublabel-text，sans 12px）或纯拉丁技术串（sublabel-tech，mono 9px） -->
<text x="CX" y="CY+16" fill="{muted}" font-size="12"
      font-family="'Noto Sans SC', 'PingFang SC', 'Microsoft YaHei', sans-serif"
      text-anchor="middle">校验库存 · 创建主单</text>
```

需要显式标注异构角色时，可在顶部或左侧增加克制角标（纯拉丁短码用 mono 7–8px，中文用 sans 10–12px / 500、自然字距），并预留充足内边距，不挤占节点名空间。

## 箭头标签——永远带遮罩，永远留间隙

每个箭头标签背后都要有不透明 rect，否则线会透过文字。**而且标签要与连线之间留出可见间隙——绝不压在线上。**

```svg
<!-- 拉丁标签：遮罩在箭头上方 14px（8px 字高 + 6px 间隙）。描边在 ARROW_Y。 -->
<rect x="MID_X-18" y="ARROW_Y-20" width="36" height="12" rx="2" fill="{paper}"/>
<text x="MID_X" y="ARROW_Y-11" fill="{soft}" font-size="8"
      font-family="'Geist Mono', 'Noto Sans SC', ui-monospace, 'SF Mono', Menlo, monospace"
      text-anchor="middle" letter-spacing="0.06em">WRITE</text>

<!-- 中文标签：12px sans 500，自然字距，遮罩高 16，宽按预算取整到 4；底边距描边 6px。 -->
<rect x="MID_X-24" y="ARROW_Y-22" width="48" height="16" rx="2" fill="{paper}"/>
<text x="MID_X" y="ARROW_Y-10" fill="{muted}" font-size="12" font-weight="500"
      font-family="'Noto Sans SC', 'PingFang SC', 'Microsoft YaHei', sans-serif"
      text-anchor="middle">写入</text>
```

规则：

- 拉丁标签 ≤ 14 个字符、全大写；中文标签 ≤ 6 个字、不大写。都居中于线段中点。
- 遮罩 rect 底边与箭头描边之间**必须留 6–10px 间隙**。连线必须保持可见——标签遮住自己的箭头直接判不合格。
- 绝不用 `writing-mode` 竖排。
- 竖直段把标签放在侧面（不压线），保持同样的 6–10px 水平间隙。
- 标签色：拉丁标签可用 `soft`（8px 装饰性大写）；承载信息的中文标签用 `muted`，浅色 `soft` 对纸面只有 3:1，见 style-guide 的对比度契约。

**字体替换与宽度。** 不要凭感觉估每字宽度——用 `style-guide.md` 的逐字预算，或直接量：`python3 scripts/cjk_metrics.py "写入" --size 12 --weight 500 --tracking 0.12`。一次实际产出把 mono 标签按约 0.47em/字定宽，结果被裁了两次；随包的 Geist Mono 与常见的替代等宽字体（Menlo、Courier New、Monaco）都约 0.60em。中文版不加载远程字体，`rsvg` / `inkscape` 预览与浏览器一样只用本机或内嵌字体，所以用 `python3 scripts/check.py <文件>` 检查：其中 `verify_geometry.py` 核对遮罩与之后绘制的节点（不查文字是否放得下），`self_check.py` 核对文字是否超出所在的可见盒子，但不查箭头标签遮罩——遮罩上的宽度预算由你自己把关。

## 图例——底部横条（按需添加）

节点与连线已自明时可省略图例；存在颜色、线型或符号歧义时，放在所有节点之后作为底部横条，**绝不浮在图区内**：

```svg
<line x1="0" y1="LEGEND_Y-18" x2="1000" y2="LEGEND_Y-18"
      stroke="{ink @ 0.10}" stroke-width="0.8"/>
<text x="0" y="LEGEND_Y" fill="{muted}" font-size="10"
      font-family="'Geist Mono', 'Noto Sans SC', ui-monospace, 'SF Mono', Menlo, monospace"
      letter-spacing="0.1em">图例</text>
<!-- 图例项——横排；标签 → 首个元素 72px -->
```

SVG `viewBox` 高度相应增加约 60px。中文版的图例条精确几何（基线、色块、线样偏移，距内容底 56）见 [style-guide.md](style-guide.md) 的「图例条」一节。

## 无障碍 SVG 契约

SKILL.md §12 用一行一条列出这六点；这里是完整版。

每张图默认都是无障碍图像：

1. `<svg>` 带 `role="img"`，`aria-labelledby` 指向该图的 `<title>` 与 `<desc>`。
2. `<title>` 是 `<svg>` 的第一个子元素，在 `<defs>` 之前。放在后面的标题可能被辅助技术忽略。
3. ID 按图和变体加前缀：`<slug>-title` / `<slug>-desc`，slug 与文件名一致（`loop`、`loop-dark`、`loop-full`）。禁止裸 `title` / `desc` ID——否则页面上两张内联图会共用一个 ID，第二张可能被读成第一张的名字。每个命名 ID 在整个文档里也必须唯一，包括非 SVG 元素；`scripts/check.py`（经 `self_check.py` 与 `zh_check.py`）会拒绝这类冲突。
4. `<title>` 是主题的短名——大致等于页面 `<h1>`，约 30 个汉字（60 个拉丁字符）以内。
5. `<desc>` 用一句话说明图表达了什么，让看不到图的读者也能明白。描述内容，不描述几何：「组织图：指挥中心把工作分派给各专家 Agent 与升级负责人」，而不是「顶部一个盒子，下面五个盒子」。逐个形状的旁白比没有有用描述更糟。
6. 纯装饰 SVG（如 `assets/icons.html` 里的样例图标）改用 `aria-hidden="true"`。
