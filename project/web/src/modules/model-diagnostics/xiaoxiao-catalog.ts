import type { CapabilityField, CapabilityInput, ModelCapability } from '../../api/model-templates'
import type { UpstreamCatalogModel, UpstreamModelType } from '../../api/types'
import { videoReferenceKind } from '../../shared/video-reference-fields.ts'
import { pickerRequestInterface, pickerRequestInterfaces } from './model-picker.ts'

export type ParameterHint = Pick<CapabilityField, 'name' | 'options' | 'default' | 'minimum' | 'maximum' | 'step' | 'allowed_values'> & {
  type: CapabilityField['type'] | 'array' | 'unspecified'; required?: boolean; examples?: string[]
}
type ParameterEvidence = {
  version: 1 | 2
  endpoints?: { method: string; path: string }[]
  modes?: string[]
  parameters?: ParameterHint[]
  draft_excluded_fields?: readonly string[]
  limits?: Record<string, number>
  media?: { kind: string; role?: string; max_count?: number; max_mb?: number; max_total_mb?: number; min_seconds?: number; max_seconds?: number; max_total_seconds?: number; formats?: string[] }[]
  hints?: string[]
  conditions?: { field: string; mode?: string; resolutions?: string[]; minimum?: number; maximum?: number; default?: number; options?: string[]; excludes?: string[]; source: string; text: string }[]
  capability_claims?: { name: string; supported: boolean; source: string; text: string }[]
}

export function xiaoxiaoParameterEvidence(model?: UpstreamCatalogModel) {
  const evidence = model?.upstream_spec.parameter_evidence as ParameterEvidence | undefined
  return evidence?.version === 1 || evidence?.version === 2 ? evidence : undefined
}

// Only the backend's typed, exact-model execution contract may seed runnable
// templates. Parameter evidence below is advisory and does not establish one.
export type XiaoxiaoVideoContract = {
  model: string
  frames_only?: boolean
  resolution_aspect_ratios?: Record<string, string[]>
  billing_unit: 'request' | 'second'
  resolutions: Record<string, { minimum: number; maximum: number }>
  aspect_ratios?: string[] | null
  default_resolution?: string
  default_seconds?: number
  default_aspect_ratio?: string
  prompt_max_runes?: number
}

export function xiaoxiaoVideoContractInputs(contract: XiaoxiaoVideoContract): CapabilityInput[] {
  if (!contract.frames_only) return []
  return [
    { name: 'start_frame', label: '首帧', required: true, max_count: 1, max_bytes: 8 * 1024 * 1024, mime_types: ['image/jpeg', 'image/png', 'image/webp'] },
    { name: 'end_frame', label: '尾帧', required: false, max_count: 1, max_bytes: 8 * 1024 * 1024, mime_types: ['image/jpeg', 'image/png', 'image/webp'] },
  ]
}

export function xiaoxiaoVideoContract(model: UpstreamCatalogModel | undefined, modelId: string | undefined, protocol: string | undefined) {
  if (!model || model.model_id !== modelId || protocol !== 'openai_videos') return undefined
  const contract = model.upstream_spec.xiaoxiao_video_contract as XiaoxiaoVideoContract | undefined
  if (!contract || contract.model !== modelId || !['request', 'second'].includes(contract.billing_unit) || !contract.resolutions) return undefined
  const entries = Object.entries(contract.resolutions)
  if (!entries.length || entries.some(([name, range]) => !name || !range || !Number.isSafeInteger(range.minimum) ||
    !Number.isSafeInteger(range.maximum) || range.minimum < 1 || range.maximum < range.minimum)) return undefined
  return contract
}

export function xiaoxiaoVideoContractFields(contract: XiaoxiaoVideoContract): CapabilityField[] {
  const resolutions = Object.keys(contract.resolutions)
  const ranges = Object.values(contract.resolutions)
  const minimum = Math.min(...ranges.map(range => range.minimum)), maximum = Math.max(...ranges.map(range => range.maximum))
  const resolution = resolutions.includes(contract.default_resolution ?? '') ? contract.default_resolution : undefined
  const selectedResolution = resolution ?? (resolutions.length === 1 ? resolutions[0] : undefined)
  const defaultRange = resolution ? contract.resolutions[resolution]! : { minimum, maximum }
  const duration = Number.isSafeInteger(contract.default_seconds) && contract.default_seconds! >= defaultRange.minimum && contract.default_seconds! <= defaultRange.maximum
    ? contract.default_seconds : undefined
  const ratios = contract.aspect_ratios ?? []
  const aspect = ratios.includes(contract.default_aspect_ratio ?? '') ? contract.default_aspect_ratio : undefined
  return [
    { name: 'prompt', label: '提示词', type: 'text', required: true },
    { name: 'duration_seconds', label: '时长（秒）', type: 'integer', minimum, maximum, step: 1,
      required: duration === undefined, ...(duration === undefined ? {} : { default: duration }) },
    { name: 'resolution', label: '分辨率', type: 'enum', options: resolutions,
      required: selectedResolution === undefined, ...(selectedResolution === undefined ? {} : { default: selectedResolution }) },
    ...(ratios.length ? [{ name: 'aspect_ratio', label: '画面比例', type: 'enum' as const, options: [...ratios], required: !!Object.keys(contract.resolution_aspect_ratios ?? {}).length,
      ...(aspect === undefined ? {} : { default: aspect }) }] : []),
  ]
}

