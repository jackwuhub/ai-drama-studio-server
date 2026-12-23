<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import type { ApiClient } from '../../api/client'
import type { CapabilityField, CapabilityInput, CapabilityRule, CapabilitySaveStatus, CapabilitySuggestion, CapabilityTemplate, CreateOperatorModelResult, ModelCapability, OperatorModelConfiguration, OperatorModelStatus } from '../../api/model-templates'
import type { UpstreamModelType } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number'
import { withoutTextImageFields } from './text-model-fields'

const props = defineProps<{
  api: Pick<ApiClient, 'capabilityDraft' | 'capabilityPresets' | 'capabilitySuggestion' | 'saveCapabilityDraft'>
  modelId: string; modelType?: UpstreamModelType; snapshotId?: string; importModelId?: string; published?: boolean; embedded?: boolean; publicDescription?: string
  loadConfiguration?: () => Promise<OperatorModelConfiguration>; saveConfiguration?: (template: CapabilityTemplate) => Promise<OperatorModelConfiguration>
  createConfiguration?: (template: CapabilityTemplate) => Promise<CreateOperatorModelResult>; initialProtocol?: string; saveBlocked?: boolean
}>()
const emit = defineEmits<{ busy: [busy: boolean]; saved: [status: CapabilitySaveStatus, description?: string]; created: [result: CreateOperatorModelResult]; cancel: [] }>()
const { modelId, snapshotId } = props
const template = ref<CapabilityTemplate>({ schema_version: 1, model_id: modelId, capabilities: [] })
const version = ref(0), selected = ref(''), busy = ref(false), loaded = ref(false), error = ref(''), success = ref('')
const editorScroll = ref<HTMLElement | null>(null)
const presets = ref<ModelCapability[]>([])
const suggestion = ref<CapabilitySuggestion | null>(null), catalogDefault = ref<CapabilitySuggestion | null>(null)
const suggestionLoading = ref(false), suggestionFailed = ref(false)
const unsaved = ref(false), savedModelType = ref<UpstreamModelType>()
const savedStatus = ref<OperatorModelStatus>()
const creationCommitted = ref(false)
const liveEditing = computed(() => props.loadConfiguration && savedStatus.value ? savedStatus.value === 'published' : props.published || savedStatus.value === 'published')
const modelType = computed(() => savedModelType.value ?? props.modelType ?? catalogDefault.value?.model_type ?? 'other')
const showHistoricalEvidence = computed(() => !!snapshotId && snapshotId !== catalogDefault.value?.snapshot_id)
const catalogEvidence = computed(() => suggestion.value ?? catalogDefault.value)
const modelTypeLabels: Record<UpstreamModelType, string> = { text: '文本模型', image: '图片模型', video: '视频模型', other: '类型待确认' }
const capabilityIds: Record<UpstreamModelType, ModelCapability['id'][]> = {
  text: ['text_chat', 'text_responses', 'text_claude', 'text_gemini'], image: ['image_generation'], video: ['video_generation'], other: [],
}
const capabilityLabels: Partial<Record<ModelCapability['id'], string>> = {
  image_generation: '图片生成', image_edit: '图生图（旧版）', video_generation: '视频生成',
  video_image_to_video: '图生视频（旧版）', video_to_video: '视频生视频（旧版）', video_upscale: '视频超分',
}
const legacyMedia = { image_edit: 'image_generation', video_image_to_video: 'video_generation', video_to_video: 'video_generation' } as const
const imageInputs = ['images', 'start_frame', 'end_frame']
const allowedIds = computed<ModelCapability['id'][]>(() => modelType.value === 'video' && ['火山-超分-720p', '火山-超分-1080p'].includes(props.importModelId ?? modelId)
  ? ['video_upscale'] : capabilityIds[modelType.value] ?? [])
const allowedPresets = computed(() => allowedIds.value.flatMap(id => presets.value.filter(preset => preset.id === id)))
const unrestrictedEditor = computed(() => !!(props.saveConfiguration || props.createConfiguration))
const editorPresets = allowedPresets
const mediaPreset = computed(() => modelType.value === 'image' || modelType.value === 'video' ? allowedPresets.value[0] : undefined)
const enabledCapability = (id: string) => template.value.capabilities.find(c => c.id === id)
const current = computed(() => enabledCapability(selected.value))
const capabilityLabel = (capability: ModelCapability) => capabilityLabels[capability.id] ?? capability.label
const copy = <T,>(value: T): T => JSON.parse(JSON.stringify(value)) as T
const detachedCapabilities = new Map<string, ModelCapability>()
const detachedFields = new Map<string, CapabilityField | CapabilityInput>()

function capabilityModes(capability: ModelCapability) {
  const inputs = capability.inputs ?? []
  const text = capability.parameters.some(field => field.name === 'prompt') && !inputs.some(input => input.required)
  const labels: string[] = []
  if (capability.id === 'image_generation' || capability.id === 'image_edit') {
    const images = inputs.find(input => input.name === 'images')
    if (!images || !images.required && capability.id === 'image_generation') labels.push('文生图')
    if (images) labels.push('图生图')
  } else if (capability.id === 'video_generation') {
    if (text) labels.push('文生视频')
    if (inputs.some(input => imageInputs.includes(input.name))) labels.push('图生视频')
    if (inputs.some(input => input.name === 'videos')) labels.push('视频生视频')
  }
  return labels
}
function editableCapability(c: ModelCapability): ModelCapability {
  return withoutTextImageFields({ ...c, parameters: c.parameters ?? [], inputs: c.inputs ?? [], rules: c.rules ?? [] })
}
function editableTemplate(value: CapabilityTemplate): CapabilityTemplate {
  return { ...value, capabilities: (value.capabilities ?? []).map(editableCapability) }
}
watch(() => template.value.capabilities, () => {
  if (!loaded.value) return
  unsaved.value = true; success.value = ''
}, { deep: true, flush: 'sync' })
watch(busy, value => emit('busy', value), { flush: 'sync' })

