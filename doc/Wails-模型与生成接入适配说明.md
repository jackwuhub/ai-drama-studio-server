# Wails 模型与生成接入适配说明

本文交给维护 Wails 客户端的开发助手，指导适配平台公开模型目录、文本和媒体生成、任务查询与账务展示。远程 Skill 的调用点矩阵见 [Wails Skill 接入说明](Wails-Skill接入说明.md)。接口细节以 [客户端 API 接入指南](API接入指南.md) 和实时返回的模型配置为准。

## 1. 适配范围

在 Wails 仓库先定位现有模型选择、Go 请求层、流式读取、素材上传、任务持久化、下载和积分展示的实际调用点，再修改并补测试。保留项目数据、提示词编排、断点与结果校验。不要在客户端保存供应商密钥或推算实际扣费。不要部署服务、提交凭据或为验收发起付费生成。

统一公网源地址为 `https://api.yuchuangworks.com`。仅使用正常验证证书的 HTTPS。OpenAI SDK 的 base URL 为 `https://api.yuchuangworks.com/v1`，Anthropic 和 Gemini SDK 按各自协议从源地址拼接路径，避免重复 `/v1`。客户端请求只面向平台。

## 2. 凭证与模型发现

- 登录 Token 用于 `/api/v1` 的账户、钱包、任务、Skill 目录。登录 `POST /api/v1/auth/login`，后台用 `POST /api/v1/auth/refresh` 刷新；成功后同时保存新 access/refresh token。并发刷新合并为一次，断网不清除会话。退出、停用或撤销后重新登录。
- 平台 API Key 由用户在网页创建并在 Wails 手动填写，用于模型发现和生成。不要把登录 Token 当平台 Key。凭证使用系统安全存储，不写日志、项目文件或错误上报。
- `GET /v1/models` 使用 `Authorization: Bearer <平台 API Key>`。读取 `data[].id` 作为公开调用名。`GET /v1/models/{id}` 获取该模型详情，路径段进行 URL 编码。不要使用展示名、`offering_id` 或供应商私有 ID 发生成请求。
- Key 可能只授权部分模型。401 提示检查 Key，200 空列表提示暂无可用模型。模型变更后重新获取；不能把目录中的展示参考价当成交付保证。

```http
GET /v1/models
Authorization: Bearer <平台 API Key>
```

## 3. 根据模型详情选择协议

读取 `modes`、`api[]`、`parameters`、`parameter_pairs`、`max_output_tokens`，以及各接口的 `media_inputs`、`image_upload`、`video_uploads`。字段可能缺省。以实际返回的枚举、范围、默认值、组合和素材限制构建表单。只展示已公布的模式；同一模型可能有多个模式。`api[].protocol` 和 `endpoint` 决定请求格式与地址，`mode` 决定原生或有限转换，`streaming` 和 `async` 决定是否支持流及任务回执。

| 场景 | 请求方式 | 注意 |
| --- | --- | --- |
| 文本 | 模型公布的 Chat、Responses、Messages 或 Gemini 路径 | 按所选协议组装和读取，不能只看模型名称 |
| 文生图 | `POST /v1/images/generations`，JSON | 无参考图，或使用模型公布的 Gemini 图片端点 |
| 图生图 | `POST /v1/images/edits`，multipart | 上传原图；Gemini 图片使用对应 `generateContent` 的内联图片 |
| 文生视频 | `POST /v1/videos`，JSON | 不上传参考素材，按配置填写时长与分辨率 |
| 图生视频 | `POST /v1/videos`，multipart | 按公布的 `images`、`start_frame` 等素材字段上传 |
| 视频生视频 | `POST /v1/videos`，multipart | 仅在模型支持 `videos` 时显示；超分另按专用契约处理 |

上传字段、数量、格式、大小及组合以模型详情为准。视频 `seconds`、`duration`、`count` 同时最多传一个；视频 `count` 表示秒数。不要把图片数量 `n` 当秒数。文生图与图生图必须选对应端点。普通扩展参数可按同协议透传，平台保留鉴权、账务和资源安全限制，最终支持情况由服务端及上游决定。

临时素材托管由平台服务端处理。Wails 保持默认文生视频流程，未上传素材时仍向 `/v1/videos` 发送 JSON。用户选择参考素材后，使用 multipart 上传原文件，并按模型公布的字段填写，例如视频素材字段为 `videos` 时上传 MP4 文件。不要把本机路径或临时签名地址填入请求，也无需在客户端配置托管密钥。服务端在上游需要 URL 时校验、暂存并生成短期 HTTPS 地址。输入素材和生成结果的下载流程保持独立。

