# Agent Note: Edge 发布、安装与托管更新

Status: implemented

## Problem

Edge 是唯一一个"由控制台远程升级、升级失败必须能自己退回去"的组件。它同时要满足：版本号来自发布标签而不是 Cargo 包版本、Release 列表不能被 Edge 抢占 Latest、安装路径必须稳定（旧 systemd 单元与手动启动命令都指向它）、升级失败要能回退到"先前活动版本"或"最初安装的二进制"。

早期实现让 Edge 与 Server 共用一份 Release 列表并把 Edge 标成 Latest，导致安装脚本与自动更新在匹配版本时选错；安装用"解包到新目录再换符号链接"，旧单元文件指向的路径因此失效。

## Decision

### 版本来源与 Latest 归属

Edge 发行版本由发布工作流从 `edge-v*` 标签解析，通过 `OPENFLARE_EDGE_VERSION` 在编译期注入。Rust 包版本与依赖锁定独立于发行版本，构建始终 `--locked`；未注入发行版本的构建报告 `dev`。

标签推送使用事件关联的提交；手动发布从指定的已有标签检出源码。归档用完整标签，而二进制版本、注册、心跳、HTTP `User-Agent` 与就绪文件用去掉 `edge-v` 前缀的版本。安装器按这一格式核对就绪记录。

Server 与 Edge 共用一份 GitHub 发行列表：Server 工作流校验 `vX.Y.Z` 系列标签、只把正式版标为 Latest；Edge 的正式版与预览版发布**均显式设置 `make_latest: false`**，安装脚本、控制端与自动更新通过发行列表匹配 `edge-v*`。旧工作流曾把 Edge 标为 Latest 时，可用 `gh release edit <Server 正式版标签> --latest` 修正。

### 构建、测试与发布拆分

保留原构建工作流路径以延续 Canary 运行编号；构建产物记录同一次运行的版本、源码提交与发布渠道。构建任务在 `rust:1.95-alpine3.23` 容器中编译静态链接 musl 的双架构二进制（开启 `CARGO_PROFILE_RELEASE_STRIP=symbols`，并通过 `readelf` 断言不含 `INTERP` 与 `(NEEDED)` 动态依赖），避免发布包绑定构建机 glibc 版本。Release 与 Docker 工作流经 `workflow_run` 从同仓库的成功构建下载同一份 `edge-binary-{amd64,arm64}` 产物再分别发布（Docker 工作流通过 `build-contexts: builder=.ci-prebuilt` 注入预编译二进制并恢复可执行位，不再重复编译），两个发布工作流须存在于默认分支。测试按边缘节点相关路径触发，使用独立的调试编译与缓存。

Rust 依赖缓存按目标架构与 Release/测试用途区分；Release 构建使用 `actions/cache/restore` 复用 `.ci-cache/cargo` 与 `.ci-cache/target`（按 `components/edge/Cargo.lock` 与 `.github/workflows/build-release-openflare-edge.yml` 哈希隔离），仅在分支推送缓存未命中时通过 `actions/cache/save` 回写，避免标签构建写入隔离缓存域。默认分支上的依赖与构建配置变更在缓存未命中时填充 Release 缓存，标签与发布构建复用缓存。手动重建沿用已有标签与源码，Docker 发布只更新该版本的镜像标签。

### 单二进制安装

在安装目录内暂存经过校验的程序，通过原子重命名安装到固定入口 `current`；旧版本目录只在替换成功后清理。**保留同一路径**使旧 systemd 单元与手动启动命令继续可用。安装与更新共用安装目录的文件锁。

更新器先校验并暂存新程序，再依次 `systemctl stop` → 原子替换程序 → `systemctl start`；就绪交由 systemd `Type=notify` 管理。启动失败时提取日志并保留已安装程序，后续可重试。锁被占用时立即退出；关闭传给 `systemctl` 的锁文件描述符，避免终端中断后遗留的 `systemctl` 继续持锁。

### 托管更新

控制台复用节点发布与更新接口。Pingora 发布按 `edge-v` 标签与 Linux 产物识别，手动请求固定到具体版本。节点通过协议能力声明是否支持托管更新。心跳从数据库读管理设置，避免令牌认证缓存随心跳续期后继续提供旧设置。版本就绪确认按当前请求的 tag 条件更新，保留并发写入的新请求。