const promptOption = ['prompt', '提示词', 'text'] as const
const mediaParameterOptions = [
  promptOption, ['duration_seconds', '时长（秒）', 'integer'], ['resolution', '分辨率', 'enum'], ['aspect_ratio', '画面比例', 'enum'],
  ['size', '尺寸', 'enum'], ['count', '生成数量', 'integer'], ['quality', '质量', 'enum'], ['output_format', '输出格式', 'enum'],
  ['fps', '帧率', 'integer'], ['moderation', '内容审核', 'enum'],
] as const
const textParameterOptions = [promptOption, ['max_output_tokens', '最大输出 Token 数', 'integer'], ['temperature', '采样温度', 'number']] as const
const inputLabels: Record<string, string> = { images: '参考图片', videos: '源视频', audios: '参考音频（audios）', audio_reference: '参考音频（audio_reference）', start_frame: '首帧', end_frame: '尾帧' }
const textAdapters = { text_chat: 'openai_chat', text_responses: 'openai_responses', text_claude: 'claude_messages', text_gemini: 'gemini_text' } as const
function allowedInputNames(id?: ModelCapability['id']): string[] {
  switch (id) {
    case 'image_generation': case 'image_edit': return ['images']
    case 'video_generation': return [...imageInputs, 'videos', 'audios', 'audio_reference']
    case 'video_image_to_video': return imageInputs
    case 'video_to_video': case 'video_upscale': return ['videos']
    default: return []
  }
}
function adapterValues(id: ModelCapability['id']): ModelCapability['adapter'][] {
  if (Object.hasOwn(textAdapters, id)) return [textAdapters[id as keyof typeof textAdapters]]
  if (id === 'image_generation' || id === 'image_edit') return ['openai_image', 'gemini_image']
  if (id.startsWith('video_')) return ['aicost_video']
  return []
}
function supportsMediaTransport(capability: ModelCapability) {
  return capability.inputs.some(input => allowedInputNames(capability.id).includes(input.name)) && (
    ['image_generation', 'image_edit'].includes(capability.id) && capability.adapter === 'openai_image' ||
    capability.id.startsWith('video_') && capability.id !== 'video_upscale' && capability.adapter === 'aicost_video'
  )
}
const mediaTransportOptions = [{ value: 'multipart', label: '文件上传（默认）' }, { value: 'url', label: '临时 HTTPS 链接' }]
function setMediaTransport(value: ModelCapability['media_input_transport']) {
  const c = current.value
  if (busy.value || !c || !supportsMediaTransport(c)) return
  if (value === 'url') c.media_input_transport = value
  else delete c.media_input_transport
}
function setAdapter(adapter: ModelCapability['adapter']) {
  const c = current.value
  if (busy.value || (props.saveConfiguration && !props.createConfiguration) || !c || !adapterValues(c.id).includes(adapter)) return
  c.adapter = adapter
  if (!supportsMediaTransport(c)) delete c.media_input_transport
}
function capabilityIssues(capability: ModelCapability): string[] {
  const issues: string[] = []
  if (Object.hasOwn(legacyMedia, capability.id)) {
    issues.push('此旧版能力不能保存。请将需要保留的字段移到统一配置，再移除此项。')
  } else if (!allowedIds.value.includes(capability.id)) issues.push('此能力不适用于当前模型，请手动移除。')
  if (!adapterValues(capability.id).includes(capability.adapter)) issues.push('请选择有效的请求适配器。')
  const inputs = capability.inputs ?? []
  const invalidInputs = inputs.filter(input => !allowedInputNames(capability.id).includes(input.name))
  if (invalidInputs.length) issues.push(`请手动删除不适用的素材：${invalidInputs.map(input => input.label || input.name).join('、')}。`)
  if (capability.id === 'video_upscale' && !inputs.some(input => input.name === 'videos' && input.required && input.max_count === 1)) issues.push('视频超分必须配置一个必填源视频。')
  return issues
}
const invalidCapabilities = computed(() => template.value.capabilities.filter(c => capabilityIssues(c).length))
const incompatibleCapabilities = computed(() => template.value.capabilities.filter(c => !allowedIds.value.includes(c.id)))
const currentIssues = computed(() => current.value ? capabilityIssues(current.value) : [])
const eligibleDefaults = computed(() => (catalogDefault.value?.capabilities ?? []).map(c => editableCapability(c)).filter(c => !capabilityIssues(c).length))
const adapterLabels: Record<ModelCapability['adapter'], string> = {
  openai_chat: 'OpenAI Chat Completions', openai_responses: 'OpenAI Responses', claude_messages: 'Claude Messages', gemini_text: 'Gemini 文本',
  openai_image: 'OpenAI 图片', gemini_image: 'Gemini 图片', aicost_video: 'AICost 视频',
}
const adapterOptions = computed(() => current.value ? adapterValues(current.value.id).map(value => ({ value, label: adapterLabels[value] })) : [])
const routes = computed<{ path: string; condition?: string }[]>(() => {
  const c = current.value
  if (!c || !adapterOptions.value.some(({ value }) => value === c.adapter)) return []
  switch (c.adapter) {
    case 'openai_chat': return [{ path: '/v1/chat/completions' }]
    case 'openai_responses': return [{ path: '/v1/responses' }]
    case 'claude_messages': return [{ path: '/v1/messages' }]
    case 'gemini_text': case 'gemini_image': return [{ path: `/v1beta/models/${encodeURIComponent(modelId)}:generateContent` }]
    case 'aicost_video': return [{ path: '/v1/videos' }]
    case 'openai_image': {
      const images = c.inputs.find(input => input.name === 'images')
      const edits = '/v1/images/edits', generations = '/v1/images/generations'
      if (images && (c.id === 'image_edit' || images.required)) return [{ path: edits }]
      if (!images) return [{ path: generations }]
      return [{ path: generations, condition: '未上传参考图片' }, { path: edits, condition: '上传参考图片' }]
    }
  }
})
const bindingStatuses: Record<string, string> = { verified: '实测记录', declared: '目录声明', documented: '文档记录', family_documented: '系列文档', candidate: '待核对' }
const issueLabels: Record<string, string> = {
  catalog_model_missing: '所选快照没有此模型', no_request_binding: '目录中没有可参考的请求协议',
  binding_requires_review: '协议需人工核对', unknown_endpoint: '未识别的上游路由',
  missing_endpoint_mapping: '缺少上游路由映射', endpoint_mapping_changed: '上游路由映射与已知协议不同',
  video_endpoint_override_requires_review: '视频路由需人工核对', media_protocol_conflict: '媒体类型与声明协议冲突',
  image_protocol_requires_review: '图片协议需人工核对', invalid_model_fields: '目录模型字段无法解析',
  video_resolution_verification_failed: '上游未接受此分辨率，尚未确认可用规格',
}
const hintLabels: Record<string, string> = { duration: '时长', resolution: '分辨率', aspect_ratio: '比例', reference_images: '参考图片', reference_audios: '参考音频', reference_videos: '参考视频' }
function issueLabel(issue: string) {
  const index = issue.indexOf(':')
  if (index < 0) return issueLabels[issue] ?? issue
  const label = issueLabels[issue.slice(0, index)]
  return label ? `${label}：${issue.slice(index + 1)}` : issue
}

