# 轴测平面图（Axonometric plan）

**最适合**：一层楼或一个场地，从上方斜着看，连同立在上面的东西。办公楼层的房间与家具、校园的楼与路、仓库的分区、门店布局。读者需要在一个视图里同时看到房间或建筑之间的关系、以及它们如何被使用时用它。

**不是这个类型：**

- 一个物体的部件沿轴拉开 → **爆炸轴测图**（`type-exploded.md`）。平面图只有一块板，没有东西被炸开。
- 只有包含关系、没有地理位置 → **嵌套图**（`type-nested.md`）。
- 软件运行在哪里 → **部署图**（`type-deployment.md`）。
- 房间与容量的清单 → 表格。

## 投影

与爆炸轴测图相同的 2:1 正二测投影，出自同一个函数：

```python
def iso(x, y, z, ox, oy):
    """模型点 → SVG 点。(ox, oy) 是模型 (0, 0, 0) 落下的位置。"""
    return ox + x - y, oy + (x + y) / 2 - z
```

每个元素都是立在板上的圆角棱柱：墙、家具、建筑 `r = 0`，树冠 `r = w / 2`。圆角椭圆和各面矩阵见 `type-exploded.md` 的「投影」一节；上游仓库的 `scripts/build-axonometric-plan-examples.py` 用同一组辅助函数生成全部随附示例。

## 布局约定

- **板**：一块楼板（6 单位）或一块场地（8 单位，小圆角）。所有东西都立在它上面，没有东西伸出板边。
- **墙**：厚 6 单位，切到桌面高度（约 22 单位），这样没有墙会挡住房间。门是墙上的缺口。墙与墙相接不重叠：让一面墙贯穿交点，另一面止于它的面。
- **家具与建筑**：板上的盒子，使用统一的面明暗（`type-exploded.md` 的「面与线」一节）。高度彼此成比例。两个占地轮廓绝不重叠。
- **平面标记**：道路、小径、地面淡染作为无厚度的平面填充（`ink` 0.07）贴在板的顶面上（0.07 是本类型登记的 α 特例）。道路可以画一条虚线中线（`ink` 0.30，`6,5`；中文版 α 梯子没有上游的 0.25 档）。
- **货架**：高货架是 `rack` 类盒子，使用统一明暗，每 14 单位一条层板线、每 30 单位一根立柱。货架排沿 x 方向排列，让读者看到受光面和排间通道。
- **树**：短树干上、离地 8 单位的树冠圆柱，树冠顶面浅色版用 `rule-solid`（上游角色；本项目令牌表没有这一槽，用 `soft` 代替）、深色版用 `soft`。树只是绿化，画小一点，避开所有占地轮廓。
- **绘制顺序**：先画板，再画平面标记，再从后往前画每个盒子。用拓扑排序：当 A 完全位于 B 后方（`A.x1 <= B.x0` 或 `A.y1 <= B.y0`）且两者屏幕轮廓重叠时，A 先于 B 绘制。简单按 `x + y` 排序在长墙上会出错。
- **画框**：画布宽 1000，板居中。viewBox 高度随板和最高的盒子决定，另加 48px 顶边距。

### 标签

- 房间和建筑用水平标签命名：名称用 `node-name` 角色（600，12px），下方副标签用 `sublabel` 角色（8px），底衬为不透明的 `paper` 加一条 `rule` 发丝描边，高 32px，宽度向上取整到 4 的倍数。
- 房间标签放在房间内的空地上。建筑标签放在屋顶上。标签在所有盒子之后绘制，墙永远切不到它。
- 标签之间绝不重叠。先把标签挪到空地上，再考虑缩短名称。
- 每个名称一两个词。不用引线，不用编号图例。

### 焦点元素

一个房间或一栋建筑使用 accent 焦点色。焦点房间：地板上一层 `accent` 淡染，标签用 accent；焦点建筑：各面使用 accent 明暗梯度，标签用 accent。焦点房间里的家具保持中性色，让 accent 只标记一件事。

## 可选动效

分期建设的场地可以用 `assets/template-motion.html` 中锁定的控制器、以 `reveal` 模式按期显现建筑。每栋建筑和它的标签构成一个 `data-motion-item`，`data-step` 为其期数，每步最多两个。建筑下落 16px 就位并淡入，在 `animation.md` 规定的 24px 上限之内。

楼层平面也可以同样按分区显现。给每个分区的家具一个 `step`，生成器把每一期画成一组连续的盒子（在深度排序中把一期收缩成一个节点，因此若某一期必须画在一面静态墙的两侧，构建就会失败），再在所有盒子之后加一组该期的房间标签。每期两个动效项，符合每步两个的上限。墙和未分期的房间保持静态。静态、无 JavaScript、减少动效、打印和导出状态都显示建成后的完整场地。

## 元数据契约

上游仓库的 `scripts/verify-axonometric-plan.py` 根据每个元素的声明重新投影它：

