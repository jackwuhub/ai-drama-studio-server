import type { PlaygroundModel } from './common'

const IMAGE_GENERATIONS = '/v1/images/generations'
const IMAGE_EDITS = '/v1/images/edits'
const GEMINI_IMAGE = '/v1beta/models/{id}:generateContent'
const VIDEOS = '/v1/videos'
const MiB = 1024 ** 2
const imageUploadLimit = (3 * MiB) / 4 - 4096
const imageUploadTypes = ['image/png', 'image/jpeg', 'image/webp']
const imageOutputTypes = [...imageUploadTypes, 'image/gif']
const platformTaskId = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i

export const imageAccept = imageUploadTypes.join(',')

const imageVideoFields = ['image', 'images', 'reference_images', 'start_frame', 'end_frame'] as const
export type ImageField = typeof imageVideoFields[number]
export type MediaMode = 'text_to_image' | 'image_to_image' | 'text_to_video' | 'image_to_video'
export const mediaLabels: Record<MediaMode, string> = {
  text_to_image: '文生图', image_to_image: '图生图', text_to_video: '文生视频', image_to_video: '图生视频',
}

export interface MediaOption {
  mode: MediaMode
  endpoint: typeof IMAGE_GENERATIONS | typeof IMAGE_EDITS | typeof GEMINI_IMAGE | typeof VIDEOS
  imageFields: { field: ImageField; maximum: number }[]
  async: boolean
}

export function mediaOptions(model?: PlaygroundModel | null): MediaOption[] {
  const result: MediaOption[] = []
  for (const route of model?.api ?? []) {
    const makeOption = (mode: MediaMode, endpoint: MediaOption['endpoint'], imageFields: MediaOption['imageFields'] = []) => {
      if (!result.some(option => option.mode === mode && option.endpoint === endpoint)) {
        result.push({ mode, endpoint, imageFields, async: route.async === true })
      }
    }
    const limit = (field: ImageField) => {
      const value = route.media_inputs?.[field]
      return typeof value === 'number' && Number.isSafeInteger(value) && value > 0 ? value : 0
    }
    const edit = limit('image') === 1
    if (route.protocol === 'openai_images') {
      if (route.endpoint === IMAGE_GENERATIONS) makeOption('text_to_image', IMAGE_GENERATIONS)
      if (route.endpoint === IMAGE_EDITS && edit) makeOption('image_to_image', IMAGE_EDITS, [{ field: 'image', maximum: 1 }])
    } else if (route.protocol === 'gemini_generate_content' && route.endpoint === GEMINI_IMAGE) {
      if (model?.capability === 'image_generation') makeOption('text_to_image', GEMINI_IMAGE)
      if (model?.capability === 'image_edit' && edit) makeOption('image_to_image', GEMINI_IMAGE, [{ field: 'image', maximum: 1 }])
    } else if (route.protocol === 'openai_videos' && route.endpoint === VIDEOS) {
      makeOption('text_to_video', VIDEOS)
      const imageFields = imageVideoFields.flatMap(field => {
        const maximum = Math.min(limit(field), field === 'images' || field === 'reference_images' ? 30 : 1)
        return maximum > 0 ? [{ field, maximum }] : []
      })
      if (imageFields.length) makeOption('image_to_video', VIDEOS, imageFields)
    }
  }
  return result
}

export function videoDuration(model: PlaygroundModel) {
  const count = record(model.parameters?.count)
  const exact = model.parameters?.count
  if (positiveInteger(exact)) return { minimum: exact, maximum: exact, fixed: exact, required: true }
  const minimum = positiveInteger(count.minimum) ? count.minimum : undefined
  const maximum = positiveInteger(count.maximum) && (minimum === undefined || count.maximum >= minimum) ? count.maximum : undefined
  const fixed = minimum !== undefined && minimum === maximum ? minimum : undefined
  return { minimum, maximum, fixed, required: fixed !== undefined || count.required === true }
}

const settingLabels: Record<string, string> = { resolution: '分辨率', aspect_ratio: '画幅', size: '尺寸', quality: '画质', output_format: '输出格式', moderation: '内容审核', n: '张数' }

export function mediaParameterOptions(model: PlaygroundModel, option: MediaOption) {
  if (option.endpoint === GEMINI_IMAGE) return []
  const allowed = option.endpoint === VIDEOS ? ['resolution', 'aspect_ratio', 'size'] : ['size', 'quality', 'output_format', 'moderation', 'n']
  return allowed.flatMap(name => {
    const raw = model.parameters?.[name]
    const spec = record(raw)
    const list = Array.isArray(raw) ? raw : Array.isArray(spec.values) ? spec.values : name === 'n' && spec.minimum === 1 && spec.maximum === 1 ? [1] : [raw]
    const values = [...new Set(list.filter((value): value is string | number => name === 'n' ? value === 1 : typeof value === 'string' && value.trim() === value && value.length > 0 && value.length <= 64))]
    return values.length ? [{ name, label: settingLabels[name], values, required: spec.required === true, gatewayOnly: spec.gateway_only === true }] : []
  })
}

