# Git 分支图（Git Graph）

**最适合**：分支模型、发版与热修复流程、向旧版本回移（backport），以及讲清 rebase 与 merge 的区别。要表达的是「**哪个分支上发生了什么**」时用它：时间从左往右读，合并只以「有两个父提交的提交点」存在。

事件落在日历上、没有分支拓扑时用**时间线（Timeline）**；要表达归属和交接时用**泳道图（Swimlane）**；工期与重叠才是重点时用**甘特图（Gantt）**；讲的是包的扇入而不是提交有向无环图（DAG）时用**依赖图（Dependency graph）**。Git 分支图每个分支一条水平泳道、所有泳道共用一套表示时间的列网格，并且有上述类型画不出来的合并语义。

---

## 1. 输入

```yaml
lanes:                         # 2..5 条，main/主干排第一（最上）
  - id: main
  - id: release/1.2
  - id: feat/billing
commits:                       # 4..16 个，从左到右
  - id: c0
    lane: main
    column: 0
  - id: c1
    lane: feat/billing
    column: 1
  - id: c2
    lane: feat/billing
    column: 2
  - id: m1
    lane: main
    column: 3
    merge: [c0, c2]            # 恰好两个更早的父提交，且位于不同泳道
  - id: c3
    lane: main
    column: 4                  # 发布切点的更晚父提交；不是 m1
  - id: r0
    lane: release/1.2
    column: 5
  - id: h1
    lane: release/1.2
    column: 6
    focal: true                # 热修复
  - id: r1
    lane: release/1.2
    column: 7
    focal: true                # 打标签的发布
    tag: v1.2.0
  - id: m2
    lane: main
    column: 8
    merge: [c3, r1]            # 打了标签的提交，不与 r1 共用一列
dark: false
```

规则：

- `lanes` 含 2–5 条。main/主干排第一、画在最上。只有一条泳道就是时间线；超过五条就拆成两张图。
- `commits` 含 4–16 个，落在共享列网格上。少于四个画不出「拉分支 + 合并」；多于十六个需要「总览 + 局部放大」两张图。
- 合并提交恰好声明两个父提交。两个父提交都在更早的列上、并且在不同泳道。用一条普通连线表示合并而没有合并提交点，是另一种（错误的）语法。
- 至多两个提交 `focal: true`。典型的焦点是热修复提交和打标签的发布提交。
- `tag` 可选，指向一个已存在的提交。标签是该提交上方的描边小标签，不是第五条泳道。

---

## 2. 布局语法

标准 `doc-wide` 画布为 `1280×720`。所有结构坐标都落在 4px 网格上。

```text
outer_x          = 80
lane_label_x     = 88
lane_ys (2–3)    = 240, 380, 520        # 间距 140px
lane_ys (4–5)    = 216, 312, 408, 504, 600   # 间距 96px，下限
col_origin       = 280
col_pitch        = 120                  # 上限；图宽时按下文收窄
col_x(i)         = col_origin + i * col_pitch
commit_r         = 8
merge_ring_r     = 12
tag_h            = 22
tag_gap          = 28                   # 从提交圆心向上到标签基线
```

按泳道数选泳道间距，让每条轨道都留在 720px 画布内。把 140px 间距沿用到三条以上，第五条轨道会落到 y=800，出了画布。四到五条泳道时，把 `time →`（中文版写「时间 →」）提示上移到 y=160，把图例条下移，让它的分隔线落在 y≥648、在最后一条轨道的注记之下；放不下就去掉图例。

按最大列号选列间距，让最后一个提交留在画布内：`col_x(max_col)` 至多 1240。取 `col_pitch = min(120, (1240 - col_origin) / max_col)`，向下取整到 4px 网格。八列保持 120px 间距；十五列（十六个提交最多能用到的列数）降到 64px。如果在这个间距下标签或合并环相撞，就拆成「总览 + 局部放大」。

时间在列网格上从左往右读。每个提交都落在所属泳道的 `y` 和 `col_x(column)` 上。不要为了「腾空间」挪动圆点；网格本身就是论断。

### 泳道

