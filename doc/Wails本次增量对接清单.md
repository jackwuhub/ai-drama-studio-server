# Wails 本次增量对接清单

本文交给 Wails 开发人员，用于接入平台的媒体任务、结果链接和远程 Skill。以平台当前源码为基准，联调前确认服务端已部署对应版本。

## 先看改动范围

已查看当前 Wails 源码。请在现有禹创适配上增量修改，保留已工作的登录、模型选择、项目回填和本地 Skill 模式。以下按当前代码标注，开发时以实际分支为准。

| 类型 | 现状与处理 |
| --- | --- |
| 保留 | `engineapi-yuchuang-client.go` 的平台请求与鉴权、模型目录、已有任务持久化与图片落盘逻辑。复用通用中转的视频轮询和下载能力，保持其他供应商原有行为。 |
| 修改 Skill 目录 | `engineapi-yuchuang-skills.go` 的 `ycSkillStages`、`ycSkillOptions` 和样图路径校验目前走旧目录。改用 `GET /api/v1/skills` 及场景查询参数，支持返回的 `scenes` 和原样 `preview_url`。 |
| 修改 Skill 请求 | `engineapi-yuchuang-project-text.go` 当前使用 `/v1/generations`，`ycSkillRequest` 缺少 `phase`、`episode`。改用 Chat，补齐场景字段与回执校验，按实际调用点传参。已有文本恢复和防重复提交逻辑继续保留。 |
| 修改媒体取回 | `engineapi-yuchuang-jobs.go` 的图片任务取回及 `engineapi-yuchuang.go` 的任务下载仍调用 `/content`。改为先查询任务，再取 `/url`，下载后复用现有校验、暂存、落盘和回填。 |
| 新增或补齐 | 禹创视频任务的状态与结果适配、统一 URL 获取和无凭证下载、Skill 回执校验、链接过期与下载失败恢复测试。已有通用视频代码可复用，避免新增第二套任务系统。 |

请先检查是否已有同等能力，已实现且满足下文要求的部分直接保留。此次不要求重做 Skill 选择界面，也不要求改其他供应商协议。完成后按“保留 / 已修改 / 新增 / 未完成”逐项报告，并列出测试结果。

## 1. 地址与凭证

平台源地址为 `https://api.yuchuangworks.com`。模型、生成和媒体任务接口使用 `Authorization: Bearer <平台 API Key>`。账户、钱包、登录态任务和 Skill 目录使用登录 access token。两种凭证不能混用。模型调用名从 `GET /v1/models` 的 `data[].id` 获取。

## 2. 视频建单、查询和保存

1. `POST /v1/videos` 提交一次，使用稳定的 `Idempotency-Key`。JSON 示例见下方。参考素材按模型公开字段通过 multipart 上传。
2. 从响应保存 `id`、`task_id` 或响应头 `X-Generation-Job-Id`，同时保存账号、模型和幂等键。任务可能返回 HTTP 202。
3. 每隔约 3–5 秒请求 `GET /v1/videos/{id}`，读取 `status`。处理中继续查询，`succeeded` 后读取 `result_url`。`failed` 时展示错误并停止，`submit_unknown` 时保留原单等待核对。支持取消和网络错误退避。
4. 也可在结果可用后调用 `GET /v1/media/{id}/url`，读取 JSON 中的 `url`。直接 GET 该链接，校验 MP4 后保存到项目路径并回填。视频由平台下载、校验和转存，签名链接自转存起有效 1 小时。下载失败可重试同一链接，过期后提示结果已过期，勿自动重新生成。

```http
POST /v1/videos
Authorization: Bearer <平台 API Key>
Idempotency-Key: <本次逻辑调用唯一编号>
Content-Type: application/json

{"model":"<公开模型 ID>","prompt":"镜头缓慢推进","seconds":5}
```

示意成功响应中的关键字段如下。

```json
{"id":"<任务 ID>","task_id":"<任务 ID>","status":"succeeded","result_url":"https://..."}
```

状态查询读取平台保存的状态，平台后台负责上游刷新和下载。任务交付与账单结算独立，结果可用后无需等待结算。链接下载不携带平台 Key，尤其不能向其他域名转发凭证。长视频建议支持 Range 续传并核对完整性。

## 3. 图片建单、查询和保存

- 文生图使用 `POST /v1/images/generations`，图生图使用 `POST /v1/images/edits` 并上传图片。按模型公布的协议选择接口。
- 同步返回 `data[].url` 时逐张下载保存；若返回 `data[].b64_json`，立即解码校验并保存。显式请求 Base64 或 Gemini 内联图片时，按对应协议读取。同步内联结果不保证能通过任务再次获取。
- 返回任务 ID 且仍在处理时，轮询 `GET /v1/images/generations/{id}`。成功且有结果时读取 `data[].url`，也可调用 `GET /v1/media/{id}/url` 获取 `{"url":"..."}`。
- URL 图片可能由上游直出，实际有效期由上游决定。平台转存的 Base64 图片链接有效 1 小时。优先及时下载保存，验证图片格式和完整性。