export function mediaFixedParameters(model: PlaygroundModel, option: MediaOption): Record<string, string | number> {
  const values: Record<string, string | number> = {}
  for (const setting of mediaParameterOptions(model, option)) if (setting.values.length === 1) values[setting.name] = setting.values[0]
  return values
}

function record(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
}

function positiveInteger(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 0
}

export interface MediaInput {
  prompt: string
  seconds?: number
  settings?: Record<string, string>
  files?: Partial<Record<ImageField, readonly File[]>>
}

export async function buildMediaRequest(model: PlaygroundModel, selection: MediaOption, input: MediaInput) {
  // Derive limits again from the selected model rather than trusting form state.
  const option = mediaOptions(model).find(item => item.mode === selection.mode && item.endpoint === selection.endpoint)
  if (!option) throw new Error('此模型未公开该媒体用法。')
  const prompt = input.prompt.trim()
  if (!prompt) throw new Error('请输入提示词。')
  const fields = Object.entries(input.files ?? {}).filter(([, files]) => files?.length)
  const hasImages = option.mode === 'image_to_image' || option.mode === 'image_to_video'
  if (hasImages && !fields.length) throw new Error('请选择至少一张源图片。')
  if (!hasImages && fields.length) throw new Error('该用法不接受源图片。')

  const payload: Record<string, string | number> = { model: model.id, prompt, ...mediaFixedParameters(model, option) }
  const settings = mediaParameterOptions(model, option)
  for (const [name, value] of Object.entries(input.settings ?? {})) {
    if (!value) continue
    const spec = settings.find(setting => setting.name === name)
    const choice = spec?.values.find(candidate => String(candidate) === value)
    if (choice === undefined) throw new Error(`参数 ${name} 不在当前模型的公开取值范围内。`)
    payload[name] = choice
  }
  for (const setting of settings) {
    if (setting.required && payload[setting.name] === undefined) throw new Error(`请选择${setting.label}。`)
  }
  let bytes = 0
  let parts = 0
  for (const [field, files] of fields) {
    const maximum = option.imageFields.find(item => item.field === field)?.maximum ?? 0
    if (!files || files.length > maximum) throw new Error(`${field} 超过目录公开的数量上限（${maximum} 张）。`)
    for (const file of files) {
      if (file.type && !imageUploadTypes.includes(file.type)) throw new Error('源图片仅支持 PNG、JPEG、WebP。')
      if (file.size <= 0 || file.size > (option.endpoint === VIDEOS ? 20 * MiB : imageUploadLimit)) {
        throw new Error(option.endpoint === VIDEOS ? '源图片不能为空，且单张不得超过 20 MiB。' : '源图片不能为空，且不得超过 764 KiB。')
      }
      bytes += file.size
      parts++
    }
  }

  if (option.endpoint === VIDEOS) {
    const { minimum, maximum, fixed, required } = videoDuration(model)
    const seconds = fixed ?? input.seconds
    if (seconds !== undefined || required) {
      if (!positiveInteger(seconds) || (minimum !== undefined && seconds < minimum) || (maximum !== undefined && seconds > maximum)) {
        throw new Error('请填写模型公开范围内的正整数秒数。')
      }
      if (!required && minimum === undefined && maximum === undefined) throw new Error('此模型没有公开可填写的秒数。')
      payload.seconds = seconds
    }
    const frames = fields.every(([field]) => field === 'start_frame' || field === 'end_frame')
    if (fields.length > 1 && !frames) throw new Error('普通参考图、首尾帧不能混传，不同普通参考字段不能混传。')
    if (fields.length && (bytes >= 24 * MiB || parts + Object.keys(payload).length > 64)) {
      throw new Error('视频表单（含边界及字段）不得超过 24 MiB、64 个分段。')
    }
  }

  if (option.endpoint === GEMINI_IMAGE) {
    const parts: ({ text: string } | { inlineData: { mimeType: string; data: string } })[] = [{ text: prompt }]
    const image = input.files?.image?.[0]
    if (image) {
      const mimeType = await imageMime(image)
      if (!imageUploadTypes.includes(mimeType)) throw new Error('源图片仅支持 PNG、JPEG、WebP。')
      parts.push({ inlineData: { mimeType, data: await fileBase64(image) } })
    }
    const path = GEMINI_IMAGE.replace('{id}', encodeURIComponent(model.id))
    return jsonRequest(path, {
      contents: [{ role: 'user', parts }],
      generationConfig: { responseModalities: ['TEXT', 'IMAGE'], imageConfig: { imageSize: '1K', aspectRatio: '1:1' } },
    })
  }
  if (option.endpoint === IMAGE_GENERATIONS || option.endpoint === IMAGE_EDITS) payload.response_format = 'url'
  if (fields.length) {
    const encoder = new TextEncoder()
    if (Object.values(payload).some(value => encoder.encode(String(value)).length > 64 * 1024)) {
      throw new Error('媒体表单的文本字段不得超过 64 KiB。')
    }
    if (option.endpoint === IMAGE_EDITS && encoder.encode(JSON.stringify({ ...payload, image: '' })).length + Math.ceil(bytes / 3) * 4 > MiB) {
      throw new Error('图片编辑请求过大，请缩短提示词或使用较小的源图片。')
    }
    const body = new FormData()
    for (const [name, value] of Object.entries(payload)) body.append(name, String(value))
    for (const [name, files] of fields) for (const file of files ?? []) body.append(name, file)
    // Deliberately omit Content-Type; the browser adds the multipart boundary.
    return { path: option.endpoint, body, headers: {} }
  }
  return jsonRequest(option.endpoint, payload)
}

