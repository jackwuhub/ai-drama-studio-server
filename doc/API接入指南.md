# API 接入指南

## 图片生成与编辑

使用 OpenAI Images 兼容协议时，无参考图请求使用 `POST /v1/images/generations`，请求体为 JSON。有参考图的编辑请求使用 `POST /v1/images/edits`，本地文件使用 multipart/form-data 上传。具体可用参数和图片输入以模型目录公开的能力为准。

平台到渠道的路由由所选适配器决定。Gemini 原生协议使用 `/v1beta/models/{model}:generateContent`，参考图作为原生内容的一部分传入。

渠道文档见 [笑笑](https://xiaoxiao.lat/docs) 和 [AICost](https://www.aicost.me/api-docs)。

笑笑图片同时返回 Base64 和 URL 时，平台优先校验并保存 Base64。Base64 无效且 URL 有效时直接返回 URL；两者均无效时请求失败。
