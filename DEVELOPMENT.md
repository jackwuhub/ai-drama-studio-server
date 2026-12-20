# 本地开发入口

依赖：Go 1.26、Node.js 24、pnpm 11.28.5、PostgreSQL。先按 [项目文档](doc/项目文档.md#本地开发与发布) 准备私有本地配置，再分别运行：

```sh
# 终端 1
make -C project dev-api
# 终端 2
pnpm --dir project/web install --frozen-lockfile
pnpm --dir project/web dev
```

本地 API 默认 `127.0.0.1:8080`，可用 `/healthz`、`/readyz` 验证；本地 Vite 上用户入口 `/`，运营入口 `/admin/`。线上域名、权限边界、包与迁移策略见 [项目文档](doc/项目文档.md)。

```sh
make -C project check
pnpm --dir project/web test
pnpm --dir project/web build
```

共享库迁移和部署不属于日常启动，不会由热更新脚本自动执行。交付前记录实际验证范围及未通过项，见 [每日开发日志](doc/开发日志.md)。
