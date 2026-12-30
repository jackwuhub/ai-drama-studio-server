<script setup lang="ts">
import { singleVideoReferenceFields, videoReferenceGroups, videoReferenceKind } from '../../shared/video-reference-fields.ts'
import { computed, onMounted, ref, watch } from 'vue'
import { FileImageOutlined, FileTextOutlined, PictureOutlined, PlaySquareOutlined, VideoCameraOutlined, AppstoreOutlined } from '@ant-design/icons-vue'
import { ApiError, type ApiClient } from '../../api/client'
import type { CapabilityField, CapabilityInput, CapabilitySaveStatus, CapabilitySuggestion, CapabilityTemplate, CreateOperatorModelResult, ModelCapability, OperatorModelConfiguration, OperatorModelStatus } from '../../api/model-templates'
import type { ModelProtocol, UpstreamCatalogModel, UpstreamModelType } from '../../api/types'
import { textCapabilitySwitches } from './text-capability-switches'
import { formatBusinessNumber } from '../../shared/business-number'
import { withoutTextImageFields } from './text-model-fields'
import { isImageBatchField } from './image-price-unit'
import { xiaoxiaoChoices, xiaoxiaoFields, xiaoxiaoNumericLimits, xiaoxiaoPilot, xiaoxiaoPilotCapability } from './xiaoxiao-pilot'
import { xiaoxiaoDraftParameters, xiaoxiaoDraftVideoInputs, xiaoxiaoParameterEvidence, xiaoxiaoVideoContract, xiaoxiaoVideoContractFields, xiaoxiaoVideoContractInputs, xiaoxiaoVideoSlot, xiaoxiaoVideoSlots, type XiaoxiaoVideoSlot } from './xiaoxiao-catalog'

