# 树形图（Tree / Hierarchy）

**最适合**：组织结构、依赖树、分类学、文件树、决策分解、技能树——**通用**的父子层级。需要按 ID 寻址、带逐块输入 / 输出、约束与实现追溯的层级块分解时，先读 [`semantic-patterns.md`](semantic-patterns.md) 的「可追溯块分解」（Traceable block decomposition，第 8 节）——它在不改变本布局的前提下特化树形图。

节点是人 / 角色 / 团队 / 责任人时改用组织架构图（`type-org-chart.md`）：树只讲结构，组织图讲归属、调用路径与覆盖缺口。

## 布局惯例

- 根在上、子级向下展开（或根在左、子级向右）。
- 节点 = 小标签矩形（`rx=6`）：`node-name` 角色名称（中文 sans 12–14px 600）+ 可选 `sublabel` 角色副标（拉丁技术串 mono 9–10px，中文 sans ≥ 10px）。宽 120–180px、高 40–52px。
- 节点内文字垂直留白：副标基线距盒底 ≥ 6px，整块文字在盒内上下大致居中——别让副标贴着下边框。
- **连接线正交（肘线），绝不斜线，且必须压准**：父节点垂下短竖线落在父盒中心 x，横总线两端对齐最左 / 最右子盒中心 x，每个子盒再垂直接入自己的上边中点。画完逐个端点对账。1px `muted` 描边。
- 叶子标识：细描边（0.8）或不同填充——或干脆让「末端位置」自己说话。
- 最大深度 4（根 + 3 层），每层最多 5 个节点。
- **accent（焦点色）只给一个节点**：根**或**关键叶子，不给两个。焦点节点 = `accent-tint` + 描边 1.4。
- 连接线先画，节点后画。

### 中文排版补充

- **模板密度**：示例按根 + 3 个一级分支、每支 ≤ 2 片叶（共 9 个节点封顶）打样；更密的树按真实结构扩展，但仍守上面的深度 / 宽度上限，超了就拆图。
- 同层节点盒之间留 ≥ 16px 间隙，整层收在画布边距内（右缘 ≤ 960）——叶子拥挤时重排或拆图，不为盒宽静默删除分支，也不缩盒子硬塞。
- 图例横条：图例线右缘贯通；锚 = 最下内容底 + 56；右注右锚 x=1000（`text-anchor="end"`）。

## 反模式

- 一页画 5 层以上（不可读——拆）。
- 节点宽度悬殊——至多两档宽度。
- 斜连接线。
- 跳层连接（父直连孙，中间层消失）。
- 根和叶子同时上焦点色。
- 连接线端点没压准盒子中心（悬空 / 偏移半个盒宽）。
- 分支贪多：叶子盒互相重叠或挤出右缘。

## 示例

- [`assets/example-tree.html`](../assets/example-tree.html) — 标准版：订单系统模块分解（根 + 3 分支 + 5 叶，焦点 = 根节点）
- [`assets/example-tree-dark.html`](../assets/example-tree-dark.html) — 深色版（对称换基，α 不动，白底盒换纸色）
- [`assets/example-tree-full.html`](../assets/example-tree-full.html) — 讲解版（副题 + 三张说明卡 + 页脚）
- [`assets/example-tree-block-decomposition.html`](../assets/example-tree-block-decomposition.html) — 可追溯块分解语义模式，标准版：支付网关块分解
- [`assets/example-tree-block-decomposition-dark.html`](../assets/example-tree-block-decomposition-dark.html) — 可追溯块分解，深色版
- [`assets/example-tree-block-decomposition-full.html`](../assets/example-tree-block-decomposition-full.html) — 可追溯块分解，讲解版

## 验收与质量门

交付前对该类型的示例 HTML 跑统一质量门（几何、字体、对比度、动效契约等）：

```bash
python3 skills/diagram-design-cn/scripts/check.py assets/example-tree.html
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
