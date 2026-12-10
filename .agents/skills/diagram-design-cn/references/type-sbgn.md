# SBGN（系统生物学图形标记）

**最适合**：把生物过程画成物种 / 过程二部图——类胡萝卜素裂解、信号级联、代谢图——每个反应是过程节点，每个分子是物种节点，每条弧有角色（消耗、产生、可逆、调节）。读者必须看清*被消耗什么、产生什么、落在哪个区室*。

**不是这一类：**

- 运行时系统的方框与箭头 → **架构图**（`type-architecture.md`）。架构没有物种 / 过程二分，也没有按角色分型的弧。
- 带分支的决策逻辑 → **流程图**（`type-flowchart.md`）。
- 只有包含、没有反应 → **嵌套图**（`type-nested.md`）。嵌套表达范围，不承载过程节点与消耗 / 产生。
- 数量跨阶段分流 → **桑基图**（`type-sankey.md`）。桑基守恒宽度，不是化学计量。

仅用于创作：模型以提示词中的文本到达。本类型不导入 SBML 或 SBGN-ML。

## 布局惯例

- **二部图。** 每个反应是**过程**字形（32×32 方块）。每个分子是**大分子**（圆角矩形）。绝不让两个物种直连，也不让两个过程直连。
- **先画区室。** 把 enclosing 区室（胞质、叶绿体、细胞核）画成 zone 矩形，再画箭头与节点。规范预算内至多一个区室。标签压在顶边的 paper 遮罩上。
- **主流程左 → 右：** 底物，再过程，再产物。扇入共享产物用专用竖向干线；不要把两条产生叠在同一 y 上。
- **正交连线**，`r=8` 肘线（SKILL.md §6）。消耗与产生用实心箭头 marker。可逆对为双箭头。调节用空心圆 marker。
- **至多 1 个 accent 焦点：** 图要展示的物种或过程，全部 accent 元素至多两个。工示例里通常是 β-胡萝卜素及其裂解过程 v1；每条弧保持 ink。
- **本项目风格，SBGN 形状。** 单色 ink / muted，一个 accent。保留 SBGN 的形状语义（方形过程、圆角大分子、空集源 / 汇、圆头调节），而不是用颜色编码角色。

### 字形（PD 子集）

| 种类 | 形状 | `data-kind` |
|---|---|---|
| 大分子 | 圆角矩形，`rx=16`，144×64（或 160×64） | `macromolecule` |
| 过程 | 方形 32×32，`rx=2` | `process` |
| 区室 | zone 矩形，`rx=8`，纸色遮罩标签 | `compartment` |
| 源 / 汇 | 空集：圆 r=12 + 斜线 | `source-sink` |
| 消耗 | 实心箭头，物种 → 过程 | `consumption` |
| 产生 | 实心箭头，过程 → 物种 | `production` |
| 可逆 | 双箭头，物种 ↔ 过程 | `reversible` |
| 调节 | 空心圆头，物种 → 过程 | `modulation` |

```svg
<!-- 大分子 -->
<g data-kind="macromolecule" data-entity-id="bcar" data-compartment="cyt">
  <rect data-role="bounds" x="80" y="80" width="144" height="64" rx="16" fill="{paper}"/>
  <rect x="80" y="80" width="144" height="64" rx="16"
        fill="{accent @ 0.08}" stroke="{accent}" stroke-width="1"/>
  <text x="152" y="108" …>β-胡萝卜素</text>
</g>

<!-- 过程 -->
<g data-kind="process" data-process-id="v1" data-compartment="cyt">
  <rect data-role="bounds" x="280" y="96" width="32" height="32" rx="2"
        fill="{paper}" stroke="{ink}" stroke-width="1"/>
</g>

<!-- 消耗 / 产生 -->
<path data-kind="consumption" data-from="bcar" data-to="v1"
      d="M 224,112 H 280" fill="none" stroke="{muted}" stroke-width="1.2"
      marker-end="url(#arrow)"/>
<path data-kind="production" data-from="v1" data-to="b10"
      d="M 312,112 H 480" fill="none" stroke="{muted}" stroke-width="1.2"
      marker-end="url(#arrow)"/>
```

文件恰好一个 `<svg data-diagram="sbgn">`。过程方块 32×32，低于几何检查器 60×40 节点下限；大分子才是连线规则附着的节点。源 / 汇圆属于装饰尺寸，也低于该下限。

**机器可读契约。** 物种、过程、区室带稳定 ID。每条弧声明 `data-kind`、`data-from`、`data-to`。`scripts/verify-sbgn.py` 会对重复 ID、未解析端点、绘制路径未从 `data-from` 字形边出发并止于 `data-to` 字形边、弧含多于一个 `M` 子路径、弧触碰其他字形或除两端外触及自有字形、弧被 `display` / `visibility` / `opacity` / stroke 属性隐藏、字形部件画出 bounds 外、未知 `data-kind`、违反二部规则、大分子画出区室外、transform 或定位 CSS 移动字形或弧、超过 Bruno 上限等情况失败。仅用 `x`/`y`/`width`/`height` 放置字形，仅用 path 数据在图坐标画弧。图中其余 `<path>`、`<line>`、`<polyline>`、`<polygon>`、`<use>` 必须是声明的弧；图例样本放在 `<g data-role="legend">` 内，只用 `<line>`、`<rect>`、`<circle>`、`<text>`，且远离每个字形。弧不得交叉、相触、叠画或止于彼此（按描边含曲线与拐角测量）；两条弧只能共享字形边上的端口。先绕开；布局被迫单点交叉时，用 [type-architecture.md](type-architecture.md#crossing-arrows--bridge--hop) 的跳线。交付图有一处，即 v3 产物路线对 v4 跳线。

## 预算

≤7 个大分子，≤6 个过程，≤1 个区室，≤2 个源 / 汇字形，≤16 条弧，2 个 accent 元素。该上限替代 SKILL.md §7 的 9 节点 / 12 箭头行（仅 SBGN，见 [layout-budget.md](layout-budget.md#complexity-budget-per-diagram)）；其余通用行仍适用。上限对应 Bruno_JExpBot2016 工示例：七种类胡萝卜素、六次裂解、一个胞质。更多物种 → 拆图（池总览 + 一个裂解家族）。

## 反模式

- 没有过程节点的物种–物种箭头——那是流程图，且掩盖了反应。
- 用数据库或架构盒当大分子。
- 只靠颜色区分消耗与调节——标记必须不同，灰度也要能分。
- 在本技能里导入 SBML 或 SBGN-ML——从提示词创作；提取器是未来独立面。
- 把区室压成说明文字（「全是胞质」）——区室是字形。

## 示例

- [`assets/example-sbgn.html`](../assets/example-sbgn.html) — Bruno 类胡萝卜素裂解，标准浅色
- [`assets/example-sbgn-dark.html`](../assets/example-sbgn-dark.html) — 相同 ID、拓扑与坐标，深色
- [`assets/example-sbgn-full.html`](../assets/example-sbgn-full.html) — 同一地图的讲解版