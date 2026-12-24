# AICost 图片与视频字段对照

核对来源：[AICost 文档页](https://www.aicost.me/api-docs) · [现行文档原文](https://www.aicost.me/api/api-docs)。字段并集是运营可选项，不是每个模型的默认能力，也不等于已发起真实生成验证。模型范围、值与组合以确切型号和上游测试为准。

| 字段 | 分开处理的原因 |
| --- | --- |
| `size` | OpenAI GPT 图片是像素尺寸；Gemini 原生图片的档位是 `generationConfig.imageConfig.imageSize`，比例是同级 `aspectRatio`；视频 `size` 是视频像素尺寸，Grok 用它推导比例；MJ 的 `size` 可只作比例提示，不能承诺精确像素。 |
| `quality` | GPT 图片、Grok 视频、MJ 都有此名，但取值不通用。运营维护值，不跨接口复制默认值。 |
| `audio` | MiniMax H3／Kling 表示结果音轨布尔值；统一视频文档也用该名表示单个参考音频字符串。选项分为「生成音轨」和参考素材（例如 `audio_url`／`audios`），不把布尔值转成素材。 |
| `images` / `reference_images` | 普通参考和首帧／元素参考可能不同；Omni 把 `images` 用作首帧，`reference_images` 默认元素。OpenAI 图片编辑文档的 `image[]` 是 multipart 文件，MJ JSON 的 `images` 可是对象数组，不能沿用视频字符串数组。 |
| `output_format` / `response_format` | 前者是输出编码；后者是响应包装（例如 URL 或 Base64）。本地保存格式及 `request_timeout` 是客户端设置，不作为生成字段。 |
| `seconds` / `duration` | 普通视频是生成时长，同义参数只发一个；视频超分从源视频确定计费时长，不转发用户填写的生成秒数。 |
| `n` / 参考素材张数 | `n` 是请求中的生成数量；参考图张数是独立设置。GPT 图片 AICost 样例为一次一张，MJ 一次操作可返回多张，不按返回张数推导操作次数。 |

## 按接口配置

- **GPT 图片**：提示词、像素尺寸、数量、质量、输出格式、审核、参考图片。插件比例／1K–4K 可以根据文档像素表换算，不要把插件字段原样发到 OpenAI Images。多参考图使用文档约定的文件数组；保持单图旧请求形状，不因结果不明改用另一个字段重发。
- **Gemini 原生图片**：以内嵌图片提供参考图，明确区分图片档位和比例。`contents` 和响应模态由适配器组装。
- **普通视频**：Seedance／Wan／H3、Grok、Sora、Omni、Kling 复用常用标量。Grok `quality`、Omni 顶层 `reference_mode`、H3／Kling 布尔 `audio` 独立配置。Sora 当前正文的单数／复数素材 URL 字段与早期页面内置示例不同，不据旧示例添加 `video_config`。素材别名保持原字段名和单值／数组形状。
- **视频超分**：保留单个源视频、分辨率和帧率，不并入普通视频生成的提示词或时长。
- **尚未转发的兼容素材写法**：`images_base64`、`audios_base64` 是上游的编码专用字段，不等同于可上传文件并换成临时 HTTPS 链接的素材槽。本平台普通配置保留已接入的明确素材字段；不会把临时 URL 塞进 Base64 字段。通用 `audio` 素材输入请使用 `audio_url` 或 `audios`，避免和音轨布尔开关冲突。
- **MJ 特有操作**：公开文档另外定义了嵌套 `mj`、`mj_operation` 和 `Midjourney-全系列` 顶层 `operation`；涉及任务归属、按钮元数据、混图和文字反推，不能作为普通参数盲传。尚未纳入此次通用转发，需独立适配及离线验证。

保存不跑付费测试、不用目录建议拦住未验证型号取值。平台仍检查自己能否正确组装字段、安全地处理文件，以及能否按现有规则记账；上游是否接受参数组合由连通性测试判断。
