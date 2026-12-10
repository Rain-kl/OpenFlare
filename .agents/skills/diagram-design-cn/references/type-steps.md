# 步骤图（Steps）

**最适合**：一段简短、有序的阶段序列——顺序本身就是要表达的观点，每个阶段需要一个编号、一个紧凑的视觉提示、一个标题和一句简短说明。用于方法论、操作手册、入职路径、上线检查清单和「它是怎么运作的」讲解。

间距编码真实经过时间时，优先用**时间线（Timeline）**；路径有分支时用**流程图（Flowchart）**；归属与交接重要时用**泳道图（Swimlane）**；每个阶段都要展示参与者、工具或输入 / 输出载荷时用**流程（Process）**。步骤图只有一条轨道，没有分支、没有时间刻度、没有参与者泳道。

---

## 1. 输入

```yaml
steps:                         # 3..7, left to right
  - number: "01"
    title: "登录核验"
    description: ["登录个人所得税 App", "选择 2025 综合所得汇算"]
    icon: user                 # optional; from primitive-icons.md
  - number: "02"
    title: "核对收入"
    description: ["核对工资薪金与劳务报酬", "确认预扣预缴记录无误"]
    icon: file
  - number: "03"
    title: "填报扣除"
    description: ["补填专项附加扣除", "子女教育、房贷、赡养老人"]
    icon: log
    focal: true
  - number: "04"
    title: "确认税额"
    description: ["系统汇总全年应纳税额", "比对已预缴，得出补退"]
    icon: sync
  - number: "05"
    title: "提交申报"
    description: ["提交申报并缴税或退税", "留存申报回执以备查验"]
    icon: key
dark: false
```

规则：

- `steps` 含 3–7 项。少于三项是列表；多于七项需要分组或拆成第二张图。
- 恰好一个步骤为 `focal: true`。它是这张图存在的理由：要强调的决策、转变或风险。
- 步骤少于 100 个时，`number` 用两位数（`01`、`02`……），让轨道扫读均匀。
- `description` 是一到两行短句，标准字号下每行不超过 26 个拉丁字符；中文每行不超过 12 个汉字（见文末「中文补充」）。放不下就改写，不缩字号。
- `icon` 可选，必须来自 [`primitive-icons.md`](primitive-icons.md)。没有一套协调的图标时，所有步骤都不放图标；绝不混用线性图标、emoji 和品牌标志。

---

## 2. 布局语法

中文版推荐采用紧凑的现代信息图画幅（如默认 `1000×320` 卡片进度轨，参考 `example-steps.html`）：顶部连续进度轨 + 编号圆章（焦点步骤实心 `accent` 圆章），下方排布等宽圆角步骤卡片（焦点卡片用 `accent-tint` + `1.5px accent` 描边并略高突出），彻底消除大画布上下空洞。若用户指定 `slide-16x9` / `doc-wide`（`1280×720`）经典大画幅，可继续沿用下方上游参数化坐标：

```text
outer_x          = 80
rail_y           = 240
rail_h           = 48
n                = len(steps)
usable_w         = 1280 - 2 * outer_x
stage_w          = min(224, 4 * floor(usable_w / (4 * n)))
content_w        = n * stage_w
start_x          = (1280 - content_w) / 2
stage_x(i)       = start_x + i * stage_w
stage_cx(i)      = stage_x(i) + stage_w / 2
medallion_cy     = rail_y + rail_h / 2
medallion_r      = 36
number_y         = 164
number_rule_y    = 184..220
title_y          = 360
description_y    = 388, 408
legend_rule_y    = 600
legend_y         = 636
```

由此 3–5 步时每段 224px，6 步时 184px，7 步时 160px。`stage_w` 保持在 4px 网格上，合并后的轨道居中，说明文字列之间至少留 24px。六、七步的窄列放不下文案时，加宽画布或改写文案；不要降低字号阶梯。

### 轨道

- 从 `stage_x(0)` 到 `stage_x(n-1) + stage_w` 画一条连续的水平轨道。
- 每个阶段占一段 `stage_w × 48`。交替使用 `ink @ 0.05` 与 `ink @ 0.10` 填充，让分段可见，又不引入系列色板（上游用 `0.09`；中文版 α 梯子没有这一档，取 `0.10`）。
- 焦点段用 `accent-tint`，上下各加一条 1px `accent` 线。
- 轨道本身就表达顺序。相邻阶段之间不加箭头，它们与布局重复。

### 编号与引线