async function run(action: () => Promise<void>) {
  if (busy.value) return
  busy.value = true; error.value = ''; success.value = ''
  try { await action() } catch (e) { error.value = e instanceof Error ? e.message : '操作失败' }
  finally { busy.value = false }
}
function emptyCapability(preset: ModelCapability) {
  // A new video setup includes the preset upload; an image model only gets
  // its initial reference slot from model-specific catalog evidence.
  const upscale = preset.id === 'video_upscale'
  return editableCapability({ ...copy(preset), parameters: upscale ? copy(preset.parameters ?? []) : [], inputs: upscale || preset.id === 'video_generation' ? copy(preset.inputs ?? []) : [], rules: [], field_order: undefined })
}
function selectInitial(addMediaPreset = true) {
  const preset = mediaPreset.value
  if (addMediaPreset && preset && !enabledCapability(preset.id)) template.value.capabilities.unshift(emptyCapability(preset))
  selected.value = (preset && enabledCapability(preset.id) ? preset.id : template.value.capabilities[0]?.id) ?? ''
}
function seedNewProtocol() {
  let id = ({ openai_chat: 'text_chat', openai_responses: 'text_responses', anthropic_messages: 'text_claude',
    gemini_generate_content: 'text_gemini', openai_images: 'image_generation', openai_image_edit: 'image_generation', openai_videos: 'video_generation' } as Record<string, ModelCapability['id']>)[props.initialProtocol ?? '']
  if (id === 'video_generation' && allowedIds.value.includes('video_upscale')) id = 'video_upscale'
  const preset = allowedPresets.value.find(choice => choice.id === id)
  if (!preset) return
  const existing = enabledCapability(id)
  const suggestion = eligibleDefaults.value.find(c => c.id === id && c.adapter === preset.adapter)
  const capability = editableCapability(copy(existing ?? suggestion ?? preset))
  if (id === 'image_generation') capability.adapter = 'openai_image'
  if (props.initialProtocol === 'openai_image_edit') {
    const images = capability.inputs.find(input => input.name === 'images')
    if (images) images.required = true
    else capability.inputs.unshift({ name: 'images', label: '参考图片', required: true, max_count: 1, max_bytes: 8 * 1024 * 1024, mime_types: ['image/jpeg', 'image/png', 'image/webp'] })
  }
  if (existing) template.value.capabilities = template.value.capabilities.map(c => c === existing ? capability : c)
  else template.value.capabilities.unshift(capability)
  selected.value = id
}
async function loadSuggestion() {
  if (!snapshotId || suggestionLoading.value) return
  suggestionLoading.value = true; suggestionFailed.value = false
  try {
    const result = await props.api.capabilitySuggestion(props.importModelId ?? modelId, snapshotId)
    if (result.snapshot_id !== snapshotId || !Array.isArray(result.capabilities)) throw new Error('Invalid snapshot suggestion')
    suggestion.value = result
    if (props.loadConfiguration || props.createConfiguration) catalogDefault.value = result
  } catch { suggestionFailed.value = true }
  finally { suggestionLoading.value = false }
}
onMounted(() => {
  void run(async () => {
    if (props.loadConfiguration || props.createConfiguration) {
      const [initial, choices] = await Promise.all([props.loadConfiguration?.(), props.api.capabilityPresets()])
      presets.value = choices.items
      if (initial) {
        template.value = editableTemplate(copy(initial.template))
        savedStatus.value = initial.status
        savedModelType.value = props.createConfiguration ? props.modelType : initial.model_type
      } else {
        savedModelType.value = props.modelType
      }
      const canSeed = !initial
      if (snapshotId && canSeed) {
        await loadSuggestion()
        if (!props.initialProtocol && !template.value.capabilities.length && eligibleDefaults.value.length) {
          template.value = editableTemplate({ ...template.value, capabilities: copy(eligibleDefaults.value) })
        }
      } else if (snapshotId) {
        // Existing current configurations do not depend on catalog availability.
        void loadSuggestion()
      }
      if (props.createConfiguration && props.initialProtocol) seedNewProtocol()
      // An empty existing media template should open its form directly, without
      // applying catalog defaults or changing any stored fields on open.
      if (initial && !template.value.capabilities.length && mediaPreset.value) {
        const preset = mediaPreset.value
        const capability = emptyCapability(preset)
        if (preset.id !== 'video_upscale') capability.inputs = []
        template.value.capabilities.push(capability)
      }
      if (!selected.value) selectInitial(canSeed)
      loaded.value = true
      return
    }
    const [initial, choices] = await Promise.all([props.api.capabilityDraft(modelId), props.api.capabilityPresets()])
    template.value = editableTemplate(copy(initial.template))
    savedStatus.value = initial.status
    savedModelType.value = initial.model_type
    version.value = initial.version; presets.value = choices.items
    catalogDefault.value = initial.catalog_default ?? null
    if (props.importModelId && snapshotId) {
      await loadSuggestion()
      if (suggestion.value) {
        catalogDefault.value = suggestion.value
        if (initial.version === 0 && eligibleDefaults.value.length) {
          template.value = editableTemplate({ ...template.value, capabilities: copy(eligibleDefaults.value) })
        }
      }
    }
    selectInitial()
    loaded.value = true
  })
})
function selectProtocol(id: string) {
  if (busy.value || !loaded.value || modelType.value !== 'text') return
  const preset = editorPresets.value.find(p => p.id === id)
  if (!preset) return
  if (props.saveConfiguration && !props.createConfiguration && !enabledCapability(id)) return
  if (!enabledCapability(id)) {
    const previous = detachedCapabilities.get(id)
    const catalog = props.createConfiguration ? eligibleDefaults.value.find(c => c.id === id) : undefined
    template.value.capabilities.push(previous ? copy(previous) : catalog ? editableCapability(copy(catalog)) : emptyCapability(preset))
  }
  selected.value = id
}
function removeCapability(id: string) {
  const c = enabledCapability(id)
  if (busy.value || !loaded.value || (props.saveConfiguration && !props.createConfiguration) || !c || id === mediaPreset.value?.id) return
  detachedCapabilities.set(id, copy(c))
  template.value.capabilities = template.value.capabilities.filter(c => c.id !== id)
  if (selected.value === id) selected.value = mediaPreset.value?.id ?? template.value.capabilities[0]?.id ?? ''
}

