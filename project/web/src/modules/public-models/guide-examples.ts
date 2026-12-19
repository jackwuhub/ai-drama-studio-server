import type { PublicModel } from '../../api/types.ts'
import { protocolLabels, publicModelParameters } from '../../shared/model-catalog.ts'

export const PLACEHOLDER_GATEWAY = 'https://www.baidu.com'

export function guideGateway(configured: string | undefined, origin: string | undefined) {
  try {
    const url = new URL(configured?.trim() || origin || '')
    const host = url.hostname.replace(/\.$/, '')
    if (['http:', 'https:'].includes(url.protocol) && !url.username && !url.password && !url.search && !url.hash && url.pathname === '/' && host !== 'baidu.com' && !host.endsWith('.baidu.com')) {
      return { root: url.origin, placeholder: false }
    }
  } catch { /* No usable deployment address. */ }
  return { root: PLACEHOLDER_GATEWAY, placeholder: true }
}

const text = {
  label: '文字', request: '默认使用 OpenAI Chat：POST /v1/chat/completions。换模型只改 model，网关负责协议转换。',
  options: '文字对话和公开标注的流式输出可统一接入；工具、多模态和结构化输出不属于跨协议文本适配范围。',
}
const image = {
  label: '图片', request: '文生图传提示词；图生图用对应接口并附原图。',
  options: '尺寸、张数、格式等选项，仅在模型公布了相应规格时填写。',
}
const video = {
  label: '视频', request: '提交视频提示词；收到任务 ID 后，先查状态，再取结果。',
  options: '时长、画幅等按公开规格填写；仅在接口公布素材字段时传参考素材。',
}

export const guideCategories = [text, image, video]

type GuideField = { key: string; example: string; purpose: string; condition?: string }

const videoFields: Record<string, GuideField> = {
  model: { key: 'model', example: '"模型公开 ID"', purpose: '选择执行任务的视频模型。' },
  prompt: { key: 'prompt', example: '"镜头缓慢推进，人物转身看向街道"', purpose: '描述主体、动作、场景和镜头；做参考图转视频时可用来指定静态画面如何动。' },
  seconds: { key: 'seconds', example: '5', purpose: '设置目标视频时长，单位为秒；当前平台规则为 5–15 秒。', condition: '5–15 的整数；seconds 与 duration 二选一。仅对上架后的新视频配置生效，固定参数模型可能另有规格限制。' },
  aspect_ratio: { key: 'aspect_ratio', example: '"9:16"', purpose: '设置画幅；例如 9:16 是竖屏，16:9 是横屏。', condition: '以该模型支持的画幅为准。' },
  resolution: { key: 'resolution', example: '"720p"', purpose: '设置输出分辨率，不会改变画幅。', condition: '以该模型支持的分辨率为准，有些型号固定分辨率。' },
  size: { key: 'size', example: '"2560x1440"', purpose: '直接指定宽×高像素尺寸。', condition: '只有该模型明确公布 size 才传。' },
  image: { key: 'image', example: '"https://example.com/input.png"', purpose: '传一张参考图，配合 prompt 做图生视频。' },
  images: { key: 'images', example: '["https://example.com/input.png"]', purpose: '以数组传入参考图片；即使只有一张也使用数组。' },
  reference_images: { key: 'reference_images', example: '["https://example.com/character.png"]', purpose: '提供人物、物件或风格参考，不等同于锁定首帧。' },
  start_frame: { key: 'start_frame', example: '"https://example.com/start.png"', purpose: '指定视频开头画面。' },
  end_frame: { key: 'end_frame', example: '"https://example.com/end.png"', purpose: '指定视频结尾画面。' },
  videos: { key: 'videos', example: '["https://example.com/clip.mp4"]', purpose: '提供视频素材；具体是参考还是编辑，以该模型说明为准。' },
  audios: { key: 'audios', example: '["https://example.com/track.mp3"]', purpose: '提供音频素材；并不代表模型默认会生成音轨。' },
  audio_reference: { key: 'audio_reference', example: '["https://example.com/voice.mp3"]', purpose: '提供参考音频。', condition: '须同时传 reference_images。' },
}

export const guideVideoParams = [videoFields.model, videoFields.prompt, videoFields.seconds, videoFields.aspect_ratio, videoFields.resolution,
  { ...videoFields.image, condition: '只有接口公布该字段才可传；其他素材字段见具体模型。' }]

export const guideRequestParams: Record<string, GuideField[]> = {
  视频: guideVideoParams,
  图片: [
    { key: 'prompt', example: '"改成水彩画风"', purpose: '描述要生成的画面，或对原图做哪些修改。' },
    { key: 'image', example: 'input.png', purpose: '提供原图；OpenAI 兼容编辑接口上传文件，Gemini 按协议传 inlineData。', condition: '仅图生图或编辑接口。' },
    { key: 'size', example: '"1024x1024"', purpose: '控制输出尺寸。', condition: '只按该模型及接口公布的规格填写。' },
  ],
  文字: [
    { key: 'messages', example: '[{"role":"user","content":"介绍故事背景"}]', purpose: '使用 OpenAI Chat 消息格式，不必按模型改用 input 或 contents。' },
    { key: 'stream', example: 'true', purpose: '用 OpenAI Chat SSE 接收逐段输出。', condition: '只在该模型公布支持流式时使用。' },
    { key: 'max_tokens', example: '128', purpose: '限制最多生成多少 Token。', condition: '请勿同时填写 max_completion_tokens。' },
  ],
}