## 4. 文本请求与流

以下示例仅适用于模型公布了 Chat 协议的情况。

```http
POST /v1/chat/completions
Authorization: Bearer <平台 API Key>
Content-Type: application/json
Idempotency-Key: <本次逻辑调用唯一编号>

{"model":"<公开模型调用名>","messages":[{"role":"user","content":"写一句开场白"}],"stream":false}
```

Chat 非流式读取 `choices[0].message`，流式读取 SSE 的 `choices[].delta`，处理工具调用分片及 `[DONE]`。仅在 `api[].streaming` 为真时启用。Responses 解析 `output[]` 或对应流事件；Messages 解析 `content[]` 或其事件；Gemini 使用 `generateContent` 或公布的 `streamGenerateContent`。不要把不同协议的事件当作同一种文本增量。

Chat 的 `tools`、`reasoning_effort` 等普通参数按模型支持情况传递。内联图片仅在支持对应输入的协议中发送，平台对 PNG/JPEG/WebP 和单图大小有校验，当前单图上限 512 KiB。不要传远程图片 URL 或供应商 `file_id` 来替代内联图片。

## 5. 图片与视频交付

文生图示例仅适用于公布了该接口的模型。

```http
POST /v1/images/generations
Authorization: Bearer <平台 API Key>
Content-Type: application/json
Idempotency-Key: <本次逻辑调用唯一编号>

{"model":"<公开模型调用名>","prompt":"雨中的老车站","n":1}
```

OpenAI 图生图使用 multipart 的 `model`、`prompt`、`image` 文件字段。视频 JSON 示例仅在允许 5 秒时使用。

```http
POST /v1/videos
Authorization: Bearer <平台 API Key>
Content-Type: application/json
Idempotency-Key: <本次逻辑调用唯一编号>

{"model":"<公开模型调用名>","prompt":"镜头缓慢推进","seconds":5}
```

需要参考视频且模型公布 `videos` 上传字段时，可使用下例。秒数须符合模型配置。

```bash
curl 'https://api.yuchuangworks.com/v1/videos' \
  -H "Authorization: Bearer $PLATFORM_KEY" \
  -H "Idempotency-Key: $REQUEST_KEY" \
  -F "model=$VIDEO_MODEL_ID" -F 'prompt=保留运动轨迹，改为夜景' \
  -F 'seconds=5' -F 'videos=@./source.mp4'
```

图片或视频可能直接返回完成结果，也可能返回 `202`。保存响应 `task_id`、视频 `id` 或 `X-Generation-Job-Id`，以及本次幂等键和所属账号。图片若返回 `data[0].b64_json`，立即校验并保存图片字节；Gemini 使用对应的 `inlineData`。同步内联结果不保证后续可下载，幂等重放也不会再次返回图片字节。若返回平台内容 URL，按平台来源校验后下载，不向其他域名转发 Key。

```http
GET /v1/images/generations/{任务ID}
GET /v1/images/generations/{任务ID}/content
GET /v1/videos/{任务ID}
GET /v1/videos/{任务ID}/content
Authorization: Bearer <平台 API Key>
```

按状态查询原任务，成功后读取结果 URL 或内容接口。按 `Content-Type` 保存文件；设置轮询退避、取消及断点恢复。任务状态和结算状态独立，交付成功后无需等待账单。实际时长、分辨率或画幅与请求不同不直接判失败，记录实际结果参数并验证文件有效。不要因为下载暂时不可用重新提交生成。

登录态任务中心可统一查询图片和视频，适合恢复本地列表。

```http
GET /api/v1/generations?type=media&limit=20
Authorization: Bearer <登录 access_token>
```

详情 `GET /api/v1/generations/{任务ID}`，有 `download_available: true` 时可用 `GET /api/v1/generations/{任务ID}/content` 下载。分页携带 `next_cursor`，筛选条件保持一致。查询仅限当前登录账号的任务。

## 6. 积分与账务

- 客户端用 `GET /api/v1/wallet` 和登录 Token 显示 `available_points`、`reserved_points`，按十进制字符串处理。消费明细用 `GET /api/v1/wallet/consumption`。
- 模型目录的起步价和估算价只供展示。文本按 Token 或档位，图片按张或按次，视频可能按秒或按次。模型价格可能变化，客户端不自行按供应商报价计算实扣。
- 平台对媒体先预占；可信响应可用于快速扣款，最终按核实的笑笑原单和接单时冻结的加价比例处理。文本 Token 请求不按理论最大输出预占。任务交付、账单核实与积分入账分别更新。
- 任务详情的 `delivery_status` 和 `settlement_status` 分开展示。`actual_charged_points`、`due_points` 为 `null` 时表示尚无依据，不显示为零。上游没有明确退款证据时平台不会因此自动退款。账单未出不代表免费。
- 消费明细的 `request_mode`、`media_usage` 等字段可能缺失；图片张数、计费秒数和视频实际秒数分开展示。客户端不以这些字段自行修改余额。

