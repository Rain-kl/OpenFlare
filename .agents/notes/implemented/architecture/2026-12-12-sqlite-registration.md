# Agent Note: 静态构建只注册一个 SQLite 实现

Status: implemented

## Problem

原来的 glebarez/go-sqlite 与 CrowdSec 的纯 Go 构建依赖 modernc.org/sqlite，两个包各自在加载时注册名为 sqlite 的 SQL 驱动。即使不打开数据库也会因重复注册而退出。

## Decision

采用 libtnb/sqlite v1.2.2 作为 GORM 方言，复用 modernc.org/sqlite 注册的 sqlite 驱动。此版本未启用 1.3 新增的进程级锁及同步设置。生产与测试统一使用 internal/infra/sqlite.Open。保留文件路径、已有的连接参数和忙等待设置；补上 _time_format=sqlite 以沿用旧库带偏移的时间编码。地址索引函数必须在同一个驱动上注册。

## Alternatives considered

运行时传入现有连接无法阻止包初始化时的重复注册。GORM 官方 SQLite 方言会导入 mattn 的 sqlite3。即使禁用 cgo，静态占位实现也会注册 sqlite3，与 CrowdSec 的纯 Go 别名再次冲突；只交叉编译无法发现，必须冷启动核对。显式关闭 _texttotime、_inttotime 的推断，以免将 CAST 为文本的读取改为日期。

## Consequences

无需修改表或搬迁数据。验证旧程序写入、新程序打开和导出、旧程序重新打开备份；保留 UTC 和非零偏移的微秒值，检查地址索引函数、忙等待、WAL 和完整性。后续不要再从测试包导入另一个注册 sqlite 的驱动。
