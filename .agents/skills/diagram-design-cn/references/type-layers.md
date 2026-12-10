# 层级堆叠（Layers）

**最适合**：OSI 模型、CSS 级联、上下文层级、技术栈分层、抽象层次、存储层级。

## 布局约定

- 横向分层纵向堆叠，共 4–6 层；画布宽 1000、高按内容底取整到 40 的倍数。
- **模块化堆叠（拒绝空心长条）**：每层高 60–76px（含子模块时可适度加高），层内由左至右形成清晰三段：
  1. **序号与层名**（左区）：紧凑序号（`L5`、`01`，mono 9–10px）+ 中文层名（sans 14px · 600）与简短职责说明，不再留 400px 死白。
  2. **核心能力模块**（中右区）：将原本挤在最右侧的一串 `A · B · C` 升级为结构化轻芯片或分组模块（`rx=6`，极轻底色 `paper` / `ink @ 0.03` + 发丝框 `ink @ 0.10`，焦点层内用 `accent-tint` / `paper` 清晰衬托），让每一层的真实构成一目了然。
- 层间采用 8–12px 呼吸间隙的独立圆角分层带（`rx=8`），或以 1px 发丝线 `ink @ 0.10` 紧密堆叠；填充用 `paper` 与 `ink @ 0.02` 轻柔交替（焦点层用 `accent-tint` + `accent` 描边 1.5px，可配左侧 3px 焦点条）。**不用彩虹色区分层级**。
- 左侧留白（堆叠外）放**方向指示**：一条竖标尺线（`ink @ 0.30`）+ 端点箭头 + 中文标签（sans 11–12px · 500 · 自然字距 · `muted`）。
- **标尺几何**：竖线在堆叠左缘左侧 56–64px，y 两端与堆叠上下缘**精确对齐**（偏差 ≤4px）；箭头落在语义方向那一端。两个端点标签以线为中心水平居中，上下预留呼吸间距。
- 焦点色落在**恰好一层**——瓶颈层、差异化层或正在讨论的那层。
- 图例与点评按需出现：自明时可省略图例条；若需一句编辑点评，放在堆叠下方独立留白行（不再硬挤在图例色块旁边）。

## 反模式

- 层级关系其实不成立（数据不分上下级）——改用泳道或架构图。
- 序号跳号（L3 与 L5 之间缺 L4 且不解释）。
- 每层一个颜色——层级感直接消失；系列色同理不可用（色板有限、层数不可控）。
- 层高无理由地不一致。
- 标尺线两端与堆叠上下缘不咬合（悬空、越界或只盖一半）——坐标落在 4px 网格上不等于几何关系正确。

## 示例

- [`assets/example-layers.html`](../assets/example-layers.html) — AI 应用技术栈五层：智能体框架为焦点层，标尺标签居中于线，图例行带 serif 点题句
- [`assets/example-layers-dark.html`](../assets/example-layers-dark.html) — 深色档（对称换基、焦点 tint 提档）
- [`assets/example-layers-full.html`](../assets/example-layers-full.html) — full 页面级（subtitle / 三卡 / footer）

## 验收与质量门

交付前对该类型的示例 HTML 跑统一质量门（几何、字体、对比度、动效契约等）：

```bash
python3 skills/diagram-design-cn/scripts/check.py assets/example-layers.html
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
