import type { ModelProtocol, PublicModel, PublishedModelInput } from '../../api/types.ts'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import { protocolLabels, publicModelParameters } from '../../shared/model-catalog.ts'
import { singleVideoReferenceFields, videoReferenceKind } from '../../shared/video-reference-fields.ts'

export const PUBLIC_GATEWAY = 'https://api.yuchuangworks.com'

export function guideBaseURL(protocol: string, root: string) {
  // OpenAI clients append resource paths to /v1; Anthropic and Gemini
  // clients append paths that already include the API version.
  return protocol.startsWith('openai_') ? `${root}/v1` : root
}

const text = { label: '文字' }
const image = { label: '图片' }
const video = { label: '视频' }

type GuideField = { key: string; example?: string; purpose: string; condition?: string }
type GuidePair = { fields: string[]; pairs: string[][] }
type GuideRoute = { endpoint: string; protocol: string; label: string; auth: string; body: string; mode?: string; streaming: boolean; async: boolean; media: string; fields: GuideField[]; pairs?: GuidePair[]; notes?: string[]; files?: GuideFile[]; inlineImage?: string }
type GuideFile = { field: string; filename: string; required: boolean }
type Parameter = ReturnType<typeof publicModelParameters>[number]

const videoFields: Record<string, GuideField> = {
  model: { key: 'model', example: '"模型公开 ID"', purpose: '选择执行任务的视频模型。' },
  prompt: { key: 'prompt', example: '"镜头缓慢推进，人物转身看向街道"', purpose: '描述主体、动作、场景和镜头；做参考图转视频时可用来指定静态画面如何动。' },
  seconds: { key: 'seconds', example: '5', purpose: '设置目标视频时长，单位为秒。', condition: '填写模型公布的整数秒数；seconds 与 duration 二选一。' },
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
  quality: { key: 'quality', purpose: '设置视频质量档位。' },
  reference_mode: { key: 'reference_mode', purpose: '指定参考图的用途。' },
}

type GuideModel = Pick<PublicModel, 'capability' | 'max_output_tokens' | 'parameter_pairs'> & {
  modes?: PublicModel['modes'];
  parameters?: PublicModel['parameters']; api?: (Pick<ModelProtocol, 'protocol' | 'endpoint'> & Partial<ModelProtocol>)[]
}

const bearer = 'Authorization: Bearer（加平台 Key）'
const geminiEndpoint = /^\/v1beta\/models\/\{(?:id|model)\}:(?:generateContent|streamGenerateContent\?alt=sse)$/
const mediaFields = new Set(['image', 'images', 'videos', 'audios', 'reference_images', 'start_frame', 'end_frame', 'audio_reference'])
const imageMimes = ['image/png', 'image/jpeg', 'image/webp']
const audioMimes = ['audio/mpeg', 'audio/wav']
const fileExtensions: Readonly<Record<string, string>> = { 'image/png': 'png', 'image/jpeg': 'jpg', 'image/webp': 'webp', 'video/mp4': 'mp4', 'audio/mpeg': 'mp3', 'audio/wav': 'wav' }
const positiveInt = (value: unknown): value is number => typeof value === 'number' && Number.isSafeInteger(value) && value > 0

function uploadSlot(slot: PublishedModelInput | undefined, name: string, mimes: string[], maxCount: number, maxBytes: number) {
  if (!slot || slot.name !== name || typeof slot.required !== 'boolean' || !positiveInt(slot.max_count) || slot.max_count > maxCount || !positiveInt(slot.max_bytes) || slot.max_bytes > maxBytes ||
      !Array.isArray(slot.mime_types) || !slot.mime_types.length || new Set(slot.mime_types).size !== slot.mime_types.length || !slot.mime_types.every(mime => mimes.includes(mime))) return undefined
  return slot
}

function byteLimit(bytes: number) {
  const mib = 1024 * 1024
  return bytes % mib === 0 ? `${formatBusinessNumber(bytes / mib)} MiB`
    : bytes % 1024 === 0 ? `${formatBusinessNumber(bytes / 1024)} KiB` : `${formatBusinessNumber(bytes)} 字节`
}

