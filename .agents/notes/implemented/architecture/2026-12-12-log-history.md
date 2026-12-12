# Agent Note: 保留历史的日志升级

Status: implemented

## Problem

[前一版迁移](2026-12-11-log-schema-parity.md)只保留离线明细。回放明细会再次触发访问小时计数，无法恢复已过期明细对应的小时。

## Decision

ClickHouse 的排序键不能直接改时间类型。停止写入后克隆备份，断开增量视图，用 REPLACE TABLE AS SELECT 逐表转换和发布，核对行数后重接。新版本独立迁移[访问小时](2026-12-11-access-hour-authority.md)。SQLite 在首次汇总前按主键分页，把旧时区偏移转换成 UTC，保留原始小数秒。新记录统一截到微秒。

日志库 202612120030 原地增列，保留已发布的访问日志、原主键与小时汇总。`request_id` 是请求标识，`id` 继续用于分页和迁移。已存数据使用空串或零表示未知；不按域名、IP 或耗时反推。写入、查询及切库导出的 ClickHouse 列序由 `NodeAccessLog.InsertColumns` 统一指定，接收方不对来自历史库的标识重新生成。

## Alternatives considered

逐条触发器让关系库重复实现分桶和错误判定。Go 对每批访问按键合并，排序后在明细事务里批量累加。ClickHouse 仍需依赖增量视图关联写入，避免明细成功而第二次写入失败。

## Consequences

升级前停止所有旧写入者和清理任务，预留备份及新表空间。ClickHouse 只保证单表原子替换。失败时继续停写并重试。已执行旧版 0100 的实例保留原备份，不自动合并可能已过期或主动删除的记录。
