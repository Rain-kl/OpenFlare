# Agent Note: Edge 生命周期冒烟的时序竞态

Status: implemented

## Problem

`components/edge/tests/runtime_smoke.py` 在 HTTP/3 分支上出现两次失败：`upstream_alpn == "h1"` 在 3 秒后未更新；`edge-update-active` 与当前 `ready.json` PID 在共享的 12 秒期限内未出现。

两次失败都不证明 QUIC 回归，但"测试偶尔红"会让整条链路失去可信度。要判断是产品缺陷还是夹具缺陷，必须先把每个断言依赖的时序搞清楚。

## Decision

逐个定位，只改夹具，不动运行时：

**升级就绪时间不可控**。分阶段更新先启动原 Edge 二进制，把 `edge-update-next` 改名为 `edge-update-trial`，再 `exec` 候选。两条启动路径都会通过独立的 HTTP provider 初始化公网 IP（`src/control/node_ip.rs` 每请求 3 秒超时）；候选只有在控制面心跳成功、监听就绪、systemd 通知之后才确认 `edge-update-active`。夹具刻意让心跳响应等到控制器 WebSocket 连接后才回。隔离复现中，真实 Edge 在发起测试启动后约 **11 秒**才到 `edge-update-active`，接近原先唯一的 12 秒期限。结论：**依赖网络与时间，证据不足以归因到某个 provider 或真实更新缺陷**。夹具改为分三步有界检查：试运行/活动文件转换、控制 WebSocket 连接、候选的 active/ready PID；`server.wait_for_control_ws` 在 `finally` 中始终重置。

**策略变更靠 WebSocket 唤醒，不能靠周期心跳兜底**。性能策略变更经 `config_changed` WebSocket 事件、心跳、`LivePolicy::reconcile` 与落盘 `performance-policy.json` 异步生效。控制器原心跳间隔 10,000 ms。插桩运行显示正常的异步更新可能超过旧的 3 秒断言；六次交替 `h1`/`h2h1` 转换在隔离的真实 Edge 夹具上通过。**"8 秒短于 10 秒间隔"不能证明 WebSocket 唤醒被投递**——周期定时器可能本来就要到期。夹具改为把周期心跳设为 300,000 ms，这样每次 `config_changed` 必须在独立的 8 秒界内送达，不能依赖周期兜底。

**"没有重复应用"的断言不能靠心跳计数**。检查无效站点快照的终态拒绝时，原检查要求 12 秒内四次自发心跳，而契约其实是"没有 `force` 时不重复应用"。夹具改为连发五次非强制 `config_changed`，各自等待对应心跳。但心跳是在控制器发出响应**之前**记录的，所以**即使记录到第五次心跳，也不证明前四次 `SiteSync` 协调已完成**（响应可能失败）。不变的 `pulls` 与 `failed_attempts` 断言检查的是"模拟周期没有触发意外的拉取或重试"，**不构成显式的协调完成确认**。显式 `force=True` 分支继续验证授权的第二次尝试。

## Alternatives considered

**调大超时让测试稳定**。最省事，但会把真实回归也一起掩盖；分步有界检查让每个阶段失败时能定位到具体环节。

**给 Edge 增加"协调完成"信号以便断言**。能建立更强的确认语义，但会为了测试给生产代码加一个只有测试使用的通道；本批只记录"现有夹具不暴露该信号"这一事实。

**删除这些断言**。会让升级与策略下发失去端到端覆盖；改为"断言可观测的完成状态"而不是"断言时间窗口内的心跳次数"。

## Consequences

收益：观察到的测试竞态被限制住；每次失败能定位到"试运行未转换""WebSocket 未连上""ready PID 未更新"之一，而不是笼统的超时。

代价：夹具用 300,000 ms 周期心跳来隔离 WebSocket 唤醒路径，这意味着**它不再覆盖"周期兜底也能收敛"这条路径**；`pulls` / `failed_attempts` 断言的语义比名字听起来弱。

已知边界：**两次连续完整通过不证明所有无关夹具都无竞态**。另有一次探索性运行出现独立的 Pages/OFPD 响应时序失败，不由本改动解决；要建立更强的确认语义，需要 Edge 侧的正向协调完成信号，当前夹具不暴露该信号。