function slotLimit(slot: PublishedModelInput, item: string) {
  return `${slot.required ? '必填' : '可选'} · 最多 ${formatBusinessNumber(slot.max_count)} ${item} · 每个不超过 ${byteLimit(slot.max_bytes)} · ${slot.mime_types.join('、')}。`
}

function tokenParameters(model: GuideModel, parameters: Parameter[]) {
  const cap = parameters.find(row => row.key === 'max_output_tokens')
  const spec = model.parameters?.max_output_tokens as { maximum?: unknown; default?: unknown; gateway_only?: unknown } | undefined
  if (!cap || !spec || spec.gateway_only === true || spec.maximum !== model.max_output_tokens || !positiveInt(spec.default) || spec.default > Number(cap.value)) return cap
  cap.defaultValue = String(spec.default)
  return cap
}

function publicSetting(key: string, parameter: Parameter, purpose: string, numeric = false, note = ''): GuideField {
  const value = parameter.defaultValue || parameter.value.split(numeric ? /–|、/ : '、')[0]
  return { key, example: numeric ? value : JSON.stringify(value), purpose,
    condition: `公布规格：${numeric ? numericSpecLabel(parameter.value) : parameter.value}。${parameter.required ? '必填。' : ''}${parameter.defaultValue ? `默认 ${numeric ? formatBusinessNumber(parameter.defaultValue) : parameter.defaultValue}。` : ''}${note}` }
}

// The guide uses the raw specification to validate choices and generate JSON.
// Only format its numeric labels, leaving the example inputs unchanged.
function numericSpecLabel(value: string) {
  return value.split(/(–|、|（步长 |）)/).map(part => /^-?\d+(?:\.\d+)?$/.test(part) ? formatBusinessNumber(part) : part).join('')
}

function publicPairs(model: GuideModel, fields: GuideField[], find: (key: string) => Parameter | undefined, sanitize: (text: string) => string): GuidePair[] {
  if (!Array.isArray(model.parameter_pairs)) return []
  return model.parameter_pairs.slice(0, 8).flatMap(rule => {
    if (!Array.isArray(rule?.fields) || rule.fields.length !== 2 || !Array.isArray(rule.pairs)) return []
    const wireNames = rule.fields.map(name => model.capability === 'video_generation' && ['count', 'seconds', 'duration'].includes(name) ? 'seconds' : name)
    if (wireNames[0] === wireNames[1] || !wireNames.every(key => fields.some(field => field.key === key))) return []
    const specs = rule.fields.map(name => find(name))
    if (!specs.every(spec => spec !== undefined)) return []
    const pairs = rule.pairs.slice(0, 64).flatMap(pair => {
      if (!Array.isArray(pair) || pair.length !== 2) return []
      const values = pair.map((value, idx) => {
        if (typeof value !== 'string' && !positiveInt(value)) return ''
        const text = String(value)
        if (sanitize(text) !== text) return ''
        const spec = specs[idx].value
        const range = /^(\d+)–(\d+)(?:（步长 (\d+)）)?$/.exec(spec)
        return spec.split('、').includes(text) || range && /^[1-9]\d*$/.test(text) && Number(text) >= Number(range[1]) && Number(text) <= Number(range[2]) && (Number(text) - Number(range[1])) % Number(range[3] ?? 1) === 0 ? text : ''
      })
      return values.every(Boolean) ? [values] : []
    })
    return pairs.length ? [{ fields: wireNames, pairs }] : []
  })
}