- 编号：`{eyebrow}` 角色，8px、字重 600、letter-spacing `0.14em`，以 `stage_cx(i)` 居中。
- 引线：从 `y=184` 到 `y=220` 的 1px 竖线，用实线规则色（中文版为 `ink @ 0.20`）；焦点引线用 `accent`。
- 编号默认用 `muted`，焦点步骤用 `accent`。

### 图标徽章

- 圆心 `(stage_cx(i), 264)`，半径 36。
- 先画一个不透明的 `paper` 圆，让轨道不透过来，再画 1px 轮廓。
- 默认轮廓与图标用 `ink`；焦点轮廓与图标用 `accent`，圆内可用 `accent-tint`。
- 在 `(stage_cx(i)-12, 252)` 放一个 24×24 图元。图标是装饰性的（`aria-hidden="true"`）；可访问名称来自 SVG 的 title 与 desc。

### 文案块

- 标题：`{node-name}` 角色，12px、字重 600，居中于 `y=360`。
- 说明：`{sublabel}` 角色，9px，居中，最多两行，位于 `y=388` 和 `y=408`。中文说明用 10px（含汉字的文字下限），字体用无衬线中文栈而非等宽栈。
- 标题用 `ink`，说明用 `muted`。焦点标题可用 `accent`，其说明仍为 `muted`。

---

## 3. 焦点与配色规则

只有一个步骤是焦点。把它的编号、引线、轨道段、徽章轮廓 / 图标和标题当成一个视觉整体。其余步骤全部保持中性。

不要给每个步骤分配不同色相。常见的五色信息图做法会把顺序变成查图例的任务，也违背全局「1–2 个 accent」的规则。如果阶段确实编码的是类别而非顺序，改用颜色承载数据的图表或其他类型。

---

## 4. 图例

只在焦点状态需要解释时才用底部图例条。标准示例展示：

- 中性轮廓徽章 —「阶段」
- accent 轮廓徽章 —「焦点阶段」
- 注释 —「等宽排布只表示先后，不表示实际耗时。」（中文不用斜体，用 `muted` 色区分）

如果标题或副标题已经点名焦点阶段、区别一目了然，就去掉图例。

---

## 5. 可复现检查清单

1. 步骤数为 3–7，且恰好一项是焦点。
2. 步骤起点、分段宽度、徽章圆心和文案锚点都由第 2 节推导。
3. 轨道连续，没有缝隙、箭头或斜向连线。
4. 每个徽章的轮廓下都有不透明的 paper 遮罩。
5. 每个步骤要么有一个来自 `primitive-icons.md` 的图标，要么全部不放图标。
6. 标题保持 12px，说明保持 9px（中文 10px）；长文案改写，不缩字号。
7. 焦点步骤是唯一带 accent 的阶段。
8. SVG 遵守可访问 SVG 契约，横向滚动由外层容器负责。

---

## 6. `verify-steps.py` 的要求

`verify-steps.py` 是上游仓库的维护者工具，不随本技能分发；安装版用 `scripts/check.py` 跑通用质量门，以下契约逐条人工核对。校验器读的是属性，所以每个图元都要把自己绑定到所属阶段，并且画出的正是它声明的内容。

- **绑定。** 每个阶段有一个轨道 `<rect data-role="rail">`、一个徽章 `<circle data-role="medallion">` 和一个编号 `<text data-role="number">`，三者带同一个唯一的 `data-step`。轨道还按自左向右的顺序带 `data-index` 1..n。恰好一个轨道及其徽章带 `data-focal="true"`。
- **几何。** 各轨道共享 `y`、`width` 与 `height`，首尾相接。徽章居中于各自分段，半径统一；编号在 `x` 上与分段居中，并印出两位数序号。所有图元都在 viewBox 内。
- **允许的属性。** 轨道只能带 `x y width height fill fill-opacity`，徽章只能带 `cx cy r fill stroke stroke-width`，编号只能带 `x y fill font-size font-weight font-family text-anchor`，外加各自的 `data-*` 绑定。不得有 `style`、`class`、`id`、`transform`、`dx`/`dy`、`opacity` 或其他任何属性。编号只包含文字。
- **分组。** 图元只放在唯一根 `<svg>` 下的普通 `<g>` 分组里，绝不放进 `defs`、嵌套的 `svg` 或其他元素。图元之上的分组只能带 `aria-hidden fill stroke stroke-width stroke-linecap stroke-linejoin font-family font-size font-weight letter-spacing text-anchor`。任何元素上的属性都不得重复出现。
- **颜色与字体。** SVG 里第一个 `<rect>` 是纸色（上游为浅色 `#f5f5f5` / 深色 `#2d3142`；中文版取 `styles/default.json` 的 `paper` / `dark-bg`，即 `#ffffff` / `#0c0e14`）。轨道用非纸色的品牌墨色填充，α 大于零。徽章轮廓和编号用 α ≥ 0.4 的品牌墨色。编号字号解析后 ≥ 8，字体族以 Geist、Geist Mono 或 Instrument Serif 开头（中文版用 `'Geist Mono'`），并带 `text-anchor="middle"`。描边宽度不超过 4。
- **页面与 CSS。** 用表现属性给图元上样式。能作用到 SVG 的样式表规则只能设置 `box-sizing`、`margin`、`padding` 和自定义属性；任何规则都不得移动或隐藏图表。页面规则全文见上游 CONTRIBUTING.md。