function availableParameters(c: ModelCapability) {
  if (c.id.startsWith('text_')) return textParameterOptions.filter(([name]) => !(name === 'temperature' && c.id === 'text_responses'))
  const available = c.id === 'video_upscale' ? ['resolution', 'fps']
    : c.id.startsWith('video_') ? ['prompt', 'duration_seconds', 'resolution', 'aspect_ratio', 'size']
    : c.adapter === 'gemini_image' ? ['prompt', 'size', 'resolution', 'aspect_ratio', 'count']
    : ['prompt', 'size', 'quality', 'output_format', 'moderation', 'count']
  return mediaParameterOptions.filter(([name]) => available.includes(name))
}
type FieldRow = { name: string; field: CapabilityField; input?: undefined } | { name: string; input: CapabilityInput; field?: undefined }
type Capsule = { name: string; label: string; kind: 'parameter' | 'input' }
function orderedRows(c: ModelCapability): FieldRow[] {
  const rows: FieldRow[] = [...c.parameters.map(field => ({ name: field.name, field })), ...c.inputs.map(input => ({ name: input.name, input }))]
  if (!c.field_order?.length) return rows
  const byName = new Map(rows.map(row => [row.name, row]))
  const result: FieldRow[] = []
  for (const name of c.field_order) {
    const row = byName.get(name)
    if (row) { result.push(row); byName.delete(name) }
  }
  return [...result, ...byName.values()]
}
const fieldRows = computed(() => current.value ? orderedRows(current.value) : [])
const capsules = computed<Capsule[]>(() => {
  const c = current.value
  if (!c || !allowedIds.value.includes(c.id)) return []
  const present = new Set(fieldRows.value.map(row => row.name))
  return [
    ...availableParameters(c).map(([name, label]) => ({ name, label, kind: 'parameter' as const })),
    ...allowedInputNames(c.id).map(name => ({ name, label: inputLabels[name] ?? name, kind: 'input' as const })),
  ].filter(item => !present.has(item.name))
})
const activeInput = (name: string) => current.value?.inputs.find(input => input.name === name)
const activeField = (name: string) => current.value?.parameters.find(field => field.name === name)
const lockedField = (name: string) => !unrestrictedEditor.value && (current.value?.id === 'video_upscale' && name === 'videos' || current.value?.rules.some(rule => rule.fields.includes(name)))
const fileCountLimit = (name: string) => !unrestrictedEditor.value && (current.value?.id === 'video_upscale' && name === 'videos' || name === 'start_frame' || name === 'end_frame') ? 1 : 100
const optionEntry = ref<Record<string, string>>({})
const optionErrors = ref<Record<string, string>>({})
const announcement = ref('')
function addField(name: string) {
  const c = current.value
  const capsule = capsules.value.find(item => item.name === name)
  if (!c || busy.value || !capsule) return
  const order = orderedRows(c).map(row => row.name)
  const preset = allowedPresets.value.find(p => p.id === c.id)
  const defaults = props.createConfiguration ? eligibleDefaults.value.find(p => p.id === c.id) : undefined
  const previous = detachedFields.get(`${c.id}:${name}`)
  if (capsule.kind === 'input') {
    const base = defaults?.inputs.find(i => i.name === name) ?? preset?.inputs.find(i => i.name === name)
    const required = c.id === 'video_upscale'
    c.inputs.push(previous && 'mime_types' in previous ? copy(previous) : base ? { ...copy(base), required } : {
      name, label: capsule.label, required, max_count: 1, max_bytes: c.id.startsWith('image_') ? 764 * 1024 : 8 * 1024 * 1024,
      mime_types: name === 'videos' ? ['video/mp4'] : ['audios', 'audio_reference'].includes(name) ? ['audio/wav', 'audio/mpeg'] : ['image/png', 'image/jpeg'],
    })
  } else {
    const option = availableParameters(c).find(([field]) => field === name)
    if (!option) return
    const base = defaults?.parameters.find(f => f.name === name) ?? preset?.parameters.find(f => f.name === name)
    c.parameters.push(previous && 'type' in previous ? copy(previous) : base ? { ...copy(base), required: false } : {
      name, label: capsule.label, type: option[2], required: false,
      ...(name === 'moderation' ? { options: ['auto'], default: 'auto' } : option[2] === 'enum' ? { options: [] } : {}),
    })
  }
  order.push(name)
  c.field_order = order
  announcement.value = `已添加${capsule.label}`
  error.value = ''; success.value = ''
}
function removeField(name: string) {
  const c = current.value, field = activeInput(name) ?? activeField(name)
  if (!c || !field || busy.value || lockedField(name)) return
  detachedFields.set(`${c.id}:${name}`, copy(field))
  c.parameters = c.parameters.filter(field => field.name !== name)
  c.inputs = c.inputs.filter(input => input.name !== name)
  c.rules = c.rules.filter(rule => !rule.fields.includes(name))
  c.field_order = orderedRows(c).map(row => row.name)
  if (!supportsMediaTransport(c)) delete c.media_input_transport
  delete optionEntry.value[name]; delete optionErrors.value[name]
  announcement.value = `已移除${field.label}`
  error.value = ''; success.value = ''
}
watch(selected, () => {
  optionEntry.value = {}; optionErrors.value = {}
  if (editorScroll.value) editorScroll.value.scrollTop = 0
}, { flush: 'post' })

const migrationDestination = computed(() => {
  const c = current.value
  if (!c || !Object.hasOwn(legacyMedia, c.id)) return undefined
  const destination = legacyMedia[c.id as keyof typeof legacyMedia]
  return allowedIds.value.includes(destination) ? enabledCapability(destination) : undefined
})
function copyLegacyFields() {
  const from = current.value, to = migrationDestination.value
  if (!from || !to || busy.value) return
  const prior = orderedRows(to).map(row => row.name)
  const allowed = new Set<string>([...availableParameters(to).map(([name]) => name), ...allowedInputNames(to.id)])
  for (const row of orderedRows(from)) {
    if (prior.includes(row.name) || !allowed.has(row.name)) continue
    if (row.field) to.parameters.push(copy(row.field))
    else to.inputs.push(copy(row.input))
    prior.push(row.name)
  }
  to.field_order = prior
  announcement.value = '已复制缺少的字段；原配置仍保留，请核对组合规则和上传方式。'
  selected.value = to.id
}