const props = defineProps<{
  api: Pick<ApiClient, 'capabilityDraft' | 'capabilityPresets' | 'capabilitySuggestion' | 'saveCapabilityDraft'>
  modelId: string; modelType?: UpstreamModelType; snapshotId?: string; importModelId?: string; published?: boolean; embedded?: boolean; publicDescription?: string
  loadConfiguration?: () => Promise<OperatorModelConfiguration>; saveConfiguration?: (template: CapabilityTemplate) => Promise<OperatorModelConfiguration>
  createConfiguration?: (template: CapabilityTemplate) => Promise<CreateOperatorModelResult>; initialProtocol?: string; saveBlocked?: boolean
  xiaoxiaoModelId?: string; catalogModel?: UpstreamCatalogModel; platformConfigured?: boolean; allowCandidateTest?: boolean; textFeatures?: ModelProtocol[]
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
const savedProtocol = ref<string>()
const creationCommitted = ref(false)
const unrestrictedEditor = computed(() => !!props.platformConfigured)
const requestProtocol = computed(() => props.initialProtocol ?? savedProtocol.value)
const catalogVideoHint = computed(() => xiaoxiaoVideoContract(props.catalogModel, props.xiaoxiaoModelId, requestProtocol.value))
const descriptionRules = computed(() => xiaoxiaoParameterEvidence(props.catalogModel))
const claimLabels: Record<string, string> = { text_to_video: '文生视频', first_frame: '首帧', last_frame: '尾帧',
  multimodal_reference: '多模态参考', reference_image: '参考图', reference_video: '参考视频', reference_audio: '参考音频', reference_audio_only: '仅参考音频' }
const catalogVideoContract = computed(() => unrestrictedEditor.value ? undefined : catalogVideoHint.value)
const catalogVideoFields = computed(() => catalogVideoContract.value ? xiaoxiaoVideoContractFields(catalogVideoContract.value) : [])
const liveEditing = computed(() => props.loadConfiguration && savedStatus.value ? savedStatus.value === 'published' : props.published || savedStatus.value === 'published')
const pilot = computed(() => {
  if (unrestrictedEditor.value || catalogVideoContract.value) return undefined
  const declared = props.xiaoxiaoModelId ? xiaoxiaoPilot(props.xiaoxiaoModelId) : undefined
  const protocol = props.initialProtocol ?? savedProtocol.value
  return protocol && protocol !== declared?.protocol ? undefined : declared
})
const modelType = computed(() => savedModelType.value ?? props.modelType ?? catalogDefault.value?.model_type ?? 'other')
const showHistoricalEvidence = computed(() => !!snapshotId && snapshotId !== catalogDefault.value?.snapshot_id)
const catalogEvidence = computed(() => suggestion.value ?? catalogDefault.value)
const modelTypeLabels: Record<UpstreamModelType, string> = { text: '文本模型', image: '图片模型', video: '视频模型', other: '类型待确认' }
const modelTypeIcons = { text: FileTextOutlined, image: PictureOutlined, video: VideoCameraOutlined, other: AppstoreOutlined }
const modeIcons: Record<string, typeof FileTextOutlined> = {
  '文生图': PictureOutlined, '图生图': FileImageOutlined, '文生视频': VideoCameraOutlined,
  '图生视频': FileImageOutlined, '视频生视频': PlaySquareOutlined, '参考素材生视频': AppstoreOutlined,
}
const capabilityIds: Record<UpstreamModelType, ModelCapability['id'][]> = {
  text: ['text_chat', 'text_responses', 'text_claude', 'text_gemini'], image: ['image_generation'], video: ['video_generation'], other: [],
}
const capabilityLabels: Partial<Record<ModelCapability['id'], string>> = {
  image_generation: '图片生成', image_edit: '图生图（旧版）', video_generation: '视频生成',
  video_image_to_video: '图生视频（旧版）', video_to_video: '视频生视频（旧版）', video_upscale: '视频超分',
}
const legacyMedia = { image_edit: 'image_generation', video_image_to_video: 'video_generation', video_to_video: 'video_generation' } as const
const imageInputs = ['images', 'start_frame', 'end_frame']
const xiaoxiaoEditInput: CapabilityInput = { name: 'images', label: '参考图片', required: true, max_count: 1, max_bytes: 764 * 1024, mime_types: ['image/jpeg', 'image/png', 'image/webp'] }
const allowedIds = computed<ModelCapability['id'][]>(() => pilot.value ? [pilot.value.capability] : !props.platformConfigured && modelType.value === 'video' && ['火山-超分-720p', '火山-超分-1080p'].includes(props.importModelId ?? modelId)
  ? ['video_upscale'] : capabilityIds[modelType.value] ?? [])
const allowedPresets = computed(() => allowedIds.value.flatMap(id => presets.value.filter(preset => preset.id === id)))
const editorPresets = allowedPresets
const mediaPreset = computed(() => modelType.value === 'image' || modelType.value === 'video' ? allowedPresets.value[0] : undefined)
const enabledCapability = (id: string) => template.value.capabilities.find(c => c.id === id)
const current = computed(() => enabledCapability(selected.value))
const textSwitches = computed(() => current.value && props.platformConfigured && current.value.id.startsWith('text_')
  ? textCapabilitySwitches(current.value.id, props.textFeatures) : undefined)
const xiaoxiaoImage = computed(() => !!props.xiaoxiaoModelId && modelType.value === 'image')
const catalogImageParameters = computed(() => xiaoxiaoImage.value && props.catalogModel?.model_id === props.xiaoxiaoModelId
  ? xiaoxiaoDraftParameters(props.catalogModel, requestProtocol.value)
  : [])
const catalogImageField = (name: string) => catalogImageParameters.value.find(field => field.name === name)
const legacyPilotImageSize = (name: string) => name === 'size' && !!pilot.value && !props.catalogModel?.upstream_spec.parameter_evidence
const xiaoxiaoVideo = computed(() => !props.platformConfigured && !!props.xiaoxiaoModelId && current.value?.id === 'video_generation')
const xiaoxiaoVideoInputs = computed(() => {
  if (catalogVideoHint.value?.frames_only) {
    return new Map<XiaoxiaoVideoSlot, CapabilityInput>(xiaoxiaoVideoContractInputs(catalogVideoHint.value)
      .map(input => [input.name as XiaoxiaoVideoSlot, input]))
  }
  return xiaoxiaoVideo.value && !pilot.value
    ? xiaoxiaoDraftVideoInputs(props.catalogModel, props.xiaoxiaoModelId, props.initialProtocol ?? savedProtocol.value)
    : new Map<XiaoxiaoVideoSlot, CapabilityInput>()
})
const capabilityLabel = (capability: ModelCapability) => capabilityLabels[capability.id] ?? capability.label
const copy = <T,>(value: T): T => JSON.parse(JSON.stringify(value)) as T
const detachedCapabilities = new Map<string, ModelCapability>()
const detachedFields = new Map<string, CapabilityField | CapabilityInput>()
const detachedVideoSlots = ref<Partial<Record<XiaoxiaoVideoSlot, {
  name: string; inputIndex: number; fieldIndex: number; hadFieldOrder: boolean; transport?: ModelCapability['media_input_transport']
}>>>({})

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
    if (inputs.some(input => imageInputs.includes(input.name) || videoReferenceGroups.image.some(name => name === input.name))) labels.push('图生视频')
    if (props.xiaoxiaoModelId) {
      if (inputs.some(input => xiaoxiaoVideoSlot(input.name) === 'videos')) labels.push('视频生视频')
      if (inputs.some(input => ['reference_images', 'reference_videos', 'reference_audios'].includes(xiaoxiaoVideoSlot(input.name) ?? ''))) labels.push('参考素材生视频')
    } else if (inputs.some(input => input.name === 'videos' || videoReferenceGroups.video.some(name => name === input.name))) labels.push('视频生视频')
  }
  return labels
}
function editableCapability(c: ModelCapability): ModelCapability {
  const editable = withoutTextImageFields({ ...c, parameters: c.parameters ?? [], inputs: c.inputs ?? [], rules: c.rules ?? [] })
  if (!props.platformConfigured) return editable
  const parameters = new Set(availableParameters(editable).map(([name]) => name as string))
  const inputs = new Set(allowedInputNames(editable.id))
  const keptParameters = editable.parameters.filter(field => parameters.has(field.name) ||
    field.name === 'reference_mode' || editable.id.startsWith('image_') && isImageBatchField(field))
  const keptInputs = editable.inputs.filter(input => inputs.has(input.name))
    .map(input => editable.id.startsWith('image_') ? { ...input, max_count: 1 } : input)
  const retained = new Set([...keptParameters, ...keptInputs].map(field => field.name))
  return { ...editable, parameters: keptParameters, inputs: keptInputs,
    rules: editable.rules.filter(rule => rule.fields.every(field => retained.has(field))),
    field_order: editable.field_order?.filter(field => retained.has(field)) }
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
  ['fps', '帧率', 'integer'], ['moderation', '内容审核', 'enum'], ['reference_mode', '参考模式', 'enum'], ['audio', '生成音轨', 'boolean'],
] as const
const textParameterOptions = [promptOption, ['max_output_tokens', '最大输出 Token 数', 'integer']] as const
const inputLabels: Record<string, string> = { images: '参考图片', videos: '源视频', audios: '参考音频（audios）', audio_reference: '参考音频（audio_reference）', start_frame: '首帧', end_frame: '尾帧' }
for (const [name, kind] of videoReferenceKind) inputLabels[name] ??= `${{ image: '参考图片', video: '参考视频', audio: '参考音频' }[kind]}（${name}）`
inputLabels.style_references = '风格参考图片（style_references）'
inputLabels.element_references = '元素参考图片（element_references）'
inputLabels.input_reference = '首帧参考图片（input_reference）'
inputLabels.first_frame_image = '首帧参考图片（first_frame_image）'
const textAdapters = { text_chat: 'openai_chat', text_responses: 'openai_responses', text_claude: 'claude_messages', text_gemini: 'gemini_text' } as const
function allowedInputNames(id?: ModelCapability['id']): string[] {
  if (xiaoxiaoImage.value && (id === 'image_generation' || id === 'image_edit')) {
    return ['images']
  }
  if (pilot.value) return []
  switch (id) {
    case 'text_chat': case 'text_responses': case 'text_claude': case 'text_gemini': return []
    case 'image_generation': case 'image_edit': return ['images']
    case 'video_generation': return props.platformConfigured ? ['start_frame', 'end_frame', 'reference_images', 'reference_videos', 'reference_audios'] : [...videoReferenceKind.keys()]
    case 'video_image_to_video': return imageInputs
    case 'video_to_video': case 'video_upscale': return ['videos']
    default: return []
  }
}
function adapterValues(id: ModelCapability['id']): ModelCapability['adapter'][] {
  if (pilot.value && id === pilot.value.capability) return [pilot.value.adapter]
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
  const invalidInputs = inputs.filter(input => !allowedInputNames(capability.id).includes(input.name) &&
    !(xiaoxiaoImage.value && !pilot.value && input.name === 'images'))
  if (invalidInputs.length) issues.push(`请手动删除不适用的素材：${invalidInputs.map(input => input.label || input.name).join('、')}。`)
  if (capability.id === 'video_upscale' && !inputs.some(input => input.name === 'videos' && input.required && input.max_count === 1)) issues.push('视频超分必须配置一个必填源视频。')
  if (catalogVideoContract.value && capability.id === 'video_generation') {
    const allowed = xiaoxiaoVideoContractInputs(catalogVideoContract.value)
    if (inputs.some(input => !allowed.some(item => item.name === input.name && item.required === input.required) || input.max_count !== 1) ||
      catalogVideoContract.value.frames_only && !inputs.some(input => input.name === 'start_frame' && input.required) ||
      capability.rules.length || capability.media_input_transport) issues.push('素材或组合规则与当前目录契约不一致。')
    if (capability.parameters.some(field => !catalogVideoFields.value.some(base => field.name === base.name && field.type === base.type))) {
      issues.push('已有配置包含当前执行不支持的参数。')
    }
  }
  if (pilot.value && capability.id === pilot.value.capability) {
    if (capability.rules.length || capability.media_input_transport) issues.push('此接口不支持素材传输或组合规则。')
    const fields = xiaoxiaoFields(pilot.value)
    if (xiaoxiaoImage.value) fields.push({ name: 'quality', label: '质量', type: 'enum', required: false })
    for (const base of fields) {
      const field = capability.parameters.find(item => item.name === base.name)
      if (base.required && !field) { issues.push(`请启用${base.label}。`); continue }
      if (!field) continue
      const allowed = xiaoxiaoChoices[field.name]
      const bounds = xiaoxiaoNumericLimits[field.name]
      if (field.type !== base.type || field.type === 'enum' && !field.options?.length || allowed && field.options?.some(option => !allowed.includes(option)) ||
          bounds && !validPilotNumbers(field, bounds)) issues.push(`请检查${base.label}的选项或范围。`)
      if (field.name === 'duration_seconds' && !field.required && field.default === undefined) issues.push('时长不设默认值时须为必填。')
    }
    if (capability.parameters.some(field => !fields.some(base => base.name === field.name))) issues.push('请移除此接口不支持的字段。')
  }
  return issues
}
const invalidCapabilities = computed(() => template.value.capabilities.filter(c => capabilityIssues(c).length))
const incompatibleCapabilities = computed(() => template.value.capabilities.filter(c => !allowedIds.value.includes(c.id)))
const currentIssues = computed(() => current.value ? capabilityIssues(current.value) : [])
const eligibleDefaults = computed(() => (catalogDefault.value?.capabilities ?? []).map(c => editableCapability(c)).filter(c => !capabilityIssues(c).length))
const adapterLabels: Record<ModelCapability['adapter'], string> = {
  openai_chat: 'OpenAI Chat Completions', openai_responses: 'OpenAI Responses', claude_messages: 'Claude Messages', gemini_text: 'Gemini 文本',
  openai_image: 'OpenAI 图片', gemini_image: 'Gemini 图片', aicost_video: '视频生成',
}
const adapterOptions = computed(() => current.value ? adapterValues(current.value.id).map(value => ({ value,
  label: props.xiaoxiaoModelId && value === 'aicost_video' ? '视频生成 · /v1/videos' : adapterLabels[value],
})) : [])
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
  try { await action() } catch (e) {
    error.value = e instanceof ApiError && e.code === 'INVALID_CAPABILITY_TEMPLATE' && e.message === '模型能力模板无效'
      ? '模型配置未通过服务端校验，服务端未返回具体字段。请检查模型配置后重试。'
      : e instanceof Error ? e.message : '操作失败'
  }
  finally { busy.value = false }
}
function emptyCapability(preset: ModelCapability) {
  // A new video setup includes the preset upload; an image model only gets
  // its initial reference slot from model-specific catalog evidence.
  const upscale = preset.id === 'video_upscale'
  const prompt = preset.parameters?.find(field => field.name === 'prompt')
  const parameters = upscale ? copy(preset.parameters ?? []) : props.platformConfigured
    ? [prompt ? copy(prompt) : { name: 'prompt', label: '提示词', type: 'text' as const, required: true }] : []
  return editableCapability({ ...copy(preset), parameters, inputs: upscale || preset.id === 'video_generation' && !props.xiaoxiaoModelId ? copy(preset.inputs ?? []) : [], rules: [], field_order: undefined })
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
  const base = props.xiaoxiaoModelId ? { ...preset, parameters: [{ name: 'prompt', label: '提示词', type: 'text' as const, required: true }], inputs: [] } : preset
  const capability = editableCapability(copy(existing ?? suggestion ?? base))
  if (props.platformConfigured && !existing && id === 'video_generation') {
    const duration = capability.parameters.find(field => field.name === 'duration_seconds')
    if (duration && !duration.allowed_values?.length) setInitialDurationChoices(duration)
  }
  if (!props.platformConfigured && !existing && id === 'video_generation' && catalogVideoHint.value) {
    capability.parameters = copy(xiaoxiaoVideoContractFields(catalogVideoHint.value))
    capability.inputs = catalogVideoHint.value.frames_only
      ? copy(xiaoxiaoVideoContractInputs(catalogVideoHint.value))
      : copy([...xiaoxiaoDraftVideoInputs(props.catalogModel, props.xiaoxiaoModelId, props.initialProtocol).values()])
  }
  if (id === 'image_generation') capability.adapter = 'openai_image'
  if (props.initialProtocol === 'openai_image_edit') {
    const images = capability.inputs.find(input => input.name === 'images')
    if (images) images.required = true
    else capability.inputs.unshift({ ...copy(xiaoxiaoEditInput), max_bytes: props.xiaoxiaoModelId ? xiaoxiaoEditInput.max_bytes : 8 * 1024 * 1024 })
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
        savedProtocol.value = initial.request_protocol
        savedModelType.value = props.createConfiguration ? props.modelType : initial.model_type
      } else {
        savedModelType.value = props.modelType
      }
      const canSeed = !initial
      if (!props.platformConfigured && snapshotId && canSeed && !props.xiaoxiaoModelId) {
        await loadSuggestion()
        if (!props.initialProtocol && !template.value.capabilities.length && eligibleDefaults.value.length) {
          template.value = editableTemplate({ ...template.value, capabilities: copy(eligibleDefaults.value) })
        }
      } else if (!props.platformConfigured && snapshotId && !props.xiaoxiaoModelId) {
        // Existing current configurations do not depend on catalog availability.
        void loadSuggestion()
      }
      if (pilot.value) {
        if (canSeed && !template.value.capabilities.length) {
          const capability = xiaoxiaoPilotCapability(pilot.value)
          if (xiaoxiaoImage.value && !legacyPilotImageSize('size')) capability.parameters = capability.parameters.filter(field => field.name !== 'size')
          template.value.capabilities.push(capability)
        }
        if (enabledCapability(pilot.value.capability)) selected.value = pilot.value.capability
      } else if (props.createConfiguration && props.initialProtocol && (canSeed || !props.xiaoxiaoModelId ||
        savedProtocol.value !== undefined && props.initialProtocol !== savedProtocol.value)) seedNewProtocol()
      // An empty existing media template should open its form directly, without
      // applying catalog defaults or changing any stored fields on open.
      if (initial && (!props.xiaoxiaoModelId || !pilot.value && modelType.value === 'video') && !template.value.capabilities.length && mediaPreset.value) {
        const preset = mediaPreset.value
        const capability = emptyCapability(preset)
        if (preset.id !== 'video_upscale') capability.inputs = []
        template.value.capabilities.push(capability)
      }
      if (!selected.value) selectInitial(canSeed)
      if (!props.platformConfigured && canSeed && props.createConfiguration && props.xiaoxiaoModelId && (!pilot.value || xiaoxiaoImage.value)) prefillCatalogHints()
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
  if (!enabledCapability(id)) {
    const previous = detachedCapabilities.get(id)
    const catalog = props.createConfiguration ? eligibleDefaults.value.find(c => c.id === id) : undefined
    const defaultCapability = emptyCapability(preset)
    if (props.xiaoxiaoModelId) defaultCapability.parameters = [{ name: 'prompt', label: '提示词', type: 'text', required: true }]
    template.value.capabilities.push(previous ? copy(previous) : catalog ? editableCapability(copy(catalog)) : defaultCapability)
  }
  selected.value = id
}
function removeCapability(id: string) {
  const c = enabledCapability(id)
  if (busy.value || !loaded.value || (!props.platformConfigured && !pilot.value && props.saveConfiguration && !props.createConfiguration) || !c || id === mediaPreset.value?.id || id === pilot.value?.capability) return
  detachedCapabilities.set(id, copy(c))
  template.value.capabilities = template.value.capabilities.filter(c => c.id !== id)
  if (selected.value === id) selected.value = mediaPreset.value?.id ?? template.value.capabilities[0]?.id ?? ''
}

