# Wails 本地 Skill / AICost 迁移对照

这份对照以相邻独立 Wails 仓库的 Go 引擎及当前服务器路由为准。下文的「已有」指服务器代码契约，不代表目标部署已开放对应模型，也不代表桌面已切换。完整请求、错误与结算规则见 [Wails 接入手册](Wails接入手册.md)。

2026-12-18 更新：已新增基于选项 ID 的 `video_prompt` 协议选择和 `asset_prompt` 阶段，关闭旧运营 CRUD。以 [Skill 查询与调用 API](Skill查询与调用API.md) 的实际字段为准；下面按目标视频公开 ID 自动映射、补齐桌面独有格式等建议仍未实现。

## 1. 应替换的是桌面 Go 引擎的出口

Wails WebView 会跳转到本地 Go HTTP 服务，由 Go 引擎处理生成按钮、队列和项目数据。因此不需要把界面改为直连服务器，也不能只改 AICost 的 Base URL。建议保留 `WebView → 本机 Go HTTP`，在 Go 层统一接入 `平台 HTTPS → AICost`；平台模式不读商业 Key、不回退到商业直连。项目、分集并发、结果校验、剪辑、导出和媒体落盘留在本地。参考 [Wails 入口](../../ai-drama-studio/main.go#L68-L94) 与 [阶段任务](../../ai-drama-studio/engineapi-stage.go#L376)。

| 当前桌面调用点 | 正确的替换方式 | 当前差距 |
|---|---|---|
| [`llm.Client.Chat`](../../ai-drama-studio/internal/llm/llm.go#L141) 请求旧 `/v1/chat/completions` | 改用 `POST /api/v1/generations`，`capability:"text"`，`body` 放 `stream:true`、`messages` 和允许的生成参数，顶层传公开 `model_id`。保留增量回调和 JSON 结果解析。 | 客户端需要等待 `[DONE]` 之后的平台 `result` / `error`；仅看到文本增量或 `[DONE]` 不算成功。重试需按逻辑调用保存幂等键，不能复用旧供应商的自动换端点重试。 |
| [`Runner` 的大纲、实体、剧本、分镜、衍生](../../ai-drama-studio/internal/chain/chain.go#L514)；[本地 Skill 读取及覆盖](../../ai-drama-studio/engineapi-stage.go#L83-L159) | 显式传 `skill.stage`：`outline`、`entities`、`script`、`storyboard`、`derivatives`。上传用户创作输入，私有手册由服务端选取并注入。`outline_repair`、`script_ingest`、`script_repair`、`review` 等内部阶段标签不是公开枚举，应按语义单独映射或保留无 Skill 的子调用。 | 不能在 `Chat` 已收到拼接好的 `system` 后靠删关键词去除手册；要在上层构造消息时拆开任务/输出契约和手册。当前 `entities` 不会复制旧桌面画风锚、色盘和题材承诺的注入；`storyboard` 有风格和武戏规则，但不等价于分场判断、精简栈重试、每用户替换开关。`derivatives` 有服务端通用项目约束及阶段绑定，不自动复刻本地任务提示。 |
| [视频提示词精修](../../ai-drama-studio/engineapi-vexpand.go#L32-L84) 与 [视频骨架拼装](../../ai-drama-studio/engineapi-video-compose.go#L21-L104) | 骨架继续在 Wails 按分镜字段构造；精修是独立文本请求 `skill.stage:"video_prompt"`，产出的提示词再进入 `video_generation`。 | 服务端现有 `video_prompt` 只有通用项目约束及阶段绑定，不会按**目标视频型号**选协议手册、表演层、动作链/题材等栈。文本 `model_id` 是精修用的 LLM，不是目标视频型号。精修结果仍需本地格式校验。 |
| [资产提示词组装](../../ai-drama-studio/engineapi-art.go#L622-L670) 与 [LLM 调用](../../ai-drama-studio/engineapi-art.go#L1086-L1100) | 把提示词创作与图片提交分开。建议增加明确的 `asset_prompt` 文本阶段，服务端根据资产类型、画风、题材、摄影、年代选择受控规则，回传可校验的创作结果。 | 当前没有 `asset_prompt` 阶段；只替换图片传输仍会读取本地私有手册。配置顾问、场景重写等另有独立读取点，也不能宣称随着五种生成模式自动迁移。 |
| [图片直连 `relayImageWith`](../../ai-drama-studio/engineapi-relay.go#L241-L286) | 查平台参数 → 报价 → 用户确认 → `image_generation` / `image_edit` → 查任务及下载。 | 旧路径可发 multipart、Data URL、多参考图，并在某些情况下自动降级重试。平台图生图只接受一张标准 Base64 图片且不带 Data URL 前缀，不应静默丢图，也不应自动创建新付费任务。当前相邻工作树的桌面实现已识别平台 Key，但未接报价而主动拒绝媒体请求；不能当成已接通。 |
| [视频直连 `relayVideoCtx`](../../ai-drama-studio/engineapi-relay.go#L506)；[队列入口](../../ai-drama-studio/engineapi-media-run.go#L955-L977)；[重启补拉](../../ai-drama-studio/engineapi-video-pending.go#L166-L216) | 通过 `video_generation` 报价并提交，立即落下平台 `job_id`、任务来源和调用身份标识；轮询刷新与详情，最后从平台鉴权地址下载。 | 只有 `video_reference_image:true` 才支持传一张参考图。旧版多素材、首尾帧、参考音视频不在当前契约内；不能等价压缩成单图。旧供应商任务号与平台任务号分开处理，恢复时不能用错端点。 |
| [本地 Skill 编辑器](../../ai-drama-studio/engineapi-skillsrc.go#L241-L278) | 内置手册用 [导入工具](../project/cmd/import-skills/main.go#L32-L78) 从受信目录迁移，正文维护用服务器运营工作台。 | 桌面原有 `GET/PUT /api/skills/content` 不应变成面向普通用户的私有手册下载接口；平台模式应隐藏对应编辑/目录访问。运营覆盖是全局配置，不等于原 `custom_skill_dir` 和 `storyboard_skill_source` 的每用户行为。 |

桌面源码中另有旧 `/api/v1/gen/tasks` 的独立 RelayImage 适配，不是以上 AICost 直连主路径；不为迁移它而把 AICost 上游路径原样暴露给用户。其他供应商以及本地 TTS 不纳入首批。

## 2. 可直接接入的服务端接口

推荐 Wails 登录使用用户会话（`Authorization: Bearer <access_token>`）。下面所有业务路径以前缀 `/api/v1` 展示。如明确使用平台 Key，目录、报价与生成用 `/v1`，同一任务要保持同一把 Key；Key 不是 AICost 商业 Key，且不能用来执行账户操作。

| 操作 | 方法与路径 | 客户端要做的事 |
|---|---|---|
| 登录、续期 | `POST /api/v1/auth/login`、`POST /api/v1/auth/refresh` | 登录传 `account,password`；刷新传 `refresh_token`，轮换期间只允许一次并发刷新。 |
| 查/兑换激活 | `GET /api/v1/me/activation`、`POST /api/v1/activation-codes/redeem` | 兑换传 `{ "code": "…" }`；新生成须有有效激活和可用积分。 |
| 公开模型及参数 | `GET /api/v1/models?capability=...`、`GET /api/v1/models/{id}/quote-parameters` | 使用公开 `id`，按实际返回值出表单；不沿用旧供应商模型名、预设参数或推断能力。 |
| 媒体报价 | `POST /api/v1/quotes` | `{model_id,parameters}` → `201 {id,model_id,quoted_points,max_points,expires_at}`；参考图片和提示词不进入 `parameters`。 |
| 生成 | `POST /api/v1/generations` | 带 `Idempotency-Key`。文本用 SSE；媒体带 `quote_id`，返回 JSON `{job_id,replayed,status,output?}`。 |
| 任务详情、刷新、下载 | `GET /api/v1/generations/{id}`、`POST /api/v1/generations/{id}/refresh`、`GET /api/v1/generations/{id}/content` | 此处 `{id}` 为 `job_id`。刷新是 204，随后读详情；`download_available` 为真尽快下载，下载不是永久作品库。 |

已实现的大纲请求示例（需要目标部署有已开放的文本模型）：

```http
POST /api/v1/generations
Authorization: Bearer <access_token>
Content-Type: application/json
Idempotency-Key: <本次逻辑请求唯一 UUID>

{
  "model_id": "<公开文本模型ID>",
  "capability": "text",
  "skill": { "stage": "outline" },
  "body": {
    "stream": true,
    "messages": [{ "role": "user", "content": "以这段故事素材为基础生成三集大纲：……" }]
  }
}
```

现有 `skill` 还接受可选 `source_mode`、`story_style`、`cinema_style`；用服务端支持的 slug，不能传本地路径或文件正文。合法 `skill.stage` 不代表已有旧桌面完整编排。需要原桌面解析同样的结构时，应把对应输出契约保留下来并测试，不可只发送流程名称。普通无手册对话可省略 `skill`，但不能以此绕过必需的阶段规则。

媒体例子：若型号报价契约需要 `count` 和 `aspect_ratio`，将这两个字段原值报价；提交时用同值 `body.duration` 对应 `count`，再带 `body.prompt`、`body.aspect_ratio`，单图生视频再加 `body.image`。若型号还要求其他报价字段，也必须一并传入；没有 `count` 的型号不自行加时长。不要在 `body` 里放 `model`。若没有收到任务 ID，用原身份、原参数、原报价和原幂等键重放；有任务 ID 优先查状态。鉴权和平台终态仍需检查，不将一次上游请求当成另一次客户扣费。参考 [生成路由](../project/internal/httpapi/generation_routes.go#L83-L115)、[报价路由](../project/internal/httpapi/public_model_routes.go#L66-L96) 和 [阶段手册选择](../project/internal/skills/manual_repository.go#L310-L362)。

## 3. 建议实施范围（待确认）

1. **复用路由，不新增供应商透传。** 优先为真实平台路由补入仓契约测试：五种模式请求形状、报价参数一致性、SSE 平台终态和断线重放、同一身份下载和非法素材拒绝。另用受控数据库与模拟 AICost 验证阶段文档确实只进入发往上游的消息，且不直接出现在公开接口回执；校验账务结果只结算一次。现有 HTTP 夹具不代替这条链路。
2. **补两个阻挡去本地化的 Skill 调用点。** 先补视频精修与资产提示词。建议复用 `skill` 对象：视频按校验过的目标视频公开 ID 在服务端映射协议，不接受手册路径；资产按有限资产类型和风格/年代标识选手册。另对照 `entities` 的画风与题材行为、`storyboard` 的正文选择与输出契约，列出能复现的场景；不能复现的场景保留为未迁移，不启用无提示的降级。不要在普通错误里返回组装提示词。
3. **桌面改接单独交付。** 在 Go 引擎接会话、目录、报价确认、文本流、平台任务持久化及鉴权下载；平台模式移除确认范围内的本地私有手册读取，不分发厂商凭据。用户自定义手册、多图、首尾帧、参考音视频和未盘点的旧 Skill 调用点单独确定范围。不在首期增加猜阶段或为了绕过报价而直接重发的行为。

上线门槛：目标部署先确认有可用文本和所需媒体型号；先以模拟 AICost 和隔离数据库跑通（客户端不读本地私有手册，原解析器能消费输出）；再用独立测试账户做真实 HTTPS/SSE、媒体下载及账单验证。当前不能把历史目录快照视为今日上架状态，也不能把模拟、构建成功或上游 usage 当成桌面或实扣验收。

### 建议新增字段与验收样例（尚未实现）

| 阶段 | 建议输入 | 服务端验收 |
|---|---|---|
| `video_prompt` | `skill: {stage: "video_prompt", target_video_model_id: "<平台视频公开ID>", story_style?: "…"}`；`body.messages` 传分镜骨架与事实，不传本地手册。 | 目标 ID 存在、可调用且是视频能力；Key 模式也要求目标在白名单中。通过服务端配置解析受控协议枚举，不按公开 ID 的字面名称猜，也不接受客户端手册路径。模拟上游验证选中对应协议及公共表演、动作手册；选择失败不静默产生貌似适配的提示词。为既有未带目标 ID 的 `video_prompt` 请求保留旧行为。 |
| `asset_prompt` | `skill: {stage: "asset_prompt", asset_kind: "character\|scene\|prop", art_style: "…", story_style?: "…", cinema_style?: "…", era?: "…"}`；`body.messages` 传资产资料和项目事实。 | 校验类型与风格标识；以固定映射选画风、角色／场景／道具、题材世界观及年代手册。对照旧 Wails 资产调用的结构化输出，让原解析器消费同样形状；不把整份手册当作输出。 |

本地 `go test ./...` 已通过；使用导入工具对真实 Wails `engine/skills` 目录执行 `--dry-run`，验证 2,165 个内置手册，未连接数据库。这只证明来源目录可以通过当前导入器校验，不证明目标库已导入，也不证明任何手册已参与线上调用。
