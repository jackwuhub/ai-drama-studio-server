# 开发文档入口

## 本地开发

服务端使用 Go 1.26 + Gin（HTTP 框架）+ `slog` JSON 日志；数据层选用 PostgreSQL，接入时使用 `pgx`。用户后台和运营后台使用 Vue 3、TypeScript、Vite 及 Element Plus，共享组件，分别从 `/`、`/admin/` 进入。前端使用 Node.js 24 和 pnpm 11.28.5。

项目的**所有应用代码和工程配置位于 `project/`**；仓库根目录保留文档和 `agent/` 协议。进入 `project/` 后启动 API，默认监听本机 `127.0.0.1:8080`，可通过 `HTTP_ADDR` 覆盖。

```sh
cd project
go run ./cmd/api
```

当前这台 Mac 如果尚未把 Go 加入 `PATH`，可从 `project/` 执行 `.local/go1.26.4/go/bin/go run ./cmd/api`。`project/.local/` 为忽略的本机临时工具链，不属于交付代码；其他环境请自行安装 Go 1.26。

使用另一个终端启动网页开发服务器。

```sh
cd project/web
pnpm install --frozen-lockfile
pnpm dev
```

API 的 `GET /healthz` 检查进程，`GET /readyz` 同时检查 PostgreSQL 可用性。**配置 `DATABASE_URL`、`APP_AUTH_SECRET`（至少 32 字节的独立随机密钥）及 `APP_ACTIVATION_CODE_SECRET`（标准 Base64 编码的 32 个随机字节）后才能启动 API**；数据库连接失败会阻止启动。环境文件须显式加载到进程环境，复制文件本身不会被程序自动读取。开发自动重载器可能使用本地临时密钥兜底，这不适用于 systemd 或生产部署；请在受控环境中显式配置，且不要提交密钥。`project/config/app.env.example` 列有连接串、密钥、TLS、连接池及超时参数；上线使用可连通内网地址并显式配置 `DB_TLS_MODE=disable`。执行迁移用 `make migrate`；首个管理员用可信交互终端运行 `go run ./cmd/bootstrap-operator <账号>`，输入不回显密码；后续管理员由运营后台创建。HTTP 日志仅包含路由模板、方法、状态和耗时；systemd journal 收集远端日志。

```sh
cd project
go test ./...
go vet ./...
make build
pnpm --dir web build
pnpm --dir web test
```

部署预检、构建、上传并切换 systemd 后会检查含数据库的 `GET /readyz`，失败自动恢复上一版；详见[服务端部署文档](doc/服务端部署文档.md)。首版 PostgreSQL 业务表和迁移已写并曾执行；发布命令不会执行数据库迁移，也不会安装数据库、Nginx 或 HTTPS。当前开发机访问现有 RDS 5432 超时，真实身份、充值、激活与 Key 数据库操作仍须独立测试库/恢复网络后联调。

## 业务文档

- `doc/项目文档.md`：功能、范围、维护边界。
- `doc/前端接入文档.md`：用户、Wails、运营端接口草案。
- `doc/服务端部署文档.md`：外部依赖、AICost、部署准备。
- `doc/测试验收日志.md`：测试用例和验收状态。
- `doc/工作计划.md`：任务拆解与进度。
- `agent/AGENTS.md`、`agent/STATE.md`：AI 开发协议与当前状态。

S01 身份、运营管理员和用户会话代码与账户页面已实现；其他模块处于局部开发状态，见工作计划与验收日志。
