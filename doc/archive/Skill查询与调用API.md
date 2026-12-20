# Skill 查询与调用 API

本服务按阶段提供 Skill 选择，并在文字、图片、视频请求中应用私有手册。Wails 和第三方客户端使用同一套契约，不提供手册正文或整包下载。运营工作台可浏览分类、预览关联手册及样图、新上传一个 Skill 或删除上传项，并查看调用记录。源库分类、用途与图片性质见 [Wails Skill 源库盘点](Wails%20Skill源库盘点.md)。

## 1. 查阶段、选项与样图

客户端用登录得到的用户 access token 查询 `/api/v1/skills/*`，发送 `Authorization: Bearer <access_token>`，即使没填 Key 也能浏览。选择后提交生成时使用另行配置的平台 API Key，不能用登录 Token 替代。目录不触发模型调用或计费；有目录选项不等于有符合要求的模型、模型权限或会员资格。建议 Wails 由本机 Go 引擎请求，再向 WebView 返回卡片数据和已鉴权取得的图片。

| 用途 | 路径 | 返回 |
|---|---|---|
| 查支持的调用阶段 | `GET /api/v1/skills/stages` | `{items:[{id,label,description,option_kinds,asset_kinds?}]}` |
| 查某阶段可选项 | `GET /api/v1/skills/options?stage=storyboard` | `{items:[{id,kind,label,preview_url?}]}`；缺少对应手册的选项不列出。 |
| 下载展示样图 | `GET /api/v1/skills/previews/{id}` | `image/png` 或 `image/jpeg`；不存在为 `404`。跟随 `preview_url` 请求同一平台源，保留原鉴权。 |

已有 Key 鉴权的 `/v1/skills/*` 目录路径保留兼容。示例目录片段（仅在部署配置相应样图时有 URL）：

```json
{"items":[
  {"id":"story.wuxia","kind":"story","label":"武侠","preview_url":"/api/v1/skills/previews/story.wuxia"},
  {"id":"story.fantasy","kind":"story","label":"玄幻／奇幻"},
  {"id":"cinema.kinghu-wuxia","kind":"cinema","label":"胡金铨武侠"}
]}
```

| Wails 调用位置 | `skill.stage` | 可选类型 |
|---|---|---|
| 故事大纲 | `outline` | `story`：题材，例如 `story.wuxia`、`story.fantasy`、`story.xianxia`。 |
| 实体提取 | `entities` | 无手选项，使用阶段手册。 |
| 写剧本、整理现成剧本 | `script` | `story`（题材）、`era`（时代）、`art`（画风）、`cinema`（摄影），每类可选一项；整理现成剧本另传 `source_mode: "script"`。 |
| 剧本 → 分镜 | `storyboard` | `story` 和 `cinema`；另有既有的影视武戏关键词匹配。 |
| 衍生资产 | `derivatives` | 无手选项，保留原阶段行为与调用方输出约定。 |
| 角色、场景、道具出图前的提示词 | `asset_prompt` | `art` 和 `era`；另必填 `asset_kind`。例如 `art.photoreal-wuxia`、`era.tang`。画风有对应细分手册时额外使用，否则用通用资产手册和画风主手册。 |
| 正式出视频前的提示词精修 | `video_prompt` | `video_profile`、`story`、`cinema`，例如 `video_profile.seedance`。选择协议时附加共用表演手册；不传协议保留旧行为，不猜测目标型号。 |

## 2. 在标准模型请求中应用选项

切换阶段后重新请求 `/api/v1/skills/options?stage=…`，按返回的 `kind` 分组选项，单次生成在一个 `skill.option_ids` 数组中提交所有选中的 ID，每类最多一个。不传文件名、路径、手册正文或展示样图。未选择 Skill 就省略 `skill`，与原标准请求行为相同。

### 请求形态和字段

- JSON：在标准请求根对象传 `"skill":{"stage":"script","option_ids":["story.wuxia"]}`，不嵌入 `messages`、`contents` 或 `body`。
- multipart：OpenAI 图片编辑或普通视频只传一个名为 `skill` 的文本字段，字段值是 JSON 对象文本，不是文件。例如 `--form-string 'skill={"stage":"asset_prompt","asset_kind":"character"}'` 或 `--form-string 'skill={"stage":"video_prompt"}'`。
- `stage` 必填，使用目录阶段 ID。`option_ids`、`asset_kind`、`source_mode` 是按阶段使用的字段，无选项可省略 `option_ids`。`asset_kind` 只用于 `asset_prompt`，该阶段必填；从阶段目录选择，如 `character`、`scene` 或 `prop_derivative`。整理已有剧本可在 `script` 阶段传 `source_mode:"script"`。标准入口不接受 `story_style` 或 `cinema_style`；需要题材或摄影时用目录的 `option_ids`。

