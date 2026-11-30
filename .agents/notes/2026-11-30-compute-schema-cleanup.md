# 未发布 Compute 表结构清理

Compute 初始迁移直接创建副本表。`64c9efe3` 的已上线迁移不涉及 Compute，后续未发布版本的单节点准备表、数据回填和反向映射已删除。OFPD 仍保留从已上线 Pages ZIP 生成 OFPD 的升级路径。
