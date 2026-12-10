# 金字塔 / 漏斗（Pyramid / Funnel）

**最适合**：需求层级、优先级排名、价值金字塔、转化漏斗、内容重要性堆叠。

## 两种朝向——选一种

- **金字塔**（尖朝上）：顶窄 = 最重要 / 最稀有 / 最有价值；底最宽 = 基础。
- **漏斗**（尖朝下）：窄端 = 转化结果（最小人群）；顶最宽 = 受众。

一张图里不许混用两种朝向。

## 布局惯例

- 4–6 层。每层是 SVG `<polygon>` 四点梯形；**塔尖是单一三角形**，不是梯形。
- 层高一致（56–72px）。**等坡**：每侧收窄量 = 层高（45° 等坡），塔尖两条斜边与下层同坡——这样才是一座金字塔，不是一堆散梯形。
- 宽度从底到顶（金字塔）或从上到下（漏斗）线性递减。**画真实漏斗数据时宽度必须诚实**（与数量 / 百分比成比例）；数量级悬殊的金字塔（90% vs 0.1%）用等距台阶 + 右缘数字标注，不把 0.1% 画成一条缝。
- 每层配：
  - **层名**：梯形内居中，`node-name` 角色，12–14px 600，全图统一一档。
  - **副标**：层名下方或旁边，`sublabel` 角色，9–10px（含汉字时不低于 10px）。
  - **侧注**（右缘或左缘，可选）：漏斗把流失率放这里（`−40%`）；金字塔可放占比 / 频次（mono 9px `soft`，塔尖侧注用 accent）。
- 填充二选一：① 按层递增的淡染梯；② 全部 `paper-2` 底 + 发丝分隔线（更干净）。全图统一。
- 描边：层间 1px 发丝线；外轮廓 1px `muted` 或 `ink`。
- **accent（焦点色）只给一层**：金字塔的塔尖、漏斗的转化层、或关键瓶颈层。
- 可选左缘轴箭头 + `eyebrow` 角色标签（`更稀有 ↑`、`逐层流失 ↓`）。竖排时 `rotate(-90)`，中文用 sans 10px · 0.2em，箭头用图形，不进文字。
- 塔底一句脚注总结基座与塔尖的关系（居中、`muted` 12px）——金字塔的灵魂句。

## 反模式

- 7 层以上（不可读——压缩或拆图）。
- 非层级数据硬画金字塔（改树形图或柱状图）。
- 宽度造假（流失不均却画成等距）。
- accent 落在底层（稀释「塔尖 = 稀有」的信号）。
- 层与层坡度不一致、塔尖画成梯形——形状散掉，读不出「金字塔」。

## 示例

- [`assets/example-pyramid.html`](../assets/example-pyramid.html) — 标准版：用户参与金字塔（90-9-0.9-0.1 分层，焦点 = 塔尖核心创作者）；漏斗是同类型的倒置变体，按数据方向选朝向
- [`assets/example-pyramid-dark.html`](../assets/example-pyramid-dark.html) — 深色版
- [`assets/example-pyramid-full.html`](../assets/example-pyramid-full.html) — 讲解版

## 验收与质量门

交付前对该类型的示例 HTML 跑统一质量门（几何、字体、对比度、动效契约等）：

```bash
python3 skills/diagram-design-cn/scripts/check.py assets/example-pyramid.html
```

含汉字的成品在分发前内嵌随包字体，避免远程字体：

```bash
python3 skills/diagram-design-cn/scripts/embed_fonts.py 图.html
```

需要栅格化核对排版时导出 PNG（默认静态最终态）：

```bash
python3 skills/diagram-design-cn/scripts/export.py 图.html --format png --no-check -o /tmp/preview.png
```

定框宽前用 CJK 度量工具量中文标签（含汉字 ≥10px；节点名建议 12–14px / 600）：

```bash
python3 skills/diagram-design-cn/scripts/cjk_metrics.py "标签文字" --size 12 --weight 600 --box 160
```

色值只取 `styles/default.json` 的语义角色（`paper`、`ink`、`muted`、`accent` 等）及其 α 梯子，不手抄上游默认皮肤的十六进制。连线遵守正交与端口规则；标签放在与背景同色的 paper 遮罩上并与连线保持 6–10px 净空，避免压线或被箭头穿过。

## 与层级栈的区分

金字塔强调**自上而下收窄的层级数量或重要性**；层级栈是**平行抽象带**（展示 / 应用 / 数据）而非三角。叙事是「越往上越少 / 越核心」时用金字塔。

## 复杂度预算

层数 3–5；单层标签一行，过长则换图或缩写副标。
