# Wails 接入手册

适用对象为 Wails 客户端开发和联调同事。本文以当前服务端路由和请求类型为准。联调请向部署方取得平台 HTTPS 基址及独立测试账户。测试账户需有有效激活期和足够积分。使用平台 Key 时，还需授权对应模型并设置额度。

从旧 Wails 代码迁移时，先查 [Wails 迁移对照与实施方案](Wails迁移对照与实施方案.md)，按调用点替换。该文档区分已实现契约和建议新增字段；尚未实现的字段不要发往当前部署。

Skill 阶段、题材／画风／摄影／视频协议选择和样图接口见 [Skill 查询与调用 API](Skill查询与调用API.md)。

## 1. 凭证和接口范围

| 凭证 | 用途 |
|---|---|
| 用户 access token（`ses_…`） | `Authorization: Bearer <access_token>`。用于 `/api/v1` 的账户、会员、钱包、Key 管理、模型目录、报价、生成、任务详情及下载。Wails 已有用户登录时可以直接用该会话完成调用。 |
| 用户 refresh token（`usr_r_…`） | 放在刷新和注销请求的 JSON `refresh_token` 字段。 |
| 平台 API Key（新建 `sk-…`；原 `ads_sk_…` 仍有效） | `Authorization: Bearer <secret>`。用于 `/v1` 的授权模型目录、报价、生成、刷新和下载。归属创建者，受会员、模型白名单、期限、状态和积分限额约束。 |
| 注册邀请码、激活码 | 邀请码放在新用户首次注册的 `invite_code`；激活码放在已登录用户的兑换请求 `code`。 |

Wails 当前的 WebView 使用本机 Go HTTP 引擎。改接时由 Go 层负责平台 HTTP、凭证、任务持久化和下载，WebView 继续使用本地引擎接口和进度通知。生产走 HTTPS 并校验证书，在系统凭证库保存 refresh token 和用户主动导入的 Key，access token 可留在内存。日志记录 HTTP 状态、平台错误码和 `job_id`。对 Authorization、密码、各类码和 token、提示词及参考图原文做脱敏。需要跨重启重放时，原始请求仅存入受保护的本地任务记录。调用限定为配置的平台源，避免向重定向目标转发凭证。AICost 商业凭证、运营会话、内部成本及原始账单、私有 Skill 正文保留在服务端。客户端下载仅使用经过平台鉴权的内容接口。

平台 `/v1/models` 采用简化的 OpenAI 模型目录格式。五种生成模式统一使用 `POST /v1/generations` 或 `POST /api/v1/generations`，不直接调用供应商接口。`POST /v1/chat/completions`、`POST /v1/videos`、`POST /api/v1/gen/tasks` 在平台返回 404。现有 OpenAI SDK 可复用模型目录读取及文本增量的解码类型，报价、生成封装、SSE 平台终态和下载由 Wails 的 HTTP 客户端处理。服务端路由、上游差异及计费矩阵见[模型能力与计费契约](模型能力与计费契约.md)。

## 2. 账户、激活、钱包和 Key

下表为完整 Wails 用户侧账户相关路径。JSON 写入发送 `Content-Type: application/json`。成功的 `204` 无响应体。一般错误为 `{"error":{"code":"…","message":"…"}}`。

