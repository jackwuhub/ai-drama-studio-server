# 客户端 API 接入指南

本文描述接口；客户端和网页的功能边界见[项目文档](项目文档.md)，实际线上版本见[发布版本与运维手册](发布版本与运维手册.md#服务器版本台账)。

**公网 API 地址：`https://api.yuchuangworks.com`。** 下文路径都拼接到这个地址。只通过证书校验通过的 HTTPS 连接发送密码、Token 或 Key；不要改用 HTTP 或关闭证书校验。示例中的 `<…>` 要替换为实际值。

非流式文本异步批量接口属于受开关控制的新增能力，**当前生产未开放**。开发及集成可参考[异步 HTTP 约定](目录定价与异步生成交付.md#异步-http-约定仅在启用后)。

运营手动同步 `POST /api/v1/admin/upstream/models/sync` 的返回结构不变。服务端开启同单位自动调价时，同步也会尝试更新现有售价；`published_automatically: false` 仍表示不会自动上架新模型，不代表没有更新现有售价。

客户端有两种独立凭证：**登录 Token** 用于账户、积分、激活、任务和 Skill 列表；**用户手动填写的平台 API Key** 用于获取模型、获取模型配置和发起生成。注册和创建 API Key 都在用户网页平台完成，客户端不做这两件事。

登录态 `GET /api/v1/wallet/consumption` 可按 `api_key_id`、`offering_id`、类型和时间筛选明细；模型筛选选项取响应中的 `model_filters`（`offering_id` 用于请求，`model` 用于展示）。选项来自当前账号的历史任务，不随明细筛选改变；余额与积分分布也仍为整个账号。分页应沿用同样的筛选。

网页展示和时间筛选统一使用北京时间（UTC+8），API Key 的 `consumed_this_month` 也按北京时间自然月统计。接口仍使用带时区的时间戳；提交时间范围时可传 RFC 3339 的 `+08:00` 或等价的 `Z`，不要省略时区。

使用平台 API Key 发起生成不要求账号拥有激活权益；仍要求账号和 Key 启用、Key 已授权所选模型，且额度与钱包满足该次请求。仅用网页登录会话直接发起生成时，原有激活规则不变。

**平台网页的 Key 模型授权：** 创建时不选模型，默认可调用所有当前及未来已发布且可调用的公开模型；选了模型则仅授权所选模型。下架后不能发起新调用；旧 Key 保持原授权不变。

管理接口（使用登录凭证）：`POST /api/v1/api-keys` 省略 `allowed_offering_ids` 或传 `[]` 表示全部；`PATCH /api/v1/api-keys/:id/models` 省略该字段则不改变授权，显式传 `[]` 才切换为全部，非空数组按模型商品 ID（`offering_id`，不是公开调用名）限定授权。不接受 `null`。Key 列表、创建响应和 `GET /api/v1/api-keys/:id/models` 返回 `model_access_mode`：`all` 或 `allowlist`。`allowed_models_count` 是显式配置的数量，不是 `all` 模式下实时可用的模型数量。

## 1. 模型获取

用户登录态模型目录及详情可能返回 `price.tiered_estimate`，是已上架动态文本模型在短上下文、默认服务档、无缓存的样例下，按当前上架价目计算的最低参考积分。`points` 对应 100 万 Token，`input_tokens_per_request`、`output_tokens_per_request` 和 `requests` 描述示例组成。缺少可信参考时不返回；这不是固定售价、应扣金额或最低消费，不用于客户端计算扣费。

用户在客户端填入平台 API Key 后，用 **OpenAI 兼容模型列表**加载该 Key 能看到的模型。自家客户端只需拉这一个列表，不必按模型协议分别查询。

```http
GET /v1/models
Authorization: Bearer <平台 API Key>
```

响应为 `{"object":"list","data":[…]}`。`data[].id` 是 **API 调用名**，例如 `gpt-6.1-terra`，不是内部 `mdl-…` ID。用这个值查详情、填 `model`，或替换 Gemini 路径中的模型部分。`401` 表示 Key 无效或不可用；`200` 但列表为空，表示该 Key 没有可用模型。不要用登录 Token 重试。

同名只有一个时默认不编号；有多个时目录显示 `-01`、`-02` 等稳定编号。首次发布时的无编号名称仍指向原模型，不会在下架后改指其他线路。已分配编号不因下架而重排；内部旧 ID 可用于旧请求兼容，不再在目录中展示。

第三方 Anthropic SDK 也可请求 `GET /v1/models`，改用 `x-api-key` 加 `anthropic-version: 2023-06-01`，返回 Anthropic 分页格式，只列支持 Messages 的模型。Gemini 模型发现也使用上面的平台列表，不使用 `/v1beta/models` 列表。

## 2. 模型配置获取

用户选中某个模型时，读取该模型的公开配置，用于决定显示哪些协议、参数和素材输入框。下文 `<模型ID>` 指列表返回的 API 调用名（例如 `gpt-6.1-terra` 或 `gpt-6.1-terra-02`），不要使用可能重复的展示标题。

```http
GET /v1/models/<模型ID>
Authorization: Bearer <平台 API Key>
```

| 返回字段 | 客户端怎么用 |
|---|---|
| `capability`、`modes` | 决定显示文本、文生图、图生图、视频等功能，不从型号名称推断。 |
| `api[].protocol`、`endpoint` | 选一条支持的协议，用它的路径和请求格式；路径中的 `{id}` 替换为 URL 编码后的模型 ID。 |
| `api[].mode`、`streaming`、`async` | `native` 按原协议，`text_subset` 只用基础文本，`adapted` 按公布的媒体映射。`streaming:false` 不开启流式；`async:true` 要处理任务回执。 |
| `parameters`、`parameter_pairs`、`max_output_tokens` | 按返回的枚举、范围、默认值和允许组合渲染表单；未提供的字段不要猜。 |
| `api[].media_inputs`、`image_upload`、`video_uploads`、`text_image_input` | 按当前协议的配置显示素材入口，限制类型、数量和大小。 |

例如：同一个型号若公布 Chat 支持流式、Messages 只支持基础文本且不流式，选择 Chat 才能开流。不要因为两条协议都有入口就复用同一个请求体。

## 3. 模型使用教学

**用平台 API Key 调第 2 节返回的标准端点，不先调用报价接口。** 以下是普通生成示例；使用远程 Skill 编排文字时统一走第 9 节的 Chat 入口。新生成请求建议加 `Idempotency-Key: <本次请求UUID>`；超时先查任务，不换键自动重发。

- **放行与扣费：** 可用积分不大于零，或可信的单次费用超过可用余额，拒绝新任务。按次计费（含流文本）以及以冻结规则可计算额度的媒体请求会在提交前预占适用额度；预占不是实扣。按 Token／阶梯计价的文本不按理论最大输出预占，正余额且 Key、模型和参数检查通过即可开始生成；结束后按核实的账单和冻结价格结算。实际费用超出原可用积分时，已获准的流不中止，新请求待充值恢复为正后再放行。
- **流文本断连：** 平台能确认首个上游连接在发送 HTTP 请求前失败时，会在同一个平台任务内最多再连一次，不再预占或创建第二单。若可能已经发出、已见上游响应或已输出部分文本，不盲目重发。同一幂等键复查原任务，不重播已结束的流；用户如明确另发一次新生成，用新键，第二次可能单独计费。
- **实时文本出站限流：** 启用共享额度的渠道在突发时可在原连接上短等（最多 3 秒），拿到额度后按原协议返回。平台等待超限或队列满时返回 `429 rate_limit_exceeded`，附 `Retry-After`；这是未发上游的限流响应，不是异步任务回执。不要把其他未知提交或断连按此处理。
- **按秒计费的视频：** 已启用可选时长计费规则的模型，在请求带有合法时长（或运营配置提供默认时长）时按该时长预占；未提供时长且无默认值时，不猜测时长、不预占，按核实后的原单上游账单结算。零预占不等于免费，仍需可用余额为正且符合 Key 授权与额度要求。
- **交付和结算分开：** 收到生成结果不表示扣费已完成。后台补查原单不需要客户端重发生成；上游还没出账时，任务可继续显示为待结算。

**生成参数不是配置字段白名单。** 走同协议时，未配置的普通生成扩展字段尽量保留，由上游判断是否支持；如原生 Chat 的 `reasoning_effort`。已配置约束的字段按约束校验。协议转换无法表达的字段、托管资源引用以及影响安全、计费或幂等性的保留字段不在透传范围内。新参数能发送不代表该型号一定支持，也不改变平台上传、输出、时长等硬限制。

AI 生成请求体上限为 100 MiB，包含 JSON、Base64 或 multipart 的开销；超限返回 HTTP 413。这个值不改变模型、上游或单个文件的限制。原生文本协议可提交符合协议格式的内联 Base64 图片，单图不超过 512 KiB，支持 PNG/JPEG/WebP，配置图片槽后还要遵守对应限制。不接受远程图片链接或上游 `file_id`。旧显式报价包装与视频超分继续遵循各自的业务契约。

OpenAI SDK 的 `baseURL` 为 `https://api.yuchuangworks.com/v1`；Claude、Gemini SDK 的源地址为 `https://api.yuchuangworks.com`，由 SDK 拼接版本路径。

| 用户要做什么 | 必要输入 | 选择的接口 |
|---|---|---|
| 文生文 | 用户消息或文本 | 模型公布的 Chat、Responses、Messages 或 Gemini 文本端点 |
| 文生图 | 画面描述 | `/v1/images/generations`，或该模型公布的 Gemini 图片端点 |
| 图生图 | 原图 + 修改描述 | `/v1/images/edits`，或该模型公布的 Gemini 图片端点 |
| 图生视频 | 图片或首尾帧 + 动作描述 | `/v1/videos`，选择支持对应图片输入的模型 |
| 文生视频 | 动作描述 + 模型要求的视频参数 | `/v1/videos`，不传参考素材 |
| 视频生视频 | 源视频 + 修改描述 | `/v1/videos`，选择支持 `videos` 输入的生成模型；不是超分 |

以下是普通生成场景。需要 Skill 的资产或视频，先按第 9 节编排提示词，再把结果送到对应媒体接口，不在媒体请求附加 `skill`。

### 文生文

**OpenAI Chat**：非流式读 `choices[0].message.content`；允许流式时可将 `stream` 改为 `true`。

```http
POST /v1/chat/completions
Authorization: Bearer <平台 API Key>
Content-Type: application/json

{"model":"<模型ID>","messages":[{"role":"user","content":"写一句开场白"}],"stream":false}
```

**OpenAI Responses**：按 `output[]` 解析，不依赖服务端保存历史响应。

```http
POST /v1/responses
Authorization: Bearer <平台 API Key>
Content-Type: application/json

{"model":"<模型ID>","input":"写一句开场白","store":false,"stream":false}
```

**Anthropic Messages**：非流式按 `content[]` 读取，`max_tokens` 按配置填写。

```http
POST /v1/messages
x-api-key: <平台 API Key>
anthropic-version: 2023-06-01
Content-Type: application/json

{"model":"<模型ID>","max_tokens":128,"messages":[{"role":"user","content":"写一句开场白"}],"stream":false}
```

**Gemini**：模型 ID 放在路径中。下例是文本；图片用该型号公布的图片配置。

```http
POST /v1beta/models/<模型ID>:generateContent
x-goog-api-key: <平台 API Key>
Content-Type: application/json

{"contents":[{"role":"user","parts":[{"text":"写一句开场白"}]}]}
```

如果目录提供 Gemini 流式端点，则用相同请求体请求：

```http
POST /v1beta/models/<模型ID>:streamGenerateContent?alt=sse
x-goog-api-key: <平台 API Key>
Content-Type: application/json

{"contents":[{"role":"user","parts":[{"text":"写一句开场白"}]}]}
```

### 文生图

只传画面描述，不上传源图。下面是 OpenAI Images 格式；有即时图片结果可直接保存，异步任务按第 5 节查询。

若上游同步返回图片字节、但没有可供后续读取的可信链接或任务 ID，平台在原始 `POST` 响应返回 `200` 和 `data[0].b64_json`（Gemini 使用 `inlineData`）。客户端应直接保存这些字节，即使请求了 `response_format: "url"`；这种结果不提供后续下载，幂等重放也不重传图片。收到 `202` 时才按异步任务处理。

```http
POST /v1/images/generations
Authorization: Bearer <平台 API Key>
Content-Type: application/json

{"model":"<文生图模型ID>","prompt":"一座雨中的老车站","n":1}
```

### 图生图

上传原图并描述要改什么。下面是 OpenAI Images 格式的 multipart 请求，不把本机文件路径写进 JSON。若模型公布的是 Gemini 图片端点，文生图和图生图都用 `:generateContent`，按其配置提交 `contents` 和 `generationConfig`；图生图在文本之后附加合规的 `inlineData` 源图，不调用 OpenAI 的编辑路径。

同一个公开模型名可以同时有文生图和图生图。请以模型返回的 `modes` 和 `api` 为准，不用顶层 `capability` 推断所有图片调用方式。图生图需要原图；可用格式和单文件限制以对应接口公布的 `image_upload` 为准，同时受平台总请求体上限约束。

```bash
curl 'https://api.yuchuangworks.com/v1/images/edits' \
  -H "Authorization: Bearer $PLATFORM_KEY" \
  -F "model=$MODEL_ID" -F 'prompt=改为黄昏光线' -F 'image=@./source.png'
```

### 图生视频

上传一张参考图并描述画面怎样运动。下面假设模型允许 `video_uploads.images`，且允许 5 秒；如果模型配置要求 `start_frame` 或 `end_frame`，用对应字段，不要把参考图和首尾帧字段混用。素材类型、必填字段及组合限制以第 2 节返回值为准。

以模型详情的 `modes` 为准：图片选填、且不传素材也可生成时，模型同时提供 `text_to_video` 和 `image_to_video`；图片必填时不显示 `text_to_video`。图片上传格式、单文件大小和数量上限以 `video_uploads` 为准，不从型号名推断。

```bash
curl 'https://api.yuchuangworks.com/v1/videos' \
  -H "Authorization: Bearer $PLATFORM_KEY" \
  -F "model=$IMAGE_TO_VIDEO_MODEL_ID" -F 'prompt=镜头从全景缓慢推近' \
  -F 'seconds=5' -F 'images=@./scene.png'
```

### 文生视频

只描述画面和动作，不传图片或视频。示例为允许 5 秒的普通文生视频模型。

```http
POST /v1/videos
Authorization: Bearer <平台 API Key>
Content-Type: application/json

{"model":"<视频模型ID>","prompt":"镜头缓慢推进","seconds":5}
```

### 视频生视频

上传源视频并描述要调整的内容。下面假设模型允许 `video_uploads.videos`，并要求可配置的输出秒数；是否传 `seconds` 以及可用值以模型配置为准。若只想提升源视频分辨率，应选择目录中的 `video_upscale`，它不是此模式，不使用本示例的 `prompt` 或 `seconds`。

```bash
curl 'https://api.yuchuangworks.com/v1/videos' \
  -H "Authorization: Bearer $PLATFORM_KEY" \
  -F "model=$VIDEO_TO_VIDEO_MODEL_ID" -F 'prompt=保留运动轨迹，将场景改为夜景' \
  -F 'seconds=5' -F 'videos=@./source.mp4'
```

图片和视频的异步回执可能为 `202`，记下 `task_id`；也可记录 `X-Generation-Job-Id`。这是平台任务 ID，后续统一查询。标准文本流按各自协议解析，不等待平台包装接口才有的 `result` 事件。

- 使用原提交 Key 查询 `GET /v1/images/generations/:id` 或 `GET /v1/videos/:id`。终态失败以 `status: "failed"` 和 `error.code` / `error.message` 表达，并保留平台任务 ID；`error` 仅包含固定代码与说明，不透传上游原文。终态失败本身不证明上游费用为零。
- 提交响应为 `502`、超时或 `submit_unknown` 时，不要自动换幂等键重发；已获得任务 ID 则查原任务。媒体没有可查询的上游任务 ID 时，平台保留约 15 分钟核对窗口；无用户账单而本地关单，不代表上游未接收或已取消。
- 已获得上游任务 ID 的视频，超过 60 分钟后平台降低上游查询频率，不会仅因耗时或查状态失败就把任务标为终态。此时暂不能核实交付会返回 `status: "submit_unknown"`、`delivery_status: "unconfirmed"`，继续查询原平台任务即可；有可靠进度或结果后状态会更新。

## 4. 登录

使用用户在网页平台已注册的账号。客户端不提供注册功能。

注册和修改用户名时，新账号须为 6–16 位英文字母、数字或下划线。已有的 4–5 位账号仍可正常登录。密码规则不变：6–16 个 Unicode 字符，不含控制字符。不要自动截断或改写用户输入。

```http
POST /api/v1/auth/login
Content-Type: application/json

{"account":"<账号>","password":"<密码>"}
```

`200` 返回 `user`、`access_token`、`refresh_token`、`expires_in`。客户端用 `user` 显示账号，用 `access_token` 请求下面的账户类接口。**原生客户端的用户登录不因闲置或时间到期而退出**；`expires_in` 只是短期 access token 的有效秒数。启动、恢复使用或短期 Token 到期时，客户端在后台续期，不提示用户定时重登：

```http
POST /api/v1/auth/refresh
Content-Type: application/json

{"refresh_token":"<当前 refresh_token>"}
```

同一会话只发一个在途刷新请求，成功后同时替换两个 Token。主动退出、改密、账号停用或会话撤销后才需重新登录；断网或服务暂不可用不主动清除会话。已有但未到期的旧会话会在成功刷新时升级。凭证放系统安全存储，不写日志。

用户主动退出时调用：

```http
POST /api/v1/auth/logout
Authorization: Bearer <access_token>
Content-Type: application/json

{"refresh_token":"<当前 refresh_token>"}
```

成功返回 `204`。退出登录不等于吊销 API Key。

## 5. 查询任务

**任务中心只接一个列表接口，一次查图片和视频。** 用登录 Token 查询当前账号拥有的任务，不要求重新填写原提交 Key。用另一账号的 Key 提交的任务不会出现在当前账号下。

```http
GET /api/v1/generations?type=media&limit=20
Authorization: Bearer <access_token>
```

`200` 返回 `items`、`next_cursor`、`status_counts`。`type` 区分 `text`、`image`、`video`；`status` 为任务流转状态，`delivery_status`（`pending`、`delivered`、`unconfirmed`、`failed`、`closed`）与 `settlement_status`（`awaiting_evidence`、`awaiting_bill`、`pending`、`settled`、`not_applicable`）分别说明交付和账务。`actual_charged_points` 或 `due_points` 为 `null` 代表该金额尚无依据，不是 0。存在 `progress` 时显示进度。翻页须沿用筛选条件及 `next_cursor`。

已关联上游任务 ID 的图片和视频继续按原任务状态更新，平台不会因运行过久自动关单。临时查单超时不会使原任务终止；上游没有提供百分比时，只显示状态，不推算进度。

运营端 `GET /api/v1/admin/generations` 的可选 `status_reason` 和 `review_reason` 是平台归类的原因代码，不是上游原始报错。例如 `submit_timeout_unconfirmed` 是平台未确认上游受理而结束；`charged_undelivered` 是已入账但交付未确认。用 `settlement_status` 查询财务待办；其中账务 `failed` 表示人工终止了未核实的结算，未扣款、上游费用仍未知，与任务交付状态独立。`needs_review=true` 查询与运营概览一致的交付待办；详情的 `can_close` / `can_manually_settle` 分别控制可用操作。

**点开某条任务**时，图片和视频共用详情路径。任务 ID 用列表的 `id` 或生成回执的 `task_id`；不是模型 ID 或上游任务号。

```http
GET /api/v1/generations/<任务ID>
Authorization: Bearer <access_token>
```

**下载成品**时，只有 `download_available:true` 才请求；媒体结果已按原任务验证且还在读取期限内时，不必等到账单入账。按 `Content-Type` 保存返回的二进制。图片和视频共用此路径：

```http
GET /api/v1/generations/<任务ID>/content
Authorization: Bearer <access_token>
```

## 6. 查询积分

用于客户端余额显示。使用登录 Token 查询当前登录账号的钱包，不用平台 Key。

```http
GET /api/v1/wallet
Authorization: Bearer <access_token>
```

`available_points` 是可用积分，`reserved_points` 是预占积分，按十进制字符串处理。生成结果可用与最终扣费是两个状态。客户端使用平台返回的积分及消费记录，不按上游标价、币种标签、汇率或 quota 自行计算实扣。

`GET /api/v1/wallet/recharges` 使用登录 Token 查询本人充值记录，不依赖微信支付开关。返回 `{items: [...], next_cursor?: "..."}`，下一页传 `cursor`；`source` 区分 `manual` 和 `wechat`，`points` 和可选的 `recovered_points` 为积分字符串，可选的 `paid_fen` 为人民币分。人工充值不计为线上实付。

### 网页购买积分（需启用微信支付）

以下购买接口使用用户网页登录会话，不能使用平台 API Key。`GET /api/v1/payments/status` 返回 `{ "enabled": true }` 或 `{ "enabled": false }`，关闭时不开放购买接口。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/me/recharge-packages` | 返回已上架套餐，格式 `{items: [...]}`。 |
| POST | `/api/v1/me/payment-orders` | JSON `{ "packageId": "<UUID>" }`，须带 `Idempotency-Key`。返回订单，可能暂时没有 `codeUrl`。 |
| GET | `/api/v1/me/payment-orders` | 当前用户的订单，格式 `{items: [...], next_cursor?: "..."}`。 |
| GET | `/api/v1/me/payment-orders/:id` | 查本人订单。用于付款后轮询到账；不要以客户端扫码或微信页面跳转判定到账。 |

金额字段 `basePriceFen`、`serviceFeeFen` 和 `priceFen` 分别是基础售价、平台手续费及合计，均为整数人民币分；订单按下单时的快照入账。`codeUrl` 仅在订单待付且有效时出现；请求结果不确定时，重用原幂等键，不能以新订单规避待确认状态。支付与退款回执由服务端验真，退款记录以订单详情为准。

## 7. 激活

先查当前登录账号的激活状态，客户端按 `active` 和 `expires_at` 显示，不自行计算期限。

```http
GET /api/v1/me/activation
Authorization: Bearer <access_token>
```

用户手动输入激活码后兑换。新发的激活码为 10 位英文字母或数字，兑换时不区分大小写；已发的 6 位码和历史长码仍可按原规则兑换。客户端不应将输入限制为 10 位。

```http
POST /api/v1/activation-codes/redeem
Authorization: Bearer <access_token>
Content-Type: application/json

{"code":"<激活码>"}
```

成功后刷新激活状态。激活状态与登录状态、API Key 是三件事；兑换结果不明时先查状态，不自动重兑。

## 8. Skill 获取

交给桌面开发 AI 的任务提示词及参数矩阵，见 [Wails 远程 Skill 接入提示词](Wails-Skill接入说明.md)。

**目录统一用 `GET /api/v1/skills`，携带用户登录 Token。** 不带查询参数返回阶段 `items` 和场景 `scenes`；带 `stage` 及场景所需的 `phase`、`source_mode` 或 `asset_kind` 返回 `items:[{id,kind,label,preview_url?}]`；带 `preview=<选项ID>` 返回样图字节，不与阶段参数混用。存在 `preview_url` 时用同一登录 Token 自动加载，只供展示。旧的 `/skills/stages`、`/skills/options`、`/skills/previews/:id` 和 `/v1/skills` 目录不再提供。客户端不下载私有手册正文。

## 9. Skill 调用：统一文字入口

**所有远程 Skill 都使用 `POST /v1/chat/completions`。** 通过 JSON 顶层 `skill` 参数选择场景，不为不同场景切换请求地址。服务器默认按 Wails 规则装配；不带 `skill` 时按普通聊天处理。客户端继续提供原任务契约、材料和校验，不重复附上由服务器装配的手册。示例：

```http
POST /v1/chat/completions
Authorization: Bearer <平台 API Key>
Content-Type: application/json

{"model":"<公开文字模型ID>","messages":[{"role":"system","content":"<Wails 原任务契约，不含已迁移手册>"},{"role":"user","content":"<本集原文和项目事实>"}],"stream":false,"skill":{"stage":"script","source_mode":"novel","episode":1,"option_ids":["story.drama"]}}
```

| 操作 | `skill` 参数 | 选项类型 |
|---|---|---|
| 大纲／编剧 | `stage: outline` 或 `script`；`source_mode` 可为 `novel`、`idea`、`poem`、`news`、`sequel`、`script`，默认 `novel`；编剧可传正整数 `episode`，仅 `1` 启用首集规则 | 大纲可选题材；编剧可选题材、时代、画风、摄影；成品剧本拆分／整理不接受风格选项 |
| 实体／衍生 | `stage: entities` 或 `derivatives` | 实体可选题材、画风、时代；衍生无选项 |
| 直接分镜初稿 | `stage: storyboard, phase: draft` | 无选项、不注入内置手册 |
| 定切点摄影／组内摄影切镜 | `stage: storyboard`，分别使用 `phase: photography` 或 `direct_photography` | 可选一个摄影包 |
| 资产图提示词 | `stage: asset_prompt`；`asset_kind` 为 `character`、`scene` 或 `prop` | 可选画风、时代、题材；仅场景可选摄影 |
| 定稿视频提示词精修 | `stage: video_prompt, phase: locked_refinement` | 可选视频协议；省略时用通用协议 |

`option_ids` 每类最多一个、最多四个，使用目录返回的稳定 ID；可省略。`profile` 可省略，若仍发送只接受 `wails-v1`，不再切换旧逻辑。`stream` 与普通 Chat 一致；建议每次逻辑调用发送稳定的 `Idempotency-Key`，超时后不要换键重发。非法组合返回参数错误；手册不可用时刷新目录，不要静默改用无 Skill 请求。

同步文本请求没有平台应用层的固定首包或总时限；上游正常返回结束事件或关闭时结束。流式客户端应持续读取，不用短的总请求时限截断正常生成。代理或网络断开仍可能中止交付。客户端断开后，平台短暂读取原请求以保存计费证据；拿到 `X-Generation-Job-Id` 时可查原任务，不自动重发。

**最终出图、出视频只传编排后的提示词，不带 `skill`。** 旧的 `/generations`、Responses、Messages、Gemini、图片和视频端点不再接受 `skill`；它们的普通模型调用不受影响。桌面仍须在实际文字调用点接入，并保留原本的断点、结构校验和回填逻辑。

工作台用于预览服务器的解析结果，不代表桌面所有实际调用点都已切换为远程。客户端只在已核对的生产调用点启用远程装配，失败不自动换路径重发。

### 运营：查看手册与无费用复测

运营会话可访问 `GET /api/v1/admin/skill-library` 查看索引，再传 `?path=<目录返回的路径>` 查看完整正文和生效修订。`POST /api/v1/admin/skill-rehearsal` 用同一套 `skill` 参数（字段直接放在 JSON 根对象）做无费用装配复测，返回手册路径、修订、使用片段 `part` 和字节数；不返回拼接提示词、不调用模型、不创建任务、不扣积分。

运营场景选项使用 `GET /api/v1/admin/skill-options?stage=…`（可带 `phase`、`asset_kind`、`source_mode`），与用户目录共用选择规则，但使用运营 Token 和运营样图地址。工作台的上传、卡片编辑、手册保存和删除接口已下线；已有正文与历史不删除。真实调用记录仍由 `GET /api/v1/admin/skill-runs` 查看。
