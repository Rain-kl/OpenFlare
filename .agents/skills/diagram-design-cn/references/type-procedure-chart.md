# 办事流程图（Procedure chart）

**最适合**：记录行政或业务手续中，谁经手哪份单据、何时核验、在哪里等待、交给谁以及如何归档。可用于报销、申请审批、档案流转等。符号沿用 AFMAN 38-102（2024-07-05）§11.3 与图 11.4。

- 条件分支用[流程图](type-flowchart.md)。办事流程图的菱形表示核验，流程图的菱形表示判断。
- 只需标明每步职责时用[泳道图](type-swimlane.md)。
- 系统参与者交接数据时用[过程图](type-process.md)或[时序图](type-sequence.md)。
- 同时描述客户可见阶段和后台工作时用[服务蓝图](type-service-blueprint.md)。

从文字编写办事流程图。先按 §11.3.4 写清每一步由谁办理、在哪里办理、每份单据发生了什么，再绘制图表。

## 布局约定

- **每行一步**。从左上开始，由上往下读。步骤编号放在左侧等宽编号栏。同一步的符号共享行中心线。
- **左侧只设一列人员**。写人员动作，如「核对票据和报销单」。用 `data-proc-role` 记录角色，并在动作下印出角色名。
- **每个单位独占一列**。单位可以是科室或团队。单据符号放在当前持有者的列中，写单据发生过的变化，如「报销单已审核」。
- **每份单据一条轨道**。单据在每一列保持固定的水平偏移。为活动和交接分配稳定 ID。同列相邻活动用无箭头竖线连接，顺序由行序表达。
- **交接带标签**。单据换列时，从转交符号引出带箭头的正交路径，在线上方 8px 标 `<ID> <交出方> → <接收方>`。交出行还应有对应的人员转交动作。涉及单据的行上，人员角色应与声明及至少一个持有者列匹配。
- **按需记录时间与距离**。处理时间写在单据符号后，移动距离写在转交动作旁。页眉印上流程 ID、制图日期、记录者。声明任一步耗时或总耗时后，单列 `charted time <时长>`，汇总所有已声明步骤，显式零时长写 `0 min`。该字段与相邻字段用 `·` 分隔。
- **行下方列单据**。每份单据一行，写 ID、名称、份数、来源和最终去向。
- **突出一个关键步骤**。通常选最长等待。最多两处焦点色，分别用于符号和时间标签。

### 符号（图 11.4）

用形状表达含义。单据列的符号放在 20×20 框内，人员列用 24×24。

| 标识 | 形状 | 轨道 | 含义 |
|---|---|---|---|
| `origination` | 方形 | 单据 | 创建单据 |
| `operation` | 圆形 | 两者 | 操作单据或执行步骤 |
| `move` | 下箭头 | 两者 | 转交单据或移动位置 |
| `delay` | D 形 | 单据 | 单据处于等待状态 |
| `file` | 倒三角 | 单据 | 正式归档 |
| `inspection` | 菱形 | 两者 | 核验 |
| `information-take-off` | 轨道上的 `>` | 单据 | 将信息转录到另一份单据（`data-proc-target-artifact`） |
| `destroy` | 横跨轨道的 X | 单据 | 销毁 |
| `gap` | 沙漏 | 单据 | 略过本图无关的活动 |
| `cross-over` | 轨道上的跳线 | 单据 | 两条轨道跨越 |
| `item-change` | 横跨轨道的两道短线 | 单据 | 单据含义发生变化 |

人员轨道限用 `operation`、`inspection`、`move`。

```svg
<g data-proc-symbol="inspection" data-proc-track="paperwork"
   data-block-id="EXP-001-07" data-block-parent="EXP-001" data-block-name="报销单已审核"
   data-proc-step="4" data-proc-at="564 334" data-proc-column="approver"
   data-proc-artifact="EXP-001-A1" data-proc-elapsed-min="10">
  <polygon data-role="mark" points="564,324 574,334 564,344 554,334"
           fill="#ffffff" stroke="#525866" stroke-width="1.2"/>
  <text data-proc-label="comment" x="584" y="335" font-size="10"
        font-family="'Noto Sans SC', 'PingFang SC', 'Microsoft YaHei', sans-serif">报销单已审核</text>
  <text x="584" y="347"><tspan data-proc-label="meta">EXP-001-07 · 10 min</tspan></text>
</g>

<path data-proc-connector="handoff" data-proc-connector-id="EXP-H1"
      data-from="EXP-001-04" data-to="EXP-001-05" data-proc-artifact="EXP-001-A1"
      d="M 324,208 V 224 Q 324,232 332,232 H 556 Q 564,232 564,240 V 256"
      fill="none" stroke="#525866" stroke-width="1.2" marker-end="url(#arrow)"/>
```