### 支持范围

| 标准入口 | 可用 Skill 阶段 |
|---|---|
| OpenAI Chat、Responses、Claude Messages、Gemini 文本（含端点原本支持的流式） | 使用目录中的文本创作阶段；`asset_prompt`、`video_prompt` 在文本入口用于生成提示词，不返回媒体。 |
| Gemini 图片、OpenAI 图片生成／编辑 | 只接受 `asset_prompt`，且必填 `asset_kind`。 |
| 普通视频生成 | 只接受 `video_prompt`。 |
| 纯视频超分 | 拒绝任何 `skill` 字段。 |

Skill 不会开放模型未公布的端点、模态、素材能力或流式选项。收到字段、阶段或选项错误时检查请求和目录；已选手册不可用时刷新目录，请用户确认后再提交。不要静默删除 `skill`、改用其他协议或切换到会话生成。

```http
POST /v1/chat/completions
Authorization: Bearer <平台 API Key>
Content-Type: application/json
Idempotency-Key: <UUID>

{
  "model": "<已上架的 Chat 模型 ID>",
  "stream": false,
  "messages": [{"role":"user","content":"根据这份分镜骨架精修提示词，只输出提示词正文：……"}],
  "skill": {
    "stage": "video_prompt",
    "option_ids": ["video_profile.seedance", "story.fantasy"]
  }
}
```