| 方法和路径 | 鉴权、请求与成功响应 |
|---|---|
| `GET /healthz`、`GET /readyz` | 无鉴权。200 分别为 `{status:"ok"}`、`{status:"ready"}`；数据库不可用时后者为 503 `{status:"not_ready",dependency:"database"}`。 |
| `GET /api/v1/capabilities` | 无鉴权。200 `{items:[{id,input_type,description}]}`。内容为静态的四种能力值，不表示有可调用型号；文生视频和图生视频共用 `video_generation`。 |
| `POST /api/v1/auth/register` | 无鉴权。`{account,password,invite_code?}` → 201 `{user:{id,account,status,created_at}}`。随后单独登录。账号为 3–32 位 ASCII 字母、数字或下划线；密码为 12–128 个 Unicode 字符，不能包含控制字符。 |
| `POST /api/v1/auth/login` | 无鉴权。`{account,password}` → 200 `{access_token,expires_in,refresh_token,user}`。`expires_in` 单位为秒，当前为 900。 |
| `POST /api/v1/auth/refresh` | 无 access token 要求。`{refresh_token}` → 200，返回结构与登录相同。 |
| `GET /api/v1/me` | 用户会话。200 `{id,account,status,created_at}`。 |
| `POST /api/v1/auth/logout` | 用户会话及 `{refresh_token}` → 204。 |
| `POST /api/v1/auth/change-password` | 用户会话及 `{current_password,new_password}` → 204。改密后重新登录。 |
| `POST /api/v1/activation-codes/redeem` | 用户会话。`{code}` → 200 `{id,code_id,code_prefix,duration,queue_position,redeemed_at,effective_at,expires_at}`。 |
| `GET /api/v1/me/activation` | 用户会话。200 `{active,expires_at,redeemed_count}`，`expires_at` 可为 `null`。 |
| `GET /api/v1/me/activation-codes` | 用户会话。用 `limit`、`offset` 得到 `{items}`，或从 `?cursor=&limit=20` 开始使用游标，得到 `{items,next_cursor}`。历史条目当前是 Go 默认大写首字母字段 `ID,CodeID,CodePrefix,Duration,UserID,QueuePosition,RedeemedAt,EffectiveAt,ExpiresAt`。 |
| `GET /api/v1/wallet` | 用户会话。200 `{available_points,reserved_points,version}`。 |
| `GET /api/v1/wallet/consumption` | 用户会话。可用 `type=text\|image\|video`、`cursor`、`limit`、RFC 3339 `from`/`to`。200 `{available_points,total_recharged_points,total_consumed_points,items,next_cursor?}`。日期筛选记录，区间 `[from,to)`，顶部统计为全局。条目含 `job_id,model,type,status,called_at,billing_unit,prepaid_points,reserved_points,due_points,actual_charged_points,charged_points,refunded_points`。 |
| `GET /api/v1/api-keys` | 用户会话。200 `{items}`，字段见下文，列表加 `consumed_this_month`（UTC 月）。 |
| `POST /api/v1/api-keys` | 用户会话。`{alias,allowed_offering_ids,points_limit,expiration_mode,expires_at?}` → 201 Key 元数据及一次性 `secret`。 |
| `POST /api/v1/api-keys/{id}/pause`、`POST /api/v1/api-keys/{id}/resume`、`DELETE /api/v1/api-keys/{id}` | 用户会话。分别暂停、恢复、撤销，无请求体，成功 204。 |
| `GET /api/v1/api-keys/{id}/usage` | 用户会话。200 `{items:[{offering_id,public_model_id,jobs,charged_points,refunded_points}]}`。 |
| `GET /api/v1/api-keys/{id}/jobs` | 用户会话。`cursor`、`limit` → 200 `{items,next_cursor}`。条目有 `id,public_model_id,type,status,created_at,charged_points,refunded_points`，`type` 为原始能力值，包含文本任务。 |
| `POST /api/v1/invite-codes`、`GET /api/v1/invite-codes` | 用户会话。创建 `{note?}` → 201 元数据和一次性 `secret`；列表 `cursor`、`limit` → 200 `{items,next_cursor?}`，条目为 `id,prefix,note?,status,created_at,invited_count`。 |
| `GET /api/v1/referrals` | 用户会话。`cursor`、`limit` → 200 `{items,next_cursor?}`，条目为 `user_id,account,bound_at`。 |

分页 `limit` 默认 20、范围 1–100，游标原样传回同一查询。积分传十进制字符串，计算用定点数，展示时区可本地化。