const hiddenPlatformFields = new Set(['quality', 'output_format', 'moderation', 'reference_mode'])
const platformImageFields = new Set(['prompt', 'resolution', 'size', 'aspect_ratio'])
function availableParameters(c: ModelCapability) {
  return declaredParameters(c).filter(([name]) => !props.platformConfigured ||
    (c.id.startsWith('image_') ? platformImageFields.has(name) : !hiddenPlatformFields.has(name)))
}
function declaredParameters(c: ModelCapability) {
  if (props.platformConfigured && c.id.startsWith('image_')) {
    return mediaParameterOptions.filter(([name]) => platformImageFields.has(name))
  }
  if (catalogVideoContract.value && c.id === 'video_generation') return catalogVideoFields.value.map(field => [field.name, field.label, field.type] as const)
  if (xiaoxiaoImage.value && c.id.startsWith('image_') && !unrestrictedEditor.value) {
    return mediaParameterOptions.filter(([name]) => name === 'prompt' || catalogImageField(name) ||
      legacyPilotImageSize(name))
  }
  if (pilot.value) return xiaoxiaoFields(pilot.value).map(field => [field.name, field.label, field.type] as const)
  if (c.id.startsWith('text_')) return props.platformConfigured ? [promptOption] : textParameterOptions
  const available = c.id === 'video_upscale' ? ['resolution', 'fps']
    : c.id.startsWith('video_') ? ['prompt', 'duration_seconds', 'resolution', 'aspect_ratio', 'size', 'quality', 'reference_mode', 'audio']
    : c.adapter === 'gemini_image' ? ['prompt', c.parameters.some(field => field.name === 'size') ? 'size' : 'resolution', 'aspect_ratio']
    : ['prompt', 'size', 'quality', 'output_format', 'moderation', 'count']
  return mediaParameterOptions.filter(([name]) => available.includes(name))
}
function prefillCatalogHints() {
  const c = current.value
  if (!c || catalogVideoContract.value && c.id === 'video_generation') return
  const hints = xiaoxiaoImage.value ? catalogImageParameters.value : xiaoxiaoDraftParameters(props.catalogModel, props.initialProtocol)
  for (const hint of hints) {
    const row = availableParameters(c).find(([name]) => name === hint.name)
    if (!row || row[2] !== hint.type) continue
    if (c.parameters.some(field => field.name === hint.name)) continue
    const order = orderedRows(c).map(row => row.name)
    c.parameters.push({ ...hint, label: row[1] })
    c.field_order = [...order, hint.name]
  }
  if (c.id === 'video_generation' && !catalogVideoHint.value?.frames_only) {
    for (const input of xiaoxiaoVideoInputs.value.values()) {
      if (!c.inputs.some(existing => xiaoxiaoVideoSlot(existing.name) === xiaoxiaoVideoSlot(input.name))) {
        c.inputs.push(copy(input))
      }
    }
  }
}
const numericBounds = [['minimum', '最小值'], ['maximum', '最大值'], ['step', '步长']] as const
function setNumericBound(field: CapabilityField, key: typeof numericBounds[number][0], value: number | string | null) {
  if (value === null) delete field[key]
  else if (Number.isFinite(Number(value))) field[key] = Number(value)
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
    ...(xiaoxiaoVideo.value ? [] : allowedInputNames(c.id)).map(name => ({ name, label: inputLabels[name] ?? name, kind: 'input' as const })),
  ].filter(item => !present.has(item.name))
})
const activeInput = (name: string) => current.value?.inputs.find(input => input.name === name)
const activeField = (name: string) => current.value?.parameters.find(field => field.name === name)
const lockedField = (name: string) => pilot.value && !!activeField(name) && xiaoxiaoFields(pilot.value).some(field => field.name === name && field.required) ||
  !unrestrictedEditor.value && !!props.xiaoxiaoModelId && name === 'prompt' && !!activeField(name)?.required ||
  !unrestrictedEditor.value && (current.value?.id === 'video_upscale' && name === 'videos' || current.value?.rules.some(rule => rule.fields.includes(name)))
