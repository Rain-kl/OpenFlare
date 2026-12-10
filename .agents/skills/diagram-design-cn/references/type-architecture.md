# 架构图（Architecture）

**最适合**：系统总览、数据流、集成关系、基础设施拓扑。

## 布局约定
- **构图自由**：按系统真实关系选用「主链路 + 卫星依赖」「分层运行平面」或「核心枢纽 + 周边接入」，不必机械套用单一横向三列。
- 按层级（tier）或信任边界分组：入口 → 核心编排 → 模型与存储；公网 → 内网。
- 主流程保持清晰阅读主线：左→右 或 上→下，选定后整图统一。
- **先画线后画盒**，让 z 序把连线压在组件之下。
- **焦点控制**：1–2 个焦点节点（`accent-tint` 底 + `accent` 描边，可配左侧强调条），主请求链路用 `accent` 线宽 1.5–1.8px；其余节点靠干净的中文排版与轻表面层级区分，**不要给每个盒子左上角都硬贴 `API`/`EXT`/`STORE` 小方框**。
- 分区用极轻表面（`ink @ 0.02` 或 `paper-2`）+ 发丝框（`ink @ 0.10`）表达信任域或运行平面；标签用自然字距的中文 `soft` / `muted`。自明拓扑可省略底部图例。

## 连线样式

**所有非水平 / 垂直的连接必须用圆角正交肘线**——错位节点之间画斜 `<line>` 是硬伤（见 SKILL.md §6 连线硬性规则）。两弯肘线，`r=8`：

```svg
<!-- 右+下：从 (x1,y1) 到 (x2,y2)，mid = (x1+x2)/2 -->
<path d="M x1,y1 H mid-8 Q mid,y1 mid,y1+8 V y2-8 Q mid,y2 mid+8,y2 H x2"
      fill="none" stroke="…" stroke-width="1.2" marker-end="url(#arrow)"/>
```

右+上时翻转纵向符号。只有两端同 x 或同 y 时才用普通 `<line>`。箭头标签放在竖段上：水平居中于 `mid`，垂直落在两个弯角之间。

**纵向连接的端口选择。** 目标明显在源的上方或下方时，从目标的顶边或底边进入。用单弯 L 形路径：从源朝向目标所在列的那条侧边出发，水平走，转一次弯，再垂直进入目标：

```svg
<!-- 目标在源上方：从源右边 (x_right, y_port) 出发，从目标底边 x2 处进入 -->
<path d="M x_right,y_port H x2-8 Q x2,y_port x2,y_port-8 V y_dst"
      fill="none" stroke="…" stroke-width="1.2" marker-end="url(#arrow)"/>
```

每一段都垂直于它出发的那条边离开盒子。绝不要让水平段从顶边或底边出发：它会沿着边框走、被节点填充遮住，箭头看上去像是从角上长出来的。两条这样的连线从同一侧边出发时，把端口错开（primitives-core.md 规则 4），每个端口离角至少 8px，免得落在圆角上。

目标上的左 / 右端口只留给主要沿水平方向走的连接。主要纵向的路径从侧面进节点，看着像箭头扎穿了节点正面，而不是从上方或下方到达。

**虚线路径——同一套路由规则。** 可选、回流、异步、被动的流向用 `stroke-dasharray="4,3"` 和更轻的线宽（`stroke-width="1"`）。正交路由、端口选择、跳线规则与实线**完全一致**——虚线只表达语义权重，不是另一套路由语法。虚线与实线必须相交时，让虚线跳线（按定义它是较次要的那条）。

**分区标签边距。** 分区眉题底部到首个被包含节点顶部留 ≥16px。分区矩形要高到能容下这段表头间距（分区 `y` = 节点顶 − 32；标签遮罩 `y` = 分区 y + 4）。

## 交叉连线——跳线

两条正交连线必须相交时，在交点处给**较次要**的那条加一个小弧（跳线）。较重要的那条不间断地画完。

```svg
<!-- 位于 y 的水平线在 x=cx 处跳过一条竖线 -->
<path d="M x1,y H cx-8 a 8,8 0 0,1 16,0 H x2"
      fill="none" stroke="…" stroke-width="1.2" marker-end="url(#arrow)"/>
```

`a 8,8 0 0,1 16,0` 是 SVG 弧：rx=ry=8、large-arc=0、sweep=1（视觉上向上拱）、向右前进 16px——在交点上方拱出半径 8px 的半圆。竖线跳过横线时，在竖线段上用 `a 8,8 0 0,0 0,16`。

