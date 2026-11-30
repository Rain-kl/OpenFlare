# Compute 部署来源

- 部署接口在同一次操作中接收来源和节点选择。上传、URL 或 GitHub Release 产物都经过同一 Component 封装、部署包校验及 `upload.Ingest`。
- GitHub Release 复用 Pages 使用的 `githubrelease` 集成。公网 HTTPS 直链和 GitHub 共用地址解析、校验和固定地址拨号。直链来源只保存协议和主机。
- PostgreSQL 与 SQLite 已有的 Compute 建表迁移增加来源字段。准备、激活和回滚使用已保存的不可变产物。
