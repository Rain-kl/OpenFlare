# 环境自检（doctor）

用户要求运行诊断、健康检查或首次使用排障，或调用 `/diagram-design-cn:doctor`、`/doctor` 时加载本文。

目标是一次性给出报告：检查本机是否具备 Diagram Design 中文版的检查、导入、导出与命令路由条件，不修改用户文件，不安装依赖。

从加载本文的位置解析技能安装目录，而不是从用户当前的工作目录解析。普通项目目录本来就是运行自检的地方，不能当成「仓库路径错误」。

两种诊断模式：

- **已安装技能模式**（默认）：检查运行时和解析出的技能安装目录。不要求只有维护者仓库才有的文件。
- **维护者仓库模式**：只在解析出的安装目录的仓库根同时含 `docs/localization-guide.md`、`overlay/policy.json` 和 `upstream/` 目录时使用。加做下面的仓库完整性检查。

## 依赖一览

| 功能 | 需要 |
|---|---|
| 质量门（`check.py`）、导入（`mermaid_extract.py` / `drawio_extract.py` / `plantuml_extract.py` / `excalidraw_extract.py`）、SVG 导出、`cjk_metrics.py`、`reskin.py`、`profiles.py`、MCP 服务的 `check` | 只需 Python ≥ 3.10（标准库） |
| 字体内嵌（`embed_fonts.py`；`export.py` 自动内嵌也用它） | `fonttools` + `brotli` |
| PNG / PDF 导出、MCP 的 `render`、`reading_check.py` | `playwright` + Chromium |

## 输入

可选参数：

- `--strict`——在最终汇总里把警告当失败。
- `--json`——除了给人看的汇总，再输出一份机器可读的 JSON 报告。

不带参数时按标准模式运行。

## 必做检查

按下列顺序跑完所有检查，每项报告 `pass`、`warn` 或 `fail`。

1. Python 运行时
- 先解析 `python3`，再解析 `python`。在 PATH 上却报不出自身版本的名字不算解析成功，继续试下一个。（Windows 自带一个 `python3` 应用执行别名，它是 Microsoft Store 的占位程序而不是解释器，并且在 PATH 上排在 python.org 安装之前。）根本无法启动的名字同样算无效，作为一项失败检查报告，而不是终止整次运行。
- 要求版本 ≥ 3.10。
- 找不到 Python 解释器：`fail`。
- 版本低于 3.10：`fail`。

2. 技能运行时脚本与资源
- 在解析出的技能目录下确认这些脚本存在：`scripts/check.py`、`scripts/self_check.py`、`scripts/verify_geometry.py`、`scripts/zh_check.py`、`scripts/export.py`、`scripts/export_svg.py`、`scripts/export_png.py`、`scripts/export_pdf.py`、`scripts/embed_fonts.py`、`scripts/cjk_metrics.py`、`scripts/mcp_server.py`。
- 确认 `styles/default.json` 与 `fonts/metrics.json` 存在，`fonts/` 下有随包字体（`noto-sans-sc-*.woff2`、`noto-serif-sc-*.woff2`、`geist-mono-*.woff2`）及许可证 `OFL-NotoSC.txt`、`OFL-GeistMono.txt`。
- 缺任何一项：`fail`，建议重新安装或更新技能。
- 用 `python3 <技能目录>/scripts/check.py <技能目录>/assets/example-architecture.html` 做一次冒烟测试：输出 `OK` 即 `pass`（「含汉字但未内嵌字体」警告属预期，示例源文件按规范不内嵌）；报出错误为 `warn`（随包示例与当前检查器不一致，建议更新技能）；脚本崩溃为 `fail`。

3. 字体内嵌依赖（fonttools + brotli）
- 在当前解释器里检查 `import fontTools` 与 `import brotli` 是否成功。
- 缺失时标 `warn`：检查、导入、SVG 导出照常可用，但 `embed_fonts.py` 无法内嵌，`export.py` 导出时会退回系统字体并提示。给出可直接复制的修复命令：`python3 -m pip install fonttools brotli`（由用户在自己选定的环境里执行）。
- 绝不自动安装依赖。

