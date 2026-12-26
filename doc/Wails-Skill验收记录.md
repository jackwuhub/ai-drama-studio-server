# Wails Skill 服务端隔离验收

## 2026-12-27

使用本机独立内存 PostgreSQL 兼容实例、真实服务端路由与鉴权、数据库手册及模拟模型上游。未连接生产数据库，未发起付费调用。

| 场景 | 结果 |
| --- | --- |
| 大纲 | 小说、创意、成品剧本通过 |
| 编剧 | 首集、后续集、创意、诗歌、新闻、续写、成品剧本通过 |
| 实体与衍生资产 | 通过 |
| 分镜 | 初稿、定稿摄影、组内摄影通过 |
| 资产图 | 角色、场景、道具通过 |
| 视频提示词 | 通用协议、指定协议通过 |

以上 20 个场景样例分别验证 JSON 和 SSE，共 40 次模拟模型请求。检查所需内容进入上游、私有正文不出现在公开响应、回执哈希与 SSE 结束标记。另验证 3 个旧版文字流调用、旧目录、鉴权隔离、运营手册预览和 4 个非法组合拦截。

相邻 Wails 源码存在时，`TestWailsSourceSceneGraph` 还会用实际手册检查目录选项与场景装配。该测试在缺少相邻源码时跳过。

## 复验

`TestSkillSceneHTTP` 需要全新的可丢弃数据库。设置 `SKILL_SCENE_TEST_SOCKET_DIR` 为权限 0700 的 `skill-scene-*` 临时目录，目录内放置独立实例的 `.s.PGSQL.5432` Unix socket。测试会向该实例执行迁移和写入测试数据。不要指向共享或生产实例。

在 `project` 目录运行 `go test ./internal/httpapi -run '^TestSkillSceneHTTP$' -count=1 -v`。未设置环境变量时该测试跳过。

本轮 `go test ./...` 和 `go vet ./...` 通过。真实模型输出质量、独立 Wails 客户端运行与生产环境链路仍需单独验收。接入方式见 [Wails Skill 接入说明](Wails-Skill接入说明.md)。

## 内置目录全组合复验

- 使用相邻 Wails 源码中的真实手册，逐一装配 **1,267,352** 个组合，失败 **0**。检查装配成功、回执生成和所选手册进入装配结果。创意场景按设计省略题材叙事正文。
- 同一组合分别通过 Chat 的 JSON 和 SSE 入口，完成 **2,534,704** 次进程内 HTTP 请求，失败 **0**。使用模拟生成服务，检查字段映射、Skill 不透传至协议正文及响应结束。
- 另检查 **1,725** 个跨场景或重复选项，均被拒绝。
- 覆盖内置目录的可选项及未选择状态、默认与显式来源、编剧未传集号与首集及后续集。自定义上传、运营覆盖和任意用户文本不包含在全组合计数内。

在 `project` 目录复验

```sh
SKILL_EXHAUSTIVE=1 go test ./internal/skills -run '^TestWailsAllCatalogCombinations$' -count=1 -timeout 45m -v
SKILL_EXHAUSTIVE=1 go test ./internal/httpapi -run '^TestGatewayAllWailsCatalogCombinations$' -count=1 -timeout 45m -v
go test ./internal/skills -run '^TestWailsCatalogRejectsForeignAndDuplicateOptions$' -count=1 -v
```

前两项需要相邻的 Wails 源码目录。装配与网关穷举分别执行，模型质量和真实客户端回填仍需联调。
