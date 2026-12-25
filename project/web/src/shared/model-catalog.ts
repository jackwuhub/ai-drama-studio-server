export const modelModeLabels: Readonly<Record<string, string>> = {
  text: '文本生成', text_to_image: '文生图', image_to_image: '图生图', text_to_video: '文生视频', image_to_video: '图生视频', video_to_video: '视频生视频', video_upscale: '视频超分',
}

export const protocolLabels: Readonly<Record<string, string>> = {
  openai_chat: 'OpenAI Chat', openai_responses: 'OpenAI Responses', anthropic_messages: 'Claude Messages',
  gemini_generate_content: 'Gemini GenerateContent', openai_images: 'OpenAI Images', openai_image_edit: 'OpenAI Image Edits', openai_videos: 'OpenAI Videos',
}

export const billingUnitLabels: Readonly<Record<string, string>> = {
  request: '按次', image: '按张', second: '按秒', token: '按 Token', tiered: '动态计费',
}

export function modeSummary(modes?: string[], fallback = '待确认') {
  const labels = [...new Set(modes ?? [])].filter(mode => Object.hasOwn(modelModeLabels, mode)).map(mode => modelModeLabels[mode])
  return labels.length ? labels.join('、') : fallback
}

export function protocolSummary(endpoint: { streaming: boolean; async: boolean; mode: string }) {
  const labels = [endpoint.mode === 'text_subset' ? '文本适配' : endpoint.mode === 'native' ? '原生' : endpoint.mode === 'video_upscale' ? '视频超分' : '平台适配']
  if (endpoint.streaming) labels.push('SSE')
  if (endpoint.async) labels.push('异步')
  return labels.join(' · ')
}

const parameterLabels: Readonly<Record<string, string>> = {
  prompt: '文字输入', stream: '流式响应', reference_image: '参考图', count: '时长（秒）',
  seconds: '时长（秒）', duration: '时长（秒）', size: '尺寸', resolution: '分辨率', aspect_ratio: '画幅', quality: '质量', output_format: '输出格式', moderation: '内容审核', n: '输出数量', fps: '帧率', videos: '源视频数量',
  reference_mode: '参考模式',
}

// Only known public parameter names get a display row. Do not render raw
// reviewed JSON or internal fields from older API responses.
export function publicModelParameters(parameters: Record<string, unknown> | undefined, sanitize: (text: string) => string, maxOutputTokens?: number) {
  const valueLabel = (value: unknown): string => {
    if (typeof value === 'boolean') return value ? '支持' : '不支持'
    if (typeof value === 'number' && Number.isFinite(value)) return String(value)
    if (typeof value === 'string') return value === 'text' ? '文本' : sanitize(value)
    return ''
  }
  const rows = Object.entries(parameterLabels).flatMap(([key, label]) => {
    const raw = parameters?.[key]
    let value = valueLabel(raw)
    let required = false, defaultValue = ''
    if (Array.isArray(raw)) value = raw.slice(0, 30).map(valueLabel).filter(Boolean).join('、')
    else if (raw && typeof raw === 'object') {
      const range = raw as { minimum?: unknown; maximum?: unknown; step?: unknown; values?: unknown; required?: unknown; default?: unknown; gateway_only?: unknown }
      if (range.gateway_only === true) return []
      required = range.required === true
      if (Array.isArray(range.values)) {
        value = range.values.slice(0, 30).map(valueLabel).filter(Boolean).join('、')
        if (range.values.includes(range.default)) defaultValue = valueLabel(range.default)
      } else if (typeof range.minimum === 'number' && typeof range.maximum === 'number' && Number.isFinite(range.minimum) && Number.isFinite(range.maximum) && range.minimum <= range.maximum) {
        value = range.minimum === range.maximum ? String(range.minimum) : `${range.minimum}–${range.maximum}`
        if (range.minimum !== range.maximum && typeof range.step === 'number' && Number.isInteger(range.step) && range.step > 1) value += `（步长 ${range.step}）`
        if (typeof range.default === 'number' && range.default >= range.minimum && range.default <= range.maximum) defaultValue = valueLabel(range.default)
      }
    }
    return value ? [{ key, label, value, required, defaultValue }] : []
  })
  if (maxOutputTokens !== undefined && Number.isSafeInteger(maxOutputTokens) && maxOutputTokens > 0) {
    rows.push({ key: 'max_output_tokens', label: '最大输出 Token 上限', value: String(maxOutputTokens), required: false, defaultValue: '' })
  }
  return rows
}