function requestFormat(protocol: string, endpoint: string, capability: string, hasDuration: boolean) {
  if (capability === 'text' && protocol === 'openai_chat' && endpoint === '/v1/chat/completions') {
    return { auth: bearer, body: '用 JSON 提交 model 和 messages。' }
  }
  if (capability === 'text' && protocol === 'openai_responses' && endpoint === '/v1/responses') {
    return { auth: bearer, body: '用 JSON 提交 model 和 input。' }
  }
  if (capability === 'text' && protocol === 'anthropic_messages' && endpoint === '/v1/messages') {
    return { auth: 'x-api-key；anthropic-version: 2023-06-01', body: '用 JSON 提交 model、messages 和 max_tokens。' }
  }
  if (protocol === 'gemini_generate_content' && geminiEndpoint.test(endpoint)) {
    if (capability !== 'text' && (capability !== 'image_edit' && capability !== 'image_generation' || !endpoint.endsWith(':generateContent'))) return undefined
    const input = '用公开模型 ID 替换路径中的占位符；用 JSON 在 contents[].parts[].text 传输入。'
    const imageConfig = '必须传 generationConfig.responseModalities: ["TEXT","IMAGE"] 和 generationConfig.imageConfig: {"imageSize":"1K","aspectRatio":"1:1"}。'
    const body = capability === 'image_edit' ? `${input}原图放在同一条消息的 inlineData part。${imageConfig}`
      : capability === 'image_generation' ? `${input}${imageConfig}` : input
    return { auth: 'x-goog-api-key', body }
  }
  if (capability === 'image_generation' && protocol === 'openai_images' && endpoint === '/v1/images/generations') {
    return { auth: bearer, body: '用 JSON 提交 model 和 prompt。' }
  }
  if (capability === 'image_edit' && protocol === 'openai_images' && endpoint === '/v1/images/edits') {
    return { auth: bearer, body: '用 multipart/form-data 提交 model、prompt 和 image 原图文件。' }
  }
  if (capability === 'video_generation' && protocol === 'openai_videos' && endpoint === '/v1/videos') {
    return { auth: bearer, body: `用 JSON 提交 model 和 prompt。${hasDuration ? '按公开时长规格填写 seconds。' : ''}` }
  }
  return undefined
}

function textFields(protocol: string, streaming: boolean, cap: Parameter | undefined, temperature?: ModelProtocol['temperature']) {
  const outputKey = protocol === 'openai_responses' ? 'max_output_tokens' : protocol === 'gemini_generate_content' ? 'generationConfig.maxOutputTokens' : 'max_tokens'
  const messages = '[{"role":"user","content":"介绍故事背景"}]'
  const input: GuideField = protocol === 'openai_responses'
    ? { key: 'input', example: '"介绍故事背景"', purpose: '传入文字提示。' }
    : protocol === 'gemini_generate_content'
      ? { key: 'contents', example: '[{"role":"user","parts":[{"text":"介绍故事背景"}]}]', purpose: '按 Gemini 原生结构提交文字。' }
      : { key: 'messages', example: messages, purpose: '提交对话消息。' }
  const fields = [input]
  if (cap || protocol === 'anthropic_messages') {
    const alias = protocol === 'openai_chat' ? '也可用 max_completion_tokens，但不能同时填写两者。' : ''
    const limit = cap ? `公布上限 ${formatBusinessNumber(cap.value)}。` : ''
    const defaultValue = cap?.defaultValue ? formatBusinessNumber(cap.defaultValue) : ''
    const omission = protocol === 'anthropic_messages' ? `必填。${defaultValue ? `可显式填写公布的默认值 ${defaultValue}。` : ''}`
      : defaultValue ? `省略时使用默认值 ${defaultValue}。` : ''
    fields.push({ key: outputKey, example: cap?.defaultValue || cap?.value, purpose: '限制输出 Token 数量，不是上下文窗口。', condition: `${limit}${omission}${alias}` })
  }
  if (streaming && protocol !== 'gemini_generate_content') fields.push({ key: 'stream', example: 'true', purpose: '设置为 true 接收 SSE。' })
  if (temperature) {
    const { minimum, maximum, required, default: defaultValue } = temperature
    const example = defaultValue ?? (required ? Math.min(maximum ?? Infinity, Math.max(minimum ?? -Infinity, 0)) : undefined)
    fields.push({ key: protocol === 'gemini_generate_content' ? 'generationConfig.temperature' : 'temperature',
      example: example !== undefined && Number.isFinite(example) ? String(example) : undefined,
      purpose: '设置采样温度。', condition: [required && defaultValue === undefined ? '必填。' : '可选。',
        minimum !== undefined ? `最小 ${minimum}。` : '', maximum !== undefined ? `最大 ${maximum}。` : '',
        defaultValue !== undefined ? `默认 ${defaultValue}。` : ''].join('') })
  }
  return fields
}

