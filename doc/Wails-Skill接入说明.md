# Wails 远程 Skill 接入说明

本次媒体任务、结果链接与 Skill 的增量改动请交给客户端开发人员阅读 [Wails 本次增量对接清单](Wails本次增量对接清单.md)。

本文面向 Wails 开发人员。以平台当前公开 Chat 协议为基准。服务端兼容层如有调整，须以对应版本的验收结果为准。

## 1. 接入边界

- Wails 保留任务契约、项目材料、结构校验、断点、回填及用户选择。
- 服务端按场景和选项装配私有手册。客户端不获取手册正文。
- 登录 Token 用于目录和样图。平台 API Key 用于模型目录和 Chat。
- 文字编排使用 `POST /v1/chat/completions`。出图和出视频只发送编排后的提示词。
- 不要把同一份手册同时放进本地提示词和远程选项。
- 不要把所有同名阶段的复核、翻译、修复调用都自动加上 Skill。

## 2. 目录与样图

| 用途 | 请求 |
| --- | --- |
| 阶段与场景 | `GET /api/v1/skills` |
| 编剧选项 | `GET /api/v1/skills?stage=script&source_mode=novel` |
| 定稿摄影 | `GET /api/v1/skills?stage=storyboard&phase=photography` |
| 场景图 | `GET /api/v1/skills?stage=asset_prompt&asset_kind=scene` |
| 视频协议 | `GET /api/v1/skills?stage=video_prompt&phase=locked_refinement` |
| 样图 | 使用选项的 `preview_url`，携带登录 Token |

目录返回 `items`。阶段目录还返回 `scenes`。选项包含 `id`、`kind`、`label`，可能含 `preview_url`。样图地址只接受平台同源地址，保留其查询参数。目录缓存按阶段、子阶段、来源和资产类型区分，账号切换后清除。

服务端源码提供旧版目录适配 `GET /api/v1/skills/stages`、`GET /api/v1/skills/options?stage=...` 和 `GET /api/v1/skills/previews/:id`。返回仍为 `items`，样图地址仍用旧前缀。旧接口无法表达来源、子阶段和资产类型，摄影目录按定稿摄影返回，资产目录按场景返回。新客户端请使用上表的完整场景参数。部署前线上版本可能仍返回 404。不要根据显示名拼接 ID，优先保存目录返回的 ID。

旧版 `POST /v1/generations` 的平台 Key 文字流也有过渡适配。保留原来的 `event: result` 结束事件和 `event: error`。旧请求没有 phase 时，分镜带摄影 ID 按 photography 处理，不带选项按 draft 处理，视频按 locked_refinement 处理。分镜包含题材 ID 时会拒绝，避免误装配。旧协议无法区分组内摄影、初稿和其他同名复核，也无法传集号。需要精确匹配的调用必须迁至 Chat 并明确场景。不要在受理结果不明时换接口重发。

## 3. 文字调用

使用平台公开模型 ID 和平台 API Key。以下示例省略业务材料细节。

```http
POST /v1/chat/completions
Authorization: Bearer <平台 API Key>
Content-Type: application/json
Idempotency-Key: <本次逻辑调用的稳定唯一编号>
```

```json
{
  "model": "<公开文字模型 ID>",
  "stream": false,
  "messages": [
    {"role": "system", "content": "<Wails 原任务契约，移除已由服务端替换的手册块>"},
    {"role": "user", "content": "<本集材料与已确认的项目事实>"}
  ],
  "skill": {
    "stage": "script",
    "source_mode": "novel",
    "episode": 1,
    "option_ids": ["story.drama"]
  }
}
```

普通响应读取 `choices[0].message.content`。流式请求设置 `stream: true`，解析 Chat SSE 的 `choices[0].delta.content` 和 `[DONE]`。保留原始业务校验，完整接收后再回填。不要依赖旧的自定义 `result` 事件作为 Chat 结束条件。

## 4. 场景映射

