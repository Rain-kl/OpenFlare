# 爆炸轴测图（Exploded axonometric）

**最适合**：一个物体或系统用平行投影画出、部件沿一根轴拉开并逐件标注。设备拆解（手机里有什么）、开箱（盒盖、产品、内衬、盒体）、装配顺序，或者读者应当把一叠层看成「一件东西的物理零件」时用。

**不是这个类型：**

- 有序的抽象层、每行一句注释 → **层级堆叠**（`type-layers.md`）。层级堆叠是平的文字带；爆炸图是一个物体的部件。图里没有任何东西有占地轮廓或厚度时，用层级堆叠。
- 组件以及它们之间的连接 → **架构图**（`type-architecture.md`）。爆炸图没有箭头，轴上的位置是唯一的关系。
- 无序的包含关系 → **嵌套图**（`type-nested.md`）。
- 软件运行在哪里 → **部署图**（`type-deployment.md`）。

## 投影

2:1 正二测。地面轴倾角 26.565°，模型单位取 4 的倍数时每条边都落在整像素上。世界坐标 x 向右下、y 向左下、z 向上。每个点都用同一个函数投影，绝不手摆坐标：

```python
from math import sqrt

def iso(x, y, z, ox, oy):
    """模型点 → SVG 点。(ox, oy) 是模型 (0, 0, 0) 落下的位置。"""
    return ox + x - y, oy + (x + y) / 2 - z
```

圆角半径为 `r` 的圆角矩形占地轮廓，投影为直边加四段同一椭圆的四分之一弧，`rx = r * sqrt(2)`、`ry = r / sqrt(2)`。一个形状通吃：`r = 0` 是方盒或板，小 `r` 是产品圆角，`r = w / 2 = d / 2` 是圆柱。内缩轮廓时角心不动，所以内缘就是同样四个角心、更小的半径。

面画成普通 SVG `<path>` 和 `<polygon>`，投影点直接写进去。不用 CSS 3D、不用 canvas、不用 WebGL，也不用 `transform` 摆几何。内容确实需要平贴在某个面上时，与 `iso()` 一致的矩阵是：顶面 `matrix(1,0.5,-1,0.5,tx,ty)`、左面 `matrix(1,0.5,0,-1,tx,ty)`、右面 `matrix(-1,0.5,0,-1,tx,ty)`。标签永远不用它们：标签保持水平。

上游仓库的 `scripts/build-exploded-examples.py` 用这个函数生成全部随附示例，是下文各辅助函数的实际参考。

## 布局约定

- **部件**：2–5 件，自下而上列出。每件是一个圆角棱柱（`rect`，厚度 `t`），顶面上至多两级细节，因为顶面是读者看到的那一面。
- **爆炸轴**：默认竖直。部件笔直上移，不旋转，最底部件留在 `z = 0`。
- **层**：组装态中并排的部件共享一层、一起抬升。手机的主板和电池在外壳里并排，所以它们作为一层抬起，而不是隔两个间隙叠放。
- **间隙**：每两层之间一个间隙，`gap = max(k × 顶面高, 3 × 最厚实体部件的厚度)`，向上取整到 4 的倍数。`k = 0.5` 是下限；高部件会挡住下方焦点件时提到 `0.75`。顶面高 = 最大占地轮廓的 `(w + d) / 2`。容器（外壳、盒子）不计入厚度。
- **避让**：引线会穿过另一个部件、或两个标签近于 36px 时，按 4 的步进抬高间隙，直到两者都不发生。同一层两件相撞，间隙解决不了：在平面上挪开其中一件。
- **绘制顺序**：底层先画。层内越靠后（`x + y` 越小）的部件越先画。容器拆成两半：后半（轮廓、内缘、腔、底）先于坐在里面的部件，外壁和前缘在它们之后。只有这个顺序能让组装态的框架正确显示托盘里的部件，并在整个爆炸过程中保持正确。
- **画框**：画布宽 1000。物体与 240px 的标签列一起居中；viewBox 高度随爆炸态物体决定，另加 40px 顶边距。组装态也不会被裁切，因为闭合的物体落在爆炸态物体之内。

### 面与线