type GuideModel = Pick<PublicModel, 'api' | 'parameters' | 'capability'>

const bearer = 'Authorization: Bearer（加平台 Key）'
const geminiEndpoint = /^\/v1beta\/models\/\{(?:id|model)\}:(?:generateContent|streamGenerateContent\?alt=sse)$/
const mediaFields = new Set(['image', 'images', 'videos', 'audios', 'reference_images', 'start_frame', 'end_frame', 'audio_reference'])

function requestFormat(protocol: string, endpoint: string, capability: string, hasDuration: boolean) {
  if (protocol === 'openai_chat' && endpoint === '/v1/chat/completions') {
    return { auth: bearer, body: '用 JSON 提交 model 和 messages。' }
  }
  if (protocol === 'openai_responses' && endpoint === '/v1/responses') {
    return { auth: bearer, body: '用 JSON 提交 model 和 input。' }
  }
  if (protocol === 'anthropic_messages' && endpoint === '/v1/messages') {
    return { auth: 'x-api-key；anthropic-version: 2023-06-01', body: '用 JSON 提交 model、messages 和 max_tokens。' }
  }
  if (protocol === 'gemini_generate_content' && geminiEndpoint.test(endpoint)) {
    const input = '用公开模型 ID 替换路径中的占位符；用 JSON 在 contents[].parts[].text 传输入。'
    const imageConfig = '按图片接口要求填写 generationConfig 中的输出模态及图片规格。'
    const body = capability === 'image_edit' ? `${input}原图放在同一条消息的 inlineData part。${imageConfig}`
      : capability === 'image_generation' ? `${input}${imageConfig}` : input
    return { auth: 'x-goog-api-key', body }
  }
  if (protocol === 'openai_images' && endpoint === '/v1/images/generations') {
    return { auth: bearer, body: '用 JSON 提交 model 和 prompt。' }
  }
  if (protocol === 'openai_images' && endpoint === '/v1/images/edits') {
    return { auth: bearer, body: '用 multipart/form-data 提交 model、prompt 和 image 原图文件。' }
  }
  if (protocol === 'openai_videos' && endpoint === '/v1/videos') {
    return { auth: bearer, body: `用 JSON 提交 model 和 prompt。${hasDuration ? '按公开时长规格填写 seconds。' : ''}` }
  }
  return { auth: '', body: '请按已公布协议构造请求，不要猜测字段。' }
}

export function guideModel(model: GuideModel, sanitize: (text: string) => string) {
  const isImage = model.capability === 'image_generation' || model.capability === 'image_edit'
  const category = isImage ? image : model.capability === 'video_generation' ? video : model.capability === 'text' ? text : undefined
  const parameters = publicModelParameters(model.parameters, sanitize)
  const routes = (model.api ?? []).flatMap(route => {
    if (!/^\/v1(?:beta)?(?:\/[\w{}:-]+)+(?:\?alt=sse)?$/.test(route.endpoint)) return []
    const mediaSpec = Object.entries(route.media_inputs ?? {})
      .filter(([field, count]) => mediaFields.has(field) && Number.isSafeInteger(count) && count > 0)
    const isVideo = route.protocol === 'openai_videos' && route.endpoint === '/v1/videos'
    const fields = isVideo ? [videoFields.model, videoFields.prompt, ...['seconds', 'aspect_ratio', 'resolution'].map(key => {
      const spec = parameters.find(parameter => parameter.key === (key === 'seconds' ? 'count' : key))
      return { ...videoFields[key], condition: spec ? `公布规格：${spec.value}。${key === 'seconds' ? 'seconds 与 duration 二选一。' : ''}`
        : `${videoFields[key].condition} 此型号未公布具体取值。` }
    }), ...parameters.filter(parameter => parameter.key === 'size').map(parameter => ({ ...videoFields.size, condition: `公布规格：${parameter.value}。` })),
    ...mediaSpec.map(([field, count]) => ({ ...videoFields[field], condition: `最多 ${count} 个。${videoFields[field].condition ?? ''}` }))] : []
    return [{
      endpoint: route.endpoint,
      label: route.protocol === 'openai_chat' ? 'OpenAI Chat（推荐）' : Object.hasOwn(protocolLabels, route.protocol) ? protocolLabels[route.protocol] : '平台接口',
      ...requestFormat(route.protocol, route.endpoint, model.capability, parameters.some(parameter => parameter.key === 'count')),
      streaming: route.streaming === true, async: route.async === true, fields,
      media: mediaSpec.map(([field, count]) => `${field}（最多 ${count} 个）`).join('、'),
    }]
  })
  return { category, parameters, routes }
}