export function xiaoxiaoVideoTestInputIssue(contract: XiaoxiaoVideoContract, capability: ModelCapability, values: Record<string, unknown>) {
  if (capability.id !== 'video_generation') return ''
  const value = (name: string) => values[name] ?? capability.parameters.find(field => field.name === name)?.default
  const prompt = value('prompt')
  if (typeof prompt === 'string' && contract.prompt_max_runes && Array.from(prompt).length > contract.prompt_max_runes) {
    return `提示词不能超过 ${contract.prompt_max_runes} 字。`
  }
  const resolutionField = capability.parameters.find(field => field.name === 'resolution')
  const resolution = value('resolution') ?? (resolutionField?.options?.length === 1 ? resolutionField.options[0] : contract.default_resolution)
  const seconds = value('duration_seconds') ?? (contract.default_seconds || undefined)
  if (typeof resolution === 'string' && Object.hasOwn(contract.resolutions, resolution)) {
    const ratios = contract.resolution_aspect_ratios?.[resolution]
    const ratio = value('aspect_ratio') ?? contract.default_aspect_ratio
    if (ratios && (typeof ratio !== 'string' || !ratios.includes(ratio))) {
      return `${resolution} 的画面比例须为 ${ratios.join(' / ')}。`
    }
    const { minimum, maximum } = contract.resolutions[resolution]!
    if (seconds !== undefined && (typeof seconds !== 'number' || !Number.isInteger(seconds) || seconds < minimum || seconds > maximum)) {
      return `${resolution} 的时长必须为 ${minimum === maximum ? minimum : `${minimum}–${maximum}`} 整数秒。`
    }
  }
  return ''
}

const endpointProtocols: Readonly<Record<string, (typeof pickerRequestInterfaces)[number]['value']>> = {
  '/v1/chat/completions': 'openai_chat', '/v1/responses': 'openai_responses', '/v1/messages': 'anthropic_messages',
  '/v1/images/generations': 'openai_images', '/v1/images/edits': 'openai_image_edit', '/v1/videos': 'openai_videos',
}

// These are template field names, not claims about the upstream wire format.
export const xiaoxiaoVideoSlots = {
  reference_images: { label: '参考图片', kind: 'image' },
  reference_videos: { label: '参考视频', kind: 'video' },
  reference_audios: { label: '参考音频', kind: 'audio' },
  start_frame: { label: '首帧', kind: 'image' },
  end_frame: { label: '尾帧', kind: 'image' },
  videos: { label: '源视频', kind: 'video' },
} as const
export type XiaoxiaoVideoSlot = keyof typeof xiaoxiaoVideoSlots
const videoSlots = Object.keys(xiaoxiaoVideoSlots) as XiaoxiaoVideoSlot[]
export function xiaoxiaoVideoSlot(name: string): XiaoxiaoVideoSlot | undefined {
  if (name === 'end_frame') return name
  if (['start_frame', 'input_reference', 'first_frame_image'].includes(name)) return 'start_frame'
  if (['videos', 'input_video'].includes(name)) return 'videos'
  const kind = videoReferenceKind.get(name)
  return kind === 'image' ? 'reference_images' : kind === 'video' ? 'reference_videos' : kind === 'audio' ? 'reference_audios' : undefined
}