const imageSettings: Readonly<Record<string, string>> = { size: '设置输出尺寸。', resolution: '设置输出分辨率。', aspect_ratio: '设置图片画幅。', quality: '选择输出质量。', output_format: '选择输出文件格式。', moderation: '设置内容审核模式。', n: '设置输出张数。' }

function imageFields(protocol: string, edit: boolean, parameters: Parameter[], slot: PublishedModelInput | undefined) {
  const gemini = protocol === 'gemini_generate_content'
  const fields: GuideField[] = [{ key: gemini ? 'contents[].parts[].text' : 'prompt', example: `"${edit ? '改成水彩画风' : '绘制水彩风格的古镇'}"`, purpose: '描述画面或希望怎样修改原图。' }]
  if (edit) {
    const mime = slot?.mime_types[0] ?? 'image/png'
    fields.push({ key: gemini ? 'contents[].parts[].inlineData' : (slot?.max_count ?? 1) > 1 ? 'image[]' : 'image',
      example: gemini ? JSON.stringify({ inlineData: { mimeType: mime, data: '…' } }) : `input.${fileExtensions[mime]}`,
      purpose: gemini ? '在文字之后添加一个 inlineData part；mimeType 填实际 MIME，data 传原始 Base64（不带 Data URI 前缀）。'
        : (slot?.max_count ?? 1) > 1 ? '上传多张本地参考图时，重复使用 image[] 文件字段。' : '在 multipart/form-data 的 image 文件字段上传一张本地原图。',
      condition: slot ? slotLimit(slot, '张') : '必填一张原图。' })
  }
  if (!gemini) for (const [key, purpose] of Object.entries(imageSettings)) {
    const spec = parameters.find(row => row.key === key)
    if (spec) fields.push(publicSetting(key, spec, purpose, key === 'n'))
  }
  if (gemini) for (const [name, key, purpose] of [['size', 'imageSize', '设置图片分辨率档位。'], ['aspect_ratio', 'aspectRatio', '设置图片画幅。']]) {
    const spec = parameters.find(row => row.key === name || name === 'size' && row.key === 'resolution')
    if (spec) {
      if (name === 'size' && spec.key === 'resolution' && spec.value === '1024x1024') {
        fields.push({ key: 'generationConfig.imageConfig.imageSize', example: '"1K"', purpose,
          condition: '旧版固定尺寸 1024x1024 对应 Gemini 的 1K 档。' })
      } else fields.push(publicSetting(`generationConfig.imageConfig.${key}`, spec, purpose))
    }
  }
  return fields
}

function publishedVideoSlots(uploads: ModelProtocol['video_uploads']) {
  return Object.entries(uploads ?? {}).flatMap(([field, raw]) => {
    const kind = videoReferenceKind.get(field)
    if (!kind) return []
    const count = singleVideoReferenceFields.has(field) ? 1 : 100
    const slot = uploadSlot(raw, field, kind === 'audio' ? audioMimes : kind === 'video' ? ['video/mp4'] : imageMimes, count, 20 * 1024 * 1024)
    return slot ? [slot] : []
  })
}

function videoMediaFields(uploads: PublishedModelInput[], legacy: [string, number][]) {
  if (!uploads.length) return legacy.map(([field, count]) => ({ ...videoFields[field], condition: `最多 ${formatBusinessNumber(count)} 个。${videoFields[field].condition ?? ''}` }))
  return uploads.map(slot => {
    const field = videoFields[slot.name]
    const purpose = field?.purpose.replace('以数组传入参考图片；即使只有一张也使用数组。', '上传参考图片。') ?? '按此接口的字段名称上传参考素材。'
    return { key: slot.name, example: `input.${fileExtensions[slot.mime_types[0]]}`, purpose,
      condition: `${slotLimit(slot, '个文件')}${singleVideoReferenceFields.has(slot.name) ? '' : '多文件重复同名表单字段。'}` }
  })
}