const numeric = (field: CapabilityField) => field.type === 'number' || field.type === 'integer'
function choices(field: CapabilityField): Array<string | number> { return field.type === 'enum' ? field.options ?? [] : numeric(field) ? field.allowed_values ?? [] : [] }
function addOption(field: CapabilityField, keepDefault = false) {
  if (busy.value) return
  const text = optionEntry.value[field.name]?.trim()
  if (!text) { optionErrors.value[field.name] = '请输入选项值。'; return }
  const value = numeric(field) ? Number(text) : text
  if (typeof value === 'number' && (!Number.isFinite(value) || field.type === 'integer' && !Number.isInteger(value))) {
    optionErrors.value[field.name] = field.type === 'integer' ? '请输入有效整数。' : '请输入有效数值。'; return
  }
  if (choices(field).includes(value)) { optionErrors.value[field.name] = '此选项已存在。'; return }
  if (keepDefault && typeof value === 'number' && typeof field.default === 'number' && field.default !== value && !choices(field).length) {
    field.allowed_values = [field.default]
  }
  if (typeof value === 'number') (field.allowed_values ??= []).push(value)
  else if (field.type === 'enum') (field.options ??= []).push(value)
  else return
  if (field.default !== undefined && (typeof field.default === 'boolean' || !choices(field).includes(field.default))) delete field.default
  delete optionEntry.value[field.name]; delete optionErrors.value[field.name]
}
function removeOption(field: CapabilityField, value: string | number) {
  if (busy.value) return
  if (field.type === 'enum') field.options = field.options?.filter(option => option !== value)
  else if (numeric(field)) field.allowed_values = field.allowed_values?.filter(option => option !== value)
  if (field.default === value) delete field.default
  if (current.value && typeof value === 'string') {
    for (const rule of current.value.rules) {
      const index = rule.fields.indexOf(field.name)
      if (rule.type === 'allowed_pairs' && index !== -1) rule.pairs = rule.pairs?.filter(pair => pair[index] !== value)
    }
  }
  delete optionErrors.value[field.name]
}
function ruleTypeChanged(rule: CapabilityRule) {
  if (rule.type === 'allowed_pairs') rule.pairs = []
  else delete rule.pairs
}
const fieldOptions = computed(() => fieldRows.value.map(row => ({ value: row.name, label: (row.field ?? row.input).label })))
function optionsFor(name: string) {
  const field = activeField(name)
  if (field?.name === 'duration_seconds' && field.type === 'integer') {
    if (field.allowed_values?.length) return field.allowed_values.map(value => ({ value: String(value), label: `${value} 秒` }))
    return Array.from({ length: 11 }, (_, i) => i + 5).filter(value => value >= (field.minimum ?? 5) && value <= (field.maximum ?? 15) &&
      (!field.step || (value - (field.minimum ?? 0)) % field.step === 0) && (!field.allowed_values?.length || field.allowed_values.includes(value)))
      .map(value => ({ value: String(value), label: `${value} 秒` }))
  }
  return field?.options?.map(value => ({ value, label: value })) ?? []
}
const commonInputs = computed(() => [...new Set([
  ...['images', 'videos', 'audios', 'audio_reference'].filter(name => allowedInputNames(current.value?.id).includes(name)),
  ...(current.value?.inputs.map(input => input.name) ?? []),
])])
const commonParameters = computed(() => {
  const c = current.value
  if (!c) return []
  const rows = new Map<string, { name: string; label: string; field: CapabilityField | undefined }>()
  for (const [name, label] of availableParameters(c)) {
    if (['prompt', 'duration_seconds', 'aspect_ratio', 'size', 'resolution', 'fps', 'max_output_tokens', 'temperature'].includes(name)) {
      rows.set(name, { name, label, field: activeField(name) })
    }
  }
  for (const field of c.parameters) {
    if (!rows.has(field.name)) rows.set(field.name, { name: field.name, label: field.label, field })
  }
  return [...rows.values()]
})
function commonToggle(name: string, checked: boolean) {
  if (checked) addField(name)
  else removeField(name)
}
function setCommonFileCount(name: string, value: number | string | null) {
  const input = activeInput(name)
  const count = Number(value)
  if (!busy.value && input && Number.isInteger(count) && count >= 1 && count <= fileCountLimit(name)) input.max_count = count
}
function addCommonOption(field: CapabilityField) {
  if (busy.value) return
  const text = optionEntry.value[field.name]?.trim()
  if (field.type === 'text' && text && ['aspect_ratio', 'resolution', 'size'].includes(field.name)) {
    // A catalog hint may start as free text. Entering an option explicitly
    // makes it a choice field, without losing a configured default.
    field.type = 'enum'
    field.options = typeof field.default === 'string' && field.default !== text ? [field.default] : []
  }
  addOption(field, true)
}
const commonChoiceField = (field: CapabilityField) => field.type === 'enum' || numeric(field) ||
  field.type === 'text' && ['aspect_ratio', 'resolution', 'size'].includes(field.name)
const standardChoices: Record<string, (string | number)[]> = {
  size: ['1024x1024', '1920x1080', '1080x1920', '2048x2048'],
  resolution: ['720p', '1080p', '1K', '2K'],
  duration_seconds: [5, 10, 15, 20, 25, 30],
  fps: [30, 60],
}
function commonSuggestions(field: CapabilityField) {
  return (standardChoices[field.name] ?? []).filter(value => {
    if (choices(field).includes(value)) return false
    if (typeof value === 'string') return !numeric(field)
    if (!numeric(field) || value < (field.minimum ?? -Infinity) || value > (field.maximum ?? Infinity)) return false
    if (!field.step) return true
    const steps = (value - (field.minimum ?? 0)) / field.step
    return Math.abs(steps - Math.round(steps)) < 1e-8
  })
}
function officialSource(value: string) {
  try {
    const url = new URL(value)
    if (url.protocol === 'https:' && !url.username && !url.password && !url.port &&
        ['www.aicost.me', 'api-docs.deepseek.com', 'docs.bigmodel.cn', 'platform.kimi.com', 'docs.volcengine.com'].includes(url.hostname)) return url.href
  } catch { /* malformed source stays plain text */ }
  return undefined
}
function choiceLabel(name: string, value: string | number) {
  if (typeof value !== 'number') return value
  return name === 'fps' ? `${value} fps` : name === 'duration_seconds' ? `${value} 秒` : String(value)
}
function addSuggestion(field: CapabilityField, value: string | number) {
  optionEntry.value[field.name] = String(value)
  addCommonOption(field)
}
async function save() {
  if (!canSave.value) return
  let created: CreateOperatorModelResult | undefined
  await run(async () => {
    if (props.createConfiguration) {
      created = await props.createConfiguration({ ...copy(template.value), model_id: '' })
      creationCommitted.value = true
      unsaved.value = false
      success.value = '模型配置已保存，模型尚未上架。'
      return
    }
    if (props.saveConfiguration) {
      const saved = await props.saveConfiguration(copy(template.value))
      template.value = editableTemplate(saved.template)
      savedStatus.value = saved.status
      savedModelType.value = saved.model_type
      unsaved.value = false
      success.value = saved.status === 'published' && modelType.value === 'image' ? '配置已保存，模型保持上架。新请求使用本次保存的图片接口。' : '配置已保存。'
      emit('saved', saved.status === 'published' ? 'published' : 'draft', saved.public_description)
      return
    }
    const args = [modelId, version.value, template.value, liveEditing.value ? 'published' : 'draft'] as const
    const saved = props.publicDescription === undefined ? await props.api.saveCapabilityDraft(...args) : await props.api.saveCapabilityDraft(...args, props.publicDescription)
    template.value = editableTemplate(saved.template); version.value = saved.version
    savedStatus.value = saved.status
    if (saved.model_type) savedModelType.value = saved.model_type
    unsaved.value = false
    success.value = saved.status === 'published' ? '模板已保存，模型保持上架。兼容的配置会用于新请求。' : '配置已保存。'
    if (saved.public_description === undefined) emit('saved', saved.status)
    else emit('saved', saved.status, saved.public_description)
  })
  if (created) emit('created', created)
}
const validTemplate = computed(() => loaded.value && !busy.value && !invalidCapabilities.value.length)
const canSave = computed(() => (props.createConfiguration ? loaded.value && !busy.value && !incompatibleCapabilities.value.length : props.saveConfiguration ? loaded.value && !busy.value : validTemplate.value) && !props.saveBlocked && !creationCommitted.value)
const canTest = computed(() => validTemplate.value && !props.createConfiguration && template.value.capabilities.length > 0)
function currentTestTemplate() { return canTest.value ? copy(template.value) : undefined }
defineExpose({ save, canSave, canTest, currentTestTemplate, error, success })
</script>

