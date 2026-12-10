# 嵌套图（Nested Containment）

**最适合**：用「包含」表达的层级——作用域边界、配置级联（全局 → 组织 → 项目）、信任域、目录嵌套、爆炸半径。外层 = 更宽泛，内层 = 更具体。

## 布局惯例

- 3–5 个圆角矩形（`rx=8`）嵌套，层间内边距一致（横 24–32px、竖 32–36px 为宜）。
- **最内层保持全宽**：逐层只内缩左右，最内层宽度吃满（只比外层矮，不比外层窄）——它是焦点扁盒，不是居中小方块。内部放大号可读标签（sans 16px 600）+ mono 10px 副标。
- 每层的标签放左上角，走 `eyebrow` 角色：中文用 `eyebrow-text`（sans 11–12px · 500 · 自然字距），纯拉丁用 `eyebrow-tech`（mono 7–8px · 0.18em · 大写）。标签下垫 paper 色遮罩矩形，压住该层的上边框。
- **描边梯度**：外层最淡（`ink @ 0.30–0.45`），向内逐层加重到 `muted`、`ink`，最内焦点层用 accent（焦点色）。
- **填充梯度**：从外到内透明度递增 `ink @ 0.02` → `@ 0.03` → `@ 0.05`，紧邻焦点层的环带回落 `@ 0.03` 让焦点 tint 突出；最内层 `accent-tint` + `accent` 描边 1.4（焦点描边族宽度）。透明度只取 style-guide 的 α 梯子档位。
- 可选文件图标（折角矩形）提示每层的内容物，放各环带右下角、逐层错落。
- `callout` 角色旁注（宋体正体，中文不伪斜；见 `references/primitive-annotation.md`）至多 1–2 条：描述放**外部**空白处（画布顶部空带 / 底部余量内，不溢出画布），用 `4,3` 虚线弧线（`Q` 二次曲线 + 端点圆点）引到最内层——标注从外面指进来，不往盒子里塞字。

## 反模式

- 超过 6 层（信息向内湮灭）。
- 层间内边距不规则——错位的嵌套看起来像失误。
- 环里出现不属于该层级的并列内容（改用兄弟图）。
- 多层同时上焦点色（层级信号崩塌）。
- 最内层画成居中小方块——丢失「包含」的读法，也浪费了焦点位置。
- 旁注文字塞进环带内部（描述放外部，虚线引进来）。

## 示例

- [`assets/example-nested.html`](../assets/example-nested.html) — 标准版：数据访问边界（全公司 → 业务域 → 项目 → 生产环境 → 机密库，焦点 = 全宽机密层）
- [`assets/example-nested-dark.html`](../assets/example-nested-dark.html) — 深色版（对称换基，α 不动，焦点 tint 提档 0.10）
- [`assets/example-nested-full.html`](../assets/example-nested-full.html) — 讲解版（副题 + 三张说明卡 + 页脚）

## 验收与质量门

交付前对该类型的示例 HTML 跑统一质量门（几何、字体、对比度、动效契约等）：

```bash
python3 skills/diagram-design-cn/scripts/check.py assets/example-nested.html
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

## 与架构图、泳道的区分

嵌套表达**范围与包含**，不画业务箭头。系统间集成与数据流用架构图；跨角色顺序与交接用泳道。嵌套里若出现过程 / 反应，改用 SBGN 或流程类型。

## 复杂度预算

嵌套深度 ≤4，同级子项 ≤5；更深或更宽时拆总览 + 细节。