export function guideModel(model: GuideModel, sanitize: (text: string) => string) {
  const isImage = model.capability === 'image_generation' || model.capability === 'image_edit'
  const category = isImage ? image : model.capability === 'video_generation' ? video : model.capability === 'text' ? text : undefined
  const parameters = publicModelParameters(model.parameters, sanitize, model.max_output_tokens)
  const cap = model.capability === 'text' ? tokenParameters(model, parameters) : undefined
  const find = (key: string) => parameters.find(parameter => parameter.key === key)
  const routes = (model.api ?? []).flatMap<GuideRoute>(route => {
    if (!/^\/v1(?:beta)?(?:\/[\w{}:-]+)+(?:\?alt=sse)?$/.test(route.endpoint)) return []
    const mediaSpec = Object.entries(route.media_inputs ?? {})
      .filter(([field, count]) => mediaFields.has(field) && Number.isSafeInteger(count) && count > 0)
    const isVideo = model.capability === 'video_generation' && route.protocol === 'openai_videos' && route.endpoint === '/v1/videos'
    if (isVideo && route.mode === 'video_upscale' && route.async === true && mediaSpec.some(([field, count]) => field === 'videos' && count === 1)) {
      const resolution = parameters.find(parameter => parameter.key === 'resolution')?.value
      const fps = parameters.find(parameter => parameter.key === 'fps')
      return [{
        endpoint: route.endpoint, protocol: route.protocol, label: '视频超分', auth: bearer,
        files: [{ field: 'videos', filename: 'input.mp4', required: true }],
        body: '仅支持 multipart/form-data。先传 model，再上传 videos 本地文件；不接受远程 URL，仅按实际用量后付。',
        mode: route.mode, streaming: false, async: true, media: 'videos（必传一个本地 MP4 / MOV）', fields: [
          { ...videoFields.model, condition: '必须放在文件之前。' },
          { key: 'videos', example: 'input.mp4', purpose: '必传一个不超过 80 MB 的本地 MP4 或 MOV 文件。' },
          ...(resolution ? [{ key: 'resolution', example: resolution, purpose: `可选；只能使用固定分辨率 ${resolution}。` }] : []),
          ...(fps ? [{ key: 'fps', example: fps.defaultValue || fps.value.split('、')[0], purpose: `${fps.required ? '必填' : '可选'}；取值为 ${numericSpecLabel(fps.value)}${fps.defaultValue ? `，默认 ${formatBusinessNumber(fps.defaultValue)}` : ''}。` }] : []),
        ],
      }]
    }
    if (route.mode === 'video_upscale') return []
    const duration = parameters.find(parameter => ['count', 'seconds', 'duration'].includes(parameter.key))
    const imageEdit = isImage && (route.endpoint === '/v1/images/edits' || route.protocol === 'gemini_generate_content' &&
      (mediaSpec.some(([field]) => field === 'image') || !model.modes?.includes('text_to_image') && model.capability === 'image_edit'))
    const routeCapability = isImage ? (imageEdit ? 'image_edit' : 'image_generation') : model.capability
    const format = requestFormat(route.protocol, route.endpoint, routeCapability, !!duration)
    if (!format) return []
    const streaming = route.streaming === true
    let fields: GuideField[] = []
    let media = model.capability === 'text' ? '' : mediaSpec.map(([field, count]) => `${field}（最多 ${formatBusinessNumber(count)} 个）`).join('、')
    const notes: string[] = []
    let files: GuideFile[] = []
    let inlineImage: string | undefined
    if (model.capability === 'text') {
      fields = textFields(route.protocol, streaming, cap, route.temperature)
    } else if (isImage) {
      const slot = uploadSlot(route.image_upload, 'image', imageMimes, route.protocol === 'gemini_generate_content' ? 1 : 5, 20 * 1024 * 1024)
      fields = imageFields(route.protocol, imageEdit, parameters, slot?.required ? slot : undefined)
      if (imageEdit) {
        const mime = slot?.mime_types[0] ?? 'image/png'
        if (route.protocol === 'gemini_generate_content') inlineImage = mime
        else files = [{ field: (slot?.max_count ?? 1) > 1 ? 'image[]' : 'image', filename: `input.${fileExtensions[mime]}`, required: true }]
      }
    } else if (isVideo) {
      // Do not apply the older URL/count guide to a configured local-only route.
      const hasUploadSpec = route.video_uploads != null
      const uploads = publishedVideoSlots(route.video_uploads)
      files = uploads.map(slot => ({ field: slot.name, filename: `input.${fileExtensions[slot.mime_types[0]]}`, required: slot.required }))
      if (hasUploadSpec) media = uploads.map(slot => `${slot.name}（最多 ${formatBusinessNumber(slot.max_count)} 个）`).join('、')
      const prompt = route.video_prompt === 'disabled' ? [] : [route.video_prompt === 'optional' ? { ...videoFields.prompt, purpose: '可选；未提交时，使用已保存的默认提示词（如有）。' } : videoFields.prompt]
      const audio = model.parameters?.audio
      const audioSpec = audio && typeof audio === 'object' && 'type' in audio && audio.type === 'boolean'
        ? audio as { default?: boolean; required?: boolean } : undefined
      fields = [videoFields.model, ...prompt, ...['seconds', 'aspect_ratio', 'resolution', 'size', 'quality', 'reference_mode'].flatMap(key => {
        const spec = key === 'seconds' ? duration : find(key)
        return spec ? [publicSetting(key, spec, videoFields[key].purpose, key === 'seconds', key === 'seconds' ? 'seconds 与 duration 二选一。' : '')] : []
      }), ...(audioSpec ? [{ key: 'audio', example: audioSpec.required || typeof audioSpec.default === 'boolean' ? String(audioSpec.default ?? true) : undefined,
        purpose: '生成输出音轨的布尔开关，不是参考音频素材。', condition: audioSpec.required ? '必填。' : '可选。' }] : []), ...videoMediaFields(uploads, hasUploadSpec ? [] : mediaSpec)]
      if (uploads.length) {
        format.body = `用 multipart/form-data 提交 model、已启用的参数和本地素材文件；素材不接受 URL 或内联 Base64。让客户端生成 boundary，整表单不超过 24 MiB。${duration ? '按公开时长规格填写 seconds。' : ''}${uploads.some(slot => slot.required) || route.video_prompt === 'disabled' ? '' : '不传素材时可用 JSON。'}`
      } else if (!hasUploadSpec && mediaSpec.length) {
        format.body += '旧版素材字段仅公布数量。可使用 JSON 提交公网 HTTPS 素材 URL；如使用本地文件，改用 multipart/form-data，具体文件限制以接口为准。'
      }
      if (!hasUploadSpec && fields.some(field => field.key === 'start_frame' || field.key === 'end_frame')) notes.push('使用首帧／尾帧时，不要同时传其他图片、视频或音频素材。')
      const referenceImages = fields.filter(field => ['image', 'images', 'reference_images'].includes(field.key)).map(field => field.key)
      if (!hasUploadSpec && referenceImages.length > 1) notes.push(`${referenceImages.join('、')} 不可混用。`)
      if (!hasUploadSpec && fields.some(field => field.key === 'audios') && fields.some(field => field.key === 'audio_reference')) notes.push('audios 与 audio_reference 不可混用。')
    }
    return [{
      endpoint: route.endpoint, protocol: route.protocol,
      label: route.protocol === 'openai_chat' ? 'OpenAI Chat（推荐）' : Object.hasOwn(protocolLabels, route.protocol) ? protocolLabels[route.protocol] : '平台接口',
      ...format, mode: route.mode, streaming, async: route.async === true, fields, notes, pairs: publicPairs(model, fields, find, sanitize), media, files, inlineImage,
    }]
  })
  return { category, parameters, routes }
}

