# Pages 静态托管

上传预构建的静态产物包，由 Edge 提供静态托管、SPA 路由回退、同域 API 反代和版本回滚。

## 1. 创建项目

1. 进入 **Pages** 点击 **创建项目**，填写名称与唯一标识（slug）。
2. 设置 **入口文件**（默认 `index.html`）与 **RootDir**（如 `dist/`；静态文件位于包根目录则留空）。
3. 按需开启 SPA 回退或 API 反向代理后保存。

## 2. 选择部署来源

三种来源可随时切换，切换不会删除已生效或历史部署版本：

| 来源 | 支持方式与限制 |
| :--- | :--- |
| 手动上传 | 上传 `zip`、`tar.gz`/`tgz`、`tar.xz`/`txz`、`tar.bz2`/`tbz2`、`tar` 或 `7z` 产物包生成不可变候选版本，并在历史记录中激活上线 |
| Remote URL | 配置 HTTP(S) 下载地址并选择安全策略：`public`（默认拦截内网/回环/重绑定/自签 TLS）或 `trusted_internal`（需风险确认）；仅支持手动 **同步并发布** |
| GitHub Release | 仅支持公开仓库，指定仓库 URL、资产文件名（区分大小写，默认 `dist.zip`）及模式：`Latest Release` 支持 `5–1440` 分钟定时检测（默认关闭自动更新）；`Fixed Tag` 仅支持手动检查与发布；已有 Tag 替换产物后会进入 **待确认** 状态 |

![配置 Pages GitHub Release 部署来源](../assets/images/pages-deployment-source.png)

> 压缩包上限由 `pages_max_package_size_mb`（默认 `100 MiB`，范围 `1–2048 MiB`）限制；解压单文件与总大小上限为 `4x`（至少 `100 MiB`），最多 `1,000` 个常规文件，拒绝符号链接、硬链接与 `..` 路径穿越。

## 3. 配置 SPA 回退与 API 反代

在创建页或项目 **设置** 页中可独立开关：

- **SPA Fallback**：未命中静态文件时回退至指定入口路径（通常为 `/index.html`）。
- **API 反向代理**：填写 **APIProxyPath**（如 `/api`）、**APIProxyPass**（如 `http://10.0.0.5:8080`）及可选 **APIProxyRewrite**，在同域名下代理后端接口。

## 4. 绑定路由与回滚

1. 在 **规则管理** 中将回源模式设为 **Pages** 并选择目标项目，保存后等待节点同步即可访问。
2. 回滚时在 **部署列表** 中激活任意历史版本即可切换；手动回滚会自动关闭来源的自动更新，避免被后续 `latest` 轮询覆盖。

![Pages 生产环境当前版本与历史部署列表](../assets/images/pages-deployments.png)

静态预压缩资源（`.br` / `.gz`）：构建产物中若在同一目录包含同名预压缩文件（例如 `app.js` 旁的 `app.js.br`、`app.js.gz`），Edge（同时覆盖 Legacy 与 OFPD 模式）会按请求 `Accept-Encoding` 权重优先返回预压缩文件，保留原始 `Content-Type`、附带 `Content-Encoding` 与 `Vary: Accept-Encoding`，并为各编码变体生成独立的 `ETag` 后缀（`-br` / `-gz`）；已压缩格式（如图片、字体、压缩归档）与带 `Range` 分片请求均直接读取未压缩原文件。

激活部署会排队生成 OFPD。「主控交付包已生成」表示主控已发布交付包。各 Edge 按站点快照批量同步交付目录，校验新包索引、入口首块和静态目录后再应用。新版转换时继续使用现有交付包。主控发布新包后，旧包保留 15 分钟，仍在预检的 Edge 可在此期间使用旧包及其静态目录。到期且新包仍不可用时，相关入口的静态请求返回 `503`。

S3 兼容存储支持按对象签发短期读取地址，Edge 可直接向存储请求缺少的区间。存储不可直达或区间响应不符合要求时，Edge 通过主控代理读取。区间按 OFPD 索引核对摘要。同一项目绑定的域名共用已验证的 64 KiB 块。Edge 切换后逐步释放旧解包目录，可在 [性能策略](./performance-policies.md#pages-ofc-缓存) 中设置本机缓存容量。

状态机与原子切换实现参见 [Pages 静态托管设计](../design/pages-design.md)。
