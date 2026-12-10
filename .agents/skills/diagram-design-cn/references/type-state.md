# 状态机（State Machine）

**最适合**：有限状态逻辑——订单状态、认证状态、连接生命周期、表单向导、任务队列状态；当故事是某个主体的进度、等待、重试、取消与结局时，用[「生命周期相位图」](semantic-patterns.md)语义模式（semantic-patterns.md 第 9 节，Lifecycle phase map）。

## 选型区分

- 参与者之间按时间排序的消息（含请求 / 消息生命周期）用**时序图**。
- 事件、守卫与合法转移占主导的密集转移逻辑用普通**状态机**。
- 一个主体走过 4–5 个主相位、等待 / 恢复与终局结果分带呈现时，用**生命周期相位图**语义模式。

## 布局惯例

- 状态 = 圆角矩形（`rx=8`），名称走 `node-name` 角色（sans 14px · 600）；状态子标注按语言选行：中文走 `sublabel-text`（sans 12px），纯拉丁技术串走 `sublabel-tech`（mono 9px）。
- **起点**：实心 ink 圆点（`r=6`）。**终点**：双环圆点（外圈 `r=8` 描边，内芯 `r=5` 实心）。
- 转移 = 弧线（或直线）箭头，走 `arrow-label` 角色，标签格式 `事件 [守卫] / 动作`（不需要的段省略）。中文事件（提交、通过、驳回）走 `arrow-label-text`（sans 12px · 0.12em），纯拉丁事件名（`SUBMIT`、`timeout`）走 `arrow-label-tech`（mono 8px · 0.06em）；守卫与动作保持半角技术串写法。
- 自循环在状态上方画弧。
- 沿主流程方向排布（左→右或上→下）；宁可重排状态也不要让转移交叉。
- accent（焦点色）落在读者最该注意的那个状态——通常是错误态，或「顺利完结」态。
- 回退 / 撤销类转移用虚线 `4,3`（虚线闭集），与正向流区分；回退弧两端锚状态盒顶中心，弧顶标签遮罩对中弧峰骑线。
- **回退弧收尾对齐**：贝塞尔只在终点垂直，虚线若空段落在收尾处，可见尾段停在斜坡上、与箭头不同轴。保持弧形不动，按弧长配 `stroke-dashoffset`，让一段实 dash 盖住末端——虚线尾与箭头同轴（example-state 驳回弧：弧长 353、offset 6.01）。

## 反模式

- 转移数 > 状态数 × 2 → 大概率是两台状态机，拆成两张图。
- 「任意状态都可达」的转移逐个状态画线——改用一条注释（如 `* → 错误态 [超时]`）。
- 没有标签的转移（状态机的全部意义就在「是什么触发了这次跳转」）。

## 示例

- [`assets/example-state.html`](../assets/example-state.html) — 标准版：文章生命周期，草稿 → 审核中 → 已发布（焦点）→ 已归档，含驳回回退虚线弧
- [`assets/example-state-dark.html`](../assets/example-state-dark.html) — 深色版（对称换基，α 不动，焦点提档 0.10）
- [`assets/example-state-full.html`](../assets/example-state-full.html) — 讲解版（副题 + 三张说明卡 + 页脚）
- [`assets/example-state-lifecycle.html`](../assets/example-state-lifecycle.html) — 生命周期相位图，标准版：公众号推文的发布生命周期
- [`assets/example-state-lifecycle-dark.html`](../assets/example-state-lifecycle-dark.html) — 生命周期相位图，深色版
- [`assets/example-state-lifecycle-full.html`](../assets/example-state-lifecycle-full.html) — 生命周期相位图，讲解版

## 验收与质量门

交付前对该类型的示例 HTML 跑统一质量门（几何、字体、对比度、动效契约等）：

```bash
python3 skills/diagram-design-cn/scripts/check.py assets/example-state.html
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