**会话更新。** 原生用户登录没有时间期限；`expires_in` 仅代表短期 access token 的有效秒数。冷启动、恢复使用或 access token 到期时后台刷新，不显示登录倒计时，也不因闲置退出。每个会话只允许一个在途刷新，共享结果给并发调用并原子替换两个 token。旧 refresh token 用过即失效，重放会撤销整组会话；主动退出、改密或账号停用仍会使会话失效。升级前未到期的旧会话在下次成功刷新时自动升级，已过期的旧会话不恢复。会话接口遇到 401 时可尝试后台刷新一次；刷新明确返回 401，或响应丢失且本地无法确认新 token 时再引导登录。`/v1` 的 401 应检查 Key 是否正确、暂停、撤销或过期，用户会话刷新不会更新平台 Key。网页和运营会话不变。

**会员。** `active` 和期限以服务端为准。已有有效期时，新码从当前累计到期时刻顺延。无有效期时，从兑换成功时起算。期限为 `1d`、`7d`、`1mo`、`1y`。同一码只可兑换一次。兑换响应丢失时先查状态和历史。用户可在未激活时查目录及报价，但两个凭证入口的新生成都会在服务端检查会员，一般返回 `422 GENERATION_UNAVAILABLE`。原任务仍可由满足归属校验的凭证查找或下载。

**创建 Key。** `allowed_offering_ids` 填用户目录中的 `offering_id` UUID。后续报价及生成用同一条目录记录的公开 `id` 作 `model_id`。`points_limit` 可省略，表示不设单 Key 积分上限（响应返回 `null`，仍从钱包扣费）；设置上限时为最多六位小数的正十进制字符串；`expiration_mode` 取 `permanent` 或 `at`，后者带未来的 RFC 3339 `expires_at`。最多 10 把未过期、未撤销的 Key，暂停也计入。元数据为 `key_id,alias,prefix,points_limit,consumed_points,reserved_points,status,expires_at,created_at,allowed_models_count`。平台只在创建回执返回 `secret` 原文。发送请求时用原文，管理和任务摘要路径用 `key_id`。到期、暂停或撤销会使 Key 无法访问 `/v1`；所有者可继续使用用户会话查看历史，亦可用本人会话刷新和下载自己已有的媒体任务。

## 3. 目录、报价和生成的路径

| 用途 | 用户 access token | 平台 Key | 成功响应 |
|---|---|---|---|
| 模型列表 | `GET /api/v1/models?capability=...`，筛选可省略 | `GET /v1/models` | 用户侧 `{items:[{id,offering_id,name,description?,capability,modes,parameters,price:{unit,rule,max_points?}}]}`；Key 侧 `{object:"list",data:[{id,object:"model"}]}`，仅授权且仍上架的模型。 |
| 模型详情 | `GET /api/v1/models/{id}` | `GET /v1/models/{id}` | 用户侧为单条完整目录记录；Key 侧只返回 `{id,object:"model"}`。 |
| 媒体报价字段 | `GET /api/v1/models/{id}/quote-parameters` | `GET /v1/models/{id}/quote-parameters` | 200 `{parameters:{字段名:{values:[...]}},video_reference_image}`，数字字段为 `{minimum?,maximum}`。Key 只能读取已获授权且仍上架的型号。 |
| 报价 | `POST /api/v1/quotes` | `POST /v1/quotes` | 201 `{id,model_id,quoted_points,max_points,expires_at}`。 |
| 提交 | `POST /api/v1/generations` | `POST /v1/generations` | 200 JSON（媒体）或 200 SSE（文本）。 |
| 任务状态 | `GET /api/v1/generations`、`GET /api/v1/generations/{id}` | `GET /v1/generations/{id}` | 用户会话列表为媒体任务 `{items,next_cursor}`，查询可选 `type=image\|video`、`cursor`、`limit`。详情支持文本及媒体任务。Key 仅能查由该 Key 自己提交的任务。 |
| 刷新任务 | `POST /api/v1/generations/{id}/refresh` | `POST /v1/generations/{id}/refresh` | 204，无请求体。该状态只表示刷新动作完成。 |
| 下载 | `GET /api/v1/generations/{id}/content` | `GET /v1/generations/{id}/content` | 200 二进制，合法单段字节范围 `Range` 可返回 206。 |