- 整图：一个 `<g data-axo-plan data-origin="ox oy">`。
- 板：一个 `<g data-plate data-rect="x0 y0 x1 y1 r" data-z="0" data-t="t">`。
- 每个盒子：一个 `<g data-box>`，带 `data-rect`、`data-z`（板顶，树冠则再高 8）、`data-h`、`data-kind`（`wall`、`furniture`、`building`、`tree`、`rack`），建筑另带 `data-name`。它的第一条路径是 `data-role="silhouette"`。
- 每个房间：一个 `<g data-room data-name data-rect>`。
- 每个标签：一个 `<g data-role="tag" data-name data-at="x y z">`，含一个底衬 `<rect>` 和一个 `<text data-role="name">`。文字的完整内容（包括内联 `<tspan>` 子孙）必须与标签的 `data-name` 一致。该点位于它所命名的房间内的板顶，或建筑的屋顶上。
- 焦点房间或建筑带 `data-focal`。

轮廓校验在现有的绝对 M/L/A/Z 路径契约内，接受带符号的小数和科学计数法坐标。每个操作数都必须是有限数；投影顶点、圆角半径和弧标志仍会检查。这并没有引入相对路径命令。

该脚本是上游维护者工具，不随本技能分发；安装版用 `scripts/check.py` 跑通用质量门，元数据按本节核对。

## 反模式

- 满高的墙挡住后面的房间。
- 盒子在板上互相重叠，或盒子悬出板边。
- 只按 `x + y` 绘制，导致长墙盖住它前面的家具。
- 标签倾斜贴在地面上、标签互相重叠，或图下方放编号图例。
- 焦点房间和它里面的家具同时用 accent。
- 板或盒子上用渐变、阴影或发光。

## 示例

- [`assets/example-axonometric-plan.html`](../assets/example-axonometric-plan.html)：办公楼层，标准浅色
- [`assets/example-axonometric-plan-dark.html`](../assets/example-axonometric-plan-dark.html)：办公楼层，深色版
- [`assets/example-axonometric-plan-full.html`](../assets/example-axonometric-plan-full.html)：办公楼层，讲解版
- [`assets/example-axonometric-plan-campus.html`](../assets/example-axonometric-plan-campus.html)、[`-dark`](../assets/example-axonometric-plan-campus-dark.html)、[`-full`](../assets/example-axonometric-plan-campus-full.html)：校园场地规划，有道路、树和按期数标注的建筑
- [`assets/example-axonometric-plan-coffee-shop.html`](../assets/example-axonometric-plan-coffee-shop.html)、[`-dark`](../assets/example-axonometric-plan-coffee-shop-dark.html)、[`-full`](../assets/example-axonometric-plan-coffee-shop-full.html)：咖啡店，有入口与排队隔离柱、咖啡吧台、圆桌、后厨和卫生间
- [`assets/example-axonometric-plan-warehouse.html`](../assets/example-axonometric-plan-warehouse.html)、[`-dark`](../assets/example-axonometric-plan-warehouse-dark.html)、[`-full`](../assets/example-axonometric-plan-warehouse-full.html)：履约仓库楼层，有装卸门、高货架、拣货区、打包台和发货月台
- [`assets/example-axonometric-plan-campus-animated.html`](../assets/example-axonometric-plan-campus-animated.html)：校园按期建成
- [`assets/example-axonometric-plan-coffee-shop-animated.html`](../assets/example-axonometric-plan-coffee-shop-animated.html)、[`assets/example-axonometric-plan-warehouse-animated.html`](../assets/example-axonometric-plan-warehouse-animated.html)：每层楼按分区分三期显现

## 中文补充

- **标签字号**：房名用 sans 600 12px；副标签含汉字时 ≥10px（标签高度相应放到 36px），纯拉丁技术副题（`12 SEATS`）才用 mono 8–9px。标签宽度先用 `cjk_metrics.py` 量，左右各留 ≥12px，再向上取整到 4 的倍数。
- **房间数 4–7**：家具按房间配（工位岛、会议桌、储物柜），不摆满——要给标签留空地。超过 7 个房间时并入「其他区」。
- **期数写进副标签**：校园分期时把「一期 / 二期 / 三期」写进标签副题，分期语义靠文字而非颜色。焦点建筑整栋体染 accent（顶 / 左 / 右三级淡染），因为高体量棱柱会盖住自己的占地轮廓，地板染色看不见。
- **透明度特例**：受光左面与地面淡染的 `ink @ 0.07`、焦点件细节描边的 `accent @ 0.72` 是本类型登记的 α 特例。文件名不以 `example-axonometric-plan` 开头时，SVG 根上写 `data-diagram-type="axonometric-plan"`，`check.py` 才会放行这两档。
- **窄屏**：画布 1000 宽，窄屏靠容器横向滚动（SVG `min-width` 约 900），不缩字号。
- **诚实数据**：房间分隔、相对位置、建筑期数取自真实对象；工位数、席数、尺寸可以示意，但要在讲解版的说明卡片里直说。墙高是渲染惯例，不编码数据。
