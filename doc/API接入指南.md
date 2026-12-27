# 客户端 API 接入指南

## 运营模型配置与计费

运营端通过 `GET/PUT /api/v1/admin/model-configurations/{offering_id}` 读取和保存配置。保存须携带当前版本及配置令牌。价格模式为 `fixed` 或 `follow`，后者同时提交参考 `pricing_rule` 和 `markup_percent`。图片及视频基础价可为 `0`，匹配金额为 0 时允许提交且不预占。固定售价按配置结算，笑笑账单加价模式按原单核实金额结算。图片及视频可使用 `additive_prices.dimensions`，普通维度的 `field` 对应模型参数，`unit` 与基础单位一致，`rates` 按选项填写附加单价。参考视频时长使用 `field: reference_video_seconds`、`unit: second` 和 `rate`。旧 `media_prices` 组合价继续读取。新配置可在 `pricing_rule.media_prices` 中传入 `fields`、`rows` 和可选的 `default_rate`。例如 `{"fields":["resolution"],"rows":[{"values":{"resolution":"720p"},"rate":"2"}],"default_rate":"1"}`。基础规则中的 `per_second`、`per_request` 或 `per_image` 仍须覆盖各档和默认价，作为预占上限。未设置 `default_rate` 时沿用旧版行为。价格配置接口支持该字段，运营页面暂未提供独立输入框。

笑笑模型 ID 通过 `POST /api/v1/admin/upstream/models/sync?exit=xiaoxiao` 获取，使用 `GET /api/v1/admin/upstream/models/model-ids` 查看最近观察结果。同步不会修改模型配置和售价。账单加价由服务端关联原请求和模型核实消费及退款，固定售价按确认用量结算。

