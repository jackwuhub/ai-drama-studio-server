import type { CapabilityField, ModelCapability, OperatorRequestProtocol } from '../../api/model-templates'
import type { UpstreamChannel, UpstreamModelType } from '../../api/types'
import { XIAOXIAO_SCOPE } from '../../api/types.ts'
export { XIAOXIAO_SCOPE } from '../../api/types.ts'

export function isXiaoxiaoChannel(channel: UpstreamChannel) {
  return channel.adapter === 'xiaoxiao' && channel.credential_scope === XIAOXIAO_SCOPE
}

type Pilot = {
  protocol: OperatorRequestProtocol
  modelType: UpstreamModelType
  unit: 'token' | 'request' | 'second'
  capability: ModelCapability['id']
  adapter: ModelCapability['adapter']
  contract: string
}

const pilots = new Map<string, Pilot>([
  ['glm-5.3-flash', { protocol: 'openai_chat', modelType: 'text', unit: 'token', capability: 'text_chat', adapter: 'openai_chat',
    contract: '仅支持非流式 Chat Completions，不接受参考素材。' }],
  ['gpt-image-2.6', { protocol: 'openai_images', modelType: 'image', unit: 'request', capability: 'image_generation', adapter: 'openai_image',
    contract: '仅支持单张文生图，不接受参考素材。' }],
  ['h3-video', { protocol: 'openai_videos', modelType: 'video', unit: 'second', capability: 'video_generation', adapter: 'aicost_video',
    contract: '仅支持无参考素材的文生视频：480p，时长为 4–30 整数秒。' }],
])

export const xiaoxiaoPilot = (model: string) => pilots.get(model)

export const xiaoxiaoChoices: Readonly<Record<string, readonly string[]>> = {
  size: ['1024x1024', '1536x1024', '2048x2048'], resolution: ['480p'], aspect_ratio: ['16:9', '9:16', '21:9', '4:3', '1:1', '3:4'],
}

export const xiaoxiaoNumericLimits: Readonly<Record<string, readonly [number, number]>> = {
  max_output_tokens: [1, 4096], temperature: [0, 2], duration_seconds: [4, 30],
}

export function xiaoxiaoFields(pilot: Pilot): CapabilityField[] {
  const prompt: CapabilityField = { name: 'prompt', label: '提示词', type: 'text', required: true }
  const choice = (name: string, label: string): CapabilityField => ({ name, label, type: 'enum', required: false, options: [xiaoxiaoChoices[name]![0]!] })
  if (pilot.unit === 'request') return [prompt, choice('size', '尺寸')]
  if (pilot.unit === 'second') return [prompt,
    { name: 'duration_seconds', label: '时长（秒）', type: 'integer', required: true, minimum: 4, maximum: 30, step: 1 },
    choice('resolution', '分辨率'), choice('aspect_ratio', '画面比例'),
  ]
  return [prompt,
    { name: 'max_output_tokens', label: '最大输出 Token 数', type: 'integer', required: false, minimum: 1, maximum: 4096 },
    { name: 'temperature', label: '采样温度', type: 'number', required: false, minimum: 0, maximum: 2 },
  ]
}

export function xiaoxiaoPilotCapability(pilot: Pilot): ModelCapability {
  const parameters = xiaoxiaoFields(pilot).filter(field => pilot.unit !== 'token' || field.required)
  return { id: pilot.capability, adapter: pilot.adapter, label: { token: '文本 · Chat Completions', request: '图片生成', second: '视频生成' }[pilot.unit], parameters, inputs: [], rules: [] }
}