- 每条泳道画一条 muted 色的水平轨道，从该泳道的第一个提交画到最后一个。
- 分支名放在泳道起点（`lane_label_x`），与轨道垂直居中，用 `{eyebrow}` 角色 / 等宽字体（中文版字体栈 `'Geist Mono', 'Noto Sans SC', ui-monospace, 'SF Mono', Menlo, monospace`）。
- 所有轨道共用一种 muted 描边。不要给每条泳道上不同的色相。

### 提交

- 提交是一个位于 `(col_x(i), lane_y)` 的实心小圆点。
- 合并提交是同样的圆点外加一圈细描边环，它是唯一有两条入边的顶点。
- 大多数提交不加标签。给合并、热修复或标签命名——不要把每个哈希都写上。

### 连线

- 同一泳道上的历史是沿轨道的一段水平线（`M x1,y H x2`）。
- **拉分支（branch-off）** 在父提交所在的列离开父提交：先垂直，再在子泳道上水平（`M px,py V cy H cx`）。如果先沿父轨道跑一段再下落，读起来就像是从一个没有提交的列拉出的分支。整条路径就是这一个肘形——多余的拐角、之后的斜线或第二个 `M` 都不算一条连接。
- **合并（merge）** 在源泳道上水平走，到合并列转向合并点：先水平，再垂直（`M sx,sy H mx V my`）。如果在源列就升上去、再沿目标轨道走，就与那条轨道本身无法区分。
- 任何连线段都不得与它所画的源泳道或子泳道以外的泳道轨道共线。两条连线可以在一个提交处相遇；它们不得共用一段垂直或水平线。从比功能合并更晚的 main 提交切出发布分支，这样两条竖线不会占用同一段墨迹。
- 两个提交不得共用同一泳道和同一列。如果合并必须穿过另一个提交，这两个提交就不能共用一列——把合并往后挪一列。
- 允许空列。第 `i` 列仍然位于 `col_origin + i × col_pitch`；未使用的列号不会拉大圆点之间的间隔。
- 拐角烘焙成一条连续的 `M/H/V/L` 路径；带箭头的斜线不是（SKILL.md §6）。
- 连线永远不从右往左走。父提交的列严格早于子提交。
- 连线画在圆点之下。不加箭头：网格已经说明了「更晚」。

### 标签

- 在被标记提交的上方放一个描边小标签，与它的列居中对齐。
- 可见文字与 `data-tag` 一致，绑定的 `data-commit` 存在。

---

## 3. 焦点与配色规则

accent（焦点色）至多落在一到两个提交上，通常是发布或热修复。轨道、普通提交和连线保持 ink / muted。

不要给泳道分配彩虹色。分支身份靠轨道起点的分支名，不靠色相。

---

## 4. 图例

焦点圆点需要说明时用底部图例条。标准示例展示：

- ink 实心点——`提交`（上游写 `Commit`）
- accent 实心点——`热修复 / 修复版发布`（上游写 `Hotfix / release`）
- 描边小框——`版本标签`（上游写 `Tag`）

如果标题已经点出了打标签的发布、焦点圆点也一目了然，就去掉图例。

---

## 5. 可复现检查清单

1. 泳道 2–5 条，main 在最上，轨道间距至少 96px，每条轨道都在画布内（2–3 条用 140px 间距，4–5 条从 y=216 起用 96px）。
2. 提交 4–16 个。每个圆点都落在所属泳道的 `y` 和共享列网格上。两个提交不共用同一泳道和同一列。未使用的列号保持同一间距。
3. 每个合并提交恰好有两条入边，来自不同泳道上更早的列。
4. 分支是完整的「父列竖线 → 子泳道横线」肘形。合并是完整的「源泳道横线 → 合并列竖线」肘形。没有第二个 `M`，没有之后的斜线，没有多余拐角。没有线段沿着它不在画的泳道走。两条连线不共用一段。没有连线从右往左走。肘形是正交的，绝不是带标记的斜线。
5. 标签挂在已存在的提交上。至多两个提交使用 accent，包括由 `style` 设置或从祖先元素继承的填充。
6. 大多数提交不加标签。泳道不是彩虹色。
7. SVG 遵守无障碍 SVG 契约，横向滚动由外层容器负责。

---

## 6. `verify-git-graph.py` 的要求

