# 需求可追溯（Requirement traceability）

**最适合**：回答「哪些已标识的需求来自某个来源、有设计元素满足它、有测试或检查验证它」。固定的「来源 × 需求 × 设计 × 验证」追溯让缺失的链路一眼可见。仅当 ID 与关系来自所给来源时使用；示意示例必须标明为示意。

**不是这一类**：没有必填需求列或验证列的通用包依赖图，用[依赖图](type-dependency.md)。每个单元格编码数值而非引用的元素 ID 与类型化关系时，用[热力图](type-heatmap.md)。类型结构与继承用 [UML 类图](type-uml-class.md)。

交付的 SVG 保持静态：每个纸色矩形放在自己的标签之后，使用显式 ink 与可读文字，页面样式不进入 SVG 标记。校验脚本检查这一有界布局；浏览器渲染门检查交付页。

## 布局惯例

- 每行一条需求，按稳定的来源顺序。四列固定：**来源（Source）**、**需求（Requirement）**、**由…满足（Satisfied by）**、**由…验证（Verified by）**。后两列表头写出关系方向，不依赖箭头摆放。
- 来源单元格印来源 ID 与引用。需求单元格印稳定 ID 与短陈述。关联单元格印元素 ID 与短名称；关系类型在列标题与单元格标签里可见。
- 三格保持同一水平行。行与行之间用中性实线规则分隔。不画跨行连线，也不单靠颜色暗示覆盖。
- 真实输入里缺失的关系，在单元格里写 `No linked element` 或 `No verification`（中文版可写「无关联元素」「无验证」）。不要编造链路，不要把缺失关系画成空框。
- 至多一行焦点。accent（焦点色）可标覆盖缺口或重要需求，但文字必须点名条件。

### 机器可读契约

每行是 `<g data-trace-row="REQ-ID" data-trace-source="source reference">`，内含：

- 一个来源与一个需求，带 `data-trace-kind`、唯一 `data-trace-id`、可见匹配的 ID；
- 可选的设计与测试元素，同样 kind / ID；
- 一条从来源到需求的 `derives` 关系；
- 一条从设计到需求的 `satisfies` 关系，或显式缺失关系；
- 一条从测试到需求的 `verifies` 关系，或显式缺失关系。

关系用 `data-trace-rel`、`data-trace-from`、`data-trace-to`。缺失关系用 `data-trace-missing="true"` 且 `data-trace-to` 无 `data-trace-from`。行 ID 与印刷 ID 必须一致。每个端点必须是同一 SVG 里的作者 ID。ID 本身不是关系为真的证据；来源引用与可见标签仍然必需。`scripts/verify-requirement-traceability.py` 对交付示例检查结构契约。

## 复杂度预算

- 至多 6 行需求，本总览中每行一条主要设计链路与一条主要验证链路。复杂的多对多追溯数据拆成总览 + 细节，或改用表格。
- 至多一行焦点。不要为了塞更多行而缩小字号。

## 反模式

- 匿名盒、无类型线，或画一条设计→测试箭头当作「测试验证了需求」的证据。
- 绿色状态掩盖缺失的测试 ID 或来源引用。
- 同一个测试重复挂在多条需求上，却不核对它是否真的验证每条需求。
- 把示意样本当成真实系统合规的证据。

## 示例

- [`assets/example-requirement-traceability.html`](../assets/example-requirement-traceability.html) — 标准版浅色，示意的账户访问需求
- [`assets/example-requirement-traceability-dark.html`](../assets/example-requirement-traceability-dark.html) — 同上追溯，深色皮肤
- [`assets/example-requirement-traceability-full.html`](../assets/example-requirement-traceability-full.html) — 讲解版页面与阅读笔记