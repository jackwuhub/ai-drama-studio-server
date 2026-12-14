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

API 的进程探针为 `GET /healthz`。网页目前为独立的开发入口，暂未接入身份接口。本地运行这三个入口无需数据库凭据或 AICost 令牌；**当前只验证框架基础，不代表生产就绪**。环境变量样例参见 `project/.env.example`，配置错误时拒绝启动。HTTP 日志输出标准输出、仅包含路由模板/方法/状态/耗时，不记录路径、查询串、请求头或请求体；部署时由容器平台采集和轮转。

```sh
cd project
go test ./...
go vet ./...
make build
pnpm --dir web build
```

构建 Linux API 二进制：`cd project && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/api-linux-amd64 ./cmd/api`。容器环境可在 `project/` 运行 `docker build -t ai-drama-api:dev .`，镜像仅包含 API 二进制，不含网页、Worker 或数据库迁移；本机未装 Docker，镜像构建/运行尚未验证，禁止直接作为生产部署证明。

## 业务文档

- `doc/项目文档.md`：功能、范围、维护边界。
- `doc/前端接入文档.md`：用户、Wails、运营端接口草案。
- `doc/服务端部署文档.md`：外部依赖、AICost、部署准备。
- `doc/测试验收日志.md`：测试用例和验收状态。
- `doc/工作计划.md`：任务拆解与进度。
- `agent/AGENTS.md`、`agent/STATE.md`：AI 开发协议与当前状态。

正式业务开发从 S01 身份、运营管理员和用户会话开始。
