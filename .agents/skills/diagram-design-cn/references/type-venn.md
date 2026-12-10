# 维恩图（Venn / Set Overlap）

**最适合**：概念 / 领域的交集、类目间的共性属性、「A 与 B 在哪相遇」、ikigai 式三环框架（想做 × 能做 × 值得做）。

## 布局惯例

- **优先 2 或 3 个圆。** 4 个以上放弃（不可读——改用矩阵）。
- 圆描边：1px 发丝线，各集合一档（`ink` / `muted` / `soft`）。
- 圆填充：极低透明度淡染（ink 集合 `ink @ 0.04`、muted 集合 `muted @ 0.05`；中文示例三档同取 @ 0.05，各随其基）。淡染在交叠区自然叠深。
- 半径：集合大小可比时等径；大小确实悬殊时按比例。不为好看把悬殊画成等径。
- **集合标签**：`node-name` 角色 12–14px 600 写集合名，可带 `sublabel` 角色副标；**绝不压描边线**。上游默认放圆外；中文示例放圆内专属耳叶（不与其他圆交叠的区域），经典维恩读法——文字块整体收在圆内、距描边 ≥ 8px；下环耳叶是斜的，标签要往圆心方向收，别照抄对角坐标让副标伸出圈外。耳叶放不下就移到圆外。
- **交集标签**：放在交叠区内，`node-name` 角色 12px 600 居中；交叠区太小就用引线引到空白处。中文示例**不逐个命名两两交集**——只标集合名 + 一个焦点，交集标签一多主次就乱。
- **accent（焦点色）只给一个交集**——「甜点位」。两种做法任选其一：accent 标签描边，或用 clipPath 裁出的 `accent-tint` 淡染（@ 0.10）。
- **中文示例的焦点做法**：三环公共区填 `ink` 实色——链式 clipPath 隔离（裁到 A，再裁到 B，最后用 C 圆填色）；焦点标签反白（paper 色 14px 600 + 0.72 透明度 mono 副标）。这是维恩图里唯一允许的实色块。深色版：淡染随 ink / muted 基换色、α 不动；交集实色反转为亮块 + 深字。
- 圆心与半径落在 4px 网格上。

## 反模式

- 有区域没标签——读者分不清哪个集合是哪个。
- 交集是主题却画成不相交的圆。
- 集合大小明显悬殊却画等径（不诚实）。
- 多个交集同时上焦点色（焦点信号失效）。
- 标签骑在圆描边线上（不可读）。
- 2–3 个圆够用却画 4 个以上。
- 标签或副标伸出圈外（下环斜耳叶最常犯）——按弦宽算余量，整体往圆心收。

## 示例

- [`assets/example-venn.html`](../assets/example-venn.html) — 标准版：数据团队成员画像（工程 × 分析 × 业务，焦点 = 三环交集）
- [`assets/example-venn-dark.html`](../assets/example-venn-dark.html) — 深色版（淡染随 ink / muted 基换色 α 不动，交集实色反转亮块深字）
- [`assets/example-venn-full.html`](../assets/example-venn-full.html) — 讲解版（副题 + 三张说明卡 + 页脚）

## 验收与质量门

交付前对该类型的示例 HTML 跑统一质量门（几何、字体、对比度、动效契约等）：

```bash
python3 skills/diagram-design-cn/scripts/check.py assets/example-venn.html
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

## 与象限、欧拉图

三部分交集故事用韦恩；两轴定位用象限。集合语义必须来自用户数据，不要为好看硬画第四圆。

## 复杂度预算

圆 ≤3（经典三集）；更多集合用表格或矩阵热力图。