## 机器可读契约

只放一个 `<svg data-diagram="procedure-chart">`。在仓库根目录运行 `python3 upstream/scripts/verify-procedure-chart.py <图.html>` 校验声明与图形是否一致。

- **列**。每列用 `<rect>` 声明 `data-proc-column`（`personnel` 或 `element`）、`data-proc-column-id` 和 `data-proc-column-label`。人员列唯一且在最左。流程根节点声明 `data-proc-date` 和 `data-proc-analyst`，可选 `data-proc-elapsed-total-min`。
- **注册表**。流程根节点（`data-proc-kind="procedure"`）、单据（`data-proc-kind="artifact"`）和活动各有 `data-block-id`、`data-block-name`，非根节点另有 `data-block-parent`。参见[可追溯模块分解](semantic-patterns.md)与[办事流程图的注册表](export-registry.md)。插入步骤时保留已有 ID 与含义的对应关系。
- **活动**。声明 `data-proc-symbol`、`data-proc-track`、`data-proc-step`、`data-proc-at="x y"`（符号中心）。人员活动加 `data-proc-role`（单位列 ID），单据活动加 `data-proc-column`、`data-proc-artifact`。单据可加 `data-proc-elapsed-min`，转交可加 `data-proc-distance-m`，转录必须加 `data-proc-target-artifact`。用 `data-role="mark"` 画符号，用 `data-proc-label="comment"` 原样显示 `data-block-name`，用 `data-proc-label="meta"` 显示 ID、耗时和距离。
- **单据**。声明 `data-proc-copies`、`data-proc-source`（单位列 ID）、`data-proc-disposition`（`file`、`destroy` 或 `move`）。创建符号出现时，只能作为该单据的首个活动，列须与来源一致。销毁结束轨道，最终去向与最后一个活动符号一致。同列的不同单据不得共用重叠轨道。
- **连线**。独立登记，用 `data-proc-connector-id` 标识。用 `<line data-proc-connector="flow">` 连接同列同轨的相邻符号，用 `<path data-proc-connector="handoff">` 做交接。声明 `data-from`、`data-to`，交接另声明 `data-proc-artifact`。可在单据的同列连线上声明同一单据 ID，人员连线省略该属性。交接标签用 `<g data-proc-label-for="<connector id>">`。转录线连到当前行或下一行的目标单据活动，源活动显示 `To <目标 ID>`。交接与转录的 `marker-end` 指向本地且确实绘制的箭头。
- **图例**。每项用 `<g data-proc-legend="<symbol>" data-proc-at="x y">`，包含标记与图 11.4 英文名称。中文释义可放在组旁。覆盖已用符号，菱形图例写 `Inspection`。
- **示意记录（可选）**。`<g data-role="trace" data-proc-illustrative="true">` 包含按步骤排列的事件，声明 `data-proc-trace-id` 和 `data-proc-trace-of="<活动 ID>"`，并带可见的 `Illustrative` 说明。示意记录省略 `data-block-*`。

校验器核对形状、轨道、ID 引用、列与行位置、交接端点、去向、时间、图例和示意顺序。图例、去向、时间等字段中，上游逐字校对的固定英文短语应照示例保留。最后用浏览器确认标签可读、符号和连线清楚。上游示例由 `upstream/scripts/build-procedure-chart-examples.py` 的模型生成，中文版产物由仓库的覆盖层构建。

## 预算

最多 12 步，1 个人员列与 4 个单位列，3 份单据、24 个活动、6 次交接、2 个焦点元素。该类型用这里的活动与交接预算替代通用节点和箭头上限，见[各类型预算](layout-budget.md)。更长的流程按办理阶段拆图，在前一张图的最终去向里标明下一张图的第一步。

## 反模式

- 将菱形用作判断，或在图例里并列判断与核验。
- 人员动作与单据符号混在同一列，或每个人各设一列。
- 单据直接跨列，缺少转交符号或交接标签。
- 用一条长线代替等待符号。
- 用颜色作为区分符号的唯一依据。
- 把虚构办理记录写成实测。真实耗时放在 `data-proc-elapsed-min`，并在文字说明中列出来源。

## 示例

- [标准版](../assets/example-procedure-chart.html)展示一张虚构报销单的流转。
- [深色版](../assets/example-procedure-chart-dark.html)沿用相同的 ID、步骤和坐标。
- [讲解版](../assets/example-procedure-chart-full.html)包含完整符号图例和一组示意记录。
