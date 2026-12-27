# Wails 媒体任务接口修订说明

本次修改统一图片、视频的任务查询和结果读取。本文对应本次代码，部署后客户端再切换。Wails 项目不在本次服务端改动范围内。

## Wails 当前接入重点

现有 Wails 使用平台 Key 提交媒体生成，使用登录 access_token 读取账号任务。按当前客户端实现，优先修改以下位置。

| 客户端位置 | 适配内容 |
|---|---|
| `engineapi-yuchuang-jobs.go` 的 `progressYCJob` | 保留登录态 GET /api/v1/generations/{id}。解析 status、progress、result.outputs。删除 GET /api/v1/generations/{id}/content，直接下载 outputs 中的 url。 |
| `engineapi-yuchuang.go` 的 `ycRemoteTasks` | 删除登录态 GET /api/v1/generations/{id}/content 调用。先读取详情，取 result.outputs[].url 下载。列表继续使用 GET /api/v1/generations?type=media。 |
| `engineapi-yuchuang-jobs.go` 的 `applyYCReceipt` | 异步图片及视频响应从 id 读取任务 UUID，图片同步响应继续读取 X-Generation-Job-Id。保留 data 中的同步图片处理。 |

下载时使用不携带平台 Key 和登录凭证的 HTTP 请求。校验返回的媒体类型及内容后写入本地缓存。图片可能有多个输出，逐项保存。链接失效时重新查询任务，若仍无可用地址则提示用户。不要自动重新生成。

任务列表批量返回状态和进度，页面直接使用 items。任务详情用于单任务轮询。登录账号切换时清空旧账号任务并取消旧请求。

## 一、变化与接口清单

| 用途 | 以前 | 现在 |
|---|---|---|
| 图片任务查询 | GET /v1/images/generations/{id} | GET /v1/generations/{id} |
| 视频任务查询 | GET /v1/videos/{id} | GET /v1/generations/{id} |
| 获取图片或视频地址 | GET /v1/media/{id}/url | 从统一查询的 result.outputs[].url 读取 |
| 登录用户任务详情 | GET /api/v1/generations/{id}，下载另取地址 | 同一路径，详情直接带结果 |
| 登录用户任务列表 | GET /api/v1/generations | 同一路径，每行包含状态、进度及可用结果 |
| 图片生成 | POST /v1/images/generations | 保留，支持同步及可选异步偏好 |
| 图片编辑 | POST /v1/images/edits | 保留，multipart 上传 |
| 视频生成 | POST /v1/videos | 保留 |

旧的三个平台 Key 媒体查询路径已移除。平台 Key 的通用 POST /v1/generations 和 POST /v1/generations/{id}/refresh 也已移除，生成请调用对应协议端点。登录工作台内部生成及刷新接口保留。登录态 /api/v1/generations/{id}/url 暂留供历史记录人工恢复，普通新任务不需要调用。文本接口不在本次媒体任务查询改造范围内。

## 二、认证与任务 ID

平台 Key 调用使用 `Authorization: Bearer <平台 Key>`。统一详情仅允许创建任务的账号和原始 Key 查询。登录任务列表和详情使用登录 access_token，查询当前账号全部任务，可包含不同 Key 的任务。两类凭证不能互换。

平台任务 ID 为 UUID。图片同步响应读取 `X-Generation-Job-Id` 响应头，异步图片读取响应 `id`，视频读取 `id`。客户端现有 `task_id` 解析需补充 `id`，并验证 UUID。保存 ID、账号、模型和本次请求的幂等键。上游 request_id 不用于查询。

## 三、生成请求及响应

每次逻辑生成建议提供唯一 `Idempotency-Key`，网络结果不确定时重用同一个键。不同请求内容不能复用同一键。模型调用名从 GET /v1/models 获取，按模型的 api、parameters 和 parameter_pairs 确定可用参数。

### 图片生成

```http
POST /v1/images/generations
Authorization: Bearer <平台 Key>
Idempotency-Key: <唯一编号>
Content-Type: application/json

{"model":"<模型调用名>","prompt":"雨中的车站","n":1,"size":"1024x1024"}
```

