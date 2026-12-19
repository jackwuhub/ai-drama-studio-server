# AI Drama Studio Server

AI Drama Studio 的服务端及两个网页后台工程。已建立 Go/Gin、pgx、PostgreSQL 首版迁移和 Vue 双入口，并实现身份会话与部分邀请码、人工积分、激活码、平台 Key、私有 Skill、运营用户管理能力；**创作调用、真实计费结算、逐型模型付费实测与完整网页流程尚未交付，不能部署生产环境**。

## 项目结构

| 路径 | 说明 |
| --- | --- |
| `project/cmd/api/`、`project/internal/` | Go API 入口、配置、HTTP 路由与基础设施测试 |
| `project/web/` | Vue 3 + TypeScript + Vite + Element Plus 用户端和运营端入口 |
| `project/config/`、`project/scripts/`、`project/Makefile` | 私有配置模板及 SSH 一键上传、启停与回滚脚本；无需 Docker |
| `doc/` | 项目范围、前端契约草案、部署方案、工作计划和验收日志 |
| `agent/` | AI 开发协议及当前项目状态 |

应用代码和工程配置统一放在 `project/`；根目录保留 README、开发入口和项目管理文档。

原规划中的用户端、运营端静态 HTML 演示原型目前不在此工作区；待从原始备份找回。现有 Vue 页面已接账户 API，其他模块逐步接入，不等同于演示原型。

## 本地启动

需要 Go 1.26、Node.js 24、pnpm 11。以下命令分别在两个终端运行：

```sh
cd project
go run ./cmd/api
```

```sh
cd project/web
pnpm install --frozen-lockfile
pnpm dev
```

API 默认只监听 `127.0.0.1:8080`。先复制 `project/config/app.env.example` 为 `project/config/app.env`，配置 PostgreSQL 的 `DATABASE_URL` 及独立高熵 `APP_AUTH_SECRET`（至少 32 字节），执行 `chmod 600 project/config/app.env` 并在当前 shell 加载它，未提供数据库或认证密钥时 API 会拒绝启动。`GET /healthz` 检查进程，`GET /readyz` 检查数据库。首次管理员须在可信终端运行 `go run ./cmd/bootstrap-operator <账号>` 并交互输入密码；仅空管理员表允许执行，禁止公开初始化路由。网页入口为 `/` 和 `/admin/`，开发代理转发 `/api/v1` 至 Go；上线填写可连通的 RDS 地址，当前实例使用 `DB_TLS_MODE=disable`。本机近期对已配 RDS 地址的 TCP 连接超时，真实服务尚未启动成功。

## 构建与测试

```sh
cd project
go test ./...
go vet ./...
make build
pnpm --dir web build
pnpm --dir web test
```

部署前复制 `project/config/deploy.example.json` 为被忽略的 `project/config/deploy.json` 并填写 SSH 目标。首次部署需按[服务端部署文档](doc/服务端部署文档.md)准备 SSH、systemd、HTTPS/Nginx 和服务器到 PostgreSQL 的网络；随后在 `project/` 运行 **`make deploy`**，会自动构建、上传、重启并检查数据库就绪状态，失败时恢复上一版本。尚未在真实远程服务器验证。

当前已实现版本化迁移和身份、邀请码、会员、人工充值、平台 Key、Skill、运营用户详情、积分消费/任务只读查询等局部服务与路由；AICost 只读目录探针已实际连接。第 3 版模型审核迁移**仅写入文件、尚未执行**，没有付费实测和审核售价时公开模型目录为空，Key 不可授权未审核型号，`POST /quotes` 拒绝而不预占/调用上游。用户模型调用、完整账务闭环及其他业务不可用。接口当前能测什么及各业务完成边界见[当前可测试范围](doc/当前可测试范围.md)；完整证据参见[工作计划](doc/工作计划.md)和[测试验收日志](doc/测试验收日志.md)。

## 本期业务范围

服务端计划统一负责用户及运营身份、平台 API Key、邀请码、激活码与会员模型权限、六位小数积分钱包、逐型号模型目录和售价、私有 Skill 编排、文本 SSE、图片及视频任务。用户端和运营端分别提供对应管理功能；Wails 仅作必要的接口接入改造。**本期不做在线支付与分佣**。完整边界见[项目文档](doc/项目文档.md)，当前进度见[工作计划](doc/工作计划.md)。