<template>
  <a-config-provider component-size="small">
  <div class="capability-workspace">
    <a-alert v-if="liveEditing && modelType === 'image'" class="live-save-notice" type="info" show-icon
      message="此模型已上架。保存后自动按参考图片设置启用文生图或图生图接口，无需下架。" />
    <a-alert v-else-if="liveEditing" class="live-save-notice" type="warning" show-icon
      message="此模型已上架。可直接保存不改变请求接口的配置；更换接口请先下架，再从添加模型重新配置。" />
    <div ref="editorScroll" class="editor-scroll" aria-label="模型配置内容" role="region" tabindex="0">
    <header class="model-context">
      <a-tag color="blue">{{ modelTypeLabels[modelType] }}</a-tag>
      <a-tag v-if="unsaved" color="orange">有未保存的修改</a-tag>
      <div v-if="current && capabilityModes(current).length" class="mode-chips" aria-label="当前配置支持的生成模式">
        <a-tag v-for="mode in capabilityModes(current)" :key="mode">{{ mode }}</a-tag>
      </div>
    </header>
    <slot name="introduction" />
    <div v-if="loaded && (modelType === 'text' || incompatibleCapabilities.length)" class="protocol-bar">
      <div v-if="modelType === 'text'" class="protocol-list" aria-label="文本协议">
        <strong>文本协议</strong>
        <a-button v-for="preset in editorPresets" :key="preset.id" size="small" :type="selected === preset.id ? 'primary' : 'default'"
          :aria-pressed="selected === preset.id" :disabled="busy || (!!saveConfiguration && !createConfiguration && !enabledCapability(preset.id))" @click="selectProtocol(preset.id)">
          {{ adapterLabels[preset.adapter] }} <template v-if="!enabledCapability(preset.id)">＋</template>
        </a-button>
        <a-button v-if="current && allowedIds.includes(current.id) && (!saveConfiguration || createConfiguration)" danger type="link" size="small" :disabled="busy" @click="removeCapability(current.id)">移除此协议</a-button>
      </div>
      <details v-if="incompatibleCapabilities.some(item => !editorPresets.some(preset => preset.id === item.id))" class="advanced-warning">
        <summary>有 {{ formatBusinessNumber(incompatibleCapabilities.length) }} 项历史配置需要核对</summary>
        <div class="protocol-list">
          <a-button v-if="mediaPreset" size="small" :disabled="busy" @click="selected = mediaPreset.id">返回{{ capabilityLabel(mediaPreset) }}</a-button>
          <a-button v-for="old in incompatibleCapabilities" :key="old.id" size="small" :aria-pressed="selected === old.id" :disabled="busy" @click="selected = old.id">{{ capabilityLabel(old) }}</a-button>
        </div>
      </details>
    </div>
    <section class="common-config" aria-label="常用配置">
      <h2 class="pane-heading">常用配置</h2>
      <p v-if="!loaded" class="muted" role="status">{{ busy ? '正在加载配置…' : '配置未加载' }}</p>
      <template v-else-if="!current">
        <a-empty :description="modelType === 'text' ? '选择文本协议后配置参数' : '当前模型暂无可配置字段'" />
      </template>
      <template v-else>
          <a-alert v-if="(!unrestrictedEditor || !allowedIds.includes(current.id)) && currentIssues.length" class="capability-issues" type="warning" show-icon message="配置需要调整">
            <template #description>
              <ul><li v-for="issue in currentIssues" :key="issue">{{ issue }}</li></ul>
              <div v-if="!allowedIds.includes(current.id)" class="protocol-list">
                <a-button v-if="migrationDestination" size="small" :disabled="busy" @click="copyLegacyFields">复制缺少的字段</a-button>
                <a-popconfirm title="移除这项历史配置？" ok-text="移除" cancel-text="取消" @confirm="removeCapability(current.id)">
                  <a-button size="small" danger :disabled="busy">移除历史配置</a-button>
                </a-popconfirm>
              </div>
            </template>
          </a-alert>
        <section v-if="commonInputs.length" class="common-section" aria-label="上传素材">
          <h3 class="pane-heading">上传素材</h3>
          <div v-for="name in commonInputs" :key="name" class="common-row">
            <strong>{{ activeInput(name)?.label ?? inputLabels[name] }}</strong>
            <template v-for="input in [activeInput(name)]" :key="name">
              <a-switch :checked="!!input" :aria-label="`启用${inputLabels[name]}`" :disabled="busy || lockedField(name)" @change="(checked: boolean) => commonToggle(name, checked)" />
              <div v-if="input" class="common-controls">
                 <a-select v-if="current.id === 'image_generation' && name === 'images'"
                   :value="input.required ? 'required' : 'optional'" aria-label="参考图片必填设置" :disabled="busy"
                   :options="[{ value: 'optional', label: '选填' }, { value: 'required', label: '必填' }]"
                   @change="(value: string) => input.required = value === 'required'" />
                 <span v-else class="muted">{{ input.required ? '必填' : '选填' }} ·</span>
                 <span class="muted">最多</span>
                <a-input-number :value="input.max_count" :aria-label="`${inputLabels[name]}最多数量`" :min="1" :max="fileCountLimit(name)" :precision="0" :disabled="busy" @change="(value: number | string | null) => setCommonFileCount(name, value)" />
                <span class="muted">{{ name === 'images' ? '张' : '段' }}</span>
              </div>
            </template>
          </div>
        </section>
        <section v-if="commonParameters.length" class="common-section" aria-label="生成参数">
          <h3 class="pane-heading">生成参数</h3>
          <div v-for="{ name, label, field } in commonParameters" :key="name" class="common-row">
            <strong>{{ field?.label ?? label }}</strong>
            <a-switch :checked="!!field" :aria-label="`启用${label}`" :disabled="busy || lockedField(name)" @change="(checked: boolean) => commonToggle(name, checked)" />
            <div v-if="field" class="common-controls">
              <span class="muted">{{ field.required ? '必填' : '选填' }}</span>
              <template v-if="commonChoiceField(field)">
                <div v-if="choices(field).length" class="common-options">
                  <a-tag v-for="option in choices(field)" :key="option" :closable="!busy" @close.prevent="removeOption(field, option)">{{ choiceLabel(name, option) }}</a-tag>
                </div>
                <a-input v-model:value="optionEntry[name]" class="common-option-input" :aria-label="`${label}的新选项`" :disabled="busy" placeholder="输入选项" @press-enter.prevent="addCommonOption(field)" />
                <a-button :disabled="busy" @click="addCommonOption(field)">添加</a-button>
                <a-select v-if="choices(field).length" class="common-default" :value="field.default as string | number | undefined" :aria-label="`${label}默认值`" :disabled="busy" allow-clear placeholder="默认值" :options="choices(field).map(value => ({ value, label: choiceLabel(name, value) }))" @change="(value: string | number | undefined) => field.default = value" />
                <a-input-number v-else-if="numeric(field)" class="common-default" :value="field.default as number | undefined" :aria-label="`${label}默认值`" :min="field.minimum" :max="field.maximum" :step="field.step ?? 1" :precision="field.type === 'integer' ? 0 : undefined" :disabled="busy" placeholder="默认值" @change="(value: number | string | null) => field.default = value === null ? undefined : Number(value)" />
                <div v-if="commonSuggestions(field).length" class="common-suggestions" :aria-label="`${label}常用选项`">
                  <span class="muted">常用：</span>
                  <a-button v-for="value in commonSuggestions(field)" :key="value" size="small" :disabled="busy" @click="addSuggestion(field, value)">＋ {{ choiceLabel(name, value) }}</a-button>
                   <small class="muted">仅供填写参考</small>
                </div>
                <span v-if="optionErrors[name]" class="inline-warning" role="status">{{ optionErrors[name] }}</span>
              </template>
            </div>
          </div>
        </section>
           <details v-if="!current.id.startsWith('text_')" class="advanced-setting advanced-pane">
            <summary>高级设置 <small v-if="current.rules.length">· {{ formatBusinessNumber(current.rules.length) }} 条组合规则</small></summary>
            <a-form layout="vertical" :disabled="busy">
              <div class="settings-grid">
                <a-form-item label="配置名称"><a-input v-model:value="current.label" /></a-form-item>
                <a-form-item label="请求适配器"><a-select :value="current.adapter" :options="adapterOptions" :disabled="!!saveConfiguration && !createConfiguration" @change="setAdapter" /></a-form-item>
                <a-form-item v-if="supportsMediaTransport(current)" label="发送给上游的素材方式">
                  <a-select :value="current.media_input_transport ?? 'multipart'" :options="mediaTransportOptions" @change="setMediaTransport" />
                </a-form-item>
              </div>
                <p v-if="current.id === 'video_upscale'" class="muted">视频超分固定使用临时 HTTPS 链接。</p>
              <p v-else-if="current.media_input_transport === 'url'" class="muted">需要服务端配置公网 HTTPS 临时素材托管。</p>
              <p v-for="route in routes" :key="route.path" class="route-note">POST <code>{{ route.path }}</code><template v-if="route.condition">（{{ route.condition }}）</template></p>
               <h3 v-if="current.rules.length" class="pane-heading">已有组合规则</h3>
              <a-space v-for="(rule, index) in current.rules" :key="index" class="rule-row" wrap>
                <a-select v-model:value="rule.fields[0]" :options="fieldOptions" style="width:140px" placeholder="字段" />
                <a-select v-model:value="rule.type" :options="[{ value:'requires',label:'需要同时提供' },{ value:'exclusive',label:'不能同时提供' },{ value:'allowed_pairs',label:'仅允许以下组合' }]" style="width:150px" @change="ruleTypeChanged(rule)" />
                <a-select v-model:value="rule.fields[1]" :options="fieldOptions" style="width:140px" placeholder="字段" />
                <a-button danger type="text" @click="current.rules.splice(index, 1)">删除规则</a-button>
                <template v-if="rule.type === 'allowed_pairs'">
                  <a-space v-for="(pair, pairIndex) in rule.pairs" :key="pairIndex" wrap>
                    <a-select v-model:value="pair[0]" :options="optionsFor(rule.fields[0])" style="width:110px" />
                    <a-select v-model:value="pair[1]" :options="optionsFor(rule.fields[1])" style="width:110px" />
                    <a-button type="text" danger @click="rule.pairs?.splice(pairIndex, 1)">移除组合</a-button>
                  </a-space>
                  <a-button @click="(rule.pairs ??= []).push(['',''])">添加允许组合</a-button>
                </template>
              </a-space>
            </a-form>
          </details>
      </template>
        <details v-if="catalogEvidence || showHistoricalEvidence" class="advanced-setting catalog-pane">
           <summary>目录参考</summary>
           <p class="muted">目录参数仅供填写参考，不参与配置保存校验。</p>
          <a-button v-if="showHistoricalEvidence && !suggestion" size="small" :loading="suggestionLoading" :disabled="!loaded" @click="loadSuggestion">查看所选快照</a-button>
          <p v-if="suggestionFailed" class="inline-warning" role="status">所选快照加载失败，未改动配置。</p>
          <template v-if="catalogEvidence">
            <p class="muted">目录版本 {{ catalogEvidence.catalog_version }}<br>解析器 {{ catalogEvidence.parser_version }}<br>快照 {{ catalogEvidence.snapshot_id }}</p>
             <p v-if="catalogEvidence.description" class="suggestion-description">{{ catalogEvidence.description }}</p>
             <ul v-if="catalogEvidence.official_specs?.length" aria-label="官方规格参考">
               <li v-for="(spec, index) in catalogEvidence.official_specs" :key="index">
                 <a v-if="officialSource(spec.source)" :href="officialSource(spec.source)" target="_blank" rel="noopener noreferrer">{{ spec.scope }}</a>
                 <strong v-else>{{ spec.scope }}</strong>：{{ spec.detail }}
               </li>
             </ul>
            <ul v-if="catalogEvidence.parameter_hints">
              <li v-for="(values, field) in catalogEvidence.parameter_hints" :key="field">{{ hintLabels[field] ?? field }}：{{ values.join('、') }}</li>
            </ul>
             <ul v-if="!unrestrictedEditor && catalogEvidence.bindings?.length">
              <li v-for="binding in catalogEvidence.bindings" :key="binding.template_id">
                <code>{{ binding.path || binding.template_id }}</code> · {{ bindingStatuses[binding.status] ?? binding.status }}
                <div class="muted">来源：{{ binding.source }}</div>
                <div v-if="binding.required?.length" class="muted">上游声明必填：{{ binding.required.join('、') }}</div>
                <div v-if="binding.optional?.length" class="muted">上游声明选填：{{ binding.optional.join('、') }}</div>
              </li>
            </ul>
             <ul v-if="!unrestrictedEditor && catalogEvidence.issues?.length"><li v-for="issue in catalogEvidence.issues" :key="issue">{{ issueLabel(issue) }}</li></ul>
          </template>
        </details>
    </section>
    </div>
    <footer class="editor-footer">
      <div class="footer-status" aria-live="polite">
        <span class="sr-only">{{ announcement }}</span>
        <a-alert v-if="error" type="error" show-icon :message="error" />
        <p v-else-if="success" class="muted">{{ success }}</p>
        <p v-else-if="!unrestrictedEditor && invalidCapabilities.length" class="inline-warning">调整标记的配置后即可保存。</p>
      </div>
      <div v-if="!embedded" class="footer-actions">
        <a-button :disabled="busy" @click="emit('cancel')">取消</a-button>
        <a-button type="primary" :loading="busy" :disabled="!canSave" @click="save">{{ liveEditing ? '保存模板' : '保存' }}</a-button>
      </div>
    </footer>
  </div>
  </a-config-provider>