export function xiaoxiaoDraftVideoInputs(model: UpstreamCatalogModel | undefined, modelId: string | undefined, protocol: string | undefined) {
  const result = new Map<XiaoxiaoVideoSlot, CapabilityInput>()
  if (!model || model.model_id !== modelId || protocol !== 'openai_videos') return result
  const evidence = xiaoxiaoParameterEvidence(model)
  const writes = (evidence?.endpoints ?? []).filter(e => e.method === 'POST')
  if (!writes.length || writes.some(e => e.path !== '/v1/videos')) return result

  // v2's capability excerpts are display-only; use the exact row's original
  // support-mode statements narrowly for unsplit frame roles. Never take
  // parameter-table family notes (e.g. "首尾帧（frames 版）") as model support.
  const description = model.upstream_spec.description
  const modeClaims = typeof description === 'string' ? description.split('\n').flatMap(line => {
    const match = line.match(/^\s*(?:•\s*)?(?:支持模式|核心能力|全模态参考)：(.+)$/)
    return match ? match[1].split(/[；;]/) : []
  }) : []
  const startClaim = positiveMode(/首帧(?:图生|参考|输入)|(?:双图)?首尾帧(?:平滑)?(?:过渡|图生)|图生视频（首帧\s*\//, /(?:不支持|不接受|不提供)(?:首尾帧|首帧)/)
  const endClaim = positiveMode(/尾帧(?:输入|参考)|(?:双图)?首尾帧(?:平滑)?(?:过渡|图生)/, /(?:不支持|不接受|不提供)(?:首尾帧|尾帧)/)
  function positiveMode(allow: RegExp, deny: RegExp) {
    if (modeClaims.some(clause => deny.test(clause))) return false
    return modeClaims.some(clause => !/(?:不支持|不接受|不提供|仅限其他型号)/.test(clause) && allow.test(clause))
  }
  const mimeTypes = {
    image: ['image/png', 'image/jpeg', 'image/webp'], video: ['video/mp4'], audio: ['audio/wav', 'audio/mpeg'],
  }
  const formatMimes: Record<string, string> = { png: 'image/png', jpg: 'image/jpeg', jpeg: 'image/jpeg', webp: 'image/webp', mp4: 'video/mp4', wav: 'audio/wav', mp3: 'audio/mpeg' }
  for (const name of videoSlots) {
    const { label, kind } = xiaoxiaoVideoSlots[name]
    const roles = name === 'start_frame' ? ['first_frame', 'start_frame'] : name === 'end_frame' ? ['last_frame', 'end_frame'] : name === 'videos' ? ['source', 'source_video'] : ['reference']
    const media = evidence?.media?.filter(item => item.kind === kind && (roles.includes(item.role ?? '') ||
      // Older evidence sometimes omits the role for an explicitly counted
      // image input. Do not equate role-less audio/video to references.
      name === 'reference_images' && !item.role && Number.isInteger(item.max_count) && (item.max_count ?? 0) > 0)) ?? []
    if (!media.length && !(name === 'start_frame' && startClaim || name === 'end_frame' && endClaim)) continue
    const counts = media.map(item => item.max_count).filter((value): value is number => Number.isInteger(value) && value! >= 1 && value! <= 100)
    const sizes = media.map(item => item.max_mb).filter((value): value is number => Number.isInteger(value) && value! >= 1 && value! <= 1024)
    const formats = new Set(media.flatMap(item => item.formats ?? []).map(format => formatMimes[format.toLowerCase()]))
    const allowed = mimeTypes[kind].filter(mime => formats.has(mime))
    result.set(name, { name, label, required: false,
      max_count: name === 'start_frame' || name === 'end_frame' || !counts.length ? 1 : Math.min(...counts),
      max_bytes: (sizes.length ? Math.min(...sizes) : 8) * 1024 * 1024, mime_types: allowed.length ? allowed : mimeTypes[kind],
    })
  }
  return result
}

// New-draft suggestions are not execution evidence. Keep a narrow allowlist of
// fields this editor understands; no upstream default/required or transport
// fields enter the template. An image's response_format is not its file codec.
export function xiaoxiaoDraftParameters(model: UpstreamCatalogModel | undefined, protocol: string | undefined): Omit<CapabilityField, 'label'>[] {
  const evidence = xiaoxiaoParameterEvidence(model)
  const writePaths = new Set((evidence?.endpoints ?? []).filter(e => e.method === 'POST').map(e => e.path))
  const expected = Object.entries(endpointProtocols).find(([, value]) => value === protocol)?.[0]
  const image = protocol === 'openai_images' || protocol === 'openai_image_edit'
  if (!expected || !writePaths.has(expected) || [...writePaths].some(path => path !== expected &&
    !(image && (path === '/v1/images/generations' || path === '/v1/images/edits')))) return []

  const enumNames = image ? ['size', 'quality'] : protocol === 'openai_videos' ? ['resolution', 'aspect_ratio'] : []
  const numericNames = protocol === 'openai_videos' ? ['duration_seconds'] : protocol === 'openai_chat' ? ['temperature', 'max_output_tokens'] : []
  const token = (value: string) => typeof value === 'string' && !!value.trim() && new TextEncoder().encode(value).length <= 160 && !/[\u0000-\u001f\u007f]/.test(value)
  const results: Omit<CapabilityField, 'label'>[] = []
  for (const hint of evidence?.parameters ?? []) {
    const name = hint.name === 'max_tokens' ? 'max_output_tokens' : hint.name
    const base = { name, required: false }
    // Older evidence marked fixed-output image sizes as excluded. They are
    // now editable draft suggestions, not a declaration of execution support.
    if (!(image && name === 'size') && (evidence?.draft_excluded_fields?.includes(hint.name) || evidence?.draft_excluded_fields?.includes(name)) || results.some(field => field.name === name)) continue
    if (hint.type === 'enum' && enumNames.includes(name)) {
      const vals = [...new Set([...(hint.options ?? []), ...(hint.examples ?? [])])]
      if (!vals?.length || vals.length > 30 || new Set(vals).size !== vals.length || !vals.every(token)) continue
      // Only concrete pixel tokens can be used as size suggestions, never aliases such as 2K.
      const options = name === 'size' ? vals.filter(value => /^[1-9]\d{2,3}x[1-9]\d{2,3}$/.test(value)) : vals
      if (options.length) results.push({ ...base, type: 'enum', options })
    } else if (numericNames.includes(name) && hint.type === (name === 'temperature' ? 'number' : 'integer')) {
      const valid = (value?: number) => value !== undefined && Number.isFinite(value) && value >= (name === 'temperature' ? 0 : 1) && value <= 1e9 && (hint.type === 'number' || Number.isInteger(value))
      const { minimum, maximum, step, allowed_values } = hint
      if (allowed_values?.length) {
        if (minimum === undefined && maximum === undefined && step === undefined && allowed_values.length <= 64 &&
          new Set(allowed_values).size === allowed_values.length && allowed_values.every(valid)) results.push({ ...base, type: hint.type, allowed_values: [...allowed_values] })
      } else if (minimum !== undefined && maximum !== undefined && minimum <= maximum && valid(minimum) && valid(maximum) &&
        (step === undefined || step > 0 && valid(step))) results.push({ ...base, type: hint.type, minimum, maximum, ...(step === undefined ? {} : { step }) })
    }
  }
  return results
}

export function xiaoxiaoProtocolChoices(model: UpstreamCatalogModel | undefined, category: UpstreamModelType, saved?: unknown) {
  const valid = (protocol: unknown) => {
    const candidate = pickerRequestInterface(protocol)
    return candidate && (category === 'other' || candidate.type === category) ? [candidate.value] : []
  }
  const exact = new Set((xiaoxiaoParameterEvidence(model)?.endpoints ?? []).flatMap(e => e.method === 'POST'
    ? valid(Object.hasOwn(endpointProtocols, e.path) ? endpointProtocols[e.path] : /^\/v1beta\/models\/[^/]+:generateContent$/.test(e.path) ? 'gemini_generate_content' : undefined)
    : []))
  if (xiaoxiaoVideoContract(model, model?.model_id, 'openai_videos')) exact.add('openai_videos')
  // The backend may supply family/category guesses in advertised_protocols.
  // An actual catalog POST declaration takes precedence over all such hints.
  const inferred = new Set([...(model?.advertised_protocols ?? []), ...(model?.configured_api ?? []).map(route => route.protocol)].flatMap(valid))
  const declared = exact.size ? exact : inferred
  const options = pickerRequestInterfaces.filter(option => category === 'other' || option.type === category || option.value === saved)
  const recommended = options.filter(option => declared.has(option.value))
  // Never choose a material-bearing endpoint without an explicit operator selection.
  const suggested = recommended.length === 1 && recommended[0]?.value !== 'openai_image_edit' ? recommended[0]
    : category === 'image' ? recommended.find(option => option.value === 'openai_images') : undefined
  const categoryDefault = options.find(option => ['openai_chat', 'openai_images', 'openai_videos'].includes(option.value))
  const initial = options.find(option => option.value === saved)?.value ?? suggested?.value ??
    (category !== 'other' && !recommended.length ? categoryDefault?.value : undefined)
  return {
    options: [...recommended, ...options.filter(option => !declared.has(option.value))].map(option => ({ ...option,
       label: exact.has(option.value) ? `${option.label}（目录声明）` : inferred.has(option.value) && !exact.size ? `${option.label}（建议）` : option.label,
    })),
    initial,
  }
}