必填 model、prompt。n、size、quality、response_format 等按模型支持情况传入。默认 URL 形式的成功响应示例

```json
{"created":1790000000,"data":[{"url":"https://assets.example.com/image.png"}]}
```

响应头包含 X-Generation-Job-Id。支持的模型可指定 response_format 为 b64_json，成功时 data[].b64_json 是 Base64。URL 直传模型不支持 b64_json 时请求会在提交前拒绝。内联图片应立即保存，不能保证以后再次获得原始字节。

需要异步查询时可加 `Prefer: respond-async`。返回 202 时读取 ID，再查询统一详情。

```json
{"id":"00000000-0000-0000-0000-000000000001"}
```

异步偏好不保证立即返回，上游提交可能耗时。仅返回内联字节且无法后续获取时，服务端直接返回图片响应。默认同步等待已有任务最长 3 分钟，超时可能返回 504 和 id，应查询原任务，避免重新计费。

### 图片编辑

`POST /v1/images/edits` 使用 multipart/form-data。字段 model、prompt 和 image 文件必填，其他字段按模型支持情况传入。由 HTTP 客户端生成 boundary。响应和异步偏好与图片生成相同。

```bash
curl "$BASE/v1/images/edits" -H "Authorization: Bearer $KEY" \\
  -H "Idempotency-Key: $REQUEST_KEY" -H 'Prefer: respond-async' \\
  -F "model=$MODEL" -F 'prompt=改为夜景' -F 'image=@./source.png'
```


### 视频

```http
POST /v1/videos
Authorization: Bearer <平台 Key>
Idempotency-Key: <唯一编号>
Content-Type: application/json

{"model":"<模型调用名>","prompt":"镜头缓慢推进","seconds":5}
```

model、prompt 必填。seconds 为整数秒，支持快捷选项最小值至最大值之间的整数，仅校验运营明确配置的参数联动。分辨率等按模型配置填写。参考素材使用 multipart/form-data，按模型公布的槽位上传 images、videos 等文件。

```json
{"id":"00000000-0000-0000-0000-000000000001","object":"video","status":"queued","progress":0}
```

提交响应可能已完成。视频响应中的原生 progress 为整数，查询和展示统一使用下面的任务详情，避免将原生进度与总进度混用。

## 四、统一任务详情

```http
GET /v1/generations/00000000-0000-0000-0000-000000000001
Authorization: Bearer <平台 Key>
```

登录态使用 GET /api/v1/generations/{id}，响应媒体字段相同。现有 Wails 使用此路径。以下为节选，其他账务和模型字段仍会返回。

处理中示例

```json
{
  "id":"00000000-0000-0000-0000-000000000001",
  "type":"video",
  "status":"in_progress",
  "delivery_status":"pending",
  "settlement_status":"awaiting_bill",
  "download_available":false,
  "progress":{"stage":"generating","percent":34,"updated_at":"2026-12-28T00:00:00Z"},
  "result":null,
  "error":null
}
```

完成示例

```json
{
  "id":"00000000-0000-0000-0000-000000000001",
  "type":"video",
  "status":"completed",
  "delivery_status":"delivered",
  "settlement_status":"awaiting_bill",
  "download_available":true,
  "progress":{"stage":"completed","percent":100,"updated_at":"2026-12-28T00:02:00Z"},
  "result":{"outputs":[{"type":"video","url":"https://assets.example.com/video.mp4","mime_type":"video/mp4","expires_at":"2026-12-28T01:02:00Z"}]},
  "error":null
}
```

字段说明