</template>

<style scoped>
.capability-workspace { --editor-control-height:24px; --editor-control-font:13px; height:100%; display:flex; flex-direction:column; min-width:0; font-size:var(--editor-control-font) }
.live-save-notice { margin:8px 18px 0 }
.editor-scroll { flex:1; min-height:0; overflow:auto; overscroll-behavior:contain; scrollbar-gutter:stable }
.model-context, .protocol-bar { padding:8px 18px }
.model-context, .protocol-list, .mode-chips { display:flex; align-items:center; flex-wrap:wrap; gap:6px }
.model-context :deep(.ant-tag) { margin:0 }
.protocol-bar { border-top:1px solid var(--pro-line) }
.protocol-list { padding-block:4px }
.common-config { padding:12px 18px; border-top:1px solid var(--pro-line) }
.common-section { border:1px solid var(--pro-line); border-radius:8px; padding:8px 12px; margin-bottom:10px }
.common-section .pane-heading { margin:0 0 4px }
.common-row { display:grid; grid-template-columns:minmax(85px, 135px) max-content minmax(0, 1fr); align-items:center; gap:6px 10px; padding:6px 0 }
.common-row + .common-row { border-top:1px solid var(--pro-line) }
.common-controls, .common-options { display:flex; flex-wrap:wrap; align-items:center; gap:4px 6px; min-width:0 }
.common-controls :deep(.ant-tag) { margin:0 }
.common-suggestions { display:flex; flex-wrap:wrap; align-items:center; gap:4px; flex-basis:100% }
.common-controls :deep(.ant-input-number) { width:84px }
.common-controls :deep(.common-option-input), .common-controls :deep(.common-default) { width:110px; max-width:100% }
.pane-heading { margin:0 0 10px; color:var(--pro-text); font-size:14px; font-weight:650 }
.pane-heading small { margin-inline-start:5px; color:var(--pro-muted); font-size:12px; font-weight:400 }
.inline-warning { color:var(--pro-warning-text) }
.advanced-setting { margin-top:8px; font-size:12px }
.advanced-setting summary, .advanced-warning summary { color:var(--pro-primary); cursor:pointer }
.advanced-setting[open] summary { margin-bottom:8px }
.advanced-pane, .catalog-pane { margin-top:12px; border-top:1px solid var(--pro-line); padding-top:8px }
.catalog-pane :deep(.ant-btn) { margin-bottom:6px; margin-inline-end:4px; max-width:100% }
.catalog-pane ul, .capability-issues ul { padding-inline-start:16px; margin:4px 0 }
.suggestion-description { white-space:pre-wrap }
.settings-grid { display:grid; grid-template-columns:repeat(auto-fit, minmax(min(100%, 128px), 1fr)); gap:0 8px }
.settings-grid :deep(.ant-form-item) { min-width:0; margin-bottom:8px }
.settings-grid :deep(.ant-input-number) { width:100% }
.common-config :deep(.ant-space-item), .common-config :deep(.ant-select), .common-config :deep(input) { min-width:0 !important; max-width:100% }
.route-note { margin-block:4px 10px; color:var(--pro-muted) }
.rule-row { display:flex; margin-bottom:8px }
.capability-issues { margin-bottom:12px }
.editor-footer { flex:none; display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:6px 12px; padding:8px 16px; border-top:1px solid var(--pro-line) }
.footer-status { min-width:0; flex:1 1 220px; overflow-wrap:anywhere }
.footer-status p { margin:0 }
.footer-actions { display:flex; gap:6px; margin-inline-start:auto }
.sr-only { position:absolute; width:1px; height:1px; padding:0; margin:-1px; overflow:hidden; clip-path:inset(50%); white-space:nowrap; border:0 }
@media (max-width:680px) {
  .model-context, .protocol-bar, .editor-footer { padding:8px 10px }
  .common-config { padding:8px 10px }
  .common-row { grid-template-columns:1fr max-content }
  .common-controls { grid-column:1/-1 }
}
</style>
