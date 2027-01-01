# API 接入指南

## 平台 Key 模型价格

`GET /v1/models` 和 `GET /v1/models/{id}` 返回模型的公开 `price` 对象，复用已生效的公开价格信息。`unit` 为计费单位，`rule` 为价格规则说明。`max_points`、`starting_points`、`tiered_estimate` 和 `provisional` 仅在适用时返回。积分数值以字符串表示，最终扣费以结算为准。价格字段不包含渠道成本。生成请求无需新增参数。

## 图片生成与编辑

使用 OpenAI Images 兼容协议时，无参考图请求使用 `POST /v1/images/generations`，请求体为 JSON。有参考图的编辑请求使用 `POST /v1/images/edits`，本地文件使用 multipart/form-data 上传。具体可用参数和图片输入以模型目录公开的能力为准。

平台到渠道的路由由所选适配器决定。Gemini 原生协议使用 `/v1beta/models/{model}:generateContent`，参考图作为原生内容的一部分传入。

渠道文档见 [笑笑](https://xiaoxiao.lat/docs) 和 [AICost](https://www.aicost.me/api-docs)。

笑笑图片同时返回 Base64 和 URL 时，平台优先校验并保存 Base64。Base64 无效且 URL 有效时直接返回 URL；两者均无效时请求失败。

## 运营图片测试参数

测试表单按所选模板校验参数。OpenAI Images 兼容测试会传递已填写的 `resolution`、`aspect_ratio` 等配置字段，数量字段 `count` 映射为 `n`。各渠道支持的字段由上游协议决定。图片文件校验、大小限制和鉴权继续生效。

## 图片参数处理边界

图片选项以保存的配置为准。运营测试和生成请求不再额外使用笑笑目录的质量与尺寸选项限制；未配置的质量选项不主动补入。计费绑定、数量规则、协议映射和素材安全检查保持现状。

笑笑图片请求中的 `size` 按输入传递。未提供时不补默认尺寸，也不检查固定像素范围。数量、响应格式和素材安全规则维持现状。

## 任务账务状态

提交超时且本地已关闭、预占已释放并无上游标识或计费证据的任务，所有渠道统一返回 `not_applicable`。有可核查证据的任务继续按账务状态处理，交付状态独立返回。
