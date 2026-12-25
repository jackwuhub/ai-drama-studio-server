# Wails 模型接口与参数对接说明

## 1. 获取模型与配置

使用用户填写的平台 API Key，调用 `GET https://api.yuchuangworks.com/v1/models`，请求头为 `Authorization: Bearer <平台 API Key>`。列表 `data[].id` 是公开调用名。选中后调用 `GET /v1/models/<模型ID>` 获取详情，路径中的 ID 做 URL 编码。

| 返回字段 | Wails 使用方式 |
|---|---|
| `id` | 请求体的 `model`，或 Gemini 请求路径中的模型 ID |
| `capability`、`modes` | 显示可用能力与输入模式 |
| `api[]` | 选择 `protocol`、`endpoint`、`mode`，按该协议组装请求 |
| `api[].streaming`、`async` | 分别决定能否流式输出、是否处理异步任务 |
| `parameters` | 模型公开参数，读取 `values`、`minimum`、`maximum`、`step`、`default`、`required` 等实际存在的属性 |
| `parameter_pairs` | 按 `fields` 和 `pairs` 限制参数组合 |
| `api[].temperature` | 当前文本协议的温度范围、默认值和必填标记 |
| `api[].image_upload`、`video_uploads`、`media_inputs` | 当前协议的素材字段、数量、格式和大小限制，以实际返回为准 |

缺失的字段不自行补成必填。切换模型或协议时重新读取配置，清除不适用的输入。目录中的范围和默认值可能随运营配置变化。

## 2. 文本字段

| 协议 | 输入 | 输出 Token 上限 | 采样温度 |
|---|---|---|---|
| OpenAI Chat | `messages[]` | `max_tokens` 或 `max_completion_tokens`，只传一个 | `temperature` |
| OpenAI Responses | `input` | `max_output_tokens` | `temperature` |
| Anthropic Messages | `messages[]`，可选 `system` | `max_tokens` | `temperature` |
| Gemini | `contents[].parts[].text` | `generationConfig.maxOutputTokens` | `generationConfig.temperature` |

Token 上限是正整数。读取顶层 `max_output_tokens` 及公开配置中的默认值，未公布上限时不要自行设定平台上限。温度是数字，按所选 `api[].temperature` 校验。流式开关仅在该协议允许时使用，Gemini 使用目录给出的流式端点。

## 3. 图片字段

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

## 4. 视频字段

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

## 5. 报价与任务

普通生成直接调用所选协议，无需先申请报价。需要显式报价时，`GET /v1/models/<模型ID>/quote-parameters` 返回报价参数，`POST /v1/quotes` 的 `parameters` 使用公开字段名。视频使用 `seconds`，图片数量使用 `n`，不传内部计费字段 `count`。

媒体响应为 `202` 时保存任务 ID，按 API 接入指南查询任务。同步图片可能直接返回图片字节或 Base64。超时先用原幂等键核查，避免重复生成和计费。