| 生产调用 | Skill 参数 | 注意 |
| --- | --- | --- |
| 大纲 | `stage=outline`，按需传 `source_mode` | 题材选项来自该场景目录 |
| 编剧 | `stage=script`，按需传来源、集号 | 首集传 `episode: 1`；其他集传实际集号 |
| 成品剧本拆分与整理 | `outline` 或 `script`，`source_mode=script` | 不传风格选项，确定性本地拆分无需模型 |
| 基础实体 | `stage=entities` | 选项只传需要替换的题材、画风、时代 |
| 衍生资产 | `stage=derivatives` | 依赖已确认的基础实体 |
| 直接分镜初稿 | `stage=storyboard, phase=draft` | 不追加摄影手册 |
| 定稿摄影 | `stage=storyboard, phase=photography` | 最多一个摄影选项，保留切点与时长 |
| 组内摄影切镜 | `stage=storyboard, phase=direct_photography` | 允许组内确定切点 |
| 资产图提示词 | `stage=asset_prompt, asset_kind=character/scene/prop` | 摄影选项仅场景可用 |
| 定稿视频提示词精修 | `stage=video_prompt, phase=locked_refinement` | 传目标视频协议 ID，省略时使用通用协议 |

来源可用 `novel`、`idea`、`poem`、`news`、`sequel`、`script`。仅大纲和编剧使用，省略默认为小说来源。每类最多一个 `option_ids`，总数最多四个。不传无关字段或空字符串。视频模型选择“自动”时，先解析出明确的协议 ID。无法确定时不要猜测。

## 5. 回执和失败处理

使用 Skill 的 Chat 通过 `X-Skill-Manifest` 与 `X-Skill-Manifest-Sha256` 返回回执。前者为无填充 Base64URL 的 UTF-8 JSON，后者为解码后字节的 SHA-256 十六进制。按选中画风 ID 查找 `image_style`，核对 `style_tags_en` 和 `asset_surface`。没有有效媒介身份时画风映射为空，仍可通过 `manuals` 核对实际装入内容。客户端按原输出契约核对 `media_render`。

如需显式选择服务端手册，可在 Chat 顶层传 `context_attributes`，其中 `version: 1`，`skill_paths` 按顺序选择。未提供该字段时保留旧 `skill` 装配，空数组表示不装配旧选项。显式路径必须是平台允许的目录路径且适用当前场景。回执中的 `manuals` 是实际装入路径到场景裁剪后正文 SHA-256 的映射。不要用 HTTP 200 代替回执核对。

- 401/403 检查登录 Token 或平台 Key 的用途与有效性。
- 400/422 检查阶段、子阶段、来源、资产类型和选项组合，刷新目录后人工确认。
- 超时或受理结果不明时保留原幂等键和任务编号，先核对原任务。不要换键重发。
- 不静默降级为无 Skill 请求，不记录凭据或私有正文。

## 6. 交付验收

1. 模拟目录、空选项、样图、账号切换和鉴权失效。
2. 覆盖首集编剧、成品剧本整理、定稿摄影、场景图和视频精修。
3. 验证 Chat JSON、SSE、回执校验、原任务结构校验和回填。
4. 验证缺失选项、超时和重复提交处理。
5. 运营可用 `POST /api/v1/admin/skill-rehearsal` 无费用检查手册装配。请求体直接使用 `skill` 对象的字段，需运营会话。正式模型调用需另行授权。

服务端隔离测试结果见 [Wails Skill 验收记录](Wails-Skill验收记录.md)。

### Wails 开发人员需要修改的调用点

- 将 `ycSkillStages`、`ycSkillOptions` 和样图读取改用统一目录。缓存键包含 stage、phase、source_mode、asset_kind。
- 在文字调用处建立明确的场景参数。分镜初稿、摄影、组内摄影分别使用表中的三个 phase。编剧传入真实来源和集号。
- 将 `/v1/generations` 的文字封装改为 Chat 请求。原来的平台模型 ID、Key、任务契约与结果校验继续使用。SSE 完成标记改为 `[DONE]`。
- 检查 `storyboard_review`、`video_prompt_review`、`review` 和配置顾问等调用。当前 wails-v1 没有独立的审核或顾问场景。保留这些调用原有的系统指令，使用普通 Chat，不自动附加生产场景 Skill。翻译和结构修复也需逐调用点确认。
- 区分本地模式与远程模式。远程装配失败时展示具体错误，不自动发起第二次付费请求。
