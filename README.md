# AI Drama Studio Server

AI Drama Studio 的服务端及两个网页后台工程。本仓库目前处于**开发准备阶段**：已有 Go/Gin API 基础设施和 Vue 双入口骨架，尚未实现登录、积分、会员、模型调用等业务接口；不能直接部署生产环境。

## 项目结构

| 路径 | 说明 |
| --- | --- |
| `project/cmd/api/`、`project/internal/` | Go API 入口、配置、HTTP 路由与基础设施测试 |
| `project/web/` | Vue 3 + TypeScript + Vite + Element Plus 用户端和运营端入口 |
| `project/Dockerfile`、`project/Makefile` | API 镜像模板与本地构建目标；镜像尚未运行验证 |
| `doc/` | 项目范围、前端契约草案、部署方案、工作计划和验收日志 |
| `agent/` | AI 开发协议及当前项目状态 |

应用代码和工程配置统一放在 `project/`；根目录保留 README、开发入口和项目管理文档。

原规划中的用户端、运营端静态 HTML 演示原型目前不在此工作区，**本次首次提交不包含这两份原型**；待从原始备份找回后再单独纳入仓库。两个 Vue 开发入口仅是页面骨架，不等同于演示原型。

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

API 默认只监听 `127.0.0.1:8080`，`GET /healthz` 返回进程存活状态。网页开发入口为 `/` 和 `/admin/`；网页目前还没有接入真实业务 API。可从 `project/.env.example` 查看当前配置样例，**不要提交真实密钥**。

## 构建与测试

```sh
cd project
go test ./...
go vet ./...
make build
pnpm --dir web build
```

生产部署必须先实现并验证身份鉴权、PostgreSQL 数据层与迁移、AICost 联调、Worker、安全配置、备份及回滚。当前 Dockerfile 仅构建 API，既不包含两个网页，也不代表已完成生产部署。更多细节参见 [开发文档](DEVELOPMENT.md)和[服务端部署文档](doc/服务端部署文档.md)。

## 本期业务范围

服务端计划统一负责用户及运营身份、平台 API Key、邀请码、激活码与会员模型权限、六位小数积分钱包、逐型号模型目录和售价、私有 Skill 编排、文本 SSE、图片及视频任务。用户端和运营端分别提供对应管理功能；Wails 仅作必要的接口接入改造。**本期不做在线支付与分佣**。完整边界见[项目文档](doc/项目文档.md)，当前进度见[工作计划](doc/工作计划.md)。