一个能通过检查的最小三阶段图，第二阶段为焦点：

```html
<svg viewBox="0 0 1280 720" xmlns="http://www.w3.org/2000/svg" role="img" aria-labelledby="steps-min-title steps-min-desc">
  <title id="steps-min-title">规划、构建、发布</title>
  <desc id="steps-min-desc">一条轨道上的三个等宽阶段；构建为焦点阶段。</desc>
  <rect width="100%" height="100%" fill="#ffffff"/>
  <g aria-hidden="true">
    <rect x="304" y="240" width="224" height="48" fill="rgba(20,23,31,0.05)" data-role="rail" data-step="plan" data-index="1"/>
    <rect x="528" y="240" width="224" height="48" fill="rgba(79,70,229,0.08)" data-role="rail" data-step="build" data-index="2" data-focal="true"/>
    <rect x="752" y="240" width="224" height="48" fill="rgba(20,23,31,0.05)" data-role="rail" data-step="ship" data-index="3"/>
  </g>
  <g font-family="'Geist Mono', ui-monospace, monospace" font-size="8" font-weight="600" letter-spacing="0.14em" text-anchor="middle">
    <text x="416" y="164" fill="#525866" data-role="number" data-step="plan">01</text>
    <text x="640" y="164" fill="#4f46e5" data-role="number" data-step="build">02</text>
    <text x="864" y="164" fill="#525866" data-role="number" data-step="ship">03</text>
  </g>
  <g aria-hidden="true" fill="#ffffff" stroke-width="1">
    <circle cx="416" cy="264" r="36" stroke="#14171f" data-role="medallion" data-step="plan"/>
    <circle cx="640" cy="264" r="36" stroke="none"/>
    <circle cx="640" cy="264" r="36" fill="rgba(79,70,229,0.08)" stroke="#4f46e5" data-role="medallion" data-step="build" data-focal="true"/>
    <circle cx="864" cy="264" r="36" stroke="#14171f" data-role="medallion" data-step="ship"/>
  </g>
</svg>
```

---

## 7. 反模式

- 没有类别含义的彩虹阶段色带。
- 用步骤图表达带日期的事件、分支决策、参与者交接或反馈回路。
- 每个阶段下面写一段话；两行短句是上限。
- 每个阶段用不同风格的图标、emoji 与线性图标混用，或图标只是重复标题、不增加辨识度。
- 每对相邻分段之间都加箭头。自左向右的轨道已经在说「下一步」。

---

## 中文补充

- **说明文字宽度预算**：中文说明用 10px 无衬线（Noto Sans SC），汉字约 10px / 字。最窄的 7 步布局每段 160px，减去 24px 列间距可用 136px，所以**每行不超过 12 个汉字**（数字、拉丁字母按实测宽度折算），3–7 步通用。标题 12px / 600 建议不超过 6 个汉字。落笔前先量：

  ```bash
  python3 <技能目录>/scripts/cjk_metrics.py "子女教育、房贷、赡养老人" --size 10 --box 160 --padding 12
  ```

- **中文断行**：说明固定两行，在语义边界断开——前一行写动作，后一行写对象或结果（「补填专项附加扣除」/「子女教育、房贷、赡养老人」）。不要把一个词拆到两行，不要让第二行只剩一两个字；顿号、逗号留在行内，不放行首。
- **数字与空格**：中文与数字、拉丁词之间加空格（「2025 综合所得汇算」「个人所得税 App」）；编号仍用两位数等宽数字。
- **图例**：「图例」作中文眉题，10px、自然字距、不大写；注释不用斜体（中文没有真斜体，浏览器会做伪斜），改用 `muted` 色。
- **背景**：中文版默认不铺点阵底纹；上游示例的 `url(#dots)` 层与其 `opacity` 一并省去。