| 元素 | 浅色 | 深色 |
|---|---|---|
| 面基（每个面下先铺的不透明底） | `#ffffff` | `paper-2` |
| 顶面 | 基色 | 基 + `ink @ 0.10` |
| 左面（受光侧） | 基 + `ink @ 0.07` | 基色 |
| 右面（背光侧） | 基 + `ink @ 0.15` | 基 + `paper @ 0.45` |
| 焦点件 顶 / 左 / 右 | 基上 `accent` 0.10 / 0.20 / 0.30 | 顶面 `accent` 0.18，侧面中性 |
| 轮廓 | `ink`，1.2（`stroke-strong`） | `ink`，1.2 |
| 内棱（顶前缘、前角） | `ink` 0.50，0.8（`stroke-thin`） | `ink` 0.45，0.8 |
| 面上细节线 | `ink` 0.50，0.6–0.8 | 同左 |
| 腔内壁（外壳 / 盒的内腔壁面） | 基 + `ink @ 0.10` | 同左 |
| 腔内底 | 基 + `ink @ 0.05` | 同左 |
| 内衬切口（模塑件开孔） | 基 + `ink @ 0.15` | 同左 |
| 吊线（trace） | `ink` 0.30，0.8，虚线 `4,3` | `ink` 0.30，0.8，虚线 `4,3` |

上游的焦点右面 0.32、内棱与细节线 0.55 不在中文版 α 梯子里，这里取相邻档 0.30 / 0.50；左面的 0.07 是本类型登记的特例。

光从左上来，所以左面比右面亮。**永远要上面色明暗**：只有轮廓的盒子会像内克尔立方体那样在两种读法间翻转。面 = 不透明基 + `ink` 覆盖，绝不单靠半透明填充，这样后面的部件不会透出来。吊线从最底部件轮廓的左右极点笔直向上，到顶部件的底面为止，先于所有部件绘制，让部件盖住它。

### 标签

- 每件一个标签，在物体右侧排成一列。标签 = 件名（`node-name` 角色，600，16px，一两个词）在上，技术副标签（`sublabel` 角色，10px，`muted`，字距 0.08em）在下。
- 水平引线（0.8px，`ink` 0.40）从部件右极点、厚度中点处 2px 圆点右侧 6px 起，到标签列左侧 12px 止。引线不折弯、不穿过部件、互不交叉；不同高度的水平引线天然不会相交，上文的间隙规则保证它们避开部件。
- 焦点件的圆点、引线、副标签取 accent，件名保持 `ink`。
- 不用编号注记，不用图例。标签就贴在它命名的部件旁。

### 细节

至多三级：形态（圆角棱柱）、顶面内嵌（屏幕、电芯轮廓、模压凹槽）、微细节（芯片、镜头、标志）。由许多相同小件组成的部件（如键帽或轴体）把网格的外包络声明为它的盒子，然后逐个画小棱柱而不是画外包络；轮廓路径仍然保留给校验器，只是不填充。可能碰到面边的内嵌一律裁剪到该面内，离边 ≥4 单位，三级封顶。不画接触阴影：本皮肤禁用阴影（SKILL.md §4）。物体需要落地感时，最底部件本身就是地面。

### 焦点件

按 SKILL.md「1–2 个焦点元素」的规则，至多一件使用 accent。其余部件保持中性；不要用透明度把它们调淡，因为半透明的部件会透出后面的边。

## 可选动效

爆炸图可以从组装态开场、爆炸一次，因为看着部件升起就能看出它们如何装在一起。按 `animation.md`，使用 `assets/template-motion.html` 中锁定的控制器，`reveal` 模式：

- 源文件就是爆炸态画面。每个部件分组带 `data-motion-item`、从顶层往下计数的 `data-step`（顶层最先抬升），以及 `style="--lift:Npx"`，`N` 为该部件爆炸态 `z` 减组装态 `z`。在这个投影里，模型空间的笔直上移就是屏幕上的笔直上移，所以一个 `translateY(var(--lift))` 就是整个爆炸。
- 底层不动。它的标签和吊线作为最后一步一起到位。
- 每件的标签在组装态隐藏，部件落定后淡入。隐藏要即时，只延后显现，否则前半秒标签会堆在闭合的物体上。
- 无 JavaScript、`prefers-reduced-motion: reduce`、打印、`?motion=static` 和导出都显示爆炸态画面。
- 抬升是 `animation.md` 中 24px 位移上限唯一有范围限定的例外，上游仓库记录为 ADR 0013。图中其他东西都不动。

## 元数据契约

上游仓库的 `scripts/verify-exploded.py` 根据每个部件的声明重新投影它：