路径 `{id}` 在模型路径是公开模型 ID，在任务路径是平台 `job_id` UUID。用户目录的 `description` 和静态 `parameters` 可用于展示；媒体表单必填项以报价字段接口为准，不从标题、描述、目录分桶或供应商示例推断。Key 模式可用同一把 Key 读取参数并提交报价；完整能力和展示售价从用户目录读取。任务详情的字段为 `id,type,model,status,charged_points,actual_charged_points,reserved_points,due_points,created_at,updated_at,download_available`，其中 `model` 是展示名。

### 五种生成模式

| Wails 模式 | 请求顶层 `capability` | 必填 `body` 字段及条件 |
|---|---|---|
| 文字生成 | `text` | `stream:true`、非空 `messages`，不传 `quote_id`。用 `role` 和 `content` 传消息。 |
| 文生图 | `image_generation` | 非空 `prompt`、该型号全部报价字段（如契约规定 `n:1`，就必须传 `n:1`）；需要 `quote_id`。 |
| 图生图（参考图编辑） | `image_edit` | 非空 `prompt`、一张 `image`、该型号全部报价字段；需要 `quote_id`。 |
| 文生视频 | `video_generation` | 非空 `prompt`、该型号全部报价字段；若报价契约有 `count`，传同值 `duration`；不传 `image`。需要 `quote_id`。 |
| 图生视频（单参考图） | `video_generation` | 同文生视频，另传一张 `image`。仅在确认该型号的 `video_reference_image:true` 后展示入口，不存在 `image_to_video` 能力值。 |

图生图和图生视频的 `body.image` 都是一张 PNG、JPEG 或 WebP 的标准 Base64 字符串，无 Data URL 前缀、无换行。Wails 侧发 JSON；不接受本地路径、远端 URL、multipart、数组、首尾帧或参考音视频字段作为这一输入。图片不进入报价，但参与幂等校验，修改图片须作为新请求。生成 `body` 上限 1 MiB，Base64 编码后需留出提示词和参数空间。若旧部署或报价字段响应未提供 `video_reference_image:true`，不要根据型号名称推断图生视频能力。

### 媒体报价和提交

Gemini 图片预览型号 `gemini-3-pro-image-preview` 和 `gemini-3.1-flash-image-preview` 在对应能力已上架且获授权时，沿用上表的 `image_generation` / `image_edit` 请求。客户端仍传 `prompt` 和报价字段（目前固定单张 `n:1`），图生图另传 `body.image`，不需要传 `contents`、`inlineData`、`generationConfig` 或 Gemini 密钥。转译由服务端完成，采用单张 1K 方图；任务状态及结果下载与其他图片型号一致。其他 Gemini 型号不能仅凭名称推定已接入。

1. 选择已上架模型和具体参数。`POST …/quotes` 发送 `{"model_id":"<公开ID>","parameters":{...}}`。每个报价字段均须提供，只接受约定的枚举字符串或正整数，不能添加未知字段；没有字段时传 `"parameters":{}`。报价通常有效 5 分钟，价格版本更早失效时会缩短，以回执 `expires_at` 为准。
2. `POST …/generations` 带 `Idempotency-Key`，发送 `{"model_id":"<公开ID>","capability":"image_generation","quote_id":"<报价id>","body":{"prompt":"...",...}}`。`body` 必须为对象，参数与报价匹配。`body.model` 由服务端填写，客户端不得传。视频用 `parameters.count`（正整数秒）报价，对应同值 `body.duration` 生成；服务端也识别 `body.seconds` / `body.count`，但禁止同时提供多个别名。报价未声明 `count` 时，不自行加时长。报价绑定用户及调用身份，一次性消费；使用签发该报价的同一用户身份或同一把 Key 提交。
3. 媒体 JSON 为 `{job_id,replayed,status,output?}`，若已就绪会含 `output:{download_available:true}`。保存 `job_id`；`running` 时按退避间隔调用刷新，再用对应鉴权的 GET 详情读取当前状态。刷新本身返回 204。不要在每次刷新时生成新报价。
4. 平台下载有效期暂设为结果观测后 3 天，最后 1 天提醒；这是平台允许读取上游结果的窗口，不是 AICost 的资源保存保证。服务端不落盘、不缓存媒体；只在查询任务状态/结果引用以及客户端主动下载时发起轻量上游 API 请求。只有客户端主动下载才传输媒体字节，且只在请求内存中短暂经过，不持久化。建议客户端尽早下载并自行保存。图片响应按实际字节校验；视频下载时按容器结构校验。404 可表示上游已清理/链接失效、平台窗口到期或不属于当前身份。另一把 Key 即使同属一人也不能下载原 Key 的任务。

