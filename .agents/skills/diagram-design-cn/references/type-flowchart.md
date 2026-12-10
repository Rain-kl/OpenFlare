# 流程图（Flowchart）

**最适合**：决策逻辑、算法、面向用户的分支流程（「要不要…？」）、新人引导路由、客服分流树、审批流。

要跟踪人员办事、单据交接、等待、核验和归档时，用[办事流程图](type-procedure-chart.md)。办事流程图里的菱形表示核验，流程图里的菱形表示判断。

## 布局约定
- 形状承载类型，不靠彩虹填色：
  - **胶囊**（`rx=20`）——开始 / 结束
  - **圆角矩形**（`rx=8`）——步骤 / 动作
  - **紧凑菱形或带问号标头判断卡**——判断（出口 ≤3）；用菱形时保持紧凑比例（约 2:1），避免巨型扁菱形拉空画面
  - **实心墨点**（`r=4`）——分支重新汇合处
- **现代决策轨道**：流向可选上→下或左→右，视分支形态而定，保证画布左右上下重心均衡（避免左侧挤满、右侧半张画布空洞）。快乐路径/主处置链保持笔直连贯并用 `accent` 提示，异常/兜底分支向一侧有序展开；**每条判断出线都必须带清晰中文标签**。
- 焦点色（accent）用在主处置路径上，*或者*用在最关键的那一个判断上——绝不给每个判断都上。
- 两条线必须相交时，在其中一条上加小弧跳线，让交叉读得清。

## 反模式
- 用填充色表示节点类型（形状已经承担了这个信息）。
- 判断菱形有 4 个以上出口——拆成嵌套判断。
- 没有标签的判断分支。

## 示例
- [`assets/example-flowchart.html`](../assets/example-flowchart.html) — 标准浅色：线上告警处置（两级判断 + 主路径焦点终点）
- [`assets/example-flowchart-dark.html`](../assets/example-flowchart-dark.html) — 深色版
- [`assets/example-flowchart-full.html`](../assets/example-flowchart-full.html) — 讲解版

## 中文补充

- **全图实线**：流程图不用虚线——虚线语义（复核 / 退回）留给泳道图；流程图里的「打回」就是一条普通的实线分支。
- **跳线**：次要线加 8px 半圆跳线，画法见 [type-architecture.md](type-architecture.md)「交叉连线——跳线」。
- **菱形**：宽高比约 2:1（如 200×96）——3:1 以上的扁菱形文字会溢出尖角区，看着也不稳。菱形内文字 ≤6 个汉字（只有中部够宽）；放不下就拆成两个判断。
- **分支标签**：「是 / 否 / 通过 / 回滚」用 sans 11–12px / 500、自然字距，放在不透明 `paper` 遮罩上，与连线保持清晰净空（水平线在上方留 6–8px，竖直线在旁侧留 6–8px，遵守 `primitives-core.md` 规则 2，不压断线）。
- **布局**：按分支数量选择横向决策轨或居中主干，终点状态对齐成列或成行，保持画布呼吸与均衡。节点 ≤9。
- **字号**：步骤名 sans 12px / 600；子标签里的技术串或短语用 mono 10px；中文标签一律 ≥10px。
- 不在菱形里塞长句。

## 验收与质量门

交付前对该类型的示例 HTML 跑统一质量门（几何、字体、对比度、动效契约等）：

```bash
python3 skills/diagram-design-cn/scripts/check.py assets/example-flowchart.html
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

## 复杂度预算

- 节点 ≤9（含开始 / 结束胶囊与汇合墨点）。判断菱形出口 ≤3；需要更多出口时嵌套判断。
- 至多一条快乐路径 accent 着色，或一个最关键判断 accent——不要两者都铺满。
- 全图只用实线箭头；复核 / 退回语义留给泳道或状态机里的虚线。

## 与视觉回归

动效版流程图须遵守 [animation.md](animation.md)；静态交付仍以标准版 HTML 为验收基准。