4. PNG / PDF 导出所需的 Playwright
- 检查当前 Python 解释器里能否导入 Playwright（`import playwright`）；不要求包有可选的版本属性。
- 确认该解释器能启动默认的无头 Chromium，探测完关闭。支持只装了 headless-shell 的情况；默认 PNG 导出不要求完整 Chromium 可执行文件路径。浏览器启动限时 5 秒，子进程探测限时 10 秒，超时则终止自己拉起的探测进程树。Windows 进程树清理和父进程回收各再给 2 秒；清理失败按警告报告。
- 缺失时标 `warn`，说明 PNG / PDF 导出、MCP `render` 与 `reading_check.py` 需要宿主环境提供已批准的 Playwright 安装和兼容浏览器（如 `python3 -m pip install playwright` 后 `python3 -m playwright install chromium`）。SVG 导出与质量门不受影响。
- 绝不自动安装依赖。

5. 插件命令接线（仅维护者仓库模式）
- 确认 Claude 命令文件存在并指向对应参考文档：
  - `commands/export-diagram.md` -> `references/export.md`
  - `commands/import-drawio.md` -> `references/import-drawio.md`
  - `commands/import-mermaid.md` -> `references/import-mermaid.md`
  - `commands/import-excalidraw.md` -> `references/import-excalidraw.md`
  - `commands/import-plantuml.md` -> `references/import-plantuml.md`
  - `commands/profile.md` -> `references/profiles.md`
  - `commands/doctor.md` -> `references/doctor.md`
- 确认 Pi 提示词文件存在并指向对应参考文档：
  - `prompts/export-diagram.md` -> `references/export.md`
  - `prompts/import-mermaid.md` -> `references/import-mermaid.md`
  - `prompts/import-excalidraw.md` -> `references/import-excalidraw.md`
  - `prompts/import-plantuml.md` -> `references/import-plantuml.md`
  - `prompts/profile.md` -> `references/profiles.md`
  - `prompts/doctor.md` -> `references/doctor.md`
- 所有命令与提示词应指向技能 `diagram-design-cn`，脚本路径写成 `skills/diagram-design-cn/scripts/...`；仍写着上游技能名 `diagram-design` 或上游路径的为 `fail`。
- 文件缺失为 `fail`；参考文档路由不匹配为 `fail`。
- 已安装技能模式下，报告维护者的命令 / 提示词接线不适用；仓库路由树部分缺失或不存在都不算失败。

6. 常见路径错误
- 在解析出的安装目录下确认 `SKILL.md` 存在。不要相对用户当前项目去找它，也不要让用户进入维护者仓库。
- 路径含空格而示例命令没加引号时，提示 Windows / macOS 路径引号风险（例如 `"/Users/me/Side Projects/图.html"`）。
- 检测命令输出里提到、但实际不存在的本地已安装技能路径。
- 以上标 `warn`，并给出明确的修复建议。
- 找不到解析出的 `SKILL.md` 时，建议重新安装或更新 Diagram Design 中文版，而不是切换到某个仓库目录。

## 输出约定

始终打印：

1. 一行紧凑汇总：
- `Doctor summary: <PASS|WARN|FAIL> (<pass_count> pass, <warn_count> warn, <fail_count> fail)`

2. 每项检查一行的清单：
- `[PASS] Python 3.11.9 found at ...`
- `[WARN] fonttools / brotli 未安装：无法内嵌字体`
- `[FAIL] 缺少 scripts/check.py`

3. 只有存在 warn / fail 时才输出 `Next actions`（后续操作）一节。

4. 带 `--json` 时，追加一个 JSON 对象，含：
- `status`、`counts`、`checks[]`（`name`、`status`、`message`，可选 `fix`）、`timestamp`。

## 安全与行为规则

- 只做只读诊断：不修改文件、不安装软件包、不执行破坏性的 git 命令。
- 某条命令意外失败时，记下 stderr，继续其余检查。
- 没有在本次运行中直接验证过的检查，绝不声称通过。
- 修复建议优先给出可直接复制粘贴的命令。

## 示例结果

```text
Doctor summary: WARN (5 pass, 2 warn, 0 fail)
[PASS] Python 3.11.9 found at /usr/bin/python3
[PASS] 技能脚本与随包字体齐全（skills/diagram-design-cn）
[PASS] check.py 冒烟测试可运行
[WARN] fonttools / brotli 未安装：检查与 SVG 导出可用，字体内嵌不可用
[WARN] 当前解释器里没有 Playwright：PNG / PDF 导出不可用
[PASS] SKILL.md 位于解析出的安装目录
...

Next actions
- 在你选定的环境里执行：python3 -m pip install fonttools brotli
- 准备好已批准的 Playwright 与 Chromium 后重新运行自检
- 重新运行：/diagram-design-cn:doctor --strict
```