检查器读取属性，所以每个标记都要把自己绑定到一条泳道、一列，以及（对连线和标签而言）它所指的提交。

- **绑定。** 每个提交是一个 `<circle data-commit>`，带 `data-lane` 与 `data-column`。合并提交还带 `data-kind="merge"`。每条连线是一个 `<path data-from data-to>`，其 `d` 是绝对坐标的 `M/H/V/L` 肘形。每个标签是一个 `<text data-tag data-commit>`。每条泳道有一条 `<line data-lane data-y>` 轨道和一个 `<text data-lane>` 标签。
- **几何。** 每个提交的 `cy` 等于所属泳道的 `data-y`；每个提交的 `cx` 落在同一套间距的列上（`col_origin + i × pitch`，未使用的列号不拉大间隔）。两个提交不得共用同一泳道和同一列。合并提交恰好有两条入边；它们的源提交位于不同泳道上更早的列。连线端点落在所指的提交上；路径中的 `x` 不递减。每条连线是一条连续的正交 `M/H/V/L` 肘形——出现第二个 moveto 或不支持的命令就不算连接。分支连线的整条路线是「父列上垂直，然后在子泳道上水平」；合并连线的整条路线是「源泳道上水平，然后在合并列上垂直」。水平段可以落在它所画的泳道上，不能落在别的轨道上。两条连线可以在提交处相遇，不能共用一段。连线除了所指的两个提交外不碰任何提交圆点。标签位于所指提交的上方。泳道互不重叠，每条轨道都在根 `viewBox` 高度之内，并留出一个提交半径的余量。至多两个提交的填充是 accent，从 `fill` 属性、内联 `style` 或最近的祖先读取。
- **不得用变换定位。** 坐标是原始属性。`transform`、移动标记的内联 `style`、或带 `transform` / 几何属性的 `<style>` 规则都会被判为问题。被隐藏的绑定标记（display、visibility、零不透明度）仍然计入，因此会失败而不是悄悄通过——包括隐藏绑定标记或其父元素的 `<style>` 规则。没有可见描边的连线（`stroke="none"`、透明色或 `stroke-width="0"`，内联或继承）同样算隐藏并失败；没有可见着色的提交圆点（`fill="none"` 或透明且无可见描边）也一样。
- **词汇约定。** `<circle>` 上的 `data-commit` 属于本契约。`data-value`（蜂群图）、`data-q1`（箱线图）、`data-span`（弧线图）、`data-size`（气泡图）、`data-series`（斜率图）和 `data-ranks`（排名变化图）在这里一律不绑定。

`verify-git-graph.py` 是上游仓库的维护者工具，不随本技能分发；安装版用 `python3 <技能目录>/scripts/check.py 图.html` 跑通用质量门（单文件、无障碍、几何、中文排版），本节的绑定与几何契约按条人工核对。该检查器从页面的 `--color-accent` 读取焦点色，因此在上游仓库里也能直接检查中文版示例。

一个能通过检查的最小四提交图：

```html
<svg viewBox="0 0 1280 720" xmlns="http://www.w3.org/2000/svg" role="img" aria-labelledby="git-graph-min-title git-graph-min-desc">
  <title id="git-graph-min-title">功能分支合入 main</title>
  <desc id="git-graph-min-desc">main 在最上方；功能分支在焦点色提交处合回。</desc>
  <rect width="100%" height="100%" fill="#ffffff"/>
  <line data-lane="main" data-y="240" x1="280" y1="240" x2="640" y2="240" stroke="#525866"/>
  <line data-lane="feat" data-y="380" x1="400" y1="380" x2="520" y2="380" stroke="#525866"/>
  <path data-from="c0" data-to="m1" d="M 280,240 H 640" fill="none" stroke="#525866"/>
  <path data-from="c0" data-to="c1" d="M 280,240 V 380 H 400" fill="none" stroke="#525866"/>
  <path data-from="c1" data-to="c2" d="M 400,380 H 520" fill="none" stroke="#525866"/>
  <path data-from="c2" data-to="m1" d="M 520,380 H 640 V 240" fill="none" stroke="#525866"/>
  <circle data-commit="c0" data-lane="main" data-column="0" cx="280" cy="240" r="8" fill="#14171f"/>
  <circle data-commit="c1" data-lane="feat" data-column="1" cx="400" cy="380" r="8" fill="#14171f"/>
  <circle data-commit="c2" data-lane="feat" data-column="2" cx="520" cy="380" r="8" fill="#14171f"/>
  <circle data-commit="m1" data-lane="main" data-column="3" data-kind="merge" cx="640" cy="240" r="8" fill="#4f46e5"/>
  <text data-lane="main" x="88" y="244" font-family="'Geist Mono', 'Noto Sans SC', ui-monospace, 'SF Mono', Menlo, monospace">main</text>
  <text data-lane="feat" x="88" y="384" font-family="'Geist Mono', 'Noto Sans SC', ui-monospace, 'SF Mono', Menlo, monospace">feat</text>
  <text data-tag="v1" data-commit="m1" x="640" y="212" font-family="'Geist Mono', 'Noto Sans SC', ui-monospace, 'SF Mono', Menlo, monospace">v1</text>
</svg>
```

