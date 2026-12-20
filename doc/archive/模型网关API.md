# 模型网关 API（平台 Key）

模型网关不依赖 Wails 或浏览器会话；标准生成请求可选用平台 Skill。第三方 Agent 和 SDK 配置网关地址及平台 API Key 后，文本默认统一使用 OpenAI Chat，切换模型只改 `model`。目录 `api` 用于确认能力或查找可选的原生入口。平台仍校验 Key 白名单、有效期、额度、钱包和账号开通条件；调用方不能指定上游地址、凭据或分组。

## 模型发现

公网网关为 `https://api.yuchuangworks.com`（须先部署有效证书）。[产品官网](https://www.yuchuangworks.com/) 不接收 API 请求，不要向 HTTP 或证书校验失败的地址发送真实 Key。

- OpenAI：`GET /v1/models`、`GET /v1/models/{id}`，`Authorization: Bearer <平台 Key>`。OpenAI SDK 的 base URL 填 `https://api.yuchuangworks.com/v1`。
- Claude：同一模型查询路径，使用 `x-api-key: <平台 Key>` 和 `anthropic-version: 2023-06-01`；返回 Claude 模型对象及 `after_id` / `before_id` / `limit` 分页，只列 Messages 能调用的模型。Anthropic SDK 的 base URL 填 `https://api.yuchuangworks.com`。
- Gemini 也通过平台 `GET /v1/models` 发现模型；生成用 `x-goog-api-key` 或 Bearer，SDK base URL 填 `https://api.yuchuangworks.com`。不支持把 Key 放在查询串。
- 未上架、下架、未授权模型不会下发。`capability` 和 `modes` 描述生成类型；`api[]` 逐一列 `protocol`、`endpoint`、`mode`、`streaming`、`async`，以及已冻结的 `media_inputs` 数量限制。`native` 是同协议保留业务字段，不代表该型号/渠道支持协议里的所有可选字段；`text_subset` 只支持文本互转，`adapted` 按平台列出的媒体约束执行。运营目录另列上游声明、可配置端点和当前已上架配置，三者不等价。
- 运营目录按 AiCost `GET /v1/models` 的实际 ID 展示；报价快照只能给返回的 ID 补说明和价格，不能新增型号。列表读取失败时不拿快照冒充实时列表。新配置的公开 ID 与 AiCost ID 完全一致，一个 ID 可公布多个已配置的文本协议。历史别名不出现在发现列表，原有授权和历史记录仍可按原 ID 使用或下架。
- 已上架的原始 ID 不因一次上游列表变化或读取失败自动下架；运营目录不再单列历史配置；移除此界面不改变数据库中的发布状态。用户目录只显示可公开的说明、能力、售价和近期连通率，不公开渠道或成本。连通率为独立统计，缺数据或过期时不显示为零。

## 生成接口

| 请求 | 可用范围 |
|---|---|
| `POST /v1/chat/completions` | 默认文本入口，JSON 与 SSE。平台在已冻结的 Chat、Claude Messages、Responses、Gemini 文本合同中选择一个，不失败换线、不重复提交。原生 Chat 按对应合同透传；跨协议只支持基础文本与该适配器明确支持的参数。 |
| `POST /v1/messages` | Claude 原生 JSON 与 SSE；仅支持 `anthropic-version: 2023-06-01`，不透传 `anthropic-beta`。映射到 OpenAI Chat 时只支持非流式基础文本，不能在 Gemini 或 Responses 专用型号上调用。 |
| `POST /v1/responses` | 使用目录 `api[]` 声明了 Responses 的原始模型 ID；支持 JSON、SSE，无状态 `store:false`。不支持客户端取回历史 response、传 `previous_response_id`、建立会话、后台执行或引用平台不存在的上传资源。 |
| `POST /v1beta/models/{id}:generateContent`；`POST /v1beta/models/{id}:streamGenerateContent?alt=sse` | 使用目录 `api[]` 声明了 Gemini 的原始模型 ID，使用 Gemini 原生 JSON / SSE；已开通的 Gemini 图片型号仅支持 `:generateContent`，按冻结合同生成/编辑一张图（当前 1K、1:1）。 |
| `POST /v1/images/generations`；`POST /v1/images/edits` | OpenAI Images 兼容，现有配置只交付一张图，编辑为单张 multipart 源图。未即时交付时返回平台任务 ID；用 `GET /v1/images/generations/{id}`，以及响应给出的带鉴权下载路径。 |
| `POST /v1/videos`；`GET /v1/videos/{id}`；`GET /v1/videos/{id}/content` | JSON 或 multipart 提交、轮询、下载；只使用平台 ID。每个素材字段和数量以该型号的 `media_inputs` 为准。JSON 继续支持公网 HTTPS URL 和审核格式的图片内联 Base64/Data URI；multipart 可传本地文件。不提供 `file_id` 或平台 OSS 地址。 |

媒体结果的平台读取窗口暂设为结果首次观测后 3 天，提醒在最后 1 天触发。它不是 AICost 的保存时限保证：AICost 说明可能过期或按磁盘压力清理，但未公布最低保留时间。服务端不落盘、不缓存成品媒体；查询结果只读取任务状态/结果引用，只有客户端主动下载时才从上游传输媒体字节。客户端应及时自行保存；上游若提前清理，平台下载仍可能失败。

文本接入最小请求是 `{"model":"目录返回的原始ID","messages":[{"role":"user","content":"你好"}],"stream":false}`，把 `stream` 改为 `true` 即请求 SSE。跨协议时，不传工具、结构化输出、多模态、并行采样或其他协议特有字段；不支持的参数会在提交前被拒绝，不会被静默忽略。具体停止词等参数不跨协议统一保证。

**模型列表不是 Chat 专用列表。** `GET /v1/models` 同时列出该 Key 可见的文本、图片和视频模型。给 DeepSeek Harness 等对话客户端配置 OpenAI Chat Completions 时，只选 `api[].protocol` 含 `openai_chat` 的模型；文生图 `gpt-image-2` 使用 `POST /v1/images/generations`（`prompt` 而不是 `messages`），通过 Chat 调用它会返回 `model_not_found`。客户端的「图片输入」选项代表对话模型可以看图，不会把对话请求改为图片生成请求。

模型目录返回 `max_output_tokens` 时，表示平台当前合同的最大输出，不是上下文窗口。OpenAI Chat 传入一个有效正整数上限但超过该值时，平台按合同上限提交一次，并在响应（包括 SSE）附带 `X-Effective-Max-Output-Tokens`。较小值保持原样；零、非法值或同时传 `max_tokens` 和 `max_completion_tokens` 仍被拒绝。原生 Responses、Gemini、Messages 的验参行为不变。

### 可选平台 Skill

客户端用登录 Token 查询阶段、选项和样图，再用平台 API Key 向模型端点提交，沿用该端点的鉴权头。JSON 请求在根对象增加 `skill` 对象，例如 `"skill":{"stage":"script","option_ids":["story.wuxia"]}`。OpenAI 图片编辑和普通视频的 multipart 请求只增加一个名为 `skill` 的文本字段，值为 JSON 对象文本，例如 `--form-string 'skill={"stage":"asset_prompt","asset_kind":"scene"}'`（图片编辑）或 `--form-string 'skill={"stage":"video_prompt"}'`（普通视频）；不上传为文件，不重复该字段。

`stage` 必填；按阶段规则使用 `option_ids`、`asset_kind`、`source_mode`。标准入口不接受 `story_style`、`cinema_style`。Chat、Responses、Messages 和 Gemini 文本可使用目录中的文本创作阶段；Gemini 图片与 OpenAI 图片生成／编辑只接受 `asset_prompt`（必填 `asset_kind`）；普通视频只接受 `video_prompt`；纯超分不接受 `skill`。仍须按模型目录选择协议、模态和流式设置。详见 [Skill 查询与调用 API](Skill查询与调用API.md)。

没有选 Skill 就省略 `skill`，按原标准请求处理。网关不向上游透传 `skill` 字段；返回标准协议的 JSON、SSE 或媒体任务回执，不拼接旧包装接口的 `result` 事件，也不返回私有手册或装配后的提示词。无需先报价或提交 `quote_id`，Skill 不单独报价。

## 客户端调用注意事项

客户端根据 `/v1/models` 返回的 `api[]` 选择模型支持的协议。图片和视频使用各自的媒体协议；尺寸、时长、分辨率、画幅及可上传素材以返回的 `parameters`、`api[].media_inputs` 为准。正式生成请求可能实际扣除积分。

标准接口不需要先创建公开报价；需要预占的媒体由服务端生成并绑定到该 Key。同一 Key 才能查询或下载其异步任务，不能用上游任务号或换一把 Key 读取。旧 `/v1/generations` 包装接口仍可供旧接入方使用，旧请求体、媒体报价与回执流程不变。

普通视频 multipart 像 `-F 'model=公开ID' -F 'prompt=镜头缓慢推进' -F 'seconds=5' -F 'images=@./scene.png'`；由客户端生成 `Content-Type` 的 boundary。数组字段重复写，单值字段不可重复，同一字段不能混传文件和 URL。图片支持 PNG、JPEG、WebP，参考视频支持 MP4，音频支持 MP3/WAV；普通视频单文件 20 MiB、整请求 24 MiB。只在模型许可时接受文件，不额外开放参考模式。重复使用幂等键时原参数、素材及数组顺序须一致。

### 火山视频超分

目录中 `modes` 包含 `video_upscale` 的 `火山-超分-720p`、`火山-超分-1080p` 使用同一个 `/v1/videos`。提交 `multipart/form-data`，`model` 写在文件字段前，`videos` 只接受一个本地 MP4/MOV（最多 80 MB，即 80,000,000 字节）。`resolution` 可省略，若提供须与型号一致；`fps` 可选 `30/60/120/240`，默认 `30`。不传 `prompt`、`seconds`、`skill` 或公网 URL。

```sh
curl "$API_ORIGIN/v1/videos" \
  -H "Authorization: Bearer $PLATFORM_KEY" \
  -H "Idempotency-Key: $REQUEST_ID" \
  -F 'model=火山-超分-1080p' -F 'fps=60' -F 'videos=@./source.mov'
```

提交返回平台 `task_id`，用同一把 Key 查询 `/v1/videos/{id}`，成功结算后按响应给出的 `/v1/videos/{id}/content` 下载。服务端仅为上游读取暂存源视频并生成短期 HTTPS 链接，不把链接返回客户端。该能力**不生成报价、不预占积分**；校验会员、Key 权限及可用余额后提交，按 AICost 实际消费减退款结算，不使用客户端时长。实扣可能超过钱包余额；有限额度 Key 无法覆盖实扣时保留待结算，不开放网关下载。

火山超分需要上游可访问的临时 HTTPS 素材托管及 `/v1/videos` 代理上传大小（示例配置 `78m`）。仍须满足下方统一上架条件；若运营测试暂无法提供合规源视频，不跳过测试门禁。其他视频的上传限制和预占策略不变。

客户端建议在提交前生成并保存 `Idempotency-Key`。省略时网关生成独立 Key，因此两次无键 POST 是两次调用。遇到超时或状态未知先按任务 ID 核对；不要换键自动重试。文本不持久化回复，同键重放返回 `409`，可用响应头 `X-Generation-Job-Id`（若可确认）及 `GET /v1/generations/{id}` 核对任务。任务/输出完成和扣费完成是不同状态，须以消费记录为准。

同一 Key 可以提交多个独立任务。旧任务的提交中、提交待确认、执行中或待结算状态本身不拦截新请求。只核验现有授权、钱包可用额度和已配置的 Key 积分上限；有限 Key 的真实预占与可量化应收仍计入预算，结算按实际账单执行。相同幂等键不能用于重复生成。

对账 Worker 每约 20 秒扫描：已保存结果的任务核对账单；有上游任务号的媒体可查询进度。没有任何上游标识、结果或账单证据时，已进入提交待确认且未预占的文本任务满 2 分钟可标记平台超时，其余符合条件的 API Key 任务仍为 15 分钟。平台超时（`expired` / `SUBMIT_TIMEOUT_UNCONFIRMED`）不扣积分，原有预占原路释放；上游记录仍标记未知，不能据此推定上游免费。Worker 不会重发生成请求。

## 价格与运营

新建的视频配置统一公开并校验 5–15 秒时长（`seconds` 与 `duration` 二选一；网关请求按参数目录使用 `seconds`，平台包装接口接受报价 `count` 同值）。按秒计费时，按本次选择秒数预占，实际结算仍以核对后的上游账单为准。此范围是平台请求规则，不保证每个上游型号都接受区间内每一档，仍须依上游支持情况及型号专属约束配置；已验证固定分辨率、请求字段等限制继续生效。旧报价/已发布合同不会被原地改写，需保存新价格版本并重新激活后才采用新规则；历史 quote 和任务保留原来的规则。按源视频时长计费的超分能力不适用。

1. 上架核对有效平台售价与平台可执行的已保存能力配置，不读取连通性测试结果。已上架模型保存能力修改时，原子生成新的执行合同，沿用当前售价、渠道和上游型号；新请求和用户端详情读取新合同，历史请求保持原合同。测试独立运行，不保存或发布配置。选中的协议按实际配置发布，渠道拒绝时在调用时返回错误，不自动隐藏或重发。公开接口不变。
2. 有参考价的按次/按秒模型提交前预占，火山视频超分除外；Token、动态价格不伪造固定价。已知文本协议但没有可靠报价的模型可明确用 `ledger_only:true` 加价发布：没有固定估价；锁定币种换算和加价，依据 AiCost 同请求消费日志结算。没有分组、无可执行协议或无法核实币种时仍不得上架。
3. 应扣 = AiCost 已核对净费用（消费减退款） × 积分换算 × `(1 + 加价百分比/100)`，入账截断到六位小数。没有匹配账单时保持待核，不按 SSE token、响应长度、提交状态或上游列表价格猜账，也不记为免费。部分输出、断流且无完整结果时可能需要运营用已留存的请求号单独核账；不要重新提交相同请求求证。

## 未开放的能力

这不是任意 URL 或整个上游站点的反向代理。目录里尚未适配的型号或部分能力，只在运营端标示，不在公开目录冒充可调用。MJ 多结果、按钮动作和长时同步、部分未查证图片变体仍未开放。协议扩展依据 [AiCost 公开 API 文档](https://www.aicost.me/api/api-docs)，目录标签不等于实测或目标分组已开通。
