# Agent Note: 对齐节点访问日志与用户访问审计

Status: implemented

## Problem

ClickHouse 的访问日志只保存毫秒，用户访问审计只保存秒，查询时还会丢掉参数的小数部分。PostgreSQL 的请求耗时和 TCP RTT 使用 `INTEGER`，无法写入应用支持的完整 `uint32` 范围。

## Decision

PostgreSQL 原地扩大两列，SQLite 的整数列已覆盖该范围。ClickHouse 先克隆访问日志和用户审计表并核对行数，再以 PostgreSQL 的业务列定义重建两张在线表。新表和访问日志查询使用 UTC 微秒。访问日志物化视图重新接入现有汇总表，其他指标表及小时汇总保留。

## Alternatives considered

全量重建可以统一其他五张表的毫秒精度，但会丢弃仍需保留的指标历史。逐表迁移并回灌旧访问日志需要单独处理历史精度和重复汇总，本次保留独立副本供查询。

## Consequences

旧版写入进程停止后，由一个新版进程完成首次升级。备份留在原数据库中，新表从空表开始。PostgreSQL 扩列期间会锁住受影响的访问日志分区。
