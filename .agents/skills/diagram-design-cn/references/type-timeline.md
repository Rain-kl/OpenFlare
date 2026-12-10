# 时间线（Timeline）

**最适合**：发布历史、项目里程碑、事故时间线、路线图、changelog 可视化。

## 布局惯例

- 水平发丝基线横贯中部（`stroke-width=1`）。中文版建议 **muted @ 0.50**（比墨色轻一级），**贯通画布 0→1000**：左缘与标题线对齐，轴两端加端点短刻度。
- 时间边界（季度、月份、冲刺）处打刻度，日期标签在下方，走 `arrow-label` 角色：纯拉丁 ISO 日期（`2026-03`）用 mono 8px；含汉字（`3 月`）用 sans 12px。
- 事件 = 基线上的实心小圆点（`r=4`）。标签上下交替避免碰撞，用 1px 发丝垂线连到圆点。
- 重大里程碑：accent 圆点（`r=6`）+ 加粗的 `node-name` 角色标签。中文版做**焦点色全套**——垂杆、圆点、日期字、标题全部 accent；标题 600 保持常规字号 12px，靠颜色区分，不放大字号、不加光晕圈。
- **时间比例必须诚实**：间隔不相等，圆点间距就不相等（节点 x 按真实时刻线性映射到轴段）。不为美观伪造等距。某段过密就把轴明显断开。

### 中文排版补充

- **跨年时间线用年份大字水印**：每个年份一段 72px mono 600 大字（ink @ 0.05），左对齐放在该年份起点的轴下方背景层，先画水印再画事件（事件标签可压在水印上）；年份交界处打刻度 + soft 色 ISO 日期标签（`2026-01`，mono 8px）。单年之内的季度 / 月份边界只用普通小刻度。
- 事件标签：含汉字 sans 12px；日期与名称分两行（上侧事件自轴向外 = 名称 → 日期；下侧事件 = 日期 → 名称）。
- **上下两侧标签都不溢出画布**：上方事件从 y=12 起排，杆线从标签底连到轴；下方事件同理收在画布内。
- 图例横条：图例线右缘贯通；锚 = 最下内容元素底 + 56（示例里最下内容是年份水印基线）；口径注右锚 x=1000（`text-anchor="end"`）。

## 反模式

- 时间上不等距的事件画成等距。
- 缺轴标签（「这单位是什么？」）。
- 标签挤作一团不加垂直错层——不可读。
- 每个事件都是焦点色里程碑（重大 = 少数）。
- 汉字日期标签 < 10px。

## 示例

- [`assets/example-timeline.html`](../assets/example-timeline.html) — 标准版：App 2.0 之 2026，跨年 72px 年份水印 + 焦点色重大节点全套 + 间距等比
- [`assets/example-timeline-dark.html`](../assets/example-timeline-dark.html) — 深色版（对称换基，α 不动，年份水印随 ink 基换色）
- [`assets/example-timeline-full.html`](../assets/example-timeline-full.html) — 讲解版（副题 + 三张说明卡 + 页脚）

## 验收与质量门

交付前对该类型的示例 HTML 跑统一质量门（几何、字体、对比度、动效契约等）：

```bash
python3 skills/diagram-design-cn/scripts/check.py assets/example-timeline.html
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

## 与甘特、步骤轨的区分

时间点叙事用时间线；带依赖与工期的调度块用甘特；无日历坐标的顺序阶段轨用 steps。不要在时间线上画伪甘特条。

## 复杂度预算

里程碑 ≤8，时间轴分段清晰；事件过多时按年代或主题拆图。