function jsonRequest(path: string, value: unknown) {
  const body = JSON.stringify(value)
  if (new TextEncoder().encode(body).length > MiB) throw new Error('媒体 JSON 请求不得超过 1 MiB。')
  return { path, body, headers: { 'Content-Type': 'application/json' } }
}

async function fileBase64(file: Blob) {
  const bytes = new Uint8Array(await file.arrayBuffer())
  let value = ''
  for (let start = 0; start < bytes.length; start += 8192) value += String.fromCharCode(...bytes.subarray(start, start + 8192))
  return btoa(value)
}

async function imageMime(image: Blob) {
  const bytes = new Uint8Array(await image.slice(0, 12).arrayBuffer())
  const prefix = String.fromCharCode(...bytes)
  if (prefix.startsWith('\x89PNG\r\n\x1a\n')) return 'image/png'
  if (prefix.startsWith('\xff\xd8\xff')) return 'image/jpeg'
  if (prefix.startsWith('RIFF') && prefix.slice(8) === 'WEBP') return 'image/webp'
  if (prefix.startsWith('GIF87a') || prefix.startsWith('GIF89a')) return 'image/gif'
  return ''
}

export function validMediaTaskId(value: unknown): value is string {
  return typeof value === 'string' && platformTaskId.test(value)
}

export function mediaTaskPath(option: MediaOption, taskId: string) {
  if (!validMediaTaskId(taskId)) throw new Error('网关返回的媒体任务 ID 无效。')
  return `${option.endpoint === VIDEOS ? VIDEOS : IMAGE_GENERATIONS}/${taskId}`
}

export type MediaStatus = 'queued' | 'processing' | 'submit_unknown' | 'succeeded' | 'failed'
export interface MediaResult {
  id: string
  status: MediaStatus
  contentPath?: string
  inline?: Blob
}

export async function parseMediaResult(option: MediaOption, response: Response, expectedId?: string): Promise<MediaResult> {
  const value = record(await response.json())
  const id = value.task_id ?? value.id ?? response.headers.get('X-Generation-Job-Id')
  if (!validMediaTaskId(id) || (expectedId !== undefined && id !== expectedId)) throw new Error('网关返回的媒体任务 ID 无效或不匹配。')
  const status = value.status
  if (status !== 'queued' && status !== 'processing' && status !== 'submit_unknown' && status !== 'succeeded' && status !== 'failed') {
    throw new Error('网关返回了未识别的媒体任务状态。')
  }
  const result: MediaResult = { id, status }
  if (status !== 'succeeded') return result

  const image = record(Array.isArray(value.data) ? value.data[0] : undefined)
  const suppliedPath = option.endpoint === VIDEOS ? value.result_url : image.url
  if (suppliedPath !== undefined) {
    const fixedPath = `${mediaTaskPath(option, id)}/content`
    if (suppliedPath !== fixedPath) throw new Error('网关返回了不属于当前任务的下载路径，未访问该地址。')
    result.contentPath = fixedPath
  } else if (option.endpoint === GEMINI_IMAGE) {
    const candidate = record(Array.isArray(value.candidates) ? value.candidates[0] : undefined)
    const parts = record(candidate.content).parts
    const inline = Array.isArray(parts) ? parts.map(part => record(record(part).inlineData)).find(part => typeof part.data === 'string') : undefined
    if (inline) result.inline = await base64Image(inline.data, inline.mimeType)
  } else if (option.endpoint !== VIDEOS && image.b64_json !== undefined) {
    result.inline = await base64Image(image.b64_json)
  }
  return result
}

async function base64Image(data: unknown, declaredMime?: unknown) {
  if (typeof data !== 'string') throw new Error('网关返回了无效的图片。')
  const decoded = atob(data)
  const bytes = Uint8Array.from(decoded, char => char.charCodeAt(0))
  const mime = await imageMime(new Blob([bytes]))
  if (!imageOutputTypes.includes(mime) || (declaredMime !== undefined && mime !== declaredMime)) throw new Error('网关返回了不受支持的图片类型。')
  return new Blob([bytes], { type: mime })
}

export async function readMediaBlob(option: MediaOption, response: Response) {
  const blob = await response.blob()
  if (!blob.size || (option.endpoint === VIDEOS ? blob.type !== 'video/mp4' : !imageOutputTypes.includes(blob.type))) {
    throw new Error('网关返回的下载内容不是受支持的媒体文件。')
  }
  return blob
}