挑哪条跳：语义更次要的（被动、辅助、回写），或线宽更轻的（虚线、muted）。绝不两条都跳。

## 分区分组

同一层级或信任边界的 2 个以上节点用分区矩形圈起来——分区画在连线和节点**之前**（z 序：背景 → 分区 → 连线 → 节点）：

```svg
<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="8"
      fill="{ink @ 0.02}" stroke="{ink @ 0.10}" stroke-width="0.8"/>
<rect x="{label_x}" y="{y+4}" width="{label_w}" height="14" rx="2" fill="{paper}"/>
<text x="{label_cx}" y="{y+14}" fill="{soft}" font-size="10"
      font-family="'Noto Sans SC', 'PingFang SC', 'Microsoft YaHei', sans-serif"
      text-anchor="middle" letter-spacing="0.1em">生产环境</text>
```

规则：
- 首个被包含节点上方留 12–16px——眉题就住在这段边距里。
- 分区填充：`ink @ 0.02`（2% 的 ink 淡染）。再深就会和节点填充抢戏。
- **分区标签用 `soft`，绝不用带透明度的 ink。** 分区眉题是边界标签，而 `soft` 正是 [`style-guide.md`](style-guide.md) 中的边界标签角色。`ink @ 0.40` 这类透明度在每种 `paper` 上合成出的颜色都不同；在浅暖色纸面上对比度会掉到约 2.2:1，7px 时根本读不出来。角色色在任何皮肤下都自带对比度保证。
- 每张图最多 3 个**平铺**分区。再多就读成泳道图了（改用泳道类型）。下文「嵌套范围」里的管理范围和流量范围不受此上限约束——它们是嵌套的，上限针对的是同一层级的兄弟流量范围。
- 深色版：角色随皮肤反转，不需要手动换色。`ink`、`soft`、`paper` 取 [`style-guide.md`](style-guide.md) 的深色列；透明度保持不变。

## 嵌套范围（Containment）

当**网络层级本身承载含义**时用这一节——读者必须看出什么位于哪个范围之内，而压平成一个分区标签（`VNET · SNET-APP`）会在层级上说谎。连线仍按架构图；嵌套几何取自嵌套图（Nested）：一致的内缩、每层一个眉题、填充向内逐级加深。这是架构图的变体，不是新类型，也不是某个云厂商专属的语法。

两种范围，绝不可互换：

| 种类 | 含义 | 形状 | `data-scope-kind` |
|---|---|---|---|
| **管理范围（Administrative）** | 计费、权限、生命周期。不承载流量。 | 水平**横带**——全宽的包含矩形，带 24px 表头 | `admin` |
| **流量范围（Traffic）** | 没有显式规则时数据包不能跨越的边界。 | **盒子**——即现有的分区矩形（`rx=8`） | `traffic` |

与厂商无关的元数据（不带厂商前缀）：

- 根 `<svg>` 上写 `data-grammar="architecture-containment"`——没有它的文件就是普通架构图，本契约不适用。
- 每个范围的边界矩形（`data-role="bounds"`）上写 `data-scope-id` + `data-scope-kind`。无论范围还是节点，边界一律是 `<rect>`。
- 每个嵌套范围和每个节点写 `data-parent`，指向最内层的包含它的 `data-scope-id`。只有不被任何范围包含的最外层范围可以省略。
- 节点：`data-node-id`，`data-kind` 取 `compute`（流量范围内的工作负载）、`endpoint`（流量范围内的私有端点）或 `managed`（归属于管理范围的 PaaS）。
- `endpoint` 带 `data-target`，指向它所连接的 `managed` 节点。
- 对等互联（peering）路径带 `data-peering`、`data-from`、`data-to`，指向它连接的两个流量范围。

**PaaS 摆放（规范性）。** 托管服务绝不放在流量范围里。它位于拥有它的管理横带内。住在子网里的是它的私有端点。把数据库画进子网，等于告诉读者它受那个子网的安全规则保护，而事实并非如此。上游仓库的 `scripts/verify-architecture-containment.py` 会让以下情况失败：`managed` 节点的边界落在任何 `traffic` 范围内；`endpoint` 不在任何流量范围内。