色值依次是 `styles/default.json` 的 `paper`、`muted`、`ink`、`accent`（浅色档）；深色版换成对应的深色档令牌。

---

## 7. 反模式

- 给每个提交都加标签。网格已经给出了顺序；多余的哈希只是噪音。
- 彩虹色泳道。轨道起点的分支名承担身份。
- 连线交叉、连线从右往左走、连线沿着它不在画的泳道走，或功能合并与发布切点共用一段竖线。
- 把合并画成一条普通连线、没有合并提交点（两个父提交必须在一个圆点处汇合）。
- 用时间线或泳道图表达分支模型、发布切点、热修复回移或 rebase 与 merge 的对比。
- 超过两个 accent 提交，或整条泳道使用 accent。

## 示例

- `assets/example-git-graph.html` —— 精简浅色版。
- `assets/example-git-graph-dark.html` —— 拓扑相同的精简深色版。
- `assets/example-git-graph-full.html` —— 几何不变的讲解版。

---

## 中文补充

- **分支名与哈希不翻译。** `main`、`release/2.4`、`hotfix/2.4.1`、`feature/coupon`、`e41b7d2`、`v2.4.1` 是代码本体，原样用等宽栈；提交说明、泳道角色、图例与讲解用中文。`data-lane` 的值必须与可见分支名逐字一致。
- **泳道标签左对齐。** 上游示例在 x=88 右对齐（`text-anchor="end"`），`feature/coupon` 这类长分支名会伸出画布左缘。中文版从 `lane_label_x = 88` 左对齐，11px / 600 的等宽分支名到第一列（x=280）之间有约 190px：先量 `python3 <技能目录>/scripts/cjk_metrics.py "feature/coupon" --role mono --size 11 --weight 600`，超过 180px 就缩短分支名展示或拆图，不要压字号。分支名下方 16px 处可加一行 10px muted 的中文角色说明（主干 / 发布分支 / 热修复分支 / 功能分支），它不带 `data-lane`，只是注记。
- **提交说明的宽度预算。** 提交说明与提交点居中对齐，中文按 1em/字估算：11px 下 8 个字约 88px。相邻两个带说明的提交至少隔一列；列距收窄到 104px 以下时，说明控制在 6–7 个字以内，或只留哈希。说明尽量写成动宾短语（「修复支付超时」「切出发布分支」），不写整句、不加句号。
- **说明放在没有连线经过的一侧。** 合并点的竖线从下方进入，说明就放在提交上方（说明行基线距圆心 ≥ 24px，哈希再往上 16px）；拉分支的竖线从下方离开，说明就放在上方，反之放下方。上游示例把 `merge` 标签放在合并竖线正下方，文字压在线上，中文版不沿用。
- **一行放不下就拆两行**：中文说明一行、等宽哈希一行，各自独立的 `<text>`，不要用一个 `<text>` 混排后靠空格对齐。
- **四到五条泳道的纵向预算。** 96px 泳道间距下，泳道上方能放的说明只有两行（约 32px）。标签（22px 高）放在两条泳道之间时，检查它不与上一条泳道下方的说明相撞。
- **图例字号。** 上游图例 8.5px 的英文在中文里会糊，中文版图例项用 10px，眉题「图例」用 10px、自然字距、不大写。