- status 为 queued、in_progress、completed、failed、unknown。unknown 表示提交结果待确认，不自动再次生成。
- progress 可为 null。stage 为 queued、generating、fetching、caching、retrying、completed。percent 为总进度，可能省略。updated_at 为进度记录时间。
- 需要缓存的任务，生成阶段映射到 0–50%，缓存阶段映射到 50–100%，交付完成才显示 100%。例如上游 68% 对应 34%，缓存 35% 对应 67.5%。无需缓存的直传任务使用实际生成进度。无测量值、获取或重试阶段可不返回 percent。客户端直接显示 percent，不再乘除，不补第二个百分比。
- result 为 null 或包含 outputs 数组。每项 type 为 image 或 video，url 为可访问地址，mime_type、expires_at 可能省略。图片可能有多项，逐项保存。直接请求 URL，不附平台 Key。链接会过期，建议及时下载到本地。直传地址由供应商提供，平台不能保证延长有效期。
- download_available 表示平台记录的可下载状态。历史记录、失效签名或缺少可验证结果时，即使状态 completed，result 也可能为 null。登录用户可按需尝试旧的 /api/v1/generations/{id}/url 恢复历史结果；无法恢复时提示用户，不自动生成。
- error 失败时为含 code、message 的对象，其他情况可为 null。交付状态与结算状态独立，账单未核实不影响读取已交付结果。

## 五、任务列表与轮询

```http
GET /api/v1/generations?type=media&limit=20
Authorization: Bearer <登录 access_token>
```

返回 items、next_cursor、status_counts。每个媒体 item 与详情使用相同的媒体字段，直接渲染进度和结果。下一页传 cursor=上次 next_cursor，并保持筛选一致。可用 type=image、video、media，按需传 status、download_available、api_key_id。next_cursor 为空表示没有下一页。

```json
{
  "items":[{"id":"00000000-0000-0000-0000-000000000001","type":"image","status":"in_progress","download_available":false,"progress":{"stage":"caching","percent":67.5,"updated_at":"2026-12-28T00:01:00Z"},"result":null,"error":null}],
  "next_cursor":"",
  "status_counts":{"in_progress":1}
}
```

列表每次批量返回该页结果，不逐条查询详情。列表刷新按页面可见性定时拉取，建议 3–5 秒起并退避，页面退出时取消。单任务详情页可单独轮询统一详情。遇到 completed 且 outputs 存在就下载，failed 展示错误，unknown 显示待确认。没有百分比显示不确定进度条。网络错误保留原任务并退避，不能重新 POST 生成。

## 六、参数错误

可定位的参数错误返回 422。示例

```json
{
  "error":{
    "code":"INVALID_INPUT",
    "message":"seconds: 需要 5–15 范围内的整数",
    "details":{"field":"seconds","message":"需要 5–15 范围内的整数","minimum":5,"maximum":15}
  }
}
```

具体范围由模型配置决定。部分错误包含 options、fields、pairs，分别表示允许选项、联动字段及允许的组合。部分通用错误只有 error.code 和 error.message。原生协议或上游错误可能使用对应协议的错误格式，保留原始 HTTP 状态和可公开的信息。400/422 不应自动重试。401 检查凭证，404 检查任务归属，409 检查幂等键是否冲突。

模型目录 GET /v1/models 仍使用平台 Key。本文的请求示例适用于 Wails 使用平台 Key 的接入方式。若客户端使用登录态，任务列表和详情使用上文的 /api/v1 路径。其他模型的外部协议见官网 API 接入指南。

## 七、适配与验收

1. 删除三个旧平台 Key 查询调用和旧 progress_detail、stage_percent、cache_required 的显示逻辑。
2. 保存统一任务 ID，详情使用统一 GET，结果取全部 outputs；区分 200 同步响应和 202 异步响应。
3. 登录列表直接消费 items，保留分页、筛选与刷新。切换账号时清空缓存并取消旧请求。
4. 校验图片编辑 multipart、视频素材上传、秒数范围、失败与超时、历史无结果、链接过期和多图。
5. 参数错误读取 HTTP 状态与 error.code、error.message；部分原生错误还包含 error.param。422 按具体字段提示用户修改，401 检查凭证。超时先查询原任务，复用原幂等键处理不确定提交。
6. 服务端改动需要与官网文档同步发布。客户端上线前使用测试账号验证真实模型的权限、协议和结果链接；本次自动测试不调用付费上游。