**兄弟轴向。** 同一层级的兄弟流量范围共用一条轴。紧挨管理横带之下时，由父级的宽高比决定：宽大于高（或正方形）→ 一行，共用同一 `y`；高大于宽 → 一列，共用同一 `x`。嵌套的子级取垂直方向：位于一行中的流量范围，其内部兄弟排成一列，它们自己的子级又排成一行。同一层级不要混用轴向。

**预算**（收紧架构图平铺 3 分区的上限；见 `layout-budget.md`）：≤2 条管理横带、≤4 个流量范围、≤8 个节点、2 个 accent 元素。超出时按订阅拆图。

**范围就地绘制。** 包含关系从每个边界矩形自身的 `x`、`y`、`width`、`height` 读取。不要在该元素或其外层任何分组上，用 `transform` 属性、会移动位置的内联样式（`transform`、`translate`、`x`、`y`、`position`、`margin` 等）、嵌套 `<svg>`、`<style>` 规则或动画来定位范围或节点。校验器对上述每一种都报错。它不解析外部样式表或脚本，所以嵌套几何也不要放进这两处。

`scripts/verify-architecture-containment.py` 检查：ID 唯一、最内层父级可解析、几何包含、`<rect>` 边界、管理横带与流量盒子的形状差异（按渲染结果解析 `stroke-dasharray`，`none` 或全零的虚线视为实线）、PaaS 摆放、端点目标、兄弟轴向、声明的对等互联，以及上面的「几何不得移动」规则。没有 `data-grammar="architecture-containment"` 的文件会被跳过。该脚本属于上游仓库的维护者工具，不随本技能分发；安装版用 `scripts/check.py` 跑通用质量门，嵌套契约按本节逐条人工核对。

## 反模式
- 每个盒子都用焦点色（「这个也重要」）——层级崩塌。
- 语境已经说明方向时还画双向箭头。
- 图例飘在绘图区里。
- 把两层嵌套压成一个分区眉题（`VNET · SNET-APP`）——层级本身就是要表达的主张。
- 把托管 PaaS 盒子画进子网或 VPC——只有它的私有端点属于那里。
- 只靠颜色区分管理横带和流量盒子——形状必须不同，灰度打印时也要分得清。

## 示例
- [`assets/example-architecture.html`](../assets/example-architecture.html) — 标准浅色
- [`assets/example-architecture-dark.html`](../assets/example-architecture-dark.html) — 深色版
- [`assets/example-architecture-full.html`](../assets/example-architecture-full.html) — 讲解版
- [`assets/example-architecture-containment.html`](../assets/example-architecture-containment.html) — 管理 / 流量范围嵌套，浅色
- [`assets/example-architecture-containment-dark.html`](../assets/example-architecture-containment-dark.html) — 管理 / 流量范围嵌套，深色版
- [`assets/example-architecture-containment-full.html`](../assets/example-architecture-containment-full.html) — 管理 / 流量范围嵌套，讲解版

## 中文补充

- **箭头标签**：标签压在 `paper` 遮罩上，与连线保持 6–10px 净空。中文标签用 sans 10–12px、自然字距（`0`）；纯拉丁技术串（`HTTPS`、`gRPC`）用 mono 8–9px、0.06em。
- **分区标签**：中文眉题（「生产集群 · 核心编排层」「私有云核心域」）用 sans 11px / 500、`soft` 或 `muted`，自然字距、不大写；纯拉丁缩写（`PROD`、`VPC`）才用 mono 7–8px 大写。
- **节点**：填充与描边参考 `style-guide.md` 节点表，按《中文图表视觉设计契约》以**中文排版与表面层级**为主角（`paper` 底衬 → 样式盒 `rx=8` → 名称 → 副标）；**不要机械给每个盒子左上角贴微型方框短码，也不再使用右下角 32px 半透明数字水印**。含汉字的文字 ≥10px，名称两端各留 ≥12–16px。复杂系统可按 [layout-budget.md](layout-budget.md) 的三档复杂度弹性分组，不必机械截断在 9 个节点。
- **嵌套范围的中文标签**：范围眉题写成「订阅 · 生产」「虚拟网络 · 应用子网」这类单层名称，每层一个，不要把两层拼进同一个眉题。
- **前后对比**：一次改造的「改造前 / 改造后 + 变更台账」用架构变更对比（[`type-architecture-delta.md`](type-architecture-delta.md)），不要把两张架构图随手并排。