### 文本 SSE 和 Skill

文本 `POST …/generations` 同样带 `Idempotency-Key`，省略 `quote_id`。`body.stream` 必须为 `true`，`body.messages` 为非空数组，最多 256 条。跨型号建议只传文本内容的 `user` / `assistant` 消息和可选、位于开头的 `system` 消息。需设置输出上限时只传该型号支持的 `max_tokens` 或 `max_completion_tokens` 其中一个；直配文本合同未传时由服务端补默认上限。服务端在 Chat 请求中设置 `stream_options.include_usage=true`。需要服务端手册时，顶层传 `skill.stage`，可在调用目录后附 `skill.option_ids`，例如 `{"stage":"storyboard","option_ids":["story.wuxia"]}`。具体字段和兼容规则见 [Skill 查询与调用 API](Skill查询与调用API.md)。服务端组装并前置 `system` 消息，原始消息数须少于 256。媒体提交省略 `skill`。

先检查 HTTP 状态和 `Content-Type`。流开始前的失败为 JSON，可能同时带 `job_id,status`。流开始后以 SSE 事件表达平台结果。以空行分帧，兼容 LF/CRLF、注释及多行 `data:`，增量用 `choices[].delta` 更新预览；允许只带 `usage` 且 `choices` 为空的帧。服务端允许每个上游帧至 256 KiB，例如 Go `Scanner` 可将单行上限设到 512 KiB 并另限整帧。Wails 通过 Go 发送 POST 并读取响应体，前端接收每条增量与终态。为生成配置独立于普通 JSON 请求的等待时限，图片上游超时为 160 秒，提交后的服务端工作窗口为 3 分钟。

```text
data: {"choices":[{"delta":{"content":"场景开头"}}]}

data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25}}

data: [DONE]

event: result
data: {"job_id":"<UUID>","replayed":false,"status":"succeeded"}

```

收到 `[DONE]` 只结束上游文本增量。继续读平台 `event: result` 或 `event: error`。`result.data` 使用媒体相同的提交结果结构，按 `status` 决定完成或待结算。`error.data` 为 `{error:{code,message},job_id,status}`，例如已显示文本但账单暂不可核验时为 `RECONCILIATION_REQUIRED`。上游帧的模型名和 ID 如有返回，仅作上游元数据。界面用提交时的公开模型 ID 和平台事件的 `job_id`。流中断、EOF 前缺少平台事件时，把结果标记为待确认，保留已收到的文本草稿。幂等重放只给平台 `result` 及原任务状态，不补发历史文本增量、usage 或 `[DONE]`。服务端可以在客户端断开后继续核对用量。客户端取消只停止本地等待。

## 4. 重试、账务和界面状态