// Pick jointly valid examples: per-field first choices need not satisfy all
// published allowed-pairs rules. Fail closed if there is no bounded solution.
function exampleSettings(route: GuideRoute) {
  const keys = new Set(['max_tokens', 'max_output_tokens', 'generationConfig.maxOutputTokens', 'generationConfig.imageConfig.imageSize', 'generationConfig.imageConfig.aspectRatio', 'size', 'resolution', 'quality', 'reference_mode', 'output_format', 'moderation', 'n', 'seconds', 'aspect_ratio', 'fps', 'audio', 'temperature', 'generationConfig.temperature'])
  const numeric = new Set(['max_tokens', 'max_output_tokens', 'generationConfig.maxOutputTokens', 'n', 'seconds', 'fps', 'temperature', 'generationConfig.temperature'])
  const entries = route.fields.filter(field => keys.has(field.key) && field.example).map(({ key, example }) => {
    const raw = example!
    const value = raw.startsWith('"') ? JSON.parse(raw) as string : raw
    return [key, key === 'audio' ? raw === 'true' : numeric.has(key) ? Number(value) : value] as const
  }).filter(([, value]) => typeof value === 'string' || typeof value === 'boolean' || typeof value === 'number' && Number.isFinite(value))
  const rules = route.pairs ?? []
  let budget = 8192
  function choose(index: number, picked: Record<string, string>) : Record<string, string> | undefined {
    if (--budget < 0) return undefined
    const rule = rules[index]
    if (!rule) return picked
    for (const pair of rule.pairs) {
      if (rule.fields.some((field, i) => picked[field] !== undefined && picked[field] !== pair[i])) continue
      const next = Object.assign({}, picked, Object.fromEntries(rule.fields.map((field, i) => [field, pair[i]])))
      const result = choose(index + 1, next)
      if (result) return result
    }
  }
  const picked = choose(0, {})
  if (!picked) return undefined
  return { ...Object.fromEntries(entries), ...Object.fromEntries(Object.entries(picked).map(([key, value]) => [key, numeric.has(key) ? Number(value) : value])) }
}