本文描述接口；客户端和网页的功能边界见[项目文档](项目文档.md)，实际线上版本见[发布版本与运维手册](发布版本与运维手册.md#服务器版本台账)。

**公网 API 地址：`https://api.yuchuangworks.com`。** 下文路径都拼接到这个地址。只通过证书校验通过的 HTTPS 连接发送密码、Token 或 Key；不要改用 HTTP 或关闭证书校验。示例中的 `<…>` 要替换为实际值。

官网下载中心通过 `GET /api/v1/public/client-releases` 获取已发布版本，使用返回的 `download_url` 或 `GET /api/v1/public/client-releases/{id}/download` 下载。资源域名启用后，新下载地址使用 `static.yuchuangworks.com`。下载支持 `Range` 和 `If-Range`，ETag 使用文件 SHA-256。文件未变化时可返回 206 继续下载，校验标识变化时返回完整文件。

运营会话可用 `DELETE /api/v1/admin/client-releases/{id}` 永久删除版本，成功返回 204。删除已发布版本后该下载地址失效。

运营会话调用 `GET /api/v1/admin/overview/live` 时，`queue` 为最近成功的任务快照，首次成功前为 `null`。附带的 `queue_snapshot.sampled_at` 是采样开始时间，`stale` 表示刷新失败或快照已超过 15 秒。后台每 5 秒刷新，失败时保留原快照。旧版服务可能不返回 `queue_snapshot`。

`queue.flow_settling` 按任务统计等待账单、计费凭证或入账的数量，包含交付或失败后仍需结算的任务。已结束核账且标记无需核算的任务不计入。Worker 的 `regular_settlement` 活跃数按当前 API 节点正在执行的工作统计，可能包含核查和重试。

运营新增模型与目录同步仅使用笑笑；旧渠道直接导入、独立定价草稿和旧审核入口不开放。切换不要求迁移旧任务和旧模型。运营上架不校验价格或执行配置；只有可执行且可计费的模型才对客户端公开调用。

运营端使用 `GET /api/v1/admin/model-configurations/{offering_id}` 读取配置，使用同路径 PUT 保存。提交 `expected_revision`、`expected_config_token`、`expected_status` 和 `template`。渠道映射位于 `template.channel_mapping`，版本为 1。请求字段通过 `request_fields` 改名，提交与查询路径使用 `submit_path` 和 `task_path`，响应字段通过 `submit_fields`、`task_fields` 的 JSON Pointer 指定，状态转换使用 `statuses`。

笑笑固定售价使用 `price_mode=fixed` 和 `pricing_rule`。账单加价使用 `markup_percent`，采用 `price_mode=follow` 时可同时提交平台预占参考 `pricing_rule`。参考售价按基础价与命中的附加价之和乘以 `1 + markup_percent / 100` 计算。账单加价按原请求核实金额和冻结百分比结算。固定售价按平台验证的使用量结算。目录同步只产生参考变更提醒，运营手动保存才修改配置和价格。

客户端有两种独立凭证：**登录 Token** 用于账户、积分、激活、任务和 Skill 列表；**用户手动填写的平台 API Key** 用于获取模型、获取模型配置和发起生成。注册和创建 API Key 都在用户网页平台完成，客户端不做这两件事。

登录态 `GET /api/v1/wallet/consumption` 可按 `api_key_id`、`offering_id`、类型和时间筛选明细；模型筛选选项取响应中的 `model_filters`（`offering_id` 用于请求，`model` 用于展示）。选项来自当前账号的历史任务，不随明细筛选改变；余额与积分分布也仍为整个账号。分页应沿用同样的筛选。

网页展示和时间筛选统一使用北京时间（UTC+8），API Key 的 `consumed_this_month` 也按北京时间自然月统计。接口仍使用带时区的时间戳；提交时间范围时可传 RFC 3339 的 `+08:00` 或等价的 `Z`，不要省略时区。

使用平台 API Key 发起生成不要求账号拥有激活权益；仍要求账号和 Key 启用、Key 已授权所选模型，且额度与钱包满足该次请求。仅用网页登录会话直接发起生成时，原有激活规则不变。

**平台网页的 Key 模型授权：** 创建时不选模型，默认可调用所有当前及未来已发布且可调用的公开模型；选了模型则仅授权所选模型。下架后不能发起新调用；旧 Key 保持原授权不变。

管理接口（使用登录凭证）：`POST /api/v1/api-keys` 省略 `allowed_offering_ids` 或传 `[]` 表示全部；`PATCH /api/v1/api-keys/:id/models` 省略该字段则不改变授权，显式传 `[]` 才切换为全部，非空数组按模型商品 ID（`offering_id`，不是公开调用名）限定授权。不接受 `null`。Key 列表、创建响应和 `GET /api/v1/api-keys/:id/models` 返回 `model_access_mode`：`all` 或 `allowlist`。`allowed_models_count` 是显式配置的数量，不是 `all` 模式下实时可用的模型数量。

文本请求通过标准协议同步提交，流式请求保持原连接。平台不提供文本批量排队接口；图片和视频的任务查询规则见下文。

## 1. 模型获取

笑笑测试版沿用平台公开 API Key 和模型调用名，不向客户端分发上游生成或面板凭据。是否可调用及具体参数以当前 Key 的模型目录、模型详情和已发布价格为准。视频能力不按型号白名单开放：客户端使用已发布的参数和费率。视频提交返回任务 ID 不代表交付成功。笑笑任务受理后可按冻结且可确定的价格立即扣费，交付状态独立更新；核实原单账单后继续对账。

运营端「模型配置 → 连通性测试」是独立的诊断功能。它按当前表单测试笑笑的请求参数，不改变上述公开接口和正式结算范围，也不自动保存或上架模型。

运营添加模型可通过 `GET /api/v1/admin/upstream/models/model-ids` 查询笑笑模型 ID 缓存。定时同步和 `POST /api/v1/admin/upstream/models/sync` 同时读取凭据可见的模型 ID 和对应的公开目录字段；目录未覆盖所有可见型号时保留上次有效快照。首次成功只建立基线，`added_ids` 和 `removed_ids` 均为空；后续只比较相邻的有效上游快照，不比较本地已配置型号。`GET /api/v1/admin/upstream/models/changes` 返回未读型号增减及分类、接口、币种、计费方式、说明、参数、报价等目录字段的前后值。

平台配置、参考价和加价比例均由运营保存。没有保存参考价的配置显示为空，已保存的售价可继续使用。任务扣款仍使用响应或核实后的原单数据以及该任务冻结的计费配置。

图片模型的支持字段和请求示例以当前平台配置为准。图片配置可声明尺寸、分辨率和画面比例，图片批量能力沿用对应的 `n` 约定。过时的配置字段如 `quality` 不再作为平台支持字段或示例公开。普通扩展参数仍遵循本文的同协议透传规则。

目录参数证据可包含 `conditions` 和 `capability_claims`，用于展示描述中的条件和能力声明。价格证据可包含 `components`，其中记录计费数量、单位、费率及分辨率。它们仅供参考，不直接授权扣费。

运营目录的 `upstream_spec.parameter_evidence` 是版本化预填参考，不是转发白名单。添加模型可搜索目录或直接输入型号，保存及上架不要求目录匹配或上游连通。运营保存的配置决定平台请求规则。笑笑原生 Chat、JSON 文生图、multipart 图生图及 JSON 或 multipart 视频请求，默认保留未配置的普通生成参数，由上游判断是否支持。视频时长使用 `seconds` 或 `duration`，表单值解析为正整数；不接受 `count` 作为视频时长。自定义表单字段可使用 `application/json` 分片保留 JSON 类型，普通文本分片保留字符串。模型、鉴权、账务、托管资源和回调不是可透传的生成扩展；平台仍校验单输出、Token 上限、已发布的时长与分辨率等关键字段，并按可信用量或原单结算。未知字段透传不启用未适配的附件或跨协议转换。素材需使用对应的安全上传字段。

采用原单账单合同的笑笑 `gpt-6.2-sol` 可在 `POST /v1/chat/completions` 使用 `stream: true`，返回 SSE；以模型详情 `api[].streaming` 为准。Chat 请求的 `tools`、`store: false`、`reasoning_effort` 等普通参数可转发；若上游返回工具调用或图文结果，网关保留相应 SSE／JSON 响应。内联 Base64 PNG、JPEG、WebP 图片沿用平台格式及单图 512 KiB 安全验证，不获取远程 URL 或上游 `file_id`；`store: true` 和不同档位等平台保留字段仍拒绝。上游的结构化 4xx 错误经字段筛选后返回下游；网络中断等结果不明的错误仍按原单核对流程，不重试付费生成。收到部分内容后断开应查看原任务，不换幂等键重新提交。

笑笑文本、图片和视频均按原单请求号核对账单。待核算任务最短每 5 秒重试，后台每秒扫描，每进程最多 100 个笑笑查账请求并发，保留上游限流保护。账单返回的费用、档位和用量参数用于最终入库，原请求参数保留。预占与交付流程保持原规则，最终费用按差额多退少补。运营维护可使用 `project/cmd/xiaoxiao-reconcile-recent` 核对最近 20 分钟的现有任务，默认只读，显式传入 `--apply` 才写入。可用 `--request-id` 指定一笔原单。该工具不会提交生成请求。

笑笑运营可以在功能或目录费率未就绪时保存 `markup_percent`。目录同档同维度同单位报价冲突时，文本 Token 取最低值，图片和视频取最高值用于预占。实际扣费以核实的上游账单为准。政策 `waiting`／`held` 表示已保存比例但本次没有可生效的报价；`advertised_base_rule` 和 `resolution_rates` 用于运营报价计算，不等于可执行的 `pricing_rule`。

笑笑目录的 `parameter_evidence` 提供运营填写建议。图片和视频优先读取参数表，合并描述中的明确选项与范围，参数表默认值优先。条件限制通过 `conditions` 单独保留。已保存的运营配置不受目录重新解析影响。

价格证据不再返回 `state` 字段。文本 Token 档位、图片按张或按次、视频分辨率和参考视频费用分别按单位与条件解析。目录报价使用 `catalog_rates` 等字段展示，实际扣费以核实的上游账单为准。

目录报价 `advertised_rates` 可带 `tier`、`dimension`、`unit`、`rate`、适用 `threshold` 或其他说明；`catalog_rates` 是按相同档位、维度和单位取明确报价最低值并通过计费口径检查的子集，`catalog_rate_estimates` 是已配置加价比例下各档位的每单位参考积分。三者不用于判定实扣。目录参数证据版本保留来源：报价条件与模型参数限制分开，声明不等于平台已支持。

关闭参考图片只开放文生图；参考图片选填时，无素材走文生图，有合格素材走图生图；设为必填时，只开放图生图。无效素材不回退成文生图。直接调用 HTTP API 时需选对端点：JSON `/v1/images/generations` 不接收参考图，multipart `/v1/images/edits` 才上传图片。OpenAI 兼容图片响应默认返回平台内容 URL；显式要求 `b64_json` 可保留兼容格式，视频结果返回平台内容 URL。部分模型返回固定像素尺寸，实际宽高与请求不同仍可交付有效图片。

笑笑同步单张文生图可在已发布模型公开 `quality` 时按公开选项传值；未配置该字段的型号不接受 `quality`。省略可选且无配置默认值的 `quality` 时，平台不补值。`response_format`（结果包装）与 `output_format`（图片编码）不能互换。

模型价格可能在运营手动更新或启用跟价后更新。提交前使用平台最新价格；旧报价如果失效，应按平台返回重新报价。已成功接单的任务沿用接单时冻结的计费版本，不随目录变价重算。

自动跟价不会扩大模型结果下载的域名范围；若现有域名仍符合服务器许可，保留原名单，继续按同口径更新价格。

笑笑普通文本双费率以 `per_1000000_input` 和 `per_1000000_output` 表示每百万 Token 费率。原单查账合同下，`price.provisional=true` 表示页面展示参考费率；`quoted_points` 是报价估算，`reserve_points` 是预占额，`catalog_estimated_points`（若返回）是按所选分辨率的目录估算。三者都不是实扣或扣费上限。平台先预占再提交，取得可信用量后按冻结价格临扣；新配置视频仅取得任务 ID 不算完成。Worker 以 `GET /api/log/self` 中与原请求号匹配的消费及退款核实净额，账单型号以实际记录为准。交付失败仍可按已核实账单入账。任务状态查询及任务表额度不作最终账单依据。面板日志 `id` 仅作为行证据，不保证跨请求唯一。结果可以先交付，账单缺失不按免费处理，也不重发生成。面板连通性可在 `project` 模块中运行 `go run ./cmd/xiaoxiao-billing-check` 只读核验；追加 `<原请求号> <上游模型名>` 则核验该原单钱包消费记录。凭据通过受保护环境提供；命令不打印记录原文，不验证退款，也不执行平台扣款。

固定按次视频以 `pricing_rule.unit=request` 和 `per_request` 报价；例如目录固定 0.40 元/次、保存 10% 加价后，报价为 0.44 积分/次，不乘时长。按秒分辨率不同可使用不同明确费率；运营端 `resolution_rates` 为上游价格证据，最终应扣以核实账单为准。

有完整生效分档费率的可调用按秒视频，列表和详情的最低参考价只取已启用档；明确或通过已发布默认值确定分辨率的报价，按该档估算并计算 `reserve_points`，不使用列表起价。参考视频秒数同价计入的目录证据不等于平台已接受该素材。

视频客户端请按 `GET /v1/models` 的公开参数和模型接口文档填写。视频时长使用 `seconds`（整数秒），支持 `duration` 的接口可二选一，不能同时传入。显式申请视频报价时，使用 `seconds` 与 `resolution` 等已公布参数。内部计费维度 `count` 不作为视频请求参数。图片批量数量使用模型公布的 `n`，文本和媒体的其他参数分别以各自协议为准。以 Gemini Omni 1.2 Flash 为例，目录默认 5 秒、720p；1080p 限 3–11 秒，360p／720p 限 3–15 秒。运营配置可收窄这些范围；参考图片等素材以模型的已发布接口为准。

文本模型的采样温度按 `api[].temperature` 中对应协议的范围与默认值填写。OpenAI Chat、Responses 和 Anthropic 使用顶层 `temperature`，Gemini 使用 `generationConfig.temperature`。未公布该配置时不要从其他协议推断范围。视频的 `reference_mode` 仅在模型公布时传入。Gemini 图片使用 `generationConfig.imageConfig.imageSize`，旧版固定正方形尺寸 `1024x1024` 在此协议中对应 `1K`，画幅为 `1:1`。

以 `happywan-seconds` 为例，`GET /v1/models` 的 `parameters.seconds` 描述时长范围。调用 `POST /v1/videos` 时，JSON 写 `"seconds":4`，multipart 写 `seconds=4`。报价参数接口 `GET /v1/models/:id/quote-parameters` 也使用 `seconds`。视频数量不通过 `count` 或图片的 `n` 指定。其他模型的范围、默认值、素材字段及参数组合以各自目录为准。

运营接口（仅运营会话）：笑笑模型配置可提交 `price_mode: "fixed"` 和 `pricing_rule` 设置固定售价，也可提交 `markup_percent`（十进制字符串）设置核实账单金额加价。平台价格用于预占。`GET/PUT /api/v1/admin/upstream/models/:offering_id/price-follow` 可独立读取／修改加价；写入需要当前 `expected_revision` 与 `expected_config_token`。`GET /api/v1/admin/upstream/models/snapshots/:snapshot_id/price-evidence` 返回当前快照的上游参考价证据与 `catalog_sequence`，不是平台报价。`GET /api/v1/admin/generations/:id/xiaoxiao-cost` 只读查询原单上游额度，不会写入用户账务。

运营模型列表的媒体价格栏可显示当前已接受目录中应用已保存加价后的最低档起步参考价；目录同步失效时不显示该参考值。此显示不会激活售价、改变媒体预占或实扣；文本列表价格保持原规则。

用户登录态模型目录及详情可能返回 `price.tiered_estimate`，是已上架动态文本模型在短上下文、默认服务档、无缓存的样例下，按当前上架价目计算的最低参考积分。`points` 对应 100 万 Token，`input_tokens_per_request`、`output_tokens_per_request` 和 `requests` 描述示例组成。缺少可信参考时不返回；这不是固定售价、应扣金额或最低消费，不用于客户端计算扣费。

用户登录态的 `GET /api/v1/models` 和模型详情展示已上架模型；`callable: false` 表示配置或计费未就绪，不应生成。图片或视频的 `price.starting_points`（若返回）为最低可信档的单位参考积分，与 `price.unit` 一起解读，不是本单报价、预占或扣费。平台 Key 的模型列表及权限不由用户目录的展示状态决定。

用户在客户端填入平台 API Key 后，用 **OpenAI 兼容模型列表**加载该 Key 能看到的模型。自家客户端只需拉这一个列表，不必按模型协议分别查询。

```http
GET /v1/models
Authorization: Bearer <平台 API Key>
```

响应为 `{"object":"list","data":[…]}`。`data[].id` 是 **API 调用名**，例如 `gpt-6.1-terra`，不是内部 `mdl-…` ID。用这个值查详情、填 `model`，或替换 Gemini 路径中的模型部分。`401` 表示 Key 无效或不可用；`200` 但列表为空，表示该 Key 没有可用模型。不要用登录 Token 重试。

同名只有一个时默认不编号；有多个时目录显示 `-01`、`-02` 等稳定编号。首次发布时的无编号名称仍指向原模型，不会在下架后改指其他线路。已分配编号不因下架而重排；内部旧 ID 可用于旧请求兼容，不再在目录中展示。

第三方 Anthropic SDK 也可请求 `GET /v1/models`，改用 `x-api-key` 加 `anthropic-version: 2023-06-01`，返回 Anthropic 分页格式，只列支持 Messages 的模型。Gemini 模型发现也使用上面的平台列表，不使用 `/v1beta/models` 列表。

## 2. 模型配置获取

Wails 客户端的字段映射、类型、动态范围和请求示例见本文末尾的「Wails 客户端接入」。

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

- **放行与扣费：** 所有文本生成固定预占 1 积分，无论是否流式或按何种单位计费。图片和视频按请求参数预占，零金额无需预占。新任务仍须通过钱包及 Key 准入；预占不是实扣。可信响应临扣时释放多占、补扣不足，核实原单时再以最终金额与已扣金额对比，只记差额（未临扣则直接用预占结算）。已接单的临扣及核实扣不等待充值，余额可为负；有限额 Key 保留真实消费与限额，可用额度最低显示为 0。明确无费用的拒绝释放预占。
- **笑笑文本输出长度**  平台不再自动写入或截断最大输出 Token。客户端可在 Chat 请求中指定一个正整数的 `max_tokens` 或 `max_completion_tokens`，省略时由上游决定。上游仍可能按自身限制结束输出。
- **流文本断连：** 平台能确认首个上游连接在发送 HTTP 请求前失败时，会在同一个平台任务内最多再连一次，不再预占或创建第二单。若可能已经发出、已见上游响应或已输出部分文本，不盲目重发。同一幂等键复查原任务，不重播已结束的流；用户如明确另发一次新生成，用新键，第二次可能单独计费。
- **并发入库：** 涉及同一钱包的预占在入库事务中串行，事务完成后已有请求可以并发发往上游。等待期间取消请求不会创建任务；若请求已提交或结果不明，仍应按原幂等键核对。客户端超时后保留原幂等键。
- **笑笑实时文本：** 不进入旧渠道的共享出站等待队列。平台自身的鉴权、钱包与请求保护照常；不能把断连或未知提交当成可安全重发。
- **图片和视频：** 预占按基础单价与请求命中的附加单价之和计算，乘以对应的次数、张数或秒数；参考视频时长费独立追加。按秒计费使用合法请求时长或已确认的默认时长；均无时使用可信最大计费时长。规则无效或正金额所需的余额、Key 额度不足时不提交。新平台配置的视频仅取得任务 ID 不触发临扣；须收到可信完成回执，按次计 1 次，按秒使用可信实际时长。媒体验证后的响应字段没命中附加规则，仅跳过该附加项；不使用起步价或预占额代替实扣。历史组合价保持其原有匹配规则。

生成音轨的 `audio` 布尔值与参考音频素材分开处理。固定按次价格不因音轨开关变化，视频分档价格按已确认的价格维度匹配。请求仍须符合模型已配置的调用协议。
- **交付和结算分开：** 收到生成结果不表示扣费已完成。后台以笑笑原提交响应的账单请求号核对消费记录；文本响应 ID、图片结果内的 ID、视频任务 ID 和边缘追踪号不能替代账单请求号。已按可信价格扣费时，交付仍可处理中或失败。结构化客户端错误明确拒绝且平台没有已记录的用量、账单或扣款证据时，账务结束并释放预占，结算状态为 `not_applicable`。网关错误和超时先按原单核实。笑笑文本 502 满 30 分钟后，若原单查询成功且无匹配消费记录，并且没有本地用量、扣款或预占证据，可结束等待并显示 `not_applicable`。该状态不证明上游费用为零。缺少原单关联或上游还没出账时，账单核实可继续等待；无法确定价格的任务保持待结算。上游没有核实退款时不退还下游积分，不重发生成。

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

图片 URL 模式返回平台签名链接，有效期 1 小时。显式请求 `response_format: "b64_json"` 时返回 Base64，Gemini 使用 `inlineData`。图片和视频均在校验和保存成功后提供链接，视频状态可从 `result_url` 获取地址。收到 `202` 时按异步任务处理。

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

上传素材由平台在需要 URL 的上游调用中临时托管，客户端继续上传原文件。资源域名启用后，平台签名素材及生成结果链接使用 `static.yuchuangworks.com`。无参考素材的文生视频继续使用 JSON。无需客户端配置托管域名或签名密钥。

图片和视频的异步回执可能为 `202`，记下 `task_id`；也可记录 `X-Generation-Job-Id`。这是平台任务 ID，后续统一查询。标准文本流按各自协议解析，不等待平台包装接口才有的 `result` 事件。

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

同步图片生成和编辑等待完整上游响应时没有固定总时限。用户断开连接后仍继续处理，完成后可通过原任务查询和下载。结果链接有有效期，任务进程重启或上游断流后可能无法取回同步图片，平台按原单核账，不自动重发。

已关联上游任务 ID 的图片和视频继续按原任务状态更新，平台不会因运行过久自动关单。临时查单超时不会使原任务终止；上游没有提供百分比时，只显示状态，不推算进度。

运营端 `GET /api/v1/admin/generations` 的可选 `status_reason` 和 `review_reason` 是平台归类的原因代码，不是上游原始报错。例如 `submit_timeout_unconfirmed` 是平台未确认上游受理而结束；`charged_undelivered` 是已入账但交付未确认。用 `settlement_status` 查询财务待办；其中账务 `failed` 表示人工终止了未核实的结算，未扣款、上游费用仍未知，与任务交付状态独立。`needs_review=true` 查询与运营概览一致的交付待办；详情的 `can_close` / `can_manually_settle` 分别控制可用操作。

运营任务详情 `GET /api/v1/admin/generations/:id` 可返回 `billing_details` 和 `settlement_reason`。`billing_details` 只投影接单时的计费方式和依据、已记录的输入／输出／总 Token、计数来源，以及精确核实原单后的 `statement_confirmed` 与 `matched_tier`。`usage_source: response` 表示生成回传，而非上游账单 Token；原单已核对也不改变计数来源。缺少证据的字段省略。`settlement_reason` 可为 `missing_request_id`、`awaiting_statement`、`awaiting_charge` 或 `awaiting_evidence`。图片、视频仍使用 `details` 中已记录的媒体参数；详情查询不写账、不拉取上游日志，也不回填历史。

运营详情的 `billing_details.current_pricing_mode` 和 `current_billing_basis` 分别表示当前平台模型配置的计费方式与依据。仅在存在有效配置时返回。原有 `pricing_mode`、`billing_basis` 和用量仍表示任务记录，查询不会修改历史账务。

运营列表的 `refundable` 在任务计费已核实、钱包实际入账且仍有未退积分时为 `true`，无需上游退款证据。`POST /api/v1/admin/generations/:id/refund` 会在事务内再次检查同一条件；没有符合条件的实扣积分时返回 `409 GENERATION_NOT_REFUNDABLE`。退还会返还用户钱包及关联 API Key 的额度。运营测试用图片没有用户任务扣款，也不会产生下游退款。

**点开某条任务**时，图片和视频共用详情路径。任务 ID 用列表的 `id` 或生成回执的 `task_id`；不是模型 ID 或上游任务号。

```http
GET /api/v1/generations/<任务ID>
Authorization: Bearer <access_token>
```

**下载成品**时，只有 `download_available:true` 才请求；媒体结果已按原任务验证且还在读取期限内时，不必等到账单入账。读取返回 JSON 的 `url`，浏览器直接预览或下载该地址。图片和视频共用此路径。

```http
GET /api/v1/generations/<任务ID>/url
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

以下购买接口使用用户网页登录会话，不能使用平台 API Key。`GET /api/v1/payments/status` 返回 `enabled` 和 `history_available`。前者表示支付操作是否启用，后者表示运营历史订单查询是否可用。关闭支付时不开放购买和退款接口，运营仍可查询历史订单。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/me/recharge-packages` | 返回已上架套餐，格式 `{items: [...]}`。 |
| POST | `/api/v1/me/payment-orders` | JSON `{ "packageId": "<UUID>" }`，须带 `Idempotency-Key`。返回订单，可能暂时没有 `codeUrl`。 |
| GET | `/api/v1/me/payment-orders` | 当前用户的订单，格式 `{items: [...], next_cursor?: "..."}`。 |
| GET | `/api/v1/me/payment-orders/:id` | 查本人订单。用于付款后轮询到账；不要以客户端扫码或微信页面跳转判定到账。 |

运营会话可通过 `GET /api/v1/admin/payment-orders` 和 `GET /api/v1/admin/payment-orders/:id` 查询微信历史订单，查询支持用户名、订单号、状态、时间和游标筛选。支付关闭时仍可只读查询，查单和退款操作需要支付服务启用。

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

桌面开发的远程 Skill 接入任务与参数矩阵见本文末尾的「Wails 客户端接入」。

**目录统一用 `GET /api/v1/skills`，携带用户登录 Token。** 不带查询参数返回阶段 `items` 和场景 `scenes`；带 `stage` 及场景所需的 `phase`、`source_mode` 或 `asset_kind` 返回 `items:[{id,kind,label,preview_url?}]`；带 `preview=<选项ID>` 返回样图字节，不与阶段参数混用。存在 `preview_url` 时用同一登录 Token 自动加载，只供展示。旧版 `/api/v1/skills/stages`、`/api/v1/skills/options?stage=...` 和 `/api/v1/skills/previews/:id` 提供过渡适配。旧版无法表达完整场景，建议迁移到统一目录。`/v1/skills` 不提供。客户端不下载私有手册正文。

## 9. Skill 调用：统一文字入口

**新接入的远程 Skill 使用 `POST /v1/chat/completions`。** 旧版平台 Key 的 `POST /v1/generations` 文字流提供有限兼容，场景推断规则见 [Wails Skill 接入说明](Wails-Skill接入说明.md)。 通过 JSON 顶层 `skill` 参数选择场景，不为不同场景切换请求地址。服务器默认按 Wails 规则装配；不带 `skill` 时按普通聊天处理。客户端继续提供原任务契约、材料和校验，不重复附上由服务器装配的手册。示例：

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

使用 Skill 的 Chat 在 JSON 和 SSE 响应中均返回单值 `X-Skill-Manifest` 和 `X-Skill-Manifest-Sha256`。前者为无填充 Base64URL 编码的 UTF-8 JSON，后者为解码后 JSON 字节的 SHA-256 十六进制值。解码后 `image_style` 以所选画风包 ID（如 `art.guofeng-3d`）为键，每项包含 `style_tags_en` 和 `asset_surface`，分别为该画风手册的同名字段原文。兼容字段 `primary_media` 同样以画风 ID 为键。手册未声明表面语言时 `asset_surface` 为空字符串。使用 Skill 的 Chat 即使没有有效媒介身份也返回回执，画风映射为空，`manuals` 记录实际装入正文的哈希。模型生成的 `media_render` 按原输出契约透传，客户端负责与媒介原文核对。运营端可在 Skill 场景预览运行装配后查看回执和响应头原值。

### 创作上下文透传 v1

仅 `POST /v1/chat/completions` 支持可选顶层 `context_attributes`。普通 Chat 可单独发送，已有 `skill` 保持兼容。示例

```json
{
  "model": "<公开文字模型ID>",
  "messages": [{"role": "user", "content": "<本集原文和任务契约>"}],
  "context_attributes": {
    "version": 1,
    "operation": "script",
    "stage": "script",
    "episode": 1,
    "selections": {"aspect_ratio": "16:9"},
    "user_inputs": {"requirements": "保留原对白"},
    "signals": {"entity_labels": {"character_1": "主角"}},
    "custom": {"project_tag": "试播"},
    "skill_paths": ["core/15_prose_policy.md", "library/story/wuxia/narrative"]
  }
}
```

`version` 必须为 1。操作、场景、阶段、集号及各数据对象按实际存在的值发送。项目补充要求、选项、信号和自定义 JSON 作为创作上下文数据参与编排，原始剧本及任务契约继续放在 `messages`。自定义字段不控制模型、权限或供应商协议。网关剥离平台字段，供应商请求不含 `context_attributes` 或 `skill`。其他协议和媒体接口不接受该字段。

`skill_paths` 按顺序从服务端手册目录读取，校验路径和场景，重复手册只装入一次。未提供该字段时继续使用旧 `skill` 的选项装配。显式提供列表时以列表为准，空列表表示不装入旧选项。旧 `skill` 与新对象同时发送时，场景及双方已填写的阶段、集号须一致。列表最多 64 项，手册缺失或不适用于场景时请求失败，不自动回退或重发。未提供场景且有路径时，可从旧 `skill.stage` 获取场景。

分镜动作排演调用可在 `context_attributes` 中传 `stage: "storyboard"`，并用 `operation: "storyboard_action_route"` 或 `"storyboard_action_treatment"` 标记具体调用。未提供 `skill_paths` 时，服务端装入通用连续性参考。显式路径列表仍优先。客户端须检查回执；旧版 Wails 未发送该操作字段时不会启用此匹配。

JSON 和 SSE 响应的 `X-Skill-Manifest` 使用无填充 Base64URL 编码 UTF-8 JSON，`X-Skill-Manifest-Sha256` 为解码字节的 SHA-256 十六进制值。解码后的 `manuals` 为实际装入的手册路径到装配正文 SHA-256 的映射，正文可能经过场景裁剪，旧画风回执字段继续保留。客户端应核对发送路径与回执匹配情况，记录未回显路径。HTTP 200 本身不能证明手册已装入。路径别名可能同时出现规范路径和请求路径。

联调使用同一场景发送两组不同的上下文和路径列表，检查实际回执与原始输出契约。服务端使用现有平台 Key 和模型授权，手册目录没有独立的逐账号授权配置。发布前需按实际账号和目录验证。

同步文本请求没有平台应用层的固定首包或总时限；上游正常返回结束事件或关闭时结束。流式客户端应持续读取，不用短的总请求时限截断正常生成。代理或网络断开仍可能中止交付。客户端断开后，平台短暂读取原请求以保存计费证据；拿到 `X-Generation-Job-Id` 时可查原任务，不自动重发。

仓库的公网 Nginx 配置默认允许 **600 秒**未读到后端响应数据；Chat Completions、Messages、Responses 和 Gemini 标准生成端点仍为 **24 小时**。这是代理读取空闲上限，不是请求总时限；代理超时也不代表上游生成被取消。线上生效值以实际部署配置为准。

**最终出图、出视频只传编排后的提示词，不带 `skill`。** 旧的 `/generations`、Responses、Messages、Gemini、图片和视频端点不再接受 `skill`；它们的普通模型调用不受影响。桌面仍须在实际文字调用点接入，并保留原本的断点、结构校验和回填逻辑。

工作台用于预览服务器的解析结果，不代表桌面所有实际调用点都已切换为远程。客户端只在已核对的生产调用点启用远程装配，失败不自动换路径重发。

### 运营：查看手册与无费用复测

运营会话可访问 `GET /api/v1/admin/skill-library` 查看索引，再传 `?path=<目录返回的路径>` 查看完整正文和生效修订。`POST /api/v1/admin/skill-rehearsal` 用同一套 `skill` 参数（字段直接放在 JSON 根对象）做无费用装配复测，返回手册路径、修订、使用片段 `part` 和字节数；不返回拼接提示词、不调用模型、不创建任务、不扣积分。

运营场景选项使用 `GET /api/v1/admin/skill-options?stage=…`（可带 `phase`、`asset_kind`、`source_mode`），与用户目录共用选择规则，但使用运营 Token 和运营样图地址。工作台的上传、卡片编辑、手册保存和删除接口已下线；已有正文与历史不删除。真实调用记录仍由 `GET /api/v1/admin/skill-runs` 查看。

人工结束未核实的文本结算后，`settlement_status=failed` 表示结算已终止。已交付结果仍可按原任务状态读取；结束操作不扣费、不退款，也不证明上游费用为零。

笑笑账单可在 `other` 中返回 `billing_mode=tiered_expr`、`billing_unit=token`、`matched_tier` 和 `cache_tokens`。平台保留这些账单证据，最终积分以核实的 `quota` 换算并加价。

笑笑视频账单的 `usage_facts.billable_seconds` 和 `seconds` 分别保留，分辨率来自 `usage_facts.resolution`。原单核账按请求号、型号及账单提供的任务号匹配，积分按实际 quota 换算。

视频实际时长、分辨率或画幅与请求不同不会导致交付失败。完成状态及原任务身份核对后，视频文件仍须有效。快速计费优先使用响应中的实际用量，最终以原单消费账单为准。

笑笑价格策略响应可返回 `video_base_pricing`（基础价、分辨率价格及按次固定费）和 `reference_video_pricing`（参考视频费率及未知时长回退策略）。字段缺失表示未解析出对应证据。

运营模型列表的 `xiaoxiao_catalog_details` 包含目录协议、接口、参数、媒体限制及报价证据。该字段不表示已发布执行能力。视频报价可使用 `per_request` 或 `per_second`，两者不可直接比较。

- 运营列表可使用 `xiaoxiao_catalog_rate_estimates` 展示按加价百分比计算的目录参考价。文本草稿参考价与已发布售价分别展示。

### 媒体任务状态与计费

笑笑图片生成与编辑分别使用其对应上游接口。平台不按结果 URL 域名名单过滤，实际下载仍检查公网 HTTP 或 HTTPS 地址并验证文件。账单已扣费不代表图片已交付。

查询已有媒体任务状态也会唤醒尚未核账的原单补查。状态接口不等待账单，不会重新提交生成。

`GET /v1/videos/{id}` 和 `GET /v1/media/{id}/url` 中的 ID 使用平台返回的任务 ID。图片结果通过 `GET /v1/media/{id}/url` 获取。任务状态和计费独立更新，任务完成后无需等待最终账单即可获取已验证的资源。上游明确错误会返回对应的可公开错误信息；存在上游标识时后台仍会继续核账。


用户端积分记录的每项包含 `key_alias`、`stream`、`input_tokens`、`output_tokens`、`cache_read` 和 `task_seconds`。未记录的数值及请求模式为 `null`。接口仅返回当前用户的任务，积分仍以十进制字符串返回。

运营端 `GET /api/v1/admin/recharge-summary` 接受 `username`、`from`、`to`、`source`、`status`、`order_no`，返回全量匹配的 `points` 与 `paid_amount` 十进制字符串。时间按创建时间，结束时间不包含边界。汇总采用原始发放和实付金额，包含后续冲正或退款的原记录。

### 笑笑视频模型配置

已配置并上架的视频模型通过 `POST /v1/videos` 请求。笑笑原生生成字段由上游判断是否支持，平台目录提供填写参考。可不传分辨率，未知参数和参数组合不会因目录配置不匹配而被拒绝。任务状态和资源通过 `GET /v1/videos/{id}` 与 `GET /v1/media/{id}/url` 获取。任务接受与最终账单确认分别更新。

### 运营历史统计的账务字段

`GET /api/v1/admin/overview/history` 的 `finance` 保留 `matched_upstream_usd`、`verified_difference_usd` 字段名，每日趋势另含 `matched_points_usd`。金额按人民币统计，折值按 1 积分 = 1 元计算。仅统计成功且全部调用账单和钱包记录匹配的任务。笑笑需有对应的账单确认记录，历史 AICost 需有冻结费率。无可比任务时金额为 `null`，每日覆盖率见 `coverage_ratio`。

`GET /api/v1/wallet/consumption` 的记录可包含 `billing_details`，其字段为 `mode`、`matched_tier`、`usage` 和 `tiers`。阶梯包含 `label`、`matched` 和平台积分 `rates`（`label`、`points`、`unit`）。接口不返回供应商成本、加价比例或上游请求标识。

积分消耗记录新增可选字段 `request_mode` 和 `media_usage`。前者为流式、非流式、同步或异步。后者可包含 `images`、`billable_seconds`、`video_seconds`、`resolution`。仅返回已记录且可公开的结果信息，历史缺失时省略。视频时长与计费秒数分别记录。

任务接口的可选 `icon` 可返回 `hailuo` 或 `wan` 等本地图标标识，客户端可使用内置资源展示。

笑笑任务原单核实且积分入账后，后台不再复查计费或自动退款。未核实或已核实但尚未入账的任务继续处理，任务交付状态独立更新。


运营账务筛选的 processing 包含等待证据、账单及入账。settled 仅匹配已结算，not_applicable 可单独查询无需结算的任务。运营界面将内部账务状态归为待计费、待核算、已完成、已终止，未发生结算的任务显示横线。

运营任务列表额外返回 billing_stage，取值为 awaiting_calculation、awaiting_accounting、settled、failed、not_applicable。运营筛选 settlement_status 支持 awaiting_calculation 和 awaiting_accounting。settled 筛选已完成核算并入账的任务，原 settlement_status 字段保留兼容。
笑笑通用视频匹配可从目录提取分辨率、秒数范围、画幅及其关联限制。弹性视频可通过参考图片、视频、音频字段传递素材，上游决定是否支持该请求。运营价格证据和价格策略可返回 `match_issue`，说明未匹配原因。相同维度及单位的冲突价取较小值用于目录参考；最终扣费按原单核实账单处理。

已确认的组合计费支持输出秒价加每次固定费用，以及每次费用加参考视频秒价。报价按所选分辨率和请求参数估算，最终积分以原单核实结果为准。参考素材费用以原单核实账单为准。请依据已发布模型的能力及参数调用。

## 模型目录的可调用状态

用户模型目录返回 `callable`。为 `false` 时，详情可能包含 `unavailable_reason`，用于说明平台配置的可用性。目录上架记录及参考价不保证当前可调用；请以接口实际返回为准。


模型目录的 `flexible_video` 为 true 时，视频请求可填写目录示例以外的时长、分辨率和画幅。参考素材可使用 `reference_images`、`reference_videos`、`reference_audios`。上游决定实际支持情况，平台继续校验文件安全。未知价格档位的预估使用已确认最高费率，最终按原单核实。

模型公开配置和笑笑目录中的素材说明供填写参考。原生视频请求中的参考素材由平台检查传输安全后转发，上游决定是否支持该素材组合。

### 按次多图响应

支持多图的笑笑同步图片接口可在 `data` 中返回多张图片。请求参数 `n` 由上游处理，实际输出张数可能不同。按次模型按一次请求结算，最终积分以核实账单为准。

### 笑笑原生请求参数

文本、图片和视频的原生生成选项不按运营目录的枚举、必填或组合规则拦截。平台保留鉴权、模型路由、请求大小和素材安全检查。流式文本仍需支持原单账单结算，并由平台请求上游返回用量。计费最终以核实的原单账单为准。

### 笑笑目录变更提醒

运营目录变更的 `kind` 可为 `added`、`changed`、`removed`。笑笑的 `removed` 表示型号从最近一次成功取得的完整上游目录中消失，提醒不改变平台上架状态。同步失败时保留上次有效目录。

## Wails 客户端接入

本文交给维护 Wails 客户端的开发助手，指导适配平台公开模型目录、文本和媒体生成、任务查询与账务展示。远程 Skill 的调用点矩阵见本文第 11 节。接口细节以 本文前述 API 接入指南 和实时返回的模型配置为准。

### 1. 适配范围

在 Wails 仓库先定位现有模型选择、Go 请求层、流式读取、素材上传、任务持久化、下载和积分展示的实际调用点，再修改并补测试。保留项目数据、提示词编排、断点与结果校验。不要在客户端保存供应商密钥或推算实际扣费。不要部署服务、提交凭据或为验收发起付费生成。

统一公网源地址为 `https://api.yuchuangworks.com`。仅使用正常验证证书的 HTTPS。OpenAI SDK 的 base URL 为 `https://api.yuchuangworks.com/v1`，Anthropic 和 Gemini SDK 按各自协议从源地址拼接路径，避免重复 `/v1`。客户端请求只面向平台。

### 2. 凭证与模型发现

- 登录 Token 用于 `/api/v1` 的账户、钱包、任务、Skill 目录。登录 `POST /api/v1/auth/login`，后台用 `POST /api/v1/auth/refresh` 刷新；成功后同时保存新 access/refresh token。并发刷新合并为一次，断网不清除会话。退出、停用或撤销后重新登录。
- 平台 API Key 由用户在网页创建并在 Wails 手动填写，用于模型发现和生成。不要把登录 Token 当平台 Key。凭证使用系统安全存储，不写日志、项目文件或错误上报。
- `GET /v1/models` 使用 `Authorization: Bearer <平台 API Key>`。读取 `data[].id` 作为公开调用名。`GET /v1/models/{id}` 获取该模型详情，路径段进行 URL 编码。不要使用展示名、`offering_id` 或供应商私有 ID 发生成请求。
- Key 可能只授权部分模型。401 提示检查 Key，200 空列表提示暂无可用模型。模型变更后重新获取；不能把目录中的展示参考价当成交付保证。

```http
GET /v1/models
Authorization: Bearer <平台 API Key>
```

### 3. 根据模型详情选择协议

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

### 4. 文本请求与流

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

### 5. 图片与视频交付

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

图片或视频可能直接返回完成结果，也可能返回 `202`。保存响应 `task_id`、视频 `id` 或 `X-Generation-Job-Id`，以及本次幂等键和所属账号。图片若返回 `data[0].b64_json`，立即校验并保存图片字节；Gemini 使用对应的 `inlineData`。同步内联结果不保证后续可下载，幂等重放也不会再次返回图片字节。获取结果 URL 后直接访问该地址，不向其他域名转发 Key。

```http
GET /v1/images/generations/{任务ID}
GET /v1/videos/{任务ID}
GET /v1/media/{任务ID}/url
Authorization: Bearer <平台 API Key>
```

按状态查询原任务，成功后读取结果 URL 接口返回的 `url`。直接访问该地址保存文件，轮询时设置退避和取消。任务状态和结算状态独立，交付成功后无需等待账单。实际时长、分辨率或画幅与请求不同不直接判失败，记录实际结果参数并验证文件有效。不要因为下载暂时不可用重新提交生成。

登录态任务中心可统一查询图片和视频，适合恢复本地列表。

```http
GET /api/v1/generations?type=media&limit=20
Authorization: Bearer <登录 access_token>
```

详情 `GET /api/v1/generations/{任务ID}`，有 `download_available: true` 时可用 `GET /api/v1/generations/{任务ID}/url` 获取下载地址。分页携带 `next_cursor`，筛选条件保持一致。查询仅限当前登录账号的任务。

任务列表和详情（含平台 Key 任务详情）的 `progress` 可选，包含 `stage`、`updated_at`、可选的 `percent`（当前阶段的 0–100 原始百分比）和 `cache_required`。`cache_required: true` 时用户端将上游进度映射到前 50%；`stage: "caching_result"` 的 `percent` 来自缓存下载字节，映射到后 50%。总长度未知时省略 `percent`；重试可能重新计量。不要把旧 `fetching_result` 的百分比当成缓存进度，也不要以进度百分比判断成品是否可下载。

### 6. 积分与账务

- 客户端用 `GET /api/v1/wallet` 和登录 Token 显示 `available_points`、`reserved_points`，按十进制字符串处理。消费明细用 `GET /api/v1/wallet/consumption`。
- 模型目录的起步价和估算价只供展示。文本按 Token 或档位，图片按张或按次，视频可能按秒或按次。模型价格可能变化，客户端不自行按供应商报价计算实扣。
- 文本固定预占 1 积分，不按理论最大 Token 预占；媒体按冻结的规则和请求参数预占。可信响应可用于临扣，最终按核实的笑笑原单和接单时冻结的加价比例补差。任务交付、账单核实与积分入账分别更新。
- 任务详情的 `delivery_status` 和 `settlement_status` 分开展示。`actual_charged_points`、`due_points` 为 `null` 时表示尚无依据，不显示为零。上游没有明确退款证据时平台不会因此自动退款。账单未出不代表免费。
- 消费明细的 `request_mode`、`media_usage` 等字段可能缺失；图片张数、计费秒数和视频实际秒数分开展示。客户端不以这些字段自行修改余额。

#### 拉取模型价格与单次报价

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

{"model_id":"<视频公开调用名>","parameters":{"seconds":5,"resolution":"720p"}}
```

示例仅在该模型允许上述参数和值时适用。报价接口使用 `seconds` 表示视频秒数；图片按其允许的数量和参数填写。只传报价参数，不传提示词、文件或 `skill`。参数以 `quote-parameters` 返回的 `parameters`、`parameter_pairs` 为准。并非所有文本模型都支持生成可确定的单次报价，无法报价时保留按实际用量结算的说明。

成功返回 201，读取 `quoted_points`、可选 `reserve_points`、`catalog_estimated_points` 和 `expires_at`。这些字段分别是报价估算、预占估算、目录估算，缺失时不填零。报价不会发起生成；直接调用标准生成接口无需先报价。参数变动或报价过期时重新报价。最终实扣以平台账务记录为准。

### 7. 重试与恢复

每个新的逻辑生成请求创建并持久化一个 `Idempotency-Key`，长度不超过 128 字符。收到任务 ID 后优先查原任务。网络超时、断流、提交结果未知或 `reconciliation_required` 时，不换键自动重发，不切换协议重发。没有任务 ID 时保留原键与错误信息，提示用户核对原单。`prior_usage_pending` 表示前次请求仍待确认，不等于余额耗尽。明确的参数错误可修改后由用户发起新的请求。

### 8. 远程 Skill

只在经核对的文字编排调用点，通过 `POST /v1/chat/completions` 顶层 `skill` 传场景、来源和选项。目录与样图使用登录 Token，文字调用使用平台 Key。最终图片和视频请求不带 `skill`。不要将复核、翻译、修复等同阶段子调用全部自动加上 Skill。具体场景与无费用复测见第 11 节。

### 9. 验收

用模拟 HTTP 和本地文件验证以下情况，并列出实际修改的 Wails 调用点。

1. 模型列表和详情按 Key 加载，正确区分同名模型、协议、模式和参数限制。
2. 文本非流式、SSE、取消和断流分别按协议处理，工具调用不丢失。
3. 文生图与图生图使用正确请求体；文生视频与素材视频按配置上传。验证同步内联、异步轮询、下载和重启恢复。
4. 模拟已交付但待结算、已扣费但交付失败、余额不足、上游明确错误和未知提交，确认没有重复付费请求或虚构退款。
5. 验证登录刷新并发、Key 与登录 Token 隔离、无效素材提示、Skill 只在指定文字调用点启用。

交付测试结果及未验证项。模拟通过不代表真实付费生成已验收。

### 10. 模型字段速查

#### 1. 获取模型与配置

使用用户填写的平台 API Key，调用 `GET https://api.yuchuangworks.com/v1/models`，请求头为 `Authorization: Bearer <平台 API Key>`。列表 `data[].id` 是公开调用名。选中后调用 `GET /v1/models/<模型ID>` 获取详情，路径中的 ID 做 URL 编码。

| 返回字段 | Wails 使用方式 |
|---|---|
| `id` | 请求体的 `model`，或 Gemini 请求路径中的模型 ID |
| `capability`、`modes` | 显示可用能力与输入模式 |
| `api[]` | 选择 `protocol`、`endpoint`、`mode`，按该协议组装请求 |
| `api[].streaming`、`async` | 分别决定能否流式输出、是否处理异步任务 |
| `api[].image_input` | 文本协议支持内联图片输入时为 `true`，图片按该协议的消息格式传入 |
| `parameters` | 模型公开参数，读取 `values`、`minimum`、`maximum`、`step`、`default`、`required` 等实际存在的属性 |
| `parameter_pairs` | 按 `fields` 和 `pairs` 限制参数组合 |
| `api[].temperature` | 历史目录可能包含此字段；新平台文本配置不再提供采样温度范围、默认值和必填设置 |
| `api[].image_upload`、`video_uploads`、`media_inputs` | 当前协议的素材字段、数量、格式和大小限制，以实际返回为准 |

缺失的字段不自行补成必填。切换模型或协议时重新读取配置，清除不适用的输入。目录中的范围和默认值可能随运营配置变化。

#### 2. 文本字段

| 协议 | 输入 | 输出 Token 上限 | 采样温度 |
|---|---|---|---|
| OpenAI Chat | `messages[]` | `max_tokens` 或 `max_completion_tokens`，只传一个 | `temperature` |
| OpenAI Responses | `input` | `max_output_tokens` | `temperature` |
| Anthropic Messages | `messages[]`，可选 `system` | `max_tokens` | `temperature` |
| Gemini | `contents[].parts[].text` | `generationConfig.maxOutputTokens` | `generationConfig.temperature` |

Token 上限是正整数。读取顶层 `max_output_tokens` 及公开配置中的默认值，未公布上限时不要自行设定平台上限。采样温度可按所选协议传入，无需在平台模型配置中设置范围。流式开关仅在该协议允许时使用，Gemini 使用目录给出的流式端点。

#### 3. 图片字段

| 字段 | 类型与用途 |
|---|---|
| `model`、`prompt` | OpenAI 图片接口的模型调用名、文字描述 |
| `n` | 图片输出张数，整数，仅在模型公布时按范围传入 |
| `size`、`resolution`、`aspect_ratio` | 模型公布的尺寸、分辨率和画幅，按对应字段与枚举传入 |
| `quality`、`output_format`、`moderation` | 模型公布的质量、编码格式和审核模式 |
| `response_format` | OpenAI 图片结果包装方式，`url` 或 `b64_json` |
| `image` / `image[]` | OpenAI 图生图的 multipart 文件，按 `image_upload` 限制上传 |
| `generationConfig.responseModalities` | Gemini 图片请求使用 `["TEXT","IMAGE"]` |
| `generationConfig.imageConfig.imageSize`、`aspectRatio` | Gemini 原生图片配置；旧版固定 `1024x1024` 对应 `1K` 和 `1:1` |

OpenAI 文生图使用 `POST /v1/images/generations` JSON。图生图使用 `POST /v1/images/edits` multipart。Gemini 图片使用目录公布的 `:generateContent` 路径，文字和参考图片放在 `contents[].parts[]`，图片用 `inlineData.mimeType` 和原始 Base64 `inlineData.data`。

#### 4. 视频字段

| 字段 | 类型与用途 |
|---|---|
| `model` | 公开模型调用名 |
| `prompt` | 动作和画面描述，是否必填看 `api[].video_prompt` |
| `seconds` | 目标时长，整数秒；例如 `4` |
| `duration` | 支持该名称的协议可替代 `seconds`，两者不能同时传 |
| `resolution`、`aspect_ratio` | 分辨率和画幅，使用模型公布的值和大小写 |
| `size`、`quality`、`reference_mode` | 仅按模型公布的字段和选项传入 |
| `audio` | 布尔值，控制生成音轨，和参考音频文件分开 |
| `images`、`reference_images`、`start_frame`、`end_frame`、`videos`、`audios`、`audio_reference` | 素材字段，各模型可能只支持其中一部分；以 `video_uploads` 的名称、格式、数量与必填限制为准 |

`POST /v1/videos` 无素材时可使用 JSON。上传本地文件时使用 multipart，重复同名文件字段上传多张。视频超分选择 `video_upscale` 模式，上传一个 `videos` 文件，按公布配置传 `resolution` 和 `fps`，不传 `prompt` 或 `seconds`。

视频时长不使用 `count`，也不使用图片的 `n`。例如 `happywan-seconds` 在模型允许 4 秒时可提交以下 JSON。

```json
{"model":"happywan-seconds","prompt":"镜头缓慢推进","seconds":4,"resolution":"720P","aspect_ratio":"16:9"}
```

对应 multipart 的时长字段为 `seconds=4`。参考图片字段按该模型实际公布的名称上传，例如目录公布 `reference_images` 时使用同名文件分片。

#### 5. 报价与任务

普通生成直接调用所选协议，无需先申请报价。需要显式报价时，`GET /v1/models/<模型ID>/quote-parameters` 返回报价参数，`POST /v1/quotes` 的 `parameters` 使用公开字段名。视频使用 `seconds`，图片数量使用 `n`，不传内部计费字段 `count`。

媒体响应为 `202` 时保存任务 ID，按 API 接入指南查询任务。同步图片可能直接返回图片字节或 Base64。超时先用原幂等键核查，避免重复生成和计费。

### 11. 远程 Skill 接入任务与验收

把本文完整交给负责修改 Wails 项目的 AI 编码助手。下文是任务与验收要求。只实现统一接口，不保留第二套远程请求方式。

#### 1. 任务

在当前 Wails 仓库实现远程 Skill。先找实际生产的目录、样图和文字调用点，以及每个调用点往模型请求中加入哪些本地手册，再修改现有链路与测试。**不要按阶段名对所有文字请求盲目添加 `skill`**：复核、翻译、修复等子调用可能共用阶段名，但不一定用同一份手册。独立本地模式及未能对齐的调用保持原样，逐项说明未接入原因。不要部署服务端、调用付费模型或提交凭据。

#### 2. 职责与鉴权

- **Wails**保留项目配置、调用点选择、用户材料、任务输出契约、格式和业务校验、断点与结果回填。只移除经核对由远程替换的本地手册块。
- **服务器**根据 `skill` 选择并裁切私有正文，装配后请求文字模型。选择器只拿选项 ID、标签、分类、样图，不下载私有手册正文。
- **登录 Token**用于目录与样图；**平台 API Key**用于文字生成，两者不可互换。统一接口基地址：`https://api.yuchuangworks.com`。

#### 3. 统一目录

| 请求（同一路径，以参数区分） | 返回 |
| --- | --- |
| `GET /api/v1/skills` | `items` 为阶段元数据，`scenes` 为场景元数据 |
| `GET /api/v1/skills?stage=storyboard&phase=photography` | `items` 为适用选项，元素含 `id`、`kind`、`label`、可选 `preview_url` |
| `GET /api/v1/skills?preview=cinema.ozu-low-angle` | 样图字节。优先使用目录原样返回的 `preview_url`；不要与阶段参数混用 |

编剧、大纲查询附适用的 `source_mode`，资产查询附 `asset_kind`。客户端以目录实际返回的选项为准，不把 `_` 共享手册、可查阅文件或显示名称当成选项 ID；目录缓存须至少区分阶段、子阶段、来源和资产类型。

#### 4. 统一模型请求

```http
POST /v1/chat/completions
Authorization: Bearer <平台 API Key>
Content-Type: application/json
Idempotency-Key: <本次逻辑调用唯一编号>
```

```json
{
  "model": "<平台公开文字模型 ID>",
  "stream": false,
  "messages": [
    {"role": "system", "content": "这里是 Wails 原任务契约，去掉本次由服务端装配的手册。"},
    {"role": "user", "content": "这里是本集原文、项目事实和经校验的输入材料。"}
  ],
  "skill": {"stage": "script", "source_mode": "novel", "episode": 1, "option_ids": ["story.drama"]}
}
```

`model` 从平台模型目录取得；不是供应商私有模型名。`skill.stage` 必填；`profile` 可省略，显式传则只接受 `wails-v1`。`option_ids` 可省略或传空数组，最多四个、每类最多一个，不传 `null`。其他无关字段直接省略，不用空字符串占位。省略整个 `skill` 是普通 Chat，不是远程装配失败后的自动重试。

##### 场景与参数

| 调用点 | `skill` 示例 | 装配或接入注意 |
| --- | --- | --- |
| 创作大纲 | `{"stage":"outline","source_mode":"idea","option_ids":["story.drama"]}` | 来源决定手册与段落；灵感不等同普通小说改编 |
| 创作剧本 | `{"stage":"script","source_mode":"novel","episode":1,"option_ids":["story.drama"]}` | 可选题材、画风、时代、摄影；仅 `episode:1` 有首集规则。集号 1–10000 |
| 成品拆分／整理 | `{"stage":"outline","source_mode":"script"}`／`{"stage":"script","source_mode":"script","episode":1}` | 分别用拆分、整理手册，不传风格选项；桌面单集确定性拆分不必发模型请求 |
| 基础实体／衍生 | `{"stage":"entities"}`／`{"stage":"derivatives"}` | 基础实体建议只委托设计手册。题材、媒介、时代若已在原用户消息，不再以选项重复提交；衍生无选项 |
| 直接分镜初稿 | `{"stage":"storyboard","phase":"draft"}` | 不默认注入额外手册；不把它换成摄影 |
| 定切点摄影／组内摄影 | `{"stage":"storyboard","phase":"photography","option_ids":["cinema.ozu-low-angle"]}` | 定切点用 `photography`，组内允许决定切点用 `direct_photography`；跨请求没有手册修订锁定，不把活跃断点或多组处理中途切到另一来源 |
| 场景设定图提示词 | `{"stage":"asset_prompt","asset_kind":"scene","option_ids":["art.ghibli","cinema.ozu-low-angle"]}` | 仅在文字编排调用；通用保真段、画风与场景手册（同类共享回退）、摄影包和附录 C 由服务器负责，不再本地拼接同样的内容 |
| 角色／道具设定图提示词 | `{"stage":"asset_prompt","asset_kind":"character","option_ids":["art.ghibli"]}` | 道具用 `prop`；不传摄影选项。不把基础资产与锁定父图的变体混用 |
| 定稿视频提示词精修 | `{"stage":"video_prompt","phase":"locked_refinement","option_ids":["video_profile.seedance"]}` | 若桌面选择「自动」，按当前媒体供应商与型号解析为有效 ID 再传；不传选项时服务器走通用协议，不等于自动识别 |

`source_mode` 支持 `novel`（默认）、`idea`、`poem`、`news`、`sequel`、`script`，只用于大纲／编剧。最终出图或出视频请求只传编排结果，**不再附 `skill`**。

##### 分镜连续性预识别

文字请求携带有效的 `wails-v1` 分镜 Skill 时，平台可使用同一用户所选模型判断是否添加通用镜头连续性指令。识别和正式生成分别按该模型的文本费率计费，识别内容不会写入客户端响应。其他阶段、未带 Skill 或显式指定 `skill_paths` 的请求不触发此识别。

识别失败或输出不可解析时继续使用原 Skill。相同幂等键不会重复发起识别，处理中可使用原键重试。未知阶段或配置档在参数结构合法时忽略 Skill，未知字段、类型错误和已知场景的不合法参数仍报错。识别仅覆盖一般连续性，不识别具体武器技法。

`wails-v1` 分镜初稿（`storyboard` / `draft`）另有不计费的本地规则识别，报告在 `X-Skill-Manifest` 的 `recognition` 字段；运营排演也可传 `story_text` 核对。`evaluated` 表示已运行规则，`combat_hint` 表示命中武戏线索，`weapon_kinds` 和 `formation_hint` 在命中时出现，只表示识别，不表示自动装入手册。显式 `skill_paths` 请求保留原装配路径。

#### 5. 切换与验收

1. **验证目录**：用模拟 HTTP 测试阶段、按场景筛选、样图与空结果；检查 Token 只发到可信平台地址，不向其他源发送，不记录凭据或私有手册正文。
2. **验证装配**：运营用 `POST /api/v1/admin/skill-rehearsal`，把示例的 `skill` 各字段直接放在 JSON 根对象；核对 `manuals` 中的路径、顺序、修订和 `part`。复测不调用模型、不扣费、不写正式调用历史。
3. **验证出站（隔离环境）**：用模拟服务覆盖定稿摄影、场景图、首集编剧，断言使用统一 Chat 路径和顶层请求体；验证普通 JSON 文本 `choices[0].message.content`，继续使用流式调用的分支验证 Chat SSE 的 `choices[0].delta.content` 与 `[DONE]`。确认本地手册不重复、客户端原任务契约和用户消息保留，结果仍走原校验和回填。若有授权的隔离完整调用，再核对运营调用记录。
4. **验证错误与恢复**：缺选项、鉴权失败或手册缺失时给出明确错误；超时或受理结果不明保留同一逻辑调用的 `Idempotency-Key`，先查任务，不换新 Key 或改走旧入口重发。Chat 不保证重放历史文本。

交付时列出修改文件、已接入与保留本地的调用点、模拟请求断言、运行过的测试和未实测项。不要把匿名 `401` 或模拟测试写成生产生成验收通过。
### 用户工作台成品链接

登录用户通过 `GET /api/v1/generations/{id}/url` 获取本人图片或视频的 JSON 地址 `{"url":"..."}`。平台 Key 使用 `GET /v1/media/{id}/url`。生成图片和视频返回有效期为 1 小时的平台签名链接。缓存尚未完成时继续查询原任务。暂时下载失败只重试读取原任务；`progress.stage: "caching_retry"` 表示等待或执行新一轮缓存，此时不返回百分比。保存成功后才提供链接。源结果明确过期时停止重试并记录交付失败。视频状态也可返回 `result_url`。链接到期后请使用已保存的文件。

运营模型测试通过 `GET /api/v1/admin/model-tests/{id}/url` 获取当前运营本人测试结果的预览地址。链接有效期不超过原测试结果的 20 分钟有效窗口。使用运营登录态请求地址，带 Skill 的私有结果不提供媒体链接。

### 运营媒体价格分档

运营可配置基础价及尺寸、分辨率、比例、质量、成片时长的附加价。视频首帧、尾帧、参考图片和参考音频可按是否提供设置附加价，服务端根据提交素材判断，客户端无需传入计费标记。参考视频时长可按实际秒数单独累计，每段向上取整。参数附加价与基础价累计后应用加价比例。响应未提供或无法匹配的选项跳过对应附加价，账单加价最终以核实的上游净消费结算。旧组合价格继续兼容。

### 用户模型目录的配置来源

`GET /api/v1/models` 及详情的参数和价格来自平台当前配置。缺少有效配置时不使用旧合同或上游目录报价填充。目录同步不改写运营保存的价格。

### 任务详情参数展示

用户和运营任务详情的 `details.parameters` 返回匹配当前模型配置的 `name`、`label`、`value`。历史任务也使用当前字段和标签，未匹配项省略。兼容的旧媒体字段仅在当前配置存在对应字段时返回。已记录的积分金额保持不变，查询详情不会重新计费。提示词、素材地址和凭据不通过此列表返回。

运营模型列表响应的 `reference_price_rule` 为平台保存或精确还原的参考价，`reference_price_estimated` 标记还原值，`markup_percent` 为已保存的加价百分比。字段缺失表示未记录。平台售价继续使用 `pricing_rule`。