- 每个逻辑生成先持久化一个随机 UUID 作为 `Idempotency-Key`。服务端接受 1–128 字节、无首尾空白或换行的值。重试时保留相同的认证身份、`model_id`、`capability`、`quote_id`、`body` 和 `skill`。重放返回相同 `job_id` 及 `replayed:true`。同一用户下相同键若更换 Key、请求内容或报价，会返回 409。即使报价现已过期，已记录的原请求仍可按原身份与参数重放。
- 连接超时、断流、502/503 或未知响应时，优先用已收到的 `job_id` 查任务。无 `job_id` 时用原请求重放确认，限制重试次数并退避。`submit_unknown` 等待后台核对，重新点击应提示已有任务。仅在确认请求未受理、需要改参数或发起真正的新任务时重新报价及生成幂等键。
- 按次 `request`、按秒 `second`、按 Token `token`、阶梯/动态 `tiered` 是四种独立规则；按目录 `price.unit` 展示，不按生成模式猜测。当前账单计价版本：按次/按秒提交前预占估算额（按次文本也预占，但没有报价接口）；Token/阶梯不预占，提交时仍需正数可用积分。已上架历史版本按其锁定规则执行。
- `quoted_points` 是估算，`max_points` 用于报价和 Key 准入，不是实际账单计价版本的实扣封顶。`prepaid_points` 是历史初始预占，`reserved_points` 是当前预占，`due_points` 为已核实应扣，`actual_charged_points` 才是实扣；`null` 表示尚不能确认已扣，不等于零积分。按次/按秒实扣可超估算，结算后钱包可用余额可能为负；未预占类余额不足或 Key 额度不足时可进入 `settlement_pending`。一次任务只结算一次；估算的释放不是另一次客户退款，上游退款也不等于平台已发生退款流水。详情见[模型能力与计费契约](模型能力与计费契约.md#四种独立计费规则)。

| `status` | 建议展示及动作 |
|---|---|
| `reserved`、`queued`、`submitting` | 已受理或提交中。等待并查询原任务。 |
| `running` | 生成中。按退避间隔刷新媒体任务并检查可下载标记。 |
| `submit_unknown` | 提交结果待核对。保留原任务、幂等键和错误码。 |
| `settlement_pending` | 结果已核实或待扣费。展示 `due_points`，实际扣费以 `actual_charged_points` 为准；若 `download_available` 为真，可先下载。 |
| `succeeded` | 生成已完成。媒体如可下载则保存，下载期过后显示已过期。 |
| `failed` | 任务已失败。是否另发新任务由用户明确操作。 |

| HTTP 状态和代码 | 客户端处理 |
|---|---|
| `401 UNAUTHORIZED` | 区分会话与 Key，按上文恢复或提示更换 Key。 |
| `404 NOT_FOUND` | 区分旧路由、模型不在白名单、任务归属或下载状态。 |
| `402 INSUFFICIENT_POINTS` | 提示钱包积分不足，查余额。 |
| `409 LIMIT_REACHED` | 提示 Key 额度不足，查 Key 用量及在途任务。创建 Key 时也可能表示达到数量上限。 |
| `409 IDEMPOTENCY_CONFLICT` | 停止自动重试，核对原始调用身份、报价和参数。 |
| `409 CONFLICT` | 刷新任务或资源状态后按实际状态处理。 |
| `422 INVALID_INPUT`、`INVALID_CODE` | 校验请求、枚举、成员字段或兑换码。 |
| `422 PRICE_UNAVAILABLE`、`GENERATION_UNAVAILABLE` | 查当前目录/报价和会员状态。生成失败的通用代码也用于报价失效、模型能力不匹配等情况。 |
| `429 RATE_LIMITED` | 降低频率并退避。 |
| `502 RECONCILIATION_REQUIRED`、`UPSTREAM_ERROR`，`503 GENERATION_UNAVAILABLE`、`MODEL_UNAVAILABLE` 或 `500 INTERNAL_ERROR` | 保存任务上下文，查原任务并按幂等规则处理。 |

## 5. 最小 curl 联调

以下命令需要 `curl`、`jq` 和 `uuidgen`。`BASE` 设为平台 HTTPS 基址，`ADS_KEY` 从凭证库或当前 Shell 读取。先获取目录。图片参数从用户会话的报价字段接口获取，填入 `PARAMS`（只含审核字段的 JSON 对象），`MODEL` 使用实际允许的文生图公开 ID。本例的最后一条提交会产生真实用量。

```bash
curl -fsS "$BASE/v1/models" -H "Authorization: Bearer $ADS_KEY"
curl -fsS "$BASE/api/v1/models/$MODEL/quote-parameters" \
  -H "Authorization: Bearer $ACCESS_TOKEN"

QUOTE=$(jq -nc --arg model "$MODEL" --argjson p "$PARAMS" \
  '{model_id:$model,parameters:$p}' |
  curl -fsS "$BASE/v1/quotes" -H "Authorization: Bearer $ADS_KEY" \
    -H 'Content-Type: application/json' --data-binary @-)
QUOTE_ID=$(jq -er .id <<< "$QUOTE")
REQUEST=$(jq -nc --arg model "$MODEL" --arg quote "$QUOTE_ID" --argjson p "$PARAMS" \
  '{model_id:$model,capability:"image_generation",quote_id:$quote,
    body:($p + {prompt:"清晨薄雾中的山间古镇"})}')
IDEMPOTENCY_KEY=$(uuidgen)

curl -sS --fail-with-body "$BASE/v1/generations" \
  -H "Authorization: Bearer $ADS_KEY" -H 'Content-Type: application/json' \
  -H "Idempotency-Key: $IDEMPOTENCY_KEY" --data-binary "$REQUEST"
```

将返回的 `job_id` 保存到 `JOB_ID`。任务运行中时执行刷新。成功后下载，示例文件名留待检查 `Content-Type` 后再确定后缀。

```bash
curl -fsS -X POST "$BASE/v1/generations/$JOB_ID/refresh" \
  -H "Authorization: Bearer $ADS_KEY"
curl -fsS -D - "$BASE/v1/generations/$JOB_ID/content" \
  -H "Authorization: Bearer $ADS_KEY" -o result.download
```

有已上架文本型号后，同一生成路径可用 `curl -N` 查看完整 SSE。例如请求体为 `{"model_id":"<已上架的文本ID>","capability":"text","body":{"stream":true,"messages":[{"role":"user","content":"写一句开场白"}]}}`。同样传 Bearer、JSON 内容类型和新的 `Idempotency-Key`，观察 `[DONE]` 之后的 `event: result` 或 `event: error`。

## 6. 联调基线和当前限制

- 2026-12-18 共享测试环境只读预检确认，已上架的仅有 `gpt-image-2` 和 `qa1217-verified-video`，分别有历史真实图片和视频交付、下载及唯一结算记录。`qa1217-visible-text` 和 `gpt-image-2-4k` 仍是草稿。上架、Key 白名单及审核参数可变，接入时实时查询目标部署。新计价版本的真实扣款、Windows Wails 包和部署后的 HTTPS/SSE 全链路仍待验证。[测试验收日志](测试验收日志.md#2026-12-18-逐模型加价扣费明细及-skill-分类复验)
- 真正的文本上游调用已有直连记录，平台 SSE 的文本、usage、`[DONE]` 和 `result` 已用本地模拟上游验证。共享测试目录当前未上架文本型号，文本真实平台结算及 Skill 上游联动仍待验收。仅收到上游 `usage` 无法确认扣款。[测试验收日志](测试验收日志.md#2026-12-17-晚间三端复验)
- 服务端有单源图编辑及开关受限的单图生视频链路。Wails 形状的本地 HTTP 夹具已覆盖五种模式，包括图生图 PNG、图生视频刷新及 MP4 下载；这不是实际供应商生成或钱包扣费证据。实际型号的编辑、图生视频和新版实扣以目标部署与后续验收为准。首尾帧与多素材不是本接口承诺。[图片适配器](../project/internal/aicost/image.go#L152) · [刷新实现](../project/internal/generation/dispatch_result.go#L143) · [测试验收日志](测试验收日志.md#2026-12-18-按功能续测台账)
- 文本重放不补发流，媒体刷新 204 后读任务详情。部分历史图片 `submit_unknown` 无可恢复结果，历史视频也有过尚未入账的记录，应保留原任务 ID 供对账。[生成路由](../project/internal/httpapi/generation_routes.go#L35) · [测试验收日志](测试验收日志.md#2026-12-17-晚间三端复验)

核对入口包括 [业务路由挂载](../project/internal/httpapi/business_router.go#L64)、[认证路由](../project/internal/httpapi/auth_routes.go#L76)、[报价参数和模型目录](../project/internal/httpapi/public_model_routes.go#L15)、[生成服务](../project/internal/generation/service.go#L106)、[用户任务投影](../project/internal/jobs/read_repository.go#L14) 及 [结算逻辑](../project/internal/generation/postpay_settlement.go#L50)。