- 整图：一个 `<g data-exploded data-origin="ox oy" data-gap="g">` 包住所有部件。
- 每个部件：一个 `<g>`，带 `data-part`（键）、`data-name`（标签文字）、`data-rect="x0 y0 x1 y1 r"`、`data-z`、`data-t`、`data-level`，容器可选 `data-kind="housing"`，焦点件带 `data-focal`。有动效的部件另加 `data-closed-z`。
- 每个部件内部：第一条 `<path data-role="silhouette">` 是该部件在声明盒子处的轮廓；一个 `<g data-role="label">` 包含一条 `<line data-role="leader">` 和一个 `<text data-role="name">`。文字的完整内容（包括内联 `<tspan>` 子孙）必须与部件的 `data-name` 一致。
- 吊线带 `data-role="trace"`。

轮廓校验在现有的绝对 M/L/A/Z 路径契约内，接受带符号的小数和科学计数法坐标。每个操作数都必须是有限数；投影顶点、圆角半径和弧标志仍会检查。这并没有引入相对路径命令。

该脚本是上游维护者工具，不随本技能分发；安装版用 `scripts/check.py` 跑通用质量门，元数据按本节核对。

## 反模式

- 手摆坐标，或用 CSS `transform` 顶替几何。
- 只有轮廓、没有面色明暗的部件。
- 部件旋转、横移，或一张图沿两根轴爆炸。
- 间隙不均，或为塞进画布缩小间隙。提高 `k` 或砍掉一件。
- 标签贴在部件上、随面倾斜，或散成两列。
- 编号注记加底部图例。
- 一件以上使用 accent，或把其他部件调淡来突出重点。
- 模糊的接触阴影、实面渐变或发光。
- 对没有「物理零件感」的东西做爆炸图。层只是一串清单时，用层级堆叠。

## 示例

- [`assets/example-exploded.html`](../assets/example-exploded.html)：应用三层拆解，标准浅色
- [`assets/example-exploded-dark.html`](../assets/example-exploded-dark.html)：应用三层拆解，深色版
- [`assets/example-exploded-full.html`](../assets/example-exploded-full.html)：应用三层拆解，讲解版
- [`assets/example-exploded-phone.html`](../assets/example-exploded-phone.html)、[`-dark`](../assets/example-exploded-phone-dark.html)、[`-full`](../assets/example-exploded-phone-full.html)：手机拆解，有外壳、主板与电池共享的一层、屏幕
- [`assets/example-exploded-unboxing.html`](../assets/example-exploded-unboxing.html)、[`-dark`](../assets/example-exploded-unboxing-dark.html)、[`-full`](../assets/example-exploded-unboxing-full.html)：包装开箱，有天地盖、同层的产品与线材、内衬和盒体
- [`assets/example-exploded-ai-stack.html`](../assets/example-exploded-ai-stack.html)、[`-dark`](../assets/example-exploded-ai-stack-dark.html)、[`-full`](../assets/example-exploded-ai-stack-full.html)：AI 智能体栈，有密钥保险库、工具、作为小卡片同处一层的技能、包住模型的智能体运行框架，以及交互界面
- [`assets/example-exploded-keyboard.html`](../assets/example-exploded-keyboard.html)、[`-dark`](../assets/example-exploded-keyboard-dark.html)、[`-full`](../assets/example-exploded-keyboard-full.html)：机械键盘，有外壳托盘、PCB、定位板、轴体网格和键帽网格
- [`assets/example-exploded-phone-animated.html`](../assets/example-exploded-phone-animated.html)：手机从组装态爆炸一次
- [`assets/example-exploded-unboxing-animated.html`](../assets/example-exploded-unboxing-animated.html)：盒子从闭合态拆开一次
- [`assets/example-exploded-ai-stack-animated.html`](../assets/example-exploded-ai-stack-animated.html)、[`assets/example-exploded-keyboard-animated.html`](../assets/example-exploded-keyboard-animated.html)：智能体栈与键盘从组装态爆炸一次

## 中文补充

- **标签字号**：件名 sans 600 16px（一两个词，如「主板」「电池」）；副标签含汉字时 ≥10px，用 sans；纯拉丁技术串（`LPDDR5 · 8 GB`）才用 mono 10px、0.08em。标签列宽 240px，先用 `cjk_metrics.py` 量最长的件名与副标签。
- **透明度特例声明**：文件名不以 `example-exploded` 开头时，SVG 根上写 `data-diagram-type="exploded"`，`check.py` 才会放行左面的 `ink @ 0.07` 与焦点件细节描边的 `accent @ 0.72`。
- **诚实数据**：部件的占地轮廓、厚度、层号与间隙由同一套声明推算再投影复核；手摆坐标、用 transform 顶替几何、或部件声明与绘制不一致，都是这一类型的谎话。
- **开箱变体**：自上而下即开箱顺序（盒盖 → 产品与线材 → 内衬 → 盒体）；内衬切口的形状应与产品外形一一对应。
