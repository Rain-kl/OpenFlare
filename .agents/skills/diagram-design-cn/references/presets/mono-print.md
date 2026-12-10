# 灰阶印刷（`mono-print`）

浅档使用灰白纸面，深档使用炭灰纸面。用更重的墨色、线宽和节点形态强调主路径，适合打印、论文配图与 PDF。

- [预设 JSON](../../scripts/skins/mono-print.json) 保存浅深色覆盖和系列色。中文字体栈、无衬线标题、排版与几何规则从[中文版默认样式](../style-guide.md)继承。
- [线上告警分流示例](../../assets/example-preset-mono-print.html)展示图面的浅色档，可在画廊切换深色和讲解档。
- 项目选用该预设时运行 `profiles.py load mono-print --project <项目根>`。已有成品换色时运行 `reskin.py --skin mono-print 图.html -o 新图.html`。

按最终纸张尺寸检查字级和箭头。多系列用灰阶叠加直接标注、线型或标记形状，复印后仍能区分。

档案库优先级、保存和删除行为见[品牌档案](../profiles.md)。