systemd 始终从管理员安装的二进制启动。非 root 服务进程在状态目录内暂存通过 SHA-256、版本与协议验证的文件；下一次启动只试运行一次，控制端心跳、监听与配置就绪后提交为活动版本，失败时回到先前活动版本或最初安装的二进制。安装脚本手动替换入口时清理远程更新槽位，使手动指定版本生效。

检查和下载在心跳循环之外运行。手动请求固定标签，优先于自动检查，主控版本变化不会打断手动下载。心跳返回 `server_version`。Docker Canary 的版本名固定为 `canary`，因此 `canary` 和 `dev` 构建还返回可用的 `server_build_time`。正式版主控对应正式渠道，预发布版和开发构建对应预览渠道。旧主控省略版本时沿用正式渠道。

启用自动更新时，Edge 在检查成功后将仓库和主控版本信息写入 `edge-update-check.json`。相同计划按文件修改时间续算 6 小时间隔，仓库或版本变化立即检查。失败沿用退避重试，试运行回退仍保留冷却期。Server 和 Edge 分别发版，主控版本只决定渠道与检查时机，升级目标始终从本机架构的 Edge 发布包中选取，且不能降级。**现有 Linux systemd 节点需先更新到声明此能力的版本**。

### 重装与就绪

节点令牌模式始终读取显式指定的令牌文件；发现令牌模式在已有完整身份时使用磁盘保存的节点令牌，以支持迁移与重启。

控制面同步与就绪检查并行。systemd 就绪同时要求监听端口与通过验证的配置（可来自控制面或本地快照）。启动超时直接结束未就绪进程，安装器可随即回滚。正常停机继续用 Pingora 的优雅退出流程。

### 服务账户与状态文件

Linux 节点服务使用 `openflare` 账户。迁移脚本按原服务所有者转移状态文件并保留令牌；Compute 继续以私有权限创建 Socket。任何改变服务账户的迁移都必须同时转移状态目录属主，否则升级后节点会因为读不到令牌与快照而无法就绪。

### 宿主机 systemd unit 同步

宿主机更新与安装共用服务模板，Edge 从发布包读取已校验的安装脚本；历史发布包未收录脚本校验值时，更新器从发布仓库主分支读当前模板。更新替换脚本生成的主 unit，沿用已安装 unit 的 `ExecStart`，**管理员自定义项放在 systemd drop-in**。停机期间同步服务所需文件的访问权限；Compute 启动失败时恢复二进制、unit 与凭据文件属主。

控制台的 Edge 自更新由服务自身执行，宿主机 root 更新脚本负责写 systemd；两条路径在发布与故障验证时分别检查。

## Alternatives considered

**用符号链接切换版本**。能保留多版本目录，但旧 systemd 单元与手动命令指向的路径会随链接目标变化，且 `systemctl` 记录的 `ExecStart` 可能与实际文件不一致；原子重命名到固定 `current` 让路径恒定。

**仅在主控变更时检查**。能省去周期查询，但 Edge 发布可能晚于主控，也可能独立发版，保留定时检查才能发现这些更新。

**让 Edge 也参与 Latest**。省掉 `make_latest: false`，但 Server 的安装脚本按 Latest 选版本，会被 Edge 覆盖。

**升级直接替换二进制并重启**。最简单，但失败时没有可回退的"先前活动版本"；试运行 + 就绪确认 + 回退三件套是远程升级的必要代价。

**把管理员自定义写进主 unit**。省掉 drop-in 的概念，但每次更新都会覆盖自定义项。

## Consequences

收益：版本号、Latest 归属与安装路径三者解耦，安装脚本与自动更新不会再选错版本；升级失败能回到先前活动版本或初始二进制；宿主机与容器两条更新路径各有明确责任方。

代价：`edge-update-next` → `edge-update-trial` → `edge-update-active` 三个文件构成一次升级的状态机，任何一步中断都会留下待清理的槽位；试运行阶段就绪判定要求心跳、监听与配置同时就绪，网络慢时会把升级拖到超时。

已知边界：`components/edge` 构建与 `runtime_smoke.py` 需要 `cmake`（`libz-ng-sys`），macOS 本地环境缺失时必须到 Linux/CI 跑；托管更新只覆盖 Linux systemd 节点。