export function guideConnection(route: GuideRoute, modelID: string, root: string) {
  if (!modelID) return undefined
  const path = route.endpoint.replace(/\{(?:id|model)\}/, encodeURIComponent(modelID))
  const url = root + path
  const gemini = route.protocol === 'gemini_generate_content'
  const claude = route.protocol === 'anthropic_messages'
  const settings = exampleSettings(route)
  if (!settings) return { url }
  const prompt = '请帮我写一段关于海边小镇的故事。'
  const mediaPrompt = '水彩风格的海边小镇，柔和的晨光。'
  const image = route.inlineImage
  const outputLimit = settings['generationConfig.maxOutputTokens']
  const temperature = settings['generationConfig.temperature']
  delete settings['generationConfig.temperature']
  delete settings['generationConfig.maxOutputTokens']
  let body: Record<string, unknown> = { model: modelID, ...settings }
  if (route.protocol === 'openai_chat') {
    body.messages = [{ role: 'user', content: prompt }]
  } else if (claude) {
    body.messages = [{ role: 'user', content: prompt }]
    if (body.max_tokens === undefined) body.max_tokens = 128
  } else if (route.protocol === 'openai_responses') {
    body.input = prompt
  } else if (gemini) {
    const isImage = route.mode === 'adapted'
    body = { contents: [{ role: 'user', parts: [{ text: isImage ? mediaPrompt : prompt }, ...(image ? [{ inlineData: { mimeType: image, data: 'REPLACE_WITH_IMAGE_BASE64' } }] : [])] }] }
    if (isImage) body.generationConfig = { responseModalities: ['TEXT', 'IMAGE'], imageConfig: {
      imageSize: settings['generationConfig.imageConfig.imageSize'] ?? '1K', aspectRatio: settings['generationConfig.imageConfig.aspectRatio'] ?? '1:1',
    } }
    else if (outputLimit !== undefined || temperature !== undefined) body.generationConfig = {
      ...(outputLimit !== undefined ? { maxOutputTokens: outputLimit } : {}),
      ...(temperature !== undefined ? { temperature } : {}),
    }
  } else if (route.mode !== 'video_upscale' && (route.protocol !== 'openai_videos' || route.fields.some(field => field.key === 'prompt'))) {
    body.prompt = mediaPrompt
  }
  if (route.streaming && !gemini && !route.async) body.stream = true
  const requiredFiles = (route.files ?? []).filter(file => file.required)
  if (route.protocol === 'openai_videos' && route.mode !== 'video_upscale' && body.prompt === undefined && !requiredFiles.length && route.files?.[0]) requiredFiles.push(route.files[0])
  const optionalReference = route.files?.find(file => file.field === 'reference_images')
  if (requiredFiles.some(file => file.field === 'audio_reference') && optionalReference && !requiredFiles.includes(optionalReference)) requiredFiles.push(optionalReference)
  return { url, json: JSON.stringify(body, null, 2), requiredFiles, inlineImage: image }
}
