# 函数部署包构建与校验

- `openflare compute pack` 在开发机或 CI 将已编译的 WASI HTTP Component 封装为 ZIP，写入版本化的 `openflare.json`。归档完成后发布目标文件，已有文件保持原状。
- `openflare compute verify` 与未来的摄取入口可共用 `computepackage.Inspect`。验证根目录两个成员、压缩与解压上限、成员类型、Component 文件头、精确长度、SHA-256 和无歧义的 JSON 清单。
- 包校验和执行就绪分属两个阶段。控制面摄取可以复用前者，执行器仍须检查 WASI HTTP 世界、链接及宿主资源权限。
- CLI 回归覆盖离线打包、校验及保留同名文件。运行时原型的真实 Component 同时用于生成部署包和校验被改写的正文。