### 拉取模型价格与单次报价

平台 Key 的 `GET /v1/models` 和 `GET /v1/models/{id}` 返回窄模型目录，**不返回价格字段**。Wails 需要展示模型参考价时，使用登录 Token 查询用户目录。

```http
GET /api/v1/models
Authorization: Bearer <登录 access_token>
```

```http
GET /api/v1/models/{模型ID}
Authorization: Bearer <登录 access_token>
```

列表读取 `items[]`，详情读取模型的 `price`。用公开调用名匹配模型，最终可调用范围仍以当前平台 Key 的目录为准。用户目录可能包含 `callable: false` 的模型，不应据此发起生成。

- `price.unit` 表示计费单位，`price.rule` 是展示文案。图片和视频若返回 `price.starting_points`，按对应单位显示起步参考积分。字段缺失显示暂无参考价。
- 动态文本模型可能返回 `price.tiered_estimate`，其中 `points` 对应 100 万 Token，并附示例输入、输出 Token 数和请求数。它是指定样例的参考值，不能作为固定单价或实扣。
- 价格随平台调整变化，刷新目录时同步刷新展示。不要解析展示文案来计算余额，也不要把上游成本或目录起价当作本次费用。

如需按本次媒体参数查看报价，可用当前平台 Key 请求报价接口。先读取可用报价参数及组合，再提交参数对象。

```http
GET /v1/models/{模型ID}/quote-parameters
Authorization: Bearer <平台 API Key>
```

```http
POST /v1/quotes
Authorization: Bearer <平台 API Key>
Content-Type: application/json

{"model_id":"<视频公开调用名>","parameters":{"count":5,"resolution":"720p"}}
```

示例仅在该模型允许上述参数和值时适用。报价接口使用 `count` 表示视频秒数；图片按其允许的数量和参数填写。只传报价参数，不传提示词、文件或 `skill`。参数以 `quote-parameters` 返回的 `parameters`、`parameter_pairs` 为准。并非所有文本模型都支持生成可确定的单次报价，无法报价时保留按实际用量结算的说明。

成功返回 201，读取 `quoted_points`、可选 `reserve_points`、`catalog_estimated_points` 和 `expires_at`。这些字段分别是报价估算、预占估算、目录估算，缺失时不填零。报价不会发起生成；直接调用标准生成接口无需先报价。参数变动或报价过期时重新报价。最终实扣以平台账务记录为准。

## 7. 重试与恢复

每个新的逻辑生成请求创建并持久化一个 `Idempotency-Key`，长度不超过 128 字符。收到任务 ID 后优先查原任务。网络超时、断流、提交结果未知或 `reconciliation_required` 时，不换键自动重发，不切换协议重发。没有任务 ID 时保留原键与错误信息，提示用户核对原单。`prior_usage_pending` 表示前次请求仍待确认，不等于余额耗尽。明确的参数错误可修改后由用户发起新的请求。

## 8. 远程 Skill

只在经核对的文字编排调用点，通过 `POST /v1/chat/completions` 顶层 `skill` 传场景、来源和选项。目录与样图使用登录 Token，文字调用使用平台 Key。最终图片和视频请求不带 `skill`。不要将复核、翻译、修复等同阶段子调用全部自动加上 Skill。具体场景与无费用复测见 [Wails Skill 接入说明](Wails-Skill接入说明.md)。

## 9. 验收

用模拟 HTTP 和本地文件验证以下情况，并列出实际修改的 Wails 调用点。

1. 模型列表和详情按 Key 加载，正确区分同名模型、协议、模式和参数限制。
2. 文本非流式、SSE、取消和断流分别按协议处理，工具调用不丢失。
3. 文生图与图生图使用正确请求体；文生视频与素材视频按配置上传。验证同步内联、异步轮询、下载和重启恢复。
4. 模拟已交付但待结算、已扣费但交付失败、余额不足、上游明确错误和未知提交，确认没有重复付费请求或虚构退款。
5. 验证登录刷新并发、Key 与登录 Token 隔离、无效素材提示、Skill 只在指定文字调用点启用。

交付测试结果及未验证项。模拟通过不代表真实付费生成已验收。
