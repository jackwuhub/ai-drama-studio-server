# Wails 远程 Skill 接入说明

核对日期：2026-12-23。桌面基线：Wails `main@e832857`。本文区分**当前线上链路**和**待发布的统一契约**；不要混接。

## 1. 当前状态与切换要求

| 项目 | 当前 Wails／线上 | 统一契约（服务端工作区） |
| --- | --- | --- |
| 阶段、选项、样图 | Wails 请求 `GET /api/v1/skills/stages`、`/api/v1/skills/options?stage=…`、`/api/v1/skills/previews/:id`；线上前两条匿名探测为 401 | 统一 `GET /api/v1/skills`；核对时线上匿名探测为 404，尚不能按此上线接入 |
| 带 Skill 的文字请求 | Wails 用 `POST /v1/generations`，外层 `model_id`、`capability:"text"`、`body` 和 `skill` | 统一 `POST /v1/chat/completions`；请求改用顶层 `model`、`messages`、`stream` 和 `skill` |
| 生产手册 | 已同步 `e832857` 的 304 份内置手册；资产通用适配器正文 1.4.0、内置修订 3 | 正文已同步不代表新装配规则已上线；资产通用适配器只投影「基础资产图通用保真」，新版规则已本地测试 |

线上两个文字 POST 的匿名探测均为 401，只证明入口存在并要求鉴权，未验证带认证的出站装配，也未调用模型。切换前应先用同一对客户端和服务器候选版本联调，再统一迁移；不要只改请求地址而保留旧 JSON 包装，不要把线上已有 Chat 入口误认为已经支持这里的统一 Skill 契约。

## 2. 职责与鉴权

- **Wails**保留项目配置、调用点选择、用户材料、任务输出契约、格式和业务校验、断点与结果回填。只移除经核对由远程替换的本地手册块。
- **服务器**根据 `skill` 选择并裁切私有正文，装配后请求文字模型。选择器只拿选项 ID、标签、分类、样图，不下载私有手册正文。
- **登录 Token**用于目录与样图；**平台 API Key**用于文字生成，两者不可互换。统一接口基地址：`https://api.yuchuangworks.com`。

## 3. 统一目录（目标契约）

| 请求（同一路径，以参数区分） | 返回 |
| --- | --- |
| `GET /api/v1/skills` | `items` 为阶段元数据，`scenes` 为场景元数据 |
| `GET /api/v1/skills?stage=storyboard&phase=photography` | `items` 为适用选项，元素含 `id`、`kind`、`label`、可选 `preview_url` |
| `GET /api/v1/skills?preview=cinema.ozu-low-angle` | 样图字节。优先使用目录原样返回的 `preview_url`；不要与阶段参数混用 |

编剧、大纲查询附适用的 `source_mode`，资产查询附 `asset_kind`。客户端以目录实际返回的选项为准，不把 `_` 共享手册、可查阅文件或显示名称当成选项 ID；目录缓存须至少区分阶段、子阶段、来源和资产类型。

## 4. 统一模型请求（目标契约）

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

### 场景与参数

| 调用点 | `skill` 示例 | 装配或接入注意 |
| --- | --- | --- |
| 创作大纲 | `{"stage":"outline","source_mode":"idea","option_ids":["story.drama"]}` | 来源决定手册与段落；灵感不等同普通小说改编 |
| 创作剧本 | `{"stage":"script","source_mode":"novel","episode":1,"option_ids":["story.drama"]}` | 可选题材、画风、时代、摄影；仅 `episode:1` 有首集规则。集号 1–10000 |
| 成品拆分／整理 | `{"stage":"outline","source_mode":"script"}`／`{"stage":"script","source_mode":"script","episode":1}` | 分别用拆分、整理手册，不传风格选项；桌面单集确定性拆分不必发模型请求 |
| 基础实体／衍生 | `{"stage":"entities"}`／`{"stage":"derivatives"}` | 基础实体建议只委托设计手册。题材、媒介、时代若已在原用户消息，不再以选项重复提交；衍生无选项 |
| 直接分镜初稿 | `{"stage":"storyboard","phase":"draft"}` | 不默认注入额外手册；不把它换成摄影 |
| 定切点摄影／组内摄影 | `{"stage":"storyboard","phase":"photography","option_ids":["cinema.ozu-low-angle"]}` | 定切点用 `photography`，组内允许决定切点用 `direct_photography`；跨请求没有手册修订锁定，不把活跃断点或多组处理中途切到另一来源 |
| 场景设定图提示词 | `{"stage":"asset_prompt","asset_kind":"scene","option_ids":["art.ghibli","cinema.ozu-low-angle"]}` | 先在文字环节编排；目标规则加通用保真段、画风与场景手册（缺失时同类共享回退）、摄影包与附录 C |
| 角色／道具设定图提示词 | `{"stage":"asset_prompt","asset_kind":"character","option_ids":["art.ghibli"]}` | 道具用 `prop`；不传摄影选项。不把基础资产与锁定父图的变体混用 |
| 定稿视频提示词精修 | `{"stage":"video_prompt","phase":"locked_refinement","option_ids":["video_profile.seedance"]}` | 若桌面选择「自动」，按当前媒体供应商与型号解析为有效 ID 再传；不传选项时服务器走通用协议，不等于自动识别 |

`source_mode` 支持 `novel`（默认）、`idea`、`poem`、`news`、`sequel`、`script`，只用于大纲／编剧。最终出图或出视频请求只传编排结果，**不再附 `skill`**。

## 5. 切换与验收

1. **验证目录**：有认证访问新路径，按场景测试选项、样图与空集，确认不返回私有手册正文；确认客户端不再请求旧目录子路径。
2. **验证装配**：运营用 `POST /api/v1/admin/skill-rehearsal`，把示例的 `skill` 各字段直接放在 JSON 根对象；核对 `manuals` 中的路径、顺序、修订和 `part`。复测不调用模型、不扣费、不写正式调用历史。
3. **验证真实路径（隔离环境）**：同一 Wails 配置分别观察定稿摄影、场景图、首集编剧的模型出站请求；确认客户端契约和用户消息保留、手册不重复，且客户端仍执行原字段与回填校验。核对真实调用记录（运营 `GET /api/v1/admin/skill-runs`）。
4. **验证错误与恢复**：缺选项、鉴权失败或手册缺失时给出明确错误；超时或受理结果不明保留同一逻辑调用的 `Idempotency-Key`，先查任务，不换新 Key 或改走旧入口重发。Chat 不保证重放历史文本。

参考：[平台通用接入指南](API接入指南.md) · [手册更新与回滚](发布版本与运维手册.md#更新-wails-内置-skill-库)