const fileCountLimit = (name: string) => {
  const c = current.value
  if (singleVideoReferenceFields.has(name) || c?.id === 'video_upscale') return 1
  if (props.platformConfigured && c?.id.startsWith('image_')) return 1
  if (c?.id.startsWith('image_')) return !props.xiaoxiaoModelId && c.adapter === 'openai_image' && c.media_input_transport !== 'url' ? 5 : 1
  return 100
}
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
    const smileImage = props.xiaoxiaoModelId && c.id === 'image_generation' && name === 'images'
    const base = smileImage ? xiaoxiaoEditInput : defaults?.inputs.find(i => i.name === name) ?? preset?.inputs.find(i => i.name === name)
    const required = c.id === 'video_upscale' || !!smileImage && (props.initialProtocol ?? savedProtocol.value) === 'openai_image_edit'
    c.inputs.push(previous && 'mime_types' in previous ? copy(previous) : base ? { ...copy(base), required } : {
      name, label: capsule.label, required, max_count: 1, max_bytes: c.id.startsWith('image_') ? 764 * 1024 : 8 * 1024 * 1024,
      mime_types: name === 'videos' || videoReferenceGroups.video.some(field => field === name) ? ['video/mp4']
        : ['audios', 'audio_reference'].includes(name) || videoReferenceGroups.audio.some(field => field === name) ? ['audio/wav', 'audio/mpeg'] : ['image/png', 'image/jpeg'],
    })
    if (props.platformConfigured && c.id.startsWith('image_')) c.inputs[c.inputs.length - 1]!.max_count = 1
  } else {
    const option = availableParameters(c).find(([field]) => field === name)
    if (!option) return
    const pilotBase = pilot.value && xiaoxiaoFields(pilot.value).find(f => f.name === name)
    const base = pilotBase || defaults?.parameters.find(f => f.name === name) || preset?.parameters.find(f => f.name === name)
    const catalogField = props.platformConfigured ? undefined : catalogImageField(name)
    const fresh = catalogField ? { ...copy(catalogField), label: capsule.label }
      : base ? { ...copy(base), required: !!pilotBase && pilotBase.required } : {
      name, label: capsule.label, type: option[2], required: false,
      ...(name === 'moderation' ? { options: ['auto'], default: 'auto' } : option[2] === 'enum' ? { options: [] } : {}),
    }
    if (props.xiaoxiaoModelId) delete fresh.default
    if (name === 'duration_seconds' && !previous) {
      setInitialDurationChoices(fresh)
    }
    c.parameters.push(previous && 'type' in previous ? copy(previous) : fresh)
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
const pilotChoice = (name: string) => catalogVideoContract.value && !unrestrictedEditor.value ? catalogVideoFields.value.find(field => field.name === name)?.options
  : pilot.value ? xiaoxiaoChoices[name] : undefined
const pilotLimits = (name: string): readonly [number, number] | undefined => {
  if (unrestrictedEditor.value) return undefined
  if (!catalogVideoContract.value) return pilot.value ? xiaoxiaoNumericLimits[name] : undefined
  const field = catalogVideoFields.value.find(field => field.name === name)
  return field?.minimum !== undefined && field.maximum !== undefined ? [field.minimum, field.maximum] : undefined
}
function validPilotNumbers(field: CapabilityField, [lower, upper]: readonly [number, number], extra?: number) {
  const min = field.minimum ?? lower, max = field.maximum ?? upper
  if (min < lower || max > upper || min > max || (field.step !== undefined && (field.step <= 0 || field.name === 'duration_seconds' && field.step > upper - lower))) return false
  const values = [...(field.allowed_values ?? []), field.default, extra].filter((value): value is number => typeof value === 'number')
  if (field.name === 'duration_seconds' && (field.allowed_values?.length || extra !== undefined)) {
    return values.every(value => Number.isInteger(value) && value >= lower && value <= upper) &&
      (typeof field.default !== 'number' || !field.allowed_values?.length ||
        field.default >= Math.min(...field.allowed_values, ...(extra === undefined ? [] : [extra])) &&
        field.default <= Math.max(...field.allowed_values, ...(extra === undefined ? [] : [extra])))
  }
  return values.every(value => {
    if (value < min || value > max) return false
    if (!field.step) return true
    const steps = (value - min) / field.step
    return Math.abs(steps - Math.round(steps)) < 1e-8
  })
}
function setPilotNumericBound(field: CapabilityField, key: 'minimum' | 'maximum' | 'step', value: number | string | null) {
  if (busy.value) return
  // Durations must always carry the executable bounds. Clearing an input restores the supported bound.
  const bounds = pilotLimits(field.name)
  if (!bounds) return
  if (value === null && key === 'step') delete field.step
  else field[key] = value === null ? bounds[key === 'minimum' ? 0 : 1] : Number(value)
  if (catalogVideoContract.value && typeof field.default === 'number' && !validPilotNumbers(field, bounds)) setCommonDefault(field)
}
function setCommonDefault(field: CapabilityField, value?: string | number) {
  field.default = value
  syncPilotChoiceRequired(field)
}
function updateCommonChoices(field: CapabilityField, values: Array<string | number>) {
  if (busy.value || fixedVideoOption(field)) return
  if (field.name === 'duration_seconds' && !field.allowed_values?.length) {
    field.allowed_values = choices(field).map(Number)
    delete field.minimum; delete field.maximum; delete field.step
  }
  const selected = values.map(value => String(value))
  for (const value of selected) {
    if (choices(field).some(option => String(option) === value)) continue
    optionEntry.value[field.name] = value
    addOption(field)
    if (optionErrors.value[field.name]) return
  }
  for (const value of [...choices(field)]) {
    if (!selected.includes(String(value))) removeOption(field, value)
  }
}
function syncPilotChoiceRequired(field: CapabilityField) {
  if (pilot.value && field.name === 'duration_seconds') field.required = field.default === undefined
  if (catalogVideoContract.value) {
    if (field.name === 'duration_seconds') field.required = field.default === undefined
    if (field.name === 'resolution') {
      if (field.options?.length === 1) field.default = field.options[0]
      field.required = field.default === undefined
    }
  }
}
function setInitialDurationChoices(field: CapabilityField) {
  const minimum = props.platformConfigured ? 1 : Math.max(1, Math.ceil(field.minimum ?? 1))
  const maximum = props.platformConfigured ? 100 : Math.floor(field.maximum ?? 100)
  if (maximum < minimum) return
  // Duration options define the inclusive range. Intermediate integer seconds are valid.
  field.allowed_values = minimum === maximum ? [minimum] : [minimum, maximum]
  delete field.minimum; delete field.maximum; delete field.step
  field.default = Math.min(maximum, Math.max(minimum, 5))
}
function choices(field: CapabilityField): Array<string | number> {
  if (field.type === 'enum') return field.options ?? []
  if (field.name === 'duration_seconds' && !field.allowed_values?.length && field.minimum !== undefined && field.maximum !== undefined) {
    const step = field.step ?? 1
    if (step > 0 && field.maximum >= field.minimum && (field.maximum - field.minimum) / step < 256)
      return Array.from({ length: Math.floor((field.maximum - field.minimum) / step) + 1 }, (_, i) => field.minimum! + i * step)
  }
  return numeric(field) ? field.allowed_values ?? [] : []
}
function addOption(field: CapabilityField, keepDefault = false) {
  if (busy.value) return
  const text = optionEntry.value[field.name]?.trim()
  if (!text) { optionErrors.value[field.name] = '请输入选项值。'; return }
  const value = numeric(field) ? Number(text) : text
  if (typeof value === 'number' && (!Number.isFinite(value) || field.type === 'integer' && !Number.isInteger(value))) {
    optionErrors.value[field.name] = field.type === 'integer' ? '请输入有效整数。' : '请输入有效数值。'; return
  }
  const allowed = pilotChoice(field.name), bounds = pilotLimits(field.name)
  if (allowed && (typeof value !== 'string' || !allowed.includes(value)) || bounds && typeof value === 'number' &&
      !validPilotNumbers(field.name === 'duration_seconds' && !choices(field).length ? { ...field, default: undefined } : field, bounds, value)) {
    optionErrors.value[field.name] = '此选项不在当前接口支持的范围内。'; return
  }
  if (choices(field).includes(value)) { optionErrors.value[field.name] = '此选项已存在。'; return }
  if (keepDefault && typeof value === 'number' && typeof field.default === 'number' && field.default !== value && !choices(field).length) {
    field.allowed_values = [field.default]
  }
  if (typeof value === 'number') (field.allowed_values ??= []).push(value)
  else if (field.type === 'enum') (field.options ??= []).push(value)
  else return
  if (field.default !== undefined && (typeof field.default === 'boolean' ||
      (field.name === 'duration_seconds' && typeof field.default === 'number'
        ? field.default < Math.min(...choices(field).map(Number)) || field.default > Math.max(...choices(field).map(Number))
        : !choices(field).includes(field.default)))) delete field.default
  syncPilotChoiceRequired(field)
  delete optionEntry.value[field.name]; delete optionErrors.value[field.name]
}
function removeOption(field: CapabilityField, value: string | number) {
  if (busy.value || fixedVideoOption(field)) return
  if (xiaoxiaoImage.value && field.type === 'enum' && field.options?.length === 1 && !lockedField(field.name)) {
    // An empty selection means the optional parameter is off, not an invalid enum.
    removeField(field.name)
    detachedFields.delete(`${current.value?.id}:${field.name}`)
    return
  }
  if (field.type === 'enum') field.options = field.options?.filter(option => option !== value)
  else if (numeric(field)) field.allowed_values = field.allowed_values?.filter(option => option !== value)
  if (field.default === value) setCommonDefault(field)
  else syncPilotChoiceRequired(field)
  if (current.value && typeof value === 'string') {
    for (const rule of current.value.rules) {
      const index = rule.fields.indexOf(field.name)
      if (rule.type === 'allowed_pairs' && index !== -1) rule.pairs = rule.pairs?.filter(pair => pair[index] !== value)
    }
  }
  delete optionErrors.value[field.name]
}
const commonInputs = computed(() => xiaoxiaoVideo.value || textSwitches.value ? [] : [...new Set([
  ...allowedInputNames(current.value?.id),
  ...(current.value?.inputs.map(input => input.name) ?? []),
])])
const videoInputRows = computed(() => {
  const c = current.value
  if (!c || !xiaoxiaoVideo.value) return []
  return (Object.keys(xiaoxiaoVideoSlots) as XiaoxiaoVideoSlot[]).flatMap(name => {
    const configured = c.inputs.filter(input => xiaoxiaoVideoSlot(input.name) === name)
    const hasEvidence = xiaoxiaoVideoInputs.value.has(name)
    if (!configured.length && !detachedVideoSlots.value[name] && !hasEvidence) return []
    return [{ name, ...xiaoxiaoVideoSlots[name], configured, hasEvidence }]
  })
})
const historicalVideoInputs = computed(() => {
  const historical = new Set(videoInputRows.value.filter(row => !row.hasEvidence && !detachedVideoSlots.value[row.name]).map(row => row.name))
  return xiaoxiaoVideo.value ? (current.value?.inputs ?? []).filter(input => {
    const name = xiaoxiaoVideoSlot(input.name)
    return !name || historical.has(name)
  }) : []
})
const visibleVideoInputRows = computed(() => videoInputRows.value.filter(row => row.hasEvidence || !!detachedVideoSlots.value[row.name]))
const videoInputLocked = (name: string) => !!lockedField(name) || !!current.value?.rules.some(rule => rule.fields.includes(name))
function toggleVideoInput(name: XiaoxiaoVideoSlot, checked: boolean) {
  const c = current.value
  const row = visibleVideoInputRows.value.find(row => row.name === name)
  if (!c || !row || busy.value || row.configured.length > 1) return
  const input = row.configured[0]
  if (checked && !input) {
    const position = detachedVideoSlots.value[name]
    const previous = position && detachedFields.get(`${c.id}:${position.name}`)
    const base = previous && 'mime_types' in previous ? previous : xiaoxiaoVideoInputs.value.get(name)
    if (!base) return
    const order = orderedRows(c).map(row => row.name)
    order.splice(position?.fieldIndex ?? order.length, 0, base.name)
    c.inputs.splice(position?.inputIndex ?? c.inputs.length, 0, copy(base))
    c.field_order = position && !position.hadFieldOrder && order.every((field, index) => field === [...c.parameters, ...c.inputs][index]?.name)
      ? undefined : order
    if (position?.transport && !c.media_input_transport) c.media_input_transport = position.transport
    delete detachedVideoSlots.value[name]
    announcement.value = `已添加${row.label}`
    error.value = ''; success.value = ''
  } else if (!checked && input && !videoInputLocked(input.name)) {
    detachedVideoSlots.value[name] = { name:input.name, inputIndex:c.inputs.indexOf(input), fieldIndex:orderedRows(c).findIndex(row => row.name === input.name),
      hadFieldOrder:!!c.field_order?.length, transport:c.media_input_transport }
    removeField(input.name)
  }
}
function removeSavedVideoInput(name: string) {
  if (!videoInputLocked(name)) removeField(name)
}
const commonParameters = computed(() => {
  const c = current.value
  if (!c) return []
  const rows = new Map<string, { name: string; label: string; field: CapabilityField | undefined }>()
  for (const [name, label] of availableParameters(c)) {
    if (name === 'prompt') continue // Prompt is a default field, managed by the capability contract.
    rows.set(name, { name, label, field: activeField(name) })
  }
  for (const field of c.parameters) {
    if (field.name === 'prompt') continue
    if (props.platformConfigured && field.name === 'reference_mode') continue
    if (props.platformConfigured && c.id.startsWith('text_') && field.name !== 'prompt') continue
    if (props.platformConfigured && c.id.startsWith('image_') && !platformImageFields.has(field.name)) continue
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
const canAddCommonOption = (name: string) => unrestrictedEditor.value || !catalogVideoContract.value && (xiaoxiaoImage.value
  ? legacyPilotImageSize(name) || ['size', 'quality'].includes(name)
  : !pilot.value || ['size', 'aspect_ratio', 'resolution', 'duration_seconds'].includes(name))
const standardChoices: Record<string, (string | number)[]> = {
  size: ['1024x1024', '1920x1080', '1080x1920', '2048x2048'],
  resolution: ['720p', '1080p', '1K', '2K'],
  aspect_ratio: ['16:9', '9:16', '1:1', '4:3', '3:4', '3:2', '2:3', '21:9'],
  duration_seconds: [5, 6, 8, 10, 12, 15, 16, 20, 24, 25, 30],
  fps: [30, 60],
}
function durationSuggestions(field: CapabilityField) {
  return (standardChoices.duration_seconds ?? []).filter((value): value is number => {
    if (typeof value !== 'number' || value < (field.minimum ?? -Infinity) || value > (field.maximum ?? Infinity)) return false
    if (!field.step) return true
    const steps = (value - (field.minimum ?? 0)) / field.step
    return Math.abs(steps - Math.round(steps)) < 1e-8
  })
}
function commonSuggestions(field: CapabilityField) {
  if (field.name === 'duration_seconds' && !unrestrictedEditor.value) return []
  if (catalogVideoContract.value && numeric(field)) return []
  const exact = catalogImageField(field.name)?.options
  const common = unrestrictedEditor.value ? standardChoices[field.name] ?? [] : exact ?? (xiaoxiaoImage.value ? legacyPilotImageSize(field.name) ? xiaoxiaoChoices.size : [] :
    pilotChoice(field.name) ?? (pilot.value && field.name === 'max_output_tokens' ? [] : standardChoices[field.name])) ?? []
  return common.filter(value => {
    if (choices(field).includes(value) || field.default === value) return false
    if (typeof value === 'string') return !numeric(field)
    if (!numeric(field) || value < (field.minimum ?? -Infinity) || value > (field.maximum ?? Infinity)) return false
    if (!field.step) return true
    const steps = (value - (field.minimum ?? 0)) / field.step
    return Math.abs(steps - Math.round(steps)) < 1e-8
  })
}
function applyCatalogVideoParameters() {
  const c = current.value
  if (!catalogVideoContract.value || !c || c.id !== 'video_generation' || busy.value) return
  c.parameters = copy(catalogVideoFields.value)
  c.inputs = copy(xiaoxiaoVideoContractInputs(catalogVideoContract.value))
  c.rules = []
  delete c.media_input_transport
  delete c.field_order
  announcement.value = '已应用当前型号的目录参数，保存后生效。'
}
const catalogVideoRange = computed(() => Object.entries(catalogVideoContract.value?.resolutions ?? {}).map(([resolution, range]) =>
  `${resolution}：${range.minimum === range.maximum ? range.minimum : `${range.minimum}–${range.maximum}`} 秒`).join('；'))
const showCatalogVideoReset = computed(() => catalogVideoContract.value && savedStatus.value && current.value?.id === 'video_generation' &&
  (JSON.stringify(current.value.inputs) !== JSON.stringify(xiaoxiaoVideoContractInputs(catalogVideoContract.value)) ||
    current.value.rules.length || JSON.stringify(current.value.parameters) !== JSON.stringify(catalogVideoFields.value)))
const fixedVideoOption = (field: CapabilityField) => !unrestrictedEditor.value && !!catalogVideoContract.value && field.type === 'enum' && choices(field).length <= 1
function officialSource(value: string) {
  try {
    const url = new URL(value)
    if (url.protocol === 'https:' && !url.username && !url.password && !url.port &&
        ['xiaoxiao.lat', 'api.xiaoxiao.lat', 'api-docs.deepseek.com', 'docs.bigmodel.cn', 'platform.kimi.com', 'docs.volcengine.com'].includes(url.hostname)) return url.href
  } catch { /* malformed source stays plain text */ }
  return undefined
}
function choiceLabel(name: string, value: string | number) {
  if (typeof value !== 'number') return value
  return name === 'fps' ? `${value} fps` : name === 'duration_seconds' ? `${value} 秒` : String(value)
}
function focusChoiceInput(event: MouseEvent) {
  const root = event.currentTarget
  if (root instanceof HTMLElement) root.querySelector<HTMLInputElement>('input.ant-select-selection-search-input')?.focus()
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
      created = await props.createConfiguration({ ...copy(editableTemplate(template.value)), model_id: '' })
      creationCommitted.value = true
      unsaved.value = false
      success.value = '模型配置已保存，模型尚未上架。'
      return
    }
    if (props.saveConfiguration) {
      const saved = await props.saveConfiguration(copy(editableTemplate(template.value)))
      template.value = editableTemplate(saved.template)
      detachedVideoSlots.value = {}
      savedStatus.value = saved.status
      savedModelType.value = saved.model_type
      unsaved.value = false
      success.value = saved.status === 'published' && modelType.value === 'image' && !pilot.value ? '配置已保存，模型保持上架。新请求使用本次保存的图片接口。' : '配置已保存。'
      emit('saved', saved.status === 'published' ? 'published' : 'draft', saved.public_description)
      return
    }
    const args = [modelId, version.value, template.value, liveEditing.value ? 'published' : 'draft'] as const
    const saved = props.publicDescription === undefined ? await props.api.saveCapabilityDraft(...args) : await props.api.saveCapabilityDraft(...args, props.publicDescription)
    template.value = editableTemplate(saved.template); version.value = saved.version
    detachedVideoSlots.value = {}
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
const canSave = computed(() => (pilot.value ? validTemplate.value && !!enabledCapability(pilot.value.capability) : props.createConfiguration ? loaded.value && !busy.value && !incompatibleCapabilities.value.length : props.saveConfiguration ? loaded.value && !busy.value : validTemplate.value) && !props.saveBlocked && !creationCommitted.value)
const canTest = computed(() => validTemplate.value && (!props.createConfiguration || !!props.xiaoxiaoModelId || !!props.allowCandidateTest) && template.value.capabilities.length > 0)
function currentTestTemplate() { return canTest.value ? copy(template.value) : undefined }
function clearError() { error.value = '' }
defineExpose({ pricingTemplate: template, save, canSave, canTest, currentTestTemplate, clearError, error, success })
</script>

<template>
  <a-config-provider component-size="small">
  <div class="capability-workspace" :class="{ 'is-embedded': embedded }">
    <a-alert v-if="!embedded && liveEditing && xiaoxiaoModelId" class="live-save-notice" type="info" show-icon message="此模型已上架。保存适用的配置或售价后，已有请求仍使用原配置；目录声明不代表已验证。" />
    <a-alert v-else-if="!embedded && liveEditing && modelType === 'image'" class="live-save-notice" type="info" show-icon
      message="此模型已上架。保存后自动按参考图片设置启用文生图或图生图接口，无需下架。" />
    <a-alert v-else-if="!embedded && liveEditing" class="live-save-notice" type="warning" show-icon
      message="此模型已上架。可直接保存不改变请求接口的配置；更换接口请先下架，再从添加模型重新配置。" />
    <div ref="editorScroll" class="editor-scroll" aria-label="模型配置内容" role="region" :tabindex="embedded ? undefined : 0">
    <header class="model-context">
      <a-tag color="blue"><component :is="modelTypeIcons[modelType]" aria-hidden="true" />{{ modelTypeLabels[modelType] }}</a-tag>
      <a-tag v-if="unsaved" color="orange">有未保存的修改</a-tag>
      <div v-if="current && capabilityModes(current).length" class="mode-chips" :aria-label="xiaoxiaoVideo ? '已配置的生成模式' : '当前配置支持的生成模式'">
        <a-tag v-for="mode in capabilityModes(current)" :key="mode"><component :is="modeIcons[mode]" aria-hidden="true" />{{ mode }}</a-tag>
      </div>
    </header>
    <slot name="introduction" />
    <div v-if="loaded && (modelType === 'text' || incompatibleCapabilities.length)" class="protocol-bar">
      <div v-if="modelType === 'text'" class="protocol-list" aria-label="文本协议">
        <strong>文本协议</strong>
        <a-button v-for="preset in editorPresets" :key="preset.id" size="small" :type="selected === preset.id ? 'primary' : 'default'"
          :aria-pressed="selected === preset.id" :disabled="busy" @click="selectProtocol(preset.id)">
          {{ adapterLabels[preset.adapter] }} <template v-if="!enabledCapability(preset.id)">＋</template>
        </a-button>
        <a-button v-if="!pilot && current && allowedIds.includes(current.id) && template.capabilities.length > 1" danger type="link" size="small" :disabled="busy" @click="removeCapability(current.id)">移除此协议</a-button>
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
      <h2 v-if="!embedded" class="pane-heading">常用配置</h2>
      <p v-if="!loaded" class="muted" role="status">{{ busy ? '正在加载配置…' : '配置未加载' }}</p>
       <template v-else-if="!current">
        <a-empty :description="modelType === 'text' ? '选择文本协议后配置参数' : '当前模型暂无可配置字段'" />
       </template>
        <template v-else>
          <a-alert v-if="xiaoxiaoModelId && !liveEditing" class="capability-issues" type="info" show-icon
            message="目录声明仅供参考。请根据需要配置平台字段。" />
           <details v-if="xiaoxiaoModelId && (descriptionRules?.conditions?.length || descriptionRules?.capability_claims?.length)" class="advanced-setting catalog-pane">
             <summary>目录中的条件与能力声明</summary>
             <p class="muted">以下内容从上游描述提取，供填写参考。</p>
             <ul>
               <li v-for="(condition, index) in descriptionRules?.conditions" :key="`condition-${index}`">{{ condition.text }}</li>
               <li v-for="(claim, index) in descriptionRules?.capability_claims" :key="`claim-${index}`">{{ claim.supported ? '支持' : '不支持' }}{{ claimLabels[claim.name] ?? claim.name }} · {{ claim.text }}</li>
             </ul>
           </details>
           <p v-if="pilot" class="muted">{{ pilot.contract }}</p>
           <p v-if="catalogVideoContract" class="muted">{{ catalogVideoContract.frames_only ? '首帧必填，尾帧选填。' : '当前执行仅支持文生视频，不接受参考素材。' }}{{ catalogVideoRange }}。</p>
           <p v-for="route in pilot || catalogVideoContract ? routes : []" :key="route.path" class="route-note">POST <code>{{ route.path }}</code></p>
           <a-popconfirm v-if="showCatalogVideoReset" title="替换当前参数，并移除旧素材和规则？保存后才会生效。" ok-text="应用" cancel-text="取消" @confirm="applyCatalogVideoParameters">
             <a-button :disabled="busy">应用当前目录参数</a-button>
           </a-popconfirm>
           <a-alert v-if="(pilot || catalogVideoContract || !unrestrictedEditor || !allowedIds.includes(current.id)) && currentIssues.length" class="capability-issues" type="warning" show-icon message="配置需要调整">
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
        <section v-if="visibleVideoInputRows.length || historicalVideoInputs.length" class="common-section" aria-label="上传素材">
          <h3 class="pane-heading">上传素材</h3>
          <p v-if="descriptionRules?.limits?.max_video_audio || descriptionRules?.limits?.max_total_media" class="muted">
            目录素材限制
            <template v-if="descriptionRules?.limits?.max_video_audio"> · 视频与音频合计最多 {{ descriptionRules.limits.max_video_audio }} 段</template>
            <template v-if="descriptionRules?.limits?.max_total_media"> · 所有素材合计最多 {{ descriptionRules.limits.max_total_media }} 个</template>
          </p>
          <div v-for="row in visibleVideoInputRows" :key="row.name" class="common-row">
            <strong>{{ row.label }}</strong>
              <a-switch size="small" :checked="!!row.configured.length" :aria-label="`启用${row.label}`"
              :disabled="busy || row.configured.length > 1 || row.configured.some(input => videoInputLocked(input.name))"
              @change="(checked: boolean) => toggleVideoInput(row.name, checked)" />
            <div v-if="row.configured.length === 1" class="common-controls">
              <span class="muted">{{ row.configured[0].required ? '必填' : '选填' }} · 最多</span>
              <a-input-number :value="row.configured[0].max_count" :aria-label="`${row.label}最多数量`" :min="1" :max="fileCountLimit(row.configured[0].name)" :precision="0" :disabled="busy" @change="(value: number | string | null) => setCommonFileCount(row.configured[0].name, value)" />
              <span class="muted">{{ row.kind === 'image' ? '张' : '段' }}</span>
            </div>
            <details v-else-if="row.configured.length > 1" class="advanced-setting video-input-details">
              <summary>已保存 {{ row.configured.length }} 项{{ row.label }}配置</summary>
              <div v-for="input in row.configured" :key="input.name" class="common-controls video-input-detail">
                <code>{{ input.name }}</code>
                <span class="muted">{{ input.required ? '必填' : '选填' }} · 最多</span>
                <a-input-number :value="input.max_count" :aria-label="`${input.name}最多数量`" :min="1" :max="fileCountLimit(input.name)" :precision="0" :disabled="busy" @change="(value: number | string | null) => setCommonFileCount(input.name, value)" />
                <a-button danger type="text" :disabled="busy || videoInputLocked(input.name)" :aria-label="`移除 ${input.name}`" @click="removeSavedVideoInput(input.name)">移除</a-button>
              </div>
            </details>
          </div>
          <details v-if="historicalVideoInputs.length" class="advanced-setting video-input-details">
            <summary>已保存的其他素材配置（{{ historicalVideoInputs.length }}）</summary>
             <p class="muted">{{ catalogVideoContract ? '这些素材不在当前执行合同内，保留原配置供核对。' : '缺少该型号的目录支持声明，保留原字段。' }}</p>
            <div v-for="input in historicalVideoInputs" :key="input.name" class="common-controls video-input-detail">
              <code>{{ input.name }}</code>
              <span class="muted">{{ input.required ? '必填' : '选填' }} · 最多</span>
              <a-input-number :value="input.max_count" :aria-label="`${input.name}最多数量`" :min="1" :max="fileCountLimit(input.name)" :precision="0" :disabled="busy" @change="(value: number | string | null) => setCommonFileCount(input.name, value)" />
              <a-button danger type="text" :disabled="busy || videoInputLocked(input.name)" :aria-label="`移除 ${input.name}`" @click="removeSavedVideoInput(input.name)">移除</a-button>
            </div>
          </details>
        </section>
        <section v-else-if="commonInputs.length" class="common-section" aria-label="上传素材">
          <h3 class="pane-heading">上传素材</h3>
          <div v-for="name in commonInputs" :key="name" class="common-row">
            <strong>{{ activeInput(name)?.label ?? inputLabels[name] }}</strong>
            <template v-for="input in [activeInput(name)]" :key="name">
              <a-switch size="small" :checked="!!input" :aria-label="`启用${inputLabels[name]}`" :disabled="busy || lockedField(name)" @change="(checked: boolean) => commonToggle(name, checked)" />
              <div v-if="input" class="common-controls">
                    <a-select :dropdown-match-select-width="false" v-if="!platformConfigured && current.id === 'image_generation' && name === 'images'"
                   :value="input.required ? 'required' : 'optional'" aria-label="参考图片必填设置" :disabled="busy"
                   :options="[{ value: 'optional', label: '选填' }, { value: 'required', label: '必填' }]"
                   @change="(value: string) => input.required = value === 'required'" />
                 <span v-else-if="!(platformConfigured && current.id.startsWith('image_'))" class="muted">{{ input.required ? '必填' : '选填' }} ·</span>
                 <span class="muted">最多</span>
                <span v-if="platformConfigured && current.id.startsWith('image_')">1</span>
                <a-input-number v-else :value="input.max_count" :aria-label="`${inputLabels[name]}最多数量`" :min="1" :max="fileCountLimit(name)" :precision="0" :disabled="busy" @change="(value: number | string | null) => setCommonFileCount(name, value)" />
                 <span class="muted">{{ imageInputs.includes(name) || videoReferenceGroups.image.some(field => field === name) ? '张' : '段' }}</span>
              </div>
            </template>
          </div>
        </section>
        <section v-if="textSwitches" class="common-section" aria-label="文本能力">
          <h3 class="pane-heading">文本能力</h3>
          <div class="common-row">
            <strong>流式输出</strong>
            <a-switch size="small" :checked="textSwitches.stream" disabled aria-label="流式输出" />
            <span class="muted">{{ textSwitches.stream ? '已启用' : '当前协议暂不支持' }}</span>
          </div>
          <div class="common-row">
            <strong>图片输入</strong>
            <a-switch size="small" :checked="textSwitches.image" disabled aria-label="图片输入" />
            <span class="muted">{{ textSwitches.image ? '通过消息内容传入' : '当前协议暂不支持' }}</span>
          </div>
        </section>
        <section v-if="commonParameters.length" class="common-section" aria-label="生成参数">
          <h3 class="pane-heading">生成参数</h3>
          <div v-for="{ name, label, field } in commonParameters" :key="name" class="common-row">
            <strong>{{ field?.label ?? label }}</strong>
             <a-switch size="small" :checked="!!field" :aria-label="`启用${label}`" :disabled="busy || !!catalogVideoContract || lockedField(name)" @change="(checked: boolean) => commonToggle(name, checked)" />
             <div v-if="field" class="common-controls parameter-controls">
                <span v-if="catalogVideoContract && (typeof field.default === 'number' || typeof field.default === 'string')" class="muted">默认：{{ choiceLabel(name, field.default) }}</span>
                <p v-if="name === 'duration_seconds' && field.allowed_values?.length" class="muted">快捷时长的最小值与最大值之间均可输入整数秒。</p>
              <div v-else-if="name !== 'duration_seconds' && pilotLimits(name)" class="pilot-numeric">
                <template v-for="[key, boundLabel] in ([['minimum', '最小值'], ['maximum', '最大值'], ['step', '步长']] as const)" :key="key">
                  <label v-if="(key !== 'step' || name === 'duration_seconds') && (key !== 'minimum' || name !== 'max_output_tokens')">
                    {{ boundLabel }}
                    <a-input-number :value="field[key]" :aria-label="`${label}${boundLabel}`" :min="key === 'step' ? 1 : pilotLimits(name)?.[0]"
                      :max="key === 'step' ? (pilotLimits(name)?.[1] ?? 0) - (pilotLimits(name)?.[0] ?? 0) : pilotLimits(name)?.[1]" :precision="field.type === 'integer' ? 0 : undefined" :disabled="busy"
                      @change="(value: number | string | null) => setPilotNumericBound(field, key, value)" />
                  </label>
                </template>
              </div>
              <div v-else-if="name !== 'duration_seconds' && xiaoxiaoModelId && !pilot && numeric(field)" class="pilot-numeric">
                <label v-for="[key, boundLabel] in numericBounds" :key="key">
                  {{ boundLabel }}
                  <a-input-number :value="field[key]" :aria-label="`${label}${boundLabel}`" :precision="field.type === 'integer' ? 0 : undefined"
                    :disabled="busy" @change="(value: number | string | null) => setNumericBound(field, key, value)" />
                </label>
              </div>
               <a-select :dropdown-match-select-width="false" v-if="(!xiaoxiaoModelId || unrestrictedEditor) && field.type === 'boolean'" class="common-default" :value="field.default === true ? 'true' : field.default === false ? 'false' : undefined" :aria-label="`${label}默认值`" :disabled="busy" allow-clear placeholder="默认值" :options="[{ value: 'true', label: '开启' }, { value: 'false', label: '关闭' }]" @change="(value: string | undefined) => field.default = value === undefined ? undefined : value === 'true'" />
               <div v-if="commonChoiceField(field)" class="parameter-choices">
                 <a-select :dropdown-match-select-width="false" class="common-choice-select" :mode="canAddCommonOption(name) ? 'tags' : 'multiple'" :open="false" :show-search="canAddCommonOption(name)"
                   @mousedown.capture="canAddCommonOption(name) && !busy && focusChoiceInput($event)"
                   :value="choices(field).map(String)" :aria-label="`${label}选项`"
                   :disabled="busy || fixedVideoOption(field)" placeholder="选择或输入选项"
                   :options="choices(field).map(value => ({ value: String(value), label: choiceLabel(name, value) }))"
                   @change="(values: string[]) => updateCommonChoices(field, values)" />
                 <div v-if="name === 'duration_seconds' && (!xiaoxiaoModelId || unrestrictedEditor)" class="parameter-default">
                 <span class="muted">默认值</span>
                 <a-input-number class="common-default" :value="field.default as number | undefined" :aria-label="`${label}默认值`"
                   :min="field.allowed_values?.length ? Math.min(...field.allowed_values) : field.minimum"
                   :max="field.allowed_values?.length ? Math.max(...field.allowed_values) : field.maximum" :precision="0"
                   :disabled="busy" placeholder="默认值" @change="(value: number | string | null) => setCommonDefault(field, value === null ? undefined : Number(value))" />
                 </div>
                 <div v-else-if="(!xiaoxiaoModelId || unrestrictedEditor) && choices(field).length" class="parameter-default">
                 <span class="muted">默认值</span>
                 <a-select :dropdown-match-select-width="false" class="common-default" :value="field.default as string | number | undefined" :aria-label="`${label}默认值`" :disabled="busy" allow-clear placeholder="默认值" :options="choices(field).map(value => ({ value, label: choiceLabel(name, value) }))" @change="(value: string | number | undefined) => setCommonDefault(field, value)" />
                 </div>
                 <div v-else-if="(!xiaoxiaoModelId || unrestrictedEditor) && numeric(field)" class="parameter-default">
                 <span class="muted">默认值</span>
                 <a-input-number class="common-default" :value="field.default as number | undefined" :aria-label="`${label}默认值`" :min="field.minimum" :max="field.maximum" :step="field.step ?? 1" :precision="field.type === 'integer' ? 0 : undefined" :disabled="busy" placeholder="默认值" @change="(value: number | string | null) => setCommonDefault(field, value === null ? undefined : Number(value))" />
                 </div>
                <details v-if="(name === 'duration_seconds' ? durationSuggestions(field) : commonSuggestions(field)).length" class="parameter-suggestions" :aria-label="`${label}常用选项`">
                  <summary>常用选项参考</summary>
                  <div class="common-suggestions">
                  <a-button v-for="value in (name === 'duration_seconds' ? durationSuggestions(field) : commonSuggestions(field))" :key="value" size="small"
                    :disabled="busy || (name === 'duration_seconds' && (choices(field).includes(value) || !unrestrictedEditor && !!catalogVideoContract))"
                    @click="addSuggestion(field, value)">{{ name === 'duration_seconds' && choices(field).includes(value) ? '' : '＋ ' }}{{ choiceLabel(name, value) }}</a-button>
                    <small v-if="!pilot && !xiaoxiaoImage && !catalogVideoContract" class="muted">仅供填写参考</small>
                  </div>
                </details>
                <span v-if="optionErrors[name]" class="inline-warning" role="status">{{ optionErrors[name] }}</span>
               </div>
            </div>
          </div>
        </section>
            <details v-if="!current.id.startsWith('text_') || pilot" class="advanced-setting advanced-pane">
            <summary>高级设置</summary>
            <a-form layout="vertical" :disabled="busy">
              <div class="settings-grid">
                <a-form-item label="配置名称"><a-input v-model:value="current.label" /></a-form-item>
                <a-form-item label="请求适配器"><a-select :dropdown-match-select-width="false" :value="current.adapter" :options="adapterOptions" :disabled="!!pilot || !!saveConfiguration && !createConfiguration" @change="setAdapter" /></a-form-item>
                <a-form-item v-if="xiaoxiaoVideo && supportsMediaTransport(current)" label="发送给上游的素材方式">
                  <span>临时 HTTPS 链接（固定）</span>
                </a-form-item>
                <a-form-item v-else-if="supportsMediaTransport(current)" label="发送给上游的素材方式">
                  <a-select :dropdown-match-select-width="false" :value="current.media_input_transport ?? 'multipart'" :options="mediaTransportOptions" @change="setMediaTransport" />
                </a-form-item>
              </div>
                <p v-if="current.id === 'video_upscale'" class="muted">视频超分固定使用临时 HTTPS 链接。</p>
              <p v-else-if="xiaoxiaoVideo && supportsMediaTransport(current) || current.media_input_transport === 'url'" class="muted">需要服务端配置公网 HTTPS 临时素材托管。</p>
              <p v-for="route in routes" :key="route.path" class="route-note">POST <code>{{ route.path }}</code><template v-if="route.condition">（{{ route.condition }}）</template></p>
            </a-form>
          </details>
      </template>
        <details v-if="!xiaoxiaoModelId && (catalogEvidence || showHistoricalEvidence)" class="advanced-setting catalog-pane">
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
    <span v-if="embedded" class="sr-only" aria-live="polite">{{ announcement }}</span>
    <footer v-if="!embedded" class="editor-footer">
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
.capability-workspace.is-embedded { height:auto }
.is-embedded .editor-scroll { overflow:visible; overscroll-behavior:auto; scrollbar-gutter:auto }
.model-context, .protocol-bar { padding:8px 18px }
.is-embedded .model-context, .is-embedded .protocol-bar { padding-inline:0 }
.is-embedded .model-context { padding-block:0 8px }
.model-context, .protocol-list, .mode-chips { display:flex; align-items:center; flex-wrap:wrap; gap:6px }
.model-context :deep(.ant-tag) { margin:0 }
.model-context :deep(.ant-tag .anticon) { margin-inline-end:4px; font-size:12px }
.protocol-bar { border-top:1px solid var(--pro-line) }
.protocol-list { padding-block:4px }
.common-config { padding:12px 18px; border-top:1px solid var(--pro-line) }
.common-section { border:1px solid var(--pro-line); border-radius:8px; padding:8px 12px; margin-bottom:10px }
.common-section .pane-heading { margin:0 0 4px }
.common-row, .common-column-head { display:grid; grid-template-columns:minmax(100px, 150px) 48px minmax(0, 1fr); align-items:start; gap:8px 12px }
.common-row { padding:10px 0 }
.common-row > strong, .common-row > .ant-switch { margin-top:3px; overflow-wrap:anywhere }
.common-row > .ant-switch { justify-self:start }
.common-column-head { color:var(--pro-muted); padding:6px 0; border-bottom:1px solid var(--pro-line) }
.parameter-controls { display:flex; align-items:center; flex-wrap:wrap; gap:8px 12px }
.parameter-choices { display:flex; align-items:center; flex-wrap:wrap; gap:8px 12px; min-width:0 }
.common-choice-select { width:280px; max-width:100% }
.common-choice-select :deep(.ant-select-selection-search) { min-width:32px; flex:1 }
.common-choice-select :deep(.ant-select-selection-overflow-item-suffix) { width:32px !important; min-width:32px }
.common-choice-select :deep(.ant-select-selection-search) { width:100% !important }
.common-choice-select :deep(.ant-select-selection-search-input) { width:100% }
.option-entry { display:flex; align-items:center; flex-wrap:wrap; gap:6px }
.parameter-default { display:flex; align-items:center; flex-wrap:wrap; gap:8px }
.parameter-suggestions summary { cursor:pointer; color:var(--pro-muted) }
.parameter-suggestions[open] summary { margin-bottom:8px }
.parameter-required { display:block }
.common-row + .common-row { border-top:1px solid var(--pro-line) }
.common-controls, .common-options { display:flex; flex-wrap:wrap; align-items:center; gap:4px 6px; min-width:0 }
.common-controls :deep(.ant-tag) { margin:0 }
.common-suggestions { display:flex; flex-wrap:wrap; align-items:center; gap:4px; flex-basis:100% }
.common-controls :deep(.ant-input-number) { width:84px }
.common-controls :deep(.common-option-input), .common-controls :deep(.common-default) { width:110px; max-width:100% }
.pane-heading { margin:0 0 10px; color:var(--pro-text); font-size:14px; font-weight:650 }
.pane-heading small { margin-inline-start:5px; color:var(--pro-muted); font-size:12px; font-weight:400 }
.pilot-numeric { display:flex; flex-wrap:wrap; gap:6px; flex-basis:100% }
.pilot-numeric label { display:flex; align-items:center; flex-wrap:wrap; gap:4px }
.inline-warning { color:var(--pro-warning-text) }
.advanced-setting { margin-top:8px; font-size:12px }
.advanced-setting summary, .advanced-warning summary { color:var(--pro-primary); cursor:pointer }
.advanced-setting[open] summary { margin-bottom:8px }
.video-input-details { grid-column:1/-1; margin-block:0; overflow-wrap:anywhere }
.video-input-details p { margin:0 0 14px }
.video-input-detail + .video-input-detail { margin-top:8px }
.advanced-pane, .catalog-pane { margin-top:12px; border-top:1px solid var(--pro-line); padding-top:8px }
.catalog-pane :deep(.ant-btn) { margin-bottom:6px; margin-inline-end:4px; max-width:100% }
.catalog-pane ul, .capability-issues ul { padding-inline-start:16px; margin:4px 0 }
.suggestion-description { white-space:pre-wrap }
.settings-grid { display:grid; grid-template-columns:repeat(auto-fit, minmax(min(100%, 128px), 1fr)); gap:0 8px }
.settings-grid :deep(.ant-form-item) { min-width:0; margin-bottom:8px }
.settings-grid :deep(.ant-input-number) { width:100% }
.common-config :deep(.ant-space-item), .common-config :deep(.ant-select), .common-config :deep(input) { min-width:0 !important; max-width:100% }
.route-note { margin-block:4px 10px; color:var(--pro-muted) }
.capability-issues { margin-bottom:14px }
.editor-footer { flex:none; display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:14px; padding:8px 16px; border-top:1px solid var(--pro-line) }
.footer-status { min-width:0; flex:1 1 220px; overflow-wrap:anywhere }
.footer-status p { margin:0 }
.footer-actions { display:flex; gap:6px; margin-inline-start:auto }
.sr-only { position:absolute; width:1px; height:1px; padding:0; margin:-1px; overflow:hidden; clip-path:inset(50%); white-space:nowrap; border:0 }
@media (max-width:680px) {
  .model-context, .protocol-bar, .editor-footer { padding:8px 10px }
  .common-config { padding:8px 10px }
  .common-row { grid-template-columns:minmax(0, 1fr) 48px }
  .common-column-head { display:none }
  .common-controls { grid-column:1/-1 }
}
</style>