网关应用阶段和选项，不向上游透传 `skill`，不返回私有手册或装配后的提示词。生成结果、SSE、异步查询及下载仍使用所选协议；标准接口无需先创建公开报价，也不传 `quote_id`，Skill 不单独报价。同一幂等键重放时保持整个请求（包括 Skill 和素材）不变；不依赖重放恢复丢失的文本。标准端点和请求示例见 [客户端 API 接入指南](客户端API接入指南.md#6-标准协议调用可选-skill)。

### 旧平台包装接口

`POST /v1/generations`（平台 Key）及已有的会话包装入口 `POST /api/v1/generations` 保留旧请求结构、兼容字段、媒体报价、回执和任务流程。包装请求仍用 `model_id`、`capability`、顶层 `skill` 和 `body`，媒体还要传 `quote_id`；旧 `story_style` / `cinema_style` 仅在包装接口按原规则兼容，不与同类 `option_ids` 重复传。详见 [客户端 API 接入指南](客户端API接入指南.md#5-平台包装接口兼容旧接入)。

## 3. 运营分类预览与调用记录

`GET /api/v1/admin/skill-catalog` 仅接受运营会话，返回 `{categories:[{id,label,description,items:[{id,label,suggestion,stages:[{id,label,available}],preview_url?,custom?}]}]}`。内置条目即使未导入也可浏览；`available` 表示所需手册齐备，不代表有可用模型或该规则每次调用都命中。流程规则为后台按需使用，不是 Wails 手选项。若存在 `preview_url`，运营会话可读取 `GET /api/v1/admin/skill-catalog/previews/{id}`；无图或加载失败时显示使用建议，不隐藏条目。

| 操作 | 契约 |
|---|---|
| 查看手册 | `GET /api/v1/admin/skill-catalog/{id}` → `{items:[{name,condition,available,markdown?}]}`。按钮打开纯文本预览；只显示该分类选项相关的手册，不显示用户创作材料或用于某笔任务的完整系统提示词。 |
| 上传新选项 | `POST /api/v1/admin/skill-catalog`：JSON `{kind,label,suggestion,markdown,stages?,preview_base64?}` → `201 {id}`。分类为 `art`、`era`、`story`、`cinema`、`video_profile`；名称最多 160 UTF-8 字节，必填建议最多 1024 字节，Markdown 必填最多 256 KiB；样图可省略，支持 PNG/JPEG、最多 8 MiB，传标准 Base64、无 Data URL 前缀。请求最大 13 MiB。 |
| 删除上传选项 | `DELETE /api/v1/admin/skill-catalog/{id}` → `204`；内置项拒绝 `409 BUILTIN_SKILL`，重复删除或不存在为 `404`。软删除保留原资料与历史记录，从新调用目录和样图端点撤下；已提交任务不受影响。 |
| 编辑分类选项 | `PATCH /api/v1/admin/skill-catalog/{id}`：JSON `{label,suggestion,stages}` → `204`。内置和上传项均可编辑标题、描述、适用功能；固定流程规则返回 `409 SKILL_NOT_EDITABLE`。不修改分类、ID、正文或样图；阶段规则同上传，编辑必须明确传非空数组。 |
| 修改 Markdown 正文 | `PUT /api/v1/admin/skill-catalog/{id}/manual`：JSON `{manual_key,version,markdown}` → `204`。键和版本从手册详情响应取；仅已配置且标记 `editable` 的关联手册可保存。遇到 `409 CONFLICT` 时先取最新版本，避免覆盖别人修改。内置内容以覆盖版本保存；若是共用手册，保存影响所有引用它的新调用。 |

每次只上传一个主手册和可选样图，ZIP/多手册包上传已取消。已有条目的元数据、适用阶段及标记可编辑的手册，使用本节 PATCH/PUT 接口维护。上传是发布到对应阶段的操作：Wails 刷新目录后，可在依赖齐备时用返回的 `custom.<UUID>` 作 `skill.option_ids`；不要传手册文件名或正文。同分类重名返回 `409 SKILL_NAME_EXISTS`。删除后新请求使用该 ID 返回 `SKILL_OPTION_UNAVAILABLE`，客户端应刷新选择；已经记录的幂等重放保持原语义。创建和删除均记审计，不记录正文或样图。

`stages` 是所选适用功能 ID，必须是本分类所支持阶段的非空、无重复子集。例如题材仅用于分镜时传 `["storyboard"]`；Wails 只在分镜可查到该选项，其他阶段强行带入会返回 `422 INVALID_INPUT`。省略 `stages` 保持分类默认全部阶段；旧上传项与内置条目同样保持原行为。`suggestion` 是仅展示的推荐使用场景，不参与阶段选择或提示词注入。

运营会话调用 `GET /api/v1/admin/skill-runs?stage=storyboard&limit=20&offset=0`，阶段可省略。返回 `{items,has_more}`。条目包含 `job_id`、`stage`、`option_ids`、可选 `asset_kind`、`created_at`、`recognition:{combat_hint}`，以及实际注入的 `manuals:[{path,source,revision}]`（按注入顺序，运营专用）。`combat_hint` 只在分镜阶段有含义，表示现有关键词规则是否命中，不能当成理解正文或碰到的所有手册都入库。记录不存用户创作原文或手册正文，不回填旧任务，不包含被拒的调用；表示已通过校验并随任务提交，不表示上游成功或已结算。此前的 `/api/v1/admin/manuals` 与 `/api/v1/admin/skills` 不再提供，原数据库内容不删除。

## 4. 导入与预览部署

先在目标环境应用迁移 20–25，尚未更新的环境不要部署新版 API 二进制。反向代理须允许运营上传路径的请求体达到 13 MiB，但不必放宽其他路径。把经过来源与许可证审核的内置手册置入受控解压目录，先做 `--dry-run`，再从部署环境通过已有 `DATABASE_URL` 导入。只想迁移主创作库时使用 `--core-library-only` 跳过 `h3/`、`modelscope/` 镜像；该开关不代替对 `library/` 的二次审核。`--dry-run` 只校验文本，不写库；正式导入为逐份更新，不是整批事务。不接 ZIP 上传 HTTP 接口，也不执行包内程序。

```bash
go run ./cmd/import-skills --root /srv/reviewed-wails-skills --core-library-only --dry-run
go run ./cmd/import-skills --root /srv/reviewed-wails-skills --core-library-only
```

图片由部署方单独审核后放入只读预览目录（不是手册根），按选项 ID 保存为 `story.wuxia.png`、`art.photoreal-wuxia.jpg`、`cinema.kinghu-wuxia.jpg` 或 `era.tang.png`。设置绝对路径 `APP_SKILL_PREVIEW_DIR` 并重启。仅识别固定目录 ID 对应的 PNG/JPEG，单张上限 8 MiB，加载总量上限 80 MiB；未配置或缺图时省略 `preview_url`。不提供摄影 MP4、SVG、第三方包内图片或整根目录的路由。源库的 64 张候选封面不随服务端代码打包；样图审核和实际放置属于部署步骤。

从已审核的 Wails 根目录准备既有封面时，可运行 `go run ./cmd/stage-skill-previews --reviewed-root /srv/reviewed-wails-skills --output /srv/skill-previews-new`。输出目录须是新目录；命令仅复制约定路径中的合规 PNG/JPEG，不更改已部署目录或数据库。确认可发布后再将 `APP_SKILL_PREVIEW_DIR` 指向该目录。此命令不是运营上传接口。