## 4. 任务恢复与异常

登录态任务中心使用 `GET /api/v1/generations?type=media&limit=20`，翻页传 `next_cursor`。用 `GET /api/v1/generations/{id}` 查询详情，`download_available: true` 时调用 `GET /api/v1/generations/{id}/url` 获取 `url`。仅能读取当前账号有权限的结果。

持久化平台任务 ID、幂等键、项目目标路径和保存状态。进程重启后继续查原任务或重试下载。提交超时、响应不明时先核对原单，禁止换幂等键自动重提。下载失败与生成失败分别处理。URL 请求需检查 HTTP 状态和内容类型，避免将错误 JSON 保存为媒体文件。

## 5. 远程 Skill 与文字调用

1. 使用登录 Token 调用 `GET /api/v1/skills` 获取阶段与场景。按需附 `stage`、`phase`、`source_mode`、`asset_kind` 获取选项，使用返回的 `preview_url` 获取样图。样图请求仅向平台同源发送登录凭证。
2. 使用平台 Key 调用 `POST /v1/chat/completions`，顶层传 `skill`，保留 Wails 原任务契约和项目材料，移除由服务端替换的本地手册块。流式读取 `choices[].delta.content`，以 `[DONE]` 结束。
3. 大纲、编剧使用 `outline`、`script`，按需传 `source_mode` 和实际 `episode`。实体使用 `entities`，衍生资产使用 `derivatives`。分镜使用 `storyboard`，明确区分 `draft`、`photography`、`direct_photography`。资产提示词使用 `asset_prompt` 和 `asset_kind`。定稿视频提示词使用 `video_prompt`、`phase=locked_refinement`，按实际协议传选项 ID。
4. 从目录使用真实 `option_ids`。核对响应头 `X-Skill-Manifest` 和 `X-Skill-Manifest-Sha256`，校验回执后执行原业务结构校验与回填。
5. 最终出图、出视频只传已编排的提示词，不附 `skill`。审核、翻译、修复等调用逐点判断，避免自动附加生产场景手册。

编剧请求示例，其他场景按上面的映射替换。

```json
{
  "model": "<公开文字模型 ID>",
  "stream": true,
  "messages": [
    {"role": "system", "content": "<原任务契约，移除本次由服务端装配的手册>"},
    {"role": "user", "content": "<本集材料>"}
  ],
  "skill": {"stage": "script", "source_mode": "novel", "episode": 1, "option_ids": ["story.drama"]}
}
```

`option_ids` 以实时目录为准，每类最多一个，总数最多四个。回执头 `X-Skill-Manifest` 使用无填充 Base64URL 编码，解码后对 UTF-8 JSON 字节计算 SHA-256，与 `X-Skill-Manifest-Sha256` 的十六进制值比较。不要下载或记录私有手册正文。

### 场景参数

| 调用点 | `skill` 参数 |
| --- | --- |
| 大纲 | `stage=outline`，按需传 `source_mode` 和目录选项 |
| 编剧 | `stage=script`，传实际 `episode`，按需传来源和选项 |
| 成品剧本整理 | `stage=outline` 或 `script`，`source_mode=script`，不传风格选项 |
| 基础实体 | `stage=entities`，按需传题材、画风、时代选项 |
| 衍生资产 | `stage=derivatives`，传已确认的基础实体作为材料 |
| 分镜初稿 | `stage=storyboard, phase=draft` |
| 定稿摄影 | `stage=storyboard, phase=photography`，最多一个摄影选项 |
| 组内摄影切镜 | `stage=storyboard, phase=direct_photography` |
| 资产图提示词 | `stage=asset_prompt, asset_kind=character/scene/prop`，场景可传摄影选项 |
| 定稿视频提示词 | `stage=video_prompt, phase=locked_refinement`，传目录中对应的视频协议选项 ID |

`source_mode` 仅用于大纲和编剧，取 `novel`、`idea`、`poem`、`news`、`sequel`、`script`，省略默认小说。视频协议选自动时先解析实际协议 ID，无法确定则不猜测。省略 `option_ids` 或传空数组均可，不传 `null`。省略 `profile` 即可，显式传入时使用 `wails-v1`。目录缓存按账号、阶段、子阶段、来源和资产类型区分。审核、翻译、修复等保留原任务契约，未核对场景前使用普通 Chat。

## 6. 验收

- 模拟视频从排队到成功，验证轮询、链接下载、MP4 落盘和项目回填。
- 覆盖图片 URL、Base64、多图及任务恢复，验证下载中断、链接过期、鉴权失败和重复回调。
- 覆盖 Skill 目录、样图、场景参数、Chat 流和回执校验，确认本地模式不受影响。
- 使用本地模拟服务完成自动化测试。真实付费生成需单独授权。
